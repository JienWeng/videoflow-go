package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/go-chi/chi/v5"
	"net/http"
	"sort"
	"strings"
	"time"
	"videoflow-go/internal/models"
	"videoflow-go/internal/providers"
	"videoflow-go/internal/speech"
)

type productionSettings struct {
	DialogueShots map[string]string `json:"dialogue_shots,omitempty"`
	AudioMode     string            `json:"audio_mode"`
	Strategy      string            `json:"strategy"`
	MusicPrompt   string            `json:"music_prompt"`
	// VideoInput is "references", "first_frame", or empty (photo-first default unless voice_first or prior references).
	VideoInput string `json:"video_input,omitempty"`
	// Transition controls how the scene opens relative to the previous scene: "" ("auto"),
	// "last_frame" (previous clip's final frame), or "storyboard" (hard cut / own photo).
	Transition string `json:"transition,omitempty"`
	// EndTransition controls whether this scene aims at a closing target frame: "" ("open"),
	// "next_storyboard" (next scene's opening image), or "asset" (custom EndFrameAssetID).
	EndTransition   string `json:"end_transition,omitempty"`
	EndFrameAssetID string `json:"end_frame_asset_id,omitempty"`
}
type renderUnit struct {
	Count    int      `json:"count"`
	Index    int      `json:"index"`
	ShotIDs  []string `json:"shot_ids"`
	Start    int      `json:"start"`
	Length   int      `json:"length"`
	Duration int      `json:"duration"`
	Prompt   string   `json:"prompt"`
	Key      string   `json:"key"`
	JobID    string   `json:"job_id,omitempty"`
	Status   string   `json:"status,omitempty"`
}
type productionLine struct {
	ID      string `json:"id"`
	Text    string `json:"text"`
	Speaker string `json:"speaker"`
	ShotID  string `json:"shot_id"`
	// FromScript is set when the shot was chosen in the spoken script, not in these options.
	FromScript bool `json:"from_script,omitempty"`
}
type productionPlan struct {
	Resolution         string             `json:"resolution"`
	Lines              []productionLine   `json:"lines"`
	ID                 string             `json:"id"`
	SceneID            string             `json:"scene_id"`
	UpdatedAt          time.Time          `json:"updated_at"`
	Settings           productionSettings `json:"settings"`
	Provider           string             `json:"provider"`
	Model              string             `json:"model"`
	AudioSupported     bool               `json:"audio_supported"`
	Units              []renderUnit       `json:"units"`
	Calls              int                `json:"calls"`
	Reused             int                `json:"reused"`
	GeneratedSeconds   int                `json:"generated_seconds"`
	NewSeconds         int                `json:"new_seconds"`
	EditedSeconds      int                `json:"edited_seconds"`
	StoryboardReady    bool               `json:"storyboard_ready"`
	StoryboardRequired bool               `json:"storyboard_required,omitempty"`
	StoryboardMessage  string             `json:"storyboard_message,omitempty"`
	ActiveStoryboardID string             `json:"active_storyboard_id,omitempty"`
	ReferencesReady    bool               `json:"references_ready"`
	Blocked            string             `json:"blocked,omitempty"`
	BlockedReason      string             `json:"blocked_reason,omitempty"`
	// VideoInput is how the clips get their pictures: "references" or "first_frame".
	VideoInput        string `json:"video_input"`
	ChainFromOutput   string `json:"chain_from_output,omitempty"`
	ChainFromScene    string `json:"chain_from_scene,omitempty"`
	ChainPending      bool   `json:"chain_pending,omitempty"`
	EndFrameSupported bool   `json:"end_frame_supported,omitempty"`
	EndFrameAssetID   string `json:"end_frame_asset_id,omitempty"`
	EndFrameURL       string `json:"end_frame_url,omitempty"`
	EndFrameLabel     string `json:"end_frame_label,omitempty"`
	VoiceSampleNotice string `json:"voice_sample_notice,omitempty"`
	// Pictures are what reference mode sends, scene-wide; each clip sends those it shows.
	Pictures []referencePicture `json:"pictures,omitempty"`
	// Speech is whether the scene's spoken lines can be said in each clip, checked before
	// any video is paid for (speech_budget.go); nil for a scene with no spoken lines.
	Speech *sceneSpeech `json:"speech,omitempty"`
	// SoundMode is "voice_first" when the clips are made to dialogue tracks made first
	// (voice_first.go); VoiceTracks are those tracks, one per clip.
	SoundMode   string       `json:"sound_mode,omitempty"`
	VoiceTracks []voiceTrack `json:"voice_tracks,omitempty"`
	// voiceFirstBlock is what stops a voice-first plan, applied after the clip states.
	voiceFirstBlock string
	// unchainedID holds the unchained plan hash when chaining from previous scene's output
	// became available after the caller's plan preview, preventing a race 409.
	unchainedID string
}

