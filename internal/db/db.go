package db

import (
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	_ "modernc.org/sqlite"
)

type DB struct {
	conn *sql.DB
	read *sql.DB
}

type sqlExecutor interface {
	Exec(string, ...any) (sql.Result, error)
}

type rowScanner interface {
	Scan(dest ...any) error
}

func Open(databasePath string) (*DB, error) {
	conn, err := sql.Open("sqlite", databasePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	// SQLite permits one writer; keep all operations on the connection whose
	// busy timeout and foreign-key pragmas are initialized below. New pooled
	// connections otherwise inherit neither setting and fail concurrent writes.
	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = NORMAL;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA foreign_keys = ON;",
	}
	for _, p := range pragmas {
		if _, err := conn.Exec(p); err != nil {
			return nil, fmt.Errorf("failed pragma %s: %w", p, err)
		}
	}

	d := &DB{conn: conn}
	if err := d.migrate(); err != nil {
		return nil, fmt.Errorf("migration failed: %w", err)
	}
	if err := d.migrateLegacySchema(); err != nil {
		return nil, err
	}
	if err := d.recoverDirectorWorkflow(); err != nil {
		return nil, err
	}
	if err := d.runMigrations(); err != nil {
		return nil, fmt.Errorf("migration failed: %w", err)
	}
	if err := d.ensureActiveProject(); err != nil {
		return nil, fmt.Errorf("ensure active project failed: %w", err)
	}
	d.read = openReadPool(databasePath, conn)
	return d, nil
}

func openReadPool(databasePath string, fallback *sql.DB) *sql.DB {
	if databasePath == "" || databasePath == ":memory:" || strings.Contains(databasePath, "mode=memory") {
		return fallback
	}
	dsn := databasePath
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	} else if !strings.HasPrefix(dsn, "file:") {
		if absPath, err := filepath.Abs(databasePath); err == nil {
			dsn = (&url.URL{Scheme: "file", Path: filepath.ToSlash(absPath)}).String()
		}
	}
	dsn += sep + "_pragma=busy_timeout(5000)&_pragma=query_only(ON)&_pragma=journal_mode(WAL)"
	rc, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fallback
	}
	rc.SetMaxOpenConns(4)
	rc.SetMaxIdleConns(4)
	if err := rc.Ping(); err != nil {
		_ = rc.Close()
		return fallback
	}
	return rc
}

func (d *DB) reader() *sql.DB {
	if d != nil && d.read != nil {
		return d.read
	}
	return d.conn
}

func (d *DB) Ping() error {
	if d == nil || d.conn == nil {
		return fmt.Errorf("database not initialized")
	}
	if err := d.reader().Ping(); err != nil {
		return err
	}
	var one int
	return d.reader().QueryRow("SELECT 1").Scan(&one)
}

func (d *DB) Close() error {
	if d.read != nil && d.read != d.conn {
		_ = d.read.Close()
	}
	return d.conn.Close()
}

// migrate creates tables and indexes that are missing; see baseSchema.
func (d *DB) migrate() error {
	for _, tables := range baseSchema {
		if _, err := d.conn.Exec(tables); err != nil {
			return err
		}
	}
	return nil
}

// withTx runs fn inside a database transaction, rolling back automatically on error.
func (d *DB) withTx(fn func(*sql.Tx) error) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func jsonOr(raw []byte, fallback string) string {
	if len(raw) == 0 {
		return fallback
	}
	return string(raw)
}

// Prompts keep internal IDs for generation; canvas labels show readable text only.
var internalIDMention = regexp.MustCompile(`\s*\((?:char|asset|scene|shot)_[0-9a-f]{6,}\)`)

func displayPrompt(prompt string) string { return internalIDMention.ReplaceAllString(prompt, "") }
