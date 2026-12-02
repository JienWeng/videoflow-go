package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"videoflow-go/internal/agents"
	"videoflow-go/internal/models"
)

type insertScenesRequest struct {
	ScriptID         string `json:"script_id"`
	AfterSceneID     string `json:"after_scene_id"`
	SceneCount       int    `json:"scene_count"`
	TargetDuration   int    `json:"target_duration"`
	Instruction      string `json:"instruction"`
	GenerateShots    *bool  `json:"generate_shots"`
	AspectRatio      string `json:"aspect_ratio,omitempty"`
	Resolution       string `json:"resolution,omitempty"`
	Language         string `json:"language,omitempty"`
	Style            string `json:"style,omitempty"`
	ConversationMode string `json:"conversation_mode,omitempty"`
}

func (s *Server) handleInsertScenes(w http.ResponseWriter, r *http.Request) {
	project, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusInternalServerError)
		return
	}
	var body insertScenesRequest
	if err := decodeJSON(w, r, &body, 0); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	instruction := strings.TrimSpace(body.Instruction)
	if instruction == "" {
		http.Error(w, "describe the new scene(s) to add", http.StatusBadRequest)
		return
	}
	if len(instruction) > 10000 {
		http.Error(w, "scene description is too long", http.StatusBadRequest)
		return
	}
	count := body.SceneCount
	if count <= 0 {
		count = 1
	} else if count > 6 {
		count = 6
	}

	allScenes, err := s.database.ListScenes(project)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	scripts, _ := s.database.ListScripts(project)
	episodes := s.seriesEpisodes(project)

	afterRaw := strings.TrimSpace(body.AfterSceneID)
	afterLower := strings.ToLower(afterRaw)
	var afterScene *models.Scene
	if afterRaw != "" && afterLower != "start" && afterLower != "end" {
		for i := range allScenes {
			if allScenes[i].ID == afterRaw {
				afterScene = &allScenes[i]
				break
			}
		}
		if afterScene == nil {
			http.Error(w, "target scene not found", http.StatusNotFound)
			return
		}
		if strings.TrimSpace(body.ScriptID) == "" && afterScene.ScriptID != nil {
			body.ScriptID = *afterScene.ScriptID
		}
	}

	scriptID := strings.TrimSpace(body.ScriptID)
	if scriptID == "" {
		if len(episodes) > 0 {
			scriptID = episodes[len(episodes)-1].ScriptID
		} else if len(scripts) > 0 {
			scriptID = scripts[0].ID
		}
	}
	if scriptID == "" && len(allScenes) == 0 {
		http.Error(w, "create a story first before inserting scenes", http.StatusBadRequest)
		return
	}

	episodeScenes := []models.Scene{}
	for _, sc := range allScenes {
		scScript := ""
		if sc.ScriptID != nil {
			scScript = *sc.ScriptID
		}
		if scScript == scriptID {
			episodeScenes = append(episodeScenes, sc)
		}
	}
	sort.SliceStable(episodeScenes, func(i, j int) bool {
		if episodeScenes[i].SceneOrder != episodeScenes[j].SceneOrder {
			return episodeScenes[i].SceneOrder < episodeScenes[j].SceneOrder
		}
		return episodeScenes[i].CreatedAt.Before(episodeScenes[j].CreatedAt)
	})

	insertAfterOrder := 0
	insertAfterLabel := "at the end of the episode"
	switch {
	case afterLower == "start":
		minOrder := 1
		if len(episodeScenes) > 0 && episodeScenes[0].SceneOrder < minOrder {
			minOrder = episodeScenes[0].SceneOrder
		}
		insertAfterOrder = minOrder - 1
		insertAfterLabel = "at the start of the episode"
	case afterScene != nil:
		insertAfterOrder = afterScene.SceneOrder
		insertAfterLabel = fmt.Sprintf("after scene %d (%s)", afterScene.SceneOrder, afterScene.Title)
	default:
		for _, sc := range episodeScenes {
			if sc.SceneOrder > insertAfterOrder {
				insertAfterOrder = sc.SceneOrder
			}
		}
	}

	brief := s.inheritedInsertBrief(project, scriptID, episodeScenes, afterScene, instruction, count, body.TargetDuration)
	if strings.TrimSpace(body.AspectRatio) != "" {
		brief.AspectRatio = strings.TrimSpace(body.AspectRatio)
	}
	if strings.TrimSpace(body.Resolution) != "" {
		brief.Resolution = strings.TrimSpace(body.Resolution)
	}
	if strings.TrimSpace(body.Language) != "" {
		brief.Language = strings.TrimSpace(body.Language)
	}
	if strings.TrimSpace(body.Style) != "" {
		brief.Style = strings.TrimSpace(body.Style)
	}
	if strings.TrimSpace(body.ConversationMode) != "" {
		brief.ConversationMode = strings.TrimSpace(body.ConversationMode)
	}
	existingCast, briefCastIDs := s.insertEpisodeCast(project, episodeScenes)
	brief.CharacterIDs = briefCastIDs
	brief.CreateCharacters = len(brief.CharacterIDs) < 24

	var scriptTitle, scriptSummary string
	if scriptID != "" {
		if sc, err := s.database.GetScript(scriptID); err == nil {
			scriptTitle, scriptSummary = sc.Title, sc.Summary
		}
	}
	names := s.speakerNames(project)
	summaries := make([]agents.InsertSceneSummary, 0, len(episodeScenes))
	for _, sc := range episodeScenes {
		shotSummaries := []string{}
		if shList, serr := s.database.ListShots(sc.ID); serr == nil {
			for _, sh := range shList {
				shotSummaries = append(shotSummaries, fmt.Sprintf("%ds: %s", sh.Duration, sh.Prompt))
			}
		}
		lineSummaries := []string{}
		for _, l := range sceneSpokenLines(&sc) {
			who := names[l.CharacterID]
			if who == "" {
				who = "Narrator"
			}
			lineSummaries = append(lineSummaries, fmt.Sprintf("%s: %s", who, l.Text))
		}
		summaries = append(summaries, agents.InsertSceneSummary{
			Order:       sc.SceneOrder,
			Title:       sc.Title,
			Summary:     sc.Summary,
			Duration:    sc.Duration,
			Shots:       shotSummaries,
			SpokenLines: lineSummaries,
		})
	}
	withShots := body.GenerateShots == nil || *body.GenerateShots

	op := &models.Op{Kind: "insert_scenes", ProjectID: &project}
	s.operation(w, r, op, func(ctx context.Context) (any, error) {
		sceneCtx := brief.context(guidedStoryContext(ctx, project, brief.CharacterIDs))
		draft, err := s.agents.InsertScenes(sceneCtx, agents.InsertScenesRequest{
			EpisodeTitle:     scriptTitle,
			EpisodeSummary:   scriptSummary,
			ExistingScenes:   summaries,
			ExistingCast:     existingCast,
			InsertAfterLabel: insertAfterLabel,
			Instruction:      instruction,
			SceneCount:       count,
			TargetDuration:   brief.TargetDuration,
			AspectRatio:      brief.AspectRatio,
			StylePrompt:      brief.Style,
			ConversationMode: brief.ConversationMode,
		})
		if err != nil {
			return nil, err
		}
		pruneUnusedDraftCharacters(draft)
		newChars, _, err := s.prepareStoryCharacters(project, brief, draft)
		if err != nil {
			return nil, err
		}

		newScenes := make([]models.Scene, 0, len(draft.Scenes))
		for _, sc := range draft.Scenes {
			sb, err := s.storySceneBrief(project, brief, sc.CharacterIDs, newChars)
			if err != nil {
				return nil, err
			}
			castJSON, err := json.Marshal(sc.CharacterIDs)
			if err != nil || string(castJSON) == "null" {
				castJSON = []byte("[]")
			}
			snapData := map[string]any{
				"generation_brief": sb,
				"spoken_lines":     sc.SpokenLines,
			}
			snapJSON, err := json.Marshal(snapData)
			if err != nil {
				return nil, err
			}
			newScenes = append(newScenes, models.Scene{
				ProjectID:        &project,
				Title:            sc.Title,
				Summary:          sc.Summary,
				Duration:         sc.Duration,
				AspectRatio:      sc.AspectRatio,
				CharacterIDsJSON: castJSON,
				SceneJSON:        snapJSON,
			})
		}

		if err := s.database.InsertEpisodeScenes(project, scriptID, insertAfterOrder, newScenes, newChars); err != nil {
			return nil, err
		}

		if s.voiceAutoLock() {
			vctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, _ = s.ensureAutoVoiceLock(vctx, project, newScenes, brief.Language, false)
			cancel()
		}

		if withShots {
			if err := s.generateShotsForScenes(ctx, project, newScenes); err != nil {
				for i := range newScenes {
					if newScenes[i].ID != "" {
						_ = s.database.DeleteScene(newScenes[i].ID)
					}
				}
				for i := range newChars {
					if newChars[i].ID != "" {
						_ = s.database.DeleteCharacter(newChars[i].ID)
					}
				}
				s.compactSceneOrders(project)
				return nil, err
			}
		}

		chainingWarning := ""
		if len(episodeScenes) > 0 && insertAfterOrder < episodeScenes[len(episodeScenes)-1].SceneOrder {
			jobs, _ := s.database.ListRenderJobs(project)
			for _, j := range jobs {
				if j.Status == models.StatusSucceeded && j.SceneID != nil {
					for _, esc := range episodeScenes {
						if esc.ID == *j.SceneID && esc.SceneOrder > insertAfterOrder {
							chainingWarning = "New scenes were inserted before existing rendered scenes; following chained scenes may need re-rendering or opening images."
							break
						}
					}
				}
				if chainingWarning != "" {
					break
				}
			}
		}

		sceneIDs := make([]string, len(newScenes))
		sceneTitles := make([]string, len(newScenes))
		castSet := map[string]bool{}
		castIDs := []string{}
		for i := range newScenes {
			sceneIDs[i] = newScenes[i].ID
			sceneTitles[i] = newScenes[i].Title
			for _, cid := range models.IDList(newScenes[i].CharacterIDsJSON) {
				if !castSet[cid] {
					castSet[cid] = true
					castIDs = append(castIDs, cid)
				}
			}
		}
		newCharIDs := make([]string, len(newChars))
		for i := range newChars {
			newCharIDs[i] = newChars[i].ID
		}
		res := map[string]any{
			"stage":              "Done",
			"script_id":          scriptID,
			"scene_ids":          sceneIDs,
			"scene_titles":       sceneTitles,
			"character_ids":      newCharIDs,
			"cast_character_ids": castIDs,
			"scene_count":        len(newScenes),
			"after_scene_id":     afterRaw,
		}
		if chainingWarning != "" {
			res["chaining_warning"] = chainingWarning
		}
		return res, nil
	})
}

