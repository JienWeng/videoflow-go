package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"videoflow-go/internal/config"
	"videoflow-go/internal/costs"
	"videoflow-go/internal/db"
	"videoflow-go/internal/events"
	"videoflow-go/internal/media"
	"videoflow-go/internal/models"
	"videoflow-go/internal/providers"
	"videoflow-go/internal/routing"
)

func workerFixture(t *testing.T, h http.HandlerFunc) (*WorkerPool, *models.RenderJob) {
	t.Helper()
	remote := httptest.NewServer(h)
	t.Cleanup(remote.Close)
	cfg := config.Load()
	cfg.OpenRouterBaseURL = remote.URL
	cfg.StorageRoot = t.TempDir()
	database, err := db.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err = database.SetProviderSecret("openrouter", "saved-key", nil); err != nil {
		t.Fatal(err)
	}
	worker := NewWorkerPool(cfg, database, events.NewBroker(), media.NewMediaEngine())
	worker.pollInterval = time.Millisecond
	t.Cleanup(worker.Stop)
	job := &models.RenderJob{Provider: "openrouter", Model: "test/video", Status: "pending", RequestJSON: json.RawMessage(`{"prompt":"A real requested scene","duration":4,"aspect_ratio":"16:9"}`)}
	if err = database.CreateRenderJob(job); err != nil {
		t.Fatal(err)
	}
	return worker, job
}
func TestWorkerUsesProviderAndDownloads(t *testing.T) {
	submissions, downloads := 0, 0
	worker, job := workerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer saved-key" {
			t.Error("missing DB credential")
		}
		switch r.URL.Path {
		case "/videos/models":
			w.Write([]byte(`{"data":[{"id":"test/video","supported_durations":[4],"supported_aspect_ratios":["16:9"]}]}`))
		case "/videos":
			submissions++
			w.WriteHeader(202)
			w.Write([]byte(`{"id":"upstream-job"}`))
		case "/videos/upstream-job":
			w.Write([]byte(`{"status":"completed","unsigned_urls":["/videos/upstream-job/content?index=0"]}`))
		case "/videos/upstream-job/content":
			downloads++
			w.Write([]byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"))
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	})
	if err := worker.processJob(job.ID); err != nil {
		t.Fatal(err)
	}
	saved, _ := worker.database.GetRenderJob(job.ID)
	outputs, _ := worker.database.ListOutputsForJob(job.ID)
	if saved.Status != "succeeded" || saved.ProviderJobID == nil || *saved.ProviderJobID != "upstream-job" || len(outputs) != 1 {
		t.Fatal(saved, outputs)
	}
	data, err := os.ReadFile(filepath.Join(worker.cfg.StorageRoot, "outputs", job.ID+"-0.mp4"))
	if err != nil || string(data) != "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom" {
		t.Fatalf("file %q %v", data, err)
	}
	if outputs[0].Score != nil {
		t.Fatal("fabricated QA score")
	}
	if submissions != 1 || downloads != 1 {
		t.Fatal(submissions, downloads)
	}
}
func TestWorkerFailureProducesNoOutput(t *testing.T) {
	worker, job := workerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"error":"invalid key"}`))
	})
	if err := worker.processJob(job.ID); err == nil {
		t.Fatal("provider failure swallowed")
	}
	saved, _ := worker.database.GetRenderJob(job.ID)
	outputs, _ := worker.database.ListOutputsForJob(job.ID)
	if saved.Status != "failed" || saved.Error == nil || len(outputs) != 0 {
		t.Fatal(saved, outputs)
	}
}
func TestWorkerRestartDoesNotResubmit(t *testing.T) {
	worker, job := workerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			t.Error("resubmitted existing job")
		}
		if r.URL.Path == "/videos/upstream-job" {
			w.Write([]byte(`{"status":"completed"}`))
			return
		}
		w.Write([]byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"))
	})
	id := "upstream-job"
	job.ProviderJobID = &id
	worker.database.UpdateRenderJob(job)
	if err := worker.processJob(job.ID); err != nil {
		t.Fatal(err)
	}
}
func TestWorkerCancellationLeavesResumableJob(t *testing.T) {
	worker, job := workerFixture(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"status":"in_progress"}`)) })
	id := "upstream-job"
	job.ProviderJobID = &id
	worker.database.UpdateRenderJob(job)
	worker.ctx, worker.cancel = context.WithCancel(context.Background())
	worker.cancel()
	if err := worker.processJob(job.ID); err == nil {
		t.Fatal("expected cancellation")
	}
	saved, _ := worker.database.GetRenderJob(job.ID)
	if saved.Status == "failed" || saved.Status == "succeeded" {
		t.Fatal("shutdown destroyed resumable job", saved.Status)
	}
}

