package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestNewSince(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	if _, err := st.SeedCollections(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	week := now.Add(-7 * 24 * time.Hour)

	since := func() map[string]int64 {
		t.Helper()
		m, err := st.NewSince(ctx, week)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	// First import still running: nothing in the collection is new.
	if _, ok := since()["30MS"]; ok {
		t.Fatal("a collection without a finished import must be absent")
	}

	// Imported an hour ago: the back catalogue is older than the bound.
	done := now.Add(-time.Hour)
	if err := st.MarkImported(ctx, "30MS", done); err != nil {
		t.Fatal(err)
	}
	if got := since()["30MS"]; got != done.Unix() {
		t.Errorf("since = %d, want the import time %d", got, done.Unix())
	}

	// Later runs must not move the bound past items that arrived in between.
	if err := st.MarkImported(ctx, "30MS", now); err != nil {
		t.Fatal(err)
	}
	if got := since()["30MS"]; got != done.Unix() {
		t.Errorf("a second MarkImported moved the bound to %d", got)
	}

	// An import older than the window leaves the window in charge.
	if err := st.MarkImported(ctx, "30MM", now.Add(-30*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := since()["30MM"]; got != week.Unix() {
		t.Errorf("since = %d, want the window %d", got, week.Unix())
	}

	// Re-seeding unchanged listings keeps the state; changed listings reset it.
	if _, err := st.SeedCollections(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := since()["30MS"]; !ok {
		t.Error("re-seeding unchanged listings reset the import")
	}
	if _, err := st.DB.ExecContext(ctx, `UPDATE collections SET scraper_arg='older' WHERE code='30MS'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SeedCollections(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := since()["30MS"]; ok {
		t.Error("changed listings must count as a new first import")
	}
}

// An existing deployment has no imported_at column. Its populated collections
// are past their first import and must go on reporting arrivals.
func TestMigrateImportedAt(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SeedCollections(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertCatalog(ctx, &Item{ID: "01_1", Series: "30MS", Name: "x", Status: "none"}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`ALTER TABLE collections DROP COLUMN imported_at`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	st, err = Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st.Close()
	m, err := st.NewSince(ctx, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m["30MS"]; !ok {
		t.Error("a populated collection must be treated as already imported")
	}
	if _, ok := m["30MM"]; ok {
		t.Error("an empty collection must still await its first import")
	}
}
