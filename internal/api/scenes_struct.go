package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"videoflow-go/internal/models"
)

type sceneBriefPatch struct {
	StorytellingID   *string `json:"storytelling_id,omitempty"`
	Resolution       *string `json:"resolution,omitempty"`
	Language         *string `json:"language,omitempty"`
	ConversationMode *string `json:"conversation_mode,omitempty"`
	Tone             *string `json:"tone,omitempty"`
	Audience         *string `json:"audience,omitempty"`
	Platform         *string `json:"platform,omitempty"`
	Music            *string `json:"music,omitempty"`
	Style            *string `json:"style,omitempty"`
	PresetID         *string `json:"style_preset_id,omitempty"`
	Instruction      *string `json:"instruction,omitempty"`
}

func (s *Server) cancelRenderJobBestEffort(jobID string) {
	job, err := s.database.GetRenderJob(jobID)
	if err != nil || !job.Active() || job.Status == models.StatusReconciliationRequired {
		return
	}
	canceledPool := false
	if s.workers != nil {
		canceledPool = s.workers.CancelJob(jobID)
	}
	if ok, _ := s.database.CancelRenderJob(jobID, "Canceled by user."); ok {
		s.broker.Publish(map[string]any{"type": "job_updated", "job_id": job.ID, "status": models.StatusCanceled, "project_id": job.ProjectID})
		return
	}
	// If an orphaned job was left in stage='submitting' with no active worker on this pool,
	// mark it reconciliation_required rather than leaving it permanently stuck running.
	if !canceledPool && job.Stage != nil && *job.Stage == "submitting" {
		msg := "Stopped while submitting this request; check with the video service before retrying."
		job.Status = models.StatusReconciliationRequired
		job.Error = &msg
		if ok, _ := s.database.UpdateRenderJobIfNotCanceled(job); ok {
			s.broker.Publish(map[string]any{"type": "job_updated", "job_id": job.ID, "status": job.Status, "project_id": job.ProjectID})
		}
	}
}

func (s *Server) compactSceneOrders(projectID string) {
	all, err := s.database.ListScenes(projectID)
	if err != nil || len(all) < 2 {
		return
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].SceneOrder != all[j].SceneOrder {
			return all[i].SceneOrder < all[j].SceneOrder
		}
		return all[i].CreatedAt.Before(all[j].CreatedAt)
	})
	ids := make([]string, len(all))
	for i := range all {
		ids[i] = all[i].ID
	}
	_ = s.database.ReorderScenes(projectID, ids)
}

func (s *Server) insertSceneAfter(projectID string, base *models.Scene, created *models.Scene, shots []models.Shot, lines []SpokenLine) error {
	all, err := s.database.ListScenes(projectID)
	if err != nil {
		return err
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].SceneOrder != all[j].SceneOrder {
			return all[i].SceneOrder < all[j].SceneOrder
		}
		return all[i].CreatedAt.Before(all[j].CreatedAt)
	})
	created.SceneOrder = base.SceneOrder + 1
	if err := s.database.CreateScene(created); err != nil {
		return err
	}
	for i := range shots {
		sh := shots[i]
		sh.ID = ""
		sh.SceneID = created.ID
		sh.ShotOrder = i
		if err := s.database.CreateShot(&sh); err != nil {
			return err
		}
		// Remap spoken line shot_id if line previously pointed to old shot ID
		for li := range lines {
			if lines[li].ShotID == shots[i].ID {
				lines[li].ShotID = sh.ID
			}
		}
	}
	if lines != nil {
		if fresh, e := s.database.GetScene(created.ID); e == nil {
			created.UpdatedAt = fresh.UpdatedAt
		}
		var doc map[string]json.RawMessage
		_ = json.Unmarshal(created.SceneJSON, &doc)
		if doc == nil {
			doc = map[string]json.RawMessage{}
		}
		doc["spoken_lines"], _ = json.Marshal(lines)
		created.SceneJSON, _ = json.Marshal(doc)
		_ = s.database.UpdateScene(created)
	}
	ordered := make([]string, 0, len(all)+1)
	inserted := false
	for _, sc := range all {
		ordered = append(ordered, sc.ID)
		if sc.ID == base.ID {
			ordered = append(ordered, created.ID)
			inserted = true
		}
	}
	if !inserted {
		ordered = append(ordered, created.ID)
	}
	if len(ordered) >= 2 {
		_ = s.database.ReorderScenes(projectID, ordered)
	}
	return nil
}

