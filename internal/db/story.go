package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"videoflow-go/internal/models"

	"github.com/google/uuid"
)

const sceneColumns = `id, project_id, script_id, scene_order, title, summary, duration, aspect_ratio, character_ids_json, asset_ids_json, scene_json, created_at, updated_at`

func scanScene(row rowScanner) (models.Scene, error) {
	var s models.Scene
	var cids, aids, sjson string
	if err := row.Scan(
		&s.ID, &s.ProjectID, &s.ScriptID, &s.SceneOrder, &s.Title, &s.Summary, &s.Duration,
		&s.AspectRatio, &cids, &aids, &sjson, &s.CreatedAt, &s.UpdatedAt,
	); err != nil {
		return s, err
	}
	s.CharacterIDsJSON = []byte(cids)
	s.AssetIDsJSON = []byte(aids)
	s.SceneJSON = []byte(sjson)
	return s, nil
}

func (d *DB) ListScenes(projectID string) ([]models.Scene, error) {
	rows, err := d.reader().Query(`SELECT `+sceneColumns+` FROM scenes WHERE project_id = ? ORDER BY scene_order ASC, created_at ASC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var scenes []models.Scene
	for rows.Next() {
		s, err := scanScene(rows)
		if err != nil {
			return nil, err
		}
		scenes = append(scenes, s)
	}
	return scenes, rows.Err()
}

func (d *DB) GetScene(id string) (*models.Scene, error) {
	s, err := scanScene(d.reader().QueryRow(`SELECT `+sceneColumns+` FROM scenes WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (d *DB) CreateScene(s *models.Scene) error { return insertScene(d.conn, s) }

func insertScene(conn sqlExecutor, s *models.Scene) error {
	if s.ID == "" {
		s.ID = "scene_" + uuid.New().String()[:8]
	}
	now := time.Now().UTC()
	s.CreatedAt = now
	s.UpdatedAt = now
	_, err := conn.Exec(`
		INSERT INTO scenes (id, project_id, script_id, scene_order, title, summary, duration, aspect_ratio, character_ids_json, asset_ids_json, scene_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, s.ID, s.ProjectID, s.ScriptID, s.SceneOrder, s.Title, s.Summary, s.Duration, s.AspectRatio, jsonOr(s.CharacterIDsJSON, "[]"), jsonOr(s.AssetIDsJSON, "[]"), jsonOr(s.SceneJSON, "{}"), now, now)
	return err
}

func (d *DB) UpdateScene(s *models.Scene) error {
	expected := s.UpdatedAt
	now := time.Now().UTC()
	s.UpdatedAt = now
	result, err := d.conn.Exec(`
		UPDATE scenes
		SET script_id = ?, title = ?, summary = ?, duration = ?, aspect_ratio = ?, scene_order = ?, character_ids_json = ?, asset_ids_json = ?, scene_json = ?, updated_at = ?
		WHERE id = ? AND updated_at = ?
	`, s.ScriptID, s.Title, s.Summary, s.Duration, s.AspectRatio, s.SceneOrder, jsonOr(s.CharacterIDsJSON, "[]"), jsonOr(s.AssetIDsJSON, "[]"), jsonOr(s.SceneJSON, "{}"), now, s.ID, expected)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return fmt.Errorf("record changed during this operation; reload before retrying")
	}
	return nil
}

func (d *DB) DeleteScene(id string) error {
	d.syncCostsFor("scenes", id)
	return d.withTx(func(tx *sql.Tx) error {
		var projectID sql.NullString
		_ = tx.QueryRow("SELECT project_id FROM scenes WHERE id = ?", id).Scan(&projectID)
		res, err := tx.Exec("DELETE FROM scenes WHERE id = ?", id)
		if err != nil {
			return err
		}
		if projectID.Valid && projectID.String != "" {
			if n, _ := res.RowsAffected(); n > 0 {
				_, _ = tx.Exec(
					`DELETE FROM project_decisions WHERE project_id = ? AND key IN (?, ?)`,
					projectID.String, "visual_retry:"+id, "real_people_retry:"+id,
				)
			}
		}
		return nil
	})
}

// ReorderScenes updates scene_order values in projectID according to orderedIDs, keeping
// any omitted scenes (such as other episodes) in their existing relative positions.
func (d *DB) ReorderScenes(projectID string, orderedIDs []string) error {
	if len(orderedIDs) < 2 {
		return fmt.Errorf("at least 2 scene IDs are required to reorder")
	}
	want := make(map[string]bool, len(orderedIDs))
	for _, id := range orderedIDs {
		if id == "" || want[id] {
			return fmt.Errorf("invalid or duplicate scene ID %q", id)
		}
		want[id] = true
	}
	return d.withTx(func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id FROM scenes WHERE project_id = ? ORDER BY scene_order ASC, created_at ASC, id ASC`, projectID)
		if err != nil {
			return err
		}
		var existing []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			existing = append(existing, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		known := make(map[string]bool, len(existing))
		var slots []int
		for i, id := range existing {
			known[id] = true
			if want[id] {
				slots = append(slots, i)
			}
		}
		for _, id := range orderedIDs {
			if !known[id] {
				return fmt.Errorf("scene %q not found in project", id)
			}
		}
		reordered := append([]string(nil), existing...)
		for k, id := range orderedIDs {
			reordered[slots[k]] = id
		}
		now := time.Now().UTC()
		for order, id := range reordered {
			if _, err := tx.Exec(`UPDATE scenes SET scene_order = ?, updated_at = ? WHERE id = ? AND project_id = ?`, order, now, id, projectID); err != nil {
				return err
			}
		}
		return nil
	})
}

// --- Shots ---

const shotColumns = `id, scene_id, shot_order, duration, prompt, camera, movement, asset_ids_json, shot_json, created_at, updated_at`

func scanShot(row rowScanner) (models.Shot, error) {
	var s models.Shot
	var aids, sjson string
	if err := row.Scan(
		&s.ID, &s.SceneID, &s.ShotOrder, &s.Duration, &s.Prompt, &s.Camera, &s.Movement,
		&aids, &sjson, &s.CreatedAt, &s.UpdatedAt,
	); err != nil {
		return s, err
	}
	s.AssetIDsJSON = []byte(aids)
	s.ShotJSON = []byte(sjson)
	return s, nil
}

func (d *DB) ListShots(sceneID string) ([]models.Shot, error) {
	rows, err := d.reader().Query(`SELECT `+shotColumns+` FROM shots WHERE scene_id = ? ORDER BY shot_order ASC, created_at ASC`, sceneID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var shots []models.Shot
	for rows.Next() {
		s, err := scanShot(rows)
		if err != nil {
			return nil, err
		}
		shots = append(shots, s)
	}
	return shots, rows.Err()
}

// ListProjectShots returns all shots across every scene of projectID in a single query.
func (d *DB) ListProjectShots(projectID string) ([]models.Shot, error) {
	rows, err := d.reader().Query(`
		SELECT sh.id, sh.scene_id, sh.shot_order, sh.duration, sh.prompt, sh.camera, sh.movement, sh.asset_ids_json, sh.shot_json, sh.created_at, sh.updated_at
		FROM shots sh
		JOIN scenes sc ON sc.id = sh.scene_id
		WHERE sc.project_id = ?
		ORDER BY sh.scene_id ASC, sh.shot_order ASC, sh.created_at ASC
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var shots []models.Shot
	for rows.Next() {
		s, err := scanShot(rows)
		if err != nil {
			return nil, err
		}
		shots = append(shots, s)
	}
	return shots, rows.Err()
}

func (d *DB) GetShot(id string) (*models.Shot, error) {
	s, err := scanShot(d.reader().QueryRow(`SELECT `+shotColumns+` FROM shots WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (d *DB) CreateShot(s *models.Shot) error {
	return d.withTx(func(tx *sql.Tx) error {
		if err := insertShot(tx, s); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE scenes SET updated_at=? WHERE id=?", time.Now().UTC(), s.SceneID)
		return err
	})
}

func insertShot(conn sqlExecutor, s *models.Shot) error {
	if s.ID == "" {
		s.ID = "shot_" + uuid.New().String()[:8]
	}
	now := time.Now().UTC()
	s.CreatedAt = now
	s.UpdatedAt = now
	_, err := conn.Exec(`
		INSERT INTO shots (id, scene_id, shot_order, duration, prompt, camera, movement, asset_ids_json, shot_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, s.ID, s.SceneID, s.ShotOrder, s.Duration, s.Prompt, s.Camera, s.Movement, jsonOr(s.AssetIDsJSON, "[]"), jsonOr(s.ShotJSON, "{}"), now, now)
	return err
}

func (d *DB) UpdateShot(s *models.Shot) error {
	now := time.Now().UTC()
	if err := d.withTx(func(tx *sql.Tx) error {
		result, err := tx.Exec(`UPDATE shots SET scene_id=?,prompt=?,duration=?,camera=?,movement=?,shot_order=?,asset_ids_json=?,shot_json=?,updated_at=? WHERE id=? AND updated_at=?`, s.SceneID, s.Prompt, s.Duration, s.Camera, s.Movement, s.ShotOrder, jsonOr(s.AssetIDsJSON, "[]"), jsonOr(s.ShotJSON, "{}"), now, s.ID, s.UpdatedAt)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return fmt.Errorf("shot changed; reload before saving")
		}
		_, err = tx.Exec(`UPDATE scenes SET updated_at=? WHERE id=?`, now, s.SceneID)
		return err
	}); err != nil {
		return err
	}
	s.UpdatedAt = now
	return nil
}

func (d *DB) DeleteShot(id string) error {
	return d.withTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE scenes SET updated_at=? WHERE id=(SELECT scene_id FROM shots WHERE id=?)`, time.Now().UTC(), id); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM shots WHERE id=?`, id)
		return err
	})
}

func (d *DB) ReorderShots(sceneID string, orderedIDs []string) error {
	seen := make(map[string]bool, len(orderedIDs))
	for _, id := range orderedIDs {
		if id == "" || seen[id] {
			return fmt.Errorf("invalid or duplicate shot ID %q", id)
		}
		seen[id] = true
	}
	return d.withTx(func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id FROM shots WHERE scene_id = ? ORDER BY shot_order ASC, created_at ASC, id ASC`, sceneID)
		if err != nil {
			return err
		}
		var existing []string
		existingSet := make(map[string]bool)
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			existing = append(existing, id)
			existingSet[id] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, id := range orderedIDs {
			if !existingSet[id] {
				return fmt.Errorf("shot %q does not belong to scene %q", id, sceneID)
			}
		}
		fullOrder := make([]string, 0, len(existing))
		fullOrder = append(fullOrder, orderedIDs...)
		for _, id := range existing {
			if !seen[id] {
				fullOrder = append(fullOrder, id)
			}
		}
		now := time.Now().UTC()
		for i, id := range fullOrder {
			if _, err := tx.Exec("UPDATE shots SET shot_order = ?, updated_at = ? WHERE id = ? AND scene_id = ?", i, now, id, sceneID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`UPDATE scenes SET updated_at=? WHERE id=?`, now, sceneID)
		return err
	})
}

func (d *DB) AttachShotAsset(shotID, assetID string) error {
	shot, err := d.GetShot(shotID)
	if err != nil {
		return err
	}
	assetIDs := models.IDList(shot.AssetIDsJSON)
	for _, aid := range assetIDs {
		if aid == assetID {
			return nil
		}
	}
	assetIDs = append(assetIDs, assetID)
	shot.AssetIDsJSON, _ = json.Marshal(assetIDs)
	return d.UpdateShot(shot)
}

func (d *DB) DetachShotAsset(shotID, assetID string) error {
	shot, err := d.GetShot(shotID)
	if err != nil {
		return err
	}
	assetIDs := models.IDList(shot.AssetIDsJSON)
	filtered := make([]string, 0, len(assetIDs))
	for _, aid := range assetIDs {
		if aid != assetID {
			filtered = append(filtered, aid)
		}
	}
	shot.AssetIDsJSON, _ = json.Marshal(filtered)
	return d.UpdateShot(shot)
}

// --- Scripts ---

func (d *DB) ListScripts(projectID string) ([]models.Script, error) {
	rows, err := d.reader().Query("SELECT id, project_id, idea, title, summary, draft_json, created_at, updated_at FROM scripts WHERE project_id = ? ORDER BY created_at DESC", projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var scripts []models.Script
	for rows.Next() {
		var s models.Script
		var draft string
		if err := rows.Scan(&s.ID, &s.ProjectID, &s.Idea, &s.Title, &s.Summary, &draft, &s.CreatedAt, &s.UpdatedAt); err != nil {
			return nil, err
		}
		s.DraftJSON = []byte(draft)
		scripts = append(scripts, s)
	}
	return scripts, rows.Err()
}

func (d *DB) CreateScript(s *models.Script) error { return insertScript(d.conn, s) }

func (d *DB) GetScript(id string) (*models.Script, error) {
	var s models.Script
	var draft string
	err := d.reader().QueryRow(
		"SELECT id, project_id, idea, title, summary, draft_json, created_at, updated_at FROM scripts WHERE id = ?",
		id,
	).Scan(&s.ID, &s.ProjectID, &s.Idea, &s.Title, &s.Summary, &draft, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return nil, err
	}
	s.DraftJSON = []byte(draft)
	return &s, nil
}

func (d *DB) UpdateScriptTitle(projectID, id, title string) (*models.Script, error) {
	now := time.Now().UTC()
	res, err := d.conn.Exec(
		`UPDATE scripts SET title = ?, updated_at = ? WHERE id = ? AND project_id = ?`,
		title, now, id, projectID,
	)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, sql.ErrNoRows
	}
	return d.GetScript(id)
}

func (d *DB) UpdateScript(projectID, id string, title, idea, summary *string, draftJSON []byte) (*models.Script, error) {
	cur, err := d.GetScript(id)
	if err != nil {
		return nil, err
	}
	if cur.ProjectID == nil || *cur.ProjectID != projectID {
		return nil, sql.ErrNoRows
	}
	if title != nil {
		cur.Title = *title
	}
	if idea != nil {
		cur.Idea = *idea
	}
	if summary != nil {
		cur.Summary = *summary
	}
	if len(draftJSON) > 0 {
		cur.DraftJSON = draftJSON
	}
	now := time.Now().UTC()
	res, err := d.conn.Exec(
		`UPDATE scripts SET title = ?, idea = ?, summary = ?, draft_json = ?, updated_at = ? WHERE id = ? AND project_id = ?`,
		cur.Title, cur.Idea, cur.Summary, jsonOr(cur.DraftJSON, "{}"), now, id, projectID,
	)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, sql.ErrNoRows
	}
	return d.GetScript(id)
}

func (d *DB) DeleteScript(projectID, id string, deleteScenes bool) (int, error) {
	if deleteScenes {
		_ = d.SyncCosts(projectID)
	}
	tx, err := d.conn.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var exists string
	if err = tx.QueryRow(`SELECT id FROM scripts WHERE id = ? AND project_id = ?`, id, projectID).Scan(&exists); err != nil {
		return 0, err
	}
	deletedScenes := 0
	if deleteScenes {
		res, err := tx.Exec(`DELETE FROM scenes WHERE project_id = ? AND script_id = ?`, projectID, id)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			deletedScenes = int(n)
		}
	} else {
		if _, err := tx.Exec(`UPDATE scenes SET script_id = NULL WHERE project_id = ? AND script_id = ?`, projectID, id); err != nil {
			return 0, err
		}
	}
	if _, err = tx.Exec(`DELETE FROM scripts WHERE id = ? AND project_id = ?`, id, projectID); err != nil {
		return 0, err
	}
	return deletedScenes, tx.Commit()
}

