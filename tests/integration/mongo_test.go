//go:build integration

// Package integration holds tests that need real infrastructure.
// Run with: make test-integration (starts MongoDB via Docker Compose).
package integration

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/config"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/database"
)

func TestMongoConnectPingDisconnect(t *testing.T) {
	uri := os.Getenv("TEST_MONGO_URI")
	if uri == "" {
		t.Skip("TEST_MONGO_URI not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db, err := database.Connect(ctx, config.MongoConfig{
		URI:            uri,
		Database:       "avenza_integration_test",
		ConnectTimeout: 10 * time.Second,
		PingTimeout:    2 * time.Second,
	}, "avenza-integration-test")
	if err != nil {
		t.Fatalf("connect: %v", err)
	}

	if err := db.Ping(ctx); err != nil {
		t.Errorf("ping: %v", err)
	}
	if got := db.DB().Name(); got != "avenza_integration_test" {
		t.Errorf("database name = %q", got)
	}
	if err := db.Disconnect(ctx); err != nil {
		t.Errorf("disconnect: %v", err)
	}
}
