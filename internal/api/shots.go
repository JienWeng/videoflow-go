package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"videoflow-go/internal/models"

	"github.com/go-chi/chi/v5"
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
	sceneID := chi.URLParam(r, "id")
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
		ShotOrder *int `json:"shot_order"`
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
	} else if shot.Duration > 12 {
		shot.Duration = 12
	}
	if err := s.database.CreateShot(&shot); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, shot)
}

func (s *Server) handleUpdateShot(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	shot, err := s.database.GetShot(id)
	if err != nil {
		http.Error(w, "shot not found", http.StatusNotFound)
		return
	}

	// Snapshot revision before update
	oldSnap, _ := json.Marshal(shot)
	if _, err := s.database.CreateRevision("shot", id, oldSnap); err != nil {
		http.Error(w, "cannot save shot revision", 500)
		return
	}

	if err := decodeJSON(w, r, shot, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	shot.ID = id
	if err := s.database.UpdateShot(shot); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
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
	if err := s.database.DeleteShot(id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}

// Both entry points use the same validated, atomic scene-generation operation.
func (s *Server) handleExpandScene(w http.ResponseWriter, r *http.Request) {
	s.handleGenerateShots(w, r)
}

func (s *Server) handleGenerateShots(w http.ResponseWriter, r *http.Request) {
	sceneID := chi.URLParam(r, "id")
	scene, err := s.database.GetScene(sceneID)
	if err != nil {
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
	sceneID := chi.URLParam(r, "id")
	var body struct {
		OrderedIDs []string `json:"ordered_ids"`
	}
	if err := decodeJSON(w, r, &body, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if err := s.database.ReorderShots(sceneID, body.OrderedIDs); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	shots, _ := s.database.ListShots(sceneID)
	if shots == nil {
		shots = []models.Shot{}
	}
	writeJSON(w, http.StatusOK, shots)
}

func (s *Server) handleRefineShot(w http.ResponseWriter, r *http.Request) {
	shotID := chi.URLParam(r, "id")
	shot, err := s.database.GetShot(shotID)
	if err != nil {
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
	var result struct {
		Prompt string `json:"prompt"`
	}
	if err = s.agentJSON(r.Context(), "refine_agent", "Refine the video shot prompt according to the instruction. Return prompt.", shot.Prompt+"\nInstruction: "+body.Instruction, nil, &result); err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	if result.Prompt == "" {
		http.Error(w, "AI session returned an empty shot prompt", 502)
		return
	}
	shot.Prompt = result.Prompt
	if err = s.database.UpdateShot(shot); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"shot": shot,
		"note": "Refined shot prompt based on instruction",
	})
}

func (s *Server) handleShotAssetAttach(w http.ResponseWriter, r *http.Request) {
	shotID := chi.URLParam(r, "id")
	assetID := chi.URLParam(r, "asset_id")
	if err := s.database.AttachShotAsset(shotID, assetID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	shot, _ := s.database.GetShot(shotID)
	writeJSON(w, http.StatusOK, shot)
}

func (s *Server) handleShotAssetDetach(w http.ResponseWriter, r *http.Request) {
	shotID := chi.URLParam(r, "id")
	assetID := chi.URLParam(r, "asset_id")
	if err := s.database.DetachShotAsset(shotID, assetID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	shot, _ := s.database.GetShot(shotID)
	writeJSON(w, http.StatusOK, shot)
}
