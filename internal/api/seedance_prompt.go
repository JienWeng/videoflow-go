package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"videoflow-go/internal/costs"
	"videoflow-go/internal/models"
	"videoflow-go/internal/seedance"
	"videoflow-go/internal/speech"
)

// finalPromptKey holds the prompt the video service receives for a planned scene clip.
// It is written once from the scene's own records, in the form the Seedance guides ask
// for, and replaces the text earlier stages accumulate.
const finalPromptKey = "final_prompt"

// writeVideoPrompt asks the prompt-writing AI for one clip's prompt. Tests replace it.
var writeVideoPrompt = func(s *Server, ctx context.Context, system, facts string) (string, error) {
	var out struct {
		Prompt string `json:"prompt"`
	}
	err := s.agentJSON(ctx, "prompt_agent", system, facts, nil, &out)
	return out.Prompt, err
}

// writtenPrompt is the AI writer's prompt for a clip: it reads the playbook sections the
// clip needs and directs the shots, and its result is kept only when it leaves the
// scene's facts intact. The same clip is written once and remembered. With write off,
// only a remembered prompt is returned.
func (s *Server) writtenPrompt(ctx context.Context, clip seedance.Clip, write bool) (string, bool) {
	system, facts := seedance.Brief(clip)
	sum := sha256.Sum256([]byte(system + "\x00" + facts))
	key := "scene_prompt:" + hex.EncodeToString(sum[:])
	var saved string
	if raw, err := s.database.GetAppSetting(key); err == nil && json.Unmarshal([]byte(raw), &saved) == nil && seedance.Check(clip, saved) == nil {
		return saved, true
	}
	if !write {
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	prompt, err := writeVideoPrompt(s, ctx, system, facts)
	if err == nil {
		err = seedance.Check(clip, prompt)
	}
	if err != nil && strings.TrimSpace(prompt) != "" {
		// One chance to repair: the writer is told exactly what was refused.
		refused := err.Error()
		if prompt, err = writeVideoPrompt(s, ctx, system, facts+"\n\nYour previous prompt was refused: "+refused+". Fix exactly that, keep everything else, and return the whole prompt again.\nPrevious prompt:\n"+prompt); err == nil {
			err = seedance.Check(clip, prompt)
		}
	}
	if err != nil {
		slog.Warn("video prompt writer fell back to the plain draft", "reason", err.Error())
		return "", false
	}
	prompt = strings.TrimSpace(prompt)
	raw, _ := json.Marshal(prompt)
	_ = s.database.SetAppSetting(key, string(raw))
	return prompt, true
}

// writeScenePrompt puts the prompt of a planned scene clip into its request: written by
// the AI prompt writer from the playbook when write is on (or already remembered), else
// the plain draft. Requests that are not a planned part of a scene keep their own prompt.
func (s *Server) writeScenePrompt(ctx context.Context, job *models.RenderJob, write bool) {
	unit := renderRequestUnit(job.RequestJSON)
	if job.SceneID == nil || len(unit.ShotIDs) == 0 {
		return
	}
	scene, err := s.database.GetScene(*job.SceneID)
	if err != nil {
		return
	}
	var payload map[string]any
	if json.Unmarshal(job.RequestJSON, &payload) != nil {
		return
	}
	brief, settings := sceneBrief(scene), sceneProduction(scene)
	provider, model := job.Provider, job.Model
	if provider == "" {
		provider, model = s.routes().MediaSelection("video")
	}
	family := costs.FamilyOf(provider, model)
	if family == "" {
		family = strings.ToLower(strings.TrimSpace(model))
	}
	style := s.sceneVisualStyle(scene)
	if style == defaultStyleGuide(*scene.ProjectID).StylePrompt {
		style = "" // no look was chosen; the placeholder is advice for a writer, not a look
	}
	allowBrand := brief.AllowBrandText
	if settings.AllowBrandText != nil {
		allowBrand = *settings.AllowBrandText
	}
	clip := seedance.Clip{
		Family: family, Style: style, Summary: scene.Summary, Tone: brief.Tone,
		Narration: brief.ConversationMode == "narration", Language: brief.Language, Audio: seedance.Silent,
		AllowBrandText: allowBrand, PromptLanguage: settings.PromptLanguage,
	}
	if policy, _ := payload["voice_policy"].(map[string]any); policy["mode"] == "native" {
		clip.Audio = seedance.Native
	}
	clip.References = clipReferences(payload)
	if chained, _ := payload["chain_from_scene"].(string); chained != "" && (payload["chained_from_output"] != nil || payload["chain_from_output"] != nil) {
		clip.ChainedFrom = chained
	}
	if payload["director_end_frame"] != nil || payload["end_frame_asset_id"] != nil {
		if endLabel, _ := payload["end_frame_label"].(string); strings.TrimSpace(endLabel) != "" {
			clip.EndFrame = strings.TrimSpace(endLabel)
		} else {
			clip.EndFrame = "target closing image"
		}
	}
	if fix, _ := payload["visual_correction"].(string); strings.TrimSpace(fix) != "" {
		clip.VisualCorrection = strings.TrimSpace(fix)
	}
	clip.Voices = textValues(payload["reference_voices"])
	if track, _ := payload["voice_track"].(string); track != "" && len(textValues(payload["audio_urls"])) == 1 {
		clip.Voices, clip.VoiceTrack = nil, true
	}
	if clip.Music, _ = payload["music_prompt"].(string); clip.Music == "" {
		clip.Music = settings.MusicPrompt
	}
	// A story made in several clips has one music bed in the edit (sound_plan.go): its
	// clips make voices and the scene's ambience, and no music of their own.
	sound := s.sceneSound(ctx, scene)
	clip.Ambience = sound.ambienceFor(scene.ID)
	if !sound.musicInClip() {
		clip.Music, clip.MusicInEdit = "", sound.Music.Mode == musicBed
	}

	names := map[string]string{}
	ids := models.IDList(scene.CharacterIDsJSON)
	for _, id := range append(ids, brief.CharacterIDs...) {
		character, e := s.database.GetCharacter(id)
		if e != nil || character == nil || names[id] != "" {
			continue
		}
		names[id] = character.Name
		voice := []string{}
		_ = json.Unmarshal(character.VoiceRulesJSON, &voice) // unreadable voice rules are left out of the prompt
		clip.Cast = append(clip.Cast, seedance.Character{Name: character.Name, Look: character.Appearance, Voice: strings.Join(voice, ", "), Manner: character.Personality})
	}
	// Places and props connected to the scene or to one of this clip's shots.
	connected := append([]string{}, s.sceneBoundAssets(scene)...)
	for _, id := range unit.ShotIDs {
		if shot, e := s.database.GetShot(id); e == nil {
			used := models.IDList(shot.AssetIDsJSON)
			connected = append(connected, used...)
		}
	}
	seen := map[string]bool{}
	for _, id := range connected {
		asset, e := s.database.GetAsset(id)
		if e != nil || seen[id] || asset.Type == "storyboard" || asset.Type == "character_reference" || asset.Type == "output_video" {
			continue
		}
		seen[id] = true
		clip.Things = append(clip.Things, seedance.Thing{Kind: asset.Type, Name: asset.Name, Look: asset.Description})
	}

	text := func(v *string) string {
		if v == nil {
			return ""
		}
		return *v
	}
	place := map[string]int{}      // shot id → its number in this clip
	offset := map[string]float64{} // shot id → when it starts in this clip
	for _, id := range unit.ShotIDs {
		if shot, e := s.database.GetShot(id); e == nil {
			offset[id] = 0
			for _, sh := range clip.Shots {
				offset[id] += float64(sh.Seconds)
			}
			clip.Shots = append(clip.Shots, seedance.Shot{Seconds: shot.Duration, Framing: text(shot.Camera), Move: text(shot.Movement), Action: shot.Prompt})
			place[id] = len(clip.Shots)
		}
	}
	clipSeconds := unit.Length
	if clipSeconds <= 0 {
		clipSeconds = unit.Duration
	}
	if clipSeconds <= 0 {
		for _, sh := range clip.Shots {
			clipSeconds += sh.Seconds
		}
	}
	clip.TailBuffer = speech.TailBuffer(float64(clipSeconds))
	spoken := sceneSpokenLines(scene)
	sceneShots, _ := s.database.ListShots(scene.ID) // unreadable shots leave every line unplaced
	inScene := map[string]bool{}
	for _, sh := range sceneShots {
		inScene[sh.ID] = true
	}
	if strings.HasPrefix(clip.Family, "gemini-omni") && clip.Audio == seedance.Native {
		// Gemini Omni is told, per shot, who says what and when: every line has its shot
		// (its own, the clip chosen for it, or the one on screen when it would start)
		// and a start time from the speech budget.
		var units []renderUnit
		if unit.Length > 0 {
			units = []renderUnit{unit}
		}
		plan := planSpeech(scene, spoken, sceneShots, units, names, s.speechCalibration())
		for _, sh := range plan.Shots {
			if place[sh.ShotID] == 0 {
				continue
			}
			for _, line := range sh.Lines {
				speaker := names[line.CharacterID]
				at := offset[sh.ShotID] + line.Start
				clip.Lines = append(clip.Lines, seedance.Line{Speaker: speaker, Text: line.Text, Language: line.Language, Shot: place[sh.ShotID], At: at, Until: offset[sh.ShotID] + line.End})
			}
		}
		clip.Lines = pullOmniLinesBeforeTail(clip.Lines, float64(clipSeconds), clip.TailBuffer, clip.Shots)
		spoken = nil
	}
	for _, line := range spoken {
		// A line pinned to a shot is spoken only in the clip that has that shot; a pin to
		// a shot the scene no longer has pins it nowhere.
		target := settings.DialogueShots[line.ID]
		if !inScene[target] {
			target = ""
		}
		if target != "" && place[target] == 0 {
			continue
		}
		// Script writers sometimes save a code ("en"); expand codes cleanly while preserving bilingual choices.
		language := strings.TrimSpace(line.Language)
		if language == "" {
			language = brief.Language
		} else {
			language = languageLabel(language)
		}
		clip.Lines = append(clip.Lines, seedance.Line{Speaker: names[line.CharacterID], Text: line.Text, Language: language, Shot: place[target]})
	}
	var finalPrompt, writer string
	if (settings.LockPrompt || strings.EqualFold(strings.TrimSpace(settings.PromptLanguage), "verbatim")) && strings.TrimSpace(settings.CustomPrompt) != "" {
		finalPrompt = strings.TrimSpace(settings.CustomPrompt)
		writer = "locked"
	} else {
		finalPrompt, writer = seedance.Compose(clip), "template"
		payload["prompt_playbook"] = seedance.Sections(clip)
		if written, ok := s.writtenPrompt(ctx, clip, write); ok {
			finalPrompt, writer = written, "ai"
		}
		if negatives := s.routes().StringListSetting("render_negatives", nil); len(negatives) > 0 {
			avoidLine := "Avoid: " + strings.Join(negatives, ", ")
			if !strings.Contains(finalPrompt, avoidLine) {
				finalPrompt += "\n" + avoidLine
			}
		}
	}
	payload[finalPromptKey], payload["prompt_writer"] = finalPrompt, writer
	job.RequestJSON = voiceJSON(payload)
}

func (s *Server) handleScenePromptPreview(w http.ResponseWriter, r *http.Request) {
	scene, ok := s.productionScene(w, r)
	if !ok {
		return
	}
	plan, err := s.sceneProductionPlan(r.Context(), scene)
	if err != nil {
		writeJSON(w, 422, map[string]any{"error": err.Error(), "scene_id": scene.ID})
		return
	}
	type previewClip struct {
		UnitIndex  int                `json:"unit_index"`
		ShotIDs    []string           `json:"shot_ids"`
		Duration   int                `json:"duration"`
		Prompt     string             `json:"prompt"`
		Writer     string             `json:"writer"`
		References []referencePicture `json:"references,omitempty"`
	}
	clips := make([]previewClip, 0, len(plan.Units))
	var modelRefCap int
	if plan.VideoInput == inputReferences {
		if _, model, e := s.productionVideoModelFor(r.Context(), plan.Settings); e == nil && model != nil {
			modelRefCap = model.ReferenceImages
		}
	}
	for _, unit := range plan.Units {
		job := sceneRenderJob(*scene.ProjectID, scene)
		job.Provider, job.Model = plan.Provider, plan.Model
		request := map[string]any{
			"render_unit":  unit,
			"music_prompt": plan.Settings.MusicPrompt,
			"voice_policy": map[string]any{"mode": plan.Settings.AudioMode},
			"video_input":  plan.VideoInput,
		}
		if track := planVoiceTrack(plan, unit.Index); track != "" {
			request["voice_track"] = track
			request["audio_urls"] = []string{track}
		}
		job.RequestJSON = voiceJSON(request)
		if plan.VideoInput == inputReferences && modelRefCap > 0 {
			_ = s.attachReferencePictures(job, request, modelRefCap)
			job.RequestJSON = voiceJSON(request)
		}
		s.writeScenePrompt(r.Context(), job, false)
		var written struct {
			Prompt   string             `json:"final_prompt"`
			By       string             `json:"prompt_writer"`
			Pictures []referencePicture `json:"reference_pictures"`
		}
		_ = json.Unmarshal(job.RequestJSON, &written)
		clips = append(clips, previewClip{
			UnitIndex:  unit.Index,
			ShotIDs:    unit.ShotIDs,
			Duration:   unit.Duration,
			Prompt:     written.Prompt,
			Writer:     written.By,
			References: written.Pictures,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"scene_id":    scene.ID,
		"provider":    plan.Provider,
		"model":       plan.Model,
		"resolution":  plan.Resolution,
		"video_input": plan.VideoInput,
		"clips":       clips,
	})
}

// textValues reads a list of strings from a saved request.
func textValues(v any) []string {
	out := []string{}
	list, _ := v.([]any)
	for _, item := range list {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

// pullOmniLinesBeforeTail shifts trailing Gemini Omni line cues into earlier slack
// whenever the last spoken line would otherwise finish inside the clip's tail buffer,
// updating Shot if a line is pulled across a shot boundary.
func pullOmniLinesBeforeTail(lines []seedance.Line, clipSeconds, tailBuffer float64, shots []seedance.Shot) []seedance.Line {
	n := len(lines)
	if n == 0 || clipSeconds < 3 || tailBuffer <= 0 {
		return lines
	}
	limit := clipSeconds - tailBuffer
	if lines[n-1].Until <= limit {
		return lines
	}
	out := append([]seedance.Line{}, lines...)
	const minGap = 0.25
	targetEnd := limit
	for i := n - 1; i >= 0; i-- {
		if out[i].Until > targetEnd {
			dur := max(0, out[i].Until-out[i].At)
			out[i].Until = targetEnd
			out[i].At = targetEnd - dur
		}
		targetEnd = out[i].At - minGap
	}
	if out[0].At < 0 {
		shift := -out[0].At
		out[0].At = 0
		out[0].Until += shift
	}
	for i := 1; i < n; i++ {
		minAt := out[i-1].Until + minGap
		if out[i].At < minAt {
			dur := max(0, out[i].Until-out[i].At)
			out[i].At = minAt
			out[i].Until = minAt + dur
		}
	}
	if len(shots) > 0 {
		for i := range out {
			out[i].Shot = shotIndexAt(shots, out[i].At)
		}
	}
	return out
}

func shotIndexAt(shots []seedance.Shot, at float64) int {
	elapsed := 0.0
	for idx, sh := range shots {
		elapsed += float64(sh.Seconds)
		if at < elapsed-1e-9 {
			return idx + 1
		}
	}
	return len(shots)
}
