package api

import (
	"context"
	"fmt"
	"github.com/go-chi/chi/v5"
	"math"
	"net/http"
	"sort"
	"videoflow-go/internal/composition"
	"videoflow-go/internal/models"
)

// Builds an unsaved local edit only; reading a draft never generates or exports media.
func (s *Server) sceneCompositionDraft(ctx context.Context, scene *models.Scene) (composition.Manifest, error) {
	m := composition.Manifest{Version: 1, Width: 720, Height: 1280, FPS: 24, Duration: float64(scene.Duration), CaptionStyle: "default", Clips: []composition.Clip{}, Audio: []composition.Clip{}, Captions: []composition.Cue{}}
	switch scene.AspectRatio {
	case "16:9":
		m.Width, m.Height = 1280, 720
	case "1:1":
		m.Width, m.Height = 720, 720
	case "4:3":
		m.Width, m.Height = 960, 720
	case "3:4":
		m.Width, m.Height = 720, 960
	case "21:9":
		m.Width, m.Height = 1680, 720
	}
	if sceneBrief(scene).Resolution == "480p" {
		m.Width = int(math.Round(float64(m.Width)*480/720/2)) * 2
		m.Height = int(math.Round(float64(m.Height)*480/720/2)) * 2
	}
	paths, _, err := s.compositionSources(*scene.ProjectID)
	if err != nil {
		return m, err
	}
	jobs, err := s.database.ListRenderJobs(*scene.ProjectID)
	if err != nil {
		return m, err
	}
	plan, e := s.sceneProductionPlan(ctx, scene)
	selected := []struct {
		job  models.RenderJob
		unit renderUnit
	}{}
	if e == nil {
		jobIDs := make([]string, 0, len(jobs))
		hasPlan := false
		for _, job := range jobs {
			if job.SceneID != nil && *job.SceneID == scene.ID {
				jobIDs = append(jobIDs, job.ID)
				u := renderRequestUnit(job.RequestJSON)
				if u.Key != "" {
					hasPlan = true
				}
			}
		}
		byJob, _ := s.database.ListOutputsByJobIDs(jobIDs)
		jobHasSelected := func(jobID string) bool {
			for _, o := range byJob[jobID] {
				if o.Selected {
					return true
				}
			}
			return false
		}
		// Check if user explicitly selected an alternate take outside the active plan.
		activeHasSelected := false
		for _, unit := range plan.Units {
			for _, job := range jobs {
				if job.SceneID != nil && *job.SceneID == scene.ID && job.Status == models.StatusSucceeded && renderRequestUnit(job.RequestJSON).Key == unit.Key && jobHasSelected(job.ID) {
					activeHasSelected = true
					break
				}
			}
		}
		selectedFallbackUsed := false
		if !activeHasSelected {
			if selJobs := s.selectedSceneClipJobs(jobs)[scene.ID]; len(selJobs) > 0 {
				for _, j := range selJobs {
					if jobHasSelected(j.ID) {
						selectedFallbackUsed = true
						break
					}
				}
				if selectedFallbackUsed {
					for i, j := range selJobs {
						_, unit, single, _ := scenePlanUnit(j)
						if single {
							unit = renderUnit{Index: i, Length: scene.Duration}
						}
						selected = append(selected, struct {
							job  models.RenderJob
							unit renderUnit
						}{j, unit})
					}
				}
			}
		}
		if !selectedFallbackUsed {
			for _, unit := range plan.Units {
				var chosenJob *models.RenderJob
				for _, job := range jobs {
					if job.SceneID == nil || *job.SceneID != scene.ID || job.Status != models.StatusSucceeded {
						continue
					}
					u := renderRequestUnit(job.RequestJSON)
					if u.Key == unit.Key {
						if chosenJob == nil {
							jCopy := job
							chosenJob = &jCopy
						}
						if jobHasSelected(job.ID) {
							jCopy := job
							chosenJob = &jCopy
							break
						}
					}
				}
				if chosenJob != nil {
					selected = append(selected, struct {
						job  models.RenderJob
						unit renderUnit
					}{*chosenJob, unit})
				} else if hasPlan {
					// The scene changed after it was rendered. Edit the chosen/latest finished take
					// instead of refusing; the Story view already says a new render is suggested.
					selected = s.selectedCompleteScenePlan(jobs, scene.ID)
					break
				}
			}
		}
	}
	if len(selected) == 0 {
		selected = s.selectedCompleteScenePlan(jobs, scene.ID)
	}
	// Legacy whole-scene versions are alternatives: load selected or latest, never concatenate them.
	if len(selected) == 0 {
		var chosen *models.RenderJob
		for _, job := range jobs {
			if job.SceneID != nil && *job.SceneID == scene.ID && job.ShotID == nil && job.Status == models.StatusSucceeded && renderRequestUnit(job.RequestJSON).Key == "" {
				if chosen == nil {
					jCopy := job
					chosen = &jCopy
				}
				outs, _ := s.database.ListOutputsForJob(job.ID)
				if sel := preferredOutput(outs); sel != nil && sel.Selected {
					jCopy := job
					chosen = &jCopy
					break
				}
			}
		}
		if chosen != nil {
			selected = append(selected, struct {
				job  models.RenderJob
				unit renderUnit
			}{*chosen, renderUnit{Length: scene.Duration}})
		}
	}
	if len(selected) == 0 {
		return m, fmt.Errorf("no completed matching scene videos; render the scene before assembling")
	}
	timelineCursor := 0.0
	for i, item := range selected {
		outputs, err := s.database.ListOutputsForJob(item.job.ID)
		if err != nil {
			return m, err
		}
		chosenOut := preferredOutput(outputs)
		if chosenOut == nil {
			return m, fmt.Errorf("saved output is missing for clip %d", item.unit.Index+1)
		}
		source := "output-" + chosenOut.ID
		path, ok := paths[source]
		if !ok {
			return m, fmt.Errorf("clip source is unavailable in this project")
		}
		duration, w, h, audio, err := composition.Probe(ctx, path)
		if err != nil {
			return m, err
		}
		if duration+0.05 < float64(item.unit.Length) {
			return m, fmt.Errorf("clip %d is shorter than its planned edit length; trim or replace it manually", item.unit.Index+1)
		}
		clipStart := float64(item.unit.Start)
		if i > 0 && timelineCursor > clipStart {
			clipStart = timelineCursor
		}
		clipLen := float64(item.unit.Length)
		if duration > clipLen+0.02 {
			if saved := savedHearing(chosenOut.QAJSON, chosenOut.VideoPath); saved != nil && len(saved.Words) > 0 {
				if lastEnd := saved.Words[len(saved.Words)-1].End; lastEnd > clipLen-0.35 {
					clipLen = round3(math.Min(duration, lastEnd+0.4))
				}
			}
		}
		clip := composition.Clip{ID: fmt.Sprintf("clip-%s-%d", scene.ID, item.unit.Index), AssetID: source, Start: round3(clipStart), Duration: clipLen, OriginalDuration: duration, Speed: 1, HasAudio: audio, Width: w, Height: h}
		// A voice-first clip was lip-synced to its dialogue track: the track is its sound and
		// the clip's own sound is muted, so the voices are never heard twice.
		if track, seconds := s.voiceTrackOfJob(item.job); track != nil {
			if full, ok := paths[track.ID]; ok {
				if seconds <= 0 {
					seconds, _, _, _, _ = composition.Probe(ctx, full)
				}
				clip.Muted = true
				m.Audio = append(m.Audio, composition.Clip{ID: "voice-" + clip.ID, AssetID: track.ID, Start: clip.Start, Duration: math.Min(seconds, clip.Duration), OriginalDuration: seconds, Speed: 1, HasAudio: true})
			}
		}
		m.Clips = append(m.Clips, clip)
		timelineCursor = round3(clip.Start + clip.Duration)
	}
	if timelineCursor > m.Duration {
		m.Duration = timelineCursor
	}
	return m, nil
}

