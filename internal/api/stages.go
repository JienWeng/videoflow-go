package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"videoflow-go/internal/composition"
	"videoflow-go/internal/models"
	"videoflow-go/internal/speech"
)

// The stage map is the app's own, deterministic answer to "where is this project and
// what comes next". It is built from saved state only (characters, voices, scenes,
// /production/progress, finished clips, saved edits and exports), never from what the
// assistant says, and computing it spends nothing. GET /stages serves it, and a
// compact copy goes into every chat turn so the assistant decides from the same facts.
//
// Stages run in story order. Shots come before scene pictures because a scene's
// storyboard is drawn from its shots and /production/progress checks shots first. The
// dialogue comes right after the shots: its lines are sized to each shot's seconds,
// and fitting it changes the scene, so it is settled before pictures and videos.

// Stage IDs, in order.
const (
	stageBrief         = "brief"
	stageCharacters    = "characters"
	stageVoices        = "voices"
	stageScript        = "script"
	stageShots         = "shots"
	stageDialogue      = "dialogue"
	stageScenePictures = "scene_pictures"
	stageClips         = "clips"
	stageReview        = "review"
	stageEdit          = "edit"
	stageExport        = "export"
)

// stageOrder is every stage, in the order a project moves through them.
var stageOrder = []string{stageBrief, stageCharacters, stageVoices, stageScript, stageShots, stageDialogue, stageScenePictures, stageClips, stageReview, stageEdit, stageExport}

// Stage statuses.
const (
	statusDone       = "done"        // nothing left to do here
	statusReady      = "ready"       // the next step can run now
	statusInProgress = "in_progress" // the app is working on it (a video is being made)
	statusBlocked    = "blocked"     // something must be settled first; Missing says what
	statusNotStarted = "not_started" // an earlier stage has to finish first
)

// Cost classes of a step.
const (
	costFree  = "free"
	costImage = "image"
	costVideo = "video"
)

// stageCost is what the next step spends. ImageCalls and VideoSeconds come from the
// same counts the buttons quote (one picture call per character sheet, a scene's
// production plan for new video seconds).
type stageCost struct {
	Class        string `json:"class"`
	ImageCalls   int    `json:"image_calls,omitempty"`
	VideoSeconds int    `json:"video_seconds,omitempty"`
	// Note explains an estimate, for example when picture calls depend on a plan.
	Note string `json:"note,omitempty"`
}

// stageAction is the one recommended step of a stage. Action is a chat action-card
// action (generate_shots, render_scenes, finish_video…) or one of the navigation
// steps open_voices and watch_videos, which only open a page.
type stageAction struct {
	Action       string    `json:"action"`
	Label        string    `json:"label"`
	SceneIDs     []string  `json:"scene_ids,omitempty"`
	CharacterIDs []string  `json:"character_ids,omitempty"`
	EditorPanel  string    `json:"editor_panel,omitempty"`
	Cost         stageCost `json:"cost"`
	// Reversible is false when the step spends credits that cannot be refunded or
	// deletes saved work.
	Reversible bool `json:"reversible"`
}

// projectStage is one stage of the map.
type projectStage struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Status string `json:"status"`
	// Optional stages never hold the project back: a scene needs no saved voice, and
	// watching the clips before joining them is up to the user.
	Optional bool `json:"optional,omitempty"`
	// Done and Total count the stage's items (characters, scenes) when it has any.
	Done  int `json:"done"`
	Total int `json:"total"`
	// Missing says in plain words what is not there yet, e.g. "no saved voice for Satoshi".
	Missing []string     `json:"missing,omitempty"`
	Next    *stageAction `json:"next,omitempty"`
	// Findings are the self-check results of the clips (review stage only).
	Findings []stageFinding `json:"findings,omitempty"`
	// Sound says who makes the sound and whether the edit has its one music bed,
	// continuous and lowered under speech (edit stage only).
	Sound string `json:"sound,omitempty"`
}

// stageMap is GET /stages.
type stageMap struct {
	// Current is the first required stage that is not done, or "export" when all are.
	Current  string         `json:"current"`
	Complete bool           `json:"complete"`
	Summary  string         `json:"summary"`
	Next     *stageAction   `json:"next,omitempty"`
	Stages   []projectStage `json:"stages"`
}