func (s *Server) handleUpdateSceneBrief(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	id := chi.URLParam(r, "id")
	var patch sceneBriefPatch
	if err := decodeJSON(w, r, &patch, 32768); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	updated, err := s.applySceneBriefPatch(projectID, id, patch)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) applySceneBriefPatch(projectID, sceneID string, patch sceneBriefPatch) (*models.Scene, error) {
	scene, err := s.database.GetScene(sceneID)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != projectID {
		return nil, fmt.Errorf("scene not found")
	}
	if snap, err := json.Marshal(scene); err == nil {
		_, _ = s.database.CreateRevision("scene", scene.ID, snap)
	}
	brief := sceneBrief(scene)
	if patch.StorytellingID != nil {
		brief.StorytellingID = strings.TrimSpace(*patch.StorytellingID)
	}
	if patch.Resolution != nil {
		res := strings.TrimSpace(*patch.Resolution)
		if res == "" {
			res = "auto"
		}
		brief.Resolution = res
	}
	if patch.Language != nil {
		brief.Language = strings.TrimSpace(*patch.Language)
	}
	if patch.ConversationMode != nil {
		brief.ConversationMode = strings.TrimSpace(*patch.ConversationMode)
	}
	if patch.Tone != nil {
		brief.Tone = strings.TrimSpace(*patch.Tone)
	}
	if patch.Audience != nil {
		brief.Audience = strings.TrimSpace(*patch.Audience)
	}
	if patch.Platform != nil {
		brief.Platform = strings.TrimSpace(*patch.Platform)
	}
	if patch.Music != nil {
		brief.Music = strings.TrimSpace(*patch.Music)
	}
	if patch.Style != nil {
		brief.Style = strings.TrimSpace(*patch.Style)
	}
	if patch.PresetID != nil {
		brief.PresetID = strings.TrimSpace(*patch.PresetID)
	}
	if patch.Instruction != nil {
		brief.Instruction = strings.TrimSpace(*patch.Instruction)
	}
	var doc map[string]json.RawMessage
	_ = json.Unmarshal(scene.SceneJSON, &doc)
	if doc == nil {
		doc = map[string]json.RawMessage{}
	}
	doc["generation_brief"], _ = json.Marshal(brief)
	scene.SceneJSON, _ = json.Marshal(doc)
	if err := s.database.UpdateScene(scene); err != nil {
		return nil, err
	}
	s.broker.Publish(map[string]any{"type": "scene_updated", "scene_id": scene.ID, "project_id": projectID})
	return scene, nil
}

func (s *Server) handleSplitScene(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	var body struct {
		AfterShotID string `json:"after_shot_id"`
		SplitIndex  int    `json:"split_index"`
	}
	_ = decodeOptionalJSON(w, r, &body, 4096)
	first, second, err := s.splitScene(projectID, chi.URLParam(r, "id"), body.AfterShotID, body.SplitIndex)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"first": first, "second": second})
}

