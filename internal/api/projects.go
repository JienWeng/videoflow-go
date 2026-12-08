package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"videoflow-go/internal/composition"
	"videoflow-go/internal/db"

	"videoflow-go/internal/models"

	"github.com/go-chi/chi/v5"
)

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.database.ListProjects()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if projects == nil {
		projects = []models.Project{}
	}
	writeJSON(w, http.StatusOK, projects)
}

func (s *Server) handleGetActiveProject(w http.ResponseWriter, r *http.Request) {
	if projectID, err := s.activeProjectID(r.Context()); err == nil && projectID != "" {
		if proj, pErr := s.database.GetProject(projectID); pErr == nil {
			writeJSON(w, http.StatusOK, proj)
			return
		}
	}
	proj, err := s.database.GetActiveProject()
	if err != nil {
		http.Error(w, "no active project", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, proj)
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decodeJSON(w, r, &body, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if body.Name == "" {
		body.Name = "Untitled Project"
	}
	proj, err := s.database.CreateProject(body.Name, body.Description)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, proj)
}

func (s *Server) handleActivateProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.database.ActivateProject(id); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "active_project_id": id})
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
	}
	if err := decodeJSON(w, r, &body, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	p, err := s.database.GetProject(id)
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	if body.Name != nil {
		p.Name = *body.Name
	}
	if body.Description != nil {
		p.Description = *body.Description
	}
	if err := s.database.UpdateProject(id, p.Name, p.Description); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	p, err = s.database.GetProject(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	assets, _ := s.database.ListAssets(id)
	outputPaths, _ := s.database.ListProjectOutputPaths(id)
	if err := s.database.DeleteProject(id); err != nil {
		status := 500
		if errors.Is(err, sql.ErrNoRows) {
			status = 404
		} else if errors.Is(err, db.ErrProjectBusy) {
			status = 409
			if summary := s.database.ProjectBusySummary(id); summary != "" {
				writeJSON(w, status, map[string]any{
					"error":      fmt.Sprintf("%s (%s)", err.Error(), summary),
					"code":       "project_busy",
					"project_id": id,
				})
				return
			}
		}
		http.Error(w, err.Error(), status)
		return
	}
	candidates := make([]string, 0, len(assets)+len(outputPaths))
	for _, a := range assets {
		candidates = append(candidates, a.FilePath)
	}
	candidates = append(candidates, outputPaths...)
	s.removeStoragePaths(s.database.FilterUnreferencedMediaPaths(candidates))
	if composition.ValidID(id) {
		_ = os.RemoveAll(filepath.Join(s.compositionRoot(), id))
		_ = os.RemoveAll(filepath.Join(filepath.Dir(s.cfg.DatabasePath), ".videoflow-agent-workspaces", id))
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleExportProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	p, err := s.database.GetProject(id)
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	bundle := models.ProjectBundle{Project: *p}
	bundle.Characters, err = s.database.ListCharacters(id)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	bundle.Scenes, err = s.database.ListScenes(id)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	bundle.Assets, err = s.database.ListAssets(id)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	bundle.Scripts, err = s.database.ListScripts(id)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	bundle.Style, _ = s.database.GetStyleGuide(id)
	for _, scene := range bundle.Scenes {
		shots, err := s.database.ListShots(scene.ID)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		bundle.Shots = append(bundle.Shots, shots...)
	}
	writeJSON(w, http.StatusOK, bundle)
}

func (s *Server) handleImportProject(w http.ResponseWriter, r *http.Request) {
	var bundle models.ProjectBundle
	if err := decodeJSON(w, r, &bundle, 16<<20); err != nil {
		http.Error(w, "Choose a VideoFlow project JSON export (ZIP files are not supported)", http.StatusBadRequest)
		return
	}
	// JSON references media already on this backend; never import paths outside
	// its storage root or pretend that missing media was included in the JSON.
	missing := []string{}
	for _, asset := range bundle.Assets {
		path, err := s.storagePath(asset.FilePath)
		if err != nil {
			http.Error(w, "Imported media must reference files in this backend's storage folder", 400)
			return
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			missing = append(missing, asset.FilePath)
		}
	}
	if len(missing) > 0 {
		shown := missing
		suffix := ""
		if len(shown) > 5 {
			suffix = fmt.Sprintf(" (+%d more)", len(shown)-5)
			shown = shown[:5]
		}
		http.Error(w, fmt.Sprintf("Referenced media is missing (%s%s); restore the data volume on this host before importing", strings.Join(shown, ", "), suffix), 400)
		return
	}

	project, err := s.database.ImportProject(bundle)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, project)
}
