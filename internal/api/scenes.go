package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"videoflow-go/internal/models"

	"github.com/go-chi/chi/v5"
)

func (s *Server) handleListScenes(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusInternalServerError)
		return
	}
	scenes, err := s.database.ListScenes(projectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if scenes == nil {
		scenes = []models.Scene{}
	}
	writeJSON(w, http.StatusOK, scenes)
}

func (s *Server) handleGetScene(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	id := chi.URLParam(r, "id")
	scene, err := s.database.GetScene(id)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != projectID {
		http.Error(w, "scene not found", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, scene)
}

func (s *Server) handleCreateScene(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusInternalServerError)
		return
	}
	var scene models.Scene
	if err := decodeJSON(w, r, &scene, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	scene.ProjectID = &projectID
	if scene.Duration <= 0 {
		scene.Duration = int(s.routes().NumberSetting("default_scene_duration", 5))
	}
	if scene.AspectRatio == "" {
		scene.AspectRatio = s.routes().Setting("default_aspect_ratio", "9:16")
	}
	if err := s.database.CreateScene(&scene); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, scene)
}

func (s *Server) handleUpdateScene(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	id := chi.URLParam(r, "id")
	scene, err := s.database.GetScene(id)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != projectID {
		http.Error(w, "scene not found", http.StatusNotFound)
		return
	}

	previousCast := string(scene.CharacterIDsJSON)
	previousProject := scene.ProjectID
	previousUpdated := scene.UpdatedAt
	previousSceneJSON := append([]byte(nil), scene.SceneJSON...)

	var meta struct {
		ExpectedUpdatedAt *time.Time      `json:"expected_updated_at"`
		SceneJSON         json.RawMessage `json:"scene_json"`
	}
	var rawPatch map[string]json.RawMessage
	if err := decodeJSON(w, r, &rawPatch, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	patchBytes, _ := json.Marshal(rawPatch)
	_ = json.Unmarshal(patchBytes, &meta)
	if meta.ExpectedUpdatedAt != nil && !scene.UpdatedAt.Equal(*meta.ExpectedUpdatedAt) {
		http.Error(w, "scene changed; reload before retrying", http.StatusConflict)
		return
	}

	updated := *scene
	if err := json.Unmarshal(patchBytes, &updated); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	// Merge scene_json keys so partial patches don't wipe spoken_lines, production, or generation_brief.
	if len(meta.SceneJSON) > 0 && string(meta.SceneJSON) != "null" {
		var existingDoc, incomingDoc map[string]json.RawMessage
		_ = json.Unmarshal(previousSceneJSON, &existingDoc)
		if json.Unmarshal(meta.SceneJSON, &incomingDoc) == nil && incomingDoc != nil {
			if existingDoc == nil {
				existingDoc = map[string]json.RawMessage{}
			}
			for k, v := range incomingDoc {
				existingDoc[k] = v
			}
			updated.SceneJSON, _ = json.Marshal(existingDoc)
		}
	}
	updated.ID = id
	updated.ProjectID = previousProject
	updated.UpdatedAt = previousUpdated
	if string(updated.CharacterIDsJSON) != previousCast {
		var ids []string
		if json.Unmarshal(updated.CharacterIDsJSON, &ids) != nil {
			http.Error(w, "invalid cast", 400)
			return
		}
		if err := s.setSceneCast(&updated, ids); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}
	// Snapshot revision after validation and cast resolution succeed.
	oldSnap, _ := json.Marshal(scene)
	if _, err := s.database.CreateRevision("scene", id, oldSnap); err != nil {
		http.Error(w, "cannot save scene revision", 500)
		return
	}
	if err := s.database.UpdateScene(&updated); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	scene = &updated
	s.broker.Publish(map[string]any{"type": "scene_updated", "scene_id": scene.ID, "project_id": projectID})
	writeJSON(w, http.StatusOK, scene)
}

func (s *Server) handleDeleteScene(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	id := chi.URLParam(r, "id")
	scene, err := s.database.GetScene(id)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != projectID {
		http.Error(w, "scene not found", http.StatusNotFound)
		return
	}
	jobs, _ := s.database.ListRenderJobs(projectID)
	cancelActive := r.URL.Query().Get("cancel_active") == "1" || r.URL.Query().Get("cancel_active") == "true"
	for _, j := range jobs {
		if j.SceneID != nil && *j.SceneID == id && j.Active() {
			if j.Status == models.StatusReconciliationRequired {
				http.Error(w, "a video render for this scene has an uncertain upstream request; check or stop waiting before deleting this scene", http.StatusConflict)
				return
			}
			if !cancelActive {
				http.Error(w, "a video render is still running for this scene; cancel it first or retry with cancel_active=1", http.StatusConflict)
				return
			}
			s.cancelRenderJobBestEffort(j.ID)
			if fresh, ferr := s.database.GetRenderJob(j.ID); ferr == nil && fresh.Active() {
				http.Error(w, "a video render could not be canceled safely; check or stop waiting before deleting this scene", http.StatusConflict)
				return
			}
		}
	}
	shots, _ := s.database.ListShots(id)
	if err := s.database.DeleteScene(id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.compactSceneOrders(projectID)
	s.broker.Publish(map[string]any{"type": "scene_deleted", "scene_id": id, "project_id": projectID})
	writeJSON(w, http.StatusOK, map[string]interface{}{"deleted": id, "shots_deleted": len(shots)})
}

func (s *Server) handleReorderScenes(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	var body struct {
		OrderedIDs []string `json:"ordered_ids"`
	}
	if err := decodeJSON(w, r, &body, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if len(body.OrderedIDs) < 2 {
		http.Error(w, "ordered_ids must include at least 2 scenes", http.StatusBadRequest)
		return
	}
	if err := s.database.ReorderScenes(projectID, body.OrderedIDs); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.broker.Publish(map[string]any{"type": "scenes_reordered", "project_id": projectID})
	scenes, err := s.database.ListScenes(projectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if scenes == nil {
		scenes = []models.Scene{}
	}
	writeJSON(w, http.StatusOK, scenes)
}

func (s *Server) handleRefineScene(w http.ResponseWriter, r *http.Request) {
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
		Instruction string `json:"instruction"`
	}
	_ = decodeOptionalJSON(w, r, &body, 0)

	if body.Instruction == "" {
		http.Error(w, "instruction is required", 400)
		return
	}
	oldSnap, _ := json.Marshal(scene)
	_, _ = s.database.CreateRevision("scene", sceneID, oldSnap)

	shots, _ := s.database.ListShots(sceneID)
	lines := sceneSpokenLines(scene)
	names := s.speakerNames(projectID)
	var ctxBuf strings.Builder
	fmt.Fprintf(&ctxBuf, "Title: %s\nSummary: %s\nDuration: %ds\nAspectRatio: %s\nStyle: %s\n", scene.Title, scene.Summary, scene.Duration, scene.AspectRatio, s.sceneVisualStyle(scene))
	if len(shots) > 0 {
		ctxBuf.WriteString("Shots:\n")
		for _, sh := range shots {
			fmt.Fprintf(&ctxBuf, "- Shot %d (%ds): %s\n", sh.ShotOrder+1, sh.Duration, sh.Prompt)
		}
	}
	if len(lines) > 0 {
		ctxBuf.WriteString("Spoken lines:\n")
		for _, l := range lines {
			sp := names[l.CharacterID]
			if sp == "" {
				sp = "Narrator"
			}
			fmt.Fprintf(&ctxBuf, "- %s: %s\n", sp, l.Text)
		}
	}
	fmt.Fprintf(&ctxBuf, "Instruction: %s", body.Instruction)

	var result struct {
		Title       string `json:"title"`
		Summary     string `json:"summary"`
		Duration    int    `json:"duration,omitempty"`
		AspectRatio string `json:"aspect_ratio,omitempty"`
	}
	if err = s.agentJSON(r.Context(), "refine_agent", "Refine the scene according to the instruction using the full shot/dialogue context. Return title and summary (plus optional duration in seconds or aspect_ratio if explicitly requested to change).", ctxBuf.String(), nil, &result); err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	if result.Title == "" || result.Summary == "" {
		http.Error(w, "AI session returned incomplete refined scene", 502)
		return
	}
	scene.Title = result.Title
	scene.Summary = result.Summary
	if result.Duration >= 4 && result.Duration <= 60 {
		scene.Duration = result.Duration
	}
	if result.AspectRatio == "16:9" || result.AspectRatio == "9:16" || result.AspectRatio == "1:1" {
		scene.AspectRatio = result.AspectRatio
	}
	if err = s.database.UpdateScene(scene); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"scene": scene,
		"note":  "Refined scene fields based on instruction",
	})
}

type renderSceneOptions struct {
	ConfirmedStoryboardCalls *int   `json:"confirmed_storyboard_calls"`
	ConfirmedCalls           *int   `json:"confirmed_calls"`
	ConfirmedSeconds         *int   `json:"confirmed_seconds"`
	ConfirmedPlanID          string `json:"confirmed_plan_id"`
	NewVersion               bool   `json:"new_version"`
	VisualCorrection         string `json:"visual_correction,omitempty"`
}

type visualCorrectionKey struct{}

func (s *Server) prepareSceneRenderWork(ctx context.Context, sceneID string, options renderSceneOptions) (string, func(context.Context) (any, error), int, error) {
	scene, err := s.database.GetScene(sceneID)
	if err != nil {
		return "", nil, http.StatusNotFound, fmt.Errorf("scene not found")
	}
	projectID, err := s.activeProjectID(ctx)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != projectID {
		return "", nil, 400, fmt.Errorf("scene not in active project")
	}
	// Plan validation happens synchronously before creating a background operation.
	plan, e := s.sceneProductionPlan(ctx, scene)
	if e != nil {
		return "", nil, 422, e
	}
	alignChainedPlan(&plan, options.ConfirmedPlanID)
	if options.ConfirmedPlanID != "" && options.ConfirmedPlanID != plan.ID {
		return "", nil, 409, fmt.Errorf("render plan changed; reload before generating")
	}
	if (len(plan.Units) > 1 || options.NewVersion) && (options.ConfirmedCalls == nil || options.ConfirmedSeconds == nil) {
		return "", nil, 409, fmt.Errorf("recheck and confirm the displayed paid-call count before generating")
	}
	spend := productionSpend(plan, options.NewVersion)
	if (options.ConfirmedCalls != nil && spend.Calls > *options.ConfirmedCalls) || (options.ConfirmedSeconds != nil && spend.Seconds > *options.ConfirmedSeconds) || (options.ConfirmedStoryboardCalls != nil && spend.Storyboards > *options.ConfirmedStoryboardCalls) {
		return "", nil, 409, fmt.Errorf("paid-call count increased; recheck the render plan before generating")
	}
	if len(plan.Units) > 1 && options.ConfirmedPlanID == "" {
		return "", nil, 409, fmt.Errorf("multiple paid clips require the displayed render plan confirmation")
	}
	if plan.Blocked != "" {
		return "", nil, 409, fmt.Errorf("%s", plan.Blocked)
	}
	if spend.Calls > 0 && !plan.ReferencesReady {
		return "", nil, 409, fmt.Errorf("resolve missing or excluded references before rendering")
	}
	if spend.Calls > 0 && !plan.StoryboardReady && plan.VideoInput == inputFirstFrame && plan.ChainFromOutput == "" {
		msg := plan.StoryboardMessage
		if msg == "" {
			msg = "Generate and review this scene's opening image before rendering video so you can check or tweak it before paying for video."
		}
		return "", nil, 409, fmt.Errorf("%s", msg)
	}
	approved := spend
	if options.ConfirmedCalls != nil {
		approved.Calls = *options.ConfirmedCalls
	}
	if options.ConfirmedSeconds != nil {
		approved.Seconds = *options.ConfirmedSeconds
	}
	if options.ConfirmedStoryboardCalls != nil {
		approved.Storyboards = *options.ConfirmedStoryboardCalls
	}
	work := func(workCtx context.Context) (any, error) {
		workCtx = context.WithValue(workCtx, confirmedRenderSpendKey{}, approved)
		if fix := strings.TrimSpace(options.VisualCorrection); fix != "" {
			workCtx = context.WithValue(workCtx, visualCorrectionKey{}, fix)
		}
		return s.prepareAndRenderScene(context.WithValue(workCtx, confirmedRenderPlanKey{}, plan.ID), projectID, sceneID, options.NewVersion)
	}
	return projectID, work, 0, nil
}

// startRenderScene validates and starts a scene render synchronously, returning job IDs.
func (s *Server) startRenderScene(ctx context.Context, sceneID string, options renderSceneOptions) ([]string, error) {
	_, work, _, err := s.prepareSceneRenderWork(ctx, sceneID, options)
	if err != nil {
		return nil, err
	}
	res, err := work(ctx)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(res)
	var started struct {
		JobID  string   `json:"job_id"`
		JobIDs []string `json:"job_ids"`
	}
	if err := json.Unmarshal(raw, &started); err != nil {
		return nil, fmt.Errorf("couldn't read the started video jobs: %w", err)
	}
	if len(started.JobIDs) == 0 && started.JobID != "" {
		started.JobIDs = []string{started.JobID}
	}
	return started.JobIDs, nil
}

func (s *Server) handleRenderScene(w http.ResponseWriter, r *http.Request) {
	sceneID := chi.URLParam(r, "id")
	var options renderSceneOptions
	if err := decodeOptionalJSON(w, r, &options, 4096); err != nil {
		http.Error(w, "invalid render options", 400)
		return
	}
	projectID, work, code, err := s.prepareSceneRenderWork(r.Context(), sceneID, options)
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	s.operation(w, r, &models.Op{Kind: "scene_render", SceneID: &sceneID, ProjectID: &projectID}, work)
}

func (s *Server) handlePlanSceneAssets(w http.ResponseWriter, r *http.Request) {
	scene, err := s.database.GetScene(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "scene not found", 404)
		return
	}
	project, projectErr := s.activeProjectID(r.Context())
	if projectErr != nil || scene.ProjectID == nil || *scene.ProjectID != project {
		http.Error(w, "scene not found", 404)
		return
	}
	var body struct {
		Instruction string `json:"instruction"`
		MaxAssets   int    `json:"max_assets"`
	}
	_ = decodeOptionalJSON(w, r, &body, 0)
	plan, err := s.planAssets(r.Context(), scene, body.Instruction, body.MaxAssets)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	writeJSON(w, 200, plan)
}

