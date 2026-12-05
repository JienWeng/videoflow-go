package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"videoflow-go/internal/models"
)

type storyboardRequest struct {
	Instruction   string `json:"instruction"`
	EditCurrent   *bool  `json:"edit_current,omitempty"`
	SourceAssetID string `json:"source_asset_id,omitempty"`
}

func (s *Server) activeProjectScene(ctx context.Context, sceneID string) (*models.Scene, string, error) {
	project, err := s.activeProjectID(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("no active project")
	}
	scene, err := s.database.GetScene(sceneID)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != project {
		return nil, "", fmt.Errorf("scene not found")
	}
	return scene, project, nil
}

func (s *Server) sceneStoryboardList(projectID, sceneID string) ([]models.Asset, error) {
	assets, err := s.database.ListAssets(projectID)
	if err != nil {
		return nil, err
	}
	boards := []models.Asset{}
	for _, a := range assets {
		if a.Type != "storyboard" {
			continue
		}
		var meta struct {
			Scene string `json:"scene_id"`
		}
		_ = json.Unmarshal(a.MetadataJSON, &meta)
		if meta.Scene == sceneID {
			boards = append(boards, a)
		}
	}
	return boards, nil
}

func assetBelongsToScene(scene *models.Scene, asset *models.Asset) bool {
	if scene == nil || asset == nil {
		return false
	}
	var meta struct {
		Scene string `json:"scene_id"`
	}
	_ = json.Unmarshal(asset.MetadataJSON, &meta)
	if meta.Scene == scene.ID {
		return true
	}
	for _, id := range models.IDList(scene.AssetIDsJSON) {
		if id == asset.ID {
			return true
		}
	}
	return false
}

func (s *Server) resolveStoryboardSource(scene *models.Scene, projectID string, req storyboardRequest) (*models.Asset, int, error) {
	if req.SourceAssetID != "" {
		asset, err := s.database.GetAsset(req.SourceAssetID)
		if err != nil || asset.ProjectID == nil || *asset.ProjectID != projectID || asset.Type != "storyboard" || !assetBelongsToScene(scene, asset) {
			return nil, http.StatusNotFound, fmt.Errorf("source storyboard not found for this scene")
		}
		if !models.ReferenceApproved(asset.MetadataJSON) {
			return nil, http.StatusConflict, fmt.Errorf("rejected scene images cannot be edited; choose or generate another version")
		}
		return asset, 0, nil
	}
	if req.EditCurrent != nil && !*req.EditCurrent {
		return nil, 0, nil
	}
	boards, err := s.sceneStoryboardList(projectID, scene.ID)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	source := latestSceneStoryboard(scene, boards)
	if req.EditCurrent != nil && *req.EditCurrent && source == nil {
		return nil, http.StatusConflict, fmt.Errorf("generate a scene image first before tweaking it")
	}
	return source, 0, nil
}