func TestWorkerUsesStoryboardFrameAndNegatives(t *testing.T) {
	submitted := false
	worker, job := workerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/videos/models" {
			w.Write([]byte(`{"data":[{"id":"test/video","supported_durations":[4],"supported_aspect_ratios":["16:9"],"supported_frame_images":["first_frame"]}]}`))
			return
		}
		if r.URL.Path == "/videos" {
			var payload map[string]any
			json.NewDecoder(r.Body).Decode(&payload)
			if !strings.Contains(payload["prompt"].(string), "watermark") {
				t.Error("saved negatives ignored", payload)
			}
			if payload["frame_images"] == nil {
				t.Error("storyboard did not reach video model")
			}
			submitted = true
			w.Write([]byte(`{"id":"upstream"}`))
			return
		}
		w.Write([]byte(`{"status":"failed","error":"mock stop after submission"}`))
	})
	pid, _ := worker.database.GetActiveProjectID()
	scene := &models.Scene{ProjectID: &pid, Title: "Ocean", Summary: "Wave", Duration: 4, AspectRatio: "16:9"}
	worker.database.CreateScene(scene)
	path := filepath.Join(worker.cfg.StorageRoot, "story.png")
	os.WriteFile(path, []byte("\x89PNG\r\n\x1a\n"), 0600)
	asset := &models.Asset{ProjectID: &pid, Type: "storyboard", Name: "Storyboard", FilePath: path, MetadataJSON: json.RawMessage(`{"scene_id":"` + scene.ID + `"}`)}
	worker.database.CreateAsset(asset)
	scene.AssetIDsJSON, _ = json.Marshal([]string{asset.ID})
	worker.database.UpdateScene(scene)
	job = &models.RenderJob{ProjectID: &pid, SceneID: &scene.ID, Provider: "openrouter", Model: "test/video", Status: "pending", RequestJSON: job.RequestJSON}
	if err := worker.database.CreateRenderJob(job); err != nil {
		t.Fatal(err)
	}
	worker.database.SetAppSetting("render_negatives", `["watermark"]`)
	_ = worker.processJob(job.ID)
	if !submitted {
		t.Fatal("no video submission")
	}
}

func TestRecoveredSubmissionNeverPostsAgain(t *testing.T) {
	posts := 0
	worker, job := workerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts++
		}
		w.WriteHeader(503)
	})
	stage := "submitting"
	job.Stage = &stage
	job.Status = "running"
	worker.database.UpdateRenderJob(job)
	if err := worker.processJob(job.ID); err != nil {
		t.Fatal(err)
	}
	saved, _ := worker.database.GetRenderJob(job.ID)
	if posts != 0 || saved.Status != "reconciliation_required" {
		t.Fatalf("uncertain submission replayed: posts=%d status=%s", posts, saved.Status)
	}
}

