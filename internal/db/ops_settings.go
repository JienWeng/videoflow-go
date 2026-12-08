package db

import (
	"database/sql"
	"encoding/json"
	"time"

	"videoflow-go/internal/models"

	"github.com/google/uuid"
)

const opColumns = `id, kind, status, scene_id, output_id, project_id, error, result_json, created_at, updated_at`

func scanOp(row rowScanner) (models.Op, error) {
	var op models.Op
	var res string
	if err := row.Scan(&op.ID, &op.Kind, &op.Status, &op.SceneID, &op.OutputID, &op.ProjectID, &op.Error, &res, &op.CreatedAt, &op.UpdatedAt); err != nil {
		return op, err
	}
	op.ResultJSON = []byte(res)
	return op, nil
}

func (d *DB) CreateOp(op *models.Op) error {
	if op.ID == "" {
		op.ID = "op_" + uuid.New().String()[:8]
	}
	now := time.Now().UTC()
	op.CreatedAt = now
	op.UpdatedAt = now
	_, err := d.conn.Exec(`
		INSERT INTO ops (id, kind, status, scene_id, output_id, project_id, error, result_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, op.ID, op.Kind, op.Status, op.SceneID, op.OutputID, op.ProjectID, op.Error, jsonOr(op.ResultJSON, "{}"), now, now)
	return err
}

func (d *DB) GetOp(id string) (*models.Op, error) {
	op, err := scanOp(d.reader().QueryRow(`SELECT `+opColumns+` FROM ops WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	return &op, nil
}

func (d *DB) UpdateOp(id, status string, resultJSON json.RawMessage, errorMsg *string) error {
	_, err := d.conn.Exec("UPDATE ops SET status = ?, result_json = ?, error = ?, updated_at = ? WHERE id = ?", status, jsonOr(resultJSON, "{}"), errorMsg, time.Now().UTC(), id)
	return err
}

func (d *DB) listOpsQuery(query string, args ...any) ([]models.Op, error) {
	rows, err := d.reader().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	ops := []models.Op{}
	for rows.Next() {
		op, err := scanOp(rows)
		if err != nil {
			return nil, err
		}
		ops = append(ops, op)
	}
	return ops, rows.Err()
}

func (d *DB) ListOps(projectID string, limit int) ([]models.Op, error) {
	if limit <= 0 {
		limit = 20
	}
	return d.listOpsQuery(`SELECT `+opColumns+` FROM ops WHERE project_id = ? OR project_id IS NULL ORDER BY created_at DESC LIMIT ?`, projectID, limit)
}

func (d *DB) ListOpsFiltered(projectID, kind string, limit int) ([]models.Op, error) {
	if limit <= 0 && limit != -1 {
		limit = 20
	}
	query := "SELECT " + opColumns + " FROM ops WHERE 1=1"
	args := []interface{}{}
	if projectID != "" {
		query += " AND (project_id = ? OR project_id IS NULL)"
		args = append(args, projectID)
	}
	if kind != "" {
		query += " AND kind = ?"
		args = append(args, kind)
	}
	query += " ORDER BY created_at DESC LIMIT ?"
	args = append(args, limit)
	return d.listOpsQuery(query, args...)
}

// --- App Settings ---

func (d *DB) GetAppSetting(key string) (string, error) {
	var val string
	if err := d.reader().QueryRow("SELECT value FROM app_settings WHERE key = ?", key).Scan(&val); err != nil {
		return "", err
	}
	return val, nil
}

func (d *DB) SetAppSetting(key, val string) error {
	_, err := d.conn.Exec("INSERT INTO app_settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, val)
	return err
}

func (d *DB) SetAppSettings(values map[string]any) error {
	return d.withTx(func(tx *sql.Tx) error {
		for key, value := range values {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(`INSERT INTO app_settings(key,value)VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, string(raw)); err != nil {
				return err
			}
		}
		return nil
	})
}

// One SELECT gives a consistent route/model view while settings are switched atomically.
func (d *DB) AppSettingsSnapshot() (map[string]string, error) {
	rows, err := d.reader().Query(`SELECT key,value FROM app_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := map[string]string{}
	for rows.Next() {
		var key, value string
		if err = rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		values[key] = value
	}
	return values, rows.Err()
}

// --- Provider Secrets ---

func (d *DB) GetProviderSecret(provider string) (apiKey string, baseURL *string, fromDB bool, err error) {
	var key, url sql.NullString
	err = d.reader().QueryRow("SELECT api_key, base_url FROM provider_secrets WHERE provider = ?", provider).Scan(&key, &url)
	if err == sql.ErrNoRows {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	if url.Valid {
		b := url.String
		baseURL = &b
	}
	return key.String, baseURL, true, nil
}

func (d *DB) SetProviderSecret(provider, apiKey string, baseURL *string) error {
	now := time.Now().UTC()
	var urlVal interface{}
	if baseURL != nil && *baseURL != "" {
		urlVal = *baseURL
	}
	_, err := d.conn.Exec(`
		INSERT INTO provider_secrets (provider, api_key, base_url, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(provider) DO UPDATE SET
			api_key = CASE WHEN ? = '' AND excluded.api_key = '' THEN '' WHEN ? != '' THEN excluded.api_key ELSE provider_secrets.api_key END,
			base_url = CASE WHEN ? IS NOT NULL THEN excluded.base_url ELSE provider_secrets.base_url END,
			updated_at = excluded.updated_at
	`, provider, apiKey, urlVal, now, apiKey, apiKey, urlVal)
	return err
}

// --- Connections ---

func (d *DB) CreateConnection(c *models.Connection) error {
	c.CreatedAt = time.Now().UTC()
	_, err := d.conn.Exec(`
		INSERT INTO connections (name, label, preset, protocol, base_url, model, mode, vision, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, c.Name, c.Label, c.Preset, c.Protocol, c.BaseURL, c.Model, c.Mode, c.Vision, c.CreatedAt)
	return err
}

func (d *DB) ListConnections() ([]models.Connection, error) {
	rows, err := d.reader().Query("SELECT name, label, preset, protocol, base_url, model, mode, vision, created_at FROM connections ORDER BY created_at ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.Connection
	for rows.Next() {
		var c models.Connection
		var bUrl sql.NullString
		if err := rows.Scan(&c.Name, &c.Label, &c.Preset, &c.Protocol, &bUrl, &c.Model, &c.Mode, &c.Vision, &c.CreatedAt); err != nil {
			return nil, err
		}
		if bUrl.Valid {
			u := bUrl.String
			c.BaseURL = &u
		}
		list = append(list, c)
	}
	return list, rows.Err()
}
