package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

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
	id := chi.URLParam(r, "id")
	scene, err := s.database.GetScene(id)
	if err != nil {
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
	id := chi.URLParam(r, "id")
	scene, err := s.database.GetScene(id)
	if err != nil {
		http.Error(w, "scene not found", http.StatusNotFound)
		return
	}

	previousCast := string(scene.CharacterIDsJSON)
	previousProject := scene.ProjectID
	previousUpdated := scene.UpdatedAt
	// Snapshot revision before update
	oldSnap, _ := json.Marshal(scene)
	if _, err := s.database.CreateRevision("scene", id, oldSnap); err != nil {
		http.Error(w, "cannot save scene revision", 500)
		return
	}

	if err := decodeJSON(w, r, scene, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	scene.ID = id
	scene.ProjectID = previousProject
	scene.UpdatedAt = previousUpdated
	if string(scene.CharacterIDsJSON) != previousCast {
		var ids []string
		if json.Unmarshal(scene.CharacterIDsJSON, &ids) != nil {
			http.Error(w, "invalid cast", 400)
			return
		}
		if err := s.setSceneCast(scene, ids); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}
	if err := s.database.UpdateScene(scene); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, scene)
}

func (s *Server) handleDeleteScene(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	shots, _ := s.database.ListShots(id)
	if err := s.database.DeleteScene(id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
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
	sceneID := chi.URLParam(r, "id")
	scene, err := s.database.GetScene(sceneID)
	if err != nil {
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
	var result struct {
		Title   string `json:"title"`
		Summary string `json:"summary"`
	}
	if err = s.agentJSON(r.Context(), "refine_agent", "Refine the scene according to the instruction. Return title and summary; preserve the scene's intent.", fmt.Sprintf("Title: %s\nSummary: %s\nInstruction: %s", scene.Title, scene.Summary, body.Instruction), nil, &result); err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	if result.Title == "" || result.Summary == "" {
		http.Error(w, "AI session returned incomplete refined scene", 502)
		return
	}
	scene.Title = result.Title
	scene.Summary = result.Summary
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
	sceneID := chi.URLParam(r, "id")
	characterID := chi.URLParam(r, "character_id")
	scene, err := s.changeSceneCast(sceneID, characterID, true)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, scene)
}

func (s *Server) handleCastMemberDelete(w http.ResponseWriter, r *http.Request) {
	sceneID := chi.URLParam(r, "id")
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
				for _, draft := range drafts {
					camera, movement := draft.Camera, draft.Movement
					shot := &models.Shot{SceneID: scene.ID, ShotOrder: draft.Order, Duration: draft.Duration, Prompt: draft.Prompt, Camera: &camera, Movement: &movement}
					if err = s.database.CreateShot(shot); err != nil {
						return nil, err
					}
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

func (s *Server) handleUpdateScript(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	if err := decodeJSON(w, r, &body, 4096); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	title := strings.TrimSpace(body.Title)
	if title == "" || len(title) > 200 {
		http.Error(w, "title must be 1 to 200 characters", http.StatusBadRequest)
		return
	}
	updated, err := s.database.UpdateScriptTitle(projectID, chi.URLParam(r, "id"), title)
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
