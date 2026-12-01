package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"videoflow-go/internal/models"
)

func TestFullAutoVisualRetryRunsOnceWithCorrectionAndStopsIfStillFlagged(t *testing.T) {
	s, scene := productionFixture(t, "auto")
	project := *scene.ProjectID
	if _, err := s.database.CreateDirectorSession(project, "codex", "Checks"); err != nil {
		t.Fatal(err)
	}
	defer fakeFrames(t, s)()

	script := &models.Script{ProjectID: &project, Idea: "retry", Title: "Visual Retry", Summary: "Fix bad clip", DraftJSON: []byte(`{}`)}
	_ = s.database.CreateScript(script)
	scene.ScriptID = &script.ID
	if err := s.database.UpdateScene(scene); err != nil {
		t.Fatal(err)
	}

	createClip := func(jobID string) *models.RenderOutput {
		job := &models.RenderJob{ID: jobID, ProjectID: &project, SceneID: &scene.ID, Provider: "fal", Model: "bytedance/seedance-2.0/fast/image-to-video", Status: models.StatusSucceeded, RequestJSON: []byte(`{}`)}
		_ = s.database.CreateRenderJob(job)
		rel := "storage/outputs/" + job.ID + ".mp4"
		full, _ := s.storagePath(rel)
		_ = os.MkdirAll(filepath.Dir(full), 0700)
		_ = os.WriteFile(full, []byte("not really a video"), 0600)
		out := &models.RenderOutput{RenderJobID: job.ID, VideoPath: rel}
		_ = s.database.CreateRenderOutput(out)
		return out
	}
	firstOut := createClip("job-v1")

	badJSON := `{"verdict":"fix","score":40,"issues":[{"code":"wrong_subject","severity":"high","detail":"The red ball is missing."}],"suggestion":"Keep the red ball visible.","retry":{"worth_it":true,"change":"Show the red ball clearly next to the cat."}}`
	calls, _ := selfCheckCLI(t, s, map[string][]string{"clip": {badJSON, badJSON}})

	var fixes []string
	oldRender := visualRepairRender
	visualRepairRender = func(_ *Server, _ context.Context, sceneID string, quote speechRepairQuote, fix string) ([]string, error) {
		fixes = append(fixes, fix)
		createClip("job-v2")
		return []string{"job-v2"}, nil
	}
	defer func() { visualRepairRender = oldRender }()

	runner := &autopilotRunner{s: s, op: &models.Op{ID: "op"}, project: project, body: autopilotRequest{ScriptID: script.ID, FullAuto: true}, scenes: []models.Scene{*scene}}
	ctx := checkContext(t, s, project)

	flagged := runner.checkClips(ctx)
	if len(flagged) != 1 || flagged[0].ID != firstOut.ID {
		t.Fatalf("expected 1 flagged visual clip, got %+v", flagged)
	}
	left, stuck, err := runner.retryClipVisual(ctx, flagged)
	if err != nil || stuck != nil {
		t.Fatalf("retryClipVisual failed: err=%v stuck=%v", err, stuck)
	}
	if len(fixes) != 1 || !strings.Contains(fixes[0], "red ball") {
		t.Fatalf("expected 1 visual retry with reviewer fix, got %v", fixes)
	}
	if len(left) != 1 || !left[0].Retried || calls("clip") != 2 {
		t.Fatalf("expected Retried=true and 2 checks total, got left=%+v calls=%d", left, calls("clip"))
	}

	// Decision wording acknowledges the 1x automatic visual retry and asks instead of looping.
	d := clipReviewDecision(left[0])
	if !strings.Contains(d.Question, "already re-rendered it once with a fix") || d.Options[0].Label != "Re-render again" {
		t.Fatalf("unexpected post-retry review decision: %+v", d)
	}

	// Second retry attempt in a new run must not burn credits again for the same scene.
	left2, _, err := runner.retryClipVisual(ctx, left)
	if err != nil || len(fixes) != 1 || len(left2) != 1 || !left2[0].Retried {
		t.Fatalf("expected bounded 1x retry not to loop, fixes=%v left2=%+v err=%v", fixes, left2, err)
	}

	// Decision key was persisted cleanly.
	var stored string
	if decs, _ := s.database.ListDecisions(project); len(decs) > 0 {
		for _, dec := range decs {
			if dec.Key == visualRetryKey(scene.ID) {
				stored = dec.Value
			}
		}
	}
	if stored == "" || !json.Valid([]byte(`"`+stored+`"`)) {
		t.Fatalf("expected visual_retry decision stored, got %q", stored)
	}
}
