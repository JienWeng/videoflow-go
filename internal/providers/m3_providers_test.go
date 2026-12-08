package providers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCustomModelSlugsAcrossProviders(t *testing.T) {
	ctx := context.Background()
	fal := NewFalClientAt("fal-key", "https://queue.fal.run", FalVideoModel)
	if _, err := fal.Model(ctx, RetiredFalReferenceVideoModel, "video"); !errors.Is(err, ErrRetiredClip) {
		t.Fatalf("expected ErrRetiredClip for retired model, got %v", err)
	}
	if _, err := fal.Model(ctx, "google/veo-3.1-lite", "video"); err == nil {
		t.Fatal("expected OpenRouter namespace rejected on fal")
	}
	if _, err := fal.Model(ctx, "../evil/model", "video"); err == nil {
		t.Fatal("expected path traversal slug rejected on fal")
	}
	if m, err := fal.Model(ctx, "fal-ai/kling-video/v2/master/image-to-video", "video"); err != nil || m == nil {
		t.Fatalf("expected custom fal video slug accepted, got err=%v", err)
	}
	if m, err := fal.Model(ctx, "fal-ai/flux/dev", "image"); err != nil || m == nil {
		t.Fatalf("expected custom fal image slug accepted, got err=%v", err)
	}

	bp := NewBytePlusClientAt("bp-key", BytePlusURL)
	if m, err := bp.Model(ctx, "ep-2026-custom-seedance", "video"); err != nil || m == nil {
		t.Fatalf("expected custom BytePlus slug accepted, got err=%v", err)
	}
	if _, err := bp.Model(ctx, "google/veo-3.1-lite", "video"); err == nil {
		t.Fatal("expected OpenRouter slash slug rejected on BytePlus")
	}

	host := NewHostClient("argolink", "ak-key", "https://argolink.io/v1")
	if m, err := host.Model(ctx, "kling-v2-pro", "video"); err != nil || m == nil || m.ReferenceImages != 9 {
		t.Fatalf("expected custom ArgoLink video slug accepted, got m=%+v err=%v", m, err)
	}

	gem := NewGeminiImages("gem-key", GeminiURL, GeminiVideoModel)
	if m, err := gem.Model(ctx, "gemini-omni-2.0-preview", "video"); err != nil || m == nil {
		t.Fatalf("expected custom gemini-omni-* slug accepted, got err=%v", err)
	}
	if _, err := gem.Model(ctx, "veo-3.1-generate-preview", "video"); err == nil {
		t.Fatal("expected retired veo model rejected on Gemini")
	}
}