func (s *Server) handleGenerateSceneAssets(w http.ResponseWriter, r *http.Request) {
	sceneID := chi.URLParam(r, "id")
	scene, err := s.database.GetScene(sceneID)
	if err != nil {
		http.Error(w, "scene not found", 404)
		return
	}
	project, projectErr := s.activeProjectID(r.Context())
	if projectErr != nil || scene.ProjectID == nil || *scene.ProjectID != project {
		http.Error(w, "scene not found", 404)
		return
	}
	var body struct {
		Instruction string         `json:"instruction"`
		MaxAssets   int            `json:"max_assets"`
		Items       []plannedAsset `json:"items"`
	}
	_ = decodeOptionalJSON(w, r, &body, 0)
	s.operation(w, r, &models.Op{Kind: "assets", SceneID: &sceneID, ProjectID: scene.ProjectID}, func(ctx context.Context) (any, error) {
		plan := &assetPlan{Assets: body.Items}
		var err error
		if len(body.Items) == 0 {
			plan, err = s.planAssets(ctx, scene, body.Instruction, body.MaxAssets)
		}
		if err != nil {
			return nil, err
		}
		if len(plan.Assets) > 10 {
			return nil, fmt.Errorf("too many asset requests")
		}
		assets, err := s.materializeStoryAssets(ctx, scene, plan)
		if err != nil {
			return nil, err
		}
		ids := []string{}
		for _, asset := range assets {
			ids = append(ids, asset.ID)
		}

		return map[string]any{"scene_id": scene.ID, "asset_ids": ids, "assets": assets}, nil
	})
}

