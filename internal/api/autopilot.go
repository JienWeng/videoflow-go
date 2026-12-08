package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"videoflow-go/internal/models"
)

// Autopilot makes scene videos without further clicks. Finishing a story renders every
// scene, lines the clips up in story order, adds captions from the script and exports
// the final video; a videos-only run stops after the chosen scenes are made. It only
// calls the same steps the buttons call, so every check and spend limit applies.

func (s *Server) registerAutopilotRoute() {
	s.router.Post("/autopilot/finish", s.handleAutopilotFinish)
	s.router.Post("/clips/approve-all", s.handleApproveClips)
}

// autopilotRequest says what one run makes. A story alone (finish_video): every scene
// of it, then join, caption and export. VideosOnly (render_scenes): stop once the scene
// videos are made, for the chosen SceneIDs or, when none are named, the whole story.
type autopilotRequest struct {
	ScriptID   string   `json:"script_id"`
	SceneIDs   []string `json:"scene_ids"`
	VideosOnly bool     `json:"videos_only"`
	// JoinOnly joins and exports what is already made and never makes a video: the run
	// is refused, naming the scenes, when one has no finished video. Free.
	JoinOnly bool `json:"join_only"`
	// CharacterPictures first makes, side by side, the reference pictures of every cast
	// member of these scenes that has none, using image credits. Full auto sends it; a
	// run started by a click elsewhere spends only what its button showed.
	CharacterPictures bool `json:"character_pictures"`
	// FullAuto runs the self-check (selfcheck_policy.go): the pictures are checked before
	// any video is paid for, and the clips once they are made. Full auto sends it.
	FullAuto bool `json:"full_auto"`
	// KeyframesOnly generates missing character sheets and scene opening photos (storyboards)
	// across the episode without rendering any video or spending video credits.
	KeyframesOnly bool `json:"keyframes_only,omitempty"`
	// ReferenceAssets plans and generates missing reusable location and prop reference images
	// before keyframes/video generation.
	ReferenceAssets bool `json:"reference_assets,omitempty"`
	// ConfirmVisuals prepares references and opening photos, runs checks (when full_auto),
	// and pauses cleanly before paying for scene video renders so the user can review & confirm.
	ConfirmVisuals bool `json:"confirm_visuals,omitempty"`
	// ConfirmExport pauses after clips finish and pass checks, before joining/exporting.
	ConfirmExport bool `json:"confirm_export,omitempty"`
	// ResyncExport renders any requested/missing scenes, then re-stitches and exports the whole episode
	// using each scene's selected takes.
	ResyncExport bool `json:"resync_export,omitempty"`
	// AIEdit delegates joining/finishing polish to the local AI editor subagent with skills
	// even outside FullAuto mode (e.g. in Auto mode).
	AIEdit bool `json:"ai_edit,omitempty"`
}

// autopilotPoll is how often the run looks at the video service's progress.
var autopilotPoll = 8 * time.Second

// autopilotScenes resolves a request to the scenes it makes, in story order.
func (s *Server) autopilotScenes(project string, body autopilotRequest) ([]models.Scene, int, string) {
	if !body.VideosOnly && !body.KeyframesOnly && !body.ResyncExport && body.ScriptID == "" {
		return nil, 400, "choose the story to finish"
	}
	if !body.VideosOnly && !body.KeyframesOnly && !body.ResyncExport && len(body.SceneIDs) > 0 {
		return nil, 400, "a finished video joins the whole story, so choose the story rather than single scenes"
	}
	if body.ScriptID == "" && len(body.SceneIDs) == 0 {
		return nil, 400, "choose the scenes to make"
	}
	wanted := map[string]bool{}
	for _, id := range body.SceneIDs {
		wanted[id] = true
	}
	scenes := []models.Scene{}
	all, _ := s.database.ListScenes(project)
	for _, scene := range all {
		inStory := body.ScriptID == "" || scene.ScriptID != nil && *scene.ScriptID == body.ScriptID
		if inStory && (len(wanted) == 0 || wanted[scene.ID]) {
			scenes = append(scenes, scene)
		}
	}
	if len(scenes) == 0 {
		return nil, 404, "that story has no scenes in this project"
	}
	if len(wanted) > 0 && len(scenes) != len(wanted) {
		return nil, 404, "a chosen scene is not in this project"
	}
	sort.SliceStable(scenes, func(i, j int) bool { return scenes[i].SceneOrder < scenes[j].SceneOrder })
	return scenes, 0, ""
}

// stuckScene is how a run ends when a scene waits on a request the video service has not
// answered: the owner picks Check again or Stop waiting.
func stuckScene(title string, check renderCheck) (any, error) {
	return map[string]any{"stage": "Waiting on " + check.Service, "stuck": check}, fmt.Errorf("“%s” is waiting on an earlier request to %s that has no answer yet. %s Or press Stop waiting to make the scene again; %s might still bill the earlier request.", title, check.Service, check.Message, check.Service)
}

func (s *Server) handleAutopilotFinish(w http.ResponseWriter, r *http.Request) {
	project, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", 400)
		return
	}
	var body autopilotRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body) != nil {
		http.Error(w, "choose the story to finish", 400)
		return
	}
	if body.ResyncExport && body.ScriptID == "" && len(body.SceneIDs) > 0 {
		if sc, scErr := s.database.GetScene(body.SceneIDs[0]); scErr == nil && sc.ProjectID != nil && *sc.ProjectID == project && sc.ScriptID != nil {
			body.ScriptID = *sc.ScriptID
		}
	}
	scenes, code, problem := s.autopilotScenes(project, body)
	if code != 0 {
		http.Error(w, problem, code)
		return
	}
	if body.JoinOnly {
		if problem := s.autopilotJoinOnlyProblem(project, body, scenes); problem != "" {
			http.Error(w, problem, 409)
			return
		}
	} else if !body.KeyframesOnly && !body.ConfirmVisuals && !body.FullAuto && !body.CharacterPictures && !body.ResyncExport {
		if problem, _ := s.autopilotStoryboardProblem(r.Context(), project, scenes); problem != "" {
			http.Error(w, problem, 409)
			return
		}
	}
	// The same run asked for twice (two tabs, a double click, the assistant and a button)
	// is one run: the second caller follows the first instead of colliding with it.
	background := r.URL.Query().Get("background") == "true"
	run := autopilotRunKey(project, body, scenes)
	op := &models.Op{Kind: "autopilot", ProjectID: &project}
	if background {
		s.autopilotMu.Lock()
		if id := s.autopilotOps[run]; id != "" {
			s.autopilotMu.Unlock()
			writeJSON(w, 202, map[string]any{"op_id": id, "status": models.StatusRunning, "already_running": true})
			return
		}
		op.ID = "op_" + uuid.New().String()[:8]
		s.autopilotOps[run] = op.ID
		s.autopilotMu.Unlock()
	}
	s.operation(w, r, op, func(ctx context.Context) (any, error) {
		if background {
			defer s.clearAutopilotOp(op.ID)
		}
		runner := &autopilotRunner{
			s:          s,
			op:         op,
			project:    project,
			body:       body,
			scenes:     scenes,
			phase:      "starting",
			step:       1,
			totalSteps: totalAutopilotSteps(body),
		}
		return runner.run(ctx)
	})
}