func (s *Server) splitScene(projectID, sceneID, afterShotID string, splitIndex int) (*models.Scene, *models.Scene, error) {
	scene, err := s.database.GetScene(sceneID)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != projectID {
		return nil, nil, fmt.Errorf("scene not found")
	}
	shots, err := s.database.ListShots(sceneID)
	if err != nil {
		return nil, nil, err
	}
	if len(shots) < 2 {
		return nil, nil, fmt.Errorf("scene needs at least 2 shots to split")
	}
	cut := len(shots) / 2
	if strings.TrimSpace(afterShotID) != "" {
		found := false
		for i, sh := range shots {
			if sh.ID == strings.TrimSpace(afterShotID) {
				cut = i + 1
				found = true
				break
			}
		}
		if !found {
			return nil, nil, fmt.Errorf("after_shot_id not found in scene")
		}
	} else if splitIndex > 0 {
		cut = splitIndex
	}
	if cut <= 0 || cut >= len(shots) {
		return nil, nil, fmt.Errorf("split point must leave at least 1 shot on each side")
	}

	if snap, err := json.Marshal(scene); err == nil {
		_, _ = s.database.CreateRevision("scene", scene.ID, snap)
	}
	leftShots, rightShots := shots[:cut], shots[cut:]
	rightShotIDs := map[string]bool{}
	for _, sh := range rightShots {
		rightShotIDs[sh.ID] = true
	}
	lines := sceneSpokenLines(scene)
	var leftLines, rightLines []SpokenLine
	for _, l := range lines {
		if l.ShotID != "" && rightShotIDs[l.ShotID] {
			rightLines = append(rightLines, l)
		} else if l.ShotID == "" && len(lines) > 1 && len(leftLines) >= (len(lines)+1)/2 {
			rightLines = append(rightLines, l)
		} else {
			leftLines = append(leftLines, l)
		}
	}
	leftDur, rightDur := 0, 0
	for _, sh := range leftShots {
		leftDur += sh.Duration
	}
	for _, sh := range rightShots {
		rightDur += sh.Duration
	}

	var leftDoc, rightDoc map[string]json.RawMessage
	_ = json.Unmarshal(scene.SceneJSON, &leftDoc)
	_ = json.Unmarshal(scene.SceneJSON, &rightDoc)
	if leftDoc == nil {
		leftDoc = map[string]json.RawMessage{}
	}
	if rightDoc == nil {
		rightDoc = map[string]json.RawMessage{}
	}
	if leftLines != nil {
		leftDoc["spoken_lines"], _ = json.Marshal(leftLines)
	} else {
		leftDoc["spoken_lines"] = json.RawMessage(`[]`)
	}
	rightDoc["spoken_lines"] = json.RawMessage(`[]`)

	// Filter non-storyboard assets to keep shared location/props.
	pinnedAssets := []string{}
	for _, aid := range models.IDList(scene.AssetIDsJSON) {
		if a, e := s.database.GetAsset(aid); e == nil && a.Type != "storyboard" {
			pinnedAssets = append(pinnedAssets, aid)
		}
	}
	pinnedJSON, _ := json.Marshal(pinnedAssets)
	if len(pinnedAssets) == 0 {
		pinnedJSON = json.RawMessage(`[]`)
	}

	second := &models.Scene{
		ProjectID:        scene.ProjectID,
		ScriptID:         scene.ScriptID,
		Title:            scene.Title + " (Part 2)",
		Summary:          scene.Summary,
		Duration:         rightDur,
		AspectRatio:      scene.AspectRatio,
		CharacterIDsJSON: append([]byte(nil), scene.CharacterIDsJSON...),
		AssetIDsJSON:     pinnedJSON,
	}
	second.SceneJSON, _ = json.Marshal(rightDoc)
	if err := s.insertSceneAfter(projectID, scene, second, rightShots, rightLines); err != nil {
		return nil, nil, err
	}

	if fresh, fe := s.database.GetScene(scene.ID); fe == nil {
		scene.UpdatedAt = fresh.UpdatedAt
	}
	scene.Duration = leftDur
	scene.SceneJSON, _ = json.Marshal(leftDoc)
	if err := s.database.UpdateScene(scene); err != nil {
		return nil, nil, err
	}
	if err := s.database.ReplaceSceneShots(scene, leftShots); err != nil {
		return nil, nil, err
	}
	s.broker.Publish(map[string]any{"type": "scene_updated", "scene_id": scene.ID, "project_id": projectID})
	return scene, second, nil
}

func (s *Server) handleMergeScenes(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	var body struct {
		SceneIDs []string `json:"scene_ids"`
	}
	if err := decodeJSON(w, r, &body, 8192); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	merged, err := s.mergeScenes(projectID, body.SceneIDs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, merged)
}

