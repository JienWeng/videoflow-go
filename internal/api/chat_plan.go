package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"videoflow-go/internal/agents"
	"videoflow-go/internal/composition"
	"videoflow-go/internal/models"
)

func (s *Server) chatVoicesContext(projectID string) map[string]any {
	profiles, _ := s.database.ListVoiceDocuments(projectID, "profile")
	parsed := make([]map[string]any, 0, len(profiles))
	for _, doc := range profiles {
		var vp voiceProfile
		if json.Unmarshal(doc.Data, &vp) == nil {
			parsed = append(parsed, map[string]any{
				"character_id": vp.CharacterID,
				"provider":     vp.Provider,
				"model":        vp.Model,
				"voice_id":     vp.VoiceID,
				"approved":     vp.Approved,
			})
		}
	}
	return map[string]any{
		"profiles":         parsed,
		"samples":          s.voiceSamples(projectID),
		"auto_lock":        s.voiceAutoLock(),
		"primary_provider": s.primaryVoiceProvider(),
	}
}

func (s *Server) chatCompositionsContext(projectID string) []map[string]any {
	if !composition.ValidID(projectID) {
		return []map[string]any{}
	}
	directory := filepath.Join(s.compositionRoot(), projectID)
	files, err := os.ReadDir(directory)
	if err != nil {
		return []map[string]any{}
	}
	type item struct {
		rev   string
		mtime time.Time
		data  map[string]any
	}
	var items []item
	for _, file := range files {
		if !file.IsDir() || !composition.ValidID(file.Name()) || file.Type()&os.ModeSymlink != 0 {
			continue
		}
		path := filepath.Join(directory, file.Name(), "manifest.json")
		info, lerr := os.Lstat(path)
		if lerr != nil || !info.Mode().IsRegular() {
			continue
		}
		m, merr := composition.Load(s.compositionRoot(), projectID, file.Name())
		if merr != nil {
			continue
		}
		row := map[string]any{
			"revision":      file.Name(),
			"duration":      m.Duration,
			"clip_count":    len(m.Clips),
			"audio_count":   len(m.Audio),
			"caption_count": len(m.Captions),
			"caption_style": m.CaptionStyle,
		}
		if note := readAIEditNote(filepath.Join(directory, file.Name())); note != nil {
			row["ai_edit"] = note
		}
		items = append(items, item{rev: file.Name(), mtime: info.ModTime(), data: row})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mtime.After(items[j].mtime) })
	out := make([]map[string]any, 0, min(3, len(items)))
	for i := 0; i < len(items) && i < 3; i++ {
		out = append(out, items[i].data)
	}
	return out
}

func (s *Server) chatAppSettingsContext(projectID string) map[string]any {
	imgProvider, imgModel := s.routes().MediaSelection("image")
	out := map[string]any{
		"self_check_mode":        s.selfCheckMode(),
		"image_provider":         imgProvider,
		"image_model":            imgModel,
		"default_aspect_ratio":   s.routes().Setting("default_aspect_ratio", "9:16"),
		"default_scene_duration": int(s.routes().NumberSetting("default_scene_duration", 5)),
		"dialogue_language":      s.routes().Setting("dialogue_language", "English"),
	}
	if p, err := s.database.GetProject(projectID); err == nil && p != nil {
		out["project_name"] = p.Name
		if strings.TrimSpace(p.Description) != "" {
			out["project_description"] = p.Description
		}
	}
	return out
}

// chatActionCostClass classifies any canonical chat action for plan gating & badges.
func chatActionCostClass(action string) string {
	switch action {
	case "delete_scene", "delete_character", "delete_shot", "delete_asset", "delete_episode", "delete_output":
		return "destructive"
	case "render_scene", "render_scenes", "render_shot", "retry_render", "finish_video", "resync_export",
		"repair_clip_speech", "make_voice_tracks", "generate_voiceover", "generate_script":
		return "paid"
	case "generate_image", "generate_character_reference", "generate_character_references",
		"replace_real_people", "storyboard", "generate_storyboards", "tweak_asset", "regenerate_asset",
		"generate_assets", "audit_storyboard", "recognise_asset", "run_selfcheck", "style_ingest":
		return "visual"
	default:
		return "free"
	}
}

func stepPlaceholder(val string) bool {
	return strings.HasPrefix(strings.TrimSpace(val), "$step_")
}

func (s *Server) resolveChatExtendedActions(ctx context.Context, turn *chatTurn, res *agents.ChatIntentResponse, action string, intent map[string]interface{}) string {
	_ = ctx
	// Copy structured change objects onto intent for UI / ActionCard / PlanCard.
	if res.SceneChanges != nil {
		intent["scene_changes"] = res.SceneChanges
	}
	if res.ProductionChanges != nil {
		intent["production_changes"] = res.ProductionChanges
	}
	if res.ShotChanges != nil {
		intent["shot_changes"] = res.ShotChanges
	}
	if res.SpokenLinesOp != nil {
		intent["spoken_lines_op"] = res.SpokenLinesOp
	}
	if res.VoiceChanges != nil {
		intent["voice_changes"] = res.VoiceChanges
	}
	if res.StyleChanges != nil {
		intent["style_changes"] = res.StyleChanges
	}
	if res.SettingsChanges != nil {
		intent["settings_changes"] = res.SettingsChanges
	}
	if res.AssetReview != nil {
		intent["asset_review"] = res.AssetReview
	}
	if res.BrandChanges != nil {
		intent["brand_changes"] = res.BrandChanges
	}
	if strings.TrimSpace(res.EpisodeTitle) != "" {
		intent["episode_title"] = strings.TrimSpace(res.EpisodeTitle)
	}
	if strings.TrimSpace(res.OpID) != "" {
		intent["op_id"] = strings.TrimSpace(res.OpID)
	}
	if strings.TrimSpace(res.RevisionID) != "" {
		intent["revision_id"] = strings.TrimSpace(res.RevisionID)
	}
	if strings.TrimSpace(res.BatchID) != "" {
		intent["batch_id"] = strings.TrimSpace(res.BatchID)
	}
	if strings.TrimSpace(res.AfterShotID) != "" {
		intent["after_shot_id"] = strings.TrimSpace(res.AfterShotID)
	}
	if res.TargetDuration > 0 {
		intent["target_duration"] = res.TargetDuration
	}
	if len(res.MergeIDs) > 0 {
		intent["merge_ids"] = res.MergeIDs
	}
	if strings.TrimSpace(res.SteeringNote) != "" {
		intent["steering_note"] = strings.TrimSpace(res.SteeringNote)
	}
	if res.PauseAfterStage != nil {
		intent["pause_after_stage"] = *res.PauseAfterStage
	}
	if len(res.SkipSceneIDs) > 0 {
		intent["skip_scene_ids"] = res.SkipSceneIDs
	}
	if len(res.SkipSteps) > 0 {
		intent["skip_steps"] = res.SkipSteps
	}
	if res.AllowSpeechEdits != nil {
		intent["allow_speech_edits"] = *res.AllowSpeechEdits
	}
	if strings.TrimSpace(res.CompositionRevision) != "" {
		intent["composition_revision"] = strings.TrimSpace(res.CompositionRevision)
	}
	if strings.TrimSpace(res.TargetLanguage) != "" {
		intent["target_language"] = strings.TrimSpace(res.TargetLanguage)
	}
	if res.CharacterChanges != nil {
		var merged map[string]any
		if existing, ok := intent["character_changes"].(map[string]any); ok && existing != nil {
			merged = existing
		} else {
			merged = map[string]any{}
			if c := chatCharacterChanges(res); len(c) > 0 {
				for k, v := range c {
					merged[k] = v
				}
			}
		}
		if len(res.CharacterChanges.VisualRules) > 0 {
			merged["visual_rules"] = res.CharacterChanges.VisualRules
		}
		if len(res.CharacterChanges.VoiceRules) > 0 {
			merged["voice_rules"] = res.CharacterChanges.VoiceRules
		}
		if sd := strings.TrimSpace(res.CharacterChanges.SampleDialogue); sd != "" && len(sd) <= 4000 {
			merged["sample_dialogue"] = sd
		}
		if len(res.CharacterChanges.ReferenceAssetIDs) > 0 {
			merged["reference_asset_ids"] = res.CharacterChanges.ReferenceAssetIDs
		}
		if len(merged) > 0 {
			intent["character_changes"] = merged
		}
	}

	switch action {
	case "update_scene", "update_scene_production", "split_scene", "duplicate_scene", "update_spoken_lines", "fit_script_duration", "select_storyboard":
		s.resolveChatSceneID(turn, res, intent)
		if action == "select_storyboard" {
			if a := s.matchChatAsset(turn, res.AssetID); a != nil {
				intent["asset_id"] = a.ID
			}
		}
	case "merge_scenes":
		ids := res.MergeIDs
		if len(ids) == 0 {
			ids = res.SceneIDs
		}
		resolved := make([]string, 0, len(ids))
		for _, raw := range ids {
			if sc := matchChatSceneRef(turn, raw); sc != nil {
				resolved = append(resolved, sc.ID)
			}
		}
		intent["merge_ids"] = resolved
	case "update_shot", "split_shot", "duplicate_shot":
		if sh, sc := s.matchChatShot(turn, res.ShotID); sh != nil && sc != nil {
			intent["shot_id"] = sh.ID
			intent["scene_id"] = sc.ID
		}
	case "merge_shots":
		ids := res.MergeIDs
		if len(ids) == 0 {
			ids = res.ShotIDs
		}
		intent["merge_ids"] = ids
	case "rename_episode":
		if ep := matchChatEpisode(turn, res); ep != nil {
			intent["script_id"] = ep.ScriptID
			intent["episode_number"] = ep.Number
		}
	case "generate_character_bible":
		if ch := matchChatCharacter(turn, res.CharacterID); ch != nil {
			intent["character_id"] = ch.ID
		}
	case "assign_voice":
		cid := res.CharacterID
		if cid == "" && res.VoiceChanges != nil {
			cid = res.VoiceChanges.CharacterID
		}
		if ch := matchChatCharacter(turn, cid); ch != nil {
			intent["character_id"] = ch.ID
		}
	case "review_asset", "regenerate_asset", "recognise_asset":
		if a := s.matchChatAsset(turn, res.AssetID); a != nil {
			intent["asset_id"] = a.ID
			intent["asset_name"] = a.Name
		}
	case "select_take":
		if res.OutputID != "" {
			intent["output_id"] = res.OutputID
		}
	case "resync_export":
		if script := chatEpisodeScript(turn.scenes, s.seriesEpisodes(turn.projectID), res); script != "" {
			intent["script_id"] = script
		}
		if len(res.SceneIDs) > 0 {
			resolved := []string{}
			for _, raw := range res.SceneIDs {
				if sc := matchChatSceneRef(turn, raw); sc != nil {
					resolved = append(resolved, sc.ID)
				}
			}
			intent["scene_ids"] = resolved
		}
	case "cancel_op", "steer_op":
		if strings.TrimSpace(res.OpID) == "" {
			if ops, err := s.database.ListOps(turn.projectID, 5); err == nil {
				for _, op := range ops {
					if op.Status == models.StatusRunning || op.Status == models.StatusPending {
						intent["op_id"] = op.ID
						break
					}
				}
			}
		}
	case "cancel_render_job":
		if strings.TrimSpace(res.JobID) == "" {
			for _, j := range turn.jobs {
				if j.Active() {
					intent["job_id"] = j.ID
					break
				}
			}
		}
	case "undo_edit":
		if strings.TrimSpace(res.BatchID) == "" && strings.TrimSpace(res.RevisionID) == "" {
			if revs, err := s.database.ListRecentRevisions(20); err == nil {
				for _, r := range revs {
					if s.revisionBelongsToProject(turn.projectID, &r) {
						intent["revision_id"] = r.ID
						break
					}
				}
			}
		}
	case "open_voices":
		intent["action"] = "open_voices"
	case "watch_videos":
		intent["action"] = "watch_videos"
	case "open_settings":
		intent["action"] = "open_settings"
	}
	return action
}