func (s *Server) sceneReferences(scene *models.Scene) ([]string, error) {
	assetIDs := []string{}
	{
		characterIDs := models.IDList(scene.CharacterIDsJSON)
		if _, err := s.characterNotes(scene.ProjectID, scene.CharacterIDsJSON); err != nil {
			return nil, err
		}
		for _, id := range characterIDs {
			c, err := s.database.GetCharacter(id)
			if err != nil {
				return nil, err
			}
			ids := models.IDList(c.ReferenceAssetIDsJSON)
			assetIDs = append(assetIDs, ids...)
		}
	}
	assetIDs = append(assetIDs, s.sceneBoundAssets(scene)...)
	refs := []string{}
	seen := map[string]bool{}
	for _, id := range assetIDs {
		if seen[id] || len(refs) >= 8 {
			continue
		}
		seen[id] = true
		asset, err := s.database.GetAsset(id)
		if err != nil {
			return nil, err
		}
		if scene.ProjectID == nil || asset.ProjectID == nil || *scene.ProjectID != *asset.ProjectID {
			return nil, fmt.Errorf("reference project mismatch")
		}
		image, err := s.imageURL(asset)
		if err != nil {
			return nil, err
		}
		refs = append(refs, image)
	}

	return refs, nil
}

func (s *Server) handleCastMemberAdd(w http.ResponseWriter, r *http.Request) {
	projectID, pErr := s.activeProjectID(r.Context())
	sceneID := chi.URLParam(r, "id")
	if sc, err := s.database.GetScene(sceneID); pErr != nil || err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
		http.Error(w, "scene not found", http.StatusNotFound)
		return
	}
	characterID := chi.URLParam(r, "character_id")
	scene, err := s.changeSceneCast(sceneID, characterID, true)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, scene)
}

