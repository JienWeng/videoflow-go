package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"videoflow-go/internal/models"
)

// Direct image creation uses the same tracked native-first image path as scene assets.
func (s *Server) handleGenerateImage(w http.ResponseWriter, r *http.Request) {
	project, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", 400)
		return
	}
	var body struct {
		Name             string `json:"name"`
		Prompt           string `json:"prompt"`
		Type             string `json:"type"`
		Aspect           string `json:"aspect_ratio"`
		SceneID          string `json:"scene_id"`
		ReplaceLocations bool   `json:"replace_locations"`
		RawPrompt        bool   `json:"raw_prompt"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	d.DisallowUnknownFields()
	if d.Decode(&body) != nil || strings.TrimSpace(body.Prompt) == "" || len(body.Prompt) > 12000 || len(body.Name) > 120 {
		http.Error(w, "provide an image prompt (up to 12000 bytes) and a name (up to 120)", 400)
		return
	}
	if d.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid request", 400)
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		body.Name = "Generated image"
	}
	body.Type = normalizeAssetType(body.Type)
	if body.Type == "" {
		body.Type = "other"
	}
	if body.Aspect == "" {
		body.Aspect = "1:1"
	}
	switch body.Type {
	case "prop", "product", "logo", "style_reference", "location", "other":
	default:
		http.Error(w, "use the character or scene workflow for this image type", 400)
		return
	}
	switch body.Aspect {
	case "1:1", "9:16", "16:9", "4:5", "3:4", "4:3", "21:9":
	default:
		http.Error(w, "unsupported aspect ratio", 400)
		return
	}
	var targetScene *models.Scene
	if body.SceneID != "" {
		if body.Type != "location" && !isPropLikeType(body.Type) && body.Type != "style_reference" {
			http.Error(w, "only locations, props, products, logos, or style references can be attached directly to a scene", 400)
			return
		}
		sc, se := s.database.GetScene(body.SceneID)
		if se != nil || sc.ProjectID == nil || *sc.ProjectID != project {
			http.Error(w, "scene not found in active project", 404)
			return
		}
		targetScene = sc
	}
	s.operation(w, r, &models.Op{Kind: "image_generation", ProjectID: &project}, func(ctx context.Context) (any, error) {
		genPrompt := body.Prompt
		genCtx := ctx
		if body.RawPrompt {
			genCtx = context.WithValue(genCtx, rawPromptKey{}, true)
		} else if body.Type == "location" {
			styleDir := s.stylePrompt(&project)
			if targetScene != nil {
				styleDir = s.sceneVisualStyle(targetScene)
			}
			genPrompt = productionAssetPrompt("location", body.Prompt) + "\nVisual style: " + styleDir
			genCtx = guidedStoryContext(ctx, project, nil)
		}
		assets, err := s.generateAssets(genCtx, &project, nil, "", body.Name, body.Type, genPrompt, body.Aspect, nil)
		if err != nil {
			return nil, err
		}
		if body.Type == "location" {
			for i := range assets {
				assets[i].Description = strings.TrimSpace(body.Prompt)
				if err := s.database.UpdateAsset(&assets[i]); err != nil {
					return nil, err
				}
			}
		}
		if targetScene != nil && len(assets) > 0 {
			if body.Type == "location" && body.ReplaceLocations {
				if err := s.bindLocationToScene(project, targetScene.ID, assets[0].ID, true); err != nil {
					return nil, err
				}
			} else {
				fresh, err := s.database.GetScene(targetScene.ID)
				if err != nil {
					return nil, err
				}
				if err := s.database.SetSceneReference(project, fresh.ID, assets[0].ID, true, "", fresh.UpdatedAt); err != nil {
					return nil, err
				}
				s.broker.Publish(map[string]any{"type": "scene_references_changed", "scene_id": fresh.ID})
			}
		}
		ids := []string{}
		for _, a := range assets {
			ids = append(ids, a.ID)
		}
		return map[string]any{"asset_ids": ids, "assets": assets}, nil
	})
}
