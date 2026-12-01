package api

import (
	"bytes"
	"context"
	"encoding/base64"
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
)

func TestShouldChainFromPrevious(t *testing.T) {
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) { t.Fatal("no network") })
	project, _ := s.database.GetActiveProjectID()
	locA := &models.Asset{ProjectID: &project, Type: "location", Name: "Cafe"}
	locB := &models.Asset{ProjectID: &project, Type: "location", Name: "Park"}
	_ = s.database.CreateAsset(locA)
	_ = s.database.CreateAsset(locB)
	ch1 := &models.Character{ProjectID: &project, Name: "Hero"}
	ch2 := &models.Character{ProjectID: &project, Name: "Villain"}
	_ = s.database.CreateCharacter(ch1)
	_ = s.database.CreateCharacter(ch2)

	prevSameLoc := &models.Scene{ProjectID: &project, Title: "S1", AssetIDsJSON: voiceJSON([]string{locA.ID})}
	currSameLoc := &models.Scene{ProjectID: &project, Title: "S2", AssetIDsJSON: voiceJSON([]string{locA.ID})}
	currDiffLoc := &models.Scene{ProjectID: &project, Title: "S2b", AssetIDsJSON: voiceJSON([]string{locB.ID})}
	currForceChain := &models.Scene{ProjectID: &project, Title: "S2c", AssetIDsJSON: voiceJSON([]string{locB.ID}), SceneJSON: voiceJSON(map[string]any{"production": productionSettings{Transition: "last_frame"}})}
	currForceCut := &models.Scene{ProjectID: &project, Title: "S2d", AssetIDsJSON: voiceJSON([]string{locA.ID}), SceneJSON: voiceJSON(map[string]any{"production": productionSettings{Transition: "storyboard"}})}
	prevCast := &models.Scene{ProjectID: &project, Title: "S1c", CharacterIDsJSON: voiceJSON([]string{ch1.ID})}
	currCast := &models.Scene{ProjectID: &project, Title: "S2e", CharacterIDsJSON: voiceJSON([]string{ch1.ID})}
	currOtherCast := &models.Scene{ProjectID: &project, Title: "S2f", CharacterIDsJSON: voiceJSON([]string{ch2.ID})}

	if !s.shouldChainFromPrevious(prevSameLoc, currSameLoc) {
		t.Fatal("expected auto chaining on matching location")
	}
	if s.shouldChainFromPrevious(prevSameLoc, currDiffLoc) {
		t.Fatal("expected hard cut across distinct locations")
	}
	if !s.shouldChainFromPrevious(prevSameLoc, currForceChain) {
		t.Fatal("expected transition=last_frame to override distinct location")
	}
	if s.shouldChainFromPrevious(prevSameLoc, currForceCut) {
		t.Fatal("expected transition=storyboard to disable chaining on matching location")
	}
	if s.shouldChainFromPrevious(prevCast, currCast) {
		t.Fatal("expected unpinned cast-only scenes to use their own storyboard instead of auto-chaining across locations")
	}
	if s.shouldChainFromPrevious(prevCast, currOtherCast) {
		t.Fatal("expected hard cut when cast does not overlap and no location is pinned")
	}
	note := styleContinuityNote("Peach Garden", true)
	if !strings.Contains(note, "distinct setting") || strings.Contains(note, "where everyone stands") {
		t.Fatalf("unexpected styleContinuityNote: %q", note)
	}
}

