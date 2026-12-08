package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"videoflow-go/internal/models"

	"github.com/google/uuid"
)

// Called only by a confirmed render action while holding the scene render lock.
func (s *Server) renderProductionPlan(ctx context.Context, scene *models.Scene, plan productionPlan, newVersion bool) (any, error) {
	if err := checkProductionSpend(ctx, plan, newVersion); err != nil {
		return nil, err
	}
	if plan.Blocked != "" {
		return nil, fmt.Errorf("%s", plan.Blocked)
	}
	if !plan.ReferencesReady {
		return nil, fmt.Errorf("resolve missing or excluded references before rendering")
	}
	reuseOnly := true
	reuseIDs := []string{}
	for _, u := range plan.Units {
		if u.JobID == "" || (newVersion && u.Status == models.StatusSucceeded) {
			reuseOnly = false
		}
		if u.JobID != "" {
			reuseIDs = append(reuseIDs, u.JobID)
		}
	}
	if reuseOnly && len(reuseIDs) > 0 {
		return map[string]any{"job_id": reuseIDs[0], "job_ids": reuseIDs, "scene_id": scene.ID, "render_plan_id": plan.ID, "reused": true, "reused_count": len(reuseIDs), "new_calls": 0, "audio_mode": plan.Settings.AudioMode, "composition_url": "/?view=edit&scene_id=" + scene.ID}, nil
	}
	if !plan.StoryboardReady && plan.VideoInput == inputFirstFrame && plan.ChainFromOutput == "" {
		msg := plan.StoryboardMessage
		if msg == "" {
			msg = "Generate and review this scene's opening image before rendering video so you can check or tweak it before paying for video."
		}
		return nil, fmt.Errorf("%s", msg)
	}
	ctx = guidedStoryContext(ctx, *scene.ProjectID, nil)
	// Validate route and voice choice before executing paid video generation.
	preflight := sceneRenderJob(*scene.ProjectID, scene)
	preflight.Provider, preflight.Model = plan.Provider, plan.Model
	preflight.RequestJSON = voiceJSON(map[string]any{"audio_mode": plan.Settings.AudioMode, "music_prompt": plan.Settings.MusicPrompt})
	if err := s.prepareVideoJob(preflight); err != nil {
		return nil, err
	}
	if err := s.applyDirectorVoicePolicy(ctx, preflight); err != nil {
		return nil, err
	}
	updated := false
	current, err := s.database.GetScene(scene.ID)
	if err != nil {
		return nil, err
	}
	fresh, err := s.sceneProductionPlan(ctx, current)
	if err != nil {
		return nil, err
	}
	alignChainedPlan(&fresh, plan.ID)
	if fresh.ID != plan.ID {
		return nil, fmt.Errorf("scene inputs, model or production settings changed; reload the render plan")
	}
	plan = fresh
	if err := checkProductionSpend(ctx, plan, newVersion); err != nil {
		return nil, err
	}
	if plan.Blocked != "" {
		return nil, fmt.Errorf("%s", plan.Blocked)
	}
	pending := []*models.RenderJob{}
	ids := []string{}
	reused := 0
	prevUnitJobID := ""
	for ui, unit := range plan.Units {
		if unit.JobID != "" {
			old, e := s.database.GetRenderJob(unit.JobID)
			if e != nil {
				return nil, e
			}
			if old.Status != models.StatusPending && old.Status != models.StatusRunning && old.Status != models.StatusSucceeded {
				return nil, fmt.Errorf("clip state changed; recheck the render plan before retrying")
			}
			if old.Status != models.StatusSucceeded || !newVersion {
				ids = append(ids, old.ID)
				prevUnitJobID = old.ID
				reused++
				continue
			}
		}
		job := sceneRenderJob(*scene.ProjectID, current)
		job.ID = "job_" + uuid.New().String()[:8]
		job.Provider, job.Model = plan.Provider, plan.Model
		// Padding is generated to satisfy model minimums and trimmed during assembly.
		reqData := map[string]any{
			"duration":       unit.Duration,
			"aspect_ratio":   current.AspectRatio,
			"audio_mode":     plan.Settings.AudioMode,
			"music_prompt":   plan.Settings.MusicPrompt,
			"render_plan_id": plan.ID,
			"render_unit":    unit,
			"video_input":    plan.VideoInput,
			"prompt":         current.Title + ". " + current.Summary + "\nRender only this consecutive part of the scene. Follow this local shot schedule:" + unit.Prompt,
		}
		if plan.Settings.Seed != nil {
			reqData["seed"] = *plan.Settings.Seed
		}
		if ui == 0 && plan.ChainFromOutput != "" {
			reqData["chain_from_output"] = plan.ChainFromOutput
			if plan.ChainFromScene != "" {
				reqData["chain_from_scene"] = plan.ChainFromScene
			}
		}
		if ui > 0 && plan.VideoInput == inputFirstFrame && prevUnitJobID != "" {
			reqData["depends_on_job_id"] = prevUnitJobID
		}
		if ui == len(plan.Units)-1 && plan.VideoInput == inputFirstFrame && plan.EndFrameAssetID != "" {
			reqData["end_frame_asset_id"] = plan.EndFrameAssetID
			if plan.EndFrameLabel != "" {
				reqData["end_frame_label"] = plan.EndFrameLabel
			}
		}
		if fix, _ := ctx.Value(visualCorrectionKey{}).(string); strings.TrimSpace(fix) != "" {
			reqData["visual_correction"] = strings.TrimSpace(fix)
		}
		job.RequestJSON = voiceJSON(reqData)
		if plan.Resolution != "" && plan.Resolution != "auto" {
			var payload map[string]any
			_ = json.Unmarshal(job.RequestJSON, &payload) // marshalled from a map just above
			payload["resolution"] = plan.Resolution
			job.RequestJSON = voiceJSON(payload)
		}
		if track := planVoiceTrack(plan, unit.Index); track != "" {
			var payload map[string]any
			_ = json.Unmarshal(job.RequestJSON, &payload) // marshalled from a map just above
			payload["voice_track"] = track
			job.RequestJSON = voiceJSON(payload)
		}
		if err = s.prepareDirectorVideoJob(ctx, job); err != nil {
			return nil, err
		}
		pending = append(pending, job)
		prevUnitJobID = job.ID
	}
	// Recheck after every unit has frozen its sources. Otherwise an edit during
	// freezing could produce a request from inputs the displayed plan never included.
	latest, e := s.database.GetScene(scene.ID)
	if e != nil {
		return nil, e
	}
	finalPlan, e := s.sceneProductionPlan(ctx, latest)
	if e != nil {
		return nil, e
	}
	alignChainedPlan(&finalPlan, plan.ID)
	if finalPlan.ID != plan.ID || finalPlan.Blocked != "" {
		return nil, fmt.Errorf("scene or clip state changed during preparation; recheck the plan")
	}
	if e = checkProductionSpend(ctx, finalPlan, newVersion); e != nil {
		return nil, e
	}
	// Persist all units or none; no partly validated batch can spend upstream.
	if err = s.database.CreateRenderJobs(pending); err != nil {
		return nil, err
	}
	for _, job := range pending {
		ids = append(ids, job.ID)
		s.workers.Enqueue(job.ID)
	}
	first := ""
	if len(ids) > 0 {
		first = ids[0]
	}
	return map[string]any{"job_id": first, "job_ids": ids, "scene_id": scene.ID, "render_plan_id": plan.ID, "status": models.StatusPending, "reused": len(pending) == 0, "reused_count": reused, "new_calls": len(pending), "storyboard_updated": updated, "audio_mode": plan.Settings.AudioMode, "composition_url": "/?view=edit&scene_id=" + scene.ID}, nil
}

