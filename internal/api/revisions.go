package api

import (
	"encoding/json"
	"fmt"
	"net/http"

	"videoflow-go/internal/models"

	"github.com/go-chi/chi/v5"
)

type batchRevisionEntry struct {
	EntityType   string          `json:"entity_type"`
	EntityID     string          `json:"entity_id"`
	Action       string          `json:"action,omitempty"` // "restore" (default) | "delete"
	SnapshotJSON json.RawMessage `json:"snapshot_json,omitempty"`
}

type batchRevisionPayload struct {
	ProjectID string               `json:"project_id"`
	Label     string               `json:"label,omitempty"`
	Entries   []batchRevisionEntry `json:"entries"`
}

func (s *Server) handleSceneRevisions(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	sceneID := chi.URLParam(r, "id")
	sc, err := s.database.GetScene(sceneID)
	if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
		http.Error(w, "scene not found", http.StatusNotFound)
		return
	}
	revs, _ := s.database.ListRevisions("scene", sceneID)
	if revs == nil {
		revs = []models.Revision{}
	}
	writeJSON(w, http.StatusOK, revs)
}

func (s *Server) handleShotRevisions(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	shotID := chi.URLParam(r, "id")
	sh, err := s.database.GetShot(shotID)
	if err != nil {
		http.Error(w, "shot not found", http.StatusNotFound)
		return
	}
	sc, err := s.database.GetScene(sh.SceneID)
	if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
		http.Error(w, "shot not found", http.StatusNotFound)
		return
	}
	revs, _ := s.database.ListRevisions("shot", shotID)
	if revs == nil {
		revs = []models.Revision{}
	}
	writeJSON(w, http.StatusOK, revs)
}

