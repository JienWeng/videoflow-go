package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"videoflow-go/internal/models"
)

// referenceScene is a scene whose video service takes reference pictures: Chen Wei (with
// a reference sheet) is in the first shot, The Visitor (also with one) in none, and a
// rooftop picture is connected to the scene.
func referenceScene(t *testing.T) (*Server, *models.Scene) {
	t.Helper()
	fastAutopilot(t)
	s, _ := falServer(t, "done")
	argo := "https://argolink.io/v1"
	if e := s.database.SetProviderSecret("argolink", "test-key", &argo); e != nil {
		t.Fatal(e)
	}
	s.database.SetAppSetting("default_video_provider", `"argolink"`)
	s.database.SetAppSetting("video_model", `"seedance-2.0"`)
	project, _ := s.database.GetActiveProjectID()
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	picture := func(name, kind string, character *string) *models.Asset {
		file := "storage/" + strings.ReplaceAll(name, " ", "-") + ".png"
		_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, filepath.Base(file)), png, 0600)
		asset := &models.Asset{ProjectID: &project, Name: name, Type: kind, CharacterID: character, FilePath: file, MetadataJSON: []byte(`{}`)}
		if e := s.database.CreateAsset(asset); e != nil {
			t.Fatal(e)
		}
		return asset
	}
	cast := []string{}
	for _, name := range []string{"Chen Wei", "The Visitor"} {
		c := &models.Character{ProjectID: &project, Name: name, Appearance: name + " in plain clothes"}
		if e := s.database.CreateCharacter(c); e != nil {
			t.Fatal(e)
		}
		sheet := picture(name+" reference", "character_reference", &c.ID)
		c.ReferenceAssetIDsJSON = voiceJSON([]string{sheet.ID})
		if e := s.database.UpdateCharacter(c); e != nil {
			t.Fatal(e)
		}
		cast = append(cast, c.ID)
	}
	roof := picture("Dusk City Rooftop", "location", nil)
	scene := renderableScene(t, s, nil, "Rooftop", 1, "auto")
	shots, _ := s.database.ListShots(scene.ID)
	shots[0].Prompt = "Chen Wei leans on the railing at dusk"
	if e := s.database.UpdateShot(&shots[0]); e != nil {
		t.Fatal(e)
	}
	scene, _ = s.database.GetScene(scene.ID)
	var bound []string
	_ = json.Unmarshal(scene.AssetIDsJSON, &bound)
	scene.AssetIDsJSON = voiceJSON(append(bound, roof.ID))
	scene.CharacterIDsJSON = voiceJSON(cast)
	if e := s.database.UpdateScene(scene); e != nil {
		t.Fatal(e)
	}
	scene, _ = s.database.GetScene(scene.ID)
	return s, scene
}

// Like Seedance's own canvas, the pictures connected to a scene go to the video model as
// references, named @Image 1, @Image 2 in the prompt, with no storyboard picture made.
func TestSceneClipsAreMadeFromTheirConnectedPictures(t *testing.T) {
	s, scene := referenceScene(t)
	project := *scene.ProjectID
	var defaultPlan productionPlan
	if w := call(t, s, "GET", "/scenes/"+scene.ID+"/production", ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &defaultPlan) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	if defaultPlan.VideoInput != inputFirstFrame {
		t.Fatalf("new scene should default to photo-first (%s), got %s", inputFirstFrame, defaultPlan.VideoInput)
	}
	settings := defaultPlan.Settings
	settings.VideoInput = inputReferences
	scene, _ = s.database.GetScene(scene.ID)
	putBody, _ := json.Marshal(map[string]any{"updated_at": scene.UpdatedAt, "settings": settings})
	var plan productionPlan
	if w := call(t, s, "PUT", "/scenes/"+scene.ID+"/production", string(putBody)); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	if plan.VideoInput != inputReferences || len(plan.Pictures) != 3 || plan.Pictures[0].Name != "Chen Wei" || !plan.Pictures[0].Sheet || plan.Pictures[2].Kind != "place" {
		t.Fatalf("plan pictures: %s %+v", plan.VideoInput, plan.Pictures)
	}
	if spend := productionSpend(plan, false); spend.Storyboards != 0 {
		t.Fatalf("reference mode still pays for a storyboard: %+v", spend)
	}
	preview := sceneClipPrompts(t, s, scene.ID, false)
	if len(preview) != 1 {
		t.Fatal(preview)
	}
	if w := call(t, s, "POST", "/autopilot/finish?background=true", fmt.Sprintf(`{"scene_ids":[%q],"videos_only":true}`, scene.ID)); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	<-finishPendingVideos(t, s, project, 1)
	jobs, _ := s.database.ListRenderJobs(project)
	var request struct {
		Final    string             `json:"final_prompt"`
		Images   []string           `json:"image_urls"`
		Pictures []referencePicture `json:"reference_pictures"`
		Frames   any                `json:"frame_images"`
	}
	if len(jobs) != 1 || json.Unmarshal(jobs[0].RequestJSON, &request) != nil {
		t.Fatalf("jobs: %d", len(jobs))
	}
	// The Visitor is in no shot of this clip, so their picture is not sent.
	if len(request.Images) != 2 || request.Frames != nil || len(request.Pictures) != 2 || request.Pictures[0].Name != "Chen Wei" || request.Pictures[1].Name != "Dusk City Rooftop" {
		t.Fatalf("request pictures: %v %+v frames=%v", request.Images, request.Pictures, request.Frames)
	}
	for _, want := range []string{"Define the person in @Image 1 as Chen Wei", "@Image 2 is the place Dusk City Rooftop"} {
		if !strings.Contains(request.Final, want) {
			t.Errorf("prompt lacks %q:\n%s", want, request.Final)
		}
	}
	if strings.Contains(request.Final, "@Image 3") || request.Final != preview[0].Prompt || len(preview[0].Pictures) != 2 {
		t.Errorf("preview and request differ, or a third picture is named:\n%s\n---\n%s", request.Final, preview[0].Prompt)
	}
}

