package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"videoflow-go/internal/models"
	"videoflow-go/internal/providers"
)

func TestCancelRenderJobStopsInFlightWorkerAndPreservesCanceledStatus(t *testing.T) {
	inPoll := make(chan struct{}, 1)
	workerCanceled := make(chan struct{})
	var canceledOnce atomic.Bool

	s := videoFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/status") {
			select {
			case inPoll <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
				if canceledOnce.CompareAndSwap(false, true) {
					close(workerCanceled)
				}
				return
			case <-time.After(10 * time.Second):
				w.Write([]byte(`{"status":"IN_PROGRESS"}`))
				return
			}
		}
		http.NotFound(w, r)
	})
	s.workers.Start()
	t.Cleanup(s.workers.Stop)
	project, _ := s.database.GetActiveProjectID()
	sc := &models.Scene{ProjectID: &project, SceneOrder: 1, Title: "Duel", Duration: 4, AspectRatio: "16:9", SceneJSON: json.RawMessage(`{}`)}
	if err := s.database.CreateScene(sc); err != nil {
		t.Fatal(err)
	}
	provJobID := "fal-in-flight-1"
	stage := "polling"
	job := &models.RenderJob{
		ProjectID:        &project,
		SceneID:          &sc.ID,
		Provider:         "fal",
		Model:            "bytedance/seedance-2.0/fast/image-to-video",
		ProviderEndpoint: s.cfg.FalBaseURL,
		ProviderJobID:    &provJobID,
		Status:           models.StatusRunning,
		Stage:            &stage,
		RequestJSON:      json.RawMessage(`{"prompt":"Duel","duration":4}`),
	}
	if err := s.database.CreateRenderJob(job); err != nil {
		t.Fatal(err)
	}
	s.workers.Enqueue(job.ID)

	select {
	case <-inPoll:
	case <-time.After(5 * time.Second):
		t.Fatal("worker never entered polling handler")
	}

	cw := call(t, s, "POST", "/render-jobs/"+job.ID+"/cancel", "")
	if cw.Code != http.StatusOK || !strings.Contains(cw.Body.String(), `"canceled":true`) {
		t.Fatalf("POST /render-jobs/%s/cancel = %d: %s", job.ID, cw.Code, cw.Body.String())
	}

	select {
	case <-workerCanceled:
	case <-time.After(5 * time.Second):
		t.Fatal("worker context was not canceled promptly")
	}

	time.Sleep(100 * time.Millisecond)
	fresh, err := s.database.GetRenderJob(job.ID)
	if err != nil || fresh.Status != models.StatusCanceled {
		t.Fatalf("expected job status %q after cancel + worker exit, got %+v (err=%v)", models.StatusCanceled, fresh, err)
	}
}