// stageCharacter and stageScene are the facts the map is computed from.
type stageCharacter struct {
	ID, Name   string
	HasPicture bool
	HasVoice   bool
}

type stageScene struct {
	ID, Title string
	Progress  sceneProgress
	// VideoSeconds is what making this scene's video would generate now.
	VideoSeconds int
	// Speech is the speech budget's verdict on the scene's clips and SpeechSummary its
	// line; SpeechWontFit is how far over the clip is ("11.4 s of 8 s") when the clips
	// speak and one has more speech than it can hold. They are set for a scene that has
	// shots and no video yet.
	Speech        string
	SpeechSummary string
	SpeechWontFit string
}

// stageInputs is everything computeStages reads. Gathering it touches the database
// and storage; computing from it is pure, so tests build it by hand.
type stageInputs struct {
	// BriefDecided is set once the decision log holds a confirmed brief's choices.
	BriefDecided bool
	Characters   []stageCharacter
	Scenes       []stageScene
	// LastClipAt is when the newest finished scene video was saved.
	LastClipAt time.Time
	// LastEditAt and LastExportAt are the newest saved edit and exported video.
	LastEditAt   time.Time
	LastExportAt time.Time
	// Reviewed is set when the decision log says the user watched the clips.
	Reviewed bool
	// Clips are the clips each scene's newest video is made of, with their self-check.
	Clips []stageClip
	// Sound is who makes the sound and what music the newest edit has; nil without a story.
	Sound *stageSound
	// SoundMode is the project's speech setting ("together" or "voice_first").
	SoundMode string
	// VideoProviderProblem is non-empty when the selected video service has a credit or key block.
	VideoProviderProblem string
}

// stageSound is the facts of the edit stage's sound line.
type stageSound struct {
	// Line says who makes the sound (soundLine).
	Line string
	// WantsBed is set when the story's plan lays one music bed under the film.
	WantsBed bool
	// Edit is what music the newest saved edit has; nil before the first edit.
	Edit *composition.Soundtrack
}

var stageLabels = map[string]string{
	stageBrief: "Creative brief", stageCharacters: "Characters", stageVoices: "Voices", stageScript: "Story & scenes",
	stageShots: "Shots", stageDialogue: "Dialogue", stageScenePictures: "Scene pictures", stageClips: "Scene videos", stageReview: "Review",
	stageEdit: "Edit", stageExport: "Export",
}

// briefDecisionKeys are decision-log keys a confirmed creative brief records.
var briefDecisionKeys = []string{"language", "aspect_ratio", "style_id", "target_duration", "platform"}

// projectStages gathers the project's saved state and computes its stage map.
func (s *Server) projectStages(ctx context.Context, projectID string) (stageMap, error) {
	progress, err := s.projectProgress(ctx, projectID)
	if err != nil {
		return stageMap{}, err
	}
	in, err := s.stageInputs(ctx, projectID, progress)
	if err != nil {
		return stageMap{}, err
	}
	return computeStages(in), nil
}

// stageInputs gathers the facts of the project; progress is its /production/progress,
// passed in so a caller that already has it does not check every scene twice.
func (s *Server) stageInputs(ctx context.Context, projectID string, progress projectProgress) (stageInputs, error) {
	in := stageInputs{}
	chars, err := s.database.ListCharacters(projectID)
	if err != nil {
		return in, err
	}
	samples := s.voiceSamples(projectID)
	for i := range chars {
		c := &chars[i]
		in.Characters = append(in.Characters, stageCharacter{ID: c.ID, Name: c.Name, HasPicture: s.characterHasSheet(c), HasVoice: samples[c.ID] != "" || s.characterHasVoice(projectID, c.ID)})
	}
	scenes, err := s.database.ListScenes(projectID)
	if err != nil {
		return in, err
	}
	byID := map[string]*models.Scene{}
	for i := range scenes {
		byID[scenes[i].ID] = &scenes[i]
	}
	for _, p := range progress.Scenes {
		scene := byID[p.SceneID]
		if scene == nil {
			continue
		}
		in.Scenes = append(in.Scenes, s.stageScene(ctx, scene, p))
	}
	jobs, err := s.database.ListRenderJobs(projectID)
	if err != nil {
		return in, err
	}
	for _, j := range jobs {
		if j.Status == models.StatusSucceeded && j.SceneID != nil && j.ShotID == nil && j.UpdatedAt.After(in.LastClipAt) {
			in.LastClipAt = j.UpdatedAt
		}
	}
	in.LastEditAt = s.lastSavedEdit(projectID)
	in.Sound = s.stageSoundFacts(ctx, projectID)
	in.SoundMode = s.soundMode(projectID)
	videoProvider, _ := s.routes().MediaSelection("video")
	in.VideoProviderProblem = s.serviceProblem(videoProvider)
	in.LastExportAt = s.lastExport(projectID)
	decisions, _ := s.database.ListDecisions(projectID) // an unreadable log reads as empty; stages still come from saved work
	in.Clips = s.stageClips(in.Scenes, jobs, decisions)
	for _, d := range decisions {
		for _, key := range briefDecisionKeys {
			in.BriefDecided = in.BriefDecided || d.Key == key
		}
		in.Reviewed = in.Reviewed || d.Key == "reviewed"
	}
	return in, nil
}