func TestBytePlusJobKeepsItsProviderAfterDefaultChanges(t *testing.T) {
	posts := 0
	var base string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/clip.mp4" {
			if r.Header.Get("Authorization") != "" {
				t.Error("provider key leaked to media URL")
			}
			w.Write([]byte("fixture-video"))
			return
		}
		if r.Header.Get("Authorization") != "Bearer ark-key" {
			t.Error("wrong provider/key")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /contents/generations/tasks":
			posts++
			w.Write([]byte(`{"id":"saved-ark-task"}`))
		case "GET /contents/generations/tasks/saved-ark-task":
			json.NewEncoder(w).Encode(map[string]any{"status": "succeeded", "content": map[string]string{"video_url": base + "/clip.mp4"}})
		default:
			t.Error("wrong provider path", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()
	base = remote.URL
	cfg := config.Load()
	cfg.StorageRoot = t.TempDir()
	cfg.BytePlusAPIKey = "ark-key"
	cfg.BytePlusBaseURL = base
	d, err := db.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.SetAppSetting("default_video_provider", `"fal"`)
	d.SetAppSetting("video_model", `"changed-model"`)
	job := &models.RenderJob{Provider: "byteplus", ProviderEndpoint: base, Model: "dreamina-seedance-2-0-260128", Status: "pending", RequestJSON: json.RawMessage(`{"prompt":"Cat","duration":5,"aspect_ratio":"16:9"}`)}
	if err = d.CreateRenderJob(job); err != nil {
		t.Fatal(err)
	}
	pool := NewWorkerPool(cfg, d, events.NewBroker(), media.NewMediaEngine())
	defer pool.Stop()
	if err = pool.processJob(job.ID); err != nil {
		t.Fatal(err)
	}
	saved, _ := d.GetRenderJob(job.ID)
	if saved.Status != "succeeded" || saved.Provider != "byteplus" || saved.ProviderEndpoint != base || posts != 1 {
		t.Fatal(saved, posts)
	}
}

func TestCompletedProviderRetrievalFailureKeepsRetryFence(t *testing.T) {
	for _, scenario := range []string{"fal-401", "fal-403", "fal-404", "fal-malformed", "fal-missing-url", "byteplus-missing-url"} {
		t.Run(scenario, func(t *testing.T) {
			posts := 0
			provider := "fal"
			model := "bytedance/seedance-2.0/fast/text-to-video"
			if strings.HasPrefix(scenario, "byteplus") {
				provider = "byteplus"
				model = "dreamina-seedance-2-0-260128"
			}
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					posts++
					if provider == "fal" {
						w.Write([]byte(`{"request_id":"accepted-task"}`))
					} else {
						w.Write([]byte(`{"id":"accepted-task"}`))
					}
					return
				}
				if provider == "byteplus" {
					w.Write([]byte(`{"status":"succeeded","content":{}}`))
					return
				}
				if strings.HasSuffix(r.URL.Path, "/status") {
					w.Write([]byte(`{"status":"COMPLETED"}`))
					return
				}
				switch scenario {
				case "fal-401":
					w.WriteHeader(401)
				case "fal-403":
					w.WriteHeader(403)
				case "fal-404":
					w.WriteHeader(404)
				case "fal-malformed":
					w.Write([]byte(`not-json`))
				case "fal-missing-url":
					w.Write([]byte(`{"video":{}}`))
				}
			}))
			defer remote.Close()
			cfg := config.Load()
			cfg.StorageRoot = t.TempDir()
			cfg.FalAPIKey = "fal-key"
			cfg.FalBaseURL = remote.URL
			cfg.BytePlusAPIKey = "ark-key"
			cfg.BytePlusBaseURL = remote.URL
			d, err := db.Open(filepath.Join(t.TempDir(), "db.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			job := &models.RenderJob{Provider: provider, ProviderEndpoint: remote.URL, Model: model, Status: "pending", RequestJSON: json.RawMessage(`{"prompt":"Cat","duration":5,"aspect_ratio":"16:9"}`)}
			if err = d.CreateRenderJob(job); err != nil {
				t.Fatal(err)
			}
			pool := NewWorkerPool(cfg, d, events.NewBroker(), media.NewMediaEngine())
			defer pool.Stop()
			pool.pollInterval = time.Millisecond
			if err = pool.processJob(job.ID); err == nil {
				t.Fatal("retrieval anomaly was treated as success")
			}
			saved, _ := d.GetRenderJob(job.ID)
			if saved.Status != "reconciliation_required" || saved.ProviderJobID == nil || *saved.ProviderJobID != "accepted-task" {
				t.Fatalf("completed paid task lost its recovery fence: %+v", saved)
			}
			fresh := &models.RenderJob{Provider: provider, Model: model, Status: "pending"}
			if _, err = d.CreateRenderRetry(job.ID, fresh); err == nil {
				t.Fatal("uncertain completed job permitted new paid retry")
			}
			pool.processJob(job.ID)
			if posts != 1 {
				t.Fatal("worker resubmitted existing task", posts)
			}
		})
	}
}