func TestCancelOpWithCancelRenderJobsCancelsBoth(t *testing.T) {
	s := routerServer(t, http.NotFound)
	project, _ := s.database.GetActiveProjectID()
	sc := &models.Scene{ProjectID: &project, SceneOrder: 1, Title: "Chase", Duration: 5, AspectRatio: "16:9", SceneJSON: json.RawMessage(`{}`)}
	_ = s.database.CreateScene(sc)

	j1 := &models.RenderJob{ProjectID: &project, SceneID: &sc.ID, Provider: "fal", Model: providers.FalVideoModel, Status: models.StatusPending, RequestJSON: json.RawMessage(`{}`)}
	j2 := &models.RenderJob{ProjectID: &project, SceneID: &sc.ID, Provider: "fal", Model: providers.FalVideoModel, Status: models.StatusRunning, RequestJSON: json.RawMessage(`{}`)}
	_ = s.database.CreateRenderJob(j1)
	_ = s.database.CreateRenderJob(j2)

	op := &models.Op{Kind: "autopilot", ProjectID: &project, Status: models.StatusRunning}
	if err := s.database.CreateOp(op); err != nil {
		t.Fatal(err)
	}
	var opCanceled atomic.Bool
	_, cancel := context.WithCancel(context.Background())
	s.opCancels.Store(op.ID, context.CancelFunc(func() {
		opCanceled.Store(true)
		cancel()
	}))
	t.Cleanup(func() { s.opCancels.Delete(op.ID) })

	w := call(t, s, "POST", "/ops/"+op.ID+"/cancel", `{"cancel_render_jobs":true}`)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /ops/cancel = %d: %s", w.Code, w.Body.String())
	}
	var res struct {
		Canceled           bool `json:"canceled"`
		CanceledRenderJobs int  `json:"canceled_render_jobs"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if !res.Canceled || !opCanceled.Load() || res.CanceledRenderJobs != 2 {
		t.Fatalf("unexpected cancel response: opCanceled=%v body=%s", opCanceled.Load(), w.Body.String())
	}
	for _, id := range []string{j1.ID, j2.ID} {
		if j, err := s.database.GetRenderJob(id); err != nil || j.Status != models.StatusCanceled {
			t.Fatalf("expected job %s canceled, got %+v", id, j)
		}
	}
}

func TestAutopilotSteerPauseAndLiveReloadScenes(t *testing.T) {
	s, _ := falServer(t, "done")
	project1, _ := s.database.GetActiveProjectID()
	script := &models.Script{ProjectID: &project1, Idea: "Sky", Title: "Sky", Summary: "s", DraftJSON: []byte(`{}`)}
	_ = s.database.CreateScript(script)

	sc1 := &models.Scene{ProjectID: &project1, ScriptID: &script.ID, SceneOrder: 1, Title: "Scene One", Duration: 5, AspectRatio: "16:9", SceneJSON: json.RawMessage(`{}`)}
	sc2 := &models.Scene{ProjectID: &project1, ScriptID: &script.ID, SceneOrder: 2, Title: "Scene Two", Duration: 5, AspectRatio: "16:9", SceneJSON: json.RawMessage(`{}`)}
	_ = s.database.CreateScene(sc1)
	_ = s.database.CreateScene(sc2)

	op := &models.Op{Kind: "autopilot", ProjectID: &project1, Status: models.StatusRunning}
	_ = s.database.CreateOp(op)
	t.Cleanup(func() { s.clearOpSteer(op.ID) })

	runner := &autopilotRunner{
		s:       s,
		op:      op,
		project: project1,
		body:    autopilotRequest{ScriptID: script.ID, FullAuto: true},
		scenes:  []models.Scene{*sc1, *sc2},
	}

	// Freeze routes, then change active video provider setting and switch global active project in DB.
	frozenCtx := runner.bindFrozenContext(t.Context())
	_ = s.database.SetAppSetting("default_video_provider", `"openrouter"`)
	proj2, err := s.database.CreateProject("Other Tab Project", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.database.ActivateProject(proj2.ID); err != nil {
		t.Fatal(err)
	}
	if err := runner.sameProject(); err != nil {
		t.Fatalf("sameProject failed across open tab project switch: %v", err)
	}
	if _, prov, _, err := s.selectedMedia(frozenCtx, "video"); err != nil || prov != "fal" {
		t.Fatalf("expected frozen video provider 'fal', got %q (err=%v)", prov, err)
	}

	// Switch back to project1 to issue /ops/{id}/steer, mutate sc1 in DB, and reloadScenes.
	_ = s.database.ActivateProject(project1)
	sc1.Title = "Scene One Revised"
	sc1.Duration = 8
	_ = s.database.UpdateScene(sc1)

	sw := call(t, s, "POST", "/ops/"+op.ID+"/steer", fmt.Sprintf(`{"pause_after_stage":true,"skip_scene_ids":[%q],"note":"Keep golden lighting"}`, sc2.ID))
	if sw.Code != http.StatusOK {
		t.Fatalf("POST /ops/steer = %d: %s", sw.Code, sw.Body.String())
	}
	runner.reloadScenes()
	if len(runner.scenes) != 1 || runner.scenes[0].ID != sc1.ID || runner.scenes[0].Title != "Scene One Revised" || runner.scenes[0].Duration != 8 {
		t.Fatalf("reloadScenes did not reflect live edit + skip_scene_ids: %+v", runner.scenes)
	}
	chk, paused := runner.checkSteerPause("video rendering")
	if !paused {
		t.Fatal("expected checkSteerPause to pause cleanly")
	}
	m, _ := chk.(map[string]any)
	if m["checkpoint"] != "steered_pause" || m["steering_note"] != "Keep golden lighting" {
		t.Fatalf("unexpected pause checkpoint payload: %+v", m)
	}
	if _, stillPaused := runner.checkSteerPause("export"); stillPaused {
		t.Fatal("expected pause_after_stage to be consumed after firing once")
	}
	// Run key differentiation across modes.
	kFull := autopilotRunKey(project1, autopilotRequest{ScriptID: script.ID, FullAuto: true}, runner.scenes)
	kResync := autopilotRunKey(project1, autopilotRequest{ScriptID: script.ID, ResyncExport: true}, runner.scenes)
	if kFull == kResync {
		t.Fatalf("expected distinct autopilotRunKey values, got %q", kFull)
	}
}

func TestAutopilotResyncExportUsesSelectedTakesWithoutPaidRenders(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg required")
	}
	fastAutopilot(t)
	fakeBin := filepath.Join(t.TempDir(), "hyperframes")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then\n  echo \"0.9.33\"\n  exit 0\nfi\nprintf 'fake-mp4' > render.mp4\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HYPERFRAMES_BROWSER_PATH", "/bin/true")
	t.Setenv("VIDEOFLOW_HYPERFRAMES_BIN", fakeBin)

	s, fal := falServer(t, "done")
	project, _ := s.database.GetActiveProjectID()
	script := &models.Script{ProjectID: &project, Idea: "Sync", Title: "Sync Episode", Summary: "s", DraftJSON: []byte(`{}`)}
	_ = s.database.CreateScript(script)

	sc1 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 1, Title: "Scene 1", Summary: "A", Duration: 2, AspectRatio: "16:9", SceneJSON: json.RawMessage(`{"production":{"audio_mode":"silent","strategy":"auto","video_input":"references"}}`)}
	sc2 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 2, Title: "Scene 2", Summary: "B", Duration: 2, AspectRatio: "16:9", SceneJSON: json.RawMessage(`{"production":{"audio_mode":"silent","strategy":"auto","video_input":"references"}}`)}
	_ = s.database.CreateScene(sc1)
	_ = s.database.CreateScene(sc2)
	_ = s.database.CreateShot(&models.Shot{SceneID: sc1.ID, ShotOrder: 0, Duration: 2, Prompt: "A"})
	_ = s.database.CreateShot(&models.Shot{SceneID: sc2.ID, ShotOrder: 0, Duration: 2, Prompt: "B"})

	writeClip := func(name string) string {
		rel := "storage/" + name
		full := filepath.Join(s.cfg.StorageRoot, name)
		if b, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c=navy:s=160x90:r=24", "-t", "2", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-y", full).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg %s: %v %s", name, err, b)
		}
		return rel
	}

	j1 := &models.RenderJob{ProjectID: &project, SceneID: &sc1.ID, Provider: "fal", Model: providers.FalVideoModel, Status: models.StatusSucceeded, RequestJSON: []byte(`{"render_unit":{"key":"p1:0","index":0,"count":1,"length":2}}`)}
	_ = s.database.CreateRenderJob(j1)
	o1 := &models.RenderOutput{RenderJobID: j1.ID, VideoPath: writeClip("resync_t1.mp4")}
	_ = s.database.CreateRenderOutputAndSelect(o1)

	time.Sleep(15 * time.Millisecond)
	j2 := &models.RenderJob{ProjectID: &project, SceneID: &sc1.ID, Provider: "fal", Model: providers.FalVideoModel, Status: models.StatusSucceeded, RequestJSON: []byte(`{"render_unit":{"key":"p2:0","index":0,"count":1,"length":2}}`)}
	_ = s.database.CreateRenderJob(j2)
	o2 := &models.RenderOutput{RenderJobID: j2.ID, VideoPath: writeClip("resync_t2.mp4"), Selected: true}
	_ = s.database.CreateRenderOutputAndSelect(o2)

	j3 := &models.RenderJob{ProjectID: &project, SceneID: &sc2.ID, Provider: "fal", Model: providers.FalVideoModel, Status: models.StatusSucceeded, RequestJSON: []byte(`{"render_unit":{"key":"p3:0","index":0,"count":1,"length":2}}`)}
	_ = s.database.CreateRenderJob(j3)
	o3 := &models.RenderOutput{RenderJobID: j3.ID, VideoPath: writeClip("resync_t3.mp4"), Selected: true}
	_ = s.database.CreateRenderOutputAndSelect(o3)

	// Switch Scene 1 back to take 1.
	if sw := call(t, s, "POST", "/outputs/"+o1.ID+"/select", ""); sw.Code != http.StatusOK {
		t.Fatalf("select output: %d %s", sw.Code, sw.Body.String())
	}

	rw := call(t, s, "POST", "/autopilot/finish?background=true", fmt.Sprintf(`{"script_id":%q,"resync_export":true}`, script.ID))
	if rw.Code != http.StatusAccepted {
		t.Fatalf("POST /autopilot/finish resync_export = %d: %s", rw.Code, rw.Body.String())
	}
	var started struct {
		OpID string `json:"op_id"`
	}
	_ = json.Unmarshal(rw.Body.Bytes(), &started)
	op := waitForOpDone(t, s, started.OpID)
	if op.Status != models.StatusSucceeded {
		errMsg := ""
		if op.Error != nil {
			errMsg = *op.Error
		}
		t.Fatalf("expected resync_export to succeed, got status=%s err=%q res=%s", op.Status, errMsg, op.ResultJSON)
	}
	if fal.posts.Load() != 0 {
		t.Fatalf("expected 0 paid video render POSTs during resync_export, got %d", fal.posts.Load())
	}
	var out struct {
		Revision string `json:"revision"`
	}
	_ = json.Unmarshal(op.ResultJSON, &out)
	if out.Revision == "" {
		t.Fatalf("expected saved composition revision, got %s", op.ResultJSON)
	}
	cw := call(t, s, "GET", "/compositions/"+out.Revision, "")
	if cw.Code != http.StatusOK {
		t.Fatalf("GET /compositions/%s = %d: %s", out.Revision, cw.Code, cw.Body.String())
	}
	if !strings.Contains(cw.Body.String(), "output-"+o1.ID) || strings.Contains(cw.Body.String(), "output-"+o2.ID) {
		t.Fatalf("expected resync_export composition to use selected take output-%s, got %s", o1.ID, cw.Body.String())
	}
}

func TestAutopilotJoinOnlyValidationAndSteerConflictAndOwnership(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg required")
	}
	fastAutopilot(t)
	s, fal := falServer(t, "done")
	project, _ := s.database.GetActiveProjectID()
	script := &models.Script{ProjectID: &project, Idea: "Join", Title: "Join Ep", Summary: "s", DraftJSON: []byte(`{}`)}
	_ = s.database.CreateScript(script)
	sc := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 1, Title: "Scene 1", Summary: "A", Duration: 2, AspectRatio: "16:9", SceneJSON: json.RawMessage(`{"production":{"audio_mode":"silent","strategy":"auto"}}`)}
	_ = s.database.CreateScene(sc)
	_ = s.database.CreateShot(&models.Shot{SceneID: sc.ID, ShotOrder: 0, Duration: 2, Prompt: "A"})

	clipRel := "storage/join_clip.mp4"
	clipFull := filepath.Join(s.cfg.StorageRoot, "join_clip.mp4")
	if b, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c=teal:s=160x90:r=24", "-t", "2", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-y", clipFull).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, b)
	}
	job := &models.RenderJob{ProjectID: &project, SceneID: &sc.ID, Provider: "fal", Model: providers.FalVideoModel, Status: models.StatusSucceeded, RequestJSON: []byte(`{"render_unit":{"key":"j1:0","index":0,"count":1,"length":2}}`)}
	_ = s.database.CreateRenderJob(job)
	_ = s.database.CreateRenderOutputAndSelect(&models.RenderOutput{RenderJobID: job.ID, VideoPath: clipRel, Selected: true})

	for _, bad := range []string{
		fmt.Sprintf(`{"script_id":%q,"join_only":true,"videos_only":true}`, script.ID),
		fmt.Sprintf(`{"script_id":%q,"join_only":true,"keyframes_only":true}`, script.ID),
		fmt.Sprintf(`{"script_id":%q,"join_only":true,"resync_export":true}`, script.ID),
	} {
		bw := call(t, s, "POST", "/autopilot/finish?background=true", bad)
		if bw.Code != http.StatusConflict {
			t.Fatalf("expected 409 for conflicting join_only flags %s, got %d: %s", bad, bw.Code, bw.Body.String())
		}
	}

	fakeBin := filepath.Join(t.TempDir(), "hyperframes")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then\n  echo \"0.9.33\"\n  exit 0\nfi\nprintf 'fake-mp4' > render.mp4\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HYPERFRAMES_BROWSER_PATH", "/bin/true")
	t.Setenv("VIDEOFLOW_HYPERFRAMES_BIN", fakeBin)

	rw := call(t, s, "POST", "/autopilot/finish?background=true", fmt.Sprintf(`{"script_id":%q,"join_only":true}`, script.ID))
	if rw.Code != http.StatusAccepted {
		t.Fatalf("POST /autopilot/finish join_only = %d: %s", rw.Code, rw.Body.String())
	}
	var started struct {
		OpID string `json:"op_id"`
	}
	_ = json.Unmarshal(rw.Body.Bytes(), &started)
	op := waitForOpDone(t, s, started.OpID)
	if op.Status != models.StatusSucceeded || fal.posts.Load() != 0 {
		t.Fatalf("expected join_only success with 0 video renders, got status=%s posts=%d res=%s", op.Status, fal.posts.Load(), op.ResultJSON)
	}
	if !strings.Contains(strings.ToLower(string(op.ResultJSON)), "used the finished clips") {
		t.Fatalf("expected join_only summary in result_json, got %s", op.ResultJSON)
	}

	// Steering a non-running op must return 409 Conflict.
	sw := call(t, s, "POST", "/ops/"+started.OpID+"/steer", `{"note":"pause"}`)
	if sw.Code != http.StatusConflict {
		t.Fatalf("POST /ops/%s/steer on completed op = %d, want 409", started.OpID, sw.Code)
	}

	// Cross-project ownership enforcement: switching active project hides old scenes/shots.
	pw := call(t, s, "POST", "/projects", `{"name":"Second Project"}`)
	if pw.Code != http.StatusOK && pw.Code != http.StatusCreated {
		t.Fatalf("POST /projects = %d: %s", pw.Code, pw.Body.String())
	}
	var proj2 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(pw.Body.Bytes(), &proj2)
	if aw := call(t, s, "POST", "/projects/"+proj2.ID+"/activate", ""); aw.Code != http.StatusOK {
		t.Fatalf("POST /projects/%s/activate = %d: %s", proj2.ID, aw.Code, aw.Body.String())
	}
	if g := call(t, s, "GET", "/scenes/"+sc.ID+"/shots", ""); g.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for scene belonging to previous project, got %d", g.Code)
	}
}
