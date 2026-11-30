package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"videoflow-go/internal/models"
)

func validTestPNG(t *testing.T, fill ...color.RGBA) []byte {
	t.Helper()
	c := color.RGBA{R: 220, G: 80, B: 60, A: 255}
	if len(fill) > 0 {
		c = fill[0]
	}
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func waitOpDone(t *testing.T, s *Server, opID string) *models.Op {
	t.Helper()
	for until := time.Now().Add(8 * time.Second); time.Now().Before(until); {
		op, err := s.database.GetOp(opID)
		if err == nil && op.Status != models.StatusRunning {
			return op
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("operation %s timed out", opID)
	return nil
}

func TestSceneStoryboardTweakUsesCurrentImageAsFirstRefAndInvalidatesVideoReuse(t *testing.T) {
	pngA := validTestPNG(t, color.RGBA{R: 220, G: 60, B: 40, A: 255})
	pngLoc := validTestPNG(t, color.RGBA{R: 40, G: 120, B: 220, A: 255})
	pngTweaked := validTestPNG(t, color.RGBA{R: 240, G: 180, B: 40, A: 255})
	var mu sync.Mutex
	var lastRefs []string
	var lastImgPrompt string
	var lastAgentSys string
	var imageCalls atomic.Int32

	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/videos/models":
			w.Write([]byte(`{"data":[{"id":"bytedance/seedance-2.0","supported_durations":[4],"supported_aspect_ratios":["9:16"],"supported_frame_images":["first_frame"]}]}`))
		case "/images/models":
			w.Write([]byte(`{"data":[{"id":"openai/gpt-image-2","supported_parameters":{"input_references":{"type":"array"},"aspect_ratio":{"type":"enum","values":["9:16","16:9"]}}}]}`))
		case "/models":
			w.Write([]byte(`{"data":[{"id":"openai/gpt-4o-mini","architecture":{"output_modalities":["text"]}}]}`))
		case "/chat/completions":
			var body struct {
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			if len(body.Messages) > 0 {
				lastAgentSys = body.Messages[0].Content
			}
			mu.Unlock()
			userPrompt := ""
			if len(body.Messages) > 1 {
				userPrompt = body.Messages[1].Content
			}
			resp, _ := json.Marshal(map[string]any{"prompt": userPrompt})
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(resp)}}}})
		case "/images":
			imageCalls.Add(1)
			var body struct {
				Prompt string `json:"prompt"`
				Refs   []struct {
					ImageURL struct {
						URL string `json:"url"`
					} `json:"image_url"`
				} `json:"input_references"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			refs := make([]string, 0, len(body.Refs))
			for _, ref := range body.Refs {
				refs = append(refs, ref.ImageURL.URL)
			}
			mu.Lock()
			lastRefs = refs
			lastImgPrompt = body.Prompt
			mu.Unlock()
			w.Write([]byte(`{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(pngTweaked) + `","media_type":"image/png"}]}`))
		default:
			t.Fatalf("unexpected provider call %s %s", r.Method, r.URL.Path)
		}
	})
	project, _ := s.database.GetActiveProjectID()
	s.database.SetAppSetting("default_video_provider", `"openrouter"`)
	s.database.SetAppSetting("video_model", `"bytedance/seedance-2.0"`)

	locPath := filepath.Join(s.cfg.StorageRoot, "loc.png")
	_ = os.WriteFile(locPath, pngLoc, 0600)
	loc := &models.Asset{ProjectID: &project, Type: "location", Name: "Cafe", FilePath: "storage/loc.png", MetadataJSON: []byte(`{"consistency_review":"approved"}`)}
	_ = s.database.CreateAsset(loc)

	scene := &models.Scene{ProjectID: &project, Title: "Morning", Summary: "Hero enters cafe", Duration: 4, AspectRatio: "9:16", SceneJSON: voiceJSON(map[string]any{"story_asset_ids": []string{loc.ID}})}
	_ = s.database.CreateScene(scene)
	_ = s.database.CreateShot(&models.Shot{SceneID: scene.ID, ShotOrder: 1, Duration: 4, Prompt: "Hero opens door"})
	scene, _ = s.database.GetScene(scene.ID)

	rev, _ := s.sceneInputRevision(scene)
	_, snap, _ := s.directorGenerationContext(guidedStoryContext(t.Context(), project, nil), &project, scene.ID, nil)
	boardAPath := filepath.Join(s.cfg.StorageRoot, "boardA.png")
	_ = os.WriteFile(boardAPath, pngA, 0600)
	boardA := &models.Asset{ProjectID: &project, Type: "storyboard", Name: "Board A", FilePath: "storage/boardA.png", MetadataJSON: voiceJSON(map[string]any{"scene_id": scene.ID, "scene_input_revision": rev, "director_context_revision": snap.Revision, "consistency_review": "approved"})}
	_ = s.database.CreateAsset(boardA)
	scene.AssetIDsJSON = voiceJSON([]string{loc.ID, boardA.ID})
	if err := s.database.UpdateScene(scene); err != nil {
		t.Fatal(err)
	}

	// Step 1: Plan and render with storyboard A -> Job 1 freezes director_keyframe = boardA.ID.
	var planA productionPlan
	if w := call(t, s, "GET", "/scenes/"+scene.ID+"/production", ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &planA) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	if planA.ActiveStoryboardID != boardA.ID || !planA.StoryboardReady || planA.Calls != 1 {
		t.Fatalf("unexpected initial plan: %+v", planA)
	}
	bodyA, _ := json.Marshal(map[string]any{"confirmed_plan_id": planA.ID, "confirmed_calls": 1, "confirmed_seconds": 4})
	if w := call(t, s, "POST", "/scenes/"+scene.ID+"/render", string(bodyA)); w.Code != 200 {
		t.Fatalf("render A: %d %s", w.Code, w.Body.String())
	}
	jobs, _ := s.database.ListRenderJobs(project)
	if len(jobs) != 1 || !strings.Contains(string(jobs[0].RequestJSON), boardA.ID) {
		t.Fatalf("job 1 did not freeze board A: %+v", jobs)
	}
	jobs[0].Status = models.StatusSucceeded
	_ = s.database.UpdateRenderJob(&jobs[0])

	// Before tweaking, re-rendering reuses Job 1.
	reuseW := call(t, s, "POST", "/scenes/"+scene.ID+"/render", `{}`)
	if reuseW.Code != 200 || !strings.Contains(reuseW.Body.String(), `"reused":true`) {
		t.Fatalf("expected reuse before tweak: %d %s", reuseW.Code, reuseW.Body.String())
	}

	// Step 2: Tweak storyboard A via img2img edit instruction.
	tweakW := call(t, s, "POST", "/scenes/"+scene.ID+"/storyboard?background=true", `{"instruction":"warmer golden sunset lighting","edit_current":true}`)
	if tweakW.Code != 202 {
		t.Fatalf("tweak request: %d %s", tweakW.Code, tweakW.Body.String())
	}
	var started struct {
		ID string `json:"op_id"`
	}
	_ = json.Unmarshal(tweakW.Body.Bytes(), &started)
	op := waitOpDone(t, s, started.ID)
	if op.Status != models.StatusSucceeded {
		t.Fatalf("tweak failed: %v", op.Error)
	}
	var opRes struct {
		AssetID        string `json:"asset_id"`
		Tweaked        bool   `json:"tweaked"`
		EditedFrom     string `json:"edited_from_asset_id"`
		TransitionMode string `json:"transition"`
	}
	if json.Unmarshal(op.ResultJSON, &opRes) != nil || !opRes.Tweaked || opRes.EditedFrom != boardA.ID || opRes.AssetID == boardA.ID || opRes.TransitionMode != "storyboard" {
		t.Fatalf("unexpected tweak result: %s", op.ResultJSON)
	}

	mu.Lock()
	gotRefs, gotPrompt, gotSys := append([]string{}, lastRefs...), lastImgPrompt, lastAgentSys
	mu.Unlock()
	expectedRef0 := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngA)
	if imageCalls.Load() != 1 || len(gotRefs) < 2 || gotRefs[0] != expectedRef0 {
		t.Fatalf("tweak did not pass current storyboard as ref[0]: calls=%d refs=%v", imageCalls.Load(), gotRefs)
	}
	if !strings.Contains(gotSys, "Reference Image 1 is the current scene photo to edit") || !strings.Contains(gotPrompt, "warmer golden sunset lighting") {
		t.Fatalf("edit prompt missing directive:\nsys=%s\nprompt=%s", gotSys, gotPrompt)
	}

	tweakedAsset, err := s.database.GetAsset(opRes.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]any
	_ = json.Unmarshal(tweakedAsset.MetadataJSON, &meta)
	if meta["edited_from_asset_id"] != boardA.ID || meta["tweak_instruction"] != "warmer golden sunset lighting" || meta["user_tweaked"] != true {
		t.Fatalf("tweaked asset missing metadata: %s", tweakedAsset.MetadataJSON)
	}

	// Step 3: Tweaking changed active_storyboard_id AND invalidated video reuse (planB.ID != planA.ID).
	var planB productionPlan
	if w := call(t, s, "GET", "/scenes/"+scene.ID+"/production", ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &planB) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	if planB.ID == planA.ID || planB.ActiveStoryboardID != opRes.AssetID || planB.Calls != 1 || planB.Reused != 0 || !planB.StoryboardReady || planB.StoryboardRequired {
		t.Fatalf("plan did not invalidate after tweak: planA=%s planB=%+v", planA.ID, planB)
	}
	bodyB, _ := json.Marshal(map[string]any{"confirmed_plan_id": planB.ID, "confirmed_calls": 1, "confirmed_seconds": 4})
	if w := call(t, s, "POST", "/scenes/"+scene.ID+"/render", string(bodyB)); w.Code != 200 || strings.Contains(w.Body.String(), `"reused":true`) {
		t.Fatalf("render B did not create new job: %d %s", w.Code, w.Body.String())
	}
	jobs, _ = s.database.ListRenderJobs(project)
	if len(jobs) != 2 {
		t.Fatalf("expected 2 render jobs after tweak, got %d", len(jobs))
	}
	var key2 struct {
		Keyframe string `json:"director_keyframe"`
	}
	foundTweakedJob := false
	for _, j := range jobs {
		if json.Unmarshal(j.RequestJSON, &key2) == nil && key2.Keyframe == opRes.AssetID {
			foundTweakedJob = true
		}
	}
	if !foundTweakedJob {
		t.Fatalf("no job froze tweaked keyframe %s: %+v", opRes.AssetID, jobs)
	}

	// Step 4: Scene with 8 bound assets still allows tweaking without hitting 8-ref hard failure.
	propIDs := []string{}
	for i := 0; i < 8; i++ {
		pName := fmt.Sprintf("prop%d.png", i)
		pPNG := validTestPNG(t, color.RGBA{R: uint8(10 + i*25), G: 180, B: 90, A: 255})
		_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, pName), pPNG, 0600)
		a := &models.Asset{ProjectID: &project, Type: "prop", Name: pName, FilePath: "storage/" + pName, MetadataJSON: []byte(`{"consistency_review":"approved"}`)}
		_ = s.database.CreateAsset(a)
		propIDs = append(propIDs, a.ID)
	}
	latestScene, _ := s.database.GetScene(scene.ID)
	latestScene.SceneJSON = voiceJSON(map[string]any{"story_asset_ids": propIDs})
	latestScene.AssetIDsJSON = voiceJSON(append(append([]string{}, propIDs...), opRes.AssetID))
	if err := s.database.UpdateScene(latestScene); err != nil {
		t.Fatal(err)
	}

	w8 := call(t, s, "POST", "/scenes/"+scene.ID+"/storyboard", `{"instruction":"add warm glow","edit_current":true}`)
	if w8.Code != 200 {
		t.Fatalf("tweak with 8 bound props failed: %d %s", w8.Code, w8.Body.String())
	}
	mu.Lock()
	refs8 := append([]string{}, lastRefs...)
	mu.Unlock()
	expectedTweakedRef0 := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngTweaked)
	if len(refs8) != 8 || refs8[0] != expectedTweakedRef0 {
		t.Fatalf("expected 8 refs with tweaked board at index 0, got %d (%v)", len(refs8), refs8)
	}
}

