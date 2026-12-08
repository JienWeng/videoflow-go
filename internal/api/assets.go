package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"videoflow-go/internal/models"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (s *Server) handleListAssets(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusInternalServerError)
		return
	}
	assets, err := s.database.ListAssets(projectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if assets == nil {
		assets = []models.Asset{}
	}
	writeJSON(w, http.StatusOK, assets)
}

func normalizeAssetType(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	if t == "background" {
		return "location"
	}
	return t
}

func isLocationType(t string) bool {
	t = strings.ToLower(strings.TrimSpace(t))
	return t == "location" || t == "background"
}

func isPropLikeType(t string) bool {
	t = strings.ToLower(strings.TrimSpace(t))
	return t == "prop" || t == "product" || t == "logo"
}

func (s *Server) handleAssetTypes(w http.ResponseWriter, r *http.Request) {
	types := []string{
		"character_reference",
		"storyboard",
		"location",
		"prop",
		"product",
		"logo",
		"style_reference",
		"video_reference",
		"audio_reference",
		"voice",
		"output_video",
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"types": types})
}

func (s *Server) handleGetAsset(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	project, projectErr := s.activeProjectID(r.Context())
	asset, err := s.database.GetAsset(id)
	if projectErr != nil || err != nil || asset.ProjectID == nil || *asset.ProjectID != project {
		http.Error(w, "asset not found", 404)
		return
	}
	writeJSON(w, http.StatusOK, asset)
}

func (s *Server) handleDeleteAsset(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	project, e := s.activeProjectID(r.Context())
	asset, err := s.database.GetAsset(id)
	if e != nil || err != nil || asset.ProjectID == nil || *asset.ProjectID != project {
		http.Error(w, "asset not found", 404)
		return
	}
	value, _ := s.referenceLocks.LoadOrStore("asset-version:"+id, make(chan struct{}, 1))
	lock := value.(chan struct{})
	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
	default:
		http.Error(w, "an asset version is still generating; wait before deleting", 409)
		return
	}
	filePath := asset.FilePath
	force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
	if force {
		detached, err := s.database.ForceDeleteAsset(project, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				http.Error(w, "asset not found", 404)
				return
			}
			http.Error(w, err.Error(), 500)
			return
		}
		s.removeAssetFileIfUnreferenced(filePath)
		writeJSON(w, http.StatusOK, map[string]any{"status": "deleted", "detached_from": detached})
		return
	}
	uses, err := s.database.DeleteUnusedAsset(project, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "asset not found", 404)
			return
		}
		http.Error(w, err.Error(), 500)
		return
	}
	if len(uses) > 0 {
		writeJSON(w, 409, map[string]any{"error": "This shared asset is still in use. Remove its active bindings before deleting it.", "uses": uses})
		return
	}
	s.removeAssetFileIfUnreferenced(filePath)
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted", "detached_from": 0})
}

func (s *Server) removeAssetFileIfUnreferenced(relPath string) {
	if relPath == "" {
		return
	}
	if unreferenced := s.database.FilterUnreferencedMediaPaths([]string{relPath}); len(unreferenced) > 0 {
		s.removeStoragePaths(unreferenced)
	}
}

func validateUploadedImage(file io.ReadSeeker) (string, error) {
	headerBytes := make([]byte, 512)
	n, _ := file.Read(headerBytes)
	if _, err := file.Seek(0, 0); err != nil {
		return "", errors.New("could not inspect uploaded image")
	}
	contentType := http.DetectContentType(headerBytes[:n])
	extensions := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}
	normal, ok := extensions[contentType]
	if !ok {
		return "", errors.New("reference must contain an actual PNG, JPEG, GIF or WebP image")
	}
	if contentType != "image/webp" {
		config, _, err := image.DecodeConfig(io.LimitReader(file, 50<<20))
		if err != nil || config.Width <= 0 || config.Height <= 0 || config.Width > 16384 || config.Height > 16384 || int64(config.Width)*int64(config.Height) > 100000000 {
			return "", errors.New("reference image is invalid or exceeds supported dimensions")
		}
		if _, err := file.Seek(0, 0); err != nil {
			return "", errors.New("could not read uploaded image")
		}
	}
	return normal, nil
}