func (s *Server) inheritedInsertBrief(project, scriptID string, episodeScenes []models.Scene, afterScene *models.Scene, instruction string, count, requestedDur int) generationBrief {
	var seed generationBrief
	if afterScene != nil {
		seed = sceneBrief(afterScene)
	}
	if seed.AspectRatio == "" && len(episodeScenes) > 0 {
		seed = sceneBrief(&episodeScenes[0])
	}
	brief := generationBrief{
		StorytellingID:   seed.StorytellingID,
		BriefVersion:     max(1, seed.BriefVersion),
		BriefConfirmed:   true,
		StyleFingerprint: seed.StyleFingerprint,
		Tone:             seed.Tone,
		Audience:         seed.Audience,
		Platform:         seed.Platform,
		Resolution:       seed.Resolution,
		PresetID:         seed.PresetID,
		CreativePreset:   seed.CreativePreset,
		Style:            seed.Style,
		AspectRatio:      seed.AspectRatio,
		Language:         seed.Language,
		ConversationMode: seed.ConversationMode,
		Music:            seed.Music,
		Idea:             instruction,
		SceneCount:       count,
	}
	if brief.AspectRatio == "" && len(episodeScenes) > 0 {
		brief.AspectRatio = episodeScenes[0].AspectRatio
	}
	if brief.AspectRatio == "" {
		brief.AspectRatio = s.routes().Setting("default_aspect_ratio", "16:9")
	}
	if brief.Resolution == "" {
		brief.Resolution = s.routes().Setting("default_resolution", "720p")
	}
	if brief.Language == "" {
		if d, err := s.database.GetDecision(project, "language"); err == nil && strings.TrimSpace(d.Value) != "" {
			brief.Language = strings.TrimSpace(d.Value)
		}
	}
	if brief.Language == "" {
		brief.Language = s.routes().Setting("dialogue_language", "English")
	}
	if brief.ConversationMode == "" {
		if d, err := s.database.GetDecision(project, "conversation_mode"); err == nil && strings.TrimSpace(d.Value) != "" {
			brief.ConversationMode = strings.TrimSpace(d.Value)
		} else {
			brief.ConversationMode = "dialogue"
		}
	}
	if strings.TrimSpace(brief.Style) == "" {
		if effective, ok := s.effectiveStyle(project, ""); ok || brief.Style == "" {
			brief.Style = effective
		}
	}
	if requestedDur > 0 {
		brief.TargetDuration = requestedDur
	} else if len(episodeScenes) > 0 {
		total := 0
		for _, sc := range episodeScenes {
			total += sc.Duration
		}
		avg := max(4, min(12, total/len(episodeScenes)))
		brief.TargetDuration = avg * count
	} else {
		brief.TargetDuration = 9 * count
	}
	return brief
}