func TestWorkerPreservesNativeAudioAndLocalRenderUnits(t *testing.T) {
	var submitted map[string]any
	worker, job := workerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/videos/models":
			w.Write([]byte(`{"data":[{"id":"test/video","supported_durations":[4],"supported_aspect_ratios":["16:9"],"generate_audio":true}]}`))
		case "/videos":
			json.NewDecoder(r.Body).Decode(&submitted)
			w.Write([]byte(`{"id":"native"}`))
		case "/videos/native":
			w.Write([]byte(`{"status":"completed","unsigned_urls":["/videos/native/content"]}`))
		case "/videos/native/content":
			w.Write([]byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"))
		default:
			t.Error("unexpected fixture route", r.URL.Path)
		}
	})
	worker.SetSubmissionValidator(func(context.Context, *models.RenderJob) error { return nil })
	job.RequestJSON = []byte(`{"prompt":"A puppy speaks, with gentle music","duration":4,"aspect_ratio":"16:9","generate_audio":true,"audio_mode":"native","voice_policy":{"mode":"native"},"request_fingerprint":"frozen","render_plan_id":"plan","render_unit":{"key":"plan:0","index":0,"length":3}}`)
	worker.database.UpdateRenderJob(job)
	if err := worker.processJob(job.ID); err != nil {
		t.Fatal(err)
	}
	if submitted["generate_audio"] != true {
		t.Fatal("native audio switched off", submitted)
	}
	for _, key := range []string{"request_fingerprint", "audio_mode", "voice_policy", "render_plan_id", "render_unit"} {
		if submitted[key] != nil {
			t.Fatal("local metadata leaked to provider", key)
		}
	}
	saved, _ := worker.database.GetRenderJob(job.ID)
	var p map[string]any
	json.Unmarshal(saved.RequestJSON, &p)
	if p["request_fingerprint"] != "frozen" || p["render_plan_id"] != "plan" || p["render_unit"].(map[string]any)["key"] != "plan:0" {
		t.Fatal("assembly/reuse metadata lost", p)
	}
}