func (s *Server) handleStoryboard(w http.ResponseWriter, r *http.Request) {
	sceneID := chi.URLParam(r, "id")
	scene, projectID, err := s.activeProjectScene(r.Context(), sceneID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	var req storyboardRequest
	if err := decodeOptionalJSON(w, r, &req, 16<<10); err != nil {
		http.Error(w, "invalid storyboard options", http.StatusBadRequest)
		return
	}
	req.Instruction = strings.TrimSpace(req.Instruction)
	if len(req.Instruction) > 2000 {
		http.Error(w, "tweak instruction must be at most 2000 bytes", http.StatusBadRequest)
		return
	}
	if req.EditCurrent != nil && *req.EditCurrent && req.Instruction == "" {
		http.Error(w, "describe what to tweak in the scene image", http.StatusBadRequest)
		return
	}
	source, code, srcErr := s.resolveStoryboardSource(scene, projectID, req)
	if srcErr != nil {
		http.Error(w, srcErr.Error(), code)
		return
	}
	editMode := (req.EditCurrent != nil && *req.EditCurrent) || (req.Instruction != "" && req.EditCurrent == nil && source != nil)
	s.operation(w, r, &models.Op{Kind: "storyboard", SceneID: &sceneID, ProjectID: scene.ProjectID}, func(ctx context.Context) (any, error) {
		return s.generateSceneStoryboard(ctx, sceneID, projectID, req, editMode)
	})
}

func (s *Server) storyboardShotListText(id string) (string, error) {
	shots, err := s.database.ListShots(id)
	if err != nil {
		return "", err
	}
	notes := ""
	for _, shot := range shots {
		notes += fmt.Sprintf("\nShot %d (%d seconds): %s", shot.ShotOrder, shot.Duration, shot.Prompt)
		if shot.Camera != nil {
			notes += " Camera: " + *shot.Camera
		}
		if shot.Movement != nil {
			notes += " Movement: " + *shot.Movement
		}
	}
	return notes, nil
}

func (s *Server) storyboardEditCandidates(ctx context.Context, scene *models.Scene, source *models.Asset, instruction string) ([]models.Asset, error) {
	sourceURL, err := s.imageURL(source)
	if err != nil {
		return nil, fmt.Errorf("source scene image file is unavailable: %w", err)
	}
	ctx, err = s.bindSceneInputs(ctx, scene)
	if err != nil {
		return nil, err
	}
	sceneRefs, err := s.sceneReferences(scene)
	if err != nil {
		return nil, err
	}
	// Keep the image being edited first as Reference Image 1, followed by up to 7 scene identity refs.
	refs := []string{sourceURL}
	for _, ref := range sceneRefs {
		if ref != sourceURL && len(refs) < 8 {
			refs = append(refs, ref)
		}
	}
	brief := sceneBrief(scene)
	brief.Style = s.sceneVisualStyle(scene)
	shotList, err := s.storyboardShotListText(scene.ID)
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, storyboardEditKey{}, storyboardEditSpec{SourceAssetID: source.ID, Instruction: instruction})
	editPrompt := fmt.Sprintf(
		"Edit Reference Image 1 (the current opening photo for scene %q). Apply ONLY this tweak: %s\nKeep Reference Image 1's existing composition, camera framing, characters, poses, outfits, background, lighting, and visual style unchanged except where needed for the tweak. Use any remaining reference images only to keep character and prop/location identities consistent. Output ONE single full-frame image (never a collage, split screen, before/after, or grid).\nScene context: %s. %s\n%s",
		scene.Title, instruction, scene.Title, scene.Summary, brief.prompt(),
	)
	if shotList != "" {
		editPrompt += "\nShot context (for character/action fidelity while editing Reference Image 1):" + shotList
	}
	assets, err := s.generateAssets(brief.context(ctx), scene.ProjectID, nil, scene.ID, scene.Title+" storyboard (tweaked)", "storyboard", editPrompt, scene.AspectRatio, refs)
	if err != nil {
		return nil, err
	}
	if len(assets) == 0 {
		return nil, fmt.Errorf("no storyboard image returned")
	}
	return assets, nil
}

func (s *Server) generateSceneStoryboard(ctx context.Context, sceneID, projectID string, req storyboardRequest, editMode bool) (any, error) {
	unlock, err := s.lockSceneRender(sceneID)
	if err != nil {
		return nil, err
	}
	defer unlock()

	current, _, err := s.activeProjectScene(ctx, sceneID)
	if err != nil {
		return nil, err
	}
	beforeRev, err := s.sceneInputRevision(current)
	if err != nil {
		return nil, err
	}

	var assets []models.Asset
	editedFromID := ""
	if editMode {
		source, _, srcErr := s.resolveStoryboardSource(current, projectID, req)
		if srcErr != nil {
			return nil, srcErr
		}
		if source == nil {
			return nil, fmt.Errorf("generate a scene image first before tweaking it")
		}
		editedFromID = source.ID
		assets, err = s.storyboardEditCandidates(ctx, current, source, req.Instruction)
	} else {
		correction := ""
		if req.Instruction != "" {
			correction = "\nAdditional visual direction for this scene image: " + req.Instruction
		}
		assets, err = s.storyboardCandidates(ctx, current, correction)
	}
	if err != nil {
		return nil, err
	}

	// Guard against concurrent edits made while image generation ran so we neither
	// clobber the user's new text/shots nor attach a stale opening image as current.
	latest, err := s.database.GetScene(sceneID)
	if err != nil {
		return nil, err
	}
	afterRev, err := s.sceneInputRevision(latest)
	if err != nil {
		return nil, err
	}
	if afterRev != beforeRev {
		return nil, fmt.Errorf("scene changed while the image was generating; kept your latest edits — generate or tweak the scene image again")
	}

	if editMode || req.Instruction != "" {
		setSceneTransitionStoryboard(latest)
	}
	res, err := s.attachStoryboard(latest, assets)
	if err != nil {
		return nil, err
	}
	s.broker.Publish(map[string]any{"type": "scene_references_changed", "scene_id": latest.ID})

	out, _ := res.(map[string]any)
	if out == nil {
		out = map[string]any{"scene_id": latest.ID, "asset_id": assets[0].ID, "storyboard_url": "/" + assets[0].FilePath}
	}
	out["tweaked"] = editMode
	if editedFromID != "" {
		out["edited_from_asset_id"] = editedFromID
	}
	out["transition"] = sceneProduction(latest).Transition
	return out, nil
}