func (s *Server) handleCastMemberDelete(w http.ResponseWriter, r *http.Request) {
	projectID, pErr := s.activeProjectID(r.Context())
	sceneID := chi.URLParam(r, "id")
	if sc, err := s.database.GetScene(sceneID); pErr != nil || err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
		http.Error(w, "scene not found", http.StatusNotFound)
		return
	}
	characterID := chi.URLParam(r, "character_id")
	scene, err := s.changeSceneCast(sceneID, characterID, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, scene)
}

func (s *Server) handleConversationalize(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	var body struct {
		SceneIDs     []string `json:"scene_ids"`
		Instruction  string   `json:"instruction"`
		IncludeShots bool     `json:"include_shots"`
		Preview      bool     `json:"preview"`
	}
	_ = decodeOptionalJSON(w, r, &body, 0)
	s.operation(w, r, &models.Op{Kind: "conversation", ProjectID: &projectID}, func(ctx context.Context) (any, error) {
		ids := body.SceneIDs
		if len(ids) == 0 {
			scenes, err := s.database.ListScenes(projectID)
			if err != nil {
				return nil, err
			}
			for _, scene := range scenes {
				ids = append(ids, scene.ID)
			}
		}
		updated := []models.Scene{}
		for _, id := range ids {
			scene, err := s.database.GetScene(id)
			if err != nil {
				return nil, err
			}
			if scene.ProjectID == nil || *scene.ProjectID != projectID {
				return nil, fmt.Errorf("scene is outside the active project")
			}
			var result struct {
				Summary string `json:"summary"`
			}
			err = s.agentJSON(ctx, "scene_agent", "Rewrite this scene to include natural character dialogue and clear staging. Preserve its events and duration. Return summary including dialogue.", scene.Title+"\n"+scene.Summary+"\nInstruction: "+body.Instruction, nil, &result)
			if err != nil {
				return nil, err
			}
			if result.Summary == "" {
				return nil, fmt.Errorf("AI session returned no conversational scene")
			}
			if !body.Preview {
				if oldSnap, err := json.Marshal(scene); err == nil {
					_, _ = s.database.CreateRevision("scene", scene.ID, oldSnap)
				}
			}
			scene.Summary = result.Summary
			if !body.Preview {
				if err = s.database.UpdateScene(scene); err != nil {
					return nil, err
				}
			}
			if body.IncludeShots && !body.Preview {
				drafts, err := s.agents.GenerateShots(ctx, scene.Title, scene.Summary, scene.Duration)
				if err != nil {
					return nil, err
				}
				replacement := make([]models.Shot, 0, len(drafts))
				for _, draft := range drafts {
					camera, movement := draft.Camera, draft.Movement
					replacement = append(replacement, models.Shot{SceneID: scene.ID, ShotOrder: draft.Order, Duration: draft.Duration, Prompt: draft.Prompt, Camera: &camera, Movement: &movement})
				}
				if err = s.database.ReplaceSceneShots(scene, replacement); err != nil {
					return nil, err
				}
			}
			updated = append(updated, *scene)
		}
		return map[string]any{"status": "converted", "scenes": updated, "preview": body.Preview}, nil
	})
}

