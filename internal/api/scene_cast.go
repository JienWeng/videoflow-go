package api

import (
	"encoding/json"
	"fmt"
	"videoflow-go/internal/models"
)

// A changed cast needs newly approved visuals; retained files remain available as assets.
func (s *Server) setSceneCast(scene *models.Scene, ids []string) error {
	if scene.ProjectID == nil {
		return fmt.Errorf("scene has no project")
	}
	b := sceneBrief(scene)
	b.CharacterIDs = ids
	if b.Idea == "" {
		b.Idea = scene.Title + " " + scene.Summary
	}
	if b.SceneCount == 0 {
		b.SceneCount = 1
	}
	style := b.Style
	if err := s.prepareSavedBrief(*scene.ProjectID, &b); err != nil {
		return err
	}
	if style != "" {
		b.Style = style
	}
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(scene.SceneJSON, &snapshot); err != nil {
		return err
	}
	if snapshot == nil {
		snapshot = map[string]json.RawMessage{}
	}
	snapshot["generation_brief"], _ = json.Marshal(b)
	scene.SceneJSON, _ = json.Marshal(snapshot)
	scene.CharacterIDsJSON, _ = json.Marshal(ids)
	if len(ids) == 0 {
		scene.CharacterIDsJSON = json.RawMessage(`[]`)
	}
	preserved := []string{}
	for _, assetID := range models.IDList(scene.AssetIDsJSON) {
		a, err := s.database.GetAsset(assetID)
		if err != nil || a.ProjectID == nil || *a.ProjectID != *scene.ProjectID {
			continue
		}
		if a.Type == "storyboard" {
			continue
		}
		preserved = append(preserved, a.ID)
	}
	scene.AssetIDsJSON, _ = json.Marshal(preserved)
	if len(preserved) == 0 {
		scene.AssetIDsJSON = json.RawMessage(`[]`)
	}
	return nil
}
func (s *Server) changeSceneCast(sceneID, characterID string, add bool) (*models.Scene, error) {
	scene, err := s.database.GetScene(sceneID)
	if err != nil {
		return nil, err
	}
	ids := models.IDList(scene.CharacterIDsJSON)
	next := []string{}
	found := false
	for _, id := range ids {
		if id == characterID {
			found = true
			if !add {
				continue
			}
		}
		next = append(next, id)
	}
	if add && !found {
		next = append(next, characterID)
	}
	if err = s.setSceneCast(scene, next); err != nil {
		return nil, err
	}
	if err = s.database.UpdateScene(scene); err != nil {
		return nil, err
	}
	return scene, nil
}
