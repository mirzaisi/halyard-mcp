package archive

import (
	"context"
	"testing"
)

// The writer limits the WAL file, each read connection has the larger page
// cache, and an idle checkpoint runs while a reader is open.
func TestWALLimitReadCacheAndCheckpoint(t *testing.T) {
	db, _, _ := openTest(t)
	ctx := context.Background()
	var limit int64
	if err := db.QueryRowContext(ctx, `PRAGMA journal_size_limit`).Scan(&limit); err != nil || limit != 16777216 {
		t.Fatalf("writer journal_size_limit %d, %v", limit, err)
	}
	var cache int64
	if err := db.Read.QueryRowContext(ctx, `PRAGMA cache_size`).Scan(&cache); err != nil || cache != -8192 {
		t.Fatalf("reader cache_size %d, %v", cache, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('tidy', '1')`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Read.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM meta`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if err := db.Checkpoint(ctx); err != nil {
		t.Fatalf("checkpoint with a reader open: %v", err)
	}
}