func (s *Server) clearAutopilotOp(opID string) {
	if opID == "" {
		return
	}
	s.autopilotMu.Lock()
	for runKey, id := range s.autopilotOps {
		if id == opID {
			delete(s.autopilotOps, runKey)
		}
	}
	s.autopilotMu.Unlock()
}

// autopilotStoryboardProblem checks whether any unchained first-frame scene in a
// non-FullAuto video run lacks a current opening scene image so users inspect or tweak
// cheaper photos before spending video credits.
func (s *Server) autopilotStoryboardProblem(ctx context.Context, project string, scenes []models.Scene) (string, []string) {
	inRun := map[string]bool{}
	for _, sc := range scenes {
		inRun[sc.ID] = true
	}
	missing := []string{}
	for i := range scenes {
		scene := &scenes[i]
		shots, err := s.database.ListShots(scene.ID)
		if err != nil || len(shots) == 0 {
			continue
		}
		plan, err := s.sceneProductionPlan(ctx, scene)
		if err != nil || plan.Calls == 0 || plan.VideoInput == inputReferences || plan.ChainFromOutput != "" {
			continue
		}
		if prev := s.previousStoryScene(scene); plan.ChainPending && prev != nil && inRun[prev.ID] {
			continue
		}
		if !plan.StoryboardReady {
			missing = append(missing, "“"+scene.Title+"”")
		}
	}
	if len(missing) == 0 {
		return "", nil
	}
	return "Review scene photos before making video: " + strings.Join(missing, ", ") + " need a current scene image first. Make scene photos first so you can review and tweak them before spending video credits.", missing
}

// autopilotJoinOnlyProblem says why a join-only run is refused, or "" when it may go
// ahead: every scene needs a finished video, and only a whole episode can be joined.
func (s *Server) autopilotJoinOnlyProblem(project string, body autopilotRequest, scenes []models.Scene) string {
	if body.VideosOnly || body.KeyframesOnly || body.ResyncExport {
		return "Joining only exports existing clips and cannot be combined with videos_only, keyframes_only, or resync_export."
	}
	jobs, _ := s.database.ListRenderJobs(project)
	done, missing := completedSceneRenders(jobs), []string{}
	for _, scene := range scenes {
		if !done[scene.ID] {
			missing = append(missing, "“"+scene.Title+"”")
		}
	}
	if len(missing) == 0 {
		return ""
	}
	problem := "Joining only works on a whole episode."
	if len(missing) == 1 {
		problem = missing[0] + " has no finished video yet. Make its video first, then join the episode."
	} else if len(missing) > 1 {
		problem = strings.Join(missing, ", ") + " have no finished video yet. Make their videos first, then join the episode."
	}
	return problem
}

// autopilotRunKey names what a run makes, so the same run asked for twice is found.
func autopilotRunKey(project string, body autopilotRequest, scenes []models.Scene) string {
	ids := []string{}
	for _, scene := range scenes {
		ids = append(ids, scene.ID)
	}
	return fmt.Sprintf("%s|%s|%t|%t|%t|%t|%t|%t|%t|%t|%t|%t|%s", project, body.ScriptID, body.VideosOnly, body.KeyframesOnly, body.JoinOnly, body.ResyncExport, body.ConfirmVisuals, body.ConfirmExport, body.FullAuto, body.AIEdit, body.CharacterPictures, body.ReferenceAssets, strings.Join(ids, ","))
}

// autopilotRunner carries one autopilot run through its stages.
type autopilotRunner struct {
	s          *Server
	op         *models.Op
	project    string
	body       autopilotRequest
	scenes     []models.Scene
	phase      string
	step       int
	totalSteps int
	history    []map[string]any
	lastNote   string
	// uncaptioned are script lines the finished film does not speak, so not captioned.
	uncaptioned []map[string]string
	// notes are what the run did, for its closing summary.
	notes autopilotNotes
}

func totalAutopilotSteps(body autopilotRequest) int {
	if body.JoinOnly {
		return 2
	}
	if body.KeyframesOnly || body.ConfirmVisuals {
		return 4
	}
	if body.ResyncExport {
		return 5
	}
	if body.VideosOnly {
		return 6
	}
	return 7
}

func (a *autopilotRunner) setPhase(phase string, step int, text string) {
	if a.totalSteps <= 0 {
		a.totalSteps = totalAutopilotSteps(a.body)
	}
	if phase != "" {
		a.phase = phase
	}
	if step > 0 {
		a.step = step
	}
	if a.step <= 0 {
		a.step = 1
	}
	if strings.TrimSpace(text) != "" {
		n := len(a.history)
		if n == 0 || a.history[n-1]["stage"] != text {
			a.history = append(a.history, map[string]any{
				"phase": a.phase,
				"step":  a.step,
				"stage": text,
				"at":    time.Now().UTC().Format(time.RFC3339),
			})
			if len(a.history) > 40 {
				a.history = a.history[len(a.history)-40:]
			}
		}
	}
	if a.op == nil || a.op.ID == "" {
		return
	}
	payload := map[string]any{
		"stage":          text,
		"phase":          a.phase,
		"step":           a.step,
		"total_steps":    a.totalSteps,
		"cancellable":    true,
		"history":        a.history,
		"script_id":      a.body.ScriptID,
		"videos_only":    a.body.VideosOnly,
		"keyframes_only": a.body.KeyframesOnly,
	}
	raw, _ := json.Marshal(payload)
	_ = a.s.database.UpdateOp(a.op.ID, models.StatusRunning, raw, nil)
	a.s.broker.Publish(map[string]any{
		"type":        "op_progress",
		"op_id":       a.op.ID,
		"kind":        a.op.Kind,
		"status":      models.StatusRunning,
		"stage":       text,
		"phase":       a.phase,
		"step":        a.step,
		"total_steps": a.totalSteps,
	})
}

// stage records the step the run is on, for the progress shown to the owner.
func (a *autopilotRunner) stage(text string) {
	a.setPhase(a.phase, a.step, text)
}

func (a *autopilotRunner) interruptedResult(ctx context.Context, detail string) map[string]any {
	if strings.TrimSpace(detail) == "" {
		detail = "Stopped by user. Everything already created was saved."
	}
	return map[string]any{
		"stage":          "Stopped by user",
		"phase":          a.phase,
		"step":           a.step,
		"total_steps":    a.totalSteps,
		"interrupted":    true,
		"history":        a.history,
		"script_id":      a.body.ScriptID,
		"videos_only":    a.body.VideosOnly,
		"keyframes_only": a.body.KeyframesOnly,
		"photos":         a.collectedScenePhotos(),
		"references":     a.collectedReferences(),
		"summary":        detail,
	}
}

