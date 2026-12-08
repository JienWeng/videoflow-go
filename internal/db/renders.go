package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"videoflow-go/internal/models"

	"github.com/google/uuid"
)

var ErrRenderJobActive = errors.New("cannot delete an active or unresolved render")

const renderJobColumns = `id, project_id, scene_id, shot_id, provider, model, provider_endpoint, provider_job_id, status, stage, progress, request_json, response_json, error, created_at, updated_at`

func scanRenderJob(row rowScanner) (models.RenderJob, error) {
	var j models.RenderJob
	var req, resp string
	if err := row.Scan(
		&j.ID, &j.ProjectID, &j.SceneID, &j.ShotID, &j.Provider, &j.Model, &j.ProviderEndpoint, &j.ProviderJobID,
		&j.Status, &j.Stage, &j.Progress, &req, &resp, &j.Error, &j.CreatedAt, &j.UpdatedAt,
	); err != nil {
		return j, err
	}
	j.RequestJSON = []byte(req)
	j.ResponseJSON = []byte(resp)
	return j, nil
}

func (d *DB) listRenderJobsQuery(query string, args ...any) ([]models.RenderJob, error) {
	rows, err := d.reader().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var jobs []models.RenderJob
	for rows.Next() {
		j, err := scanRenderJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (d *DB) GetRenderJob(id string) (*models.RenderJob, error) {
	j, err := scanRenderJob(d.reader().QueryRow(`SELECT `+renderJobColumns+` FROM render_jobs WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func (d *DB) ListRenderJobs(projectID string) ([]models.RenderJob, error) {
	return d.listRenderJobsQuery(`SELECT `+renderJobColumns+` FROM render_jobs WHERE project_id = ? ORDER BY created_at DESC`, projectID)
}

func (d *DB) CreateRenderJob(j *models.RenderJob) error { return insertRenderJob(d.conn, j) }

func insertRenderJob(conn sqlExecutor, j *models.RenderJob) error {
	if j.ID == "" {
		j.ID = "job_" + uuid.New().String()[:8]
	}
	now := time.Now().UTC()
	j.CreatedAt = now
	j.UpdatedAt = now
	_, err := conn.Exec(`
		INSERT INTO render_jobs (id, project_id, scene_id, shot_id, provider, model, provider_endpoint, provider_job_id, status, stage, progress, request_json, response_json, error, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, j.ID, j.ProjectID, j.SceneID, j.ShotID, j.Provider, j.Model, j.ProviderEndpoint, j.ProviderJobID, j.Status, j.Stage, j.Progress, jsonOr(j.RequestJSON, "{}"), jsonOr(j.ResponseJSON, "{}"), j.Error, now, now)
	return err
}

func (d *DB) UpdateRenderJob(j *models.RenderJob) error {
	now := time.Now().UTC()
	j.UpdatedAt = now
	_, err := d.conn.Exec(`
		UPDATE render_jobs
		SET status = ?, stage = ?, progress = ?, provider_job_id = ?, response_json = ?, error = ?, model = ?, provider = ?, provider_endpoint = ?, request_json = ?, updated_at = ?
		WHERE id = ?
	`, j.Status, j.Stage, j.Progress, j.ProviderJobID, string(j.ResponseJSON), j.Error, j.Model, j.Provider, j.ProviderEndpoint, string(j.RequestJSON), now, j.ID)
	return err
}

// UpdateRenderJobIfNotCanceled persists worker progress/results without overwriting a
// render job that has already been marked canceled.
func (d *DB) UpdateRenderJobIfNotCanceled(j *models.RenderJob) (bool, error) {
	now := time.Now().UTC()
	j.UpdatedAt = now
	result, err := d.conn.Exec(`
		UPDATE render_jobs
		SET status = ?, stage = ?, progress = ?, provider_job_id = ?, response_json = ?, error = ?, model = ?, provider = ?, provider_endpoint = ?, request_json = ?, updated_at = ?
		WHERE id = ? AND status != ?
	`, j.Status, j.Stage, j.Progress, j.ProviderJobID, string(j.ResponseJSON), j.Error, j.Model, j.Provider, j.ProviderEndpoint, string(j.RequestJSON), now, j.ID, models.StatusCanceled)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// CancelRenderJob transitions an unsubmitted pending or active polling job to canceled
// without clearing provider_job_id or overwriting an in-flight submission/reconciliation job.
func (d *DB) CancelRenderJob(id, reason string) (bool, error) {
	now := time.Now().UTC()
	result, err := d.conn.Exec(`
		UPDATE render_jobs
		SET status = ?, stage = ?, error = ?, updated_at = ?
		WHERE id = ? AND status IN (?, ?) AND coalesce(stage, '') != 'submitting'
	`, models.StatusCanceled, models.StatusCanceled, reason, now, id, models.StatusPending, models.StatusRunning)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (d *DB) ListPendingRenderJobs() ([]models.RenderJob, error) {
	return d.listRenderJobsQuery(`SELECT ` + renderJobColumns + ` FROM render_jobs WHERE status IN ('pending', 'running') ORDER BY created_at ASC`)
}

// CreateRenderJobs commits a confirmed batch before any unit is enqueued.
func (d *DB) CreateRenderJobs(jobs []*models.RenderJob) error {
	return d.withTx(func(tx *sql.Tx) error {
		for _, j := range jobs {
			if err := insertRenderJob(tx, j); err != nil {
				return err
			}
		}
		return nil
	})
}

// --- Outputs ---

const renderOutputColumns = `id, render_job_id, video_path, thumbnail_path, captioned_path, captions_json, score, qa_json, selected, notes, created_at, updated_at`

func scanRenderOutput(row rowScanner) (models.RenderOutput, error) {
	var o models.RenderOutput
	var caps, qa string
	var sel int
	if err := row.Scan(&o.ID, &o.RenderJobID, &o.VideoPath, &o.ThumbnailPath, &o.CaptionedPath, &caps, &o.Score, &qa, &sel, &o.Notes, &o.CreatedAt, &o.UpdatedAt); err != nil {
		return o, err
	}
	o.CaptionsJSON = []byte(caps)
	o.QAJSON = []byte(qa)
	o.Selected = sel == 1
	return o, nil
}

func (d *DB) ListOutputsForJob(jobID string) ([]models.RenderOutput, error) {
	rows, err := d.reader().Query(`SELECT `+renderOutputColumns+` FROM render_outputs WHERE render_job_id = ? ORDER BY created_at DESC`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var outputs []models.RenderOutput
	for rows.Next() {
		o, err := scanRenderOutput(rows)
		if err != nil {
			return nil, err
		}
		outputs = append(outputs, o)
	}
	return outputs, rows.Err()
}

// ListOutputsByJobIDs batch-loads render outputs for a set of job IDs in one query.
func (d *DB) ListOutputsByJobIDs(jobIDs []string) (map[string][]models.RenderOutput, error) {
	result := make(map[string][]models.RenderOutput)
	if len(jobIDs) == 0 {
		return result, nil
	}
	placeholders := make([]string, len(jobIDs))
	args := make([]any, len(jobIDs))
	for i, id := range jobIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := `SELECT ` + renderOutputColumns + ` FROM render_outputs WHERE render_job_id IN (` + strings.Join(placeholders, ",") + `) ORDER BY created_at DESC`
	rows, err := d.reader().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		o, err := scanRenderOutput(rows)
		if err != nil {
			return nil, err
		}
		result[o.RenderJobID] = append(result[o.RenderJobID], o)
	}
	return result, rows.Err()
}

// ListOutputsMissingThumbnail returns outputs that do not yet have a stored thumbnail_path.
func (d *DB) ListOutputsMissingThumbnail() ([]models.RenderOutput, error) {
	rows, err := d.reader().Query(`SELECT ` + renderOutputColumns + ` FROM render_outputs WHERE thumbnail_path IS NULL OR thumbnail_path = '' ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.RenderOutput
	for rows.Next() {
		o, err := scanRenderOutput(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (d *DB) UpdateRenderOutputThumbnail(id, thumbnailPath string) error {
	_, err := d.conn.Exec(`UPDATE render_outputs SET thumbnail_path = ?, updated_at = ? WHERE id = ?`, thumbnailPath, time.Now().UTC(), id)
	return err
}

func clearSiblingSelectedOutputs(tx *sql.Tx, keepID, jobID string) error {
	var sceneID sql.NullString
	var projectID sql.NullString
	var shotKey string
	var unitIdx int
	err := tx.QueryRow(`
		SELECT project_id, scene_id, COALESCE(shot_id, ''),
			CASE WHEN json_valid(request_json) THEN COALESCE(json_extract(request_json, '$.render_unit.index'), 0) ELSE 0 END
		FROM render_jobs WHERE id = ?`, jobID).Scan(&projectID, &sceneID, &shotKey, &unitIdx)
	if err != nil {
		return err
	}
	if sceneID.Valid && sceneID.String != "" {
		_, err = tx.Exec(`
			UPDATE render_outputs
			SET selected = 0, updated_at = ?
			WHERE id != ? AND render_job_id IN (
				SELECT id FROM render_jobs
				WHERE COALESCE(project_id, '') = COALESCE(?, '')
				  AND scene_id = ?
				  AND COALESCE(shot_id, '') = ?
				  AND (CASE WHEN json_valid(request_json) THEN COALESCE(json_extract(request_json, '$.render_unit.index'), 0) ELSE 0 END) = ?
			)`, time.Now().UTC(), keepID, projectID, sceneID.String, shotKey, unitIdx)
		return err
	}
	_, err = tx.Exec(`UPDATE render_outputs SET selected = 0, updated_at = ? WHERE render_job_id = ? AND id != ?`, time.Now().UTC(), jobID, keepID)
	return err
}

// CreateRenderOutputAndSelect inserts o and clears selected=0 on sibling takes of the
// same scene clip when o.Selected is true, so only one take stays marked chosen.
func (d *DB) CreateRenderOutputAndSelect(o *models.RenderOutput) error {
	return d.withTx(func(tx *sql.Tx) error {
		if err := insertRenderOutput(tx, o); err != nil {
			return err
		}
		if o.Selected {
			if err := clearSiblingSelectedOutputs(tx, o.ID, o.RenderJobID); err != nil {
				return err
			}
		}
		return nil
	})
}

// SelectRenderOutput marks one take as the chosen take for its scene clip (within project).
func (d *DB) SelectRenderOutput(id, projectID string) (*models.RenderOutput, error) {
	var updated models.RenderOutput
	err := d.withTx(func(tx *sql.Tx) error {
		o, err := scanRenderOutput(tx.QueryRow(`SELECT `+renderOutputColumns+` FROM render_outputs WHERE id = ?`, id))
		if err != nil {
			return err
		}
		var jobProject sql.NullString
		if err := tx.QueryRow(`SELECT project_id FROM render_jobs WHERE id = ?`, o.RenderJobID).Scan(&jobProject); err != nil {
			return err
		}
		if !jobProject.Valid || jobProject.String != projectID {
			return fmt.Errorf("render output does not belong to this project")
		}
		if err := clearSiblingSelectedOutputs(tx, o.ID, o.RenderJobID); err != nil {
			return err
		}
		now := time.Now().UTC()
		if _, err := tx.Exec(`UPDATE render_outputs SET selected = 1, updated_at = ? WHERE id = ?`, now, o.ID); err != nil {
			return err
		}
		o.Selected = true
		o.UpdatedAt = now
		updated = o
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func (d *DB) CreateRenderOutput(o *models.RenderOutput) error { return insertRenderOutput(d.conn, o) }

func insertRenderOutput(conn sqlExecutor, o *models.RenderOutput) error {
	if o.ID == "" {
		o.ID = "output_" + uuid.New().String()[:8]
	}
	now := time.Now().UTC()
	o.CreatedAt = now
	o.UpdatedAt = now
	sel := 0
	if o.Selected {
		sel = 1
	}
	_, err := conn.Exec(`
		INSERT INTO render_outputs (
			id, render_job_id, video_path, thumbnail_path, captioned_path,
			captions_json, score, qa_json, selected, notes, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, o.ID, o.RenderJobID, o.VideoPath, o.ThumbnailPath, o.CaptionedPath,
		jsonOr(o.CaptionsJSON, "[]"), o.Score, jsonOr(o.QAJSON, "{}"), sel, o.Notes, now, now)
	return err
}

func (d *DB) GetRenderOutput(id string) (*models.RenderOutput, error) {
	o, err := scanRenderOutput(d.reader().QueryRow(`SELECT `+renderOutputColumns+` FROM render_outputs WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func promoteSiblingSelectedOutput(tx *sql.Tx, projectID string, sceneID, shotID sql.NullString, unitIdx int) error {
	if !sceneID.Valid || sceneID.String == "" {
		return nil
	}
	var nextID string
	err := tx.QueryRow(`
		SELECT ro.id
		FROM render_outputs ro
		JOIN render_jobs rj ON rj.id = ro.render_job_id
		WHERE COALESCE(rj.project_id, '') = COALESCE(?, '')
		  AND rj.scene_id = ?
		  AND COALESCE(rj.shot_id, '') = ?
		  AND (CASE WHEN json_valid(rj.request_json) THEN COALESCE(json_extract(rj.request_json, '$.render_unit.index'), 0) ELSE 0 END) = ?
		ORDER BY ro.created_at DESC
		LIMIT 1`, projectID, sceneID.String, shotID.String, unitIdx).Scan(&nextID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE render_outputs SET selected = 1, updated_at = ? WHERE id = ?`, time.Now().UTC(), nextID)
	return err
}

func collectUnreferencedOutputPaths(tx *sql.Tx, candidates []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, p := range candidates {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM render_outputs WHERE video_path = ? OR thumbnail_path = ? OR captioned_path = ?`, p, p, p).Scan(&count); err == nil && count > 0 {
			continue
		}
		if err := tx.QueryRow(`SELECT COUNT(*) FROM assets WHERE file_path = ?`, p).Scan(&count); err == nil && count > 0 {
			continue
		}
		out = append(out, p)
	}
	return out
}

func (d *DB) DeleteRenderOutput(projectID, outputID string) ([]string, error) {
	_ = d.SyncCosts(projectID)
	var unreferenced []string
	err := d.withTx(func(tx *sql.Tx) error {
		o, err := scanRenderOutput(tx.QueryRow(`SELECT `+renderOutputColumns+` FROM render_outputs WHERE id = ?`, outputID))
		if err != nil {
			return err
		}
		j, err := scanRenderJob(tx.QueryRow(`SELECT `+renderJobColumns+` FROM render_jobs WHERE id = ?`, o.RenderJobID))
		if err != nil {
			return err
		}
		if j.ProjectID == nil || *j.ProjectID != projectID {
			return sql.ErrNoRows
		}
		if j.Active() {
			return ErrRenderJobActive
		}
		if _, err = tx.Exec(`DELETE FROM render_outputs WHERE id = ?`, outputID); err != nil {
			return err
		}
		if o.Selected {
			var sceneID, shotID sql.NullString
			var unitIdx int
			_ = tx.QueryRow(`
				SELECT scene_id, COALESCE(shot_id, ''),
					CASE WHEN json_valid(request_json) THEN COALESCE(json_extract(request_json, '$.render_unit.index'), 0) ELSE 0 END
				FROM render_jobs WHERE id = ?`, j.ID).Scan(&sceneID, &shotID, &unitIdx)
			if err = promoteSiblingSelectedOutput(tx, projectID, sceneID, shotID, unitIdx); err != nil {
				return err
			}
		}
		candidates := []string{o.VideoPath}
		if o.ThumbnailPath != nil {
			candidates = append(candidates, *o.ThumbnailPath)
		}
		if o.CaptionedPath != nil {
			candidates = append(candidates, *o.CaptionedPath)
		}
		unreferenced = collectUnreferencedOutputPaths(tx, candidates)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return unreferenced, nil
}

func (d *DB) DeleteRenderJob(projectID, jobID string) ([]string, error) {
	_ = d.SyncCosts(projectID)
	var unreferenced []string
	err := d.withTx(func(tx *sql.Tx) error {
		j, err := scanRenderJob(tx.QueryRow(`SELECT `+renderJobColumns+` FROM render_jobs WHERE id = ?`, jobID))
		if err != nil {
			return err
		}
		if j.ProjectID == nil || *j.ProjectID != projectID {
			return sql.ErrNoRows
		}
		if j.Active() {
			return ErrRenderJobActive
		}
		var sceneID, shotID sql.NullString
		var unitIdx int
		_ = tx.QueryRow(`
			SELECT scene_id, COALESCE(shot_id, ''),
				CASE WHEN json_valid(request_json) THEN COALESCE(json_extract(request_json, '$.render_unit.index'), 0) ELSE 0 END
			FROM render_jobs WHERE id = ?`, j.ID).Scan(&sceneID, &shotID, &unitIdx)

		rows, err := tx.Query(`SELECT `+renderOutputColumns+` FROM render_outputs WHERE render_job_id = ?`, jobID)
		if err != nil {
			return err
		}
		var candidates []string
		hadSelected := false
		for rows.Next() {
			o, scanErr := scanRenderOutput(rows)
			if scanErr != nil {
				rows.Close()
				return scanErr
			}
			if o.Selected {
				hadSelected = true
			}
			candidates = append(candidates, o.VideoPath)
			if o.ThumbnailPath != nil {
				candidates = append(candidates, *o.ThumbnailPath)
			}
			if o.CaptionedPath != nil {
				candidates = append(candidates, *o.CaptionedPath)
			}
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
		if _, err = tx.Exec(`DELETE FROM cleared_renders WHERE job_id = ?`, jobID); err != nil {
			return err
		}
		if _, err = tx.Exec(`DELETE FROM render_retries WHERE original_job_id = ? OR child_job_id = ?`, jobID, jobID); err != nil {
			return err
		}
		if _, err = tx.Exec(`DELETE FROM render_jobs WHERE id = ? AND project_id = ?`, jobID, projectID); err != nil {
			return err
		}
		if hadSelected {
			if err = promoteSiblingSelectedOutput(tx, projectID, sceneID, shotID, unitIdx); err != nil {
				return err
			}
		}
		unreferenced = collectUnreferencedOutputPaths(tx, candidates)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return unreferenced, nil
}

// ListProjectOutputPaths returns all non-empty file paths belonging to render_outputs
// for jobs owned by projectID.
func (d *DB) ListProjectOutputPaths(projectID string) ([]string, error) {
	rows, err := d.reader().Query(`
		SELECT ro.video_path, ro.thumbnail_path, ro.captioned_path
		FROM render_outputs ro
		JOIN render_jobs rj ON rj.id = ro.render_job_id
		WHERE rj.project_id = ?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var paths []string
	for rows.Next() {
		var videoPath string
		var thumbPath, captionedPath sql.NullString
		if err := rows.Scan(&videoPath, &thumbPath, &captionedPath); err != nil {
			return nil, err
		}
		if videoPath != "" {
			paths = append(paths, videoPath)
		}
		if thumbPath.Valid && thumbPath.String != "" {
			paths = append(paths, thumbPath.String)
		}
		if captionedPath.Valid && captionedPath.String != "" {
			paths = append(paths, captionedPath.String)
		}
	}
	return paths, rows.Err()
}

// FilterUnreferencedMediaPaths returns unique non-empty candidate paths that are no longer
// referenced by either render_outputs or assets.
func (d *DB) FilterUnreferencedMediaPaths(candidates []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range candidates {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		var count int
		if err := d.reader().QueryRow(`SELECT COUNT(*) FROM render_outputs WHERE video_path = ? OR thumbnail_path = ? OR captioned_path = ?`, p, p, p).Scan(&count); err == nil && count > 0 {
			continue
		}
		if err := d.reader().QueryRow(`SELECT COUNT(*) FROM assets WHERE file_path = ?`, p).Scan(&count); err == nil && count > 0 {
			continue
		}
		out = append(out, p)
	}
	return out
}
