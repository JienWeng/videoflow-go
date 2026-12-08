package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"videoflow-go/internal/agents"
	"videoflow-go/internal/composition"
	"videoflow-go/internal/db"
	"videoflow-go/internal/models"
	"videoflow-go/internal/providers"
)

func TestP1PerSceneOverridesPromptLockAndBrandOptOut(t *testing.T) {
	s, scene := productionFixture(t, "auto")
	project := *scene.ProjectID
	argoURL := "https://argolink.io/v1"
	if err := s.database.SetProviderSecret("argolink", "test-key", &argoURL); err != nil {
		t.Fatal(err)
	}
	if err := s.database.SetAppSetting("default_resolution", `"720p"`); err != nil {
		t.Fatal(err)
	}

	// Reload scene and apply per-scene overrides: ArgoLink 1080p, seed, AllowBrandText, LockPrompt.
	scene, _ = s.database.GetScene(scene.ID)
	seed := int64(424242)
	allowBrand := true
	settings := productionSettings{
		AudioMode:      "native",
		Strategy:       "auto",
		Provider:       "argolink",
		Model:          "seedance-2.0",
		Resolution:     "1080p",
		Seed:           &seed,
		AllowBrandText: &allowBrand,
		LockPrompt:     true,
		CustomPrompt:   "Locked brand hero shot showing the ACME logo crystal clear.",
	}
	putBody, _ := json.Marshal(map[string]any{"updated_at": scene.UpdatedAt, "settings": settings})
	pw := call(t, s, "PUT", "/scenes/"+scene.ID+"/production", string(putBody))
	if pw.Code != http.StatusOK {
		t.Fatalf("PUT production overrides = %d: %s", pw.Code, pw.Body.String())
	}
	var plan productionPlan
	if err := json.Unmarshal(pw.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Provider != "argolink" || plan.Model != "seedance-2.0" || plan.Resolution != "1080p" {
		t.Fatalf("expected argolink/seedance-2.0/1080p, got %s/%s/%s", plan.Provider, plan.Model, plan.Resolution)
	}

	// Prompt preview returns the verbatim locked prompt without spending credits.
	prevW := call(t, s, "GET", "/scenes/"+scene.ID+"/prompt-preview", "")
	if prevW.Code != http.StatusOK {
		t.Fatalf("GET /scenes/%s/prompt-preview = %d: %s", scene.ID, prevW.Code, prevW.Body.String())
	}
	var preview struct {
		Provider string `json:"provider"`
		Clips    []struct {
			Prompt string `json:"prompt"`
			Writer string `json:"writer"`
		} `json:"clips"`
	}
	if err := json.Unmarshal(prevW.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if len(preview.Clips) != 1 || preview.Clips[0].Writer != "locked" || preview.Clips[0].Prompt != settings.CustomPrompt {
		t.Fatalf("expected locked verbatim prompt preview, got %+v", preview)
	}

	// AllowBrandText without LockPrompt omits "no on-screen text, no logo".
	scene, _ = s.database.GetScene(scene.ID)
	settings.LockPrompt = false
	settings.CustomPrompt = ""
	put2, _ := json.Marshal(map[string]any{"updated_at": scene.UpdatedAt, "settings": settings})
	if w2 := call(t, s, "PUT", "/scenes/"+scene.ID+"/production", string(put2)); w2.Code != http.StatusOK {
		t.Fatalf("PUT AllowBrandText = %d: %s", w2.Code, w2.Body.String())
	}
	prev2 := call(t, s, "GET", "/scenes/"+scene.ID+"/prompt-preview", "")
	if strings.Contains(prev2.Body.String(), "no logo") || strings.Contains(prev2.Body.String(), "无Logo") {
		t.Fatalf("expected anti-logo boilerplate omitted when AllowBrandText=true: %s", prev2.Body.String())
	}

	// Resubmit allows overriding provider/model/resolution/seed on retry.
	job := &models.RenderJob{
		ProjectID:   &project,
		SceneID:     &scene.ID,
		Provider:    "fal",
		Model:       providers.FalVideoModel,
		Status:      models.StatusFailed,
		RequestJSON: []byte(`{"prompt":"shot prompt","duration":4,"aspect_ratio":"16:9"}`),
	}
	if err := s.database.CreateRenderJob(job); err != nil {
		t.Fatal(err)
	}
	rw := call(t, s, "POST", "/render-jobs/"+job.ID+"/resubmit", `{"provider":"argolink","model":"seedance-2.5","resolution":"1080p","seed":777}`)
	if rw.Code != http.StatusAccepted {
		t.Fatalf("resubmit with overrides = %d: %s", rw.Code, rw.Body.String())
	}
	var resub struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(rw.Body.Bytes(), &resub)
	fresh, err := s.database.GetRenderJob(resub.JobID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Provider != "argolink" || fresh.Model != "seedance-2.5" || !strings.Contains(string(fresh.RequestJSON), `"resolution":"1080p"`) || !strings.Contains(string(fresh.RequestJSON), `"seed":777`) {
		t.Fatalf("expected resubmitted overrides persisted, got provider=%s model=%s req=%s", fresh.Provider, fresh.Model, fresh.RequestJSON)
	}
}

func TestP1AuthorizedTalentSkippedByRealPeopleCheck(t *testing.T) {
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()

	cw := call(t, s, "POST", "/characters", `{"name":"Real Spokesperson","appearance":"Wearing navy blazer","authorized_talent":true}`)
	if cw.Code != http.StatusCreated {
		t.Fatalf("POST /characters = %d: %s", cw.Code, cw.Body.String())
	}
	var ch models.Character
	_ = json.Unmarshal(cw.Body.Bytes(), &ch)
	if !ch.AuthorizedTalent {
		t.Fatalf("expected authorized_talent=true persisted, got %+v", ch)
	}
	sc := &models.Scene{ProjectID: &project, SceneOrder: 1, Title: "Keynote", Summary: "Real Spokesperson speaks", AspectRatio: "16:9", CharacterIDsJSON: voiceJSON([]string{ch.ID}), SceneJSON: []byte("{}")}
	_ = s.database.CreateScene(sc)

	made, err := s.makeStandIns(context.Background(), project, []models.Character{ch}, []models.Scene{*sc}, standInAll, func(string) {}, func() error { return nil })
	if err != nil {
		t.Fatalf("makeStandIns error: %v", err)
	}
	if len(made) != 0 {
		t.Fatalf("expected AuthorizedTalent character skipped cleanly, got %+v", made)
	}
}

func TestP1BindVideoAssetAndUploadedStudioVOAndRoleDucking(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()
	argo := "https://argolink.io/v1"
	_ = s.database.SetProviderSecret("argolink", "test-key", &argo)
	_ = s.database.SetAppSetting("default_video_provider", `"argolink"`)
	_ = s.database.SetAppSetting("video_model", `"seedance-2.0"`)
	_ = s.setSoundMode(project, soundVoiceFirst, db.DecisionByUser)

	dir := filepath.Join(s.cfg.StorageRoot, "p1byo")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	vidPath := filepath.Join(dir, "byo.mp4")
	audPath := filepath.Join(dir, "studio_vo.wav")
	if out, err := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "color=c=blue:s=720x1280:r=24:d=7", "-t", "7", "-c:v", "libx264", "-pix_fmt", "yuv420p", vidPath).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg vid: %v (%s)", err, out)
	}
	if out, err := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "anullsrc=r=24000:cl=mono", "-t", "6.5", audPath).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg wav: %v (%s)", err, out)
	}

	scene := renderableScene(t, s, nil, "BYO Scene", 1, "auto")
	scene.Duration = 7
	scene.AspectRatio = "9:16"
	_ = s.database.UpdateScene(scene)

	vidAsset := &models.Asset{ProjectID: &project, Type: "video_reference", Name: "Studio Camera Take", FilePath: "storage/p1byo/byo.mp4"}
	if err := s.database.CreateUploadedAsset(vidAsset); err != nil {
		t.Fatal(err)
	}

	// Bind BYO video as approved scene take.
	bw := call(t, s, "POST", "/scenes/"+scene.ID+"/bind-video-asset", fmt.Sprintf(`{"asset_id":%q,"unit_index":0}`, vidAsset.ID))
	if bw.Code != http.StatusCreated {
		t.Fatalf("POST bind-video-asset = %d: %s", bw.Code, bw.Body.String())
	}
	var bindResp struct {
		Job    models.RenderJob    `json:"job"`
		Output models.RenderOutput `json:"output"`
	}
	_ = json.Unmarshal(bw.Body.Bytes(), &bindResp)
	if bindResp.Job.Provider != "upload" || !bindResp.Output.Selected || bindResp.Output.VideoPath != vidAsset.FilePath {
		t.Fatalf("unexpected bind response: %+v", bindResp)
	}

	// Upload >5s studio VO track via multipart form.
	wavBytes, err := os.ReadFile(audPath)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("unit_index", "0")
	fw, _ := mw.CreateFormFile("file", "studio_vo.wav")
	_, _ = fw.Write(wavBytes)
	mw.Close()
	reqVO := httptest.NewRequest("POST", "/scenes/"+scene.ID+"/voice-track/upload", &buf)
	reqVO.Header.Set("Content-Type", mw.FormDataContentType())
	rwVO := httptest.NewRecorder()
	s.Router().ServeHTTP(rwVO, reqVO)
	if rwVO.Code != http.StatusCreated {
		t.Fatalf("POST voice-track/upload = %d: %s", rwVO.Code, rwVO.Body.String())
	}
	vt, err := s.voiceTrack(context.Background(), scene, renderUnit{Index: 0, ShotIDs: []string{"s1"}, Length: 7}, 1, false)
	if err != nil || !vt.Ready || vt.Seconds < 6.4 {
		t.Fatalf("expected uploaded 6.5s studio VO track recognized by voiceTrack, got %+v err=%v", vt, err)
	}

	// Role validation and ducking in filmSpeech.
	badManifest := composition.Manifest{
		Version: 1, Width: 720, Height: 1280, FPS: 24, Duration: 5,
		Audio: []composition.Clip{{ID: "a1", AssetID: "asset-x", Start: 0, Duration: 2, Speed: 1, Role: "invalid_role"}},
	}
	if err := composition.ValidateManifest(&badManifest); err == nil {
		t.Fatal("expected invalid audio role rejected by ValidateManifest")
	}
	spans, timing := s.filmSpeech(project, composition.Manifest{
		Audio: []composition.Clip{{ID: "a2", AssetID: "custom_uploaded_audio", Role: "dialogue", Start: 1.0, Duration: 3.0}},
	})
	if len(spans) != 1 || spans[0].Start != 1.0 || spans[0].End != 4.0 || timing != timingHeard {
		t.Fatalf("expected Role=dialogue counted in filmSpeech, got %+v timing=%q", spans, timing)
	}
}