func TestRenderRefusedForItsKeyMarksTheKeyRejected(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"code":"INVALID_API_KEY","message":"Invalid API key"}`))
	}))
	defer remote.Close()
	host := costs.HostByName("argolink")
	official := host.URL
	host.URL = remote.URL
	defer func() { host.URL = official }()
	cfg := config.Load()
	cfg.StorageRoot = t.TempDir()
	d, err := db.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err = d.SetProviderSecret("argolink", "stale-key", nil); err != nil {
		t.Fatal(err)
	}
	job := &models.RenderJob{Provider: "argolink", Model: "seedance-2.0", Status: "pending", RequestJSON: json.RawMessage(`{"prompt":"Cat","duration":5,"aspect_ratio":"16:9","resolution":"720p"}`)}
	if err = d.CreateRenderJob(job); err != nil {
		t.Fatal(err)
	}
	pool := NewWorkerPool(cfg, d, events.NewBroker(), media.NewMediaEngine())
	defer pool.Stop()
	if err = pool.processJob(job.ID); err == nil {
		t.Fatal("refused render reported success")
	}
	routes := routing.Resolver{Config: cfg, DB: d}
	if check, _ := routes.KeyCheck("argolink"); check.State != providers.KeyRejected || routes.Connected("argolink") {
		t.Fatalf("after a 401 render the key check is %+v", check)
	}
}

// A planned scene clip carries its finished prompt; the worker sends exactly that and
// adds nothing of its own.
func TestWorkerSendsAPlannedClipsFinishedPromptUnchanged(t *testing.T) {
	sent := ""
	worker, job := workerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/videos/models" {
			w.Write([]byte(`{"data":[{"id":"test/video","supported_durations":[4],"supported_aspect_ratios":["16:9"],"supported_frame_images":["first_frame"]}]}`))
			return
		}
		if r.URL.Path == "/videos" {
			var payload map[string]any
			json.NewDecoder(r.Body).Decode(&payload)
			sent, _ = payload["prompt"].(string)
			if payload["final_prompt"] != nil {
				t.Error("the internal field reached the video service")
			}
			w.Write([]byte(`{"id":"upstream"}`))
			return
		}
		w.Write([]byte(`{"status":"failed","error":"mock stop after submission"}`))
	})
	pid, _ := worker.database.GetActiveProjectID()
	scene := &models.Scene{ProjectID: &pid, Title: "Ocean", Summary: "Wave", Duration: 4, AspectRatio: "16:9", SceneJSON: json.RawMessage(`{"generation_brief":{"idea":"x","tone":"gloomy","instruction":"internal note"}}`)}
	worker.database.CreateScene(scene)
	var request map[string]any
	json.Unmarshal(job.RequestJSON, &request)
	request["prompt"], request["final_prompt"] = "everything gathered along the way", "Shot 1: a wave rolls in."
	raw, _ := json.Marshal(request)
	job = &models.RenderJob{ProjectID: &pid, SceneID: &scene.ID, Provider: "openrouter", Model: "test/video", Status: "pending", RequestJSON: raw}
	if err := worker.database.CreateRenderJob(job); err != nil {
		t.Fatal(err)
	}
	_ = worker.processJob(job.ID)
	if sent != "Shot 1: a wave rolls in." {
		t.Fatalf("sent %q", sent)
	}
}

func TestCancelRenderJobPreservesProviderIDAndBlocksWorkerOverwrite(t *testing.T) {
	worker, job := workerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"completed"}`))
	})
	pid := "upstream-keep-1"
	stage := "polling"
	job.Status = models.StatusRunning
	job.Stage = &stage
	job.ProviderJobID = &pid
	if err := worker.database.UpdateRenderJob(job); err != nil {
		t.Fatal(err)
	}

	ok, err := worker.database.CancelRenderJob(job.ID, "Canceled by user.")
	if err != nil || !ok {
		t.Fatalf("CancelRenderJob = (%v, %v), want (true, nil)", ok, err)
	}
	canceledJob, err := worker.database.GetRenderJob(job.ID)
	if err != nil || canceledJob.Status != models.StatusCanceled || canceledJob.ProviderJobID == nil || *canceledJob.ProviderJobID != pid {
		t.Fatalf("expected canceled job preserving provider_job_id=%q, got %+v (err=%v)", pid, canceledJob, err)
	}

	canceledJob.Status = models.StatusFailed
	updated, err := worker.database.UpdateRenderJobIfNotCanceled(canceledJob)
	if err != nil || updated {
		t.Fatalf("UpdateRenderJobIfNotCanceled = (%v, %v), want (false, nil)", updated, err)
	}
	after, _ := worker.database.GetRenderJob(job.ID)
	if after.Status != models.StatusCanceled {
		t.Fatalf("worker overwrite leaked status=%q, want canceled", after.Status)
	}
}

func TestCancelDuringSubmittingMarksReconciliationRequired(t *testing.T) {
	inCreate := make(chan struct{})
	quit := make(chan struct{})
	defer close(quit)
	worker, job := workerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/videos/models" {
			w.Write([]byte(`{"data":[{"id":"test/video","supported_durations":[4],"supported_aspect_ratios":["16:9"]}]}`))
			return
		}
		if r.URL.Path == "/videos" {
			close(inCreate)
			select {
			case <-r.Context().Done():
			case <-quit:
			}
			return
		}
		http.NotFound(w, r)
	})

	done := make(chan error, 1)
	go func() {
		done <- worker.processJob(job.ID)
	}()

	select {
	case <-inCreate:
	case <-time.After(5 * time.Second):
		t.Fatal("worker never entered CreateVideo")
	}

	// Simulate mid-submission cancellation (worker holds stage='submitting').
	if !worker.CancelJob(job.ID) {
		t.Fatal("expected CancelJob to cancel active submitting worker")
	}
	<-done

	saved, err := worker.database.GetRenderJob(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != models.StatusReconciliationRequired {
		t.Fatalf("expected %q when canceled during submitting, got %q", models.StatusReconciliationRequired, saved.Status)
	}
}