func (a *autopilotRunner) collectedScenePhotos() []map[string]any {
	photos := []map[string]any{}
	for i := range a.scenes {
		sc, err := a.s.database.GetScene(a.scenes[i].ID)
		if err != nil {
			continue
		}
		entry := map[string]any{"scene_id": sc.ID, "title": sc.Title}
		if state, err := a.s.sceneReferenceState(context.Background(), sc); err == nil {
			if id, _ := state["active_storyboard_id"].(string); id != "" {
				entry["asset_id"] = id
				if asset, e := a.s.database.GetAsset(id); e == nil {
					entry["file_path"] = asset.FilePath
				}
			}
		}
		photos = append(photos, entry)
	}
	return photos
}

func (a *autopilotRunner) collectedReferences() []map[string]any {
	refs := []map[string]any{}
	idxByAsset := map[string]int{}
	addRef := func(asset *models.Asset, kind, name, characterID, sceneID string) {
		if asset == nil || asset.FilePath == "" || !models.ReferenceApproved(asset.MetadataJSON) {
			return
		}
		if idx, exists := idxByAsset[asset.ID]; exists {
			sceneIDs, _ := refs[idx]["scene_ids"].([]string)
			for _, existing := range sceneIDs {
				if existing == sceneID {
					return
				}
			}
			if sceneID != "" {
				refs[idx]["scene_ids"] = append(sceneIDs, sceneID)
			}
			return
		}
		sceneIDs := []string{}
		if sceneID != "" {
			sceneIDs = append(sceneIDs, sceneID)
		}
		idxByAsset[asset.ID] = len(refs)
		refs = append(refs, map[string]any{
			"asset_id":     asset.ID,
			"name":         name,
			"kind":         kind,
			"file_path":    asset.FilePath,
			"character_id": characterID,
			"scene_ids":    sceneIDs,
		})
	}
	for _, sc := range a.scenes {
		for _, charID := range models.IDList(sc.CharacterIDsJSON) {
			c, err := a.s.database.GetCharacter(charID)
			if err != nil || c.ProjectID == nil || *c.ProjectID != a.project {
				continue
			}
			for _, refID := range models.IDList(c.ReferenceAssetIDsJSON) {
				if asset, err := a.s.database.GetAsset(refID); err == nil && asset.Type == "character_reference" {
					addRef(asset, "character", c.Name, c.ID, sc.ID)
					break
				}
			}
		}
	}
	for i := range a.scenes {
		sc := &a.scenes[i]
		for _, id := range a.s.sceneBoundAssets(sc) {
			asset, err := a.s.database.GetAsset(id)
			if err != nil || asset.Type == "storyboard" || asset.Type == "character_reference" || asset.Type == "output_video" {
				continue
			}
			kind := asset.Type
			if isLocationType(kind) {
				kind = "location"
			} else if kind != "prop" {
				continue
			}
			addRef(asset, kind, asset.Name, "", sc.ID)
		}
	}
	return refs
}

// sameProject ensures the run's target project still exists even if another tab opened another project.
func (a *autopilotRunner) sameProject() error {
	if _, err := a.s.database.GetProject(a.project); err != nil {
		return fmt.Errorf("this project is no longer available")
	}
	return nil
}

// reloadScenes refreshes a.scenes in-place for the current scope while filtering out skipped scenes.
func (a *autopilotRunner) reloadScenes() {
	a.reloadScenesFromDB(false)
}

// reloadScenesFromDB refreshes a.scenes from the DB so mid-flight edits, insertions, deletions,
// reordering, and steering skip_scene_ids apply cleanly before the next stage.
func (a *autopilotRunner) reloadScenesFromDB(includeAllEpisode bool) {
	all, err := a.s.database.ListScenes(a.project)
	if err != nil {
		return
	}
	steer := opSteerState{}
	if a.op != nil && a.op.ID != "" {
		steer = a.s.loadOpSteer(a.op.ID)
	}
	skip := map[string]bool{}
	for _, id := range steer.SkipSceneIDs {
		skip[id] = true
	}
	wanted := map[string]bool{}
	if !includeAllEpisode {
		for _, id := range a.body.SceneIDs {
			wanted[id] = true
		}
	}
	next := make([]models.Scene, 0, len(all))
	for _, sc := range all {
		if skip[sc.ID] {
			continue
		}
		inStory := a.body.ScriptID == "" || (sc.ScriptID != nil && *sc.ScriptID == a.body.ScriptID)
		if inStory && (len(wanted) == 0 || wanted[sc.ID]) {
			next = append(next, sc)
		}
	}
	sort.SliceStable(next, func(i, j int) bool { return next[i].SceneOrder < next[j].SceneOrder })
	a.scenes = next
}

// bindFrozenContext pins the autopilot run's project ID and freezes resolved media routes at start
// so changing active project or Settings in another tab doesn't destabilize an active run.
func (a *autopilotRunner) bindFrozenContext(ctx context.Context) context.Context {
	ctx = context.WithValue(ctx, projectIDKey{}, a.project)
	if _, ok := ctx.Value(mediaRoutesKey{}).(map[string]mediaRoute); !ok {
		if selections, err := a.s.routes().MediaSelections(); err == nil {
			frozen := map[string]mediaRoute{}
			for _, kind := range []string{"image", "reference", "video"} {
				choice := selections[kind]
				if choice.Provider == "" {
					continue
				}
				if _, endpoint, err := a.s.routes().Media(choice.Provider, choice.Model, ""); err == nil {
					frozen[kind] = mediaRoute{Provider: choice.Provider, Model: choice.Model, Endpoint: endpoint}
				}
			}
			if len(frozen) > 0 {
				ctx = context.WithValue(ctx, mediaRoutesKey{}, frozen)
			}
		}
	}
	return ctx
}

func (a *autopilotRunner) currentSteer() opSteerState {
	if a.op == nil || a.op.ID == "" {
		return opSteerState{}
	}
	st := a.s.loadOpSteer(a.op.ID)
	if st.Note != "" && st.Note != a.lastNote {
		a.lastNote = st.Note
		a.stage("Steering note applied: " + st.Note)
	}
	return st
}

func (a *autopilotRunner) checkSteerPause(nextStage string) (any, bool) {
	if a.op == nil || a.op.ID == "" {
		return nil, false
	}
	st := a.currentSteer()
	if !st.PauseAfterStage {
		return nil, false
	}
	a.s.consumePauseAfterStage(a.op.ID)
	photos := a.collectedScenePhotos()
	refs := a.collectedReferences()
	summary := fmt.Sprintf("Paused cleanly before %s as requested. All work completed so far is saved.", nextStage)
	if st.Note != "" {
		summary += " Note: " + st.Note
	}
	return map[string]any{
		"stage":                 "Paused before " + nextStage,
		"phase":                 "paused",
		"step":                  a.step,
		"total_steps":           a.totalSteps,
		"awaiting_confirmation": true,
		"checkpoint":            "steered_pause",
		"next_stage":            nextStage,
		"steering_note":         st.Note,
		"script_id":             a.body.ScriptID,
		"videos_only":           a.body.VideosOnly,
		"photos":                photos,
		"references":            refs,
		"history":               a.history,
		"summary":               summary,
	}, true
}