// New scenes default to photo-first, voice_first uses references, and existing completed
// reference-mode or first-frame clips are preserved until explicitly switched.
func TestFirstFrameModeStaysWhereItIsChosenOrAlreadyUsed(t *testing.T) {
	s, scene := referenceScene(t)
	project := *scene.ProjectID
	ctx := t.Context()
	frames, err := s.sceneProductionPlan(ctx, scene)
	if err != nil || frames.VideoInput != inputFirstFrame || len(frames.Pictures) != 0 {
		t.Fatalf("default photo-first: %v %s", err, frames.VideoInput)
	}
	// Choosing references switches to reference mode.
	settings := sceneProduction(scene)
	settings.VideoInput = inputReferences
	var doc map[string]any
	_ = json.Unmarshal(scene.SceneJSON, &doc)
	doc["production"] = settings
	scene.SceneJSON = voiceJSON(doc)
	refsPlan, err := s.sceneProductionPlan(ctx, scene)
	if err != nil || refsPlan.VideoInput != inputReferences || len(refsPlan.Pictures) == 0 {
		t.Fatalf("chosen references: %v %s", err, refsPlan.VideoInput)
	}
	// Completed reference-mode clip is preserved even when setting returns to automatic.
	refJob := &models.RenderJob{ProjectID: &project, SceneID: &scene.ID, Provider: "argolink", Model: "seedance-2.0", Status: "succeeded", RequestJSON: voiceJSON(map[string]any{"render_unit": renderUnit{Key: refsPlan.ID + ":0"}})}
	if e := s.database.CreateRenderJob(refJob); e != nil {
		t.Fatal(e)
	}
	settings.VideoInput = ""
	doc["production"] = settings
	scene.SceneJSON = voiceJSON(doc)
	keptRefs, err := s.sceneProductionPlan(ctx, scene)
	if err != nil || keptRefs.VideoInput != inputReferences || keptRefs.ID != refsPlan.ID || keptRefs.Reused != 1 {
		t.Fatalf("finished reference clip not preserved: %v %s reused=%d", err, keptRefs.VideoInput, keptRefs.Reused)
	}
	// voice_first mode also resolves to references even without prior jobs.
	_ = s.database.UpdateRenderJob(&models.RenderJob{ID: refJob.ID, ProjectID: refJob.ProjectID, SceneID: refJob.SceneID, Provider: refJob.Provider, Model: refJob.Model, Status: "failed", RequestJSON: refJob.RequestJSON})
	if e := s.setSoundMode(project, soundVoiceFirst, "user"); e != nil {
		t.Fatal(e)
	}
	vfPlan, err := s.sceneProductionPlan(ctx, scene)
	if err != nil || vfPlan.VideoInput != inputReferences {
		t.Fatalf("voice_first should use references: %v %s", err, vfPlan.VideoInput)
	}
}