func (s *Server) resolveChatPlanSteps(ctx context.Context, turn *chatTurn, res *agents.ChatIntentResponse, intent map[string]interface{}) {
	_ = ctx
	if len(res.Steps) == 0 {
		return
	}
	limit := min(12, len(res.Steps))
	steps := make([]map[string]any, 0, limit)
	episodes := s.seriesEpisodes(turn.projectID)
	for i := 0; i < limit; i++ {
		st := res.Steps[i]
		act := canonicalChatAction(st.Action)
		if act == "unknown" {
			continue
		}
		if st.SceneID != "" && !stepPlaceholder(st.SceneID) {
			if sc := matchChatSceneRef(turn, st.SceneID); sc != nil {
				st.SceneID = sc.ID
			}
		}
		if st.CharacterID != "" && !stepPlaceholder(st.CharacterID) {
			if ch := matchChatCharacter(turn, st.CharacterID); ch != nil {
				st.CharacterID = ch.ID
			}
		}
		if st.AssetID != "" && !stepPlaceholder(st.AssetID) {
			if a := s.matchChatAsset(turn, st.AssetID); a != nil {
				st.AssetID = a.ID
			}
		}
		if st.ScriptID == "" && st.EpisodeNumber > 0 {
			if st.EpisodeNumber <= len(episodes) {
				st.ScriptID = episodes[st.EpisodeNumber-1].ScriptID
			}
		}
		if act == aiEditAction && st.ScriptID == "" {
			st.ScriptID = chatEpisodeScript(turn.scenes, episodes, &agents.ChatIntentResponse{
				ScriptID:      st.ScriptID,
				EpisodeNumber: st.EpisodeNumber,
				SceneID:       st.SceneID,
			})
		}
		raw, _ := json.Marshal(st)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		if m == nil {
			m = map[string]any{}
		}
		m["index"] = i
		m["action"] = act
		m["cost_class"] = chatActionCostClass(act)
		if strings.TrimSpace(st.Summary) == "" {
			m["summary"] = act
		}
		steps = append(steps, m)
	}
	if len(steps) > 0 {
		intent["steps"] = steps
	}
}

func substituteStepVars(val string, stepResults []map[string]any) string {
	val = strings.TrimSpace(val)
	if !strings.HasPrefix(val, "$step_") {
		return val
	}
	rest := strings.TrimPrefix(val, "$step_")
	dot := strings.IndexByte(rest, '.')
	if dot <= 0 {
		return val
	}
	idx, err := strconv.Atoi(rest[:dot])
	if err != nil || idx < 0 || idx >= len(stepResults) {
		return val
	}
	field := rest[dot+1:]
	if res := stepResults[idx]; res != nil {
		if str, ok := res[field].(string); ok && str != "" {
			return str
		}
	}
	return val
}

func (s *Server) handleApplyChatPlan(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusBadRequest)
		return
	}
	var body struct {
		Steps []agents.ChatActionStep `json:"steps"`
		Label string                  `json:"label"`
	}
	if err := decodeJSON(w, r, &body, 256*1024); err != nil || len(body.Steps) == 0 {
		http.Error(w, "steps array is required", http.StatusBadRequest)
		return
	}
	if len(body.Steps) > 12 {
		http.Error(w, "at most 12 steps can be applied at once", http.StatusBadRequest)
		return
	}
	for i, st := range body.Steps {
		act := canonicalChatAction(st.Action)
		if act == "unknown" {
			http.Error(w, fmt.Sprintf("step %d has unsupported action %q", i, st.Action), http.StatusBadRequest)
			return
		}
		if cls := chatActionCostClass(act); cls == "destructive" {
			http.Error(w, fmt.Sprintf("step %d (%s) is destructive and cannot run automatically in a batch", i, act), http.StatusBadRequest)
			return
		}
	}

	results := make([]map[string]any, 0, len(body.Steps))
	var batchEntries []batchRevisionEntry
	for i, st := range body.Steps {
		st.Action = canonicalChatAction(st.Action)
		st.SceneID = substituteStepVars(st.SceneID, results)
		st.AfterSceneID = substituteStepVars(st.AfterSceneID, results)
		st.AfterShotID = substituteStepVars(st.AfterShotID, results)
		st.ShotID = substituteStepVars(st.ShotID, results)
		st.CharacterID = substituteStepVars(st.CharacterID, results)
		st.AssetID = substituteStepVars(st.AssetID, results)
		st.ScriptID = substituteStepVars(st.ScriptID, results)
		st.OutputID = substituteStepVars(st.OutputID, results)
		st.OpID = substituteStepVars(st.OpID, results)
		st.JobID = substituteStepVars(st.JobID, results)
		for k := range st.SceneIDs {
			st.SceneIDs[k] = substituteStepVars(st.SceneIDs[k], results)
		}
		for k := range st.ShotIDs {
			st.ShotIDs[k] = substituteStepVars(st.ShotIDs[k], results)
		}
		for k := range st.CharacterIDs {
			st.CharacterIDs[k] = substituteStepVars(st.CharacterIDs[k], results)
		}
		for k := range st.MergeIDs {
			st.MergeIDs[k] = substituteStepVars(st.MergeIDs[k], results)
		}
		if st.SceneChanges != nil {
			scCopy := *st.SceneChanges
			scCopy.ScriptID = substituteStepVars(scCopy.ScriptID, results)
			st.SceneChanges = &scCopy
		}
		if st.BrandChanges != nil {
			bcCopy := *st.BrandChanges
			bcCopy.LogoAssetID = substituteStepVars(bcCopy.LogoAssetID, results)
			st.BrandChanges = &bcCopy
		}
		if st.SpokenLinesOp != nil {
			opCopy := *st.SpokenLinesOp
			if len(opCopy.LineIDs) > 0 {
				opCopy.LineIDs = append([]string{}, opCopy.LineIDs...)
				for k := range opCopy.LineIDs {
					opCopy.LineIDs[k] = substituteStepVars(opCopy.LineIDs[k], results)
				}
			}
			if len(opCopy.Lines) > 0 {
				opCopy.Lines = append([]agents.SpokenLineInput{}, opCopy.Lines...)
				for k := range opCopy.Lines {
					opCopy.Lines[k].ID = substituteStepVars(opCopy.Lines[k].ID, results)
					opCopy.Lines[k].CharacterID = substituteStepVars(opCopy.Lines[k].CharacterID, results)
					opCopy.Lines[k].ShotID = substituteStepVars(opCopy.Lines[k].ShotID, results)
				}
			}
			st.SpokenLinesOp = &opCopy
		}
		if st.VoiceChanges != nil {
			vc := *st.VoiceChanges
			vc.CharacterID = substituteStepVars(vc.CharacterID, results)
			st.VoiceChanges = &vc
		}
		if st.ProductionChanges != nil {
			pc := *st.ProductionChanges
			pc.EndFrameAssetID = substituteStepVars(pc.EndFrameAssetID, results)
			st.ProductionChanges = &pc
		}

		res, entries, err := s.executeFreePlanStep(r.Context(), projectID, st)
		if err != nil {
			http.Error(w, fmt.Sprintf("step %d (%s): %v", i, st.Action, err), http.StatusBadRequest)
			return
		}
		batchEntries = append(batchEntries, entries...)
		res["step_index"] = i
		res["action"] = st.Action
		results = append(results, res)
	}

	batchRevID := ""
	if len(batchEntries) > 0 {
		batchID := "batch_" + uuid.New().String()[:8]
		label := strings.TrimSpace(body.Label)
		if label == "" {
			label = fmt.Sprintf("%d chat edit(s)", len(body.Steps))
		}
		payloadBytes, _ := json.Marshal(batchRevisionPayload{
			ProjectID: projectID,
			Label:     label,
			Entries:   batchEntries,
		})
		if rev, err := s.database.CreateRevision("batch", batchID, payloadBytes); err == nil {
			batchRevID = rev.ID
		}
	}
	s.broker.Publish(map[string]any{"type": "project_updated", "project_id": projectID, "batch_revision_id": batchRevID})
	writeJSON(w, http.StatusOK, map[string]any{
		"applied_count":     len(results),
		"batch_revision_id": batchRevID,
		"results":           results,
	})
}