func TestP1MixedAspectScriptDraftNormalizesWithCoverAndStyleIsolation(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()
	script := &models.Script{ProjectID: &project, Title: "Mixed Episode", DraftJSON: []byte("{}")}
	_ = s.database.CreateScript(script)

	dir := filepath.Join(s.cfg.StorageRoot, "p1mix")
	_ = os.MkdirAll(dir, 0755)
	makeVid := func(name, size string) string {
		p := filepath.Join(dir, name)
		if out, err := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "color=c=black:s="+size+":r=24:d=4", "-t", "4", "-c:v", "libx264", "-pix_fmt", "yuv420p", p).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg %s: %v (%s)", name, err, out)
		}
		return "storage/p1mix/" + name
	}

	sc1 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 1, Title: "Scene 1", Duration: 4, AspectRatio: "16:9", CharacterIDsJSON: []byte("[]"), SceneJSON: voiceJSON(map[string]any{"generation_brief": generationBrief{Style: "noir ink"}, "production": productionSettings{StyleLocked: true}})}
	sc2 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 2, Title: "Scene 2", Duration: 4, AspectRatio: "9:16", CharacterIDsJSON: []byte("[]"), SceneJSON: voiceJSON(map[string]any{"generation_brief": generationBrief{Style: "pastel watercolor"}})}
	_ = s.database.CreateScene(sc1)
	_ = s.database.CreateScene(sc2)

	addOut := func(sc *models.Scene, vidRel string) {
		j := &models.RenderJob{ProjectID: &project, SceneID: &sc.ID, Provider: "upload", Model: "uploaded-video", Status: models.StatusSucceeded}
		_ = s.database.CreateRenderJob(j)
		_ = s.database.CreateRenderOutputAndSelect(&models.RenderOutput{RenderJobID: j.ID, VideoPath: vidRel, Selected: true})
	}
	addOut(sc1, makeVid("v16x9.mp4", "1280x720"))
	addOut(sc2, makeVid("v9x16.mp4", "720x1280"))

	manifest, code, err := s.buildScriptCompositionDraft(context.Background(), project, script.ID)
	if err != nil || code != 0 {
		t.Fatalf("expected mixed aspect script draft to normalize cleanly instead of 409, got code=%d err=%v", code, err)
	}
	if len(manifest.Clips) != 2 || manifest.Clips[1].Adjustments == nil || manifest.Clips[1].Adjustments.Fit != "cover" {
		t.Fatalf("expected second clip normalized with fit=cover onto canvas, got %+v", manifest.Clips)
	}

	// Propagate project style skips StyleLocked scene sc1, updates unlocked scene sc2.
	s.propagateStyleToScenes(project, "cyberpunk neon")
	got1, _ := s.database.GetScene(sc1.ID)
	got2, _ := s.database.GetScene(sc2.ID)
	if sceneBrief(got1).Style != "noir ink" {
		t.Fatalf("expected StyleLocked scene style preserved as noir ink, got %q", sceneBrief(got1).Style)
	}
	if sceneBrief(got2).Style != "cyberpunk neon" {
		t.Fatalf("expected unlocked scene updated to cyberpunk neon, got %q", sceneBrief(got2).Style)
	}
}