func TestSceneProductionPlanChainingState(t *testing.T) {
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/videos/models" {
			w.Write([]byte(`{"data":[{"id":"google/veo-3.1-lite","supported_durations":[4],"supported_aspect_ratios":["9:16"],"supported_frame_images":["first_frame"]}]}`))
			return
		}
		t.Fatalf("unexpected call %s", r.URL.Path)
	})
	project, _ := s.database.GetActiveProjectID()
	s.database.SetAppSetting("default_video_provider", `"openrouter"`)
	s.database.SetAppSetting("video_model", `"google/veo-3.1-lite"`)

	loc := &models.Asset{ProjectID: &project, Type: "location", Name: "Workshop"}
	_ = s.database.CreateAsset(loc)
	script := &models.Script{ProjectID: &project, Idea: "build", Title: "Build", Summary: "build", DraftJSON: []byte("{}")}
	_ = s.database.CreateScript(script)

	s1 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 1, Title: "Part 1", Summary: "Open", Duration: 4, AspectRatio: "9:16", AssetIDsJSON: voiceJSON([]string{loc.ID})}
	s2 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 2, Title: "Part 2", Summary: "Continue", Duration: 4, AspectRatio: "9:16", AssetIDsJSON: voiceJSON([]string{loc.ID})}
	_ = s.database.CreateScene(s1)
	_ = s.database.CreateScene(s2)
	for _, sc := range []*models.Scene{s1, s2} {
		_ = s.database.CreateShot(&models.Shot{SceneID: sc.ID, ShotOrder: 1, Duration: 4, Prompt: "Do action"})
	}

	pendingPlan, err := s.sceneProductionPlan(t.Context(), s2)
	if err != nil {
		t.Fatal(err)
	}
	if !pendingPlan.ChainPending || pendingPlan.ChainFromScene != "Part 1" || pendingPlan.ChainFromOutput != "" {
		t.Fatalf("expected pending chain before Part 1 completes: %+v", pendingPlan)
	}

	// Complete Part 1 with a rendered output -> Part 2 switches to ChainFromOutput with 0 storyboards.
	key1, _ := s.sceneProductionPlan(t.Context(), s1)
	job1 := &models.RenderJob{ProjectID: &project, SceneID: &s1.ID, Provider: "openrouter", Model: "google/veo-3.1-lite", Status: models.StatusSucceeded, RequestJSON: voiceJSON(map[string]any{"render_unit": renderUnit{Key: key1.ID + ":0", Index: 0, Count: 1}})}
	_ = s.database.CreateRenderJob(job1)
	out1 := &models.RenderOutput{RenderJobID: job1.ID, VideoPath: "storage/part1.mp4"}
	_ = s.database.CreateRenderOutput(out1)

	chainedPlan, err := s.sceneProductionPlan(t.Context(), s2)
	if err != nil {
		t.Fatal(err)
	}
	if chainedPlan.ChainPending || chainedPlan.ChainFromOutput != out1.ID || chainedPlan.ChainFromScene != "Part 1" {
		t.Fatalf("expected ChainFromOutput=%s, got %+v", out1.ID, chainedPlan)
	}
	if spend := productionSpend(chainedPlan, false); spend.Storyboards != 0 {
		t.Fatalf("chained plan should quote 0 storyboards, got %+v", spend)
	}
}