// selectedCompleteScenePlan returns the render plan of a scene honoring any selected take
// first, otherwise the newest render plan whose clips all finished, in clip order.
func (s *Server) selectedCompleteScenePlan(jobs []models.RenderJob, sceneID string) []struct {
	job  models.RenderJob
	unit renderUnit
} {
	type item = struct {
		job  models.RenderJob
		unit renderUnit
	}
	sel := s.selectedSceneClipJobs(jobs)[sceneID]
	if len(sel) > 0 {
		sceneDur := 0
		if sc, gerr := s.database.GetScene(sceneID); gerr == nil && sc.Duration > 0 {
			sceneDur = sc.Duration
		} else if shs, serr := s.database.ListShots(sceneID); serr == nil {
			for _, sh := range shs {
				sceneDur += sh.Duration
			}
		}
		out := make([]item, 0, len(sel))
		for i, j := range sel {
			_, u, single, _ := scenePlanUnit(j)
			if single {
				u = renderUnit{Index: i, Length: sceneDur}
			}
			out = append(out, item{j, u})
		}
		return out
	}
	return latestCompleteScenePlan(jobs, sceneID)
}

// latestCompleteScenePlan returns the newest render plan of a scene whose clips all
// finished, in clip order. Jobs are listed newest first.
func latestCompleteScenePlan(jobs []models.RenderJob, sceneID string) []struct {
	job  models.RenderJob
	unit renderUnit
} {
	type item = struct {
		job  models.RenderJob
		unit renderUnit
	}
	plans := map[string][]item{}
	order := []string{}
	for _, job := range jobs {
		if job.SceneID == nil || *job.SceneID != sceneID {
			continue
		}
		plan, unit, single, ok := scenePlanUnit(job)
		if !ok || single {
			continue
		}
		if _, seen := plans[plan]; !seen {
			order = append(order, plan)
		}
		plans[plan] = append(plans[plan], item{job, unit})
	}
	for _, plan := range order {
		items, byIndex := plans[plan], map[int]item{}
		for _, it := range items {
			if _, dup := byIndex[it.unit.Index]; !dup { // newest take of each clip
				byIndex[it.unit.Index] = it
			}
		}
		count := items[0].unit.Count
		if len(byIndex) != count {
			continue
		}
		out := make([]item, 0, count)
		for i := 0; i < count; i++ {
			it, ok := byIndex[i]
			if !ok {
				break
			}
			out = append(out, it)
		}
		if len(out) == count {
			return out
		}
	}
	return nil
}