func (s *Server) handleDevelopIdea(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Idea string `json:"idea"`
	}
	if err := decodeJSON(w, r, &body, 0); err != nil || body.Idea == "" {
		http.Error(w, "idea is required", http.StatusBadRequest)
		return
	}

	res, err := s.agents.DevelopIdea(r.Context(), body.Idea)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListScripts(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusInternalServerError)
		return
	}
	scripts, err := s.database.ListScripts(projectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if scripts == nil {
		scripts = []models.Script{}
	}
	writeJSON(w, http.StatusOK, scripts)
}

func (s *Server) handleCreateScript(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	var body struct {
		Title   string `json:"title"`
		Idea    string `json:"idea"`
		Summary string `json:"summary"`
	}
	if err := decodeJSON(w, r, &body, 32768); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	title := strings.TrimSpace(body.Title)
	if title == "" {
		title = "Untitled Episode"
	}
	if len(title) > 200 {
		http.Error(w, "title must be 200 characters or fewer", http.StatusBadRequest)
		return
	}
	sc := &models.Script{
		ProjectID: &projectID,
		Title:     title,
		Idea:      strings.TrimSpace(body.Idea),
		Summary:   strings.TrimSpace(body.Summary),
		DraftJSON: []byte("{}"),
	}
	if err := s.database.CreateScript(sc); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, sc)
}