func TestFalEditScopingVideoVariantsAndCancel(t *testing.T) {
	var paths []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch r.Method + " " + r.URL.Path {
		case "POST /fal-ai/flux/dev":
			w.Write([]byte(`{"request_id":"img-1"}`))
		case "GET /fal-ai/flux/requests/img-1/status":
			w.Write([]byte(`{"status":"COMPLETED"}`))
		case "GET /fal-ai/flux/requests/img-1":
			json.NewEncoder(w).Encode(map[string]any{"images": []any{map[string]string{"url": srv.URL + "/out.png"}}})
		case "GET /out.png":
			w.Write([]byte{137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 0})
		case "GET /fal-ai/kling-video/requests/vid-v/status", "GET /fal-ai/kling-video/requests/vid-o/status":
			w.Write([]byte(`{"status":"COMPLETED"}`))
		case "GET /fal-ai/kling-video/requests/vid-v":
			w.Write([]byte(`{"videos":[{"url":"https://cdn.example/v1.mp4"}]}`))
		case "GET /fal-ai/kling-video/requests/vid-o":
			w.Write([]byte(`{"output":{"video":{"url":"https://cdn.example/v2.mp4"}}}`))
		case "PUT /fal-ai/kling-video/requests/vid-c/cancel":
			w.Write([]byte(`{"status":"CANCELLED"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	falImg := NewFalClientAt("fal-key", srv.URL, "fal-ai/flux/dev")
	imgs, err := falImg.GenerateImages(context.Background(), map[string]any{
		"model":            "fal-ai/flux/dev",
		"prompt":           "Cyberpunk street",
		"aspect_ratio":     "16:9",
		"input_references": []map[string]any{{"image_url": map[string]string{"url": "data:image/png;base64,aA=="}}},
	})
	if err != nil || len(imgs) != 1 {
		t.Fatalf("custom fal image gen failed: %v %v", imgs, err)
	}
	if len(paths) == 0 || paths[0] != "POST /fal-ai/flux/dev" {
		t.Fatalf("expected non-nano-banana fal model NOT to append /edit, got paths=%v", paths)
	}

	falVid := NewFalClientAt("fal-key", srv.URL, "fal-ai/kling-video/v2/master/image-to-video")
	if st, urls, err := falVid.GetVideo(context.Background(), "vid-v"); err != nil || st != "completed" || urls[0] != "https://cdn.example/v1.mp4" {
		t.Fatalf("videos[0].url extraction failed: %s %v %v", st, urls, err)
	}
	if st, urls, err := falVid.GetVideo(context.Background(), "vid-o"); err != nil || st != "completed" || urls[0] != "https://cdn.example/v2.mp4" {
		t.Fatalf("output.video.url extraction failed: %s %v %v", st, urls, err)
	}
	if err := falVid.CancelVideo(context.Background(), "vid-c"); err != nil {
		t.Fatalf("fal CancelVideo failed: %v", err)
	}
}

func TestBytePlusCancelVideo(t *testing.T) {
	var gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		w.WriteHeader(200)
	}))
	defer srv.Close()
	bp := NewBytePlusClientAt("ark-key", srv.URL)
	if err := bp.CancelVideo(context.Background(), "ark-123"); err != nil {
		t.Fatalf("BytePlus CancelVideo failed: %v", err)
	}
	if gotMethod != "DELETE" || gotPath != "/contents/generations/tasks/ark-123" {
		t.Fatalf("unexpected BytePlus cancel call: %s %s", gotMethod, gotPath)
	}
}

func TestCustomMediaClientLifecycle(t *testing.T) {
	tinyPNG := base64.StdEncoding.EncodeToString([]byte{137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 0})
	mp4 := []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom")
	deleted := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer custom-secret" {
			t.Errorf("missing bearer auth: %q", r.Header.Get("Authorization"))
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /models":
			w.Write([]byte(`{"data":[{"id":"my-sora-2"}]}`))
		case "POST /images/generations":
			w.Write([]byte(`{"data":[{"b64_json":"` + tinyPNG + `"}]}`))
		case "POST /videos":
			w.Write([]byte(`{"id":"cjob-1"}`))
		case "GET /videos/cjob-1":
			w.Write([]byte(`{"status":"completed"}`))
		case "GET /videos/cjob-1/content":
			w.Write(mp4)
		case "DELETE /videos/cjob-1":
			deleted = true
			w.WriteHeader(200)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewCustomMediaClient("custom-secret", srv.URL, "my-sora-2")
	ctx := context.Background()
	models, err := c.Models(ctx, "video")
	if err != nil || len(models) != 1 || models[0].ID != "my-sora-2" {
		t.Fatalf("Models = %+v err=%v", models, err)
	}
	imgs, err := c.GenerateImages(ctx, map[string]any{"model": "my-flux", "prompt": "Neon cityscape"})
	if err != nil || len(imgs) != 1 {
		t.Fatalf("GenerateImages = %v err=%v", imgs, err)
	}
	vidID, err := c.CreateVideo(ctx, map[string]any{"model": "my-sora-2", "prompt": "Fast train through mountains", "duration": 8, "resolution": "1080p"})
	if err != nil || vidID != "cjob-1" {
		t.Fatalf("CreateVideo = %q err=%v", vidID, err)
	}
	data, err := c.VideoContent(ctx, vidID, 0)
	if err != nil || string(data) != string(mp4) {
		t.Fatalf("VideoContent failed: err=%v len=%d", err, len(data))
	}
	if err := c.CancelVideo(ctx, vidID); err != nil || !deleted {
		t.Fatalf("CancelVideo failed: err=%v deleted=%v", err, deleted)
	}
}

func TestRetryAfterHeaderAndOptInCustomEndpointsSSRF(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "4")
		w.WriteHeader(429)
		w.Write([]byte(`{"error":"rate limited"}`))
	}))
	defer srv.Close()

	c := NewCustomMediaClient("k", srv.URL, "m")
	_, err := c.CreateVideo(context.Background(), map[string]any{"model": "m", "prompt": "cat"})
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Status != 429 || httpErr.RetryAfter != 4*time.Second {
		t.Fatalf("expected 429 with RetryAfter=4s, got %+v err=%v", httpErr, err)
	}

	// Default (VIDEOFLOW_ALLOW_CUSTOM_ENDPOINTS unset): private/http URLs rejected.
	t.Setenv("VIDEOFLOW_ALLOW_CUSTOM_ENDPOINTS", "")
	t.Setenv("VIDEOFLOW_ALLOWED_PRIVATE_HOSTS", "")
	if ValidEndpointURL("http://10.0.0.5:8080/v1") || HostAllowedPrivate("10.0.0.5") {
		t.Fatal("private host accepted when VIDEOFLOW_ALLOW_CUSTOM_ENDPOINTS disabled")
	}

	// Opt-in enabled + allowlisted hosts/CIDRs: allowed hosts work while non-allowlisted metadata IP stays blocked.
	t.Setenv("VIDEOFLOW_ALLOW_CUSTOM_ENDPOINTS", "true")
	t.Setenv("VIDEOFLOW_ALLOWED_PRIVATE_HOSTS", "gpu-node.local,10.0.0.5,192.168.1.0/24")
	if !ValidEndpointURL("http://10.0.0.5:8080/v1") || !ValidEndpointURL("http://192.168.1.44/v1") || !ValidEndpointURL("http://gpu-node.local:8000/v1") {
		t.Fatal("allowlisted private custom endpoint rejected")
	}
	if ValidEndpointURL("http://169.254.169.254/latest") || ValidEndpointURL("https://user:pass@example.com/v1") {
		t.Fatal("non-allowlisted private IP or userinfo URL accepted")
	}
	if !strings.Contains("https://api.example.com", "https://") || !ValidEndpointURL("https://api.example.com/v1") {
		t.Fatal("public HTTPS custom endpoint rejected")
	}
}