func (a *autopilotRunner) completedSceneSet() map[string]bool {
	jobs, _ := a.s.database.ListRenderJobs(a.project)
	done := completedSceneRenders(jobs)
	for sid := range a.s.selectedSceneClipJobs(jobs) {
		done[sid] = true
	}
	return done
}

// run goes through the stages in order and returns the operation's result.
func (a *autopilotRunner) run(ctx context.Context) (any, error) {
	if a.op != nil && a.op.ID != "" {
		defer a.s.clearOpSteer(a.op.ID)
	}
	ctx = a.bindFrozenContext(ctx)

	checkCanceled := func(detail string) (any, error) {
		if ctx.Err() != nil {
			return a.interruptedResult(ctx, detail), context.Canceled
		}
		return nil, nil
	}
	a.reloadScenesFromDB(false)
	var (
		adopted map[string][]string
		stuck   any
		err     error
	)
	if !a.body.JoinOnly {
		adopted, stuck, err = a.askAboutEarlierRequests(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return a.interruptedResult(ctx, "Stopped while checking earlier video requests."), context.Canceled
			}
			return stuck, err
		}
	}
	if res, ce := checkCanceled("Stopped before preparing scripts."); ce != nil {
		return res, ce
	}
	a.reloadScenesFromDB(false)
	if res, paused := a.checkSteerPause("preparing scripts"); paused {
		return res, nil
	}
	if !steerSkipsStep(a.currentSteer(), "scripts") {
		if err = a.fitScripts(ctx, adopted); err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return a.interruptedResult(ctx, "Stopped while fitting scripts."), context.Canceled
			}
			return nil, err
		}
	}
	if res, ce := checkCanceled("Stopped before preparing references."); ce != nil {
		return res, ce
	}
	a.reloadScenesFromDB(false)
	if res, paused := a.checkSteerPause("preparing references"); paused {
		return res, nil
	}
	// Real people become fictional stand-ins before any picture or clip is paid for:
	// video services refuse them (real_people.go).
	// A check that can't run doesn't stop the run: a refusal is still caught after the
	// clips are made (retryRefusedScenes).
	if _, err = a.replaceRealPeople(ctx, false); err != nil && !errors.Is(err, errStandInCheck) {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return a.interruptedResult(ctx, "Stopped during cast safety check."), context.Canceled
		}
		return nil, err
	}
	if !steerSkipsStep(a.currentSteer(), "references") {
		if err = a.makeCharacterPictures(ctx); err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return a.interruptedResult(ctx, "Stopped while generating character reference sheets. Completed pictures are saved."), context.Canceled
			}
			return nil, err
		}
		if err = a.makeReferenceAssets(ctx); err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return a.interruptedResult(ctx, "Stopped while generating scene reference images. Completed pictures are saved."), context.Canceled
			}
			return nil, err
		}
	}
	if !a.body.JoinOnly && !a.body.KeyframesOnly && !steerSkipsStep(a.currentSteer(), "voices") && a.s.voiceAutoLock() {
		a.setPhase("voices", 2, "Locking consistent voices for every character")
		if _, voiceErr := a.s.ensureAutoVoiceLock(ctx, a.project, a.scenes, "", true); voiceErr != nil {
			a.notes.voiceWarning = voiceErr.Error()
		}
	}
	if res, ce := checkCanceled("Stopped before generating scene keyframes. Reference images made so far are saved."); ce != nil {
		return res, ce
	}
	a.reloadScenesFromDB(false)
	if res, paused := a.checkSteerPause("making opening keyframes"); paused {
		return res, nil
	}
	// Keyframes come before the picture check, so it sees them, and before any clip.
	if !steerSkipsStep(a.currentSteer(), "keyframes") {
		if err = a.makeKeyframes(ctx, adopted); err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return a.interruptedResult(ctx, "Stopped while making opening keyframes. Pictures made so far are saved."), context.Canceled
			}
			return nil, err
		}
	}
	if res, ce := checkCanceled("Stopped before picture quality checks. Pictures made so far are saved."); ce != nil {
		return res, ce
	}
	if !steerSkipsStep(a.currentSteer(), "check_pictures") {
		if flagged, err := a.checkPictures(ctx); err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return a.interruptedResult(ctx, "Stopped during picture quality checks. Pictures made so far are saved."), context.Canceled
			}
			return flagged, err
		}
	}
	if res, ce := checkCanceled("Stopped after preparing pictures. No video credits were spent."); ce != nil {
		return res, ce
	}
	if a.body.KeyframesOnly {
		return a.keyframesOnlyResult(ctx), nil
	}
	if a.body.ConfirmVisuals && !a.body.JoinOnly {
		return a.visualsCheckpointResult(ctx), nil
	}
	a.reloadScenesFromDB(false)
	if res, paused := a.checkSteerPause("video rendering"); paused {
		return res, nil
	}
	if !a.body.FullAuto && !a.body.JoinOnly && !a.body.ResyncExport {
		if problem, _ := a.s.autopilotStoryboardProblem(ctx, a.project, a.scenes); problem != "" {
			return nil, fmt.Errorf("%s", problem)
		}
	}
	if a.body.FullAuto && !a.body.JoinOnly && !steerSkipsStep(a.currentSteer(), "sound") {
		// The AI decides the story's sound once, before any clip is made: what each
		// clip's ambience is, and the one music bed the edit lays under the film.
		a.setPhase("sound", 4, "Planning the sound")
		a.s.decideSoundPlan(ctx, a.project, a.body.ScriptID)
	}
	if res, ce := checkCanceled("Stopped before starting scene video renders. No video credits were spent."); ce != nil {
		return res, ce
	}
	var waiting map[string][]string
	if !a.body.JoinOnly {
		var stuck any
		waiting, stuck, err = a.startSceneVideos(ctx, adopted)
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return a.interruptedResult(ctx, "Stopped while starting video renders. Completed renders and pictures are saved."), context.Canceled
			}
			if stuck != nil {
				return stuck, err
			}
			if len(waiting) > 0 {
				if retried, stuck2, err2 := a.retryRefusedScenes(ctx, waiting); retried {
					if err2 != nil {
						return stuck2, err2
					}
					return nil, fmt.Errorf("retried scenes after safety adjustment; run Finish again to continue remaining scenes")
				}
			}
			return nil, err
		}
		if stuck, err := a.waitForSceneVideos(ctx, waiting); err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return a.interruptedResult(ctx, "Stopped while waiting for video renders. Finished clips are saved; submitted jobs keep running in Activity."), context.Canceled
			}
			retried, stuck2, err2 := a.retryRefusedScenes(ctx, waiting)
			if !retried {
				return stuck, err
			}
			if err2 != nil {
				return stuck2, err2
			}
		}
	}
	if res, ce := checkCanceled("Stopped after scene videos completed. Clips are saved."); ce != nil {
		return res, ce
	}
	a.reloadScenesFromDB(a.body.ResyncExport)
	if res, paused := a.checkSteerPause("clip checks and export"); paused {
		return res, nil
	}
	if !a.body.JoinOnly && a.body.FullAuto && !steerSkipsStep(a.currentSteer(), "check_clips") {
		a.setPhase("check_clips", 6, "Checking every clip: its pictures, and its speech when it has its own sound")
	}
	if !a.body.JoinOnly && !steerSkipsStep(a.currentSteer(), "check_clips") {
		if flagged := a.checkClips(ctx); len(flagged) > 0 {
			if res, ce := checkCanceled("Stopped during clip review. Clips are saved."); ce != nil {
				return res, ce
			}
			flagged, stuck, err := a.retryClipSpeech(ctx, flagged)
			if err != nil {
				if errors.Is(err, context.Canceled) || ctx.Err() != nil {
					return a.interruptedResult(ctx, "Stopped during automatic speech repair."), context.Canceled
				}
				return stuck, err
			}
			if len(flagged) > 0 {
				flagged, stuck, err = a.retryClipVisual(ctx, flagged)
				if err != nil {
					if errors.Is(err, context.Canceled) || ctx.Err() != nil {
						return a.interruptedResult(ctx, "Stopped during automatic visual retry."), context.Canceled
					}
					return stuck, err
				}
			}
			if len(flagged) > 0 {
				// The clips that passed are approved now; the flagged ones wait for the user.
				_, _ = a.approveRunClips() // a failed approval is shown by Approve all later
				result := a.clipReviewResult(flagged)
				result["approval"] = a.notes.approval
				result["history"] = a.history
				result["summary"] = a.summary(false) + " The final video was not rendered: the clips listed need your review first."
				return result, nil
			}
		}
	}
	if res, ce := checkCanceled("Stopped before approving clips. Rendered clips are saved."); ce != nil {
		return res, ce
	}
	a.reloadScenesFromDB(a.body.ResyncExport)
	if len(a.scenes) == 0 {
		return nil, fmt.Errorf("no scenes left in run")
	}
	report, err := a.approveRunClips()
	if err != nil {
		return nil, fmt.Errorf("couldn't approve the clips: %w", err)
	}
	if a.body.VideosOnly {
		result := a.videosOnlyResult(waiting)
		result["approval"], result["summary"], result["history"] = report, a.summary(false), a.history
		if a.notes.voiceWarning != "" {
			result["voice_warning"] = a.notes.voiceWarning
		}
		return result, nil
	}
	if len(report.Skipped) > 0 {
		result := map[string]any{"stage": "Needs your review", "needs_review": true, "script_id": a.body.ScriptID, "approval": report, "history": a.history, "summary": a.summary(false) + " The final video was not rendered."}
		if a.notes.voiceWarning != "" {
			result["voice_warning"] = a.notes.voiceWarning
		}
		return result, nil
	}
	if a.body.ConfirmExport && !a.body.JoinOnly {
		return a.exportCheckpointResult(ctx, report), nil
	}
	if res, paused := a.checkSteerPause("final export"); paused {
		return res, nil
	}
	if res, ce := checkCanceled("Stopped before joining and exporting. Approved clips are saved."); ce != nil {
		return res, ce
	}
	res, err := a.joinAndExport(ctx)
	if err != nil && (errors.Is(err, context.Canceled) || ctx.Err() != nil) {
		return a.interruptedResult(ctx, "Stopped during final join/export. Approved scene clips are saved."), context.Canceled
	}
	if m, ok := res.(map[string]any); ok {
		if a.notes.voiceWarning != "" {
			m["voice_warning"] = a.notes.voiceWarning
		}
		m["history"] = a.history
	}
	return res, err
}