func (s *Server) insertEpisodeCast(project string, episodeScenes []models.Scene) ([]agents.InsertCastSummary, []string) {
	allChars, _ := s.database.ListCharacters(project)
	byID := make(map[string]models.Character, len(allChars))
	for _, c := range allChars {
		byID[c.ID] = c
	}
	seen := map[string]bool{}
	summaries := []agents.InsertCastSummary{}
	ids := []string{}
	add := func(c models.Character) {
		if seen[c.ID] || len(ids) >= 24 {
			return
		}
		seen[c.ID] = true
		ids = append(ids, c.ID)
		summaries = append(summaries, agents.InsertCastSummary{
			ID:          c.ID,
			Name:        c.Name,
			Appearance:  c.Appearance,
			Personality: c.Personality,
		})
	}
	for _, sc := range episodeScenes {
		for _, id := range models.IDList(sc.CharacterIDsJSON) {
			if c, ok := byID[id]; ok {
				add(c)
			}
		}
	}
	for _, c := range allChars {
		add(c)
	}
	return summaries, ids
}

// pruneUnusedDraftCharacters drops newly drafted characters that no inserted scene actually references.
func pruneUnusedDraftCharacters(draft *agents.ScriptDraft) {
	if draft == nil || len(draft.Characters) == 0 {
		return
	}
	used := map[string]bool{}
	for _, sc := range draft.Scenes {
		for _, cid := range sc.CharacterIDs {
			used[cid] = true
		}
		for _, line := range sc.SpokenLines {
			if line.CharacterID != "" {
				used[line.CharacterID] = true
			}
		}
	}
	kept := make([]agents.CharacterDraft, 0, len(draft.Characters))
	for _, ch := range draft.Characters {
		if used["new:"+ch.Key] {
			kept = append(kept, ch)
		}
	}
	draft.Characters = kept
}
