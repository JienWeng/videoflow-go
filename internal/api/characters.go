package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"videoflow-go/internal/models"

	"github.com/go-chi/chi/v5"
)

func (s *Server) handleListCharacters(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusInternalServerError)
		return
	}
	chars, err := s.database.ListCharacters(projectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if chars == nil {
		chars = []models.Character{}
	}
	writeJSON(w, http.StatusOK, chars)
}

func (s *Server) handleGetCharacter(w http.ResponseWriter, r *http.Request) {
	projectID, pErr := s.activeProjectID(r.Context())
	id := chi.URLParam(r, "id")
	c, err := s.database.GetCharacter(id)
	if pErr != nil || err != nil || c.ProjectID == nil || *c.ProjectID != projectID {
		http.Error(w, "character not found", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) handleCreateCharacter(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusInternalServerError)
		return
	}
	var c models.Character
	if err := decodeJSON(w, r, &c, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		http.Error(w, "character name is required", http.StatusBadRequest)
		return
	}
	c.ProjectID = &projectID
	if err := s.database.CreateCharacter(&c); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) handleUpdateCharacter(w http.ResponseWriter, r *http.Request) {
	projectID, pErr := s.activeProjectID(r.Context())
	id := chi.URLParam(r, "id")
	c, err := s.database.GetCharacter(id)
	if pErr != nil || err != nil || c.ProjectID == nil || *c.ProjectID != projectID {
		http.Error(w, "character not found", http.StatusNotFound)
		return
	}
	if oldSnap, snapErr := json.Marshal(c); snapErr == nil {
		_, _ = s.database.CreateRevision("character", id, oldSnap)
	}
	if err := decodeJSON(w, r, c, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	c.ID = id
	c.ProjectID = &projectID
	if err := s.database.UpdateCharacter(c); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.broker.Publish(map[string]any{"type": "character_updated", "character_id": id, "project_id": projectID})
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) handleDeleteCharacter(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	id := chi.URLParam(r, "id")
	c, err := s.database.GetCharacter(id)
	if err != nil || c.ProjectID == nil || *c.ProjectID != projectID {
		http.Error(w, "character not found", http.StatusNotFound)
		return
	}
	if err := s.database.DeleteCharacter(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "character not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleCharacterRefSheets(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	c, err := s.database.GetCharacter(id)
	if err != nil {
		http.Error(w, "character not found", http.StatusNotFound)
		return
	}

	project, err := s.activeProjectID(r.Context())
	if err != nil || c.ProjectID == nil || *c.ProjectID != project {
		http.Error(w, "character not found in active project", 404)
		return
	}

	s.operation(w, r, &models.Op{Kind: "character_reference", ProjectID: c.ProjectID}, func(ctx context.Context) (any, error) {
		return s.generateCharacterSheet(ctx, c, false, "")
	})
}

func (s *Server) handleCharacterBible(w http.ResponseWriter, r *http.Request) {
	projectID, pErr := s.activeProjectID(r.Context())
	id := chi.URLParam(r, "id")
	c, err := s.database.GetCharacter(id)
	if pErr != nil || err != nil || c.ProjectID == nil || *c.ProjectID != projectID {
		http.Error(w, "character not found", http.StatusNotFound)
		return
	}

	var body struct {
		Notes string `json:"notes"`
	}
	_ = decodeOptionalJSON(w, r, &body, 0)

	var result struct {
		Description    string `json:"description"`
		Appearance     string `json:"appearance"`
		Personality    string `json:"personality"`
		SampleDialogue string `json:"sample_dialogue"`
	}
	existing, _ := json.Marshal(c)
	if err = s.agentJSON(r.Context(), "character_memory", "Develop a consistent character bible from the existing character and notes. Keep appearance limited to permanent physical traits and core outfit; do not lock temporary plot props as always carried. Return description, appearance, personality and sample_dialogue.", string(existing)+"\nNotes: "+body.Notes, nil, &result); err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	if result.Description == "" {
		http.Error(w, "AI session returned no character bible", 502)
		return
	}
	c.Description = result.Description
	c.Appearance = result.Appearance
	c.Personality = result.Personality
	c.SampleDialogue = result.SampleDialogue
	if err = s.database.UpdateCharacter(c); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	writeJSON(w, http.StatusOK, c)
}
