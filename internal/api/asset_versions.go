package api

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"net/http"
	"os"
	"strings"
	"time"
	"videoflow-go/internal/models"
	"videoflow-go/internal/presets"

	"github.com/go-chi/chi/v5"
	_ "golang.org/x/image/webp"
)

func assetVariantGroup(asset *models.Asset) string {
	var metadata struct {
		Group string `json:"variant_group_id"`
	}
	_ = json.Unmarshal(asset.MetadataJSON, &metadata) // an asset with unreadable metadata is its own group
	if metadata.Group != "" {
		return metadata.Group
	}
	return asset.ID
}

func (s *Server) handleRegenerateAsset(w http.ResponseWriter, r *http.Request) {
	project, err := s.activeProjectID(r.Context())
	source, e := s.database.GetAsset(chi.URLParam(r, "id"))
	if err != nil || e != nil || source.ProjectID == nil || *source.ProjectID != project {
		http.Error(w, "asset not found", 404)
		return
	}
	if source.Type != "prop" && source.Type != "location" && source.Type != "background" {
		http.Error(w, "regenerate character references from the character, and storyboards from their scene studio", 400)
		return
	}
	var body struct {
		Expected        time.Time `json:"expected_updated_at"`
		ReplaceInScenes bool      `json:"replace_in_scenes"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil || !body.Expected.Equal(source.UpdatedAt) {
		http.Error(w, "asset changed; reopen it before generating a new version", 409)
		return
	}
	if source.Description == "" {
		http.Error(w, "add an asset description before generating a new version", 400)
		return
	}
	s.operation(w, r, &models.Op{Kind: "asset_regeneration", ProjectID: &project}, func(ctx context.Context) (any, error) {
		value, _ := s.referenceLocks.LoadOrStore("asset-version:"+source.ID, make(chan struct{}, 1))
		lock := value.(chan struct{})
		select {
		case lock <- struct{}{}:
			defer func() { <-lock }()
		default:
			return nil, fmt.Errorf("a version of this asset is already being generated")
		}
		current, e := s.database.GetAsset(source.ID)
		if e != nil || !current.UpdatedAt.Equal(source.UpdatedAt) {
			return nil, fmt.Errorf("asset changed before generation")
		}
		var identity map[string]any
		_ = json.Unmarshal(source.MetadataJSON, &identity) // unreadable metadata has no locked traits
		ctx = guidedStoryContext(ctx, project, nil)
		var snapshot struct {
			Preset *presets.Preset `json:"creative_preset"`
		}
		_ = json.Unmarshal(source.MetadataJSON, &snapshot) // unreadable metadata has no creative preset
		ctx = presets.With(ctx, snapshot.Preset)
		references := []string{}
		if models.ReferenceApproved(source.MetadataJSON) {
			if _, e := s.imageURL(source); e == nil {
				binding, _ := ctx.Value(directorBindingKey{}).(directorBinding)
				binding.Selection.AssetIDs = []string{source.ID}
				ctx = context.WithValue(ctx, directorBindingKey{}, binding)
			}
		}
		locks, _ := json.Marshal(identity["locked_traits"])
		prompt := source.Description + "\nGenerate a new version of the same " + source.Type + ". Preserve its identity and these locked traits: " + string(locks)
		aspect := s.imageAspectString(source.FilePath)
		assets, e := s.generateAssets(ctx, &project, nil, "", source.Name, source.Type, prompt, aspect, references)
		if e != nil {
			return nil, e
		}
		ids := []string{}
		for i := range assets {
			a := &assets[i]
			var metadata map[string]any
			if e = json.Unmarshal(a.MetadataJSON, &metadata); e != nil {
				return nil, fmt.Errorf("new version %s has unreadable metadata: %w", a.ID, e)
			}
			if metadata == nil {
				metadata = map[string]any{}
			}
			metadata["source_asset_id"] = source.ID
			metadata["source_updated_at"] = source.UpdatedAt
			metadata["variant_group_id"] = assetVariantGroup(source)
			metadata["consistency_review"] = "ready"
			if identity["locked_traits"] != nil {
				metadata["locked_traits"] = identity["locked_traits"]
			}
			a.MetadataJSON, _ = json.Marshal(metadata)
			a.Description = source.Description
			if e = s.database.UpdateAsset(a); e != nil {
				return nil, e
			}
			ids = append(ids, a.ID)
		}
		if body.ReplaceInScenes && len(ids) > 0 {
			s.replaceSceneAssetRef(project, source.ID, ids[0])
		}
		return map[string]any{"source_asset_id": source.ID, "asset_ids": ids, "assets": assets}, nil
	})
}

func (s *Server) imageAspectString(relPath string) string {
	full, err := s.storagePath(relPath)
	if err != nil {
		return "1:1"
	}
	f, err := os.Open(full)
	if err != nil {
		return "1:1"
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return "1:1"
	}
	ratio := float64(cfg.Width) / float64(cfg.Height)
	candidates := []struct {
		label string
		val   float64
	}{
		{"16:9", 16.0 / 9.0},
		{"9:16", 9.0 / 16.0},
		{"4:3", 4.0 / 3.0},
		{"3:4", 3.0 / 4.0},
		{"1:1", 1.0},
	}
	best, bestDiff := "1:1", math.Inf(1)
	for _, c := range candidates {
		if d := math.Abs(ratio - c.val); d < bestDiff {
			best, bestDiff = c.label, d
		}
	}
	return best
}

func (s *Server) handleTweakAsset(w http.ResponseWriter, r *http.Request) {
	project, err := s.activeProjectID(r.Context())
	source, e := s.database.GetAsset(chi.URLParam(r, "id"))
	if err != nil || e != nil || source.ProjectID == nil || *source.ProjectID != project {
		http.Error(w, "asset not found", http.StatusNotFound)
		return
	}
	if !imageAsset(source.FilePath) {
		http.Error(w, "only image assets can be tweaked here", http.StatusBadRequest)
		return
	}
	var body struct {
		Instruction string `json:"instruction"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body) != nil {
		http.Error(w, "invalid tweak request", http.StatusBadRequest)
		return
	}
	instruction := strings.TrimSpace(body.Instruction)
	if instruction == "" || len(instruction) > 2000 {
		http.Error(w, "provide a tweak instruction between 1 and 2000 characters", http.StatusBadRequest)
		return
	}
	s.operation(w, r, &models.Op{Kind: "asset_tweak", ProjectID: &project}, func(ctx context.Context) (any, error) {
		value, _ := s.referenceLocks.LoadOrStore("asset-version:"+source.ID, make(chan struct{}, 1))
		lock := value.(chan struct{})
		select {
		case lock <- struct{}{}:
			defer func() { <-lock }()
		default:
			return nil, fmt.Errorf("an image update for this asset is already running")
		}
		current, e := s.database.GetAsset(source.ID)
		if e != nil || current.ProjectID == nil || *current.ProjectID != project {
			return nil, fmt.Errorf("asset not found")
		}
		if snap, serr := json.Marshal(current); serr == nil {
			_, _ = s.database.CreateRevision("asset", current.ID, snap)
		}
		srcURL, e := s.imageURL(current)
		if e != nil {
			return nil, fmt.Errorf("source image file is unavailable: %w", e)
		}
		var snapshot struct {
			Preset *presets.Preset `json:"creative_preset"`
		}
		_ = json.Unmarshal(current.MetadataJSON, &snapshot)
		ctx = guidedStoryContext(ctx, project, nil)
		ctx = presets.With(ctx, snapshot.Preset)
		ctx = context.WithValue(ctx, storyboardEditKey{}, storyboardEditSpec{SourceAssetID: current.ID, Instruction: instruction})

		extraContext := ""
		if current.CharacterID != nil {
			if c, ce := s.database.GetCharacter(*current.CharacterID); ce == nil {
				extraContext = fmt.Sprintf("\nCharacter profile: %s — %s", c.Name, c.Appearance)
			}
		}
		editPrompt := fmt.Sprintf(
			"Edit Reference Image 1 (the current %s asset %q). Apply ONLY this tweak: %s\nKeep Reference Image 1's existing composition, subject identity, proportions, framing, lighting, and visual style unchanged except where needed for the tweak. Output ONE single full-frame image (never a collage, split screen, before/after, or grid).\nAsset description: %s%s",
			current.Type, current.Name, instruction, current.Description, extraContext,
		)
		aspect := s.imageAspectString(current.FilePath)
		assets, e := s.generateAssets(ctx, &project, nil, "", current.Name, current.Type, editPrompt, aspect, []string{srcURL})
		if e != nil {
			return nil, e
		}
		if len(assets) == 0 {
			return nil, fmt.Errorf("no tweaked image returned")
		}
		gen := assets[0]
		merged := map[string]any{}
		if len(current.MetadataJSON) > 0 {
			_ = json.Unmarshal(current.MetadataJSON, &merged)
		}
		if merged == nil {
			merged = map[string]any{}
		}
		var genMeta map[string]any
		_ = json.Unmarshal(gen.MetadataJSON, &genMeta)
		for _, k := range []string{"provider", "model", "media_type", "fallback_reason", "usage", "creative_preset", "director_context_revision", "director_context", "tweak_instruction", "user_tweaked", "edited_from_asset_id"} {
			if v, ok := genMeta[k]; ok {
				merged[k] = v
			}
		}
		delete(merged, "self_check")
		merged["uploaded"] = false
		merged["consistency_review"] = "ready"
		if current.FilePath != "" {
			merged["previous_file_path"] = current.FilePath
		}
		rawMerged, _ := json.Marshal(merged)
		if e := s.database.UpdateAssetFile(current.ID, gen.FilePath, rawMerged); e != nil {
			_ = s.database.DeleteAsset(gen.ID)
			return nil, e
		}
		_ = s.database.DeleteAsset(gen.ID)
		return s.database.GetAsset(current.ID)
	})
}