func (s *Server) snapshotSceneEntry(sceneID string) *batchRevisionEntry {
	sc, err := s.database.GetScene(sceneID)
	if err != nil {
		return nil
	}
	raw, _ := json.Marshal(sc)
	return &batchRevisionEntry{EntityType: "scene", EntityID: sc.ID, Action: "restore", SnapshotJSON: raw}
}

func (s *Server) snapshotShotEntry(shotID string) *batchRevisionEntry {
	sh, err := s.database.GetShot(shotID)
	if err != nil {
		return nil
	}
	raw, _ := json.Marshal(sh)
	return &batchRevisionEntry{EntityType: "shot", EntityID: sh.ID, Action: "restore", SnapshotJSON: raw}
}

func (s *Server) snapshotCharEntry(charID string) *batchRevisionEntry {
	ch, err := s.database.GetCharacter(charID)
	if err != nil {
		return nil
	}
	raw, _ := json.Marshal(ch)
	return &batchRevisionEntry{EntityType: "character", EntityID: ch.ID, Action: "restore", SnapshotJSON: raw}
}

func (s *Server) executeFreePlanStep(ctx context.Context, projectID string, st agents.ChatActionStep) (map[string]any, []batchRevisionEntry, error) {
	var undo []batchRevisionEntry
	switch st.Action {
	case "create_character":
		if st.CharacterChanges == nil || strings.TrimSpace(st.CharacterChanges.Name) == "" {
			return nil, nil, fmt.Errorf("character_changes.name is required")
		}
		ch := &models.Character{
			ProjectID:      &projectID,
			Name:           strings.TrimSpace(st.CharacterChanges.Name),
			Appearance:     strings.TrimSpace(st.CharacterChanges.Appearance),
			Description:    strings.TrimSpace(st.CharacterChanges.Description),
			Personality:    strings.TrimSpace(st.CharacterChanges.Personality),
			SampleDialogue: strings.TrimSpace(st.CharacterChanges.SampleDialogue),
		}
		if len(st.CharacterChanges.VisualRules) > 0 {
			ch.VisualRulesJSON, _ = json.Marshal(st.CharacterChanges.VisualRules)
		}
		if len(st.CharacterChanges.VoiceRules) > 0 {
			ch.VoiceRulesJSON, _ = json.Marshal(st.CharacterChanges.VoiceRules)
		}
		if err := s.database.CreateCharacter(ch); err != nil {
			return nil, nil, err
		}
		undo = append(undo, batchRevisionEntry{EntityType: "character", EntityID: ch.ID, Action: "delete"})
		if st.SceneID != "" {
			if e := s.snapshotSceneEntry(st.SceneID); e != nil {
				undo = append(undo, *e)
			}
			_, _ = s.changeSceneCast(st.SceneID, ch.ID, true)
		}
		return map[string]any{"id": ch.ID, "character_id": ch.ID, "name": ch.Name}, undo, nil

	case "update_character":
		if st.CharacterID == "" {
			return nil, nil, fmt.Errorf("character_id is required")
		}
		ch, err := s.database.GetCharacter(st.CharacterID)
		if err != nil || ch.ProjectID == nil || *ch.ProjectID != projectID {
			return nil, nil, fmt.Errorf("character not found")
		}
		if e := s.snapshotCharEntry(ch.ID); e != nil {
			undo = append(undo, *e)
		}
		if st.CharacterChanges != nil {
			if n := strings.TrimSpace(st.CharacterChanges.Name); n != "" {
				ch.Name = n
			}
			if a := strings.TrimSpace(st.CharacterChanges.Appearance); a != "" {
				ch.Appearance = a
			}
			if d := strings.TrimSpace(st.CharacterChanges.Description); d != "" {
				ch.Description = d
			}
			if p := strings.TrimSpace(st.CharacterChanges.Personality); p != "" {
				ch.Personality = p
			}
			if len(st.CharacterChanges.VisualRules) > 0 {
				ch.VisualRulesJSON, _ = json.Marshal(st.CharacterChanges.VisualRules)
			}
			if len(st.CharacterChanges.VoiceRules) > 0 {
				ch.VoiceRulesJSON, _ = json.Marshal(st.CharacterChanges.VoiceRules)
			}
			if sd := strings.TrimSpace(st.CharacterChanges.SampleDialogue); sd != "" {
				ch.SampleDialogue = sd
			}
			if len(st.CharacterChanges.ReferenceAssetIDs) > 0 {
				ch.ReferenceAssetIDsJSON, _ = json.Marshal(st.CharacterChanges.ReferenceAssetIDs)
			}
		}
		if err := s.database.UpdateCharacter(ch); err != nil {
			return nil, nil, err
		}
		return map[string]any{"id": ch.ID, "character_id": ch.ID}, undo, nil

	case "manage_scene_cast":
		sceneIDs := st.SceneIDs
		if len(sceneIDs) == 0 && st.SceneID != "" {
			sceneIDs = []string{st.SceneID}
		}
		charIDs := st.CharacterIDs
		if len(charIDs) == 0 && st.CharacterID != "" {
			charIDs = []string{st.CharacterID}
		}
		if len(sceneIDs) == 0 || len(charIDs) == 0 {
			return nil, nil, fmt.Errorf("scene_id(s) and character_id(s) are required")
		}
		add := strings.ToLower(strings.TrimSpace(st.Operation)) != "remove"
		for _, sid := range sceneIDs {
			sc, err := s.database.GetScene(sid)
			if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
				return nil, nil, fmt.Errorf("scene not found")
			}
		}
		for _, cid := range charIDs {
			ch, err := s.database.GetCharacter(cid)
			if err != nil || ch.ProjectID == nil || *ch.ProjectID != projectID {
				return nil, nil, fmt.Errorf("character not found")
			}
		}
		for _, sid := range sceneIDs {
			if e := s.snapshotSceneEntry(sid); e != nil {
				undo = append(undo, *e)
			}
			for _, cid := range charIDs {
				if _, err := s.changeSceneCast(sid, cid, add); err != nil {
					return nil, nil, err
				}
			}
		}
		return map[string]any{"scene_ids": sceneIDs, "character_ids": charIDs}, undo, nil

	case "create_scene":
		title := "New Scene"
		summary := strings.TrimSpace(st.Instruction)
		dur := int(s.routes().NumberSetting("default_scene_duration", 5))
		ar := s.routes().Setting("default_aspect_ratio", "9:16")
		scriptID := strings.TrimSpace(st.ScriptID)
		if st.SceneChanges != nil {
			if strings.TrimSpace(st.SceneChanges.Title) != "" {
				title = strings.TrimSpace(st.SceneChanges.Title)
			}
			if strings.TrimSpace(st.SceneChanges.Summary) != "" {
				summary = strings.TrimSpace(st.SceneChanges.Summary)
			}
			if st.SceneChanges.Duration > 0 {
				dur = st.SceneChanges.Duration
			}
			if strings.TrimSpace(st.SceneChanges.AspectRatio) != "" {
				ar = strings.TrimSpace(st.SceneChanges.AspectRatio)
			}
			if strings.TrimSpace(st.SceneChanges.ScriptID) != "" {
				scriptID = strings.TrimSpace(st.SceneChanges.ScriptID)
			}
		}
		sc := &models.Scene{
			ProjectID:   &projectID,
			Title:       title,
			Summary:     summary,
			Duration:    dur,
			AspectRatio: ar,
			SceneJSON:   json.RawMessage(`{}`),
		}
		if scriptID != "" {
			sc.ScriptID = &scriptID
		}
		if all, _ := s.database.ListScenes(projectID); len(all) > 0 {
			maxOrder := 0
			for _, x := range all {
				if x.SceneOrder > maxOrder {
					maxOrder = x.SceneOrder
				}
			}
			sc.SceneOrder = maxOrder + 1
		}
		if err := s.database.CreateScene(sc); err != nil {
			return nil, nil, err
		}
		undo = append(undo, batchRevisionEntry{EntityType: "scene", EntityID: sc.ID, Action: "delete"})
		return map[string]any{"id": sc.ID, "scene_id": sc.ID, "title": sc.Title}, undo, nil

	case "update_scene":
		if st.SceneID == "" {
			return nil, nil, fmt.Errorf("scene_id is required")
		}
		sc, err := s.database.GetScene(st.SceneID)
		if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
			return nil, nil, fmt.Errorf("scene not found")
		}
		if e := s.snapshotSceneEntry(sc.ID); e != nil {
			undo = append(undo, *e)
		}
		if st.SceneChanges != nil {
			c := st.SceneChanges
			if strings.TrimSpace(c.Title) != "" {
				sc.Title = strings.TrimSpace(c.Title)
			}
			if strings.TrimSpace(c.Summary) != "" {
				sc.Summary = strings.TrimSpace(c.Summary)
			}
			if c.Duration > 0 {
				sc.Duration = c.Duration
			}
			if c.AspectRatio == "16:9" || c.AspectRatio == "9:16" || c.AspectRatio == "1:1" {
				sc.AspectRatio = c.AspectRatio
			}
			if strings.TrimSpace(c.ScriptID) != "" {
				sid := strings.TrimSpace(c.ScriptID)
				sc.ScriptID = &sid
			}
			brief := sceneBrief(sc)
			briefChanged := false
			if strings.TrimSpace(c.Resolution) != "" {
				brief.Resolution = strings.TrimSpace(c.Resolution)
				briefChanged = true
			}
			if strings.TrimSpace(c.Language) != "" {
				brief.Language = strings.TrimSpace(c.Language)
				briefChanged = true
			}
			if strings.TrimSpace(c.ConversationMode) != "" {
				brief.ConversationMode = strings.TrimSpace(c.ConversationMode)
				briefChanged = true
			}
			if strings.TrimSpace(c.StylePresetID) != "" {
				brief.PresetID = strings.TrimSpace(c.StylePresetID)
				if preset, perr := s.findPreset(brief.PresetID); perr == nil && preset != nil {
					brief.CreativePreset = preset
					brief.Style = preset.Style
				}
				briefChanged = true
			}
			if strings.TrimSpace(c.StylePrompt) != "" {
				brief.Style = strings.TrimSpace(c.StylePrompt)
				brief.PresetID = "custom"
				brief.CreativePreset = nil
				briefChanged = true
			}
			if briefChanged {
				var doc map[string]json.RawMessage
				_ = json.Unmarshal(sc.SceneJSON, &doc)
				if doc == nil {
					doc = map[string]json.RawMessage{}
				}
				doc["generation_brief"], _ = json.Marshal(brief)
				sc.SceneJSON, _ = json.Marshal(doc)
			}
		}
		if err := s.database.UpdateScene(sc); err != nil {
			return nil, nil, err
		}
		return map[string]any{"id": sc.ID, "scene_id": sc.ID, "duration": sc.Duration}, undo, nil

	case "update_scene_production":
		if st.SceneID == "" {
			return nil, nil, fmt.Errorf("scene_id is required")
		}
		sc, err := s.database.GetScene(st.SceneID)
		if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
			return nil, nil, fmt.Errorf("scene not found")
		}
		if e := s.snapshotSceneEntry(sc.ID); e != nil {
			undo = append(undo, *e)
		}
		prod := sceneProduction(sc)
		if st.ProductionChanges != nil {
			pc := st.ProductionChanges
			if pc.VideoInput != "" {
				prod.VideoInput = pc.VideoInput
			}
			if pc.Transition != "" {
				if pc.Transition == "auto" {
					prod.Transition = ""
				} else {
					prod.Transition = pc.Transition
				}
			}
			if pc.EndTransition != "" {
				if pc.EndTransition == "open" {
					prod.EndTransition = ""
					prod.EndFrameAssetID = ""
				} else {
					prod.EndTransition = pc.EndTransition
				}
			}
			if pc.EndFrameAssetID != "" {
				prod.EndFrameAssetID = pc.EndFrameAssetID
			}
			if pc.AudioMode != "" {
				prod.AudioMode = currentAudioMode(pc.AudioMode)
			}
			if pc.Strategy != "" {
				prod.Strategy = pc.Strategy
			}
			if pc.MusicPrompt != "" {
				prod.MusicPrompt = pc.MusicPrompt
			}
			if len(pc.DialogueShots) > 0 {
				if prod.DialogueShots == nil {
					prod.DialogueShots = map[string]string{}
				}
				for k, v := range pc.DialogueShots {
					prod.DialogueShots[k] = v
				}
			}
		}
		if err := validateProduction(prod); err != nil {
			return nil, nil, err
		}
		var doc map[string]json.RawMessage
		_ = json.Unmarshal(sc.SceneJSON, &doc)
		if doc == nil {
			doc = map[string]json.RawMessage{}
		}
		doc["production"], _ = json.Marshal(prod)
		sc.SceneJSON, _ = json.Marshal(doc)
		if err := s.database.UpdateScene(sc); err != nil {
			return nil, nil, err
		}
		return map[string]any{"id": sc.ID, "scene_id": sc.ID, "production": prod}, undo, nil

	case "split_scene":
		if e := s.snapshotSceneEntry(st.SceneID); e != nil {
			undo = append(undo, *e)
		}
		first, second, err := s.splitScene(projectID, st.SceneID, st.AfterShotID, 0)
		if err != nil {
			return nil, nil, err
		}
		undo = append(undo, batchRevisionEntry{EntityType: "scene", EntityID: second.ID, Action: "delete"})
		return map[string]any{"id": second.ID, "first_scene_id": first.ID, "second_scene_id": second.ID}, undo, nil

	case "merge_scenes":
		ids := st.MergeIDs
		if len(ids) == 0 {
			ids = st.SceneIDs
		}
		if len(ids) > 0 {
			if e := s.snapshotSceneEntry(ids[0]); e != nil {
				undo = append(undo, *e)
			}
		}
		merged, err := s.mergeScenes(projectID, ids)
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"id": merged.ID, "scene_id": merged.ID}, undo, nil

	case "duplicate_scene":
		dup, err := s.duplicateScene(projectID, st.SceneID)
		if err != nil {
			return nil, nil, err
		}
		undo = append(undo, batchRevisionEntry{EntityType: "scene", EntityID: dup.ID, Action: "delete"})
		return map[string]any{"id": dup.ID, "scene_id": dup.ID}, undo, nil

	case "rename_episode":
		if st.ScriptID == "" || strings.TrimSpace(st.EpisodeTitle) == "" {
			return nil, nil, fmt.Errorf("script_id and episode_title are required")
		}
		cur, err := s.database.GetScript(st.ScriptID)
		if err != nil || cur.ProjectID == nil || *cur.ProjectID != projectID {
			return nil, nil, fmt.Errorf("episode not found")
		}
		raw, _ := json.Marshal(cur)
		undo = append(undo, batchRevisionEntry{EntityType: "script", EntityID: cur.ID, Action: "restore", SnapshotJSON: raw})
		title := strings.TrimSpace(st.EpisodeTitle)
		updated, err := s.database.UpdateScript(projectID, cur.ID, &title, nil, nil, nil)
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"id": updated.ID, "script_id": updated.ID, "title": updated.Title}, undo, nil

	case "create_shot":
		if st.SceneID == "" {
			return nil, nil, fmt.Errorf("scene_id is required")
		}
		sc, err := s.database.GetScene(st.SceneID)
		if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
			return nil, nil, fmt.Errorf("scene not found")
		}
		if e := s.snapshotSceneEntry(st.SceneID); e != nil {
			undo = append(undo, *e)
		}
		existing, _ := s.database.ListShots(st.SceneID)
		dur := 4
		var cam, mv *string
		if st.ShotDetails != nil {
			if st.ShotDetails.Duration > 0 {
				dur = min(15, st.ShotDetails.Duration)
			}
			if c := strings.TrimSpace(st.ShotDetails.Camera); c != "" {
				cam = &c
			}
			if m := strings.TrimSpace(st.ShotDetails.Movement); m != "" {
				mv = &m
			}
		}
		sh := &models.Shot{
			SceneID:   st.SceneID,
			ShotOrder: len(existing),
			Duration:  dur,
			Prompt:    strings.TrimSpace(st.Instruction),
			Camera:    cam,
			Movement:  mv,
		}
		if err := s.database.CreateShot(sh); err != nil {
			return nil, nil, err
		}
		undo = append(undo, batchRevisionEntry{EntityType: "shot", EntityID: sh.ID, Action: "delete"})
		_ = s.syncSceneDurationFromShots(projectID, st.SceneID)
		return map[string]any{"id": sh.ID, "shot_id": sh.ID, "scene_id": sh.SceneID}, undo, nil

	case "update_shot":
		if st.ShotID == "" {
			return nil, nil, fmt.Errorf("shot_id is required")
		}
		sh, err := s.database.GetShot(st.ShotID)
		if err != nil {
			return nil, nil, fmt.Errorf("shot not found")
		}
		sc, serr := s.database.GetScene(sh.SceneID)
		if serr != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
			return nil, nil, fmt.Errorf("shot not found")
		}
		if e := s.snapshotShotEntry(sh.ID); e != nil {
			undo = append(undo, *e)
		}
		if e := s.snapshotSceneEntry(sc.ID); e != nil {
			undo = append(undo, *e)
		}
		if st.ShotChanges != nil {
			if strings.TrimSpace(st.ShotChanges.Prompt) != "" {
				sh.Prompt = strings.TrimSpace(st.ShotChanges.Prompt)
			}
			if st.ShotChanges.Duration > 0 {
				sh.Duration = min(15, max(1, st.ShotChanges.Duration))
			}
			if strings.TrimSpace(st.ShotChanges.Camera) != "" {
				cam := strings.TrimSpace(st.ShotChanges.Camera)
				sh.Camera = &cam
			}
			if strings.TrimSpace(st.ShotChanges.Movement) != "" {
				mv := strings.TrimSpace(st.ShotChanges.Movement)
				sh.Movement = &mv
			}
		} else if strings.TrimSpace(st.Instruction) != "" {
			sh.Prompt = strings.TrimSpace(st.Instruction)
		}
		if err := s.database.UpdateShot(sh); err != nil {
			return nil, nil, err
		}
		if st.ShotChanges == nil || st.ShotChanges.SyncSceneDuration == nil || *st.ShotChanges.SyncSceneDuration {
			_ = s.syncSceneDurationFromShots(projectID, sc.ID)
		}
		return map[string]any{"id": sh.ID, "shot_id": sh.ID, "scene_id": sc.ID}, undo, nil

	case "split_shot":
		if e := s.snapshotShotEntry(st.ShotID); e != nil {
			undo = append(undo, *e)
		}
		first, second, err := s.splitShot(projectID, st.ShotID)
		if err != nil {
			return nil, nil, err
		}
		undo = append(undo, batchRevisionEntry{EntityType: "shot", EntityID: second.ID, Action: "delete"})
		return map[string]any{"id": second.ID, "first_shot_id": first.ID, "second_shot_id": second.ID, "scene_id": first.SceneID}, undo, nil

	case "merge_shots":
		merged, err := s.mergeShots(projectID, st.MergeIDs)
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"id": merged.ID, "shot_id": merged.ID, "scene_id": merged.SceneID}, undo, nil

	case "duplicate_shot":
		dup, err := s.duplicateShot(projectID, st.ShotID)
		if err != nil {
			return nil, nil, err
		}
		undo = append(undo, batchRevisionEntry{EntityType: "shot", EntityID: dup.ID, Action: "delete"})
		return map[string]any{"id": dup.ID, "shot_id": dup.ID, "scene_id": dup.SceneID}, undo, nil

	case "reorder_shots":
		if st.SceneID == "" || len(st.ShotIDs) < 2 {
			return nil, nil, fmt.Errorf("scene_id and at least 2 shot_ids are required")
		}
		sc, err := s.database.GetScene(st.SceneID)
		if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
			return nil, nil, fmt.Errorf("scene not found")
		}
		if e := s.snapshotSceneEntry(st.SceneID); e != nil {
			undo = append(undo, *e)
		}
		if err := s.database.ReorderShots(st.SceneID, st.ShotIDs); err != nil {
			return nil, nil, err
		}
		return map[string]any{"scene_id": st.SceneID, "shot_ids": st.ShotIDs}, undo, nil

	case "reorder_scenes":
		ids := st.SceneIDs
		if len(ids) < 2 {
			return nil, nil, fmt.Errorf("at least 2 scene_ids are required")
		}
		if err := s.database.ReorderScenes(projectID, ids); err != nil {
			return nil, nil, err
		}
		return map[string]any{"scene_ids": ids}, undo, nil

	case "update_spoken_lines":
		if st.SceneID == "" || st.SpokenLinesOp == nil {
			return nil, nil, fmt.Errorf("scene_id and spoken_lines_op are required")
		}
		sc, err := s.database.GetScene(st.SceneID)
		if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
			return nil, nil, fmt.Errorf("scene not found")
		}
		if e := s.snapshotSceneEntry(sc.ID); e != nil {
			undo = append(undo, *e)
		}
		if strings.ToLower(strings.TrimSpace(st.SpokenLinesOp.Mode)) == "fit_duration" {
			updated, _, fit, err := s.fitSceneDurationToSpeech(ctx, projectID, sc.ID)
			if err != nil {
				return nil, nil, err
			}
			return map[string]any{"scene_id": updated.ID, "duration": updated.Duration, "speech_fit": fit}, undo, nil
		}
		nextLines, err := s.applySpokenLinesOp(projectID, sc, st.SpokenLinesOp)
		if err != nil {
			return nil, nil, err
		}
		if err := s.saveSpokenLines(sc, nextLines); err != nil {
			return nil, nil, err
		}
		return map[string]any{"scene_id": sc.ID, "spoken_lines": nextLines}, undo, nil

	case "fit_script_duration":
		updated, _, fit, err := s.fitSceneDurationToSpeech(ctx, projectID, st.SceneID)
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"scene_id": updated.ID, "duration": updated.Duration, "speech_fit": fit}, undo, nil

	case "manage_asset_link":
		add := strings.ToLower(strings.TrimSpace(st.Operation)) != "detach"
		a, aerr := s.database.GetAsset(st.AssetID)
		if aerr != nil || a.ProjectID == nil || *a.ProjectID != projectID {
			return nil, nil, fmt.Errorf("asset not found")
		}
		if st.ShotID != "" {
			sh, serr := s.database.GetShot(st.ShotID)
			if serr != nil {
				return nil, nil, fmt.Errorf("shot not found")
			}
			sc, cerr := s.database.GetScene(sh.SceneID)
			if cerr != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
				return nil, nil, fmt.Errorf("shot not found")
			}
			if e := s.snapshotShotEntry(st.ShotID); e != nil {
				undo = append(undo, *e)
			}
			if add {
				if err := s.database.AttachShotAsset(st.ShotID, st.AssetID); err != nil {
					return nil, nil, err
				}
			} else {
				if err := s.database.DetachShotAsset(st.ShotID, st.AssetID); err != nil {
					return nil, nil, err
				}
			}
			return map[string]any{"shot_id": st.ShotID, "asset_id": st.AssetID}, undo, nil
		}
		if st.SceneID != "" {
			sc, err := s.database.GetScene(st.SceneID)
			if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
				return nil, nil, fmt.Errorf("scene not found")
			}
			if e := s.snapshotSceneEntry(st.SceneID); e != nil {
				undo = append(undo, *e)
			}
			if err := s.database.SetSceneReference(projectID, sc.ID, st.AssetID, add, "", sc.UpdatedAt); err != nil {
				return nil, nil, err
			}
			s.broker.Publish(map[string]any{"type": "scene_references_changed", "scene_id": sc.ID, "project_id": projectID})
			return map[string]any{"scene_id": st.SceneID, "asset_id": st.AssetID}, undo, nil
		}
		return nil, nil, fmt.Errorf("shot_id or scene_id is required")

	case "set_scene_background":
		sceneIDs := st.SceneIDs
		if len(sceneIDs) == 0 && st.SceneID != "" {
			sceneIDs = []string{st.SceneID}
		}
		if st.AssetID == "" || len(sceneIDs) == 0 {
			return nil, nil, fmt.Errorf("asset_id and scene_id(s) are required")
		}
		a, aerr := s.database.GetAsset(st.AssetID)
		if aerr != nil || a.ProjectID == nil || *a.ProjectID != projectID {
			return nil, nil, fmt.Errorf("asset not found")
		}
		checkedScenes := make([]*models.Scene, 0, len(sceneIDs))
		for _, sid := range sceneIDs {
			sc, err := s.database.GetScene(sid)
			if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
				return nil, nil, fmt.Errorf("scene not found")
			}
			checkedScenes = append(checkedScenes, sc)
		}
		for _, sc := range checkedScenes {
			if e := s.snapshotSceneEntry(sc.ID); e != nil {
				undo = append(undo, *e)
			}
			replaceID := ""
			for _, bid := range s.sceneBoundAssets(sc) {
				if bid == st.AssetID {
					replaceID = ""
					break
				}
				if existing, gerr := s.database.GetAsset(bid); gerr == nil && isLocationType(existing.Type) && replaceID == "" {
					replaceID = bid
				}
			}
			if err := s.database.SetSceneReference(projectID, sc.ID, st.AssetID, true, replaceID, sc.UpdatedAt); err != nil {
				return nil, nil, err
			}
			s.broker.Publish(map[string]any{"type": "scene_references_changed", "scene_id": sc.ID, "project_id": projectID})
		}
		return map[string]any{"asset_id": st.AssetID, "scene_ids": sceneIDs}, undo, nil

	case "select_storyboard":
		if st.SceneID == "" || st.AssetID == "" {
			return nil, nil, fmt.Errorf("scene_id and asset_id are required")
		}
		sc, err := s.database.GetScene(st.SceneID)
		if err != nil || sc.ProjectID == nil || *sc.ProjectID != projectID {
			return nil, nil, fmt.Errorf("scene not found")
		}
		a, err := s.database.GetAsset(st.AssetID)
		if err != nil || a.ProjectID == nil || *a.ProjectID != projectID {
			return nil, nil, fmt.Errorf("asset not found")
		}
		if e := s.snapshotSceneEntry(st.SceneID); e != nil {
			undo = append(undo, *e)
		}
		setSceneTransitionStoryboard(sc)
		if _, err := s.attachStoryboard(sc, []models.Asset{*a}); err != nil {
			return nil, nil, err
		}
		return map[string]any{"scene_id": sc.ID, "asset_id": a.ID}, undo, nil

	case "update_asset":
		a, err := s.database.GetAsset(st.AssetID)
		if err != nil || a.ProjectID == nil || *a.ProjectID != projectID {
			return nil, nil, fmt.Errorf("asset not found")
		}
		raw, _ := json.Marshal(a)
		undo = append(undo, batchRevisionEntry{EntityType: "asset", EntityID: a.ID, Action: "restore", SnapshotJSON: raw})
		if st.AssetChanges != nil {
			if n := strings.TrimSpace(st.AssetChanges.Name); n != "" {
				a.Name = n
			}
			if d := strings.TrimSpace(st.AssetChanges.Description); d != "" {
				a.Description = d
			}
			if t := normalizeAssetType(st.AssetChanges.Type); t != "" {
				a.Type = t
			}
		}
		if st.AssetReview != nil && len(st.AssetReview.LockedTraits) > 0 {
			var meta map[string]any
			_ = json.Unmarshal(a.MetadataJSON, &meta)
			if meta == nil {
				meta = map[string]any{}
			}
			meta["locked_traits"] = st.AssetReview.LockedTraits
			a.MetadataJSON, _ = json.Marshal(meta)
		}
		if err := s.database.UpdateAsset(a); err != nil {
			return nil, nil, err
		}
		return map[string]any{"id": a.ID, "asset_id": a.ID}, undo, nil

	case "review_asset":
		a, err := s.database.GetAsset(st.AssetID)
		if err != nil || a.ProjectID == nil || *a.ProjectID != projectID {
			return nil, nil, fmt.Errorf("asset not found")
		}
		raw, _ := json.Marshal(a)
		undo = append(undo, batchRevisionEntry{EntityType: "asset", EntityID: a.ID, Action: "restore", SnapshotJSON: raw})
		status := "approved"
		if st.AssetReview != nil && st.AssetReview.Status != "" {
			status = strings.ToLower(strings.TrimSpace(st.AssetReview.Status))
		}
		var meta map[string]any
		_ = json.Unmarshal(a.MetadataJSON, &meta)
		if meta == nil {
			meta = map[string]any{}
		}
		meta["consistency_review"] = status
		meta["consistency_reviewed_at"] = time.Now().UTC().Format(time.RFC3339Nano)
		a.MetadataJSON, _ = json.Marshal(meta)
		if err := s.database.UpdateAssetReview(projectID, a.ID, a.UpdatedAt, a.MetadataJSON); err != nil {
			return nil, nil, err
		}
		return map[string]any{"id": a.ID, "asset_id": a.ID, "status": status}, undo, nil

	case "update_style":
		cur, err := s.database.GetStyleGuide(projectID)
		if err != nil || cur == nil {
			def := defaultStyleGuide(projectID)
			cur = &def
		}
		raw, _ := json.Marshal(cur)
		undo = append(undo, batchRevisionEntry{EntityType: "style", EntityID: projectID, Action: "restore", SnapshotJSON: raw})
		next := *cur
		if st.StyleChanges != nil {
			sc := st.StyleChanges
			if strings.TrimSpace(sc.Name) != "" {
				next.Name = strings.TrimSpace(sc.Name)
			}
			if strings.TrimSpace(sc.StylePrompt) != "" {
				next.StylePrompt = strings.TrimSpace(sc.StylePrompt)
			}
			if strings.TrimSpace(sc.Palette) != "" {
				next.Palette = strings.TrimSpace(sc.Palette)
			}
			if strings.TrimSpace(sc.Lighting) != "" {
				next.Lighting = strings.TrimSpace(sc.Lighting)
			}
			if strings.TrimSpace(sc.Audience) != "" {
				next.Audience = strings.TrimSpace(sc.Audience)
			}
			if strings.TrimSpace(sc.Tone) != "" {
				next.Tone = strings.TrimSpace(sc.Tone)
			}
		}
		next.ProjectID = &projectID
		if err := s.database.UpsertStyleGuide(&next); err != nil {
			return nil, nil, err
		}
		if st.StyleChanges != nil && st.StyleChanges.PropagateToScenes != nil && *st.StyleChanges.PropagateToScenes {
			s.propagateStyleToScenes(projectID, styleDirection(&next))
		}
		return map[string]any{"style_prompt": next.StylePrompt}, undo, nil

	case "assign_voice":
		if st.VoiceChanges == nil {
			return nil, nil, fmt.Errorf("voice_changes is required")
		}
		cid := st.CharacterID
		if cid == "" {
			cid = st.VoiceChanges.CharacterID
		}
		if err := s.voiceCharacter(projectID, cid); err != nil {
			return nil, nil, err
		}
		if st.VoiceChanges.VoiceID == "" {
			s.voiceProfileMu.Lock()
			_ = s.database.DeleteVoiceDocument(projectID, "profile", cid)
			s.voiceProfileMu.Unlock()
			s.forgetDecision(projectID, "voice:"+cid)
			return map[string]any{"character_id": cid, "unbound": true}, undo, nil
		}
		prov := st.VoiceChanges.Provider
		if prov == "" {
			prov = s.primaryVoiceProvider()
		}
		mod := st.VoiceChanges.Model
		if mod == "" {
			mod = "auto"
		}
		approved := true
		if st.VoiceChanges.Approved != nil {
			approved = *st.VoiceChanges.Approved
		}
		vp := voiceProfile{CharacterID: cid, Provider: prov, Model: mod, VoiceID: st.VoiceChanges.VoiceID, Approved: approved}
		rev := 0
		if cur, err := s.database.GetVoiceDocument(projectID, "profile", cid); err == nil {
			rev = cur.Revision
		}
		s.voiceProfileMu.Lock()
		saved, err := s.database.SaveVoiceDocument(projectID, "profile", cid, rev, voiceJSON(vp))
		s.voiceProfileMu.Unlock()
		if err != nil {
			return nil, nil, err
		}
		if vp.Approved {
			s.recordDecision(projectID, "voice:"+cid, prov+" voice "+vp.VoiceID)
		}
		return map[string]any{"character_id": cid, "voice_id": vp.VoiceID, "revision": saved.Revision}, undo, nil

	case "update_voice_preferences":
		updates := map[string]any{}
		if st.VoiceChanges != nil {
			if st.VoiceChanges.VoiceAutoLock != nil {
				updates[voiceAutoLockSetting] = *st.VoiceChanges.VoiceAutoLock
			}
			if st.VoiceChanges.PrimaryProvider != "" {
				updates["voice_primary_provider"] = st.VoiceChanges.PrimaryProvider
			}
		}
		if len(updates) > 0 {
			if err := s.database.SetAppSettings(updates); err != nil {
				return nil, nil, err
			}
		}
		return map[string]any{"voice_preferences": updates}, undo, nil

	case "select_take":
		if st.OutputID == "" {
			return nil, nil, fmt.Errorf("output_id is required")
		}
		updated, err := s.database.SelectRenderOutput(st.OutputID, projectID)
		if err != nil {
			return nil, nil, err
		}
		s.broker.Publish(map[string]any{"type": "job_updated", "job_id": updated.RenderJobID, "output_id": updated.ID, "project_id": projectID})
		return map[string]any{"output_id": updated.ID, "selected": true}, undo, nil

	case "accept_selfcheck":
		if st.OutputID == "" && st.AssetID == "" {
			return nil, nil, fmt.Errorf("output_id or asset_id is required")
		}
		var kind, id string
		var target *selfCheckTarget
		var rec *selfCheckRecord
		if st.OutputID != "" {
			id = st.OutputID
			for _, k := range []string{selfCheckClip, selfCheckClipAudio} {
				if t, terr := s.selfCheckTarget(projectID, k, id); terr == nil {
					if r := t.stored(); r != nil {
						kind, target, rec = k, t, r
						if !r.passes() {
							break
						}
					}
				}
			}
		} else {
			id = st.AssetID
			a, aerr := s.database.GetAsset(id)
			if aerr != nil || a.ProjectID == nil || *a.ProjectID != projectID {
				return nil, nil, errSelfCheckNotFound
			}
			kind = selfCheckScenePicture
			if a.Type == "character_reference" {
				kind = selfCheckCharacterSheet
			} else if a.Type == "prop" || isLocationType(a.Type) {
				kind = selfCheckReferenceAsset
			}
			var err error
			target, err = s.selfCheckTarget(projectID, kind, id)
			if err != nil {
				return nil, nil, err
			}
			rec = target.stored()
		}
		if target == nil || rec == nil {
			return nil, nil, fmt.Errorf("no self-check record to accept")
		}
		now := time.Now().UTC()
		rec.AcceptedAt = &now
		if err := s.saveSelfCheck(target, *rec); err != nil {
			return nil, nil, err
		}
		return map[string]any{"kind": kind, "id": id, "accepted": true}, undo, nil

	case "update_settings":
		if st.SettingsChanges == nil {
			return nil, nil, fmt.Errorf("settings_changes is required")
		}
		updates := map[string]any{}
		if sc := st.SettingsChanges.SelfCheckMode; sc == "balanced" || sc == "strict" || sc == "off" {
			updates["self_check_mode"] = sc
		}
		if ar := st.SettingsChanges.DefaultAspectRatio; ar == "16:9" || ar == "9:16" || ar == "1:1" {
			updates["default_aspect_ratio"] = ar
		}
		if st.SettingsChanges.DefaultSceneDuration > 0 && st.SettingsChanges.DefaultSceneDuration <= 120 {
			updates["default_scene_duration"] = st.SettingsChanges.DefaultSceneDuration
		}
		if strings.TrimSpace(st.SettingsChanges.DialogueLanguage) != "" {
			updates["dialogue_language"] = strings.TrimSpace(st.SettingsChanges.DialogueLanguage)
		}
		if strings.TrimSpace(st.SettingsChanges.ImageProvider) != "" {
			updates["default_image_provider"] = strings.TrimSpace(st.SettingsChanges.ImageProvider)
		}
		if strings.TrimSpace(st.SettingsChanges.ImageModel) != "" {
			updates["image_model"] = strings.TrimSpace(st.SettingsChanges.ImageModel)
		}
		if len(updates) > 0 {
			if err := s.database.SetAppSettings(updates); err != nil {
				return nil, nil, err
			}
		}
		return map[string]any{"settings": updates}, undo, nil

	case "approve_clips":
		report, err := s.approveClips(projectID, approveClipsRequest{ScriptID: st.ScriptID, SceneIDs: st.SceneIDs, IncludeFlagged: true}, "chat")
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"approval": report}, undo, nil

	case "undo_edit":
		revID := strings.TrimSpace(st.RevisionID)
		if revID == "" {
			revID = strings.TrimSpace(st.BatchID)
		}
		if revID == "" {
			if revs, err := s.database.ListRecentRevisions(20); err == nil {
				for _, r := range revs {
					if s.revisionBelongsToProject(projectID, &r) {
						revID = r.ID
						break
					}
				}
			}
		}
		if revID == "" {
			return nil, nil, fmt.Errorf("no revision available to undo")
		}
		if err := s.revertRevisionByID(projectID, revID); err != nil {
			return nil, nil, err
		}
		return map[string]any{"reverted_revision_id": revID}, undo, nil

	case "cancel_op":
		if st.OpID == "" {
			return nil, nil, fmt.Errorf("op_id is required")
		}
		op, err := s.cancelOpByID(projectID, st.OpID, false)
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"op_id": op.ID, "status": op.Status}, undo, nil

	case "cancel_render_job":
		if st.JobID == "" {
			return nil, nil, fmt.Errorf("job_id is required")
		}
		job, err := s.database.GetRenderJob(st.JobID)
		if err != nil || job.ProjectID == nil || *job.ProjectID != projectID {
			return nil, nil, fmt.Errorf("render job not found")
		}
		if job.Status == models.StatusReconciliationRequired {
			return nil, nil, fmt.Errorf("render job has an uncertain upstream request; use Check again or Stop waiting")
		}
		s.cancelRenderJobBestEffort(st.JobID)
		status := job.Status
		if fresh, ferr := s.database.GetRenderJob(st.JobID); ferr == nil {
			status = fresh.Status
		}
		return map[string]any{"job_id": st.JobID, "status": status}, undo, nil

	case "steer_op":
		if st.OpID == "" {
			return nil, nil, fmt.Errorf("op_id is required")
		}
		state := s.applyOpSteer(projectID, st.OpID, opSteerPatch{
			PauseAfterStage: st.PauseAfterStage,
			SkipSceneIDs:    st.SkipSceneIDs,
			SkipSteps:       st.SkipSteps,
			Note:            st.SteeringNote,
		})
		return map[string]any{"op_id": st.OpID, "steer": state}, undo, nil

	case "set_music":
		music := strings.TrimSpace(st.Music)
		if music == "" {
			music = "none"
		}
		scenes, _ := s.database.ListScenes(projectID)
		episodes := s.seriesEpisodes(projectID)
		batch, reply := s.chatSetMusic(ctx, scenes, episodes, &agents.ChatIntentResponse{
			ScriptID:      st.ScriptID,
			EpisodeNumber: st.EpisodeNumber,
			SceneID:       st.SceneID,
			Music:         music,
		})
		if len(batch) == 0 && !strings.HasPrefix(reply, "Music is now off") && !strings.HasPrefix(reply, "Music for episode") {
			return nil, nil, fmt.Errorf("%s", reply)
		}
		return map[string]any{"music": st.Music, "scenes": batch, "reply": reply}, undo, nil

	case "clear_failed_videos":
		cleared, _ := s.database.ClearFailedRenders(projectID)
		return map[string]any{"cleared": cleared}, undo, nil
	}
	return nil, nil, fmt.Errorf("action %q cannot run inside free batch apply-plan", st.Action)
}