// characterHasVoice says whether the character has an approved, usable saved voice.
func (s *Server) characterHasVoice(projectID, characterID string) bool {
	return s.savedVoice(projectID, characterID).usable()
}

// stageScene is a scene's facts: VideoSeconds is the new video seconds making it would
// generate, from its production plan (what the render button quotes), else its length;
// the speech verdicts come from the same plan, once the scene has shots.
func (s *Server) stageScene(ctx context.Context, scene *models.Scene, p sceneProgress) stageScene {
	st := stageScene{ID: p.SceneID, Title: p.Title, Progress: p, VideoSeconds: scene.Duration}
	if p.Video.State == "ready" || p.Video.State == "making" {
		st.VideoSeconds = 0
		return st
	}
	if p.Stage == "needs_shots" {
		return st
	}
	plan, err := s.sceneProductionPlan(ctx, scene)
	if err != nil {
		return st
	}
	if p.Stage == "ready_to_render" || p.Video.State == "failed" {
		st.VideoSeconds = plan.NewSeconds
	}
	if plan.Speech != nil {
		st.Speech, st.SpeechSummary = plan.Speech.Verdict, plan.Speech.Summary
	}
	if plan.speechWontFit() != "" {
		st.SpeechWontFit = plan.Speech.overrun()
	}
	return st
}

// lastSavedEdit is when the project's newest edit (composition) was saved.
func (s *Server) lastSavedEdit(projectID string) time.Time {
	_, latest := s.newestEdit(projectID)
	return latest
}

// newestEdit is the folder of the project's newest saved edit and when it was saved;
// "" when there is none.
func (s *Server) newestEdit(projectID string) (string, time.Time) {
	latest, newest := time.Time{}, ""
	if !composition.ValidID(projectID) {
		return newest, latest
	}
	dir := filepath.Join(s.compositionRoot(), projectID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return newest, latest
	}
	for _, e := range entries {
		dir := s.revisionDir(projectID, e.Name())
		// An AI edit proposal the owner has not accepted is not the project's edit.
		if !e.IsDir() || !composition.ValidID(e.Name()) || pendingProposal(dir) {
			continue
		}
		if info, err := os.Lstat(filepath.Join(dir, "manifest.json")); err == nil && info.Mode().IsRegular() && info.ModTime().After(latest) {
			latest, newest = info.ModTime(), e.Name()
		}
	}
	return newest, latest
}

// stageSoundFacts is what the edit stage says about sound: who makes it (the newest
// story's sound plan) and what music the newest saved edit has.
func (s *Server) stageSoundFacts(ctx context.Context, projectID string) *stageSound {
	scripts, _ := s.database.ListScripts(projectID) // no readable story: no sound line
	for _, script := range scripts {
		if len(s.storyScenes(projectID, script.ID)) == 0 {
			continue
		}
		plan, _ := s.storySound(ctx, projectID, script.ID)
		out := &stageSound{Line: s.soundLine(ctx, projectID, script.ID, plan), WantsBed: plan.Music.Mode == musicBed}
		if revision, _ := s.newestEdit(projectID); revision != "" {
			if m, err := composition.Load(s.compositionRoot(), projectID, revision); err == nil {
				track := composition.Inspect(m)
				out.Edit = &track
			}
		}
		return out
	}
	return nil
}

