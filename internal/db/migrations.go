package db

import (
	"database/sql"
	"fmt"
)

// Schema changes made after the tables above were first created are numbered steps here.
// The database records the last step it has run (SQLite's user_version), so each runs
// once, in order, in its own transaction. To change the schema, append a step; never
// edit or reorder one that has shipped.
var migrations = []func(tx *sql.Tx) error{
	// 1: per-agent model settings were removed; the table is no longer read or written.
	func(tx *sql.Tx) error {
		_, err := tx.Exec(`DROP TABLE IF EXISTS agent_settings`)
		return err
	},
	// 2: the project's decision log, what the assistant must not ask again (decisions.go).
	func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS project_decisions(
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 key TEXT NOT NULL,
 value TEXT NOT NULL,
 source TEXT NOT NULL CHECK(source IN ('user','assistant')),
 created_at TEXT NOT NULL,
 PRIMARY KEY(project_id,key))`)
		return err
	},
}

func (d *DB) runMigrations() error {
	var version int
	if err := d.conn.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("this database is from a newer version of the app (schema %d, this app knows %d)", version, len(migrations))
	}
	for i := version; i < len(migrations); i++ {
		if err := d.withTx(func(tx *sql.Tx) error {
			if err := migrations[i](tx); err != nil {
				return err
			}
			// PRAGMA does not take bound values; i+1 is an integer we control.
			_, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1))
			return err
		}); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
	}
	return nil
}

// migrateLegacySchema adds columns missing on pre-existing databases and runs
// idempotent one-time setting backfills.
func (d *DB) migrateLegacySchema() error {
	for _, col := range []struct{ table, name string }{
		{"render_jobs", "provider_endpoint"},
		{"director_sessions", "model"},
		{"director_sessions", "effort"},
		{"generation_requests", "method"},
		{"generation_requests", "path"},
		{"generation_requests", "project_id"},
	} {
		var present int
		if err := d.conn.QueryRow(`SELECT count(*) FROM pragma_table_info('`+col.table+`') WHERE name=?`, col.name).Scan(&present); err != nil {
			return err
		}
		if present == 0 {
			if _, err := d.conn.Exec(`ALTER TABLE ` + col.table + ` ADD COLUMN ` + col.name + ` TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
		}
	}
	var authCol int
	if err := d.conn.QueryRow(`SELECT count(*) FROM pragma_table_info('characters') WHERE name='authorized_talent'`).Scan(&authCol); err != nil {
		return err
	}
	if authCol == 0 {
		if _, err := d.conn.Exec(`ALTER TABLE characters ADD COLUMN authorized_talent INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	return d.backfillMediaProviderDefaults()
}

func (d *DB) backfillMediaProviderDefaults() error {
	marker, _ := d.GetAppSetting("media_provider_defaults_v1")
	if marker == "true" {
		return nil
	}
	return d.withTx(func(tx *sql.Tx) error {
		for _, kind := range []string{"image", "video"} {
			var raw string
			err := tx.QueryRow(`SELECT value FROM app_settings WHERE key=?`, kind+"_model").Scan(&raw)
			if err != nil && err != sql.ErrNoRows {
				return err
			}
			if kind == "image" && raw == "" {
				err = tx.QueryRow(`SELECT value FROM app_settings WHERE key='ref_image_model'`).Scan(&raw)
				if err != nil && err != sql.ErrNoRows {
					return err
				}
			}
			if raw != "" {
				if _, err = tx.Exec(`INSERT OR IGNORE INTO app_settings(key,value)VALUES(?,?)`, "default_"+kind+"_provider", `"openrouter"`); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(`INSERT INTO app_settings(key,value)VALUES('media_provider_defaults_v1','true') ON CONFLICT(key) DO UPDATE SET value='true'`)
		return err
	})
}
