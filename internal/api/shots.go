package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"videoflow-go/internal/models"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (s *Server) handleListProjectShots(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	shots, err := s.database.ListProjectShots(projectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if shots == nil {
		shots = []models.Shot{}
	}
	writeJSON(w, http.StatusOK, shots)
}

func (s *Server) handleListShots(w http.ResponseWriter, r *http.Request) {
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
	shots, err := s.database.ListShots(sceneID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if shots == nil {
		shots = []models.Shot{}
	}
	writeJSON(w, http.StatusOK, shots)
}

func (s *Server) handleCreateShot(w http.ResponseWriter, r *http.Request) {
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
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, defaultJSONLimit))
	if err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	var shot models.Shot
	var meta struct {
		ShotOrder         *int `json:"shot_order"`
		SyncSceneDuration bool `json:"sync_scene_duration"`
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &shot); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if err := json.Unmarshal(raw, &meta); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
	}
	shot.SceneID = sceneID
	if meta.ShotOrder == nil {
		existing, _ := s.database.ListShots(sceneID)
		if len(existing) == 0 {
			shot.ShotOrder = 0
		} else {
			maxOrder := existing[0].ShotOrder
			for _, ex := range existing[1:] {
				if ex.ShotOrder > maxOrder {
					maxOrder = ex.ShotOrder
				}
			}
			shot.ShotOrder = maxOrder + 1
		}
	}
	if shot.Duration <= 0 {
		shot.Duration = 5
	} else if shot.Duration > 15 {
		shot.Duration = 15
	}
	if err := s.database.CreateShot(&shot); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if meta.SyncSceneDuration || r.URL.Query().Get("sync_duration") == "1" || r.URL.Query().Get("sync_duration") == "true" {
		_ = s.syncSceneDurationFromShots(projectID, sceneID)
	}
	s.broker.Publish(map[string]any{"type": "scene_updated", "scene_id": sceneID, "project_id": projectID})
	writeJSON(w, http.StatusCreated, shot)
}

func (s *Server) handleUpdateShot(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	id := chi.URLParam(r, "id")
	shot, err := s.database.GetShot(id)
	if err != nil {
		http.Error(w, "shot not found", http.StatusNotFound)
		return
	}
	parent, err := s.database.GetScene(shot.SceneID)
	if err != nil || parent.ProjectID == nil || *parent.ProjectID != projectID {
		http.Error(w, "shot not found", http.StatusNotFound)
		return
	}

	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, defaultJSONLimit))
	if err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	var meta struct {
		ExpectedUpdatedAt *time.Time `json:"expected_updated_at"`
		SyncSceneDuration bool       `json:"sync_scene_duration"`
	}
	_ = json.Unmarshal(raw, &meta)
	if meta.ExpectedUpdatedAt != nil && !shot.UpdatedAt.Equal(*meta.ExpectedUpdatedAt) {
		http.Error(w, "shot changed; reload before saving", http.StatusConflict)
		return
	}

	updated := *shot
	prevUpdated := shot.UpdatedAt
	if err := json.Unmarshal(raw, &updated); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	updated.ID = id
	updated.UpdatedAt = prevUpdated
	if updated.SceneID == "" {
		updated.SceneID = parent.ID
	} else if updated.SceneID != parent.ID {
		targetScene, terr := s.database.GetScene(updated.SceneID)
		if terr != nil || targetScene.ProjectID == nil || *targetScene.ProjectID != projectID {
			http.Error(w, "target scene not found", http.StatusNotFound)
			return
		}
	}
	if updated.Duration <= 0 {
		updated.Duration = 1
	} else if updated.Duration > 15 {
		updated.Duration = 15
	}
	// Snapshot revision after request validation succeeds.
	oldSnap, _ := json.Marshal(shot)
	if _, err := s.database.CreateRevision("shot", id, oldSnap); err != nil {
		http.Error(w, "cannot save shot revision", 500)
		return
	}
	shot = &updated
	if err := s.database.UpdateShot(shot); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if meta.SyncSceneDuration || r.URL.Query().Get("sync_duration") == "1" || r.URL.Query().Get("sync_duration") == "true" {
		_ = s.syncSceneDurationFromShots(projectID, shot.SceneID)
		if parent.ID != shot.SceneID {
			_ = s.syncSceneDurationFromShots(projectID, parent.ID)
		}
	}
	s.broker.Publish(map[string]any{"type": "scene_updated", "scene_id": shot.SceneID, "project_id": projectID})
	writeJSON(w, http.StatusOK, shot)
}

