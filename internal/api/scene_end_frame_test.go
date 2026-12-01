package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"videoflow-go/internal/models"
	"videoflow-go/internal/providers"
	"videoflow-go/internal/seedance"
)

func TestFirstImageOnlyChainingAndEndingFrameTransitions(t *testing.T) {
	png := validTestPNG(t)
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			w.Write([]byte(`{"data":[{"id":"openai/gpt-4o-mini","architecture":{"output_modalities":["text"]}}]}`))
		case "/chat/completions":
			var body struct {
				Messages []struct{ Content string }
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			reply := `{"prompt":"Boy enters sunlit classroom"}`
			if len(body.Messages) > 0 && strings.Contains(body.Messages[0].Content, "Seedance") {
				reply = `{"prompt":""}`
			}
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}}}})
		case "/images/models":
			w.Write([]byte(`{"data":[{"id":"openai/gpt-image-1","supported_parameters":{"aspect_ratio":{"type":"enum","values":["9:16"]},"input_references":{"type":"range","min":0,"max":8}}}]}`))
		case "/images":
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(png), "media_type": "image/png"}}})
		case "/videos/models":
			w.Write([]byte(`{"data":[{"id":"google/veo-3.1-lite","supported_durations":[4,6,8],"supported_aspect_ratios":["9:16"],"supported_frame_images":["first_frame","last_frame"],"generate_audio":true}]}`))
		default:
			w.Write([]byte(`{}`))
		}
	})
	project, _ := s.database.GetActiveProjectID()
	sess, err := s.database.CreateDirectorSession(project, "codex", "Chaining")
	if err != nil {
		t.Fatal(err)
	}
	s.agents.SetStructuredRunner(func(_ context.Context, name, _, _ string, target any) error {
		if name == "prompt_agent" {
			return json.Unmarshal([]byte(`{"prompt":""}`), target)
		}
		return json.Unmarshal([]byte(`{"prompt":"Boy enters sunlit classroom"}`), target)
	})
	s.database.SetAppSetting("default_video_provider", `"openrouter"`)
	s.database.SetAppSetting("video_model", `"google/veo-3.1-lite"`)
	s.database.SetAppSetting("default_image_provider", `"openrouter"`)
	s.database.SetAppSetting("image_model", `"openai/gpt-image-1"`)

	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, "shared-loc.png"), png, 0600)
	loc := &models.Asset{ProjectID: &project, Type: "location", Name: "Classroom", FilePath: "storage/shared-loc.png", MetadataJSON: []byte(`{"consistency_review":"approved"}`)}
	_ = s.database.CreateAsset(loc)

	script := &models.Script{ProjectID: &project, Idea: "chaining", Title: "Story", Summary: "S1 to S2", DraftJSON: []byte(`{}`)}
	_ = s.database.CreateScript(script)

	s1 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 1, Title: "Opening", Summary: "Boy enters", Duration: 4, AspectRatio: "9:16", CharacterIDsJSON: []byte(`[]`), AssetIDsJSON: voiceJSON([]string{loc.ID}), SceneJSON: []byte(`{}`)}
	_ = s.database.CreateScene(s1)
	_ = s.database.CreateShot(&models.Shot{SceneID: s1.ID, ShotOrder: 1, Duration: 4, Prompt: "Boy walks in"})

	s2 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 2, Title: "Follow-up", Summary: "Boy sits", Duration: 4, AspectRatio: "9:16", CharacterIDsJSON: []byte(`[]`), AssetIDsJSON: voiceJSON([]string{loc.ID}), SceneJSON: []byte(`{}`)}
	_ = s.database.CreateScene(s2)
	_ = s.database.CreateShot(&models.Shot{SceneID: s2.ID, ShotOrder: 1, Duration: 4, Prompt: "Boy sits at desk"})

	// 1. storyboardStory with skipChained=true generates only Scene 1's opening image; chained Scene 2 is skipped.
	storyCtx := context.WithValue(context.Background(), directorBindingKey{}, directorBinding{ProjectID: project, SessionID: sess.ID})
	s1Loaded, _ := s.database.GetScene(s1.ID)
	s2Loaded, _ := s.database.GetScene(s2.ID)
	made, err := s.storyboardStory(storyCtx, []models.Scene{*s1Loaded, *s2Loaded}, true)
	if err != nil {
		t.Fatal(err)
	}
	if made != 1 {
		t.Fatalf("expected 1 storyboard for chained 2-scene story, got %d", made)
	}

	// 2. Custom ending image attached via end_transition="asset" flows into plan, last_frame, and prompt.
	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, "target-end.png"), png, 0600)
	endAsset := &models.Asset{ProjectID: &project, Type: "other", Name: "Close-up Desk", FilePath: "storage/target-end.png", MetadataJSON: []byte(`{"consistency_review":"approved"}`)}
	_ = s.database.CreateAsset(endAsset)

	s1Fresh, _ := s.database.GetScene(s1.ID)
	body := map[string]any{
		"updated_at": s1Fresh.UpdatedAt,
		"settings": map[string]any{
			"audio_mode":         "native",
			"strategy":           "auto",
			"end_transition":     "asset",
			"end_frame_asset_id": endAsset.ID,
		},
	}
	rawBody, _ := json.Marshal(body)
	w := call(t, s, "PUT", "/scenes/"+s1.ID+"/production", string(rawBody))
	if w.Code != 200 {
		t.Fatalf("PUT production = %d %s", w.Code, w.Body.String())
	}
	var plan productionPlan
	if json.Unmarshal(w.Body.Bytes(), &plan) != nil {
		t.Fatal(w.Body.String())
	}
	if !plan.EndFrameSupported || plan.EndFrameAssetID != endAsset.ID || !strings.Contains(plan.EndFrameURL, endAsset.FilePath) {
		t.Fatalf("expected end frame resolved in plan, got %+v", plan)
	}

	// 3. Freezing the video job attaches both first_frame and last_frame + validates clean.
	ctx := guidedStoryContext(storyCtx, project, nil)
	s1Latest, _ := s.database.GetScene(s1.ID)
	res, err := s.renderProductionPlan(ctx, s1Latest, plan, false)
	if err != nil {
		t.Fatal(err)
	}
	resMap := res.(map[string]any)
	jobID, _ := resMap["job_id"].(string)
	job, err := s.database.GetRenderJob(jobID)
	if err != nil {
		t.Fatal(err)
	}
	var reqPayload struct {
		FrameImages []struct {
			FrameType string `json:"frame_type"`
		} `json:"frame_images"`
		DirectorEndFrame string `json:"director_end_frame"`
		FinalPrompt      string `json:"final_prompt"`
		Prompt           string `json:"prompt"`
	}
	if json.Unmarshal(job.RequestJSON, &reqPayload) != nil {
		t.Fatal(string(job.RequestJSON))
	}
	if reqPayload.DirectorEndFrame != endAsset.ID || len(reqPayload.FrameImages) != 2 ||
		reqPayload.FrameImages[0].FrameType != "first_frame" || reqPayload.FrameImages[1].FrameType != "last_frame" {
		t.Fatalf("expected first_frame + last_frame, got %+v", reqPayload)
	}
	if !strings.Contains(reqPayload.FinalPrompt, "closing frame") {
		t.Fatalf("expected final_prompt to direct ending frame, got %q", reqPayload.FinalPrompt)
	}
	if err := s.validateFrozenVideo(ctx, job); err != nil {
		t.Fatalf("validateFrozenVideo rejected end frame: %v", err)
	}
	job.Status = models.StatusSucceeded
	if err := s.database.UpdateRenderJob(job); err != nil {
		t.Fatal(err)
	}

	// 4. Bridging smoothly into next scene's storyboard ("next_storyboard") blocks cleanly if missing,
	// and resolves once next scene has a storyboard.
	s1Latest, _ = s.database.GetScene(s1.ID)
	bodyNextMissing, _ := json.Marshal(map[string]any{
		"updated_at": s1Latest.UpdatedAt,
		"settings": map[string]any{
			"audio_mode":     "native",
			"strategy":       "auto",
			"end_transition": "next_storyboard",
		},
	})
	wMissing := call(t, s, "PUT", "/scenes/"+s1.ID+"/production", string(bodyNextMissing))
	if wMissing.Code != 200 {
		t.Fatalf("PUT next_storyboard (missing board) = %d %s", wMissing.Code, wMissing.Body.String())
	}
	var missingPlan productionPlan
	_ = json.Unmarshal(wMissing.Body.Bytes(), &missingPlan)
	if missingPlan.Blocked == "" || missingPlan.EndFrameAssetID != "" {
		t.Fatalf("expected missing next scene storyboard to block cleanly, got %+v", missingPlan)
	}

	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, "s2-board.png"), png, 0600)
	s2Board := &models.Asset{ProjectID: &project, Type: "storyboard", Name: "S2 Open", FilePath: "storage/s2-board.png", MetadataJSON: voiceJSON(map[string]any{"scene_id": s2.ID, "consistency_review": "approved"})}
	_ = s.database.CreateAsset(s2Board)
	s2Latest, _ := s.database.GetScene(s2.ID)
	s2Latest.AssetIDsJSON = voiceJSON([]string{loc.ID, s2Board.ID})
	_ = s.database.UpdateScene(s2Latest)

	s1Latest, _ = s.database.GetScene(s1.ID)
	bodyNext, _ := json.Marshal(map[string]any{
		"updated_at": s1Latest.UpdatedAt,
		"settings": map[string]any{
			"audio_mode":     "native",
			"strategy":       "auto",
			"end_transition": "next_storyboard",
		},
	})
	wNext := call(t, s, "PUT", "/scenes/"+s1.ID+"/production", string(bodyNext))
	if wNext.Code != 200 {
		t.Fatalf("PUT next_storyboard = %d %s", wNext.Code, wNext.Body.String())
	}
	var nextPlan productionPlan
	_ = json.Unmarshal(wNext.Body.Bytes(), &nextPlan)
	if nextPlan.EndFrameAssetID != s2Board.ID || nextPlan.Blocked != "" {
		t.Fatalf("expected next scene board %s, got %+v", s2Board.ID, nextPlan)
	}

	// 5. Gemini 10s cap with first+last frame is enforced in production planning.
	if err := s.database.SetProviderSecret("gemini", "test-gemini-key", nil); err != nil {
		t.Fatal(err)
	}
	s.database.SetAppSetting("default_video_provider", `"gemini"`)
	s.database.SetAppSetting("video_model", `"`+providers.GeminiVideoModel+`"`)
	s1Latest, _ = s.database.GetScene(s1.ID)
	if gemPlan, e := s.sceneProductionPlan(context.Background(), s1Latest); e != nil || len(gemPlan.Units) != 1 || gemPlan.Units[0].Duration > 10 {
		t.Fatalf("expected Gemini plan capped <=10s with end frame, err=%v plan=%+v", e, gemPlan)
	}
}