func TestSceneStoryboardSelectAndUploadUpdateActiveAndOverrideAutoChaining(t *testing.T) {
	png := validTestPNG(t)
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/videos/models" {
			w.Write([]byte(`{"data":[{"id":"bytedance/seedance-2.0","supported_durations":[4],"supported_aspect_ratios":["9:16"],"supported_frame_images":["first_frame"]}]}`))
			return
		}
		t.Fatalf("unexpected call %s", r.URL.Path)
	})
	project, _ := s.database.GetActiveProjectID()
	s.database.SetAppSetting("default_video_provider", `"openrouter"`)
	s.database.SetAppSetting("video_model", `"bytedance/seedance-2.0"`)

	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, "shared-loc.png"), png, 0600)
	loc := &models.Asset{ProjectID: &project, Type: "location", Name: "Bakery", FilePath: "storage/shared-loc.png", MetadataJSON: []byte(`{"consistency_review":"approved"}`)}
	_ = s.database.CreateAsset(loc)

	script := &models.Script{ProjectID: &project, Idea: "chain override", Title: "Chain Override", Summary: "test", DraftJSON: []byte("{}")}
	_ = s.database.CreateScript(script)

	s1 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 1, Title: "Scene 1", Summary: "Enter", Duration: 4, AspectRatio: "9:16", AssetIDsJSON: voiceJSON([]string{loc.ID})}
	s2 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 2, Title: "Scene 2", Summary: "Bake", Duration: 4, AspectRatio: "9:16", AssetIDsJSON: voiceJSON([]string{loc.ID})}
	_ = s.database.CreateScene(s1)
	_ = s.database.CreateScene(s2)
	for _, sc := range []*models.Scene{s1, s2} {
		_ = s.database.CreateShot(&models.Shot{SceneID: sc.ID, ShotOrder: 1, Duration: 4, Prompt: "Act"})
	}
	// Completed output on Scene 1 means Scene 2 (with Transition=="") initially chains.
	key1, _ := s.sceneProductionPlan(t.Context(), s1)
	job1 := &models.RenderJob{ProjectID: &project, SceneID: &s1.ID, Provider: "openrouter", Model: "bytedance/seedance-2.0", Status: models.StatusSucceeded, RequestJSON: voiceJSON(map[string]any{"render_unit": renderUnit{Key: key1.ID + ":0", Index: 0, Count: 1}})}
	_ = s.database.CreateRenderJob(job1)
	out1 := &models.RenderOutput{RenderJobID: job1.ID, VideoPath: "storage/s1.mp4"}
	_ = s.database.CreateRenderOutput(out1)

	planChained, err := s.sceneProductionPlan(t.Context(), s2)
	if err != nil || planChained.ChainFromOutput != out1.ID {
		t.Fatalf("expected initial auto-chain to %s, got %+v err=%v", out1.ID, planChained, err)
	}

	// Create earlier storyboard A on Scene 2.
	s2, _ = s.database.GetScene(s2.ID)
	rev2, _ := s.sceneInputRevision(s2)
	_, snap2, _ := s.directorGenerationContext(guidedStoryContext(t.Context(), project, nil), &project, s2.ID, nil)
	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, "earlyA.png"), png, 0600)
	boardA := &models.Asset{ProjectID: &project, Type: "storyboard", Name: "Early A", FilePath: "storage/earlyA.png", MetadataJSON: voiceJSON(map[string]any{"scene_id": s2.ID, "scene_input_revision": rev2, "director_context_revision": snap2.Revision, "consistency_review": "approved"})}
	_ = s.database.CreateAsset(boardA)
	s2.AssetIDsJSON = voiceJSON([]string{loc.ID, boardA.ID})
	if err := s.database.UpdateScene(s2); err != nil {
		t.Fatal(err)
	}

	uploadFile := func(filename string, data []byte) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		form := multipart.NewWriter(&buf)
		part, _ := form.CreateFormFile("file", filename)
		_, _ = part.Write(data)
		_ = form.Close()
		req := httptest.NewRequest("POST", "/scenes/"+s2.ID+"/storyboard/upload", &buf)
		req.Header.Set("Content-Type", form.FormDataContentType())
		rec := httptest.NewRecorder()
		s.Router().ServeHTTP(rec, req)
		return rec
	}

	// Non-image upload is rejected.
	if bad := uploadFile("bad.txt", []byte("not an image")); bad.Code != 400 {
		t.Fatalf("non-image upload returned %d, want 400", bad.Code)
	}

	// Valid PNG upload succeeds, becomes active, and sets transition="storyboard" (disabling auto-chaining).
	up := uploadFile("custom.png", png)
	if up.Code != 201 {
		t.Fatalf("upload failed: %d %s", up.Code, up.Body.String())
	}
	var upResp struct {
		AssetID    string `json:"asset_id"`
		Transition string `json:"transition"`
	}
	if json.Unmarshal(up.Body.Bytes(), &upResp) != nil || upResp.AssetID == "" || upResp.Transition != "storyboard" {
		t.Fatalf("unexpected upload response: %s", up.Body.String())
	}

	s2Fresh, _ := s.database.GetScene(s2.ID)
	if sceneProduction(s2Fresh).Transition != "storyboard" {
		t.Fatalf("expected transition=storyboard after upload, got %+v", sceneProduction(s2Fresh))
	}
	planUploaded, err := s.sceneProductionPlan(t.Context(), s2Fresh)
	if err != nil || planUploaded.ChainFromOutput != "" || planUploaded.ActiveStoryboardID != upResp.AssetID || !planUploaded.StoryboardReady {
		t.Fatalf("uploaded storyboard did not override auto-chaining: %+v err=%v", planUploaded, err)
	}

	// Selecting earlier storyboard A via PUT /scenes/{id}/storyboard switches active_storyboard_id AND freezeDirectorVideo keyframe back to A.
	selW := call(t, s, "PUT", "/scenes/"+s2.ID+"/storyboard", fmt.Sprintf(`{"asset_id":%q}`, boardA.ID))
	if selW.Code != 200 {
		t.Fatalf("select storyboard failed: %d %s", selW.Code, selW.Body.String())
	}
	s2Selected, _ := s.database.GetScene(s2.ID)
	state, err := s.sceneReferenceState(t.Context(), s2Selected)
	if err != nil || state["active_storyboard_id"] != boardA.ID || state["storyboard_ready"] != true {
		t.Fatalf("active_storyboard_id did not switch to %s: %v %v", boardA.ID, state, err)
	}
	job := &models.RenderJob{ProjectID: &project, SceneID: &s2.ID, Provider: "openrouter", Model: "bytedance/seedance-2.0", RequestJSON: []byte(`{"prompt":"Scene 2"}`)}
	if err = s.freezeDirectorVideo(guidedStoryContext(t.Context(), project, nil), job); err != nil {
		t.Fatal(err)
	}
	var reqPayload struct {
		Keyframe string `json:"director_keyframe"`
	}
	_ = json.Unmarshal(job.RequestJSON, &reqPayload)
	if reqPayload.Keyframe != boardA.ID {
		t.Fatalf("director_keyframe = %s, want selected earlier board %s", reqPayload.Keyframe, boardA.ID)
	}
}