func (s *Server) handleDeleteShot(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	id := chi.URLParam(r, "id")
	shot, err := s.database.GetShot(id)
	if err != nil {
		http.Error(w, "shot not found", http.StatusNotFound)
		return
	}
	scene, err := s.database.GetScene(shot.SceneID)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != projectID {
		http.Error(w, "shot not found", http.StatusNotFound)
		return
	}
	if snap, err := json.Marshal(shot); err == nil {
		_, _ = s.database.CreateRevision("shot", id, snap)
	}
	if err := s.database.DeleteShot(id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = s.scrubDeletedShotFromScene(projectID, scene.ID, id, r.URL.Query().Get("sync_duration") == "1" || r.URL.Query().Get("sync_duration") == "true")
	s.broker.Publish(map[string]any{"type": "scene_updated", "scene_id": scene.ID, "project_id": projectID})
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}

// Both entry points use the same validated, atomic scene-generation operation.
func (s *Server) handleExpandScene(w http.ResponseWriter, r *http.Request) {
	s.handleGenerateShots(w, r)
}

func (s *Server) handleGenerateShots(w http.ResponseWriter, r *http.Request) {
	projectID, pErr := s.activeProjectID(r.Context())
	sceneID := chi.URLParam(r, "id")
	scene, err := s.database.GetScene(sceneID)
	if pErr != nil || err != nil || scene.ProjectID == nil || *scene.ProjectID != projectID {
		http.Error(w, "scene not found", 404)
		return
	}
	var body struct {
		CharacterIDs *[]string `json:"character_ids"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err = decodeJSON(w, r, &body, 0); err != nil {
			http.Error(w, "invalid request body", 400)
			return
		}
	}
	if body.CharacterIDs != nil {
		scene.CharacterIDsJSON, _ = json.Marshal(*body.CharacterIDs)
		brief := sceneBrief(scene)
		brief.CharacterIDs = *body.CharacterIDs
		if scene.ProjectID != nil {
			if brief.Idea == "" {
				brief.Idea = scene.Summary
			}
			if err = s.prepareSavedBrief(*scene.ProjectID, &brief); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
		}
		var snapshot map[string]any
		if err = json.Unmarshal(scene.SceneJSON, &snapshot); err != nil && len(scene.SceneJSON) > 0 {
			http.Error(w, "scene metadata is invalid", http.StatusConflict)
			return
		}
		if snapshot == nil {
			snapshot = map[string]any{}
		}
		snapshot["generation_brief"] = brief
		scene.SceneJSON, _ = json.Marshal(snapshot)
	}
	if len(scene.CharacterIDsJSON) == 0 {
		scene.CharacterIDsJSON = []byte("[]")
	}
	notes, err := s.characterNotes(scene.ProjectID, scene.CharacterIDsJSON)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	s.operation(w, r, &models.Op{Kind: "shots", SceneID: &sceneID, ProjectID: scene.ProjectID}, func(ctx context.Context) (any, error) {
		brief := sceneBrief(scene)
		brief.Style = s.sceneVisualStyle(scene)
		drafts, err := s.agents.GenerateShots(brief.context(ctx), scene.Title, scene.Summary+"\n"+brief.prompt()+notes, scene.Duration, s.shotLines(scene)...)
		if err != nil {
			return nil, err
		}
		shots := []models.Shot{}
		for _, draft := range drafts {
			camera, movement := draft.Camera, draft.Movement
			shots = append(shots, models.Shot{SceneID: scene.ID, ShotOrder: draft.Order, Duration: draft.Duration, Prompt: draft.Prompt, Camera: &camera, Movement: &movement})
		}
		placeDraftLines(scene, shots, drafts)
		if err = s.database.ReplaceSceneShots(scene, shots); err != nil {
			return nil, err
		}
		return map[string]any{"scene_id": scene.ID, "shots": shots}, nil
	})
}

func (s *Server) handleReorderShots(w http.ResponseWriter, r *http.Request) {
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
		OrderedIDs []string `json:"ordered_ids"`
	}
	if err := decodeJSON(w, r, &body, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if err := s.database.ReorderShots(sceneID, body.OrderedIDs); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	shots, _ := s.database.ListShots(sceneID)
	if shots == nil {
		shots = []models.Shot{}
	}
	s.broker.Publish(map[string]any{"type": "scene_updated", "scene_id": sceneID, "project_id": projectID})
	writeJSON(w, http.StatusOK, shots)
}

func (s *Server) handleRefineShot(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	shotID := chi.URLParam(r, "id")
	shot, err := s.database.GetShot(shotID)
	if err != nil {
		http.Error(w, "shot not found", http.StatusNotFound)
		return
	}
	scene, err := s.database.GetScene(shot.SceneID)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != projectID {
		http.Error(w, "shot not found", http.StatusNotFound)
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
	if snap, err := json.Marshal(shot); err == nil {
		_, _ = s.database.CreateRevision("shot", shotID, snap)
	}
	shots, _ := s.database.ListShots(scene.ID)
	lines := sceneSpokenLines(scene)
	var ctxBuf strings.Builder
	fmt.Fprintf(&ctxBuf, "Scene: %s (%s)\n", scene.Title, scene.Summary)
	for _, sh := range shots {
		marker := ""
		if sh.ID == shot.ID {
			marker = " [TARGET]"
		}
		fmt.Fprintf(&ctxBuf, "Shot %d%s (%ds): %s\n", sh.ShotOrder+1, marker, sh.Duration, sh.Prompt)
	}
	for _, l := range lines {
		if l.ShotID == shot.ID {
			fmt.Fprintf(&ctxBuf, "Dialogue in target shot: %s\n", l.Text)
		}
	}
	fmt.Fprintf(&ctxBuf, "Target camera: %s\nTarget movement: %s\nInstruction: %s", derefString(shot.Camera), derefString(shot.Movement), body.Instruction)

	var result struct {
		Prompt   string `json:"prompt"`
		Camera   string `json:"camera,omitempty"`
		Movement string `json:"movement,omitempty"`
		Duration int    `json:"duration,omitempty"`
	}
	if err = s.agentJSON(r.Context(), "refine_agent", "Refine the target video shot using full scene context. Return prompt (and optional camera, movement, duration 1-15s if explicitly requested).", ctxBuf.String(), nil, &result); err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	if result.Prompt == "" {
		http.Error(w, "AI session returned an empty shot prompt", 502)
		return
	}
	shot.Prompt = result.Prompt
	if strings.TrimSpace(result.Camera) != "" {
		cam := strings.TrimSpace(result.Camera)
		shot.Camera = &cam
	}
	if strings.TrimSpace(result.Movement) != "" {
		mv := strings.TrimSpace(result.Movement)
		shot.Movement = &mv
	}
	durChanged := false
	if result.Duration >= 1 && result.Duration <= 15 && result.Duration != shot.Duration {
		shot.Duration = result.Duration
		durChanged = true
	}
	if err = s.database.UpdateShot(shot); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if durChanged {
		_ = s.syncSceneDurationFromShots(projectID, scene.ID)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"shot": shot,
		"note": "Refined shot based on instruction",
	})
}

func (s *Server) handleShotAssetAttach(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	shotID := chi.URLParam(r, "id")
	assetID := chi.URLParam(r, "asset_id")
	shot, err := s.database.GetShot(shotID)
	if err != nil {
		http.Error(w, "shot not found", http.StatusNotFound)
		return
	}
	sc, err := s.database.GetScene(shot.SceneID)
	if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
		http.Error(w, "shot not found", http.StatusNotFound)
		return
	}
	if a, aerr := s.database.GetAsset(assetID); aerr != nil || a.ProjectID == nil || *a.ProjectID != projectID {
		http.Error(w, "asset not found", http.StatusNotFound)
		return
	}
	if err := s.database.AttachShotAsset(shotID, assetID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	shot, _ = s.database.GetShot(shotID)
	writeJSON(w, http.StatusOK, shot)
}

func (s *Server) handleShotAssetDetach(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	shotID := chi.URLParam(r, "id")
	assetID := chi.URLParam(r, "asset_id")
	shot, err := s.database.GetShot(shotID)
	if err != nil {
		http.Error(w, "shot not found", http.StatusNotFound)
		return
	}
	sc, err := s.database.GetScene(shot.SceneID)
	if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
		http.Error(w, "shot not found", http.StatusNotFound)
		return
	}
	if err := s.database.DetachShotAsset(shotID, assetID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	shot, _ = s.database.GetShot(shotID)
	writeJSON(w, http.StatusOK, shot)
}

func (s *Server) syncSceneDurationFromShots(projectID, sceneID string) error {
	sc, err := s.database.GetScene(sceneID)
	if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
		return fmt.Errorf("scene not found")
	}
	shots, err := s.database.ListShots(sceneID)
	if err != nil {
		return err
	}
	if len(shots) == 0 {
		return nil
	}
	total := 0
	for _, sh := range shots {
		total += sh.Duration
	}
	if total > 0 && sc.Duration != total {
		sc.Duration = total
		return s.database.UpdateScene(sc)
	}
	return nil
}

func (s *Server) scrubDeletedShotFromScene(projectID, sceneID, shotID string, syncDuration bool) error {
	sc, err := s.database.GetScene(sceneID)
	if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
		return nil
	}
	var doc map[string]json.RawMessage
	_ = json.Unmarshal(sc.SceneJSON, &doc)
	if doc == nil {
		doc = map[string]json.RawMessage{}
	}
	changed := false
	lines := sceneSpokenLines(sc)
	for i := range lines {
		if lines[i].ShotID == shotID {
			lines[i].ShotID = ""
			lines[i].StartHint = nil
			changed = true
		}
	}
	if changed {
		doc["spoken_lines"], _ = json.Marshal(lines)
	}
	prod := sceneProduction(sc)
	for lid, sid := range prod.DialogueShots {
		if sid == shotID {
			delete(prod.DialogueShots, lid)
			changed = true
		}
	}
	if changed {
		doc["production"], _ = json.Marshal(prod)
		sc.SceneJSON, _ = json.Marshal(doc)
	}
	if syncDuration {
		if shots, e := s.database.ListShots(sceneID); e == nil && len(shots) > 0 {
			sum := 0
			for _, sh := range shots {
				sum += sh.Duration
			}
			if sum > 0 && sc.Duration != sum {
				sc.Duration = sum
				changed = true
			}
		}
	}
	if changed {
		return s.database.UpdateScene(sc)
	}
	return nil
}

func (s *Server) handleSplitShot(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	first, second, err := s.splitShot(projectID, chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"first": first, "second": second})
}

func (s *Server) splitShot(projectID, shotID string) (*models.Shot, *models.Shot, error) {
	sh, err := s.database.GetShot(shotID)
	if err != nil {
		return nil, nil, fmt.Errorf("shot not found")
	}
	sc, err := s.database.GetScene(sh.SceneID)
	if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
		return nil, nil, fmt.Errorf("shot not found")
	}
	if sh.Duration < 2 {
		return nil, nil, fmt.Errorf("shot must be at least 2 seconds to split")
	}
	if snap, err := json.Marshal(sh); err == nil {
		_, _ = s.database.CreateRevision("shot", sh.ID, snap)
	}
	leftDur := sh.Duration / 2
	rightDur := sh.Duration - leftDur
	sh.Duration = leftDur
	if err := s.database.UpdateShot(sh); err != nil {
		return nil, nil, err
	}
	second := &models.Shot{
		ID:           "shot_" + uuid.New().String()[:8],
		SceneID:      sh.SceneID,
		ShotOrder:    sh.ShotOrder + 1,
		Duration:     rightDur,
		Prompt:       sh.Prompt,
		Camera:       sh.Camera,
		Movement:     sh.Movement,
		AssetIDsJSON: append([]byte(nil), sh.AssetIDsJSON...),
		ShotJSON:     append([]byte(nil), sh.ShotJSON...),
	}
	if err := s.database.CreateShot(second); err != nil {
		return nil, nil, err
	}
	shots, _ := s.database.ListShots(sh.SceneID)
	sort.SliceStable(shots, func(i, j int) bool { return shots[i].ShotOrder < shots[j].ShotOrder })
	ordered := make([]string, 0, len(shots))
	for _, item := range shots {
		if item.ID == second.ID {
			continue
		}
		ordered = append(ordered, item.ID)
		if item.ID == sh.ID {
			ordered = append(ordered, second.ID)
		}
	}
	_ = s.database.ReorderShots(sh.SceneID, ordered)
	_ = s.syncSceneDurationFromShots(projectID, sh.SceneID)
	s.broker.Publish(map[string]any{"type": "scene_updated", "scene_id": sh.SceneID, "project_id": projectID})
	return sh, second, nil
}

func (s *Server) handleMergeShots(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	var body struct {
		ShotIDs []string `json:"shot_ids"`
	}
	if err := decodeJSON(w, r, &body, 8192); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	merged, err := s.mergeShots(projectID, body.ShotIDs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, merged)
}

func (s *Server) mergeShots(projectID string, shotIDs []string) (*models.Shot, error) {
	seenShot := map[string]bool{}
	uniqueIDs := make([]string, 0, len(shotIDs))
	for _, id := range shotIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || seenShot[trimmed] {
			continue
		}
		seenShot[trimmed] = true
		uniqueIDs = append(uniqueIDs, trimmed)
	}
	if len(uniqueIDs) < 2 {
		return nil, fmt.Errorf("at least 2 distinct shot_ids are required to merge")
	}
	shots := make([]*models.Shot, 0, len(uniqueIDs))
	var sceneID string
	totalDur := 0
	var prompts []string
	assetSeen := map[string]bool{}
	var assets []string
	for _, id := range uniqueIDs {
		sh, err := s.database.GetShot(id)
		if err != nil {
			return nil, fmt.Errorf("shot %q not found", id)
		}
		sc, err := s.database.GetScene(sh.SceneID)
		if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
			return nil, fmt.Errorf("shot %q not found", id)
		}
		if sceneID == "" {
			sceneID = sc.ID
		} else if sceneID != sc.ID {
			return nil, fmt.Errorf("all shots to merge must belong to the same scene")
		}
		shots = append(shots, sh)
		totalDur += sh.Duration
		if p := strings.TrimSpace(sh.Prompt); p != "" {
			prompts = append(prompts, p)
		}
		for _, aid := range models.IDList(sh.AssetIDsJSON) {
			if !assetSeen[aid] {
				assetSeen[aid] = true
				assets = append(assets, aid)
			}
		}
	}
	if totalDur > 15 {
		totalDur = 15
	}
	primary := shots[0]
	if snap, err := json.Marshal(primary); err == nil {
		_, _ = s.database.CreateRevision("shot", primary.ID, snap)
	}
	primary.Prompt = strings.Join(prompts, "; ")
	primary.Duration = totalDur
	primary.AssetIDsJSON, _ = json.Marshal(assets)
	if len(assets) == 0 {
		primary.AssetIDsJSON = json.RawMessage(`[]`)
	}
	if err := s.database.UpdateShot(primary); err != nil {
		return nil, err
	}
	// Reassign any spoken lines pointing at absorbed shots onto primary.
	sc, _ := s.database.GetScene(sceneID)
	if sc != nil {
		absorbed := map[string]bool{}
		for _, sh := range shots[1:] {
			absorbed[sh.ID] = true
		}
		lines := sceneSpokenLines(sc)
		changed := false
		for i := range lines {
			if absorbed[lines[i].ShotID] {
				lines[i].ShotID = primary.ID
				changed = true
			}
		}
		if changed {
			var doc map[string]json.RawMessage
			_ = json.Unmarshal(sc.SceneJSON, &doc)
			if doc == nil {
				doc = map[string]json.RawMessage{}
			}
			doc["spoken_lines"], _ = json.Marshal(lines)
			sc.SceneJSON, _ = json.Marshal(doc)
			_ = s.database.UpdateScene(sc)
		}
	}
	for _, sh := range shots[1:] {
		_ = s.database.DeleteShot(sh.ID)
	}
	_ = s.syncSceneDurationFromShots(projectID, sceneID)
	s.broker.Publish(map[string]any{"type": "scene_updated", "scene_id": sceneID, "project_id": projectID})
	return s.database.GetShot(primary.ID)
}

func (s *Server) handleDuplicateShot(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	dup, err := s.duplicateShot(projectID, chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusCreated, dup)
}

func (s *Server) duplicateShot(projectID, shotID string) (*models.Shot, error) {
	sh, err := s.database.GetShot(shotID)
	if err != nil {
		return nil, fmt.Errorf("shot not found")
	}
	sc, err := s.database.GetScene(sh.SceneID)
	if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
		return nil, fmt.Errorf("shot not found")
	}
	dup := &models.Shot{
		ID:           "shot_" + uuid.New().String()[:8],
		SceneID:      sh.SceneID,
		ShotOrder:    sh.ShotOrder + 1,
		Duration:     sh.Duration,
		Prompt:       sh.Prompt,
		Camera:       sh.Camera,
		Movement:     sh.Movement,
		AssetIDsJSON: append([]byte(nil), sh.AssetIDsJSON...),
		ShotJSON:     append([]byte(nil), sh.ShotJSON...),
	}
	if err := s.database.CreateShot(dup); err != nil {
		return nil, err
	}
	shots, _ := s.database.ListShots(sh.SceneID)
	sort.SliceStable(shots, func(i, j int) bool { return shots[i].ShotOrder < shots[j].ShotOrder })
	ordered := make([]string, 0, len(shots))
	for _, item := range shots {
		if item.ID == dup.ID {
			continue
		}
		ordered = append(ordered, item.ID)
		if item.ID == sh.ID {
			ordered = append(ordered, dup.ID)
		}
	}
	_ = s.database.ReorderShots(sh.SceneID, ordered)
	_ = s.syncSceneDurationFromShots(projectID, sh.SceneID)
	s.broker.Publish(map[string]any{"type": "scene_updated", "scene_id": sh.SceneID, "project_id": projectID})
	return s.database.GetShot(dup.ID)
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