func TestAutopilotKeyframesOnlyStopsBeforeVideo(t *testing.T) {
	fastAutopilot(t)
	var imageCalls atomic.Int32
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			w.Write([]byte(`{"data":[{"id":"openai/gpt-4o-mini","architecture":{"output_modalities":["text"]}}]}`))
		case "/chat/completions":
			var body struct{ Messages []struct{ Content string } }
			_ = json.NewDecoder(r.Body).Decode(&body)
			sys := ""
			if len(body.Messages) > 0 {
				sys = body.Messages[0].Content
			}
			content := `{"prompt":"Opening scene frame"}`
			if strings.Contains(sys, "real_people") || strings.Contains(sys, "stand-in") || strings.Contains(sys, "real people") {
				content = `{"real_people":[]}`
			}
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
		case "/videos/models":
			w.Write([]byte(`{"data":[{"id":"google/veo-3.1-lite","supported_durations":[4],"supported_aspect_ratios":["9:16"],"supported_frame_images":["first_frame"]}]}`))
		case "/images/models":
			w.Write([]byte(`{"data":[{"id":"openai/gpt-image-2","supported_parameters":{"input_references":{"type":"array"},"aspect_ratio":{"type":"enum","values":["9:16","1:1"]}}}]}`))
		case "/images":
			imageCalls.Add(1)
			json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=", "media_type": "image/png"}}})
		default:
			t.Fatalf("unexpected provider call %s %s", r.Method, r.URL.Path)
		}
	})
	project, _ := s.database.GetActiveProjectID()
	s.database.SetAppSetting("default_video_provider", `"openrouter"`)
	s.database.SetAppSetting("video_model", `"google/veo-3.1-lite"`)

	script := &models.Script{ProjectID: &project, Idea: "photos", Title: "Photos", Summary: "photos", DraftJSON: []byte("{}")}
	_ = s.database.CreateScript(script)
	s1 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 1, Title: "Scene A", Summary: "Start", Duration: 4, AspectRatio: "9:16"}
	s2 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 2, Title: "Scene B", Summary: "End", Duration: 4, AspectRatio: "9:16"}
	_ = s.database.CreateScene(s1)
	_ = s.database.CreateScene(s2)
	for _, sc := range []*models.Scene{s1, s2} {
		_ = s.database.CreateShot(&models.Shot{SceneID: sc.ID, ShotOrder: 1, Duration: 4, Prompt: "Act"})
	}

	w := call(t, s, "POST", "/autopilot/finish?background=true", fmt.Sprintf(`{"script_id":%q,"keyframes_only":true}`, script.ID))
	if w.Code != 202 {
		t.Fatalf("start keyframes_only: %d %s", w.Code, w.Body.String())
	}
	var started struct {
		ID string `json:"op_id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &started)
	var op *models.Op
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); {
		op, _ = s.database.GetOp(started.ID)
		if op.Status == models.StatusSucceeded {
			break
		}
		if op.Status == models.StatusFailed {
			t.Fatalf("keyframes_only op failed: %v", op.Error)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if op.Status != models.StatusSucceeded {
		t.Fatal("keyframes_only op did not complete")
	}
	var res struct {
		KeyframesOnly bool `json:"keyframes_only"`
		Photos        []struct {
			SceneID string `json:"scene_id"`
			AssetID string `json:"asset_id"`
		} `json:"photos"`
	}
	if json.Unmarshal(op.ResultJSON, &res) != nil || !res.KeyframesOnly || len(res.Photos) != 2 {
		t.Fatalf("unexpected result: %s", op.ResultJSON)
	}
	if imageCalls.Load() != 2 {
		t.Fatalf("expected 2 storyboard image calls, got %d", imageCalls.Load())
	}
	jobs, _ := s.database.ListRenderJobs(project)
	if len(jobs) != 0 {
		t.Fatalf("keyframes_only created %d video jobs, want 0", len(jobs))
	}
}

func TestAutopilotSequentialChainingUsesPreviousTailFrame(t *testing.T) {
	fastAutopilot(t)
	prevExtractor := tailFrameExtractor
	tinyPNG, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	tailFrameExtractor = func(ctx context.Context, videoPath string, cutAt float64) ([]byte, error) {
		return tinyPNG, nil
	}
	t.Cleanup(func() { tailFrameExtractor = prevExtractor })

	var imageCalls atomic.Int32
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			w.Write([]byte(`{"data":[{"id":"openai/gpt-4o-mini","architecture":{"output_modalities":["text"]}}]}`))
		case "/chat/completions":
			var body struct{ Messages []struct{ Content string } }
			_ = json.NewDecoder(r.Body).Decode(&body)
			sys := ""
			if len(body.Messages) > 0 {
				sys = body.Messages[0].Content
			}
			content := `{"prompt":"Opening scene frame","verdict":"pass","issues":[]}`
			if strings.Contains(sys, "real_people") || strings.Contains(sys, "stand-in") || strings.Contains(sys, "real people") {
				content = `{"real_people":[]}`
			}
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
		case "/videos/models":
			w.Write([]byte(`{"data":[{"id":"google/veo-3.1-lite","supported_durations":[4],"supported_aspect_ratios":["9:16"],"supported_frame_images":["first_frame"]}]}`))
		case "/images/models":
			w.Write([]byte(`{"data":[{"id":"openai/gpt-image-2","supported_parameters":{"input_references":{"type":"array"},"aspect_ratio":{"type":"enum","values":["9:16","1:1"]}}}]}`))
		case "/images":
			imageCalls.Add(1)
			json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(tinyPNG), "media_type": "image/png"}}})
		default:
			t.Fatalf("unexpected provider call %s %s", r.Method, r.URL.Path)
		}
	})
	project, _ := s.database.GetActiveProjectID()
	s.database.SetAppSetting("default_video_provider", `"openrouter"`)
	s.database.SetAppSetting("video_model", `"google/veo-3.1-lite"`)

	loc := &models.Asset{ProjectID: &project, Type: "location", Name: "Studio", FilePath: "storage/loc.png"}
	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, "loc.png"), tinyPNG, 0600)
	_ = s.database.CreateAsset(loc)

	script := &models.Script{ProjectID: &project, Idea: "chain", Title: "Chain", Summary: "chain", DraftJSON: []byte("{}")}
	_ = s.database.CreateScript(script)
	s1 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 1, Title: "Scene 1", Summary: "Enter", Duration: 4, AspectRatio: "9:16", AssetIDsJSON: voiceJSON([]string{loc.ID})}
	s2 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 2, Title: "Scene 2", Summary: "Speak", Duration: 4, AspectRatio: "9:16", AssetIDsJSON: voiceJSON([]string{loc.ID})}
	_ = s.database.CreateScene(s1)
	_ = s.database.CreateScene(s2)
	for _, sc := range []*models.Scene{s1, s2} {
		_ = s.database.CreateShot(&models.Shot{SceneID: sc.ID, ShotOrder: 1, Duration: 4, Prompt: "Act"})
	}

	w := call(t, s, "POST", "/autopilot/finish?background=true", fmt.Sprintf(`{"script_id":%q,"videos_only":true,"full_auto":true}`, script.ID))
	if w.Code != 202 {
		t.Fatalf("start autopilot: %d %s", w.Code, w.Body.String())
	}
	var started struct {
		ID string `json:"op_id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &started)

	// Wait for Scene 1 job to enqueue; Scene 2 must NOT exist yet while Scene 1 is running.
	var job1 models.RenderJob
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		jobs, _ := s.database.ListRenderJobs(project)
		if len(jobs) == 1 && jobs[0].SceneID != nil && *jobs[0].SceneID == s1.ID {
			job1 = jobs[0]
			break
		}
		if len(jobs) > 1 {
			t.Fatalf("scene 2 started before scene 1 finished: %d jobs", len(jobs))
		}
		time.Sleep(5 * time.Millisecond)
	}
	if job1.ID == "" {
		t.Fatal("scene 1 job never enqueued")
	}

	// Complete Scene 1 and create its rendered video output.
	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, "scene1.mp4"), []byte("mp4"), 0600)
	out1 := &models.RenderOutput{RenderJobID: job1.ID, VideoPath: "storage/scene1.mp4"}
	_ = s.database.CreateRenderOutput(out1)
	job1.Status = models.StatusSucceeded
	_ = s.database.UpdateRenderJob(&job1)

	// Wait for Scene 2 job to enqueue, then complete it.
	var job2 models.RenderJob
	for time.Now().Before(deadline) {
		jobs, _ := s.database.ListRenderJobs(project)
		for _, j := range jobs {
			if j.SceneID != nil && *j.SceneID == s2.ID {
				job2 = j
			}
		}
		if job2.ID != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if job2.ID == "" {
		t.Fatal("scene 2 job never enqueued after scene 1 completed")
	}
	var payload2 struct {
		ChainedFrom string `json:"chained_from_output"`
		ChainScene  string `json:"chain_from_scene"`
		FinalPrompt string `json:"final_prompt"`
		Frames      []struct {
			FrameType string `json:"frame_type"`
			ImageURL  struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"frame_images"`
	}
	if err := json.Unmarshal(job2.RequestJSON, &payload2); err != nil {
		t.Fatal(err)
	}
	if payload2.ChainedFrom != out1.ID || payload2.ChainScene != "Scene 1" {
		t.Fatalf("scene 2 not chained to %s: %+v", out1.ID, payload2)
	}
	if len(payload2.Frames) != 1 || payload2.Frames[0].FrameType != "first_frame" || !strings.HasPrefix(payload2.Frames[0].ImageURL.URL, "data:image/png;base64,") {
		t.Fatalf("scene 2 missing lossless PNG first_frame: %+v", payload2.Frames)
	}
	if imageCalls.Load() != 1 {
		t.Fatalf("expected only 1 storyboard generated (Scene 1 only, skipped throwaway for chained Scene 2), got %d", imageCalls.Load())
	}
	// Cleanly finish Scene 2 so background op terminates before test teardown.
	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, "scene2.mp4"), []byte("mp4"), 0600)
	_ = s.database.CreateRenderOutput(&models.RenderOutput{RenderJobID: job2.ID, VideoPath: "storage/scene2.mp4"})
	job2.Status = models.StatusSucceeded
	_ = s.database.UpdateRenderJob(&job2)
	for time.Now().Before(deadline) {
		if op, _ := s.database.GetOp(started.ID); op.Status != models.StatusRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestExtractTailFrameWithRealFFmpeg(t *testing.T) {
	mp4 := filepath.Join(t.TempDir(), "sample.mp4")
	cmd := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc=duration=1:size=160x90:rate=10", "-pix_fmt", "yuv420p", mp4)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg synthetic video creation failed: %v\n%s", err, string(out))
	}
	pngBytes, err := extractTailFrame(t.Context(), mp4, 0)
	if err != nil {
		t.Fatalf("extractTailFrame failed: %v", err)
	}
	pngMagic := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	if len(pngBytes) < len(pngMagic) || !bytes.Equal(pngBytes[:len(pngMagic)], pngMagic) {
		t.Fatalf("extractTailFrame did not return a PNG (%d bytes)", len(pngBytes))
	}
}