// lastExport is when the project's newest exported video (an edit rendered to a file) was made.
func (s *Server) lastExport(projectID string) time.Time {
	latest := time.Time{}
	assets, _ := s.database.ListAssets(projectID) // no readable assets means no export yet
	for _, a := range assets {
		var meta struct {
			Revision string `json:"composition_revision"`
		}
		if a.Type == "output_video" && json.Unmarshal(a.MetadataJSON, &meta) == nil && meta.Revision != "" && a.CreatedAt.After(latest) {
			latest = a.CreatedAt
		}
	}
	return latest
}

// computeStages turns a project's facts into its stage map.
func computeStages(in stageInputs) stageMap {
	stages := []projectStage{
		briefStage(in), charactersStage(in), voicesStage(in), scriptStage(in), shotsStage(in), dialogueStage(in),
		scenePicturesStage(in), clipsStage(in), reviewStage(in), editStage(in), exportStage(in),
	}
	out := stageMap{Stages: stages, Current: stageExport, Complete: true}
	for i := range stages {
		if stages[i].Status != statusDone && !stages[i].Optional {
			out.Current, out.Complete, out.Next = stages[i].ID, false, stages[i].Next
			break
		}
	}
	out.Summary = stageSummary(out)
	return out
}

func newStage(id string) projectStage {
	return projectStage{ID: id, Label: stageLabels[id]}
}

func briefStage(in stageInputs) projectStage {
	st := newStage(stageBrief)
	if in.BriefDecided || len(in.Scenes) > 0 {
		st.Status = statusDone
		return st
	}
	st.Status = statusReady
	st.Missing = []string{"no story idea or creative brief yet"}
	st.Next = &stageAction{Action: "generate_script", Label: "Plan the story", Reversible: true,
		Cost: stageCost{Class: costFree, Note: "planning is free; confirming the plan starts the story, whose pictures use image credits"}}
	return st
}

func charactersStage(in stageInputs) projectStage {
	st := newStage(stageCharacters)
	st.Total = len(in.Characters)
	if len(in.Characters) == 0 {
		// A story can have no characters, and the story run creates the ones it needs:
		// once the brief is settled, writing the story comes first.
		if len(in.Scenes) > 0 || in.BriefDecided {
			st.Status = statusDone
		} else {
			st.Status = statusNotStarted
			st.Missing = []string{"no characters yet; the story run creates them"}
		}
		return st
	}
	without := []stageCharacter{}
	for _, c := range in.Characters {
		if c.HasPicture {
			st.Done++
		} else {
			without = append(without, c)
		}
	}
	if len(without) == 0 {
		st.Status = statusDone
		return st
	}
	st.Status = statusReady
	ids, names := []string{}, []string{}
	for _, c := range without {
		ids, names = append(ids, c.ID), append(names, c.Name)
	}
	st.Missing = []string{countPhrase(len(without), "character has", "characters have") + " no picture: " + strings.Join(names, ", ")}
	st.Next = &stageAction{Action: "generate_character_references", Label: "Make pictures for all characters", CharacterIDs: ids, Reversible: true,
		Cost: stageCost{Class: costImage, ImageCalls: len(without) * characterSheetImageCalls}}
	return st
}

func voicesStage(in stageInputs) projectStage {
	st := newStage(stageVoices)
	st.Optional = in.SoundMode != soundVoiceFirst
	st.Total = len(in.Characters)
	missing := []string{}
	for _, c := range in.Characters {
		if c.HasVoice {
			st.Done++
		} else {
			missing = append(missing, "no saved voice for "+c.Name)
		}
	}
	switch {
	case len(in.Characters) == 0 && len(in.Scenes) == 0:
		st.Status = statusNotStarted
	case len(missing) == 0:
		st.Status = statusDone
	default:
		st.Status = statusReady
		st.Missing = missing
		note := "the video model can voice scenes without saved voices"
		if !st.Optional {
			note = "voice-first mode needs saved character voices before making voice tracks"
		}
		st.Next = &stageAction{Action: "open_voices", Label: "Choose voices", Reversible: true, Cost: stageCost{Class: costFree, Note: note}}
	}
	return st
}

func scriptStage(in stageInputs) projectStage {
	st := newStage(stageScript)
	st.Total, st.Done = len(in.Scenes), len(in.Scenes)
	switch {
	case len(in.Scenes) > 0:
		st.Status = statusDone
	case in.BriefDecided:
		st.Status = statusReady
		st.Missing = []string{"no scenes written yet"}
		st.Next = &stageAction{Action: "generate_script", Label: "Write the story", Reversible: true, Cost: stageCost{Class: costFree}}
	default:
		st.Status = statusNotStarted
		st.Missing = []string{"no scenes written yet"}
	}
	return st
}