func TestP1MultiAngleReferencesAndBilingualLines(t *testing.T) {
	s, scene := referenceScene(t)
	project := *scene.ProjectID
	chars, _ := s.database.ListCharacters(project)
	chen := chars[0]
	for _, ch := range chars {
		if ch.Name == "Chen Wei" {
			chen = ch
		}
	}
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	extraFile := filepath.Join(s.cfg.StorageRoot, "chen-side.png")
	_ = os.WriteFile(extraFile, png, 0600)
	side := &models.Asset{ProjectID: &project, Type: "character_reference", Name: "Chen side", CharacterID: &chen.ID, FilePath: "storage/chen-side.png", MetadataJSON: []byte(`{}`)}
	_ = s.database.CreateAsset(side)
	existing := models.IDList(chen.ReferenceAssetIDsJSON)
	chen.ReferenceAssetIDsJSON = voiceJSON(append(existing, side.ID))
	_ = s.database.UpdateCharacter(&chen)

	pics := s.referencePictures(scene, nil, 9)
	chenCount := 0
	for _, p := range pics {
		if p.CharacterID == chen.ID {
			chenCount++
		}
	}
	if chenCount != 2 {
		t.Fatalf("expected both Chen Wei angles included within limit=9, got %+v", pics)
	}

	// Bilingual lines keep distinct languages through applyConfirmedDraft.
	draft := agents.ScriptDraft{
		Title: "Bilingual",
		Scenes: []agents.SceneDraft{{
			Title:    "Opening",
			Duration: 6,
			SpokenLines: []agents.SpokenLine{
				{ID: "l1", Text: "Good morning", Language: "en"},
				{ID: "l2", Text: "おはようございます", Language: "ja"},
				{ID: "l3", Text: "Default line", Language: ""},
			},
		}},
	}
	b := generationBrief{BriefVersion: 1, SceneCount: 1, TargetDuration: 6, AspectRatio: "16:9", Language: "Mandarin"}
	if err := applyConfirmedDraft(b, &draft); err != nil {
		t.Fatal(err)
	}
	lines := draft.Scenes[0].SpokenLines
	if lines[0].Language != "English" || lines[1].Language != "Japanese" || lines[2].Language != "Mandarin" {
		t.Fatalf("expected bilingual lines [English, Japanese, Mandarin], got [%s, %s, %s]", lines[0].Language, lines[1].Language, lines[2].Language)
	}
}
