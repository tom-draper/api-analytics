package cleanup

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/tom-draper/api-analytics/server/database"
)

const testExpiry = 180 * 24 * time.Hour

// newTestClient connects to the database in POSTGRES_URL, skipping the test
// when it is unset.
func newTestClient(t *testing.T) *Client {
	t.Helper()
	dbURL := os.Getenv("POSTGRES_URL")
	if dbURL == "" {
		t.Skip("POSTGRES_URL not set; skipping database integration test")
	}
	db, err := database.New(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("failed to connect to the database: %v", err)
	}
	t.Cleanup(db.Close)
	return NewClient(context.Background(), nil, db)
}

func exec(t *testing.T, c *Client, query string, args ...any) {
	t.Helper()
	if _, err := c.db.Pool.Exec(c.ctx, query, args...); err != nil {
		t.Fatalf("query failed: %v", err)
	}
}

// newTestUser creates a user who signed up and last opened their dashboard the
// given number of days ago. The user is removed again when the test ends.
func newTestUser(t *testing.T, c *Client, createdDaysAgo, accessedDaysAgo int) string {
	t.Helper()
	apiKey, err := c.db.CreateUser(c.ctx)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}
	t.Cleanup(func() { c.db.DeleteUserAccount(context.Background(), apiKey) })
	exec(t, c, "UPDATE users SET created_at = $2, last_accessed = $3 WHERE api_key = $1",
		apiKey, time.Now().AddDate(0, 0, -createdDaysAgo), time.Now().AddDate(0, 0, -accessedDaysAgo))
	return apiKey
}

func addRequest(t *testing.T, c *Client, apiKey string, daysAgo int) {
	t.Helper()
	exec(t, c, `INSERT INTO requests (api_key, method, created_at, path, status, response_time, framework)
		VALUES ($1, 0, $2, '/', 200, 10, 0)`, apiKey, time.Now().AddDate(0, 0, -daysAgo))
}

func TestExpiredUsers(t *testing.T) {
	c := newTestClient(t)

	unused := newTestUser(t, c, 365, 365)
	neverAccessed := newTestUser(t, c, 365, 365)
	exec(t, c, "UPDATE users SET last_accessed = NULL WHERE api_key = $1", neverAccessed)
	retired := newTestUser(t, c, 365, 365)
	addRequest(t, c, retired, 200)

	recent := newTestUser(t, c, 10, 10)
	logging := newTestUser(t, c, 365, 365)
	addRequest(t, c, logging, 200)
	addRequest(t, c, logging, 1)
	viewing := newTestUser(t, c, 365, 1)
	addRequest(t, c, viewing, 200)
	monitoring := newTestUser(t, c, 365, 365)
	addRequest(t, c, monitoring, 200)
	exec(t, c, "INSERT INTO monitor (api_key, url, secure, ping, created_at) VALUES ($1, 'example.com', true, false, NOW())", monitoring)

	apiKeys, err := c.expiredUsers(testExpiry)
	if err != nil {
		t.Fatal(err)
	}
	for name, apiKey := range map[string]string{"unused": unused, "never accessed": neverAccessed, "retired": retired} {
		if !slices.Contains(apiKeys, apiKey) {
			t.Errorf("%s user is not expired", name)
		}
	}
	for name, apiKey := range map[string]string{"recent": recent, "logging": logging, "viewing": viewing, "monitoring": monitoring} {
		if slices.Contains(apiKeys, apiKey) {
			t.Errorf("%s user is expired", name)
		}
	}
}

func TestDeleteExpiredUsers(t *testing.T) {
	c := newTestClient(t)
	apiKey := newTestUser(t, c, 36500, 36500)
	addRequest(t, c, apiKey, 36000)

	// An expiry this long only matches the user created above
	expiry := 35000 * 24 * time.Hour
	count := func() (users int, requests int) {
		t.Helper()
		err := c.db.Pool.QueryRow(c.ctx, `SELECT (SELECT COUNT(*) FROM users WHERE api_key = $1),
			(SELECT COUNT(*) FROM requests WHERE api_key = $1)`, apiKey).Scan(&users, &requests)
		if err != nil {
			t.Fatal(err)
		}
		return users, requests
	}

	if err := c.DeleteExpiredUsers(expiry, false); err != nil {
		t.Fatal(err)
	}
	if users, requests := count(); users != 1 || requests != 1 {
		t.Errorf("dry run left %d users and %d requests, want 1 and 1", users, requests)
	}

	if err := c.DeleteExpiredUsers(expiry, true); err != nil {
		t.Fatal(err)
	}
	if users, requests := count(); users != 0 || requests != 0 {
		t.Errorf("deletion left %d users and %d requests, want 0 and 0", users, requests)
	}
}