func TestSceneImageEnforcementBlocksRenderAndNonFullAutoAutopilot(t *testing.T) {
	fastAutopilot(t)
	png := validTestPNG(t)
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/videos/models":
			w.Write([]byte(`{"data":[{"id":"google/veo-3.1-lite","supported_durations":[4],"supported_aspect_ratios":["9:16"],"supported_frame_images":["first_frame"]}]}`))
		case "/models":
			w.Write([]byte(`{"data":[{"id":"openai/gpt-4o-mini","architecture":{"output_modalities":["text"]}}]}`))
		case "/chat/completions":
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": `{"reply":"Rendering scene 1","action":"render_scene"}`}}}})
		default:
			t.Fatalf("unexpected call %s %s", r.Method, r.URL.Path)
		}
	})
	project, _ := s.database.GetActiveProjectID()
	s.database.SetAppSetting("default_video_provider", `"openrouter"`)
	s.database.SetAppSetting("video_model", `"google/veo-3.1-lite"`)
	locName := "shared-room.png"
	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, locName), png, 0600)
	loc := &models.Asset{ProjectID: &project, Type: "location", Name: "Room", FilePath: "storage/" + locName, MetadataJSON: []byte(`{"consistency_review":"approved"}`)}
	_ = s.database.CreateAsset(loc)

	script := &models.Script{ProjectID: &project, Idea: "enforce", Title: "Enforce", Summary: "enforce", DraftJSON: []byte("{}")}
	_ = s.database.CreateScript(script)

	s1 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 1, Title: "Scene 1", Summary: "Start", Duration: 4, AspectRatio: "9:16", AssetIDsJSON: voiceJSON([]string{loc.ID})}
	_ = s.database.CreateScene(s1)
	_ = s.database.CreateShot(&models.Shot{SceneID: s1.ID, ShotOrder: 1, Duration: 4, Prompt: "Stand in room"})

	// 1. Plan without storyboard marks storyboard_required + storyboard_message (without polluting plan.Blocked).
	var plan productionPlan
	if w := call(t, s, "GET", "/scenes/"+s1.ID+"/production", ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	if !plan.StoryboardRequired || plan.StoryboardMessage == "" || plan.StoryboardReady {
		t.Fatalf("expected storyboard_required & storyboard_message, got %+v", plan)
	}

	// 2. Render & non-FullAuto autopilot refuse with 409 before creating any video jobs.
	if w := call(t, s, "POST", "/scenes/"+s1.ID+"/render", `{}`); w.Code != 409 {
		t.Fatalf("POST /scenes/{id}/render without storyboard = %d, want 409", w.Code)
	}
	if w := call(t, s, "POST", "/autopilot/finish", fmt.Sprintf(`{"script_id":%q,"videos_only":true,"full_auto":false}`, script.ID)); w.Code != 409 {
		t.Fatalf("POST /autopilot/finish without storyboard = %d, want 409 (%s)", w.Code, w.Body.String())
	}
	if jobs, _ := s.database.ListRenderJobs(project); len(jobs) != 0 {
		t.Fatalf("expected 0 render jobs, got %d", len(jobs))
	}

	// 3. Non-FullAuto chat redirect: render_scene without storyboard becomes storyboard action.
	chatW := call(t, s, "POST", "/chat", `{"message":"render scene 1"}`)
	if chatW.Code != 200 {
		t.Fatalf("chat: %d %s", chatW.Code, chatW.Body.String())
	}
	var chatBody struct {
		Intent struct {
			Action  string `json:"action"`
			SceneID string `json:"scene_id"`
		} `json:"intent"`
	}
	if json.Unmarshal(chatW.Body.Bytes(), &chatBody) != nil || chatBody.Intent.Action != "storyboard" || chatBody.Intent.SceneID != s1.ID {
		t.Fatalf("expected chat render_scene to redirect to storyboard, got %+v (%s)", chatBody.Intent, chatW.Body.String())
	}

	// 4. Attach current storyboard to Scene 1 and add chained Scene 2 sharing location (Transition == "").
	// Non-FullAuto autopilot allows Scene 2 because it will chain smoothly from Scene 1's tail frame.
	s1, _ = s.database.GetScene(s1.ID)
	rev1, _ := s.sceneInputRevision(s1)
	_, snap1, _ := s.directorGenerationContext(guidedStoryContext(t.Context(), project, nil), &project, s1.ID, nil)
	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, "s1-board.png"), png, 0600)
	b1 := &models.Asset{ProjectID: &project, Type: "storyboard", Name: "S1 Board", FilePath: "storage/s1-board.png", MetadataJSON: voiceJSON(map[string]any{"scene_id": s1.ID, "scene_input_revision": rev1, "director_context_revision": snap1.Revision, "consistency_review": "approved"})}
	_ = s.database.CreateAsset(b1)
	s1.AssetIDsJSON = voiceJSON([]string{loc.ID, b1.ID})
	if err := s.database.UpdateScene(s1); err != nil {
		t.Fatal(err)
	}

	s2 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 2, Title: "Scene 2", Summary: "Continue", Duration: 4, AspectRatio: "9:16", AssetIDsJSON: voiceJSON([]string{loc.ID})}
	_ = s.database.CreateScene(s2)
	_ = s.database.CreateShot(&models.Shot{SceneID: s2.ID, ShotOrder: 1, Duration: 4, Prompt: "Walk forward"})

	problem, _ := s.autopilotStoryboardProblem(t.Context(), project, []models.Scene{*s1, *s2})
	if problem != "" {
		t.Fatalf("expected chained Scene 2 not to trigger storyboard problem, got %q", problem)
	}
	autoW := call(t, s, "POST", "/autopilot/finish?background=true", fmt.Sprintf(`{"script_id":%q,"videos_only":true,"full_auto":false}`, script.ID))
	if autoW.Code != 202 {
		t.Fatalf("autopilot with ready Scene 1 + chained Scene 2 returned %d, want 202 (%s)", autoW.Code, autoW.Body.String())
	}
	// Mark Scene 1 job failed once created so autopilot loop terminates cleanly before test cleanup.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		jobs, _ := s.database.ListRenderJobs(project)
		if len(jobs) > 0 {
			jobs[0].Status = models.StatusFailed
			errMsg := "test stop"
			jobs[0].Error = &errMsg
			_ = s.database.UpdateRenderJob(&jobs[0])
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	var autoOp struct {
		ID string `json:"op_id"`
	}
	_ = json.Unmarshal(autoW.Body.Bytes(), &autoOp)
	if autoOp.ID != "" {
		waitOpDone(t, s, autoOp.ID)
	}
}