func (s *Server) handleReplaceAssetFile(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	project, projErr := s.activeProjectID(r.Context())
	asset, err := s.database.GetAsset(id)
	if projErr != nil || err != nil || asset.ProjectID == nil || *asset.ProjectID != project {
		http.Error(w, "asset not found", http.StatusNotFound)
		return
	}
	value, _ := s.referenceLocks.LoadOrStore("asset-version:"+asset.ID, make(chan struct{}, 1))
	lock := value.(chan struct{})
	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
	default:
		http.Error(w, "an image update for this asset is already running", http.StatusConflict)
		return
	}
	if snap, serr := json.Marshal(asset); serr == nil {
		_, _ = s.database.CreateRevision("asset", asset.ID, snap)
	}
	oldPath := asset.FilePath
	r.Body = http.MaxBytesReader(w, r.Body, 500<<20)
	if err := r.ParseMultipartForm(500 << 20); err != nil {
		http.Error(w, "file too large", http.StatusBadRequest)
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, _, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "missing file parameter", http.StatusBadRequest)
		return
	}
	defer file.Close()

	ext, err := validateUploadedImage(file)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	destDir := filepath.Join(s.cfg.StorageRoot, "assets")
	if err := os.MkdirAll(destDir, 0755); err != nil {
		http.Error(w, "failed to prepare upload storage", http.StatusInternalServerError)
		return
	}
	destName := asset.ID + "-" + uuid.New().String()[:8] + ext
	destPath := filepath.Join(destDir, destName)
	out, err := os.Create(destPath)
	if err != nil {
		http.Error(w, "failed to save file", http.StatusInternalServerError)
		return
	}
	saved := false
	defer func() {
		out.Close()
		if !saved {
			os.Remove(destPath)
		}
	}()
	if _, err := io.Copy(out, file); err != nil {
		http.Error(w, "failed to write file", http.StatusInternalServerError)
		return
	}
	meta := map[string]any{}
	if len(asset.MetadataJSON) > 0 {
		_ = json.Unmarshal(asset.MetadataJSON, &meta)
	}
	if meta == nil {
		meta = map[string]any{}
	}
	delete(meta, "self_check")
	meta["uploaded"] = true
	if asset.FilePath != "" {
		meta["previous_file_path"] = asset.FilePath
	}
	if rev, _ := meta["consistency_review"].(string); rev == "rejected" {
		meta["consistency_review"] = "ready"
	}
	rawMeta, _ := json.Marshal(meta)
	relPath := filepath.ToSlash(filepath.Join("storage", "assets", destName))
	if err := s.database.UpdateAssetFile(asset.ID, relPath, rawMeta); err != nil {
		http.Error(w, "failed to save asset to db", http.StatusInternalServerError)
		return
	}
	saved = true
	if oldPath != "" && oldPath != relPath {
		s.removeAssetFileIfUnreferenced(oldPath)
	}
	updated, err := s.database.GetAsset(asset.ID)
	if err != nil {
		http.Error(w, "failed to reload asset", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleUploadAsset(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 500<<20)
	if err := r.ParseMultipartForm(500 << 20); err != nil { // 50 MB
		http.Error(w, "file too large", http.StatusBadRequest)
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "missing file parameter", http.StatusBadRequest)
		return
	}
	defer file.Close()

	assetType := normalizeAssetType(r.FormValue("type"))
	if assetType == "" {
		assetType = normalizeAssetType(r.FormValue("asset_type"))
	}
	if assetType == "" {
		assetType = "character_reference"
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if len(name) > 200 {
		http.Error(w, "asset name must be at most 200 bytes", http.StatusBadRequest)
		return
	}
	if name == "" {
		name = header.Filename
	}
	description := strings.TrimSpace(r.FormValue("description"))
	if len(description) > 8000 {
		http.Error(w, "description is too long", http.StatusBadRequest)
		return
	}

	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	characterID := r.FormValue("character_id")
	if characterID != "" {
		c, err := s.database.GetCharacter(characterID)
		if err != nil || c.ProjectID == nil || *c.ProjectID != projectID {
			http.Error(w, "character not found in active project", http.StatusBadRequest)
			return
		}
	}

	destDir := filepath.Join(s.cfg.StorageRoot, "assets")
	if err := os.MkdirAll(destDir, 0755); err != nil {
		http.Error(w, "failed to prepare upload storage", 500)
		return
	}

	assetID := "asset_" + uuid.New().String()[:8]
	ext := strings.ToLower(filepath.Ext(header.Filename))
	if assetType == "character_reference" || ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" || ext == ".webp" {
		normal, err := validateUploadedImage(file)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ext = normal
	}
	destPath := filepath.Join(destDir, assetID+ext)

	out, err := os.Create(destPath)
	if err != nil {
		http.Error(w, "failed to save file", http.StatusInternalServerError)
		return
	}
	saved := false
	defer func() {
		out.Close()
		if !saved {
			os.Remove(destPath)
		}
	}()

	if _, err := io.Copy(out, file); err != nil {
		http.Error(w, "failed to write file", http.StatusInternalServerError)
		return
	}

	asset := &models.Asset{
		ID:           assetID,
		ProjectID:    &projectID,
		Type:         assetType,
		Name:         name,
		Description:  description,
		FilePath:     filepath.ToSlash(filepath.Join("storage", "assets", assetID+ext)),
		TagsJSON:     []byte("[]"),
		MetadataJSON: []byte(`{"uploaded":true}`),
	}
	if characterID != "" {
		asset.CharacterID = &characterID
	}
	if err := s.database.CreateUploadedAsset(asset); err != nil {
		http.Error(w, "failed to save asset to db", http.StatusInternalServerError)
		return
	}

	saved = true
	writeJSON(w, http.StatusOK, asset)
}

func (s *Server) handleRecogniseAsset(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	asset, err := s.database.GetAsset(id)
	if err != nil {
		http.Error(w, "asset not found", http.StatusNotFound)
		return
	}

	project, _ := s.activeProjectID(r.Context())
	if asset.ProjectID == nil || *asset.ProjectID != project {
		http.Error(w, "asset not found in active project", 404)
		return
	}
	var body struct {
		Description string `json:"description"`
	}
	_ = decodeOptionalJSON(w, r, &body, 0)

	image, err := s.imageURL(asset)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	var result struct {
		Description string   `json:"description"`
		Tags        []string `json:"tags"`
	}
	if err = s.agentJSON(r.Context(), "asset_recogniser", "Describe the visible subjects, appearance, objects and visual style. Return description and tags.", "User notes: "+body.Description, []string{image}, &result); err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	if result.Description == "" {
		http.Error(w, "AI session returned no description", 502)
		return
	}
	asset.Description = result.Description
	asset.TagsJSON, _ = json.Marshal(result.Tags)
	if asset.ProjectID == nil {
		http.Error(w, "asset project unavailable", 409)
		return
	}
	if err = s.database.UpdateAssetRecognition(*asset.ProjectID, asset.ID, asset.Description, asset.TagsJSON); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	asset, _ = s.database.GetAsset(asset.ID)
	writeJSON(w, http.StatusOK, asset)
}
