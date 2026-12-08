package db

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"videoflow-go/internal/models"

	"github.com/google/uuid"
)

func (d *DB) ensureActiveProject() error {
	var count int
	if err := d.conn.QueryRow("SELECT COUNT(*) FROM projects WHERE is_active = 1").Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		var total int
		if err := d.conn.QueryRow("SELECT COUNT(*) FROM projects").Scan(&total); err != nil {
			return err
		}
		if total == 0 {
			id := "project_" + uuid.New().String()[:8]
			now := time.Now().UTC()
			if _, err := d.conn.Exec(
				"INSERT INTO projects (id, name, description, is_active, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)",
				id, "Default Project", "Default workspace", 1, now, now,
			); err != nil {
				return err
			}
			log.Printf("Created initial active project: %s", id)
		} else {
			if _, err := d.conn.Exec("UPDATE projects SET is_active = 1 WHERE rowid = (SELECT rowid FROM projects LIMIT 1)"); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *DB) GetActiveProjectID() (string, error) {
	var id string
	err := d.reader().QueryRow("SELECT id FROM projects WHERE is_active = 1 LIMIT 1").Scan(&id)
	if err != nil {
		return "", err
	}
	return id, nil
}

func (d *DB) GetActiveProject() (*models.Project, error) {
	var p models.Project
	var isAct int
	err := d.reader().QueryRow("SELECT id, name, description, is_active, created_at, updated_at FROM projects WHERE is_active = 1 LIMIT 1").
		Scan(&p.ID, &p.Name, &p.Description, &isAct, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	p.IsActive = isAct == 1
	return &p, nil
}

func (d *DB) ListProjects() ([]models.Project, error) {
	rows, err := d.reader().Query(`
 SELECT p.id, p.name, p.description, p.is_active, p.created_at, p.updated_at,
 (SELECT COUNT(*) FROM scenes WHERE project_id = p.id),
 (SELECT COUNT(*) FROM characters WHERE project_id = p.id),
 (SELECT COUNT(*) FROM assets WHERE project_id = p.id),
 COALESCE((SELECT file_path FROM assets WHERE project_id = p.id
   AND (lower(file_path) LIKE '%.png' OR lower(file_path) LIKE '%.jpg' OR lower(file_path) LIKE '%.jpeg' OR lower(file_path) LIKE '%.webp')
   ORDER BY CASE type WHEN 'storyboard' THEN 0 WHEN 'location' THEN 1 ELSE 2 END, created_at DESC LIMIT 1), '')
 FROM projects p ORDER BY p.created_at DESC
 `)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var projects []models.Project
	for rows.Next() {
		var p models.Project
		var isAct int
		var counts models.ProjectCounts
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &isAct, &p.CreatedAt, &p.UpdatedAt, &counts.Scenes, &counts.Characters, &counts.Assets, &p.Cover); err != nil {
			return nil, err
		}
		p.Counts = &counts
		p.IsActive = isAct == 1
		projects = append(projects, p)
	}
	return projects, rows.Err()
}

func (d *DB) GetProject(id string) (*models.Project, error) {
	var p models.Project
	var isAct int
	err := d.reader().QueryRow("SELECT id, name, description, is_active, created_at, updated_at FROM projects WHERE id = ?", id).
		Scan(&p.ID, &p.Name, &p.Description, &isAct, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	p.IsActive = isAct == 1
	return &p, nil
}

func (d *DB) CreateProject(name, description string) (*models.Project, error) {
	id := "project_" + uuid.New().String()[:8]
	now := time.Now().UTC()
	_, err := d.conn.Exec(
		"INSERT INTO projects (id, name, description, is_active, created_at, updated_at) VALUES (?, ?, ?, 0, ?, ?)",
		id, name, description, now, now,
	)
	if err != nil {
		return nil, err
	}
	return &models.Project{
		ID:          id,
		Name:        name,
		Description: description,
		IsActive:    false,
		CreatedAt:   now,
		UpdatedAt:   now,
	}, nil
}

func (d *DB) UpdateProject(id, name, description string) error {
	_, err := d.conn.Exec("UPDATE projects SET name = ?, description = ?, updated_at = ? WHERE id = ?", name, description, time.Now().UTC(), id)
	return err
}

var ErrProjectBusy = errors.New("project has work in progress; wait for it to finish before deleting")

func (d *DB) ProjectBusySummary(id string) string {
	var ops, renders, sessions int
	_ = d.conn.QueryRow(`SELECT
 (SELECT count(*) FROM ops WHERE project_id=? AND status='running'),
 (SELECT count(*) FROM render_jobs WHERE project_id=? AND status IN ('pending','queued','submitted','running','reconciliation_required')),
 (SELECT count(*) FROM director_sessions WHERE project_id=? AND status='running')`, id, id, id).Scan(&ops, &renders, &sessions)
	parts := []string{}
	if ops > 0 {
		parts = append(parts, fmt.Sprintf("%d background operation(s)", ops))
	}
	if renders > 0 {
		parts = append(parts, fmt.Sprintf("%d render job(s)", renders))
	}
	if sessions > 0 {
		parts = append(parts, fmt.Sprintf("%d running chat session(s)", sessions))
	}
	return strings.Join(parts, ", ")
}

func (d *DB) DeleteProject(id string) error {
	return d.withTx(func(tx *sql.Tx) error {
		var active, busy bool
		err := tx.QueryRow(`SELECT is_active,
 EXISTS(SELECT 1 FROM ops WHERE project_id=? AND status='running') OR
 EXISTS(SELECT 1 FROM render_jobs WHERE project_id=? AND status IN ('pending','queued','submitted','running','reconciliation_required')) OR
 EXISTS(SELECT 1 FROM director_sessions WHERE project_id=? AND status='running')
 FROM projects WHERE id=?`, id, id, id, id).Scan(&active, &busy)
		if err != nil {
			return err
		}
		if busy {
			return ErrProjectBusy
		}
		for _, query := range []string{"DELETE FROM ops WHERE project_id=?", "DELETE FROM projects WHERE id=?"} {
			if _, err = tx.Exec(query, id); err != nil {
				return err
			}
		}
		if active {
			res, err := tx.Exec(`UPDATE projects SET is_active=1 WHERE id=(SELECT id FROM projects ORDER BY updated_at DESC,id LIMIT 1)`)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				now := time.Now().UTC()
				if _, err = tx.Exec(`INSERT INTO projects(id,name,description,is_active,created_at,updated_at) VALUES(?, 'Default Project','Default workspace',1,?,?)`, "project_"+uuid.New().String()[:8], now, now); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (d *DB) ActivateProject(id string) error {
	return d.withTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE projects SET is_active = 0"); err != nil {
			return err
		}
		res, err := tx.Exec("UPDATE projects SET is_active = 1, updated_at = ? WHERE id = ?", time.Now().UTC(), id)
		if err != nil {
			return err
		}
		rows, err := res.RowsAffected()
		if err != nil || rows == 0 {
			return fmt.Errorf("project not found: %s", id)
		}
		return nil
	})
}