// SetScriptSoundPlan keeps a story's sound plan in its draft under "sound_plan". The
// story's other fields and its updated time are left as they are.
func (d *DB) SetScriptSoundPlan(id string, plan []byte) error {
	result, err := d.conn.Exec(`UPDATE scripts SET draft_json=json_set(CASE WHEN json_valid(draft_json) THEN draft_json ELSE '{}' END,'$.sound_plan',json(?)) WHERE id=?`, string(plan), id)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func insertScript(conn sqlExecutor, s *models.Script) error {
	if s.ID == "" {
		s.ID = "script_" + uuid.New().String()[:8]
	}
	now := time.Now().UTC()
	s.CreatedAt = now
	s.UpdatedAt = now
	_, err := conn.Exec(
		"INSERT INTO scripts (id, project_id, idea, title, summary, draft_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		s.ID, s.ProjectID, s.Idea, s.Title, s.Summary, jsonOr(s.DraftJSON, "{}"), now, now,
	)
	return err
}

// --- Style Guides ---

func (d *DB) GetStyleGuide(projectID string) (*models.StyleGuide, error) {
	var s models.StyleGuide
	err := d.reader().QueryRow(`
		SELECT id, project_id, name, style_prompt, palette, lighting, audience, tone, created_at, updated_at
		FROM style_guides WHERE project_id = ? LIMIT 1
	`, projectID).Scan(&s.ID, &s.ProjectID, &s.Name, &s.StylePrompt, &s.Palette, &s.Lighting, &s.Audience, &s.Tone, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (d *DB) UpsertStyleGuide(s *models.StyleGuide) error {
	if s.ProjectID == nil {
		return fmt.Errorf("style project is required")
	}
	if s.ID != "" {
		var owner string
		err := d.conn.QueryRow(`SELECT project_id FROM style_guides WHERE id=?`, s.ID).Scan(&owner)
		if err == nil && owner != *s.ProjectID {
			return fmt.Errorf("style belongs to another project")
		}
	}
	if existing, err := d.GetStyleGuide(*s.ProjectID); err == nil {
		s.ID = existing.ID
		s.CreatedAt = existing.CreatedAt
	}
	return upsertStyleGuide(d.conn, s)
}

func upsertStyleGuide(conn sqlExecutor, s *models.StyleGuide) error {
	now := time.Now().UTC()
	if s.ID == "" {
		s.ID = "style_" + uuid.New().String()[:8]
		s.CreatedAt = now
	}
	s.UpdatedAt = now

	_, err := conn.Exec(`
		INSERT INTO style_guides (id, project_id, name, style_prompt, palette, lighting, audience, tone, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			style_prompt = excluded.style_prompt,
			palette = excluded.palette,
			lighting = excluded.lighting,
			audience = excluded.audience,
			tone = excluded.tone,
			updated_at = excluded.updated_at
	`, s.ID, s.ProjectID, s.Name, s.StylePrompt, s.Palette, s.Lighting, s.Audience, s.Tone, s.CreatedAt, s.UpdatedAt)
	return err
}

// --- Revisions ---

func scanRevision(row rowScanner) (models.Revision, error) {
	var r models.Revision
	var snap string
	if err := row.Scan(&r.ID, &r.EntityType, &r.EntityID, &snap, &r.CreatedAt); err != nil {
		return r, err
	}
	r.SnapshotJSON = []byte(snap)
	return r, nil
}

func (d *DB) CreateRevision(entityType, entityID string, snapshot []byte) (*models.Revision, error) {
	id := "rev_" + uuid.New().String()[:8]
	now := time.Now().UTC()
	rev := &models.Revision{
		ID:           id,
		EntityType:   entityType,
		EntityID:     entityID,
		SnapshotJSON: snapshot,
		CreatedAt:    now,
	}
	_, err := d.conn.Exec(`
		INSERT INTO revisions (id, entity_type, entity_id, snapshot_json, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, rev.ID, rev.EntityType, rev.EntityID, string(rev.SnapshotJSON), rev.CreatedAt)
	if err != nil {
		return nil, err
	}
	return rev, nil
}

func (d *DB) ListRevisions(entityType, entityID string) ([]models.Revision, error) {
	rows, err := d.conn.Query(`
		SELECT id, entity_type, entity_id, snapshot_json, created_at
		FROM revisions
		WHERE entity_type = ? AND entity_id = ?
		ORDER BY created_at DESC
		LIMIT 20
	`, entityType, entityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.Revision
	for rows.Next() {
		r, err := scanRevision(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

func (d *DB) GetRevision(id string) (*models.Revision, error) {
	r, err := scanRevision(d.conn.QueryRow("SELECT id, entity_type, entity_id, snapshot_json, created_at FROM revisions WHERE id = ?", id))
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (d *DB) ListRecentRevisions(limit int) ([]models.Revision, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := d.conn.Query(`
		SELECT id, entity_type, entity_id, snapshot_json, created_at
		FROM revisions
		ORDER BY created_at DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []models.Revision
	for rows.Next() {
		r, err := scanRevision(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}