func (s *Server) applySpokenLinesOp(projectID string, scene *models.Scene, op *agents.SpokenLinesOp) ([]SpokenLine, error) {
	shots, _ := s.database.ListShots(scene.ID)
	cur := sceneSpokenLines(scene)
	defLang := sceneBrief(scene).Language
	if defLang == "" {
		defLang = s.routes().Setting("dialogue_language", "English")
	}
	mode := strings.ToLower(strings.TrimSpace(op.Mode))
	switch mode {
	case "replace":
		next := make([]SpokenLine, 0, len(op.Lines))
		for _, in := range op.Lines {
			vis := in.CharacterID != ""
			if in.Visible != nil {
				vis = *in.Visible
			}
			lang := strings.TrimSpace(in.Language)
			if lang == "" {
				lang = defLang
			}
			next = append(next, SpokenLine{
				ID:          in.ID,
				CharacterID: in.CharacterID,
				Language:    lang,
				Text:        in.Text,
				Visible:     vis,
				ShotID:      in.ShotID,
				StartHint:   in.StartHint,
			})
		}
		return s.validSpokenLines(projectID, next, shots, scene.Duration)
	case "add":
		next := append([]SpokenLine{}, cur...)
		for _, in := range op.Lines {
			vis := in.CharacterID != ""
			if in.Visible != nil {
				vis = *in.Visible
			}
			lang := strings.TrimSpace(in.Language)
			if lang == "" {
				lang = defLang
			}
			next = append(next, SpokenLine{
				ID:          in.ID,
				CharacterID: in.CharacterID,
				Language:    lang,
				Text:        in.Text,
				Visible:     vis,
				ShotID:      in.ShotID,
				StartHint:   in.StartHint,
			})
		}
		return s.validSpokenLines(projectID, next, shots, scene.Duration)
	case "update":
		next := append([]SpokenLine{}, cur...)
		byID := map[string]int{}
		for i, l := range next {
			byID[l.ID] = i
		}
		for _, in := range op.Lines {
			idx, ok := byID[in.ID]
			if !ok {
				// Also match 1-based line number if ID omitted/numeric
				if n, err := strconv.Atoi(in.ID); err == nil && n >= 1 && n <= len(next) {
					idx = n - 1
					ok = true
				}
			}
			if !ok {
				return nil, fmt.Errorf("spoken line %q not found", in.ID)
			}
			if in.Text != "" {
				next[idx].Text = in.Text
			}
			if in.CharacterID != "" || (in.Visible != nil && !*in.Visible) {
				next[idx].CharacterID = in.CharacterID
			}
			if in.Language != "" {
				next[idx].Language = in.Language
			}
			if in.Visible != nil {
				next[idx].Visible = *in.Visible
			}
			if in.ShotID != "" {
				next[idx].ShotID = in.ShotID
			}
			if in.StartHint != nil {
				next[idx].StartHint = in.StartHint
			}
		}
		return s.validSpokenLines(projectID, next, shots, scene.Duration)
	case "delete":
		drop := map[string]bool{}
		for _, id := range op.LineIDs {
			drop[id] = true
		}
		next := make([]SpokenLine, 0, len(cur))
		for _, l := range cur {
			if !drop[l.ID] {
				next = append(next, l)
			}
		}
		return s.validSpokenLines(projectID, next, shots, scene.Duration)
	case "reorder":
		byID := map[string]SpokenLine{}
		for _, l := range cur {
			byID[l.ID] = l
		}
		seen := map[string]bool{}
		next := make([]SpokenLine, 0, len(cur))
		for _, id := range op.LineIDs {
			if l, ok := byID[id]; ok && !seen[id] {
				seen[id] = true
				next = append(next, l)
			}
		}
		for _, l := range cur {
			if !seen[l.ID] {
				next = append(next, l)
			}
		}
		return s.validSpokenLines(projectID, next, shots, scene.Duration)
	default:
		return nil, fmt.Errorf("unsupported spoken_lines_op.mode %q", op.Mode)
	}
}