func (s *Server) mergeScenes(projectID string, sceneIDs []string) (*models.Scene, error) {
	if len(sceneIDs) < 2 {
		return nil, fmt.Errorf("at least 2 scene_ids are required to merge")
	}
	scenes := make([]*models.Scene, 0, len(sceneIDs))
	seen := map[string]bool{}
	for _, id := range sceneIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return nil, fmt.Errorf("duplicate or empty scene_id")
		}
		seen[id] = true
		sc, err := s.database.GetScene(id)
		if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
			return nil, fmt.Errorf("scene %q not found", id)
		}
		scenes = append(scenes, sc)
	}
	primary := scenes[0]
	if snap, err := json.Marshal(primary); err == nil {
		_, _ = s.database.CreateRevision("scene", primary.ID, snap)
	}

	var combinedShots []models.Shot
	var combinedLines []SpokenLine
	castSeen := map[string]bool{}
	var combinedCast []string
	assetSeen := map[string]bool{}
	var combinedAssets []string
	var summaries []string
	totalDur := 0

	for _, sc := range scenes {
		totalDur += sc.Duration
		if s := strings.TrimSpace(sc.Summary); s != "" {
			summaries = append(summaries, s)
		}
		for _, cid := range models.IDList(sc.CharacterIDsJSON) {
			if !castSeen[cid] {
				castSeen[cid] = true
				combinedCast = append(combinedCast, cid)
			}
		}
		for _, aid := range models.IDList(sc.AssetIDsJSON) {
			if !assetSeen[aid] {
				if a, e := s.database.GetAsset(aid); e == nil && (a.Type != "storyboard" || sc.ID == primary.ID) {
					assetSeen[aid] = true
					combinedAssets = append(combinedAssets, aid)
				}
			}
		}
		shots, _ := s.database.ListShots(sc.ID)
		idMap := map[string]string{}
		for _, sh := range shots {
			newSh := sh
			oldID := sh.ID
			if sc.ID != primary.ID {
				newSh.ID = "shot_" + uuid.New().String()[:8]
			}
			newSh.SceneID = primary.ID
			newSh.ShotOrder = len(combinedShots)
			idMap[oldID] = newSh.ID
			combinedShots = append(combinedShots, newSh)
		}
		for _, l := range sceneSpokenLines(sc) {
			if mapped := idMap[l.ShotID]; mapped != "" {
				l.ShotID = mapped
			}
			combinedLines = append(combinedLines, l)
		}
	}
	var doc map[string]json.RawMessage
	_ = json.Unmarshal(primary.SceneJSON, &doc)
	if doc == nil {
		doc = map[string]json.RawMessage{}
	}
	if len(combinedLines) > 0 {
		doc["spoken_lines"], _ = json.Marshal(combinedLines)
	}
	primary.Summary = strings.Join(summaries, "\n")
	primary.Duration = totalDur
	primary.CharacterIDsJSON, _ = json.Marshal(combinedCast)
	if len(combinedCast) == 0 {
		primary.CharacterIDsJSON = json.RawMessage(`[]`)
	}
	primary.AssetIDsJSON, _ = json.Marshal(combinedAssets)
	if len(combinedAssets) == 0 {
		primary.AssetIDsJSON = json.RawMessage(`[]`)
	}
	primary.SceneJSON, _ = json.Marshal(doc)
	if err := s.database.ReplaceSceneShots(primary, combinedShots); err != nil {
		return nil, err
	}
	if err := s.database.UpdateScene(primary); err != nil {
		return nil, err
	}
	for _, sc := range scenes[1:] {
		_ = s.database.DeleteScene(sc.ID)
	}
	s.compactSceneOrders(projectID)
	s.broker.Publish(map[string]any{"type": "scene_updated", "scene_id": primary.ID, "project_id": projectID})
	return s.database.GetScene(primary.ID)
}

func (s *Server) handleDuplicateScene(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	dup, err := s.duplicateScene(projectID, chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusCreated, dup)
}

func (s *Server) duplicateScene(projectID, sceneID string) (*models.Scene, error) {
	orig, err := s.database.GetScene(sceneID)
	if err != nil || orig.ProjectID == nil || *orig.ProjectID != projectID {
		return nil, fmt.Errorf("scene not found")
	}
	shots, _ := s.database.ListShots(orig.ID)
	lines := sceneSpokenLines(orig)
	var doc map[string]json.RawMessage
	_ = json.Unmarshal(orig.SceneJSON, &doc)
	if doc == nil {
		doc = map[string]json.RawMessage{}
	}
	doc["spoken_lines"] = json.RawMessage(`[]`)

	pinned := []string{}
	for _, aid := range models.IDList(orig.AssetIDsJSON) {
		if a, e := s.database.GetAsset(aid); e == nil && a.Type != "storyboard" {
			pinned = append(pinned, aid)
		}
	}
	pinnedJSON, _ := json.Marshal(pinned)
	if len(pinned) == 0 {
		pinnedJSON = json.RawMessage(`[]`)
	}
	dup := &models.Scene{
		ProjectID:        orig.ProjectID,
		ScriptID:         orig.ScriptID,
		Title:            orig.Title + " (Copy)",
		Summary:          orig.Summary,
		Duration:         orig.Duration,
		AspectRatio:      orig.AspectRatio,
		CharacterIDsJSON: append([]byte(nil), orig.CharacterIDsJSON...),
		AssetIDsJSON:     pinnedJSON,
	}
	dup.SceneJSON, _ = json.Marshal(doc)
	if err := s.insertSceneAfter(projectID, orig, dup, shots, lines); err != nil {
		return nil, err
	}
	s.broker.Publish(map[string]any{"type": "scene_updated", "scene_id": dup.ID, "project_id": projectID})
	return s.database.GetScene(dup.ID)
}