func (s *Server) selectSceneStoryboard(ctx context.Context, projectID, sceneID, assetID string) (*models.Scene, *models.Asset, int, error) {
	scene, err := s.database.GetScene(sceneID)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != projectID {
		return nil, nil, http.StatusNotFound, fmt.Errorf("scene not found")
	}
	asset, err := s.database.GetAsset(strings.TrimSpace(assetID))
	if err != nil || asset.ProjectID == nil || *asset.ProjectID != projectID || asset.Type != "storyboard" || !assetBelongsToScene(scene, asset) {
		return nil, nil, http.StatusNotFound, fmt.Errorf("storyboard not found for this scene")
	}
	if !models.ReferenceApproved(asset.MetadataJSON) {
		return nil, nil, http.StatusConflict, fmt.Errorf("rejected scene images cannot be selected; choose another version")
	}
	if _, err := s.imageURL(asset); err != nil {
		return nil, nil, http.StatusConflict, fmt.Errorf("storyboard image file is unavailable")
	}

	unlock, err := s.lockSceneRender(sceneID)
	if err != nil {
		return nil, nil, http.StatusConflict, err
	}
	defer unlock()

	latest, err := s.database.GetScene(sceneID)
	if err != nil || latest.ProjectID == nil || *latest.ProjectID != projectID {
		return nil, nil, http.StatusNotFound, fmt.Errorf("scene not found")
	}
	asset, err = s.database.GetAsset(asset.ID)
	if err != nil || asset.ProjectID == nil || *asset.ProjectID != projectID {
		return nil, nil, http.StatusNotFound, fmt.Errorf("storyboard not found")
	}
	inputRevision, err := s.sceneInputRevision(latest)
	if err != nil {
		return nil, nil, http.StatusInternalServerError, err
	}
	_, snapshot, err := s.directorGenerationContext(guidedStoryContext(ctx, projectID, nil), latest.ProjectID, latest.ID, nil)
	if err != nil {
		return nil, nil, http.StatusInternalServerError, err
	}
	var fields map[string]any
	_ = json.Unmarshal(asset.MetadataJSON, &fields)
	if fields == nil {
		fields = map[string]any{}
	}
	fields["scene_id"] = latest.ID
	fields["scene_input_revision"] = inputRevision
	fields["director_context_revision"] = snapshot.Revision
	fields["director_context"] = snapshot
	fields["consistency_review"] = "approved"
	asset.MetadataJSON, _ = json.Marshal(fields)
	if err := s.database.UpdateAsset(asset); err != nil {
		return nil, nil, http.StatusInternalServerError, err
	}

	setSceneTransitionStoryboard(latest)
	if _, err := s.attachStoryboard(latest, []models.Asset{*asset}); err != nil {
		return nil, nil, http.StatusInternalServerError, err
	}
	s.broker.Publish(map[string]any{"type": "scene_references_changed", "scene_id": latest.ID})
	return latest, asset, http.StatusOK, nil
}