type opSteerPatch struct {
	PauseAfterStage *bool    `json:"pause_after_stage,omitempty"`
	SkipSceneIDs    []string `json:"skip_scene_ids,omitempty"`
	SkipSteps       []string `json:"skip_steps,omitempty"`
	Note            string   `json:"note,omitempty"`
}

type opSteerState struct {
	OpID            string   `json:"op_id"`
	PauseAfterStage bool     `json:"pause_after_stage"`
	SkipSceneIDs    []string `json:"skip_scene_ids,omitempty"`
	SkipSteps       []string `json:"skip_steps,omitempty"`
	Note            string   `json:"note,omitempty"`
	UpdatedAt       string   `json:"updated_at,omitempty"`
}

type opSteerSlot struct {
	mu    sync.Mutex
	state opSteerState
}

func (s *Server) steerSlot(opID string) *opSteerSlot {
	raw, _ := s.opSteers.LoadOrStore(opID, &opSteerSlot{state: opSteerState{OpID: opID}})
	return raw.(*opSteerSlot)
}

func (s *Server) loadOpSteer(opID string) opSteerState {
	raw, ok := s.opSteers.Load(opID)
	if !ok {
		return opSteerState{OpID: opID}
	}
	slot := raw.(*opSteerSlot)
	slot.mu.Lock()
	defer slot.mu.Unlock()
	cp := slot.state
	cp.SkipSceneIDs = append([]string{}, slot.state.SkipSceneIDs...)
	cp.SkipSteps = append([]string{}, slot.state.SkipSteps...)
	return cp
}