func TestSeedance20FallbackIncludesVoiceRulesAndMultiSceneVoiceFirstKeepsAllAudio(t *testing.T) {
	// Verify Seedance 2.0 template fallback preserves VoiceRules even without AI prompt writer.
	prompt := seedance.Compose(seedance.Clip{
		Family:  "seedance-2.0",
		Summary: "Lele greets his cat",
		Audio:   seedance.Native,
		Cast:    []seedance.Character{{Name: "Lele", Look: "6-year-old boy in yellow hoodie", Voice: "bright clear boy voice"}},
		Shots:   []seedance.Shot{{Seconds: 4, Framing: "medium shot", Move: "fixed camera", Action: "Lele smiles"}},
		Lines:   []seedance.Line{{Speaker: "Lele", Text: "Mimi!", Shot: 1}},
	})
	if !strings.Contains(prompt, "Voice: bright clear boy voice") {
		t.Fatalf("expected Seedance 2.0 fallback prompt to preserve character voice rules, got:\n%s", prompt)
	}

	// Verify buildScriptCompositionDraft preserves and offsets voice_first Audio tracks across scenes.
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()
	script := &models.Script{ProjectID: &project, Idea: "voices", Title: "Voices", Summary: "Multi scene", DraftJSON: []byte(`{}`)}
	_ = s.database.CreateScript(script)

	s1 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 1, Title: "Scene 1", Summary: "One", Duration: 4, AspectRatio: "9:16"}
	_ = s.database.CreateScene(s1)
	_ = s.database.CreateShot(&models.Shot{SceneID: s1.ID, ShotOrder: 1, Duration: 4, Prompt: "S1"})

	s2 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 2, Title: "Scene 2", Summary: "Two", Duration: 4, AspectRatio: "9:16"}
	_ = s.database.CreateScene(s2)
	_ = s.database.CreateShot(&models.Shot{SceneID: s2.ID, ShotOrder: 1, Duration: 4, Prompt: "S2"})

	makeMP4 := func(name string) string {
		rel := "storage/outputs/" + name
		full := filepath.Join(s.cfg.StorageRoot, "outputs", name)
		_ = os.MkdirAll(filepath.Dir(full), 0755)
		if b, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c=black:s=160x90:r=24", "-t", "4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-y", full).CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
		return rel
	}
	makeMP3 := func(id string) {
		full := filepath.Join(s.cfg.StorageRoot, "assets", id+".mp3")
		_ = os.MkdirAll(filepath.Dir(full), 0755)
		if b, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=44100", "-t", "2", "-c:a", "libmp3lame", "-y", full).CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
		_ = s.database.CreateUploadedAsset(&models.Asset{ID: id, ProjectID: &project, Type: "voice_track", Name: id, FilePath: "storage/assets/" + id + ".mp3", TagsJSON: []byte("[]"), MetadataJSON: []byte(`{"seconds":2}`)})
	}

	makeMP3("vt1")
	makeMP3("vt2")
	for i, sc := range []*models.Scene{s1, s2} {
		vt := []string{"vt1", "vt2"}[i]
		job := &models.RenderJob{
			ProjectID: &project, SceneID: &sc.ID, Provider: "argolink", Model: "seedance-2.0", Status: models.StatusSucceeded,
			RequestJSON: voiceJSON(map[string]any{"voice_track": vt}),
		}
		_ = s.database.CreateRenderJob(job)
		_ = s.database.CreateRenderOutput(&models.RenderOutput{RenderJobID: job.ID, VideoPath: makeMP4(sc.ID + ".mp4")})
	}

	manifest, code, err := s.buildScriptCompositionDraft(context.Background(), project, script.ID)
	if err != nil {
		t.Fatalf("buildScriptCompositionDraft (%d): %v", code, err)
	}
	if len(manifest.Clips) != 2 || len(manifest.Audio) != 2 {
		t.Fatalf("expected 2 video clips and 2 voice_first audio tracks, got clips=%d audio=%d", len(manifest.Clips), len(manifest.Audio))
	}
	if manifest.Audio[0].Start != 0 || manifest.Audio[1].Start != 4 {
		t.Fatalf("expected voice track starts [0, 4], got [%v, %v]", manifest.Audio[0].Start, manifest.Audio[1].Start)
	}
}