// uncertainRenderBlock is what a scene shows while an earlier request has no answer.
const uncertainRenderBlock = "An earlier video request for this scene has no answer yet. Choose Check again to ask the video service, or Stop waiting to make the scene again."

func sceneProduction(scene *models.Scene) productionSettings {
	var d struct {
		Production productionSettings `json:"production"`
	}
	_ = json.Unmarshal(scene.SceneJSON, &d) // unreadable scene metadata uses the default settings
	if d.Production.Strategy == "" {
		d.Production.Strategy = "auto"
	}
	d.Production.AudioMode = currentAudioMode(d.Production.AudioMode)
	// A line saved with its own shot is spoken in that shot. The older clip choice in the
	// video options (dialogue_shots) still places the lines that have none.
	for _, line := range sceneSpokenLines(scene) {
		if line.ShotID != "" && line.ID != "" {
			if d.Production.DialogueShots == nil {
				d.Production.DialogueShots = map[string]string{}
			}
			d.Production.DialogueShots[line.ID] = line.ShotID
		}
	}
	return d.Production
}

// currentAudioMode reads "saved" (voices added after the clip, no longer offered)
// as "silent": such a clip was always made without sound.
func currentAudioMode(mode string) string {
	if mode == "saved" {
		return "silent"
	}
	return mode
}
func validateProduction(p productionSettings) error {
	if p.AudioMode != "" && p.AudioMode != "native" && p.AudioMode != "silent" {
		return fmt.Errorf("choose native or silent audio")
	}
	if p.Strategy != "auto" && p.Strategy != "shots" {
		return fmt.Errorf("choose automatic grouping or separate shots")
	}
	if len(p.MusicPrompt) > 1500 {
		return fmt.Errorf("music direction must be at most 1500 characters")
	}
	if p.VideoInput != "" && p.VideoInput != inputReferences && p.VideoInput != inputFirstFrame {
		return fmt.Errorf("choose references or first frame for the scene's pictures")
	}
	if p.Transition != "" && p.Transition != "auto" && p.Transition != "last_frame" && p.Transition != "storyboard" {
		return fmt.Errorf("choose automatic, last frame or storyboard for the scene transition")
	}
	if p.EndTransition != "" && p.EndTransition != "open" && p.EndTransition != "next_storyboard" && p.EndTransition != "asset" {
		return fmt.Errorf("choose open, next scene or custom image for the ending frame")
	}
	if p.EndTransition == "asset" && strings.TrimSpace(p.EndFrameAssetID) == "" {
		return fmt.Errorf("choose or upload an ending image first")
	}
	if p.AudioMode != "native" && strings.TrimSpace(p.MusicPrompt) != "" {
		return fmt.Errorf("native music direction requires native audio; add a separate soundtrack in the editor for a silent scene")
	}
	return nil
}
func hasFrameType(frames []string, want string) bool {
	for _, f := range frames {
		if f == want {
			return true
		}
	}
	return false
}
func (s *Server) productionVideoModel(ctx context.Context) (string, *providers.Model, error) {
	if s.routes().Setting("video_routing", "manual") == "cheapest" {
		s.refreshVideoPrices(ctx, false)
	}
	provider, model := s.routes().MediaSelection("video")
	// A story being created keeps the video service it started with.
	if routes, ok := ctx.Value(mediaRoutesKey{}).(map[string]mediaRoute); ok && routes["video"].Provider != "" {
		provider, model = routes["video"].Provider, routes["video"].Model
	}
	// These are the same documented capabilities used by the existing adapter.
	if (provider == "fal" && (model == providers.FalVideoModel || model == "bytedance/seedance-2.0/fast/text-to-video")) || (provider == "byteplus" && model == providers.BytePlusVideoModel) {
		m := &providers.Model{ID: model, GenerateAudio: true, Resolutions: []string{"480p", "720p"}}
		if model != "bytedance/seedance-2.0/fast/text-to-video" {
			m.FrameImages = []string{"first_frame", "last_frame"}
		}
		for i := 4; i <= 15; i++ {
			m.Durations = append(m.Durations, i)
		}
		return provider, m, nil
	}
	client, _, err := s.routes().Media(provider, model, "")
	if err != nil {
		return provider, nil, err
	}
	m, err := client.Model(ctx, model, "video")
	return provider, m, err
}
func groupRenderUnits(shots []models.Shot, total int, strategy string, durations []int) ([]renderUnit, error) {
	if len(shots) == 0 {
		return nil, fmt.Errorf("plan or add shots before rendering")
	}
	max := 0
	for _, d := range durations {
		if d > max {
			max = d
		}
	}
	if max == 0 {
		return nil, fmt.Errorf("selected model has no verified clip durations")
	}
	sum := 0
	for _, shot := range shots {
		if shot.Duration <= 0 || shot.Duration > max {
			return nil, fmt.Errorf("shot %d duration must be between 1 and %d seconds; replan or split this shot before rendering", shot.ShotOrder, max)
		}
		sum += shot.Duration
	}
	if sum != total {
		return nil, fmt.Errorf("shot timings total %ds but scene is %ds; adjust shot timings before rendering", sum, total)
	}
	// Minimize paid calls first, then billed seconds. A greedy full first clip can
	// leave a one-second tail that still costs a four-second minimum generation.
	type choice struct{ calls, seconds, end, duration int }
	best := make([]choice, len(shots)+1)
	for i := len(shots) - 1; i >= 0; i-- {
		best[i].calls = len(shots) + 1
		length := 0
		for j := i; j < len(shots); j++ {
			if strategy == "shots" && j > i {
				break
			}
			length += shots[j].Duration
			if length > max {
				break
			}
			duration := 0
			for _, d := range durations {
				if d >= length && (duration == 0 || d < duration) {
					duration = d
				}
			}
			if duration == 0 {
				continue
			}
			calls, seconds := 1+best[j+1].calls, duration+best[j+1].seconds
			if calls < best[i].calls || (calls == best[i].calls && seconds <= best[i].seconds) {
				best[i] = choice{calls, seconds, j + 1, duration}
			}
		}
	}
	units := []renderUnit{}
	start := 0
	for i := 0; i < len(shots); {
		selected := best[i]
		if selected.end <= i {
			return nil, fmt.Errorf("clip duration cannot be supported")
		}
		unit := renderUnit{Index: len(units), Start: start, Duration: selected.duration, ShotIDs: []string{}}
		for _, shot := range shots[i:selected.end] {
			unit.ShotIDs = append(unit.ShotIDs, shot.ID)
			unit.Prompt += fmt.Sprintf("\n%ds–%ds, shot %d: %s", unit.Length, unit.Length+shot.Duration, shot.ShotOrder, shot.Prompt)
			if shot.Camera != nil {
				unit.Prompt += " Camera: " + *shot.Camera
			}
			if shot.Movement != nil {
				unit.Prompt += " Movement: " + *shot.Movement
			}
			unit.Length += shot.Duration
		}
		units = append(units, unit)
		start += unit.Length
		i = selected.end
	}

	for i := range units {
		units[i].Count = len(units)
	}
	return units, nil
}
func (s *Server) sceneProductionPlan(ctx context.Context, scene *models.Scene) (productionPlan, error) {
	p := productionPlan{SceneID: scene.ID, UpdatedAt: scene.UpdatedAt, Settings: sceneProduction(scene), EditedSeconds: scene.Duration}
	provider, model, err := s.productionVideoModel(ctx)
	if err != nil {
		return p, err
	}
	p.Provider, p.Model, p.AudioSupported = provider, model.ID, model.GenerateAudio
	p.EndFrameSupported = hasFrameType(model.FrameImages, "last_frame")
	p.Resolution = sceneBrief(scene).Resolution
	if p.Resolution == "" {
		p.Resolution = "auto"
	}
	if p.Resolution != "auto" {
		supported := false
		for _, r := range model.Resolutions {
			supported = supported || r == p.Resolution
		}
		if !supported {
			return p, fmt.Errorf("selected model does not support the requested %s size; choose a compatible model or model-default resolution", p.Resolution)
		}
	}

	if p.Settings.AudioMode == "" {
		p.Settings.AudioMode = "silent"
		if model.GenerateAudio {
			p.Settings.AudioMode = "native"
		}
		if sceneBrief(scene).ConversationMode == "silent" {
			p.Settings.AudioMode = "silent"
		}
	}
	if p.Settings.AudioMode == "native" && p.Settings.MusicPrompt == "" {
		// The music chosen with the story applies until a scene sets its own.
		p.Settings.MusicPrompt = sceneBrief(scene).Music
	}
	if err = validateProduction(p.Settings); err != nil {
		return p, err
	}
	if p.Settings.AudioMode == "native" && !model.GenerateAudio {
		return p, fmt.Errorf("selected model does not support native audio; choose silent")
	}
	shots, err := s.database.ListShots(scene.ID)
	if err != nil {
		return p, err
	}
	var endFrameBlocked string
	if p.Settings.VideoInput != inputReferences && (p.Settings.EndTransition == "next_storyboard" || p.Settings.EndTransition == "asset") {
		p.EndFrameAssetID, p.EndFrameURL, p.EndFrameLabel, endFrameBlocked = s.resolveEndFrame(scene, p.Settings, p.EndFrameSupported)
	}
	durations := model.Durations
	if p.EndFrameAssetID != "" && provider == "gemini" {
		capped := make([]int, 0, len(durations))
		for _, d := range durations {
			if d <= 10 {
				capped = append(capped, d)
			}
		}
		if len(capped) > 0 {
			durations = capped
		}
	}
	p.Units, err = groupRenderUnits(shots, scene.Duration, p.Settings.Strategy, durations)
	if err != nil {
		return p, err
	}
	s.applyVoiceFirst(ctx, scene, &p, model.ReferenceAudios, model.Durations)
	refs, err := s.sceneReferenceState(ctx, scene)
	if err != nil {
		return p, err
	}
	p.StoryboardReady = refs["storyboard_ready"] == true
	p.ReferencesReady = refs["references_ready"] == true
	p.ActiveStoryboardID, _ = refs["active_storyboard_id"].(string)
	// The plan's identity holds what the clips are made from: the resolved picture mode is
	// added below, never the owner's choice itself, so choosing first frame keeps clips.
	idSettings := p.Settings
	idSettings.VideoInput = ""
	idSettings.Transition = ""
	idSettings.EndTransition = ""
	idSettings.EndFrameAssetID = ""
	baseIdentity := map[string]any{"scene_id": scene.ID, "project": scene.ProjectID, "scene_revision": refs["scene_input_revision"], "identity_revision": refs["context_revision"], "settings": idSettings, "resolution": p.Resolution, "provider": provider, "model": model.ID, "units": p.Units}
	if p.Resolution == "auto" {
		delete(baseIdentity, "resolution")
	} // Preserve existing default-resolution plan IDs.
	if p.SoundMode == soundVoiceFirst {
		tracks := []string{}
		for _, t := range p.VoiceTracks {
			tracks = append(tracks, t.AssetID)
		}
		baseIdentity["sound_mode"], baseIdentity["voice_tracks"] = p.SoundMode, tracks
	}
	hashPlanID := func(m map[string]any) string {
		hash := sha256.Sum256(voiceJSON(m))
		return hex.EncodeToString(hash[:])
	}
	legacyID := hashPlanID(baseIdentity)
	p.ID = legacyID
	jobs, err := s.database.ListRenderJobs(*scene.ProjectID)
	if err != nil {
		return p, err
	}
	if p.ActiveStoryboardID != "" {
		boardIdentity := map[string]any{}
		for k, v := range baseIdentity {
			boardIdentity[k] = v
		}
		boardIdentity["active_storyboard_id"] = p.ActiveStoryboardID
		boardID := hashPlanID(boardIdentity)
		keepLegacy := false
		for _, job := range jobs {
			if job.SceneID != nil && *job.SceneID == scene.ID && job.Status == models.StatusSucceeded {
				key := renderRequestUnit(job.RequestJSON).Key
				if strings.HasPrefix(key, legacyID+":") {
					var payload struct {
						Keyframe string `json:"director_keyframe"`
					}
					if json.Unmarshal(job.RequestJSON, &payload) == nil && payload.Keyframe == p.ActiveStoryboardID {
						keepLegacy = true
						break
					}
				}
			}
		}
		if !keepLegacy {
			p.ID = boardID
		}
	}
	p.VideoInput = inputFirstFrame
	{
		if pictures := s.referenceModePictures(scene, p.Settings, model); len(pictures) > 0 {
			idWithRefs := map[string]any{}
			for k, v := range baseIdentity {
				idWithRefs[k] = v
			}
			idWithRefs["video_input"] = inputReferences
			refID := hashPlanID(idWithRefs)

			madeFromFrames, madeFromRefs := false, false
			for _, job := range jobs {
				if job.SceneID != nil && *job.SceneID == scene.ID && job.Status == models.StatusSucceeded {
					key := renderRequestUnit(job.RequestJSON).Key
					madeFromFrames = madeFromFrames || strings.HasPrefix(key, p.ID+":")
					madeFromRefs = madeFromRefs || strings.HasPrefix(key, refID+":")
				}
			}
			// Photo-first default saves video cost and lets users inspect scene photos first.
			// Use reference mode only when requested, in voice_first mode, or when keeping
			// existing completed reference-mode renders.
			useRefs := p.Settings.VideoInput == inputReferences ||
				(p.Settings.VideoInput == "" && p.SoundMode == soundVoiceFirst) ||
				(p.Settings.VideoInput == "" && madeFromRefs && !madeFromFrames)
			if useRefs {
				p.VideoInput, p.Pictures, p.ID = inputReferences, pictures, refID
			}
		}
	}
	if p.VideoInput == inputFirstFrame {
		if p.EndFrameAssetID != "" {
			endIdentity := map[string]any{}
			for k, v := range baseIdentity {
				endIdentity[k] = v
			}
			if p.ActiveStoryboardID != "" && p.ID != legacyID {
				endIdentity["active_storyboard_id"] = p.ActiveStoryboardID
			}
			endIdentity["end_frame_asset_id"] = p.EndFrameAssetID
			p.ID = hashPlanID(endIdentity)
		}
		if prev := s.previousStoryScene(scene); s.shouldChainFromPrevious(prev, scene) {
			p.ChainFromScene = prev.Title
			if out := s.previousSceneTailOutput(prev, jobs); out != nil {
				idChained := map[string]any{}
				for k, v := range baseIdentity {
					idChained[k] = v
				}
				if p.EndFrameAssetID != "" {
					idChained["end_frame_asset_id"] = p.EndFrameAssetID
				}
				idChained["chain_from_output"] = out.ID
				chainedID := hashPlanID(idChained)
				madeUnchained := false
				for _, job := range jobs {
					if job.SceneID != nil && *job.SceneID == scene.ID && job.Status == models.StatusSucceeded &&
						strings.HasPrefix(renderRequestUnit(job.RequestJSON).Key, p.ID+":") {
						madeUnchained = true
						break
					}
				}
				if !madeUnchained || p.Settings.Transition == "last_frame" {
					p.unchainedID = p.ID
					p.ChainFromOutput = out.ID
					p.ID = chainedID
				}
			} else {
				p.ChainPending = true
			}
		}
	}
	if p.Settings.VideoInput == inputReferences && p.VideoInput != inputReferences {
		return p, fmt.Errorf("the chosen video model cannot take reference pictures, or no pictures are connected to this scene; choose first frame instead")
	}
	for i := range p.Units {
		u := &p.Units[i]
		u.Key = fmt.Sprintf("%s:%d", p.ID, i)
		p.GeneratedSeconds += u.Duration
		for _, job := range jobs {
			if job.SceneID == nil || *job.SceneID != scene.ID {
				continue
			}
			r := renderRequestRef(job.RequestJSON)
			active := job.Active()
			if r.Unit.Key == u.Key && (active || job.Status == models.StatusSucceeded) && u.JobID == "" {
				u.JobID, u.Status = job.ID, job.Status
			}
			if active && (r.Unit.Key == "" || !strings.HasPrefix(r.Unit.Key, p.ID+":")) {
				p.Blocked = "Another or unresolved render is active for this scene. Check Videos before starting a different plan."
			}
			if active && job.Status == models.StatusReconciliationRequired {
				p.Blocked = uncertainRenderBlock
			}
		}
		if u.JobID != "" {
			p.Reused++
		} else {
			p.Calls++
			p.NewSeconds += u.Duration
		}
	}
	// A service that refused the key, or said the account is empty, cannot make this video.
	// Say so before anything is sent.
	if check := s.keyCheckView(provider); p.Blocked == "" && check != nil && (check.State == providers.KeyNoCredit || check.State == providers.KeyRejected) {
		p.Blocked = videoServiceLabel(provider) + " cannot make videos right now. " + check.Message
		p.BlockedReason = string(check.State)
		if check.State == providers.KeyNoCredit {
			p.Blocked = check.Message
		}
	}
	// A multi-clip native render needs explicit dialogue allocation, not repeated lines in every clip.
	spoken := sceneSpokenLines(scene)
	for i, line := range spoken {
		if strings.TrimSpace(line.Text) == "" {
			continue
		}
		id := line.ID
		if id == "" {
			id = fmt.Sprintf("line-%d", i)
		}
		assigned := p.Settings.DialogueShots[id]
		valid := false
		for _, u := range p.Units {
			for _, shot := range u.ShotIDs {
				if shot == assigned {
					valid = true
				}
			}
		}
		p.Lines = append(p.Lines, productionLine{ID: id, Text: line.Text, Speaker: line.CharacterID, ShotID: assigned, FromScript: line.ShotID != "" && line.ShotID == assigned})
		if p.Settings.AudioMode == "native" && len(p.Units) > 1 && !valid {
			p.Blocked = "Assign each spoken line to a clip below before generating multiple clips with native dialogue."
			p.BlockedReason = ""
		}
	}
	if p.SoundMode == soundVoiceFirst && p.voiceFirstBlock == "" && p.VideoInput != inputReferences {
		p.voiceFirstBlock = "Voice first sends the voice track with the scene's pictures: connect the characters' reference pictures to this scene first."
	}
	if p.Blocked == "" && p.voiceFirstBlock != "" {
		p.Blocked = p.voiceFirstBlock
	}
	p.StoryboardRequired = p.VideoInput == inputFirstFrame && p.ChainFromOutput == "" && !p.StoryboardReady
	if p.StoryboardRequired {
		boards, _ := refs["storyboards"].([]models.Asset)
		if len(boards) > 0 {
			p.StoryboardMessage = "This scene changed since its opening image was made. Refresh or tweak the scene image and review it before rendering video."
		} else {
			p.StoryboardMessage = "Generate and review this scene's opening image before rendering video so you can check or tweak it before paying for video."
		}
	}
	if p.VideoInput == inputReferences {
		p.EndFrameAssetID, p.EndFrameURL, p.EndFrameLabel = "", "", ""
		endFrameBlocked = ""
	}
	if p.Blocked == "" && endFrameBlocked != "" {
		p.Blocked = endFrameBlocked
	}
	p.VoiceSampleNotice = s.voiceSampleNotice(scene, p, model)
	if len(p.Lines) > 0 {
		fit := planSpeech(scene, spoken, shots, p.Units, s.speakerNames(*scene.ProjectID), s.speechCalibration())
		p.Speech = &fit
	}
	return p, nil
}