func renderRequestUnit(raw json.RawMessage) renderUnit { return renderRequestRef(raw).Unit }

// renderRef is which render plan, and which clip of it, a saved request is for.
type renderRef struct {
	Plan string     `json:"render_plan_id"`
	Unit renderUnit `json:"render_unit"`
}

func renderRequestRef(raw json.RawMessage) renderRef {
	var r renderRef
	_ = json.Unmarshal(raw, &r) // a request without a render unit has the zero ref
	return r
}

// scenePlanUnit extracts a succeeded scene-level job's plan ID and unit, or single=true
// when the job predates multi-unit plans.
func scenePlanUnit(job models.RenderJob) (plan string, unit renderUnit, single, ok bool) {
	if job.Status != models.StatusSucceeded || job.SceneID == nil || job.ShotID != nil {
		return "", renderUnit{}, false, false
	}
	r := renderRequestRef(job.RequestJSON)
	if r.Unit.Key == "" {
		return "", renderUnit{}, true, true
	}
	plan = r.Plan
	if plan == "" {
		plan = strings.SplitN(r.Unit.Key, ":", 2)[0]
	}
	if plan == "" || r.Unit.Count < 1 || r.Unit.Index < 0 || r.Unit.Index >= r.Unit.Count {
		return "", renderUnit{}, false, false
	}
	return plan, r.Unit, false, true
}

func (s *Server) lockSceneRender(id string) (func(), error) {
	value, _ := s.referenceLocks.LoadOrStore("scene-render:"+id, make(chan struct{}, 1))
	lock := value.(chan struct{})
	select {
	case lock <- struct{}{}:
		return func() { <-lock }, nil
	default:
		return nil, fmt.Errorf("scene render preparation is already running; check Activity")
	}
}

type confirmedRenderSpendKey struct{}
type productionSpendLimit struct{ Calls, Seconds, Storyboards int }

func productionSpend(plan productionPlan, newVersion bool) productionSpendLimit {
	result := productionSpendLimit{Calls: plan.Calls, Seconds: plan.NewSeconds}
	if newVersion {
		for _, u := range plan.Units {
			if u.Status == models.StatusSucceeded {
				result.Calls++
				result.Seconds += u.Duration
			}
		}
	}
	return result
}
func checkProductionSpend(ctx context.Context, plan productionPlan, newVersion bool) error {
	if approved, ok := ctx.Value(confirmedRenderSpendKey{}).(productionSpendLimit); ok {
		actual := productionSpend(plan, newVersion)
		if actual.Calls > approved.Calls || actual.Seconds > approved.Seconds || actual.Storyboards > approved.Storyboards {
			return fmt.Errorf("paid-call count increased after the plan was displayed; recheck the plan before generating")
		}
	}
	return nil
}

// planVoiceTrack is the dialogue track a voice-first clip is made to, or "".
func planVoiceTrack(plan productionPlan, index int) string {
	if plan.SoundMode != soundVoiceFirst {
		return ""
	}
	for _, t := range plan.VoiceTracks {
		if t.UnitIndex == index {
			return t.AssetID
		}
	}
	return ""
}