func (s *Server) consumePauseAfterStage(opID string) {
	raw, ok := s.opSteers.Load(opID)
	if !ok {
		return
	}
	slot := raw.(*opSteerSlot)
	slot.mu.Lock()
	slot.state.PauseAfterStage = false
	slot.mu.Unlock()
}

func (s *Server) clearOpSteer(opID string) {
	s.opSteers.Delete(opID)
}

func steerSkipsStep(st opSteerState, name string) bool {
	want := strings.ToLower(strings.TrimSpace(name))
	for _, s := range st.SkipSteps {
		if strings.ToLower(strings.TrimSpace(s)) == want {
			return true
		}
	}
	return false
}

func mergeUniqueStrings(base, extra []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(base)+len(extra))
	for _, list := range [][]string{base, extra} {
		for _, item := range list {
			item = strings.TrimSpace(item)
			if item != "" && !seen[item] {
				seen[item] = true
				out = append(out, item)
			}
		}
	}
	return out
}

func (s *Server) cancelOpByID(projectID, opID string, cancelRenderJobs bool) (*models.Op, error) {
	op, err := s.database.GetOp(opID)
	if err != nil {
		return nil, fmt.Errorf("operation not found")
	}
	if op.ProjectID != nil && *op.ProjectID != projectID {
		return nil, fmt.Errorf("operation belongs to another project")
	}
	if cancelRenderJobs {
		jobs, _ := s.database.ListRenderJobs(projectID)
		for _, j := range jobs {
			if j.Active() {
				s.cancelRenderJobBestEffort(j.ID)
			}
		}
	}
	if op.Status == models.StatusSucceeded || op.Status == models.StatusFailed || op.Status == models.StatusCanceled {
		return op, nil
	}
	if fn, ok := s.opCancels.Load(opID); ok {
		s.broker.Publish(map[string]any{
			"type":   "op_progress",
			"op_id":  opID,
			"kind":   op.Kind,
			"status": models.StatusRunning,
			"stage":  "Stopping…",
			"phase":  "stopping",
		})
		fn.(context.CancelFunc)()
	} else {
		op.Status = models.StatusCanceled
		msg := "Stopped by user."
		op.Error = &msg
		_ = s.database.UpdateOp(opID, op.Status, op.ResultJSON, &msg)
		s.broker.Publish(map[string]any{"type": "op_done", "op_id": opID, "kind": op.Kind, "status": op.Status, "error": msg, "project_id": projectID})
	}
	fresh, _ := s.database.GetOp(opID)
	if fresh != nil {
		return fresh, nil
	}
	return op, nil
}