// speechWontFit is what keeps Full auto from making a scene's video: the clips speak,
// and a clip has more speech than it can hold. Empty when the speech fits.
func (p productionPlan) speechWontFit() string {
	if p.Settings.AudioMode != "native" || p.Speech == nil || p.Speech.Verdict != speech.TooLong {
		return ""
	}
	return p.Speech.Summary
}
func (s *Server) productionScene(w http.ResponseWriter, r *http.Request) (*models.Scene, bool) {
	project, err := s.activeProjectID(r.Context())
	scene, e := s.database.GetScene(chi.URLParam(r, "id"))
	if err != nil || e != nil || scene.ProjectID == nil || *scene.ProjectID != project {
		http.Error(w, "scene is not in the active project", 404)
		return nil, false
	}
	return scene, true
}
func (s *Server) handleProductionPlan(w http.ResponseWriter, r *http.Request) {
	scene, ok := s.productionScene(w, r)
	if !ok {
		return
	}
	if r.Method == "PUT" {
		var body struct {
			UpdatedAt time.Time          `json:"updated_at"`
			Settings  productionSettings `json:"settings"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil || !body.UpdatedAt.Equal(scene.UpdatedAt) {
			http.Error(w, "scene changed; reload the production plan before saving", 409)
			return
		}
		body.Settings.AudioMode = currentAudioMode(body.Settings.AudioMode)
		if body.Settings.Transition == "auto" {
			body.Settings.Transition = ""
		}
		if body.Settings.EndTransition == "open" || body.Settings.EndTransition == "" {
			body.Settings.EndTransition = ""
			body.Settings.EndFrameAssetID = ""
		} else if body.Settings.EndTransition == "next_storyboard" {
			body.Settings.EndFrameAssetID = ""
		}
		// Shots chosen in the spoken script are saved on the lines, not here.
		for _, line := range sceneSpokenLines(scene) {
			if line.ShotID != "" {
				delete(body.Settings.DialogueShots, line.ID)
			}
		}
		if err := validateProduction(body.Settings); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var doc map[string]any
		if json.Unmarshal(scene.SceneJSON, &doc) != nil || doc == nil {
			doc = map[string]any{}
		}
		doc["production"] = body.Settings
		scene.SceneJSON = voiceJSON(doc)
		// Resolve capabilities and validate the plan before persisting an unusable choice.
		if _, err := s.sceneProductionPlan(r.Context(), scene); err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		if err := s.database.UpdateScene(scene); err != nil {
			http.Error(w, "scene changed; reload before saving", 409)
			return
		}
	}
	plan, err := s.sceneProductionPlan(r.Context(), scene)
	if err != nil {
		http.Error(w, err.Error(), 422)
		return
	}
	writeJSON(w, 200, plan)
}

func alignChainedPlan(plan *productionPlan, confirmedID string) {
	if confirmedID != "" && confirmedID != plan.ID && plan.ChainFromOutput != "" && confirmedID == plan.unchainedID {
		plan.ChainFromOutput = ""
		plan.ID = plan.unchainedID
	}
}

func (s *Server) storySceneOrder(scene *models.Scene) ([]models.Scene, int) {
	if scene == nil || scene.ProjectID == nil || scene.ScriptID == nil || *scene.ScriptID == "" {
		return nil, -1
	}
	all, err := s.database.ListScenes(*scene.ProjectID)
	if err != nil {
		return nil, -1
	}
	sameStory := []models.Scene{}
	for _, sc := range all {
		if sc.ScriptID != nil && *sc.ScriptID == *scene.ScriptID {
			sameStory = append(sameStory, sc)
		}
	}
	sort.SliceStable(sameStory, func(i, j int) bool {
		return sameStory[i].SceneOrder < sameStory[j].SceneOrder
	})
	for i := range sameStory {
		if sameStory[i].ID == scene.ID {
			return sameStory, i
		}
	}
	return sameStory, -1
}

func (s *Server) previousStoryScene(scene *models.Scene) *models.Scene {
	sameStory, i := s.storySceneOrder(scene)
	if i <= 0 {
		return nil
	}
	prev := sameStory[i-1]
	return &prev
}

func (s *Server) nextStoryScene(scene *models.Scene) *models.Scene {
	sameStory, i := s.storySceneOrder(scene)
	if i < 0 || i+1 >= len(sameStory) {
		return nil
	}
	next := sameStory[i+1]
	return &next
}

func (s *Server) resolveEndFrame(scene *models.Scene, settings productionSettings, supported bool) (id, url, label, blocked string) {
	if !supported {
		return "", "", "", "The chosen video model does not support ending-frame transitions; choose a model with first & last frame support or set Ending frame to Open."
	}
	if scene == nil || scene.ProjectID == nil {
		return "", "", "", ""
	}
	switch settings.EndTransition {
	case "next_storyboard":
		next := s.nextStoryScene(scene)
		if next == nil {
			return "", "", "", "There is no next scene to bridge into; set Ending frame to Open or pick a custom ending image."
		}
		boards, err := s.sceneStoryboardList(*scene.ProjectID, next.ID)
		if err != nil {
			return "", "", "", err.Error()
		}
		board := latestSceneStoryboard(next, boards)
		if board == nil {
			return "", "", "", fmt.Sprintf("Generate or upload the opening image for “%s” first so this scene can transition seamlessly into it.", next.Title)
		}
		if _, err := s.imageURL(board); err != nil {
			return "", "", "", fmt.Sprintf("The opening image for “%s” is unavailable on disk.", next.Title)
		}
		return board.ID, "/" + board.FilePath, next.Title + " opening photo", ""
	case "asset":
		asset, err := s.database.GetAsset(strings.TrimSpace(settings.EndFrameAssetID))
		if err != nil || asset.ProjectID == nil || *asset.ProjectID != *scene.ProjectID || !imageAsset(asset.FilePath) {
			return "", "", "", "Selected ending image was not found in this project."
		}
		if !models.ReferenceApproved(asset.MetadataJSON) {
			return "", "", "", "Excluded images cannot be used as an ending frame; choose another image."
		}
		if _, err := s.imageURL(asset); err != nil {
			return "", "", "", "Selected ending image file is unavailable."
		}
		return asset.ID, "/" + asset.FilePath, asset.Name, ""
	}
	return "", "", "", ""
}

func (s *Server) voiceSampleNotice(scene *models.Scene, p productionPlan, model *providers.Model) string {
	if scene == nil || scene.ProjectID == nil || p.Settings.AudioMode != "native" || p.SoundMode == soundVoiceFirst {
		return ""
	}
	hasSample := false
	seen := map[string]bool{}
	for _, id := range append(models.IDList(scene.CharacterIDsJSON), sceneBrief(scene).CharacterIDs...) {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if s.voiceSample(*scene.ProjectID, id) != nil {
			hasSample = true
			break
		}
	}
	if !hasSample {
		return ""
	}
	if model != nil && model.ReferenceAudios > 0 && p.VideoInput == inputFirstFrame {
		return "Saved voice samples are sent natively in Connected pictures mode; in opening-image mode, lock exact character voices after rendering via Edit video → Voice from script."
	}
	if model == nil || model.ReferenceAudios == 0 {
		return "This video service does not accept voice recordings directly; saved voice rules guide the prompt, and you can lock exact character voices after rendering via Edit video → Voice from script."
	}
	return ""
}

func (s *Server) shouldChainFromPrevious(prev, curr *models.Scene) bool {
	if prev == nil || curr == nil {
		return false
	}
	switch sceneProduction(curr).Transition {
	case "storyboard":
		return false
	case "last_frame":
		return true
	case "", "auto":
	default:
		return false
	}
	locsOf := func(sc *models.Scene) map[string]bool {
		m := map[string]bool{}
		for _, id := range s.sceneBoundAssets(sc) {
			if a, err := s.database.GetAsset(id); err == nil && isLocationType(a.Type) {
				m[id] = true
			}
		}
		return m
	}
	prevLocs, currLocs := locsOf(prev), locsOf(curr)
	if len(prevLocs) > 0 && len(currLocs) > 0 {
		for id := range currLocs {
			if prevLocs[id] {
				return true
			}
		}
		return false
	}
	if len(prevLocs) == 0 && len(currLocs) == 0 {
		prevCast := map[string]bool{}
		for _, id := range append(models.IDList(prev.CharacterIDsJSON), sceneBrief(prev).CharacterIDs...) {
			prevCast[id] = true
		}
		for _, id := range append(models.IDList(curr.CharacterIDsJSON), sceneBrief(curr).CharacterIDs...) {
			if prevCast[id] {
				return true
			}
		}
	}
	return false
}

func (s *Server) previousSceneTailOutput(prev *models.Scene, jobs []models.RenderJob) *models.RenderOutput {
	if prev == nil {
		return nil
	}
	current := currentSceneClipJobs(jobs)[prev.ID]
	if len(current) == 0 {
		return nil
	}
	last := current[len(current)-1]
	outs, err := s.database.ListOutputsForJob(last.ID)
	if err != nil {
		return nil
	}
	for i := len(outs) - 1; i >= 0; i-- {
		if strings.TrimSpace(outs[i].VideoPath) != "" {
			out := outs[i]
			return &out
		}
	}
	return nil
}