func (s *Server) handleSceneCompositionDraft(w http.ResponseWriter, r *http.Request) {
	scene, ok := s.productionScene(w, r)
	if !ok {
		return
	}
	draft, err := s.sceneCompositionDraft(r.Context(), scene)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	writeJSON(w, 200, draft)
}
func (s *Server) buildScriptCompositionDraft(ctx context.Context, project, scriptID string) (composition.Manifest, int, error) {
	return s.buildScriptCompositionDraftForScenes(ctx, project, scriptID, nil)
}

func (s *Server) buildScriptCompositionDraftForScenes(ctx context.Context, project, scriptID string, onlySceneIDs map[string]bool) (composition.Manifest, int, error) {
	scripts, e := s.database.ListScripts(project)
	var script *models.Script
	if e == nil {
		for i := range scripts {
			if scripts[i].ID == scriptID {
				script = &scripts[i]
				break
			}
		}
	}
	if script == nil {
		return composition.Manifest{}, 404, fmt.Errorf("story is not in the active project")
	}
	scenes, err := s.database.ListScenes(project)
	if err != nil {
		return composition.Manifest{}, 500, err
	}
	sort.SliceStable(scenes, func(i, j int) bool { return scenes[i].SceneOrder < scenes[j].SceneOrder })
	var result composition.Manifest
	for i := range scenes {
		scene := &scenes[i]
		if scene.ScriptID == nil || *scene.ScriptID != script.ID {
			continue
		}
		if onlySceneIDs != nil && !onlySceneIDs[scene.ID] {
			continue
		}
		draft, e := s.sceneCompositionDraft(ctx, scene)
		if e != nil {
			return composition.Manifest{}, 409, fmt.Errorf("%s: %s", scene.Title, e.Error())
		}
		if result.Version == 0 {
			result = draft
			continue
		}
		if result.Width != draft.Width || result.Height != draft.Height {
			return composition.Manifest{}, 409, fmt.Errorf("scene formats differ; match scene formats before assembling the story")
		}
		for _, clip := range draft.Clips {
			clip.Start += result.Duration
			result.Clips = append(result.Clips, clip)
		}
		for _, audio := range draft.Audio {
			audio.Start += result.Duration
			result.Audio = append(result.Audio, audio)
		}
		result.Duration += draft.Duration
	}
	if result.Version == 0 || result.Duration > 600 {
		return composition.Manifest{}, 409, fmt.Errorf("story has no completed scenes or exceeds the 600-second editor limit")
	}
	// One music bed under the whole story, lowered under speech, and fades at the cuts
	// (soundtrack.go). Reading a draft makes no music: only a track already there plays.
	result, _ = s.scoreStory(ctx, project, script.ID, result)
	return result, 0, nil
}

func (s *Server) handleScriptCompositionDraft(w http.ResponseWriter, r *http.Request) {
	project, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", 400)
		return
	}
	result, code, err := s.buildScriptCompositionDraft(r.Context(), project, chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	writeJSON(w, 200, result)
}