func (s *Server) handleSelectStoryboard(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	sceneID := chi.URLParam(r, "id")
	var body struct {
		AssetID string `json:"asset_id"`
	}
	if err := decodeJSON(w, r, &body, 4096); err != nil || strings.TrimSpace(body.AssetID) == "" {
		http.Error(w, "asset_id is required", http.StatusBadRequest)
		return
	}
	latest, asset, status, err := s.selectSceneStoryboard(r.Context(), projectID, sceneID, body.AssetID)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}

	state, _ := s.sceneReferenceState(r.Context(), latest)
	writeJSON(w, http.StatusOK, map[string]any{
		"scene_id":       latest.ID,
		"asset_id":       asset.ID,
		"storyboard_url": "/" + asset.FilePath,
		"transition":     sceneProduction(latest).Transition,
		"state":          state,
	})
}

func (s *Server) handleUploadStoryboard(w http.ResponseWriter, r *http.Request) {
	sceneID := chi.URLParam(r, "id")
	_, projectID, err := s.activeProjectScene(r.Context(), sceneID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 25<<20)
	if err := r.ParseMultipartForm(25 << 20); err != nil {
		http.Error(w, "file too large or invalid form", http.StatusBadRequest)
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, _, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "missing file parameter", http.StatusBadRequest)
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, (25<<20)+1))
	if err != nil || len(data) == 0 || len(data) > 25<<20 {
		http.Error(w, "invalid scene image upload", http.StatusBadRequest)
		return
	}
	kind := http.DetectContentType(data)
	extensions := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}
	ext, ok := extensions[kind]
	if !ok {
		http.Error(w, "scene image must be a PNG, JPEG or WebP image", http.StatusBadRequest)
		return
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16384 || cfg.Height > 16384 || int64(cfg.Width)*int64(cfg.Height) > 64_000_000 {
		http.Error(w, "scene image is invalid or exceeds supported dimensions", http.StatusBadRequest)
		return
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		http.Error(w, "scene image is corrupt or unreadable", http.StatusBadRequest)
		return
	}

	unlock, err := s.lockSceneRender(sceneID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	defer unlock()

	latest, _, err := s.activeProjectScene(r.Context(), sceneID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	inputRevision, err := s.sceneInputRevision(latest)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, snapshot, err := s.directorGenerationContext(guidedStoryContext(r.Context(), projectID, nil), latest.ProjectID, latest.ID, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	id := "asset_" + uuid.New().String()[:8]
	destPath := filepath.Join(s.cfg.StorageRoot, "assets", id+ext)
	if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		http.Error(w, "failed to prepare storage", http.StatusInternalServerError)
		return
	}
	if err := os.WriteFile(destPath, data, 0644); err != nil {
		http.Error(w, "failed to save uploaded image", http.StatusInternalServerError)
		return
	}
	metadata, _ := json.Marshal(map[string]any{
		"scene_id":                  latest.ID,
		"media_type":                kind,
		"scene_input_revision":      inputRevision,
		"director_context_revision": snapshot.Revision,
		"director_context":          snapshot,
		"consistency_review":        "approved",
		"uploaded":                  true,
		"user_tweaked":              true,
	})
	asset := models.Asset{
		ID:           id,
		ProjectID:    &projectID,
		Type:         "storyboard",
		Name:         latest.Title + " storyboard (uploaded)",
		Description:  "Uploaded scene image",
		FilePath:     filepath.ToSlash(filepath.Join("storage", "assets", id+ext)),
		TagsJSON:     json.RawMessage(`[]`),
		MetadataJSON: metadata,
	}
	if err := s.database.CreateAsset(&asset); err != nil {
		_ = os.Remove(destPath)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	setSceneTransitionStoryboard(latest)
	if _, err := s.attachStoryboard(latest, []models.Asset{asset}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.broker.Publish(map[string]any{"type": "scene_references_changed", "scene_id": latest.ID})
	writeJSON(w, http.StatusCreated, map[string]any{
		"scene_id":       latest.ID,
		"asset_id":       asset.ID,
		"storyboard_url": "/" + asset.FilePath,
		"asset":          asset,
		"transition":     sceneProduction(latest).Transition,
	})
}