// askAboutEarlierRequests is step 1. An earlier request with no answer blocks its scene.
// Ask the service about each one first (free), so the run stops before spending anything
// if one stays unanswered. It returns, by scene id, the jobs the service turned out to
// have; a scene that stays unanswered ends the run with stuckScene's result.
func (a *autopilotRunner) askAboutEarlierRequests(ctx context.Context) (map[string][]string, any, error) {
	scenes := a.scenes
	adopted := map[string][]string{} // scene id → jobs the service turned out to have
	jobs, _ := a.s.database.ListRenderJobs(a.project)
	for i := range scenes {
		for j := range jobs {
			if job := &jobs[j]; job.SceneID != nil && *job.SceneID == scenes[i].ID && job.Status == models.StatusReconciliationRequired {
				a.stage("Asking " + videoServiceLabel(job.Provider) + " about an earlier request for " + scenes[i].Title)
				switch check := a.s.checkUncertainRender(ctx, job); check.Outcome {
				case "found":
					adopted[scenes[i].ID] = append(adopted[scenes[i].ID], job.ID)
				case "unknown":
					stuck, err := stuckScene(scenes[i].Title, check)
					return nil, stuck, err
				}
			}
		}
	}
	return adopted, nil, nil
}

// fitScripts is Full auto's speech check, before anything is paid for: a scene whose
// clips speak and have more speech than they can hold gets Fit script to clips (one turn
// of the local AI session) and is checked again. A scene that still cannot say its
// lines in time stops the run. Runs started by a click elsewhere were confirmed with the
// warning in view, so they go ahead.
func (a *autopilotRunner) fitScripts(ctx context.Context, adopted map[string][]string) error {
	if !a.body.FullAuto || a.body.JoinOnly {
		return nil
	}
	for i := range a.scenes {
		if err := ctx.Err(); err != nil {
			return err
		}
		scene := &a.scenes[i]
		if len(adopted[scene.ID]) > 0 {
			continue // the service already has this scene's video
		}
		plan, err := a.s.sceneProductionPlan(ctx, scene)
		if err != nil || plan.speechWontFit() == "" || plan.Calls == 0 {
			continue // a plan problem is reported when the video is started; made clips are kept
		}
		if err = a.sameProject(); err != nil {
			return err
		}
		a.setPhase("scripts", 1, "Fitting the script of "+scene.Title+" to its clips")
		if _, err = a.s.fitSceneScript(ctx, scene); err != nil {
			return fmt.Errorf("“%s” has more speech than its clips can hold, and fitting the script failed: %w. Shorten its lines in the spoken script, then ask me again", scene.Title, err)
		}
		if plan, err = a.s.sceneProductionPlan(ctx, scene); err == nil && plan.speechWontFit() != "" {
			return fmt.Errorf("“%s” still has more speech than its clip can hold after fitting the script (%s). Shorten its lines in the spoken script, then ask me again; no video was paid for", scene.Title, plan.speechWontFit())
		}
	}
	return nil
}

