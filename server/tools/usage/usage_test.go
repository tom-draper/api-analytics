package usage

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/tom-draper/api-analytics/server/database"
)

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
	return NewClient(db)
}

// newTestUser creates a user, removed again when the test ends.
func newTestUser(t *testing.T, c *Client) string {
	t.Helper()
	ctx := context.Background()
	apiKey, err := c.db.CreateUser(ctx)
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}
	t.Cleanup(func() { c.db.DeleteUserAccount(ctx, apiKey) })
	return apiKey
}

func addRequest(t *testing.T, c *Client, apiKey string, createdAt time.Time) {
	t.Helper()
	_, err := c.db.Pool.Exec(context.Background(),
		`INSERT INTO requests (api_key, method, created_at, path, status, response_time, framework)
		VALUES ($1, 0, $2, '/', 200, 10, 0)`, apiKey, createdAt)
	if err != nil {
		t.Fatalf("failed to insert request: %v", err)
	}
}

func findUserTime(users []UserTime, apiKey string) *UserTime {
	for i := range users {
		if users[i].APIKey == apiKey {
			return &users[i]
		}
	}
	return nil
}

func TestTopUsers(t *testing.T) {
	c := newTestClient(t)
	apiKey := newTestUser(t, c)
	addRequest(t, c, apiKey, time.Now())
	addRequest(t, c, apiKey, time.Now().AddDate(0, 0, -3))
	addRequest(t, c, apiKey, time.Now().AddDate(0, 0, -30))

	users, err := c.TopUsers(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range users {
		if user.APIKey != apiKey {
			continue
		}
		if user.TotalRequests != 3 || user.DailyRequests != 1 || user.WeeklyRequests != 2 {
			t.Errorf("got %+v, want 3 total, 1 daily and 2 weekly requests", user)
		}
		return
	}
	t.Error("user missing from the top users")
}

func TestTopUsersWithoutAccount(t *testing.T) {
	c := newTestClient(t)
	apiKey := newTestUser(t, c)
	addRequest(t, c, apiKey, time.Now())
	if err := c.db.DeleteUser(context.Background(), apiKey); err != nil {
		t.Fatal(err)
	}

	if _, err := c.TopUsers(context.Background(), 1000); err != nil {
		t.Fatal(err)
	}
}

func TestUnusedUsers(t *testing.T) {
	c := newTestClient(t)
	unused := newTestUser(t, c)
	used := newTestUser(t, c)
	addRequest(t, c, used, time.Now())

	users, err := c.UnusedUsers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if findUserTime(users, unused) == nil {
		t.Error("user without requests or monitors is missing")
	}
	if findUserTime(users, used) != nil {
		t.Error("user with requests is listed as unused")
	}
}

func TestSinceLastRequestUsers(t *testing.T) {
	c := newTestClient(t)
	apiKey := newTestUser(t, c)
	addRequest(t, c, apiKey, time.Now().AddDate(0, 0, -40))
	addRequest(t, c, apiKey, time.Now().AddDate(0, 0, -20))

	users, err := c.SinceLastRequestUsers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	user := findUserTime(users, apiKey)
	if user == nil {
		t.Fatal("user missing")
	}
	if days := time.Since(user.CreatedAt).Hours() / 24; days < 19 || days > 21 {
		t.Errorf("last request was %.1f days ago, want 20", days)
	}
	if user.Days == "" {
		t.Error("days since the last request is empty")
	}
}

func TestQueriesOnEmptyAndPartialData(t *testing.T) {
	c := newTestClient(t)
	ctx := context.Background()
	apiKey := newTestUser(t, c)

	check := func(name string, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	run := func() {
		t.Helper()
		_, err := c.TableSize(ctx, "requests")
		check("TableSize", err)
		_, _, _, err = c.TableColumnSize(ctx, "requests", "hostname")
		check("TableColumnSize", err)
		_, err = c.DatabaseConnections(ctx)
		check("DatabaseConnections", err)
		_, err = c.RequestsColumnSize(ctx)
		check("RequestsColumnSize", err)
		_, err = c.AvgResponseTime(ctx)
		check("AvgResponseTime", err)
		_, err = c.TotalRequests(ctx)
		check("TotalRequests", err)
		_, err = c.TotalUserRequests(ctx)
		check("TotalUserRequests", err)
		_, err = c.DailyRequestsCount(ctx)
		check("DailyRequestsCount", err)
		_, err = c.UserRequestsOverLimit(ctx, 1)
		check("UserRequestsOverLimit", err)
		_, err = c.TopFrameworks(ctx)
		check("TopFrameworks", err)
		_, err = c.TopUserAgents(ctx)
		check("TopUserAgents", err)
		_, err = c.TopIPAddresses(ctx)
		check("TopIPAddresses", err)
		_, err = c.TopLocations(ctx)
		check("TopLocations", err)
		_, err = c.TotalUsers(ctx)
		check("TotalUsers", err)
		_, err = c.TotalMonitors(ctx)
		check("TotalMonitors", err)
		_, err = c.TotalUserMonitors(ctx)
		check("TotalUserMonitors", err)
	}

	run()
	// Hostname, IP address and location are optional
	addRequest(t, c, apiKey, time.Now())
	run()
}
