// Command api runs the AVENZA HTTP API.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/joho/godotenv"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/app"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/config"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/database"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/logger"
)

// version is set at build time: -ldflags "-X main.version=1.2.3".
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "avenza-api: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	// A local .env is optional; real environment variables always take precedence.
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("load .env: %w", err)
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log, err := logger.New(cfg.Log, cfg.App)
	if err != nil {
		return err
	}
	defer func() { _ = log.Sync() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	started := time.Now()
	appVersion := resolveVersion(version, os.Getenv)

	db, err := database.Connect(ctx, cfg.Mongo, cfg.App.Name)
	if err != nil {
		return err
	}
	defer func() {
		dctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := db.Disconnect(dctx); err != nil {
			log.Error("mongo disconnect failed", zap.Error(err))
			return
		}
		log.Info("mongo disconnected")
	}()
	log.Info("mongo connected", zap.String("database", cfg.Mongo.Database))

	application, err := app.New(ctx, cfg, db, log, app.Options{Version: appVersion, Started: started})
	if err != nil {
		return err
	}
	log.Info("indexes ensured; modules wired",
		zap.String("smtp", cfg.SMTP.Addr()), zap.String("webOrigin", cfg.App.WebOrigin))
	httpApp := application.HTTP

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- httpApp.Listen(cfg.HTTP.Addr(), fiber.ListenConfig{DisableStartupMessage: true})
	}()
	log.Info("http server started",
		zap.String("addr", cfg.HTTP.Addr()),
		zap.String("version", appVersion),
		zap.Bool("docs", cfg.Docs.Enabled),
	)
	// The order expiry sweeper runs in every API instance; its conditional
	// updates make concurrent sweeps safe.
	application.OrderSweeper.Start()
	log.Info("order expiry sweeper started")

	select {
	case err := <-serveErr:
		wctx, wcancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer wcancel()
		application.OrderSweeper.Stop(wctx)
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	log.Info("shutdown signal received, draining connections",
		zap.Duration("timeout", cfg.HTTP.ShutdownTimeout))
	sctx, cancel := context.WithTimeout(context.Background(), cfg.HTTP.ShutdownTimeout)
	defer cancel()
	if err := httpApp.ShutdownWithContext(sctx); err != nil {
		return fmt.Errorf("http shutdown: %w", err)
	}
	log.Info("http server stopped")
	application.OrderSweeper.Stop(sctx)
	log.Info("order expiry sweeper stopped")
	return nil
}