func TestBuildRenderPayloadPreservesVoiceTrack(t *testing.T) {
	worker, job := workerFixture(t, http.NotFound)
	pid, _ := worker.database.GetActiveProjectID()
	job.ProjectID = &pid
	job.RequestJSON = json.RawMessage(`{"final_prompt":"Ada speaks","duration":4,"aspect_ratio":"16:9","voice_track":"voicetrack_abc123","audio_urls":["https://example.com/v.mp3"]}`)
	resolver := routing.Resolver{Config: worker.cfg, DB: worker.database}
	client := providers.NewOpenRouterClient("")
	payload, err := worker.buildRenderPayload(context.Background(), job, client, resolver)
	if err != nil {
		t.Fatalf("buildRenderPayload failed: %v", err)
	}
	if payload["voice_track"] != "voicetrack_abc123" {
		t.Fatalf("expected voice_track preserved in payload, got %#v", payload["voice_track"])
	}
}

func TestWorkerSequentialUnitDependsOnPredecessorTailFrame(t *testing.T) {
	if _, err := os.Stat("/usr/bin/ffmpeg"); err != nil {
		if _, err2 := exec.LookPath("ffmpeg"); err2 != nil {
			t.Skip("ffmpeg unavailable")
		}
	}
	var mu sync.Mutex
	submissions := []map[string]any{}
	worker, job1 := workerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/videos/models" {
			w.Write([]byte(`{"data":[{"id":"test/video","supported_durations":[4],"supported_aspect_ratios":["16:9"],"supported_frame_images":["first_frame"]}]}`))
			return
		}
		if r.URL.Path == "/videos" {
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			mu.Lock()
			submissions = append(submissions, payload)
			n := len(submissions)
			mu.Unlock()
			w.WriteHeader(202)
			w.Write([]byte(fmt.Sprintf(`{"id":"up-%d"}`, n)))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/videos/up-") && !strings.HasSuffix(r.URL.Path, "/content") {
			w.Write([]byte(`{"status":"completed"}`))
			return
		}
		// Return a tiny valid MP4 so ExtractTailFramePNG succeeds cleanly.
		tmp := filepath.Join(t.TempDir(), "clip.mp4")
		if out, err := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "color=c=red:s=64x64:r=24:d=1", "-t", "1", "-c:v", "libx264", "-pix_fmt", "yuv420p", tmp).CombinedOutput(); err != nil {
			http.Error(w, string(out), 500)
			return
		}
		b, _ := os.ReadFile(tmp)
		w.Write(b)
	})
	pid, _ := worker.database.GetActiveProjectID()
	job1.ProjectID = &pid
	worker.database.UpdateRenderJob(job1)
	job2 := &models.RenderJob{
		ProjectID:   &pid,
		Provider:    "openrouter",
		Model:       "test/video",
		Status:      models.StatusPending,
		RequestJSON: json.RawMessage(fmt.Sprintf(`{"prompt":"Continuation unit","duration":4,"aspect_ratio":"16:9","depends_on_job_id":%q}`, job1.ID)),
	}
	if err := worker.database.CreateRenderJob(job2); err != nil {
		t.Fatal(err)
	}

	if err := worker.processJob(job1.ID); err != nil {
		t.Fatalf("predecessor job1 failed: %v", err)
	}
	if err := worker.processJob(job2.ID); err != nil {
		t.Fatalf("dependent job2 failed: %v", err)
	}
	if len(submissions) != 2 {
		t.Fatalf("expected 2 submissions, got %d", len(submissions))
	}
	if submissions[1]["depends_on_job_id"] != nil {
		t.Fatalf("depends_on_job_id must not leak to provider payload")
	}
	frames, _ := submissions[1]["frame_images"].([]any)
	if len(frames) == 0 {
		t.Fatalf("expected extracted tail frame bound as first_frame on job2 submission, got %+v", submissions[1])
	}
}