func shotsStage(in stageInputs) projectStage {
	st := newStage(stageShots)
	st.Total = len(in.Scenes)
	if len(in.Scenes) == 0 {
		st.Status = statusNotStarted
		return st
	}
	without := []stageScene{}
	for _, sc := range in.Scenes {
		if sc.Progress.Stage == "needs_shots" {
			without = append(without, sc)
		} else {
			st.Done++
		}
	}
	if len(without) == 0 {
		st.Status = statusDone
		return st
	}
	st.Status = statusReady
	st.Missing = []string{countPhrase(len(without), "scene has", "scenes have") + " no shots: " + sceneTitles(without)}
	st.Next = &stageAction{Action: "generate_shots", Label: "Plan shots", SceneIDs: sceneIDs(without[:1]), Reversible: true, Cost: stageCost{Class: costFree}}
	return st
}

// dialogueStage is whether each scene still to be made can say its lines in its clips
// (the speech budget, speech_budget.go). A scene whose clips speak and hold more speech
// than they can is the step to take: fit_script rewrites only its lines, free and
// reversible, before anything is paid for. A scene that only just fits (tight) is
// offered the same step, but the stage is then optional: it never holds the project
// back. The dialogue is never blocked; it waits for the shots its lines are sized to.
func dialogueStage(in stageInputs) projectStage {
	st := newStage(stageDialogue)
	if len(in.Scenes) == 0 {
		st.Status = statusNotStarted
		return st
	}
	wontFit, tight, waiting := []stageScene{}, []stageScene{}, 0
	for _, sc := range in.Scenes {
		switch {
		case sc.Progress.Video.State == "ready" || sc.Progress.Video.State == "making":
			continue // its video is made; its dialogue is settled
		case sc.Progress.Stage == "needs_shots":
			waiting++
			continue
		case sc.Speech == "":
			continue // the scene says nothing
		}
		st.Total++
		switch {
		case sc.SpeechWontFit != "" || sc.Speech == speech.TooLong:
			wontFit = append(wontFit, sc)
		case sc.Speech == speech.Tight:
			tight = append(tight, sc)
		default:
			st.Done++
		}
	}
	quoted := func(scenes []stageScene) string {
		parts := []string{}
		for i, sc := range scenes {
			if i == 4 {
				parts = append(parts, fmt.Sprintf("and %d more", len(scenes)-4))
				break
			}
			detail := sc.SpeechWontFit
			if detail == "" {
				detail = sc.SpeechSummary
			}
			parts = append(parts, "“"+sc.Title+"” ("+detail+")")
		}
		return strings.Join(parts, ", ")
	}
	fit := func(scenes []stageScene) *stageAction {
		return &stageAction{Action: "fit_script", Label: "Fit script to clips", SceneIDs: sceneIDs(scenes[:1]), Reversible: true,
			Cost: stageCost{Class: costFree, Note: "one turn of the local AI session rewrites only what is said; the shots stay as they are"}}
	}
	switch {
	case len(wontFit) > 0:
		st.Status = statusReady
		st.Missing = []string{"speech won't fit in " + countPhrase(len(wontFit), "scene", "scenes") + " — fit the script first: " + quoted(wontFit)}
		if len(tight) > 0 {
			st.Missing = append(st.Missing, "speech only just fits in "+quoted(tight))
		}
		st.Next = fit(wontFit)
	case len(tight) > 0:
		st.Status, st.Optional = statusReady, true
		st.Missing = []string{"speech only just fits in " + quoted(tight)}
		st.Next = fit(tight)
	case st.Total == 0 && waiting > 0:
		st.Status = statusNotStarted
		st.Missing = []string{countPhrase(waiting, "scene needs", "scenes need") + " shots first; the lines are sized to them"}
	default:
		st.Status = statusDone
	}
	return st
}