func (s *Server) applyOpSteer(projectID, opID string, patch opSteerPatch) map[string]any {
	slot := s.steerSlot(opID)
	slot.mu.Lock()
	slot.state.OpID = opID
	if patch.PauseAfterStage != nil {
		slot.state.PauseAfterStage = *patch.PauseAfterStage
	}
	if len(patch.SkipSceneIDs) > 0 {
		slot.state.SkipSceneIDs = mergeUniqueStrings(slot.state.SkipSceneIDs, patch.SkipSceneIDs)
	}
	if len(patch.SkipSteps) > 0 {
		slot.state.SkipSteps = mergeUniqueStrings(slot.state.SkipSteps, patch.SkipSteps)
	}
	if strings.TrimSpace(patch.Note) != "" {
		slot.state.Note = strings.TrimSpace(patch.Note)
	}
	slot.state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	cp := slot.state
	cp.SkipSceneIDs = append([]string{}, slot.state.SkipSceneIDs...)
	cp.SkipSteps = append([]string{}, slot.state.SkipSteps...)
	slot.mu.Unlock()

	s.broker.Publish(map[string]any{
		"type":       "op_steered",
		"op_id":      opID,
		"project_id": projectID,
		"steer":      cp,
	})
	return map[string]any{
		"op_id":             cp.OpID,
		"pause_after_stage": cp.PauseAfterStage,
		"skip_scene_ids":    cp.SkipSceneIDs,
		"skip_steps":        cp.SkipSteps,
		"note":              cp.Note,
		"updated_at":        cp.UpdatedAt,
	}
}