func TestMultiCharacterUnchainedSceneAutoPrefersReferences(t *testing.T) {
	s, scene := referenceScene(t)
	project := *scene.ProjectID
	shots, _ := s.database.ListShots(scene.ID)
	shots[0].Prompt = "Chen Wei and The Visitor face each other across the Dusk City Rooftop"
	if e := s.database.UpdateShot(&shots[0]); e != nil {
		t.Fatal(e)
	}
	scene, _ = s.database.GetScene(scene.ID)
	ctx := t.Context()

	// Both ArgoLink Seedance and Gemini Omni auto-select references when 2+ characters appear
	// in an unchained scene.
	for _, target := range []struct {
		provider, model, baseURL string
		wantPromptsNoAtImage     bool
	}{
		{"argolink", "seedance-2.0", "https://argolink.io/v1", false},
		{"gemini", "gemini-omni-1.2-flash", "https://generativelanguage.googleapis.com/v1beta", true},
	} {
		_ = s.database.SetProviderSecret(target.provider, "test-key", &target.baseURL)
		_ = s.database.SetAppSetting("default_video_provider", fmt.Sprintf("%q", target.provider))
		_ = s.database.SetAppSetting("video_model", fmt.Sprintf("%q", target.model))

		plan, err := s.sceneProductionPlan(ctx, scene)
		if err != nil || plan.VideoInput != inputReferences || len(plan.Pictures) < 2 {
			t.Fatalf("%s/%s should auto-select references for multi-char scene: err=%v input=%s pics=%d", target.provider, target.model, err, plan.VideoInput, len(plan.Pictures))
		}
		previews := sceneClipPrompts(t, s, scene.ID, false)
		if len(previews) != 1 {
			t.Fatalf("%s/%s preview len = %d", target.provider, target.model, len(previews))
		}
		if target.wantPromptsNoAtImage {
			if strings.Contains(previews[0].Prompt, "@Image") || !strings.Contains(previews[0].Prompt, "first reference image") {
				t.Fatalf("Gemini Omni reference prompt should use natural bindings:\n%s", previews[0].Prompt)
			}
		} else {
			if !strings.Contains(previews[0].Prompt, "@Image 1") {
				t.Fatalf("Seedance reference prompt should bind @Image 1:\n%s", previews[0].Prompt)
			}
		}
	}

	// Reset back to Seedance and verify explicit first_frame overrides auto-references.
	_ = s.database.SetAppSetting("default_video_provider", `"argolink"`)
	_ = s.database.SetAppSetting("video_model", `"seedance-2.0"`)
	settings := sceneProduction(scene)
	settings.VideoInput = inputFirstFrame
	var doc map[string]any
	_ = json.Unmarshal(scene.SceneJSON, &doc)
	doc["production"] = settings
	scene.SceneJSON = voiceJSON(doc)
	_ = s.database.UpdateScene(scene)
	forcedFrames, err := s.sceneProductionPlan(ctx, scene)
	if err != nil || forcedFrames.VideoInput != inputFirstFrame {
		t.Fatalf("explicit first_frame override failed: err=%v input=%s", err, forcedFrames.VideoInput)
	}

	// A scene chained from the previous scene's shared pinned location stays first_frame
	// even with VideoInput == "" and multiple cast characters.
	chainScript := &models.Script{ProjectID: &project, Idea: "chain", Title: "Chain", Summary: "chain", DraftJSON: []byte("{}")}
	if e := s.database.CreateScript(chainScript); e != nil {
		t.Fatal(e)
	}
	var locID string
	for _, id := range models.IDList(scene.AssetIDsJSON) {
		if a, e := s.database.GetAsset(id); e == nil && isLocationType(a.Type) {
			locID = a.ID
			break
		}
	}
	if locID == "" {
		t.Fatal("expected location asset in referenceScene")
	}

	prevScene := renderableScene(t, s, &chainScript.ID, "Prev Rooftop", 1, "auto")
	prevAssets := append(models.IDList(prevScene.AssetIDsJSON), locID)
	prevScene.AssetIDsJSON = voiceJSON(prevAssets)
	prevScene.CharacterIDsJSON = scene.CharacterIDsJSON
	if e := s.database.UpdateScene(prevScene); e != nil {
		t.Fatal(e)
	}
	// Give prevScene a completed output so chained first_frame activates.
	prevJob := &models.RenderJob{ProjectID: &project, SceneID: &prevScene.ID, Provider: "argolink", Model: "seedance-2.0", Status: "succeeded", RequestJSON: []byte(`{}`)}
	if e := s.database.CreateRenderJob(prevJob); e != nil {
		t.Fatal(e)
	}
	if e := s.database.CreateRenderOutput(&models.RenderOutput{RenderJobID: prevJob.ID, VideoPath: "storage/prev.mp4"}); e != nil {
		t.Fatal(e)
	}

	chainedScene := renderableScene(t, s, &chainScript.ID, "Rooftop 2", 2, "auto")
	chainedShots, _ := s.database.ListShots(chainedScene.ID)
	if len(chainedShots) > 0 {
		chainedShots[0].Prompt = "Chen Wei and The Visitor face each other across the Dusk City Rooftop"
		_ = s.database.UpdateShot(&chainedShots[0])
	}
	chainedScene, _ = s.database.GetScene(chainedScene.ID)
	chainedScene.CharacterIDsJSON = scene.CharacterIDsJSON
	chainedScene.AssetIDsJSON = voiceJSON(append(models.IDList(chainedScene.AssetIDsJSON), locID))
	if e := s.database.UpdateScene(chainedScene); e != nil {
		t.Fatal(e)
	}
	chainedScene, _ = s.database.GetScene(chainedScene.ID)

	chainedPlan, err := s.sceneProductionPlan(ctx, chainedScene)
	if err != nil || chainedPlan.VideoInput != inputFirstFrame || chainedPlan.ChainFromOutput == "" {
		t.Fatalf("chained multi-character scene should stay first_frame: err=%v input=%s chain=%q", err, chainedPlan.VideoInput, chainedPlan.ChainFromOutput)
	}
}
