package routes

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/tom-draper/api-analytics/server/database"
)

// Concurrent batches adding the same user agents in different orders used to
// deadlock, and the losing batch's requests were dropped.
func TestEnsureUserAgentIDsConcurrentBatches(t *testing.T) {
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

	const prefix = "ensure-user-agents-test-"
	cleanup := func() {
		if _, err := db.Pool.Exec(ctx, "DELETE FROM user_agents WHERE user_agent LIKE $1;", prefix+"%"); err != nil {
			t.Error(err)
		}
	}
	cleanup()
	defer cleanup()

	for round := range 5 {
		var shared []string
		for i := range 100 {
			shared = append(shared, fmt.Sprintf("%s%d-%03d", prefix, round, i))
		}
		reversed := slices.Clone(shared)
		slices.Reverse(reversed)
		// Each batch also has an agent of its own, which a deadlock would lose.
		batches := [][]string{
			append(shared, fmt.Sprintf("%s%d-a", prefix, round)),
			append(reversed, fmt.Sprintf("%s%d-b", prefix, round)),
		}

		var wg sync.WaitGroup
		for _, batch := range batches {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cache := &Cache{userAgentMap: make(map[string]int), userAgentMaxSize: 1000}
				ids, err := ensureUserAgentIDs(ctx, db, cache, batch)
				if err != nil {
					t.Error(err)
				}
				if len(ids) != len(batch) {
					t.Errorf("resolved %d of %d user agents", len(ids), len(batch))
				}
			}()
		}
		wg.Wait()
	}
}
