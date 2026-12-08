package api

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/go-chi/chi/v5"
	"net/http"
	"strings"
	"time"
	"videoflow-go/internal/costs"
	"videoflow-go/internal/db"
	"videoflow-go/internal/models"
)

func (s *Server) sceneReferenceState(ctx context.Context, scene *models.Scene) (map[string]any, error) {
	cast := models.IDList(scene.CharacterIDsJSON)
	ids := append([]string{}, s.sceneBoundAssets(scene)...)
	missingCharacters := []string{}
	for _, id := range cast {
		c, e := s.database.GetCharacter(id)
		if e != nil || c.ProjectID == nil || *c.ProjectID != *scene.ProjectID {
			missingCharacters = append(missingCharacters, id)
			continue
		}
		refs := models.IDList(c.ReferenceAssetIDsJSON)
		if len(refs) == 0 {
			missingCharacters = append(missingCharacters, id)
		}
		ids = append(ids, refs...)
	}
	selected := map[string]bool{}
	for _, id := range ids {
		selected[id] = true
	}
	assets, err := s.database.ListAssets(*scene.ProjectID)
	if err != nil {
		return nil, err
	}
	references, boards := []models.Asset{}, []models.Asset{}
	missing := []string{}
	for _, a := range assets {
		if selected[a.ID] {
			references = append(references, a)
			delete(selected, a.ID)
		}
		var metadata struct {
			Scene string `json:"scene_id"`
		}
		_ = json.Unmarshal(a.MetadataJSON, &metadata) // unreadable metadata belongs to no scene
		if a.Type == "storyboard" && metadata.Scene == scene.ID {
			boards = append(boards, a)
		}
	}
	for id := range selected {
		missing = append(missing, id)
	}
	current := ""
	if _, snapshot, e := s.directorGenerationContext(guidedStoryContext(ctx, *scene.ProjectID, nil), scene.ProjectID, scene.ID, nil); e == nil {
		current = snapshot.Revision
	}
	referenceLimit := 8
	provider := strings.TrimSpace(sceneProduction(scene).Provider)
	if provider == "" {
		provider, _ = s.routes().MediaSelection("video")
	}
	if host := costs.HostByName(provider); host != nil && host.References > referenceLimit {
		referenceLimit = host.References
	}
	hasMissing := len(missing) > 0 || len(missingCharacters) > 0
	hasExcludedOrUnavailable := false
	overLimit := len(references) > referenceLimit
	ready := !hasMissing && !overLimit
	for i := range references {
		a := &references[i]
		if !models.ReferenceApproved(a.MetadataJSON) {
			hasExcludedOrUnavailable = true
			ready = false
		}
		if _, e := s.imageURL(a); e != nil {
			hasExcludedOrUnavailable = true
			ready = false
		}
	}
	referenceBlockReason := ""
	if !ready {
		switch {
		case overLimit:
			referenceBlockReason = "too_many_references"
		case hasExcludedOrUnavailable && !hasMissing:
			referenceBlockReason = "excluded_references"
		default:
			referenceBlockReason = "missing_references"
		}
	}
	inputRevision, e := s.sceneInputRevision(scene)
	if e != nil {
		return nil, e
	}
	boardReady := false
	activeBoard := ""
	boardsByID := make(map[string]*models.Asset, len(boards))
	for i := range boards {
		boardsByID[boards[i].ID] = &boards[i]
	}
	active := models.IDList(scene.AssetIDsJSON)
	for i := len(active) - 1; i >= 0; i-- {
		a := boardsByID[active[i]]
		if a == nil || !ready || !models.ReferenceApproved(a.MetadataJSON) {
			continue
		}
		var metadata struct {
			Revision string `json:"director_context_revision"`
			Inputs   string `json:"scene_input_revision"`
		}
		_ = json.Unmarshal(a.MetadataJSON, &metadata) // unreadable metadata has no revisions
		if metadata.Inputs != "" && metadata.Inputs != inputRevision {
			continue
		}
		if metadata.Revision != current && !(metadata.Revision == "" && len(references) == 0) {
			continue
		}
		if _, e := s.imageURL(a); e == nil {
			boardReady = true
			activeBoard = a.ID
			break
		}
	}
	return map[string]any{"scene_id": scene.ID, "title": scene.Title, "updated_at": scene.UpdatedAt, "asset_ids": s.sceneBoundAssets(scene), "references": references, "storyboards": boards, "missing_asset_ids": missing, "missing_character_ids": missingCharacters, "references_ready": ready, "reference_limit": referenceLimit, "reference_block_reason": referenceBlockReason, "storyboard_ready": boardReady, "active_storyboard_id": activeBoard, "scene_input_revision": inputRevision, "context_revision": current}, nil
}

