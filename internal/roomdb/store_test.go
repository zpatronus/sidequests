package roomdb

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestMaintenanceSweepsWithoutRequests(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "rooms.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now()
	if err := store.Save("magic", "expired", now, map[string]string{"secret": "old"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save("magic", "active", now.Add(time.Minute), map[string]string{"secret": "new"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sweep := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		Maintain(ctx, time.Millisecond, func() { sweep <- store.Sweep("magic", now); cancel() }, nil)
	}()
	select {
	case err := <-sweep:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cleanup did not run")
	}
	<-done
	var expired, active int
	if err := store.db.QueryRow("SELECT count(*) FROM room_snapshots WHERE code='expired'").Scan(&expired); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow("SELECT count(*) FROM room_snapshots WHERE code='active'").Scan(&active); err != nil {
		t.Fatal(err)
	}
	if expired != 0 || active != 1 {
		t.Fatalf("expired rows=%d, active rows=%d", expired, active)
	}
}

func TestVersionedStoreStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rooms.sqlite3")
	legacy, err := openSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec("CREATE TABLE legacy (value TEXT); INSERT INTO legacy VALUES ('old')"); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if store != nil {
			store.Close()
		}
	}()
	var version, legacyTables int
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(migrations) {
		t.Fatalf("schema version = %d, err = %v", version, err)
	}
	if err := store.db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='legacy'").Scan(&legacyTables); err != nil || legacyTables != 0 {
		t.Fatalf("legacy tables = %d, err = %v", legacyTables, err)
	}
	if err := store.Save("magic", "active", time.Now().Add(time.Hour), "saved"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := store.db.QueryRow("SELECT count(*) FROM room_snapshots").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("saved rooms = %d, err = %v", rows, err)
	}
	if err := migrate(store.db, version+1, "CREATE TABLE incomplete (id INTEGER); invalid sql"); err == nil {
		t.Fatal("invalid migration succeeded")
	}
	if err := store.db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='incomplete'").Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("failed migration left tables = %d, err = %v", rows, err)
	}
	if err := migrate(store.db, version+1, "CREATE TABLE future (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if !errors.Is(err, ErrSchema) {
		t.Fatalf("expected newer schema to be rejected, got %v", err)
	}
}

func TestMigrationFailureResetRequiresOptIn(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "rooms.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.db.Exec("CREATE TABLE added_in_v2 (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	steps := append([]string(nil), migrations[:]...)
	steps = append(steps, "CREATE TABLE added_in_v2 (id INTEGER)", "ALTER TABLE added_in_v2 ADD COLUMN label TEXT")
	for _, setting := range []string{"", "true"} {
		t.Setenv("MIGRATE_FAIL_RESET_DB", setting)
		if err := store.prepareSchema(steps); err == nil {
			t.Fatalf("upgrade with setting %q did not stop", setting)
		}
		var version int
		if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(migrations) {
			t.Fatalf("failed upgrade changed version to %d: %v", version, err)
		}
	}
	t.Setenv("MIGRATE_FAIL_RESET_DB", "1")
	if err := store.prepareSchema(steps); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(steps) {
		t.Fatalf("rebuild version = %d, err = %v", version, err)
	}
}
