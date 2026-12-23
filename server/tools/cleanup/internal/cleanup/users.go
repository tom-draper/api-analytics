package cleanup

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// DeleteExpiredUsers removes users who have been inactive for longer than the
// expiry duration. When force is false it only logs what it would delete.
func (c *Client) DeleteExpiredUsers(userExpiry time.Duration, force bool) error {
	apiKeys, err := c.expiredUsers(userExpiry)
	if err != nil {
		return fmt.Errorf("failed to fetch expired users: %w", err)
	}

	log.Printf("%d expired users found\n", len(apiKeys))
	for _, apiKey := range apiKeys {
		c.deleteExpiredUser(apiKey, force)
	}
	return nil
}

// expiredUsers returns the API keys of users who signed up, last opened their
// dashboard and last logged a request before the expiry duration, and who have
// no monitors. A monitor keeps a user active, as it runs without them.
func (c *Client) expiredUsers(userExpiry time.Duration) ([]string, error) {
	query := `
		SELECT api_key FROM users u
		WHERE GREATEST(created_at, last_accessed) < $1
		AND NOT EXISTS (SELECT FROM monitor WHERE api_key = u.api_key)
		AND NOT EXISTS (SELECT FROM requests WHERE api_key = u.api_key AND created_at >= $1)
		ORDER BY created_at;`
	rows, err := c.db.Pool.Query(c.ctx, query, time.Now().Add(-userExpiry))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// deleteExpiredUser deletes one expired user in batch mode. Without force it is
// a dry run (log only) so an unattended cron run never deletes by surprise, and
// it never prompts — a per-user prompt would make batch cleanup impossible
// interactively and silently cancel every deletion when stdin is not a terminal.
func (c *Client) deleteExpiredUser(apiKey string, force bool) {
	if !force {
		log.Printf("Would delete user %s (re-run with --yes to apply)", apiKey)
		return
	}
	c.deleteUser(apiKey)
}

// DeleteUser removes a single targeted user, prompting for confirmation unless
// force is set.
func (c *Client) DeleteUser(apiKey string, force bool) {
	if !force && !c.confirmDeletion(apiKey) {
		log.Println("User deletion cancelled.")
		return
	}
	c.deleteUser(apiKey)
}

// deleteUser removes a user and all their associated data from every table,
// without prompting.
func (c *Client) deleteUser(apiKey string) {
	ctx := context.Background()
	deleteFromTables := []struct {
		name       string
		deleteFunc func(context.Context, string) error
	}{
		{"requests", c.db.DeleteRequests},
		{"monitors", c.db.DeleteMonitors},
		{"pings", c.db.DeletePings},
		{"users", c.db.DeleteUser},
	}

	for _, table := range deleteFromTables {
		err := table.deleteFunc(ctx, apiKey)
		if err != nil {
			log.Printf("Failed to delete user from '%s' table: %v", table.name, err)
			return
		}
		log.Printf("User deleted from table '%s'.\n", table.name)
	}

	log.Printf("User %s deletion successful.\n", apiKey)
}

// confirmDeletion prompts for confirmation before deleting a user
func (c *Client) confirmDeletion(apiKey string) bool {
	fmt.Printf("Delete API key '%s' from the database? (Y/n): ", apiKey)
	var response string
	_, err := fmt.Scanln(&response)
	if err != nil {
		log.Printf("Error reading input: %v", err)
		return false
	}
	response = strings.ToLower(response)
	return response == "y" || response == "yes"
}