// makeCharacterPictures is step 2, only when the run asks for it: the cast of the scenes
// gets every missing reference picture in one batch, so the videos keep each character's
// look. A picture that cannot be made stops the run before any video is paid for; the
// pictures that were made are kept, so running again only makes the rest.
func (a *autopilotRunner) makeCharacterPictures(ctx context.Context) error {
	if (!a.body.CharacterPictures && !a.body.ConfirmVisuals) || a.body.JoinOnly {
		return nil
	}
	var doneMap map[string]bool
	if a.body.ResyncExport && len(a.body.SceneIDs) == 0 {
		doneMap = a.completedSceneSet()
	}
	cast := map[string]bool{}
	for _, scene := range a.scenes {
		if doneMap[scene.ID] {
			continue
		}
		for _, id := range models.IDList(scene.CharacterIDsJSON) {
			cast[id] = true
		}
	}
	missing, err := a.s.sheetCharacters(a.project, nil)
	if err != nil {
		return err
	}
	chars := []models.Character{}
	for _, c := range missing {
		if cast[c.ID] {
			chars = append(chars, c)
		}
	}
	if len(chars) == 0 {
		return nil
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = a.sameProject(); err != nil {
		return err
	}
	if problem := a.s.characterSheetProblem(ctx); problem != "" {
		return fmt.Errorf("couldn't make the character pictures: %s", problem)
	}
	a.setPhase("references", 2, fmt.Sprintf("Making reference pictures for %d characters", len(chars)))
	batch := a.s.makeCharacterSheets(ctx, chars, false, "", func(done, total int) {
		a.setPhase("references", 2, fmt.Sprintf("Making character reference pictures: %d of %d done", done, total))
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err = failedSheetsError(batch.Failed); err != nil {
		return fmt.Errorf("%w. The other pictures are saved; ask me again to carry on", err)
	}
	return nil
}

// makeReferenceAssets ensures scenes that lack a reusable location/prop reference image
// plan and generate them before keyframes or reference-mode video rendering.
func (a *autopilotRunner) makeReferenceAssets(ctx context.Context) error {
	if !a.body.ReferenceAssets || a.body.JoinOnly {
		return nil
	}
	if a.s.localTextProblem(ctx, "plan scene reference assets") != "" || a.s.referenceImageProblem(ctx) != "" {
		return nil
	}
	var doneMap map[string]bool
	if a.body.ResyncExport && len(a.body.SceneIDs) == 0 {
		doneMap = a.completedSceneSet()
	}
	for i := range a.scenes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := a.sameProject(); err != nil {
			return err
		}
		sc := &a.scenes[i]
		if doneMap[sc.ID] {
			continue
		}
		hasLocation := false
		for _, id := range a.s.sceneBoundAssets(sc) {
			if asset, err := a.s.database.GetAsset(id); err == nil && isLocationType(asset.Type) && models.ReferenceApproved(asset.MetadataJSON) {
				if _, e := a.s.imageURL(asset); e == nil {
					hasLocation = true
					break
				}
			}
		}
		if hasLocation {
			continue
		}
		a.setPhase("references", 2, fmt.Sprintf("Planning location & prop references for “%s”", sc.Title))
		plan, err := a.s.planAssets(ctx, sc, a.s.sceneVisualStyle(sc), 2)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		if len(plan.Assets) == 0 {
			continue
		}
		a.setPhase("references", 2, fmt.Sprintf("Making reference images for “%s”", sc.Title))
		made, err := a.s.materializeStoryAssets(ctx, sc, plan)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("couldn't make reference images for “%s”: %w. Pictures made so far are kept", sc.Title, err)
		}
		a.notes.referenceAssetsMade += len(made)
	}
	return nil
}

// startSceneVideos is step 3. Start every scene that has no finished video yet. The
// video service makes them side by side while the run moves on to the next scene. It
// returns the job ids to wait on, by scene id.
func (a *autopilotRunner) startSceneVideos(ctx context.Context, adopted map[string][]string) (map[string][]string, any, error) {
	scenes := a.scenes
	waiting := map[string][]string{} // scene id → job ids
	var doneMap map[string]bool
	if a.body.ResyncExport && len(a.body.SceneIDs) == 0 {
		doneMap = a.completedSceneSet()
	}
	for i := range scenes {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		scene := &scenes[i]
		if err := a.sameProject(); err != nil {
			return nil, nil, err
		}
		if a.body.ResyncExport && len(a.body.SceneIDs) == 0 && len(adopted[scene.ID]) == 0 && doneMap[scene.ID] {
			continue
		}
		if a.s.soundMode(a.project) == soundVoiceFirst && len(adopted[scene.ID]) == 0 {
			// Voice first: the scene's speech is made before its clips, which lip-sync to it.
			a.setPhase("rendering", 5, fmt.Sprintf("Making the voice tracks %d of %d: %s", i+1, len(scenes), scene.Title))
			if _, err := a.s.sceneVoiceTracks(ctx, scene, true); err != nil {
				return nil, nil, fmt.Errorf("couldn't make the voice tracks for %s: %w", scene.Title, err)
			}
		}
		plan, e := a.s.sceneProductionPlan(ctx, scene)
		if e != nil {
			return nil, nil, fmt.Errorf("%s isn't ready for video: %w", scene.Title, e)
		}
		if plan.ChainPending && i > 0 {
			if prev := a.s.previousStoryScene(scene); prev != nil && len(waiting[prev.ID]) > 0 {
				a.setPhase("rendering", 5, fmt.Sprintf("Waiting for “%s” to finish so “%s” continues smoothly", prev.Title, scene.Title))
				prevWait := map[string][]string{prev.ID: waiting[prev.ID]}
				if stuck, err := a.waitForSceneVideos(ctx, prevWait); err != nil {
					if errors.Is(err, context.Canceled) || ctx.Err() != nil {
						return waiting, nil, context.Canceled
					}
					retried, stuck2, err2 := a.retryRefusedScenes(ctx, prevWait)
					if !retried {
						return waiting, stuck, err
					}
					if err2 != nil {
						return waiting, stuck2, err2
					}
					waiting[prev.ID] = prevWait[prev.ID]
				}
				plan, e = a.s.sceneProductionPlan(ctx, scene)
				if e != nil {
					return nil, nil, fmt.Errorf("%s isn't ready for video: %w", scene.Title, e)
				}
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		a.setPhase("rendering", 5, fmt.Sprintf("Making video %d of %d: %s", i+1, len(scenes), scene.Title))
		if plan.Blocked != "" && len(adopted[scene.ID]) > 0 {
			waiting[scene.ID] = adopted[scene.ID] // the service already has this scene's video
			continue
		}
		if plan.Blocked != "" {
			return nil, nil, fmt.Errorf("%s isn't ready for video: %s", scene.Title, plan.Blocked)
		}
		spend := productionSpend(plan, false)
		calls, seconds, storyboards := spend.Calls, spend.Seconds, spend.Storyboards
		jobs, err := a.s.startRenderScene(ctx, scene.ID, renderSceneOptions{
			ConfirmedPlanID:          plan.ID,
			ConfirmedCalls:           &calls,
			ConfirmedSeconds:         &seconds,
			ConfirmedStoryboardCalls: &storyboards,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("couldn't start the video for %s: %w", scene.Title, err)
		}
		waiting[scene.ID] = jobs
	}
	return waiting, nil, nil
}

func (a *autopilotRunner) keyframesOnlyResult(ctx context.Context) map[string]any {
	return map[string]any{
		"stage":          "Scene photos ready",
		"phase":          "keyframes",
		"step":           a.step,
		"total_steps":    a.totalSteps,
		"keyframes_only": true,
		"script_id":      a.body.ScriptID,
		"photos":         a.collectedScenePhotos(),
		"references":     a.collectedReferences(),
		"history":        a.history,
		"summary":        a.keyframesSummary(),
	}
}

func (a *autopilotRunner) visualsCheckpointResult(ctx context.Context) map[string]any {
	photos := a.collectedScenePhotos()
	refs := a.collectedReferences()
	return map[string]any{
		"stage":                 "Waiting for your confirmation",
		"phase":                 "confirm_visuals",
		"step":                  a.totalSteps,
		"total_steps":           a.totalSteps,
		"awaiting_confirmation": true,
		"checkpoint":            "visuals_ready",
		"script_id":             a.body.ScriptID,
		"videos_only":           a.body.VideosOnly,
		"photos":                photos,
		"references":            refs,
		"history":               a.history,
		"summary":               fmt.Sprintf("Reference images (%d) and scene visuals (%d) are ready. Review and confirm before spending video credits.", len(refs), len(photos)),
	}
}

func (a *autopilotRunner) exportCheckpointResult(ctx context.Context, report clipApprovalReport) map[string]any {
	jobs, _ := a.s.database.ListRenderJobs(a.project)
	current := a.s.selectedSceneClipJobs(jobs)
	clips := []map[string]any{}
	for _, sc := range a.scenes {
		for _, j := range current[sc.ID] {
			outs, _ := a.s.database.ListOutputsForJob(j.ID)
			if chosen := preferredOutput(outs); chosen != nil {
				clips = append(clips, map[string]any{
					"scene_id":   sc.ID,
					"title":      sc.Title,
					"output_id":  chosen.ID,
					"video_path": chosen.VideoPath,
				})
			}
		}
	}
	res := map[string]any{
		"stage":                 "Waiting for final export confirmation",
		"phase":                 "confirm_export",
		"step":                  a.step,
		"total_steps":           a.totalSteps,
		"awaiting_confirmation": true,
		"checkpoint":            "clips_ready",
		"script_id":             a.body.ScriptID,
		"clips":                 clips,
		"approval":              report,
		"history":               a.history,
		"summary":               a.summary(false) + " Confirm when ready to join and export the final video.",
	}
	if a.notes.voiceWarning != "" {
		res["voice_warning"] = a.notes.voiceWarning
	}
	return res
}

func (a *autopilotRunner) keyframesSummary() string {
	n := len(a.scenes)
	parts := []string{fmt.Sprintf("Prepared scene photos for %d scene%s", n, pluralS(n))}
	if a.notes.referenceAssetsMade > 0 {
		parts = append(parts, fmt.Sprintf("generated %d location/prop reference%s", a.notes.referenceAssetsMade, pluralS(a.notes.referenceAssetsMade)))
	}
	if a.notes.keyframesMade > 0 {
		parts = append(parts, fmt.Sprintf("generated %d new photo%s", a.notes.keyframesMade, pluralS(a.notes.keyframesMade)))
	}
	if a.notes.keyframesReused > 0 {
		parts = append(parts, fmt.Sprintf("reused %d existing photo%s", a.notes.keyframesReused, pluralS(a.notes.keyframesReused)))
	}
	return strings.Join(parts, ", ") + "; no video credits were spent."
}

// waitForSceneVideos is step 4. Wait for the video service. A request that loses its
// answer is asked about again.
func (a *autopilotRunner) waitForSceneVideos(ctx context.Context, waiting map[string][]string) (any, error) {
	for {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, context.Canceled
			}
			return nil, fmt.Errorf("the video service is taking too long; your clips keep rendering. Ask me again in a few minutes")
		}
		pending, done, stuck, err := a.countSceneVideos(ctx, waiting)
		if err != nil {
			return stuck, err
		}
		if pending == 0 {
			return nil, nil
		}
		a.setPhase("rendering", 5, fmt.Sprintf("Waiting for the video service: %d of %d clips done", done, done+pending))
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, context.Canceled
			}
			return nil, fmt.Errorf("the video service is taking too long; your clips keep rendering. Ask me again in a few minutes")
		case <-time.After(autopilotPoll):
		}
	}
}

