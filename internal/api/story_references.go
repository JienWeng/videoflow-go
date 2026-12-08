package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"videoflow-go/internal/models"
)

func (s *Server) generateCharacterSheet(ctx context.Context, c *models.Character, onlyMissing bool, style string) (*models.Character, error) {
	if c.ProjectID == nil {
		return nil, fmt.Errorf("character has no project")
	}
	value, _ := s.referenceLocks.LoadOrStore(c.ID, make(chan struct{}, 1))
	lock := value.(chan struct{})
	if onlyMissing {
		select {
		case lock <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	} else {
		select {
		case lock <- struct{}{}:
		default:
			return nil, fmt.Errorf("reference generation is already running for this character; check Activity")
		}
	}
	defer func() { <-lock }()
	current, err := s.database.GetCharacter(c.ID)
	if err != nil {
		return nil, err
	}
	if current.ProjectID == nil || *current.ProjectID != *c.ProjectID {
		return nil, fmt.Errorf("character project changed")
	}
	c = current
	var existing []string
	if json.Unmarshal(c.ReferenceAssetIDsJSON, &existing) != nil {
		return nil, fmt.Errorf("character has invalid reference bindings")
	}
	if onlyMissing && len(existing) > 0 {
		return c, nil
	}
	var refs []string
	if onlyMissing {
		cast, _ := json.Marshal([]string{c.ID})
		refs, err = s.sceneReferences(&models.Scene{ProjectID: c.ProjectID, CharacterIDsJSON: cast})
		if err != nil {
			return nil, err
		}
	} else {
		ctx = guidedStoryContext(ctx, *c.ProjectID, []string{c.ID})
		binding, _ := ctx.Value(directorBindingKey{}).(directorBinding)
		binding.Selection.referenceCandidate = c.ID
		ctx = context.WithValue(ctx, directorBindingKey{}, binding)
	}
	// The Seedance guides ask for one face close-up and one full-body view of a character,
	// not a board of many angles, which the video model can read as several people.
	prompt := fmt.Sprintf(
		"Character reference sheet of %s with exactly two views of the same character side by side on a plain, neutral, uncluttered studio backdrop (never three views or turnaround rows). Left panel: a tight, sharp head-and-shoulders face close-up only (cropped at the shoulders, no torso or legs), facing the camera, clear expression, even studio lighting. Right panel: one full-body front view in a balanced standing pose, the entire character visible from head to feet/paws, including headgear, weapon holster if worn on body, ears and tail, with margins and no cropped limbs. Face, hair/headgear, silhouette, proportions, clothing, colors and signature accents are identical in both views. No third view, no side or back views, no story action, no extra characters, no text or labels or watermarks. Adapt to the actual species and anatomy; do not invent limbs.",
		c.Name,
	)
	if app := strings.TrimSpace(c.Appearance); app != "" {
		prompt += "\nAppearance: " + app
	}
	if desc := strings.TrimSpace(c.Description); desc != "" {
		prompt += "\nDescription: " + desc
	}
	if rules := strings.TrimSpace(string(c.VisualRulesJSON)); rules != "" && rules != "[]" && rules != "{}" && rules != "null" {
		prompt += "\nVisual rules: " + rules
	}
	if coCast := s.sceneSiblingCharacters(*c.ProjectID, c.ID); len(coCast) > 0 {
		if contrast := otherCastContrast(coCast, c.ID); contrast != "" {
			prompt += fmt.Sprintf("\nVisual distinction from sibling cast (keep %s immediately recognizable and never confuse their face, silhouette, headgear, or signature colors with these other characters): %s", c.Name, contrast)
		}
	}
	if style != "" {
		prompt += "\nVisual style: " + style
	}
	if change, _ := ctx.Value(selfCheckChangeKey{}).(string); change != "" {
		prompt += selfCheckCorrection(change)
	}
	images, err := s.generateAssets(ctx, c.ProjectID, &c.ID, "", c.Name+" reference", "character_reference", prompt, "1:1", refs)
	if err != nil {
		return nil, err
	}
	if len(images) == 0 {
		return nil, fmt.Errorf("reference provider returned no image for %s", c.Name)
	}
	ids := []string{}
	for _, image := range images {
		ids = append(ids, image.ID)
	}
	if onlyMissing {
		err = s.database.AppendCharacterReferences(c.ID, *c.ProjectID, ids)
	} else {
		err = s.database.ReplaceUnapprovedCharacterReferences(c.ID, *c.ProjectID, ids)
	}
	if err != nil {
		return nil, err
	}
	return s.database.GetCharacter(c.ID)
}

func (s *Server) sceneSiblingCharacters(projectID, charID string) []models.Character {
	scenes, err := s.database.ListScenes(projectID)
	if err != nil || len(scenes) == 0 {
		return nil
	}
	coIDs := map[string]bool{}
	for _, sc := range scenes {
		cast := models.IDList(sc.CharacterIDsJSON)
		hasSelf := false
		for _, id := range cast {
			if id == charID {
				hasSelf = true
				break
			}
		}
		if !hasSelf {
			continue
		}
		for _, id := range cast {
			if id != charID {
				coIDs[id] = true
			}
		}
	}
	if len(coIDs) == 0 {
		return nil
	}
	all, err := s.database.ListCharacters(projectID)
	if err != nil {
		return nil
	}
	out := []models.Character{}
	for _, ch := range all {
		if coIDs[ch.ID] {
			out = append(out, ch)
		}
	}
	return out
}

func otherCastContrast(chars []models.Character, selfID string) string {
	parts := []string{}
	for _, other := range chars {
		if other.ID == selfID || strings.TrimSpace(other.Name) == "" {
			continue
		}
		summary := strings.TrimSpace(other.Appearance)
		if summary == "" {
			summary = strings.TrimSpace(other.Description)
		}
		if len([]rune(summary)) > 90 {
			summary = string([]rune(summary)[:90]) + "…"
		}
		if summary != "" {
			parts = append(parts, fmt.Sprintf("%s (%s)", other.Name, summary))
		} else {
			parts = append(parts, other.Name)
		}
		if len(parts) == 6 {
			break
		}
	}
	return strings.Join(parts, "; ")
}

func (s *Server) storyCharacterReferences(ctx context.Context, project string, cast []string, style string) ([]string, bool, error) {
	ids := []string{}
	approved := true
	seen := map[string]bool{}
	chars := []models.Character{}
	for _, id := range cast {
		c, err := s.database.GetCharacter(id)
		if err != nil || c.ProjectID == nil || *c.ProjectID != project {
			return ids, false, fmt.Errorf("story character is not in this project")
		}
		chars = append(chars, *c)
	}
	// Missing sheets are made side by side; the loop below then finds each one made.
	if batch := s.makeCharacterSheets(ctx, chars, true, style, nil); len(batch.Failed) > 0 {
		return ids, false, errors.New(batch.Failed[0].Error)
	}
	for _, id := range cast {
		c, err := s.database.GetCharacter(id)
		if err != nil || c.ProjectID == nil || *c.ProjectID != project {
			return ids, false, fmt.Errorf("story character is not in this project")
		}
		var refs []string
		if json.Unmarshal(c.ReferenceAssetIDsJSON, &refs) != nil || len(refs) == 0 {
			return ids, false, fmt.Errorf("character references are missing")
		}
		for _, ref := range refs {
			if seen[ref] {
				continue
			}
			seen[ref] = true
			asset, err := s.database.GetAsset(ref)
			if err != nil || asset.ProjectID == nil || *asset.ProjectID != project {
				return ids, false, fmt.Errorf("character reference is not in this project")
			}
			if _, err = s.imageURL(asset); err != nil {
				return ids, false, err
			}
			ids = append(ids, ref)
			approved = approved && models.ReferenceApproved(asset.MetadataJSON)
		}
	}
	return ids, approved, nil
}

// storyboardStory makes the storyboard of each scene whose clips start from one, with the
// generator a scene render uses, and reports how many it made. A scene whose clips are
// sent its connected pictures as references gets none: the clip would never use it, and
// a render makes one later if the scene is switched to first frame.
// The scene's brief is first brought up to date with its cast's notes and reference
// pictures, which exist only now; it is saved with or without a new storyboard.
func (s *Server) storyboardStory(ctx context.Context, scenes []models.Scene, skipChained bool) (int, error) {
	made := 0
	for i := range scenes {
		if err := ctx.Err(); err != nil {
			return made, err
		}
		scene := &scenes[i]
		var cast []string
		if err := json.Unmarshal(scene.CharacterIDsJSON, &cast); err != nil {
			return made, err
		}
		brief, err := s.storySceneBrief(*scene.ProjectID, sceneBrief(scene), cast, nil)
		if err != nil {
			return made, err
		}
		brief.Style = s.sceneVisualStyle(scene)
		var snapshot map[string]any
		if err = json.Unmarshal(scene.SceneJSON, &snapshot); err != nil {
			return made, err
		}
		if snapshot == nil {
			snapshot = map[string]any{}
		}
		snapshot["generation_brief"] = brief
		scene.SceneJSON, err = json.Marshal(snapshot)
		if err != nil {
			return made, err
		}
		if err = s.database.UpdateScene(scene); err != nil {
			return made, err
		}
		sceneCtx := guidedStoryContext(ctx, *scene.ProjectID, nil)
		if s.sceneUsesReferences(sceneCtx, scene) {
			continue
		}
		samePlace := i > 0 && s.shouldChainFromPrevious(&scenes[i-1], scene)
		if skipChained && samePlace {
			continue
		}
		sameStyle := i == 0 || strings.TrimSpace(s.sceneVisualStyle(&scenes[i-1])) == strings.TrimSpace(s.sceneVisualStyle(scene))
		if i > 0 && (sameStyle || sceneProduction(scene).Transition == "last_frame") {
			if frame, fromClip := s.previousScenePicture(sceneCtx, &scenes[i-1]); frame != "" {
				note := styleContinuityNote(scenes[i-1].Title, fromClip)
				if samePlace {
					note = continuityNote(scenes[i-1].Title, fromClip)
				}
				if _, err = autopilotKeyframeMaker(s, sceneCtx, scene, frame, note); err != nil {
					return made, err
				}
				made++
				continue
			}
		}
		if _, err = s.generateMatchingStoryboard(sceneCtx, scene); err != nil {
			return made, err
		}
		made++
	}
	return made, nil
}
