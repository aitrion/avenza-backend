// Package database owns the MongoDB client lifecycle.
package database

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/config"
)

// Mongo wraps a connected client and the application database.
type Mongo struct {
	client *mongo.Client
	db     *mongo.Database
	cfg    config.MongoConfig
}

// Connect creates a client and verifies the deployment is reachable.
// Errors never include the connection URI.
func Connect(ctx context.Context, cfg config.MongoConfig, appName string) (*Mongo, error) {
	opts := options.Client().
		ApplyURI(cfg.URI).
		SetAppName(appName).
		SetConnectTimeout(cfg.ConnectTimeout).
		SetServerSelectionTimeout(cfg.ConnectTimeout)

	client, err := mongo.Connect(opts)
	if err != nil {
		return nil, fmt.Errorf("create mongo client: %w", err)
	}

	m := &Mongo{client: client, db: client.Database(cfg.Database), cfg: cfg}

	pingCtx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
	defer cancel()
	if err := client.Ping(pingCtx, readpref.Primary()); err != nil {
		// Clean up even if ctx was cancelled (e.g. Ctrl+C during startup).
		dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer dcancel()
		_ = client.Disconnect(dctx)
		return nil, fmt.Errorf("ping mongo: %w", err)
	}

	return m, nil
}

// DB returns the application database handle for repositories.
func (m *Mongo) DB() *mongo.Database { return m.db }

// Ping checks connectivity to the primary within the configured ping timeout.
func (m *Mongo) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, m.cfg.PingTimeout)
	defer cancel()
	return m.client.Ping(ctx, readpref.Primary())
}

// Disconnect closes all pooled connections.
func (m *Mongo) Disconnect(ctx context.Context) error {
	return m.client.Disconnect(ctx)
}
