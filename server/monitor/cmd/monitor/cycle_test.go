package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/tom-draper/api-analytics/server/database"
	"github.com/tom-draper/api-analytics/server/monitor/internal/alert"
)

// Pings past their expiry used to be kept for good once no monitors were left.
func TestRunCycleDeletesExpiredPingsWithoutMonitors(t *testing.T) {
	url := os.Getenv("POSTGRES_URL")
	if url == "" {
		t.Skip("POSTGRES_URL not set")
	}
	ctx := context.Background()
	db, err := database.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// A cycle pings every monitor in the database, so only run it on an empty one.
	var monitors int
	if err := db.Pool.QueryRow(ctx, "SELECT COUNT(*) FROM monitor;").Scan(&monitors); err != nil {
		t.Fatal(err)
	}
	if monitors > 0 {
		t.Skip("database has monitors")
	}

	const key = "5b1d7c52-2f0c-4b9e-8a55-0c6f5d1f7a01"
	cleanup := func() {
		if _, err := db.Pool.Exec(ctx, "DELETE FROM pings WHERE api_key = $1;", key); err != nil {
			t.Error(err)
		}
	}
	cleanup()
	defer cleanup()

	for _, age := range []time.Duration{61 * 24 * time.Hour, time.Hour} {
		if _, err := db.Pool.Exec(ctx,
			"INSERT INTO pings (api_key, url, response_time, status, created_at) VALUES ($1, 'example.com', 10, 200, $2);",
			key, time.Now().Add(-age)); err != nil {
			t.Fatal(err)
		}
	}

	runCycle(ctx, db, &alert.Alerter{})

	var left int
	if err := db.Pool.QueryRow(ctx, "SELECT COUNT(*) FROM pings WHERE api_key = $1;", key).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 1 {
		t.Errorf("%d pings left, want only the recent one", left)
	}
}