// scenePicturesStage covers the pictures a scene's video is made from: its connected
// reference pictures, and its storyboard unless its clips use the pictures directly.
func scenePicturesStage(in stageInputs) projectStage {
	st := newStage(stageScenePictures)
	st.Total = len(in.Scenes)
	if len(in.Scenes) == 0 {
		st.Status = statusNotStarted
		return st
	}
	refs, boards, waiting := []stageScene{}, []stageScene{}, 0
	for _, sc := range in.Scenes {
		switch sc.Progress.Stage {
		case "needs_shots":
			waiting++
		case "needs_references":
			refs = append(refs, sc)
		case "needs_storyboard", "storyboard_outdated":
			boards = append(boards, sc)
		default:
			st.Done++
		}
	}
	switch {
	case len(refs) > 0:
		st.Status = statusReady
		st.Missing = []string{countPhrase(len(refs), "scene is", "scenes are") + " missing reference pictures: " + sceneTitles(refs)}
		st.Next = &stageAction{Action: "generate_assets", Label: "Create missing images", SceneIDs: sceneIDs(refs[:1]), Reversible: true,
			Cost: stageCost{Class: costImage, ImageCalls: len(refs), Note: "at least one picture call per scene; the button shows the exact count"}}
	case len(boards) > 0:
		st.Status = statusReady
		st.Missing = []string{countPhrase(len(boards), "scene needs", "scenes need") + " a storyboard: " + sceneTitles(boards)}
		st.Next = &stageAction{Action: "storyboard", Label: "Make storyboard", SceneIDs: sceneIDs(boards[:1]), Reversible: true,
			Cost: stageCost{Class: costImage, ImageCalls: len(boards)}}
	case waiting > 0:
		st.Status = statusNotStarted
		st.Missing = []string{countPhrase(waiting, "scene needs", "scenes need") + " shots first"}
	default:
		st.Status = statusDone
	}
	return st
}

func clipsStage(in stageInputs) projectStage {
	st := newStage(stageClips)
	st.Total = len(in.Scenes)
	if len(in.Scenes) == 0 {
		st.Status = statusNotStarted
		return st
	}
	ready, making, stuck, notReady := []stageScene{}, 0, []stageScene{}, 0
	for _, sc := range in.Scenes {
		p := sc.Progress
		switch {
		case p.Video.State == "ready":
			st.Done++
		case p.Video.State == "making":
			making++
		case p.Video.State == "waiting_on_service":
			stuck = append(stuck, sc)
		case p.Stage == "ready_to_render" || p.Video.State == "failed" && p.Stage == "needs_attention":
			ready = append(ready, sc)
		default:
			notReady++
		}
	}
	switch {
	case st.Done == st.Total:
		st.Status = statusDone
	case len(stuck) > 0:
		st.Status = statusBlocked
		st.Missing = []string{countPhrase(len(stuck), "scene is", "scenes are") + " waiting on an answer from the video service: " + sceneTitles(stuck)}
		st.Next = &stageAction{Action: "check_video", Label: "Check again", SceneIDs: sceneIDs(stuck[:1]), Reversible: true, Cost: stageCost{Class: costFree}}
	case len(ready) > 0 && in.VideoProviderProblem != "":
		st.Status = statusBlocked
		st.Missing = []string{in.VideoProviderProblem}
		st.Next = &stageAction{Action: "open_settings", Label: "Open Settings", Reversible: true, Cost: stageCost{Class: costFree, Note: "fix the video service key or balance in Settings"}}
	case len(ready) > 0:
		st.Status = statusReady
		seconds := 0
		for _, sc := range ready {
			seconds += sc.VideoSeconds
		}
		st.Missing = []string{countPhrase(len(ready), "scene has", "scenes have") + " no video yet: " + sceneTitles(ready)}
		action, label := "render_scenes", "Make these videos"
		if len(ready) == 1 {
			action, label = "render_scene", "Make video"
		}
		st.Next = &stageAction{Action: action, Label: label, SceneIDs: sceneIDs(ready), Reversible: false, Cost: stageCost{Class: costVideo, VideoSeconds: seconds}}
	case making > 0:
		st.Status = statusInProgress
		st.Missing = []string{countPhrase(making, "scene video is", "scene videos are") + " being made"}
	default:
		st.Status = statusNotStarted
		st.Missing = []string{countPhrase(notReady, "scene needs", "scenes need") + " shots and pictures first"}
	}
	return st
}

func allClipsDone(in stageInputs) bool {
	if len(in.Scenes) == 0 {
		return false
	}
	for _, sc := range in.Scenes {
		if sc.Progress.Video.State != "ready" {
			return false
		}
	}
	return true
}