// latestSceneStoryboard returns the scene's most recently selected non-rejected storyboard
// (matching AssetIDsJSON order first, falling back to newest created storyboard), or nil.
func latestSceneStoryboard(scene *models.Scene, boards []models.Asset) *models.Asset {
	byID := make(map[string]*models.Asset, len(boards))
	for i := range boards {
		byID[boards[i].ID] = &boards[i]
	}
	ids := models.IDList(scene.AssetIDsJSON)
	for i := len(ids) - 1; i >= 0; i-- {
		if a := byID[ids[i]]; a != nil && models.ReferenceApproved(a.MetadataJSON) {
			return a
		}
	}
	for i := range boards {
		if models.ReferenceApproved(boards[i].MetadataJSON) {
			return &boards[i]
		}
	}
	return nil
}

// setSceneTransitionStoryboard pins production.transition to "storyboard" so auto-chaining
// does not override an explicitly tweaked, selected, or uploaded scene opening image.
func setSceneTransitionStoryboard(scene *models.Scene) {
	if scene == nil {
		return
	}
	var doc map[string]any
	if len(scene.SceneJSON) > 0 {
		_ = json.Unmarshal(scene.SceneJSON, &doc)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	prod, _ := doc["production"].(map[string]any)
	if prod == nil {
		prod = map[string]any{}
	}
	prod["transition"] = "storyboard"
	doc["production"] = prod
	scene.SceneJSON = voiceJSON(doc)
}
func (s *Server) handleSceneReferences(w http.ResponseWriter, r *http.Request) {
	project, err := s.activeProjectID(r.Context())
	scene, e := s.database.GetScene(chi.URLParam(r, "id"))
	if err != nil || e != nil || scene.ProjectID == nil || *scene.ProjectID != project {
		http.Error(w, "scene not found", 404)
		return
	}
	state, e := s.sceneReferenceState(r.Context(), scene)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	writeJSON(w, 200, state)
}
func (s *Server) handleSetSceneReference(w http.ResponseWriter, r *http.Request) {
	project, err := s.activeProjectID(r.Context())
	scene, e := s.database.GetScene(chi.URLParam(r, "id"))
	if err != nil || e != nil || scene.ProjectID == nil || *scene.ProjectID != project {
		http.Error(w, "scene not found", 404)
		return
	}
	assetID := chi.URLParam(r, "asset_id")
	attach := r.Method == http.MethodPost
	asset, e := s.database.GetAsset(assetID)
	if attach {
		if e != nil || asset.ProjectID == nil || *asset.ProjectID != project {
			http.Error(w, "asset not found", 404)
			return
		}
		if !isPropLikeType(asset.Type) && !isLocationType(asset.Type) && asset.Type != "style_reference" {
			http.Error(w, "choose a prop, product, logo, style reference, or location; character references follow the scene cast", 400)
			return
		}
	} else {
		bound := false
		for _, id := range s.sceneBoundAssets(scene) {
			if id == assetID {
				bound = true
			}
		}
		if !bound {
			http.Error(w, "reference is not selected in this scene", 404)
			return
		}
	}
	var body struct {
		Expected time.Time `json:"expected_updated_at"`
		Replace  string    `json:"replace_asset_id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil || body.Expected.IsZero() {
		http.Error(w, "expected_updated_at is required", 400)
		return
	}
	if attach {
		var metadata map[string]any
		_ = json.Unmarshal(asset.MetadataJSON, &metadata) // unreadable metadata has no review verdict
		if metadata["consistency_review"] == "rejected" {
			http.Error(w, "rejected assets cannot be used as scene references", 409)
			return
		}
		if _, e = s.imageURL(asset); e != nil {
			http.Error(w, "asset image is unavailable", 409)
			return
		}
	}
	if body.Replace != "" {
		if !attach || body.Replace == assetID {
			http.Error(w, "invalid version replacement", 400)
			return
		}
		previous, e := s.database.GetAsset(body.Replace)
		bothLocations := e == nil && isLocationType(previous.Type) && isLocationType(asset.Type)
		sameVariant := e == nil && previous.Type == asset.Type && assetVariantGroup(previous) == assetVariantGroup(asset)
		if e != nil || previous.ProjectID == nil || *previous.ProjectID != project || (!bothLocations && !sameVariant) {
			http.Error(w, "replacement must be another background or a version of the same project asset", 409)
			return
		}
	}
	if e = s.database.SetSceneReference(project, scene.ID, assetID, attach, body.Replace, body.Expected); e != nil {
		http.Error(w, e.Error(), 409)
		return
	}
	scene, _ = s.database.GetScene(scene.ID)
	state, e := s.sceneReferenceState(r.Context(), scene)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	s.broker.Publish(map[string]any{"type": "scene_references_changed", "scene_id": scene.ID})
	writeJSON(w, 200, state)
}
func (s *Server) handleAssetUsage(w http.ResponseWriter, r *http.Request) {
	project, err := s.activeProjectID(r.Context())
	a, e := s.database.GetAsset(chi.URLParam(r, "id"))
	if err != nil || e != nil || a.ProjectID == nil || *a.ProjectID != project {
		http.Error(w, "asset not found", 404)
		return
	}
	uses, e := s.database.AssetUses(project, a.ID)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	if value, ok := s.referenceLocks.Load("asset-version:" + a.ID); ok && len(value.(chan struct{})) > 0 {
		uses = append(uses, db.AssetUse{Kind: "generation", ID: a.ID, Name: "Asset version generation"})
	}
	stale := false
	if a.Type == "storyboard" {
		var metadata struct {
			Scene  string `json:"scene_id"`
			Inputs string `json:"scene_input_revision"`
		}
		_ = json.Unmarshal(a.MetadataJSON, &metadata) // unreadable metadata belongs to no scene
		if metadata.Scene != "" {
			if revision, e := s.currentSceneInputRevision(metadata.Scene); e == nil {
				stale = metadata.Inputs != revision
			}
		}
	}
	writeJSON(w, 200, map[string]any{"asset_id": a.ID, "uses": uses, "can_delete": len(uses) == 0, "review_stale": stale})
}

// sceneBoundAssets also recognizes legacy scene attachments; old projects keep their saved props.
func (s *Server) sceneBoundAssets(scene *models.Scene) []string {
	ids := append([]string{}, sceneStoryAssetIDs(scene)...)
	seen := map[string]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	attached := models.IDList(scene.AssetIDsJSON)
	for _, id := range attached {
		if seen[id] {
			continue
		}
		asset, err := s.database.GetAsset(id)
		if err == nil && asset.ProjectID != nil && scene.ProjectID != nil && *asset.ProjectID == *scene.ProjectID && (isPropLikeType(asset.Type) || isLocationType(asset.Type) || asset.Type == "style_reference") {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	return ids
}

func (s *Server) bindLocationToScene(project, sceneID, assetID string, replaceExisting bool) error {
	scene, err := s.database.GetScene(sceneID)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != project {
		return fmt.Errorf("scene not found")
	}
	existing := []string{}
	already := false
	for _, id := range s.sceneBoundAssets(scene) {
		if id == assetID {
			already = true
		}
		if a, e := s.database.GetAsset(id); e == nil && isLocationType(a.Type) {
			existing = append(existing, id)
		}
	}
	if replaceExisting {
		replaceID := ""
		for _, oldID := range existing {
			if oldID == assetID {
				continue
			}
			if replaceID == "" && !already {
				replaceID = oldID
				continue
			}
			if e := s.database.SetSceneReference(project, scene.ID, oldID, false, "", scene.UpdatedAt); e != nil {
				return e
			}
			scene, err = s.database.GetScene(sceneID)
			if err != nil {
				return err
			}
		}
		if !already {
			if e := s.database.SetSceneReference(project, scene.ID, assetID, true, replaceID, scene.UpdatedAt); e != nil {
				return e
			}
		}
	} else if !already {
		if e := s.database.SetSceneReference(project, scene.ID, assetID, true, "", scene.UpdatedAt); e != nil {
			return e
		}
	}
	s.broker.Publish(map[string]any{"type": "scene_references_changed", "scene_id": sceneID})
	return nil
}

func (s *Server) handleBatchBackground(w http.ResponseWriter, r *http.Request) {
	project, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", 400)
		return
	}
	var body struct {
		AssetID         string   `json:"asset_id"`
		SceneIDs        []string `json:"scene_ids"`
		ScriptID        string   `json:"script_id"`
		AllScenes       bool     `json:"all_scenes"`
		ReplaceExisting *bool    `json:"replace_existing"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&body) != nil || body.AssetID == "" {
		http.Error(w, "asset_id is required", 400)
		return
	}
	asset, err := s.database.GetAsset(body.AssetID)
	if err != nil || asset.ProjectID == nil || *asset.ProjectID != project {
		http.Error(w, "background asset not found", 404)
		return
	}
	if !isLocationType(asset.Type) {
		http.Error(w, "choose a location or background asset", 400)
		return
	}
	var metadata map[string]any
	_ = json.Unmarshal(asset.MetadataJSON, &metadata)
	if metadata["consistency_review"] == "rejected" {
		http.Error(w, "rejected assets cannot be used as scene references", 409)
		return
	}
	if _, err = s.imageURL(asset); err != nil {
		http.Error(w, "asset image is unavailable", 409)
		return
	}
	allScenes, err := s.database.ListScenes(project)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	byID := map[string]models.Scene{}
	for _, sc := range allScenes {
		byID[sc.ID] = sc
	}
	targets := []string{}
	seen := map[string]bool{}
	if len(body.SceneIDs) > 0 {
		for _, id := range body.SceneIDs {
			if _, ok := byID[id]; !ok {
				http.Error(w, "scene not found in active project", 404)
				return
			}
			if !seen[id] {
				seen[id] = true
				targets = append(targets, id)
			}
		}
	} else if body.ScriptID != "" {
		for _, sc := range allScenes {
			if sc.ScriptID != nil && *sc.ScriptID == body.ScriptID && !seen[sc.ID] {
				seen[sc.ID] = true
				targets = append(targets, sc.ID)
			}
		}
	} else if body.AllScenes {
		for _, sc := range allScenes {
			if !seen[sc.ID] {
				seen[sc.ID] = true
				targets = append(targets, sc.ID)
			}
		}
	}
	if len(targets) == 0 {
		http.Error(w, "choose at least one scene or story", 400)
		return
	}
	replace := body.ReplaceExisting == nil || *body.ReplaceExisting
	for _, sceneID := range targets {
		if err = s.bindLocationToScene(project, sceneID, asset.ID, replace); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
	}
	writeJSON(w, 200, map[string]any{"asset_id": asset.ID, "updated_scene_ids": targets})
}
