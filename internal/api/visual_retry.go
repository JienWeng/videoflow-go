package api

import (
	"context"
	"fmt"
	"strings"

	"videoflow-go/internal/db"
	"videoflow-go/internal/models"
)

// visualRetryKey marks that Full auto has already used its one automatic visual
// re-render for sceneID so a broken clip can self-heal once without ever looping.
func visualRetryKey(sceneID string) string { return "visual_retry:" + sceneID }

func visualRetriedScenes(decisions []db.ProjectDecision) map[string]bool {
	scenes := map[string]bool{}
	for _, d := range decisions {
		if id, ok := strings.CutPrefix(d.Key, "visual_retry:"); ok && strings.TrimSpace(id) != "" {
			scenes[id] = true
		}
	}
	return scenes
}

func markVisualRetried(flags []selfCheckFlag, retried map[string]bool) []selfCheckFlag {
	for i := range flags {
		if flags[i].Kind == selfCheckClip && retried[flags[i].SceneID] {
			flags[i].Retried = true
		}
	}
	return flags
}

// visualRepairRender is Full auto's visual re-render entry point; tests replace it.
var visualRepairRender = (*Server).startVisualRepairRender

func (s *Server) startVisualRepairRender(ctx context.Context, sceneID string, quote speechRepairQuote, fix string) ([]string, error) {
	return s.startRenderScene(ctx, sceneID, renderSceneOptions{
		ConfirmedPlanID:          quote.PlanID,
		ConfirmedCalls:           &quote.Calls,
		ConfirmedSeconds:         &quote.Seconds,
		ConfirmedStoryboardCalls: &quote.Storyboards,
		NewVersion:               true,
		VisualCorrection:         fix,
	})
}

func (s *Server) visualRetryProblem(project string, f selfCheckFlag, retried map[string]bool) string {
	out, err := s.database.GetRenderOutput(f.ID)
	if err != nil {
		return "video not found"
	}
	if f.SceneID == "" {
		return "the clip belongs to no scene"
	}
	if look := storedSelfCheck(out.QAJSON); look != nil && hasIssue(look.Result.Issues, "real_person_risk") {
		return "the frames check says this clip may show a real person, so it is not made again by itself"
	}
	if hasIssue(f.Issues, "real_person_risk") {
		return "the frames check says this clip may show a real person, so it is not made again by itself"
	}
	if s.sceneSafetyBlocked(project, f.SceneID) {
		return "the video service refused this scene for safety before, so it is not made again by itself"
	}
	if retried[f.SceneID] {
		return "Full auto already re-rendered this clip once; keep it or re-render it again yourself"
	}
	return ""
}

// retryClipVisual re-renders a visually flagged clip ONCE per scene in Full auto with the
// reviewer's suggested fix, then checks the clips again. Anything still flagged stops and asks.
func (a *autopilotRunner) retryClipVisual(ctx context.Context, flagged []selfCheckFlag) ([]selfCheckFlag, any, error) {
	if !a.body.FullAuto || a.body.JoinOnly {
		return flagged, nil, nil
	}
	decisions, _ := a.s.database.ListDecisions(a.project)
	retried := visualRetriedScenes(decisions)
	todo := map[string][]selfCheckFlag{}
	for _, f := range flagged {
		if f.Kind == selfCheckClip && f.SceneID != "" && !retried[f.SceneID] && a.s.visualRetryProblem(a.project, f, retried) == "" {
			todo[f.SceneID] = append(todo[f.SceneID], f)
		}
	}
	if len(todo) == 0 {
		return markVisualRetried(flagged, retried), nil, nil
	}
	waiting, problems := map[string][]string{}, map[string]string{}
	for i := range a.scenes {
		scene := &a.scenes[i]
		flags := todo[scene.ID]
		if len(flags) == 0 {
			continue
		}
		if err := a.sameProject(); err != nil {
			return nil, nil, err
		}
		fix := strings.TrimSpace(flags[0].Change)
		if fix == "" {
			fix = flags[0].firstIssue()
		}
		if failed := a.rerenderVisualScene(ctx, scene, fix, waiting); failed != "" {
			for _, f := range flags {
				problems[f.ID] = failed
			}
		}
	}
	decisions, _ = a.s.database.ListDecisions(a.project)
	retried = visualRetriedScenes(decisions)
	speechRetried := a.s.speechRetriedScenes(decisions)
	if len(waiting) > 0 {
		if stuck, err := a.waitForSceneVideos(ctx, waiting); err != nil {
			return nil, stuck, err
		}
	}
	again := a.checkClips(ctx)
	for _, f := range flagged {
		if problems[f.ID] == "" {
			continue
		}
		f.Problem = problems[f.ID]
		found := false
		for i := range again {
			if again[i].ID == f.ID && again[i].Kind == f.Kind {
				again[i].Problem, found = f.Problem, true
			}
		}
		if !found {
			again = append(again, f)
		}
	}
	again = markSpeechRetried(again, speechRetried)
	return markVisualRetried(again, retried), nil, nil
}

func (a *autopilotRunner) rerenderVisualScene(ctx context.Context, scene *models.Scene, fix string, waiting map[string][]string) string {
	fresh, err := a.s.database.GetScene(scene.ID)
	if err != nil {
		return "the scene is gone"
	}
	plan, err := a.s.sceneProductionPlan(ctx, fresh)
	if err == nil && plan.Blocked != "" {
		err = fmt.Errorf("%s", plan.Blocked)
	}
	if err != nil {
		return "couldn't make it again: " + err.Error()
	}
	spend := productionSpend(plan, true)
	if spend.Calls == 0 {
		return "no render units to retry"
	}
	if _, err = a.s.database.SetDecision(a.project, visualRetryKey(scene.ID), clip("Full auto re-rendered “"+scene.Title+"” once for: "+fix, 240), db.DecisionByAssistant, false); err != nil {
		return "couldn't note the retry, so it wasn't made again: " + err.Error()
	}
	a.stage("Re-rendering “" + scene.Title + "” once to fix the visual issue")
	jobs, err := visualRepairRender(a.s, ctx, scene.ID, speechRepairQuote{PlanID: plan.ID, Calls: spend.Calls, Seconds: spend.Seconds, Storyboards: spend.Storyboards}, fix)
	if err != nil {
		return "couldn't make it again: " + err.Error()
	}
	waiting[scene.ID] = jobs
	return ""
}