// editIsCurrent says whether the newest saved edit was made after the newest clip.
func editIsCurrent(in stageInputs) bool {
	return !in.LastEditAt.IsZero() && !in.LastEditAt.Before(in.LastClipAt)
}

// reviewStage is watching the clips, and the self-check's verdict on them. A clip the
// check flagged, that the user has not kept or made again, blocks it (it is still
// optional: the project can go on). It is done when the user watched the clips, an
// edit was saved after them, or every clip passed its check or was kept.
func reviewStage(in stageInputs) projectStage {
	st := newStage(stageReview)
	st.Optional = true
	flagged, checked, passed := []stageClip{}, 0, 0
	for _, c := range in.Clips {
		if c.Check == nil && c.Audio == nil {
			continue
		}
		checked++
		label := "“" + c.SceneTitle + "” clip"
		if c.Check != nil {
			st.Findings = append(st.Findings, stageFinding{Kind: selfCheckClip, SceneID: c.SceneID, OutputID: c.OutputID, Label: label, Verdict: c.Check.Result.Verdict, Score: c.Check.Result.Score, Issues: c.Check.Result.Issues, Change: c.Check.Result.Retry.Change, Kept: c.Kept, Note: c.Check.Result.Note})
		}
		if c.Audio != nil {
			st.Findings = append(st.Findings, stageFinding{Kind: selfCheckClipAudio, SceneID: c.SceneID, OutputID: c.OutputID, Label: label + "’s speech", Verdict: c.Audio.Result.Verdict, Score: c.Audio.Result.Score, Issues: c.Audio.Result.Issues, Change: c.Audio.Result.Retry.Change, Kept: c.AudioKept, Note: c.Audio.Result.Note})
		}
		if c.flagged() {
			flagged = append(flagged, c)
		} else {
			passed++
		}
	}
	if checked > 0 {
		st.Total, st.Done = len(in.Clips), passed
	}
	switch {
	case !allClipsDone(in):
		st.Status = statusNotStarted
	case len(flagged) > 0:
		st.Status = statusBlocked
		number := map[string]int{}
		for i, c := range in.Clips {
			number[c.OutputID] = i + 1
		}
		for _, c := range flagged {
			if c.lookFlagged() {
				detail := "it doesn't match the scene"
				if len(c.Check.Result.Issues) > 0 {
					detail = strings.TrimRight(c.Check.Result.Issues[0].Detail, ".")
				}
				st.Missing = append(st.Missing, fmt.Sprintf("the check flagged the “%s” clip (%s): %s", c.SceneTitle, c.Check.Result.Verdict, detail))
			}
			if c.speechFlagged() {
				detail := "what is said doesn't match the script"
				if len(c.Audio.Result.Issues) > 0 {
					detail = strings.TrimRight(c.Audio.Result.Issues[0].Detail, ".")
				}
				// "clip 3 (“Chase”): speech cut off at 7.9 s: …"
				st.Missing = append(st.Missing, fmt.Sprintf("clip %d (“%s”): %s", number[c.OutputID], c.SceneTitle, lowerFirst(detail)))
			}
		}
		st.Next = &stageAction{Action: "watch_videos", Label: "Look at the flagged clips", SceneIDs: stageClipScenes(flagged), Reversible: true, Cost: stageCost{Class: costFree, Note: "re-rendering a clip uses video credits and is always your choice"}}
	case in.Reviewed || editIsCurrent(in) || len(in.Clips) > 0 && passed == len(in.Clips):
		st.Status = statusDone
	default:
		st.Status = statusReady
		st.Next = &stageAction{Action: "watch_videos", Label: "Watch the scene videos", Reversible: true, Cost: stageCost{Class: costFree}}
	}
	return st
}

// lowerFirst starts a finding lower-case to follow a colon, unless it starts with a
// name ("Omni spoke …").
func lowerFirst(text string) string {
	word, _, _ := strings.Cut(text, " ")
	switch word {
	case "Speech", "Line", "No", "The":
		return strings.ToLower(word[:1]) + text[1:]
	}
	return text
}

// stageClipScenes are the scenes of clips, each once.
func stageClipScenes(clips []stageClip) []string {
	ids, seen := []string{}, map[string]bool{}
	for _, c := range clips {
		if !seen[c.SceneID] {
			seen[c.SceneID] = true
			ids = append(ids, c.SceneID)
		}
	}
	return ids
}

