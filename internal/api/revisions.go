package api

import (
	"encoding/json"
	"net/http"

	"videoflow-go/internal/models"

	"github.com/go-chi/chi/v5"
)

func (s *Server) handleSceneRevisions(w http.ResponseWriter, r *http.Request) {
	sceneID := chi.URLParam(r, "id")
	revs, _ := s.database.ListRevisions("scene", sceneID)
	if revs == nil {
		revs = []models.Revision{}
	}
	writeJSON(w, http.StatusOK, revs)
}

func (s *Server) handleShotRevisions(w http.ResponseWriter, r *http.Request) {
	shotID := chi.URLParam(r, "id")
	revs, _ := s.database.ListRevisions("shot", shotID)
	if revs == nil {
		revs = []models.Revision{}
	}
	writeJSON(w, http.StatusOK, revs)
}

func (s *Server) handleRevertRevision(w http.ResponseWriter, r *http.Request) {
	revID := chi.URLParam(r, "id")
	rev, err := s.database.GetRevision(revID)
	if err != nil {
		http.Error(w, "revision not found", http.StatusNotFound)
		return
	}

	if rev.EntityType == "scene" {
		var sc models.Scene
		if err := json.Unmarshal(rev.SnapshotJSON, &sc); err == nil {
			current, err := s.database.GetScene(sc.ID)
			if err != nil {
				http.Error(w, "scene not found", 404)
				return
			}
			sc.UpdatedAt = current.UpdatedAt
			if err := s.database.UpdateScene(&sc); err != nil {
				http.Error(w, "cannot restore scene", 500)
				return
			}
		}
	} else if rev.EntityType == "shot" {
		var sh models.Shot
		if err := json.Unmarshal(rev.SnapshotJSON, &sh); err == nil {
			if err := s.database.UpdateShot(&sh); err != nil {
				http.Error(w, "cannot restore shot", 500)
				return
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "reverted", "revision_id": revID})
}