// countSceneVideos looks at every started job once and counts the clips still being
// made and those finished. Sibling clips are allowed to finish before reporting failures.
func (a *autopilotRunner) countSceneVideos(ctx context.Context, waiting map[string][]string) (pending, done int, stuck any, err error) {
	scenes := a.scenes
	var firstStuck any
	var firstStuckErr error
	var failures []string
	for i := range scenes {
		for _, id := range waiting[scenes[i].ID] {
			job, e := a.s.database.GetRenderJob(id)
			if e != nil {
				return 0, 0, nil, e
			}
			if job.Status == models.StatusReconciliationRequired {
				if check := a.s.checkUncertainRender(ctx, job); check.Outcome == "unknown" {
					if firstStuckErr == nil {
						firstStuck, firstStuckErr = stuckScene(scenes[i].Title, check)
					}
					continue
				}
				job, _ = a.s.database.GetRenderJob(id)
			}
			switch job.Status {
			case models.StatusSucceeded:
				done++
			case models.StatusFailed, models.StatusCanceled, models.StatusReconciliationRequired:
				detail := friendlyFailure(*job)
				if job.Error != nil {
					if rawErr := strings.TrimSpace(*job.Error); rawErr != "" {
						if len(rawErr) > 240 {
							rawErr = rawErr[:240] + "..."
						}
						if !strings.Contains(detail, rawErr) {
							detail += " (" + rawErr + ")"
						}
					}
				}
				failures = append(failures, fmt.Sprintf("the video for %s didn't finish. %s", scenes[i].Title, detail))
			default:
				pending++
			}
		}
	}
	if pending > 0 {
		return pending, done, nil, nil
	}
	if firstStuckErr != nil {
		return 0, done, firstStuck, firstStuckErr
	}
	if len(failures) > 0 {
		return 0, done, nil, fmt.Errorf("%s", strings.Join(failures, "; "))
	}
	return 0, done, nil, nil
}

