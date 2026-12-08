package roomdb

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
)

var ErrSchema = errors.New("room database schema initialization failed")

// Each entry upgrades the schema to the version given by its index plus one.
var migrations = [...]string{
	`CREATE TABLE room_snapshots (
  game TEXT NOT NULL,
  code TEXT NOT NULL,
  expires INTEGER NOT NULL,
  payload BLOB NOT NULL,
  PRIMARY KEY (game, code)
 ); CREATE INDEX room_expiry ON room_snapshots(game, expires);`,
}

func (s *Store) prepareSchema(steps []string) error {
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > len(steps) {
		return fmt.Errorf("unsupported schema version %d (latest supported: %d)", version, len(steps))
	}
	if version == 0 {
		// Version 1 is the baseline. Reset unversioned files while holding the process lock.
		if err := s.resetSQLite(); err != nil {
			return err
		}
	}
	err := applyMigrations(s.db, version, steps)
	if err == nil || version == 0 || os.Getenv("MIGRATE_FAIL_RESET_DB") != "1" {
		return err
	}
	if resetErr := s.resetSQLite(); resetErr != nil {
		return errors.Join(err, fmt.Errorf("reset database after migration failure: %w", resetErr))
	}
	if rebuildErr := applyMigrations(s.db, 0, steps); rebuildErr != nil {
		return errors.Join(err, fmt.Errorf("rebuild database after migration failure: %w", rebuildErr))
	}
	return nil
}

func (s *Store) resetSQLite() error {
	if err := s.db.Close(); err != nil {
		return err
	}
	s.db = nil
	for _, suffix := range []string{"-shm", "-wal", "-journal", ""} {
		if err := os.Remove(s.path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	db, err := openSQLite(s.path)
	if err != nil {
		return err
	}
	s.db = db
	return nil
}

func applyMigrations(db *sql.DB, version int, steps []string) error {
	for index := version; index < len(steps); index++ {
		if err := migrate(db, index+1, steps[index]); err != nil {
			return fmt.Errorf("migrate to version %d: %w", index+1, err)
		}
	}
	return nil
}

func migrate(db *sql.DB, version int, statements string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(statements); err != nil {
		return err
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
		return err
	}
	return tx.Commit()
}
