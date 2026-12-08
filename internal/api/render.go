package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"videoflow-go/internal/composition"
	"videoflow-go/internal/db"
	"videoflow-go/internal/models"
	"videoflow-go/internal/providers"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (s *Server) handleRenderFromShot(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SceneID    string `json:"scene_id"`
		ShotID     string `json:"shot_id"`
		NewVersion bool   `json:"new_version"`
		Provider   string `json:"provider,omitempty"`
		Model      string `json:"model,omitempty"`
		Resolution string `json:"resolution,omitempty"`
		Seed       *int64 `json:"seed,omitempty"`
	}
	if err := decodeJSON(w, r, &body, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	shot, err := s.database.GetShot(body.ShotID)
	if err != nil {
		http.Error(w, "shot not found", http.StatusNotFound)
		return
	}

	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", 400)
		return
	}
	scene, err := s.database.GetScene(shot.SceneID)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != projectID || (body.SceneID != "" && body.SceneID != shot.SceneID) {
		http.Error(w, "shot does not belong to this scene and active project", 400)
		return
	}
	body.SceneID = shot.SceneID
	unlock, e := s.lockSceneRender(body.SceneID)
	if e != nil {
		http.Error(w, e.Error(), 409)
		return
	}
	defer unlock()

	if !s.sceneUsesReferences(r.Context(), scene) {
		if refs, refErr := s.sceneReferenceState(r.Context(), scene); refErr == nil && refs["storyboard_ready"] != true {
			http.Error(w, "Generate and review this scene's opening image before rendering a shot so you can tweak framing before spending video credits.", http.StatusConflict)
			return
		}
	}

	stage := "submitted"
	progress := "Queued from shot"
	reqMap := map[string]any{"prompt": shot.Prompt}
	if res := strings.ToLower(strings.TrimSpace(body.Resolution)); res != "" && res != "auto" {
		reqMap["resolution"] = res
	}
	if body.Seed != nil {
		reqMap["seed"] = *body.Seed
	}
	reqBytes, _ := json.Marshal(reqMap)

	job := &models.RenderJob{
		ProjectID:   &projectID,
		SceneID:     &body.SceneID,
		ShotID:      &body.ShotID,
		Provider:    strings.TrimSpace(body.Provider),
		Model:       strings.TrimSpace(body.Model),
		Status:      models.StatusPending,
		Stage:       &stage,
		Progress:    &progress,
		RequestJSON: reqBytes,
	}

	if err := s.prepareDirectorVideoJob(r.Context(), job); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if existing, e := s.existingSceneRender(job, body.NewVersion); e != nil {
		http.Error(w, e.Error(), 409)
		return
	} else if existing != nil {
		writeJSON(w, 202, map[string]any{"job_id": existing.ID, "status": existing.Status, "reused": true})
		return
	}
	if err := s.database.CreateRenderJob(job); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	s.workers.Enqueue(job.ID)

	writeJSON(w, http.StatusAccepted, map[string]interface{}{
		"job_id": job.ID,
		"status": job.Status,
	})
}

func summarizeRenderRequest(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`{}`)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return json.RawMessage(`{}`)
	}
	slim := map[string]any{}
	for _, key := range []string{"generate_audio", "audio_mode", "render_unit", "render_plan_id", "video_input", "duration", "resolution", "aspect_ratio"} {
		if v, ok := doc[key]; ok {
			slim[key] = v
		}
	}
	out, err := json.Marshal(slim)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return out
}