// videosOnlyResult is how a videos-only run ends once the scene videos are made.
func (a *autopilotRunner) videosOnlyResult(waiting map[string][]string) map[string]any {
	ids, titles, jobIDs := []string{}, []string{}, []string{}
	for _, scene := range a.scenes {
		ids, titles = append(ids, scene.ID), append(titles, scene.Title)
		jobIDs = append(jobIDs, waiting[scene.ID]...)
	}
	return map[string]any{"stage": "Done", "videos_only": true, "script_id": a.body.ScriptID, "scene_ids": ids, "scene_titles": titles, "job_ids": jobIDs, "scene_count": len(a.scenes)}
}

// joinAndExport is step 5. Put the clips in story order, caption them, save and export.
func (a *autopilotRunner) joinAndExport(ctx context.Context) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := a.sameProject(); err != nil {
		return nil, err
	}
	prepStep, exportStep := 7, 7
	if a.body.JoinOnly {
		prepStep, exportStep = 1, 2
	}
	a.setPhase("exporting", prepStep, "Putting the scenes together in story order, with captions from the script")
	revision, err := a.saveCaptionedComposition(ctx)
	if err != nil {
		return nil, err
	}
	if res, paused := a.checkSteerPause("AI editing"); paused {
		return res, nil
	}
	var aiEdit map[string]any
	if (a.body.FullAuto || a.body.AIEdit) && !steerSkipsStep(a.currentSteer(), "ai_edit") {
		revision, aiEdit = a.aiEditOnce(ctx, revision)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if res, paused := a.checkSteerPause("final export"); paused {
		return res, nil
	}
	a.setPhase("exporting", exportStep, "Exporting the final video from the approved clips")
	exported, err := a.s.runComposition(ctx, a.project, revision, "render", revision)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("the scenes are ready but the export failed (%s). Open Edit video and press Export", err.Error())
	}
	assetURL, _ := exported["asset_url"].(string)
	if assetURL == "" {
		return nil, fmt.Errorf("the scenes are ready but the export failed (render produced no output). Open Edit video and press Export")
	}
	result := map[string]any{"stage": "Done", "script_id": a.body.ScriptID, "revision": revision, "video_url": assetURL, "scene_count": len(a.scenes), "summary": a.summary(true)}
	if a.notes.approval != nil {
		result["approval"] = a.notes.approval
	}
	if aiEdit != nil {
		result["ai_edit"] = aiEdit
	}
	if len(a.uncaptioned) > 0 {
		result["uncaptioned_lines"] = a.uncaptioned
	}
	if asset, ok := exported["asset"].(*models.Asset); ok && asset != nil {
		result["asset_id"] = asset.ID
	}
	return result, nil
}

// aiEditOnce runs the delegated AI editor subagent (ai_edit.go) once after clips finish:
// a fresh local session edits the joined film with vendored HyperFrames & videoflow-editor
// skills. Its proposal is kept only when every check passed (speech whole, captions on their
// heard times, media and length within bounds); otherwise the joined edit is exported as it
// is. It returns the revision to export and what happened. Without a local session it is skipped.
func (a *autopilotRunner) aiEditOnce(ctx context.Context, revision string) (string, map[string]any) {
	session, err := a.s.directorSession(ctx)
	if err == nil {
		_, err = a.s.directorRunner.Available(session.Engine)
	}
	if err != nil {
		return revision, map[string]any{"status": "skipped", "reason": err.Error()}
	}
	a.stage("Delegating to AI editor subagent (HyperFrames & earshot skills)")
	steerNote := strings.TrimSpace(a.currentSteer().Note)
	decidedBy := "auto"
	if a.body.FullAuto {
		decidedBy = "full_auto"
	}
	result, err := a.s.runAIEdit(ctx, a.project, a.body.ScriptID, "", aiEditRequest{
		Revision:    revision,
		AutoAccept:  true,
		Instruction: steerNote,
		DecidedBy:   decidedBy,
		OnStage: func(st string, skills, tools []string) {
			a.stage("AI editor: " + st)
		},
	})
	note := map[string]any{"status": result.Status, "base_revision": revision, "summary": result.Summary, "reasons": result.Reasons}
	if result.OpID != "" {
		note["op_id"] = result.OpID
	}
	if len(result.Warnings) > 0 {
		note["warnings"] = result.Warnings
	}
	if result.Engine != "" {
		note["engine"] = result.Engine
	}
	if len(result.Skills) > 0 {
		note["skills"] = result.Skills
	}
	if len(result.Tools) > 0 {
		note["tools"] = result.Tools
	}
	if result.Diff != nil {
		note["changes"] = result.Diff.Lines
	}
	if err != nil {
		if result.Status == "" {
			note["status"] = "failed"
		}
		note["reason"] = err.Error()
		return revision, note
	}
	if result.Status == aiEditAccepted {
		note["revision"] = result.Revision
		return result.Revision, note
	}
	return revision, note
}

// saveCaptionedComposition lines the story's clips up, adds captions from the script
// when they can be made, and saves the edit. It returns the saved revision.
func (a *autopilotRunner) saveCaptionedComposition(ctx context.Context) (string, error) {
	if !a.body.JoinOnly {
		if plan, _ := a.s.storySound(ctx, a.project, a.body.ScriptID); plan.Music.Mode == musicBed && plan.Music.Source == "" {
			a.stage("Making the music")
			a.s.ensureMusicBed(ctx, a.project, a.body.ScriptID)
		}
	}
	var onlyScenes map[string]bool
	if len(a.scenes) > 0 && a.op != nil && a.op.ID != "" {
		if len(a.s.loadOpSteer(a.op.ID).SkipSceneIDs) > 0 {
			onlyScenes = make(map[string]bool, len(a.scenes))
			for _, sc := range a.scenes {
				onlyScenes[sc.ID] = true
			}
		}
	}
	manifest, _, err := a.s.buildScriptCompositionDraftForScenes(ctx, a.project, a.body.ScriptID, onlyScenes)
	if err != nil {
		return "", fmt.Errorf("couldn't line up the scenes: %w", err)
	}
	captions := a.s.scriptCaptions(ctx, a.project, manifest.Clips, manifest.Audio, true)
	if len(captions.Captions) > 0 {
		manifest.Captions = captions.Captions
	}
	// A line not heard in the film is never captioned; say which and why.
	a.uncaptioned = captions.Dropped
	if n := len(captions.Dropped); n > 0 {
		d := captions.Dropped[0]
		a.stage(fmt.Sprintf("Captioning only what is heard: %d script line%s left without a caption (“%s”: %s)", n, map[bool]string{true: "", false: "s"}[n == 1], clip(d["text"], 60), d["reason"]))
	}
	// Captions listened to the clips; the bed ducks at the times they were heard.
	manifest, _ = a.s.scoreStory(ctx, a.project, a.body.ScriptID, manifest)
	saved, _, err := a.s.saveComposition(ctx, a.project, manifest)
	if err != nil || saved.Revision == "" {
		return "", fmt.Errorf("couldn't save the edit: %v", err)
	}
	return saved.Revision, nil
}
