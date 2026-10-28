package services

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

func liveClient(t *testing.T) *SupabaseClient {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; set it to run the live check")
	}
	c, err := NewSupabaseClient(url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func createLiveCompany(t *testing.T, c *SupabaseClient, prefix string) string {
	t.Helper()
	ctx := context.Background()
	name := fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	var id string
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO companies (name, status) VALUES ($1, 'active') RETURNING id
	`, name).Scan(&id); err != nil {
		t.Fatalf("create company %s: %v", prefix, err)
	}
	t.Cleanup(func() {
		_, _ = c.Pool().Exec(context.Background(), `DELETE FROM companies WHERE id = $1`, id)
	})
	return id
}