func (s *Server) handleListRenderJobs(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusInternalServerError)
		return
	}
	jobs, err := s.database.ShownRenderJobs(projectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	summary := r.URL.Query().Get("summary") == "1"
	includeOutputs := r.URL.Query().Get("include") == "outputs"
	views := make([]models.RenderJob, len(jobs))
	for i, job := range jobs {
		if summary {
			job.RequestJSON = summarizeRenderRequest(job.RequestJSON)
			job.ResponseJSON = json.RawMessage(`{}`)
			views[i] = job
		} else {
			views[i] = renderJobView(job)
		}
	}
	if !includeOutputs {
		writeJSON(w, http.StatusOK, views)
		return
	}
	jobIDs := make([]string, len(views))
	for i, v := range views {
		jobIDs[i] = v.ID
	}
	byJob, err := s.database.ListOutputsByJobIDs(jobIDs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	type renderJobWithOutputs struct {
		models.RenderJob
		Outputs []models.RenderOutput `json:"outputs"`
	}
	enriched := make([]renderJobWithOutputs, len(views))
	for i, v := range views {
		outs := byJob[v.ID]
		if outs == nil {
			outs = []models.RenderOutput{}
		}
		enriched[i] = renderJobWithOutputs{RenderJob: v, Outputs: outs}
	}
	writeJSON(w, http.StatusOK, enriched)
}

func (s *Server) handleSelectRenderOutput(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	updated, err := s.database.SelectRenderOutput(chi.URLParam(r, "id"), projectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	s.broker.Publish(map[string]any{"type": "job_updated", "job_id": updated.RenderJobID, "output_id": updated.ID, "project_id": projectID})
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleGetRenderJob(w http.ResponseWriter, r *http.Request) {
	projectID, pErr := s.activeProjectID(r.Context())
	id := chi.URLParam(r, "id")
	job, err := s.database.GetRenderJob(id)
	if pErr != nil || err != nil || job.ProjectID == nil || *job.ProjectID != projectID {
		http.Error(w, "job not found", http.StatusNotFound)
		return
	}
	outputs, _ := s.database.ListOutputsForJob(id)
	if outputs == nil {
		outputs = []models.RenderOutput{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"job":     renderJobView(*job),
		"outputs": outputs,
	})
}

func (s *Server) handleResubmitJob(w http.ResponseWriter, r *http.Request) {
	s.resubmitRenderJob(w, r, chi.URLParam(r, "id"))
}

func (s *Server) resubmitRenderJob(w http.ResponseWriter, r *http.Request, jobID string) {
	projectID, pErr := s.activeProjectID(r.Context())
	job, err := s.database.GetRenderJob(jobID)
	if pErr != nil || err != nil || job.ProjectID == nil || *job.ProjectID != projectID {
		http.Error(w, "job not found", 404)
		return
	}
	if job.Status != models.StatusFailed && job.Status != models.StatusSucceeded && job.Status != models.StatusCanceled {
		http.Error(w, "Wait for the active job, or reconcile an uncertain provider submission before retrying", 409)
		return
	}
	if job.Provider == "fal" && job.Model == providers.RetiredFalReferenceVideoModel {
		// Made by the removed "generate from references" step: kept for viewing, never re-sent.
		http.Error(w, "This kind of clip (made directly from reference pictures, videos and audio) is no longer available, so it cannot be made again. Make a scene and render it instead.", 410)
		return
	}
	var overrides struct {
		Provider   string `json:"provider,omitempty"`
		Model      string `json:"model,omitempty"`
		Resolution string `json:"resolution,omitempty"`
		Seed       *int64 `json:"seed,omitempty"`
	}
	if err := decodeOptionalJSON(w, r, &overrides, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	// Explicit retry starts a new generation; only restart reconciliation reuses the upstream ID.
	stage, progress := "submitted", "Retry queued"
	fresh := &models.RenderJob{ProjectID: job.ProjectID, SceneID: job.SceneID, ShotID: job.ShotID, Provider: job.Provider, ProviderEndpoint: job.ProviderEndpoint, Model: job.Model, Status: models.StatusPending, Stage: &stage, Progress: &progress, RequestJSON: job.RequestJSON}
	if fresh.Provider == "" {
		fresh.Provider = "openrouter"
	}
	if ov := strings.TrimSpace(overrides.Provider); ov != "" && ov != fresh.Provider {
		fresh.Provider = ov
		fresh.ProviderEndpoint = ""
	}
	if ov := strings.TrimSpace(overrides.Model); ov != "" {
		fresh.Model = ov
	}
	if res := strings.ToLower(strings.TrimSpace(overrides.Resolution)); res != "" || overrides.Seed != nil {
		var reqDoc map[string]any
		if json.Unmarshal(fresh.RequestJSON, &reqDoc) == nil && reqDoc != nil {
			if res == "auto" {
				delete(reqDoc, "resolution")
			} else if res != "" {
				reqDoc["resolution"] = res
			}
			if overrides.Seed != nil {
				reqDoc["seed"] = *overrides.Seed
			}
			fresh.RequestJSON = voiceJSON(reqDoc)
		}
	}
	var frozen map[string]json.RawMessage
	_ = json.Unmarshal(fresh.RequestJSON, &frozen) // an unreadable request has no frozen director context
	if frozen["director_context"] != nil {
		err = s.validateFrozenVideo(r.Context(), fresh)
		if err == nil {
			err = s.prepareVideoJob(fresh)
		}
	} else {
		err = s.prepareDirectorVideoJob(r.Context(), fresh)
	}
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	created, err := s.database.CreateRenderRetry(job.ID, fresh)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if created {
		s.workers.Enqueue(fresh.ID)
	}
	writeJSON(w, 202, map[string]any{"job_id": fresh.ID, "status": fresh.Status})
}

func (s *Server) handleRetryOutput(w http.ResponseWriter, r *http.Request) {
	output, err := s.database.GetRenderOutput(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "output not found", 404)
		return
	}
	s.resubmitRenderJob(w, r, output.RenderJobID)
}

func (s *Server) handleDownloadOutput(w http.ResponseWriter, r *http.Request) {
	projectID, pErr := s.activeProjectID(r.Context())
	outputID := chi.URLParam(r, "id")
	output, err := s.database.GetRenderOutput(outputID)
	if err != nil {
		http.Error(w, "output not found", 404)
		return
	}
	if job, jErr := s.database.GetRenderJob(output.RenderJobID); pErr != nil || jErr != nil || job.ProjectID == nil || *job.ProjectID != projectID {
		http.Error(w, "output not found", 404)
		return
	}
	path := output.VideoPath
	if r.URL.Query().Get("variant") == "captioned" {
		if output.CaptionedPath == nil {
			http.Error(w, "captioned video has not been generated", 404)
			return
		}
		path = *output.CaptionedPath
	}
	full, err := s.storagePath(path)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if _, err = os.Stat(full); err != nil {
		http.Error(w, "video file not found", 404)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="output-%s.mp4"`, outputID))
	http.ServeFile(w, r, full)
}

func (s *Server) removeStoragePaths(paths []string) {
	for _, rel := range paths {
		if full, err := s.storagePath(rel); err == nil {
			_ = os.Remove(full)
		}
	}
}

func (s *Server) handleDeleteOutput(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	paths, err := s.database.DeleteRenderOutput(projectID, chi.URLParam(r, "id"))
	if err != nil {
		switch {
		case errors.Is(err, db.ErrRenderJobActive):
			http.Error(w, err.Error(), http.StatusConflict)
		case errors.Is(err, sql.ErrNoRows):
			http.Error(w, "output not found", http.StatusNotFound)
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	s.removeStoragePaths(paths)
	s.broker.Publish(map[string]any{"type": "job_updated", "project_id": projectID})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleDeleteRenderJob(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	paths, err := s.database.DeleteRenderJob(projectID, chi.URLParam(r, "id"))
	if err != nil {
		switch {
		case errors.Is(err, db.ErrRenderJobActive):
			http.Error(w, err.Error(), http.StatusConflict)
		case errors.Is(err, sql.ErrNoRows):
			http.Error(w, "render job not found", http.StatusNotFound)
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	s.removeStoragePaths(paths)
	s.broker.Publish(map[string]any{"type": "job_updated", "project_id": projectID})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleBindVideoAsset(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	sceneID := chi.URLParam(r, "id")
	scene, err := s.database.GetScene(sceneID)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != projectID {
		http.Error(w, "scene not found", http.StatusNotFound)
		return
	}
	var body struct {
		AssetID   string `json:"asset_id"`
		UnitIndex int    `json:"unit_index"`
	}
	if err := decodeJSON(w, r, &body, 0); err != nil || strings.TrimSpace(body.AssetID) == "" || body.UnitIndex < 0 {
		http.Error(w, "asset_id is required", http.StatusBadRequest)
		return
	}
	asset, err := s.database.GetAsset(strings.TrimSpace(body.AssetID))
	if err != nil || asset.ProjectID == nil || *asset.ProjectID != projectID {
		http.Error(w, "asset not found", http.StatusNotFound)
		return
	}
	if mediaKindForPath(asset.FilePath) != "video" {
		http.Error(w, "selected asset must be a video (MP4, MOV, or WebM)", http.StatusBadRequest)
		return
	}
	fullPath, err := s.storagePath(asset.FilePath)
	if err != nil {
		http.Error(w, "video file is unavailable", http.StatusBadRequest)
		return
	}
	dur := float64(scene.Duration)
	if probed, _, _, _, probeErr := composition.Probe(r.Context(), fullPath); probeErr == nil && probed > 0 {
		dur = probed
	} else if s.mediaEngine().ProbeAvailable() {
		if probed, probeErr := s.mediaEngine().ProbeDuration(r.Context(), fullPath); probeErr == nil && probed > 0 {
			dur = probed
		}
	}
	durInt := max(1, int(math.Round(dur)))

	unitPayload := renderUnit{Index: body.UnitIndex, Count: 1, Length: scene.Duration, Duration: durInt}
	planID := ""
	if plan, pErr := s.sceneProductionPlan(r.Context(), scene); pErr == nil && len(plan.Units) > 0 {
		planID = plan.ID
		if body.UnitIndex < len(plan.Units) {
			unitPayload = plan.Units[body.UnitIndex]
		} else {
			unitPayload.Count = len(plan.Units)
			unitPayload.Key = fmt.Sprintf("%s:%d", plan.ID, body.UnitIndex)
		}
	}
	reqMap := map[string]any{
		"source":      "upload",
		"asset_id":    asset.ID,
		"duration":    durInt,
		"render_unit": unitPayload,
	}
	if planID != "" {
		reqMap["render_plan_id"] = planID
	}
	stage, progress := "done", "Uploaded video bound as scene take"
	job := &models.RenderJob{
		ProjectID:   &projectID,
		SceneID:     &scene.ID,
		Provider:    "upload",
		Model:       "uploaded-video",
		Status:      models.StatusSucceeded,
		Stage:       &stage,
		Progress:    &progress,
		RequestJSON: voiceJSON(reqMap),
	}
	if err := s.database.CreateRenderJob(job); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var thumbRel *string
	if s.mediaEngine().Available() {
		thumbName := "thumb-" + job.ID + "-" + uuid.New().String()[:6] + ".jpg"
		thumbDir := filepath.Join(s.cfg.StorageRoot, "thumbnails")
		if os.MkdirAll(thumbDir, 0755) == nil {
			thumbFull := filepath.Join(thumbDir, thumbName)
			if s.mediaEngine().ExtractVideoThumbnail(r.Context(), fullPath, thumbFull, 640) == nil {
				rel := filepath.ToSlash(filepath.Join("storage", "thumbnails", thumbName))
				thumbRel = &rel
			}
		}
	}
	out := &models.RenderOutput{
		RenderJobID:   job.ID,
		VideoPath:     asset.FilePath,
		ThumbnailPath: thumbRel,
		QAJSON:        json.RawMessage(`{"approved":true,"source":"upload"}`),
		Selected:      true,
	}
	if err := s.database.CreateRenderOutputAndSelect(out); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.broker.Publish(map[string]any{"type": "job_updated", "job_id": job.ID, "output_id": out.ID, "scene_id": scene.ID, "project_id": projectID})
	writeJSON(w, http.StatusCreated, map[string]any{"job": job, "output": out})
}