func (s *Server) handleUpdateScript(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	var body struct {
		Title     *string         `json:"title"`
		Idea      *string         `json:"idea"`
		Summary   *string         `json:"summary"`
		DraftJSON json.RawMessage `json:"draft_json"`
	}
	if err := decodeJSON(w, r, &body, 65536); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if body.Title != nil {
		t := strings.TrimSpace(*body.Title)
		if t == "" || len(t) > 200 {
			http.Error(w, "title must be 1 to 200 characters", http.StatusBadRequest)
			return
		}
		body.Title = &t
	}
	if body.Title == nil && body.Idea == nil && body.Summary == nil && len(body.DraftJSON) == 0 {
		http.Error(w, "nothing to update", http.StatusBadRequest)
		return
	}
	id := chi.URLParam(r, "id")
	if cur, getErr := s.database.GetScript(id); getErr == nil && cur.ProjectID != nil && *cur.ProjectID == projectID {
		if snap, err := json.Marshal(cur); err == nil {
			_, _ = s.database.CreateRevision("script", id, snap)
		}
	}
	updated, err := s.database.UpdateScript(projectID, id, body.Title, body.Idea, body.Summary, body.DraftJSON)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "story not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteScript(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	deleteScenes := r.URL.Query().Get("keep_scenes") != "1" && r.URL.Query().Get("keep_scenes") != "true"
	deletedScenes, err := s.database.DeleteScript(projectID, chi.URLParam(r, "id"), deleteScenes)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "story not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted", "deleted_scenes": deletedScenes})
}