func (s *Server) handleRecentRevisions(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	all, err := s.database.ListRecentRevisions(60)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	filtered := []models.Revision{}
	for _, rev := range all {
		if s.revisionBelongsToProject(projectID, &rev) {
			filtered = append(filtered, rev)
			if len(filtered) >= 20 {
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, filtered)
}

func (s *Server) revisionBelongsToProject(projectID string, rev *models.Revision) bool {
	if rev == nil || projectID == "" {
		return false
	}
	switch rev.EntityType {
	case "scene":
		var sc models.Scene
		return json.Unmarshal(rev.SnapshotJSON, &sc) == nil && sc.ProjectID != nil && *sc.ProjectID == projectID
	case "shot":
		var sh models.Shot
		if json.Unmarshal(rev.SnapshotJSON, &sh) != nil {
			return false
		}
		sc, err := s.database.GetScene(sh.SceneID)
		return err == nil && sc.ProjectID != nil && *sc.ProjectID == projectID
	case "character":
		var c models.Character
		return json.Unmarshal(rev.SnapshotJSON, &c) == nil && c.ProjectID != nil && *c.ProjectID == projectID
	case "style":
		var st models.StyleGuide
		return json.Unmarshal(rev.SnapshotJSON, &st) == nil && st.ProjectID != nil && *st.ProjectID == projectID
	case "asset":
		var a models.Asset
		return json.Unmarshal(rev.SnapshotJSON, &a) == nil && a.ProjectID != nil && *a.ProjectID == projectID
	case "script":
		var sc models.Script
		return json.Unmarshal(rev.SnapshotJSON, &sc) == nil && sc.ProjectID != nil && *sc.ProjectID == projectID
	case "batch":
		var payload batchRevisionPayload
		return json.Unmarshal(rev.SnapshotJSON, &payload) == nil && payload.ProjectID == projectID
	}
	return false
}

func (s *Server) applyRevisionRestore(projectID, entityType, entityID, action string, raw []byte) error {
	if action == "delete" {
		switch entityType {
		case "scene":
			return s.database.DeleteScene(entityID)
		case "shot":
			return s.database.DeleteShot(entityID)
		case "character":
			return s.database.DeleteCharacter(entityID)
		case "asset":
			_, err := s.database.ForceDeleteAsset(projectID, entityID)
			return err
		case "script":
			_, err := s.database.DeleteScript(projectID, entityID, true)
			return err
		default:
			return fmt.Errorf("unsupported batch delete entity %q", entityType)
		}
	}
	switch entityType {
	case "scene":
		var sc models.Scene
		if err := json.Unmarshal(raw, &sc); err != nil {
			return fmt.Errorf("invalid scene snapshot")
		}
		current, err := s.database.GetScene(sc.ID)
		if err != nil || current.ProjectID == nil || *current.ProjectID != projectID {
			return fmt.Errorf("scene not found")
		}
		if curSnap, err := json.Marshal(current); err == nil {
			_, _ = s.database.CreateRevision("scene", current.ID, curSnap)
		}
		sc.ProjectID = &projectID
		sc.UpdatedAt = current.UpdatedAt
		return s.database.UpdateScene(&sc)
	case "shot":
		var sh models.Shot
		if err := json.Unmarshal(raw, &sh); err != nil {
			return fmt.Errorf("invalid shot snapshot")
		}
		current, err := s.database.GetShot(sh.ID)
		if err != nil {
			return fmt.Errorf("shot not found")
		}
		parent, err := s.database.GetScene(current.SceneID)
		if err != nil || parent.ProjectID == nil || *parent.ProjectID != projectID {
			return fmt.Errorf("shot not found")
		}
		if curSnap, err := json.Marshal(current); err == nil {
			_, _ = s.database.CreateRevision("shot", current.ID, curSnap)
		}
		sh.UpdatedAt = current.UpdatedAt
		return s.database.UpdateShot(&sh)
	case "character":
		var ch models.Character
		if err := json.Unmarshal(raw, &ch); err != nil {
			return fmt.Errorf("invalid character snapshot")
		}
		current, err := s.database.GetCharacter(ch.ID)
		if err != nil || current.ProjectID == nil || *current.ProjectID != projectID {
			return fmt.Errorf("character not found")
		}
		if curSnap, err := json.Marshal(current); err == nil {
			_, _ = s.database.CreateRevision("character", current.ID, curSnap)
		}
		ch.ProjectID = &projectID
		ch.UpdatedAt = current.UpdatedAt
		return s.database.UpdateCharacter(&ch)
	case "asset":
		var asset models.Asset
		if err := json.Unmarshal(raw, &asset); err != nil {
			return fmt.Errorf("invalid asset snapshot")
		}
		current, err := s.database.GetAsset(asset.ID)
		if err != nil || current.ProjectID == nil || *current.ProjectID != projectID {
			return fmt.Errorf("asset not found")
		}
		if curSnap, err := json.Marshal(current); err == nil {
			_, _ = s.database.CreateRevision("asset", current.ID, curSnap)
		}
		asset.ProjectID = &projectID
		return s.database.UpdateAsset(&asset)
	case "script":
		var sc models.Script
		if err := json.Unmarshal(raw, &sc); err != nil {
			return fmt.Errorf("invalid script snapshot")
		}
		current, err := s.database.GetScript(sc.ID)
		if err != nil || current.ProjectID == nil || *current.ProjectID != projectID {
			return fmt.Errorf("script not found")
		}
		if curSnap, err := json.Marshal(current); err == nil {
			_, _ = s.database.CreateRevision("script", current.ID, curSnap)
		}
		_, err = s.database.UpdateScript(projectID, sc.ID, &sc.Title, &sc.Idea, &sc.Summary, sc.DraftJSON)
		return err
	case "style":
		var st models.StyleGuide
		if err := json.Unmarshal(raw, &st); err != nil {
			return fmt.Errorf("invalid style snapshot")
		}
		if cur, err := s.database.GetStyleGuide(projectID); err == nil {
			if curSnap, err := json.Marshal(cur); err == nil {
				_, _ = s.database.CreateRevision("style", projectID, curSnap)
			}
		}
		st.ProjectID = &projectID
		return s.database.UpsertStyleGuide(&st)
	default:
		return fmt.Errorf("unsupported revision entity type %q", entityType)
	}
}

func (s *Server) revertRevisionByID(projectID, revID string) error {
	rev, err := s.database.GetRevision(revID)
	if err != nil {
		return err
	}
	if !s.revisionBelongsToProject(projectID, rev) {
		return fmt.Errorf("revision not found in active project")
	}
	if rev.EntityType == "batch" {
		var payload batchRevisionPayload
		if err := json.Unmarshal(rev.SnapshotJSON, &payload); err != nil {
			return fmt.Errorf("invalid batch revision")
		}
		for i := len(payload.Entries) - 1; i >= 0; i-- {
			entry := payload.Entries[i]
			if err := s.applyRevisionRestore(projectID, entry.EntityType, entry.EntityID, entry.Action, entry.SnapshotJSON); err != nil {
				return err
			}
		}
		s.broker.Publish(map[string]any{"type": "project_updated", "project_id": projectID, "batch_reverted": rev.ID})
		return nil
	}
	if err := s.applyRevisionRestore(projectID, rev.EntityType, rev.EntityID, "restore", rev.SnapshotJSON); err != nil {
		return err
	}
	s.broker.Publish(map[string]any{"type": "project_updated", "project_id": projectID, "revision_reverted": rev.ID})
	return nil
}

func (s *Server) handleRevertRevision(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	revID := chi.URLParam(r, "id")
	if err := s.revertRevisionByID(projectID, revID); err != nil {
		if err.Error() == "revision not found in active project" || err.Error() == "scene not found" || err.Error() == "shot not found" {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "reverted", "revision_id": revID})
}

func (s *Server) handleUndoBatchRevision(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	var body struct {
		BatchID    string `json:"batch_id"`
		RevisionID string `json:"revision_id"`
	}
	if err := decodeJSON(w, r, &body, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	id := body.RevisionID
	if id == "" {
		id = body.BatchID
	}
	if id == "" {
		http.Error(w, "batch_id or revision_id is required", http.StatusBadRequest)
		return
	}
	if err := s.revertRevisionByID(projectID, id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "reverted", "revision_id": id})
}
