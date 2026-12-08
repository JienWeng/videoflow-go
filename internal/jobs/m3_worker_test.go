package jobs

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"videoflow-go/internal/config"
	"videoflow-go/internal/db"
	"videoflow-go/internal/events"
	"videoflow-go/internal/media"
	"videoflow-go/internal/models"
	"videoflow-go/internal/providers"
	"videoflow-go/internal/routing"
)

func TestWorker429RetryWithRetryAfter(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	var seenRetryAfter []time.Duration
	mp4 := []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom")

	worker, job := workerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/videos/models":
			w.Write([]byte(`{"data":[{"id":"test/video","supported_durations":[4],"supported_aspect_ratios":["16:9"]}]}`))
		case "/videos":
			mu.Lock()
			attempts++
			n := attempts
			mu.Unlock()
			if n <= 2 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(429)
				w.Write([]byte(`{"error":"slow down"}`))
				return
			}
			w.Write([]byte(`{"id":"ok-after-429"}`))
		case "/videos/ok-after-429":
			w.Write([]byte(`{"status":"completed","unsigned_urls":["/videos/ok-after-429/content"]}`))
		case "/videos/ok-after-429/content":
			w.Write(mp4)
		default:
			http.NotFound(w, r)
		}
	})
	worker.retryBackoff = func(attempt int, retryAfter time.Duration) time.Duration {
		seenRetryAfter = append(seenRetryAfter, retryAfter)
		return time.Millisecond
	}

	if err := worker.processJob(job.ID); err != nil {
		t.Fatalf("expected 429 retries to succeed, got %v", err)
	}
	if attempts != 3 {
		t.Fatalf("expected 3 attempts (2 x 429 + 1 success), got %d", attempts)
	}
	if len(seenRetryAfter) != 2 || seenRetryAfter[0] != time.Second || seenRetryAfter[1] != time.Second {
		t.Fatalf("expected Retry-After=1s observed on both 429s, got %v", seenRetryAfter)
	}
	saved, _ := worker.database.GetRenderJob(job.ID)
	if saved.Status != models.StatusSucceeded || saved.ProviderJobID == nil || *saved.ProviderJobID != "ok-after-429" {
		t.Fatalf("unexpected saved job after 429 retry: %+v", saved)
	}
}

func TestWorkerCrossProviderFailoverOnNoCredit(t *testing.T) {
	mp4 := []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom")
	var bpBase string
	falSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(402)
		w.Write([]byte(`{"detail":"Exhausted balance"}`))
	}))
	defer falSrv.Close()

	bpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /contents/generations/tasks":
			w.Write([]byte(`{"id":"ark-fallback"}`))
		case "GET /contents/generations/tasks/ark-fallback":
			json.NewEncoder(w).Encode(map[string]any{"status": "succeeded", "content": map[string]string{"video_url": bpBase + "/out.mp4"}})
		case "GET /out.mp4":
			w.Write(mp4)
		default:
			http.NotFound(w, r)
		}
	}))
	defer bpSrv.Close()
	bpBase = bpSrv.URL

	cfg := config.Load()
	cfg.StorageRoot = t.TempDir()
	cfg.FalAPIKey = "fal-k"
	cfg.FalBaseURL = falSrv.URL
	cfg.BytePlusAPIKey = "bp-k"
	cfg.BytePlusBaseURL = bpBase

	d, err := db.Open(t.TempDir() + "/db.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_ = d.SetAppSetting("video_fallback_providers", `["byteplus"]`)

	job := &models.RenderJob{
		Provider:         "fal",
		ProviderEndpoint: falSrv.URL,
		Model:            "bytedance/seedance-2.0/fast/text-to-video",
		Status:           models.StatusPending,
		RequestJSON:      json.RawMessage(`{"prompt":"A kite flies","duration":5,"aspect_ratio":"16:9"}`),
	}
	if err := d.CreateRenderJob(job); err != nil {
		t.Fatal(err)
	}
	worker := NewWorkerPool(cfg, d, events.NewBroker(), media.NewMediaEngine())
	worker.pollInterval = time.Millisecond
	worker.retryBackoff = func(int, time.Duration) time.Duration { return time.Millisecond }
	defer worker.Stop()

	if err := worker.processJob(job.ID); err != nil {
		t.Fatalf("expected failover to byteplus to succeed, got %v", err)
	}
	saved, _ := d.GetRenderJob(job.ID)
	if saved.Status != models.StatusSucceeded || saved.Provider != "byteplus" || saved.ProviderJobID == nil || *saved.ProviderJobID != "ark-fallback" {
		t.Fatalf("unexpected job state after failover: %+v", saved)
	}
	check, _ := (routing.Resolver{Config: cfg, DB: d}).KeyCheck("fal")
	if check.State != providers.KeyNoCredit {
		t.Fatalf("expected primary fal marked no_credit on 402 failover, got %+v", check)
	}
}

func TestWorkerCancelJobCallsUpstreamVideoCanceler(t *testing.T) {
	pollStarted := make(chan struct{}, 1)
	upstreamCanceled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /bytedance/seedance-2.0/requests/fal-cancel-1/status":
			select {
			case pollStarted <- struct{}{}:
			default:
			}
			w.Write([]byte(`{"status":"IN_PROGRESS"}`))
		case "PUT /bytedance/seedance-2.0/requests/fal-cancel-1/cancel":
			upstreamCanceled = true
			w.Write([]byte(`{"status":"CANCELLED"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := config.Load()
	cfg.StorageRoot = t.TempDir()
	cfg.FalAPIKey = "fal-k"
	cfg.FalBaseURL = srv.URL

	d, err := db.Open(t.TempDir() + "/db.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	pid := "fal-cancel-1"
	stage := "polling"
	job := &models.RenderJob{
		Provider:         "fal",
		ProviderEndpoint: srv.URL,
		Model:            "bytedance/seedance-2.0/fast/text-to-video",
		Status:           models.StatusRunning,
		Stage:            &stage,
		ProviderJobID:    &pid,
		RequestJSON:      json.RawMessage(`{"prompt":"Rain","duration":5}`),
	}
	_ = d.CreateRenderJob(job)

	worker := NewWorkerPool(cfg, d, events.NewBroker(), media.NewMediaEngine())
	worker.pollInterval = 50 * time.Millisecond
	defer worker.Stop()

	done := make(chan error, 1)
	go func() { done <- worker.processJob(job.ID) }()

	select {
	case <-pollStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("worker never polled")
	}
	if !worker.CancelJob(job.ID) {
		t.Fatal("CancelJob returned false")
	}
	<-done
	if !upstreamCanceled {
		t.Fatal("expected CancelJob to invoke upstream FalClient.CancelVideo")
	}
}