// soundSummary is the edit stage's sound line: "Sound: the clips' own voices … ; in the
// edit: one music bed, continuous, lowered under speech 4 times; 3 cuts crossfaded".
func soundSummary(sound *stageSound) string {
	if sound == nil {
		return ""
	}
	text := sound.Line
	e := sound.Edit
	switch {
	case e == nil:
		return text
	case e.Music:
		state := "continuous"
		if !e.Continuous {
			state = "with gaps"
		}
		ducking := "not lowered under speech"
		if e.Ducks > 0 {
			ducking = "lowered under speech " + countPhrase(e.Ducks, "time", "times")
		}
		text += fmt.Sprintf("; in the edit: one music bed, %s, %s", state, ducking)
	case sound.WantsBed:
		text += "; in the edit: no music bed yet (add music: upload a track in Edit video, or join the scenes again once it is made)"
	default:
		text += "; in the edit: no music"
	}
	if e.CutFades > 0 {
		text += "; " + countPhrase(e.CutFades, "cut", "cuts") + " crossfaded"
	}
	return text
}

func editStage(in stageInputs) projectStage {
	st := newStage(stageEdit)
	st.Sound = soundSummary(in.Sound)
	switch {
	case !allClipsDone(in):
		st.Status = statusNotStarted
	case editIsCurrent(in):
		st.Status = statusDone
	default:
		st.Status = statusReady
		st.Missing = []string{"the scene videos are not joined into one video yet"}
		st.Next = &stageAction{Action: "finish_video", Label: "Join the scenes and export", Reversible: true,
			Cost: stageCost{Class: costFree, Note: "every scene already has its video, so joining, captions and export spend nothing"}}
	}
	return st
}

func exportStage(in stageInputs) projectStage {
	st := newStage(stageExport)
	switch {
	case !allClipsDone(in) || !editIsCurrent(in):
		st.Status = statusNotStarted
	case !in.LastExportAt.IsZero() && !in.LastExportAt.Before(in.LastEditAt):
		st.Status = statusDone
	default:
		st.Status = statusReady
		st.Missing = []string{"the latest edit has not been exported"}
		st.Next = &stageAction{Action: "open_editor", Label: "Export the video", EditorPanel: "export", Reversible: true, Cost: stageCost{Class: costFree}}
	}
	return st
}

func stageSummary(m stageMap) string {
	if m.Complete {
		return "Every stage is done: the final video is exported."
	}
	for _, st := range m.Stages {
		if st.ID != m.Current {
			continue
		}
		text := st.Label + ": " + strings.ReplaceAll(st.Status, "_", " ")
		if len(st.Missing) > 0 {
			text += " — " + st.Missing[0]
		}
		if m.Next != nil {
			text += ". Next: " + m.Next.Label
		}
		return text + "."
	}
	return ""
}

func countPhrase(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func sceneIDs(scenes []stageScene) []string {
	ids := []string{}
	for _, sc := range scenes {
		ids = append(ids, sc.ID)
	}
	return ids
}

// sceneTitles names up to four scenes, in quotes.
func sceneTitles(scenes []stageScene) string {
	names := []string{}
	for i, sc := range scenes {
		if i == 4 {
			names = append(names, fmt.Sprintf("and %d more", len(scenes)-4))
			break
		}
		names = append(names, "“"+sc.Title+"”")
	}
	return strings.Join(names, ", ")
}

// chatStages is the compact stage map each chat turn carries: the current stage, its
// next step, and one line per stage.
func chatStages(m stageMap) map[string]any {
	lines := []string{}
	for _, st := range m.Stages {
		line := st.ID + ": " + st.Status
		if st.Optional {
			line += " (optional)"
		}
		if st.Total > 0 {
			line += fmt.Sprintf(" %d/%d", st.Done, st.Total)
		}
		if len(st.Missing) > 0 {
			line += " — " + strings.Join(st.Missing, "; ")
		}
		if st.Sound != "" {
			line += " — " + st.Sound
		}
		lines = append(lines, line)
	}
	return map[string]any{"current": m.Current, "complete": m.Complete, "summary": m.Summary, "next": m.Next, "stages": lines}
}

func (s *Server) handleStages(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusInternalServerError)
		return
	}
	out, err := s.projectStages(r.Context(), projectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
