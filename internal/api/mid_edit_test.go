package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"videoflow-go/internal/models"
)

func TestShotAndSceneRevertAndBatchUndo(t *testing.T) {
	s := routerServer(t, nil)
	project, err := s.database.GetActiveProjectID()
	if err != nil {
		t.Fatal(err)
	}
	sc := &models.Scene{ProjectID: &project, Title: "Orig Scene", Summary: "Initial", Duration: 5, AspectRatio: "9:16", SceneJSON: json.RawMessage(`{}`)}
	if err := s.database.CreateScene(sc); err != nil {
		t.Fatal(err)
	}
	sh := &models.Shot{SceneID: sc.ID, ShotOrder: 0, Duration: 5, Prompt: "Original shot prompt"}
	if err := s.database.CreateShot(sh); err != nil {
		t.Fatal(err)
	}

	// Update shot twice -> creates revision, revert restores Original shot prompt without 500 error.
	uw := call(t, s, "PATCH", "/shots/"+sh.ID, `{"prompt":"Second prompt","duration":6,"sync_scene_duration":true}`)
	if uw.Code != http.StatusOK {
		t.Fatalf("PATCH /shots = %d: %s", uw.Code, uw.Body.String())
	}
	revsW := call(t, s, "GET", "/shots/"+sh.ID+"/revisions", "")
	if revsW.Code != http.StatusOK {
		t.Fatalf("GET /shots/revisions = %d: %s", revsW.Code, revsW.Body.String())
	}
	var revs []models.Revision
	_ = json.Unmarshal(revsW.Body.Bytes(), &revs)
	if len(revs) == 0 {
		t.Fatal("expected at least 1 shot revision")
	}
	revW := call(t, s, "POST", "/revisions/"+revs[0].ID+"/revert", "")
	if revW.Code != http.StatusOK {
		t.Fatalf("POST /revisions/revert on shot = %d: %s", revW.Code, revW.Body.String())
	}
	restoredShot, _ := s.database.GetShot(sh.ID)
	if restoredShot.Prompt != "Original shot prompt" || restoredShot.Duration != 5 {
		t.Fatalf("shot not restored: %+v", restoredShot)
	}
}

func TestSelectedTakeUsedByCompositionAutopilotAndChaining(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg required")
	}
	s, _ := falServer(t, "done")
	project, _ := s.database.GetActiveProjectID()
	sc1 := &models.Scene{
		ProjectID:   &project,
		SceneOrder:  1,
		Title:       "Rooftop Duel",
		Summary:     "Hero draws sword",
		Duration:    4,
		AspectRatio: "16:9",
		SceneJSON:   json.RawMessage(`{"production":{"audio_mode":"silent","strategy":"auto","video_input":"references"}}`),
	}
	if err := s.database.CreateScene(sc1); err != nil {
		t.Fatal(err)
	}
	sh1 := &models.Shot{SceneID: sc1.ID, ShotOrder: 0, Duration: 4, Prompt: "Hero stands ready"}
	if err := s.database.CreateShot(sh1); err != nil {
		t.Fatal(err)
	}

	writeClip := func(name string) string {
		rel := "storage/" + name
		full := filepath.Join(s.cfg.StorageRoot, name)
		if b, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c=blue:s=160x90:r=24", "-t", "4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-y", full).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg %s: %v %s", name, err, b)
		}
		return rel
	}
	path1 := writeClip("take1.mp4")
	path2 := writeClip("take2.mp4")

	job1 := &models.RenderJob{ProjectID: &project, SceneID: &sc1.ID, Provider: "argolink", Model: "seedance-2.0", Status: models.StatusSucceeded, RequestJSON: []byte(`{"render_unit":{"key":"p1:0","index":0,"count":1,"length":4}}`)}
	_ = s.database.CreateRenderJob(job1)
	out1 := &models.RenderOutput{RenderJobID: job1.ID, VideoPath: path1}
	_ = s.database.CreateRenderOutputAndSelect(out1)

	time.Sleep(15 * time.Millisecond)
	job2 := &models.RenderJob{ProjectID: &project, SceneID: &sc1.ID, Provider: "argolink", Model: "seedance-2.0", Status: models.StatusSucceeded, RequestJSON: []byte(`{"render_unit":{"key":"p2:0","index":0,"count":1,"length":4}}`)}
	_ = s.database.CreateRenderJob(job2)
	out2 := &models.RenderOutput{RenderJobID: job2.ID, VideoPath: path2, Selected: true}
	_ = s.database.CreateRenderOutputAndSelect(out2)

	// Explicitly switch back to older take 1!
	selW := call(t, s, "POST", "/outputs/"+out1.ID+"/select", "")
	if selW.Code != http.StatusOK {
		t.Fatalf("POST /outputs/select = %d: %s", selW.Code, selW.Body.String())
	}

	draft, err := s.sceneCompositionDraft(t.Context(), sc1)
	if err != nil {
		t.Fatalf("sceneCompositionDraft failed: %v", err)
	}
	if len(draft.Clips) != 1 || draft.Clips[0].AssetID != "output-"+out1.ID {
		t.Fatalf("expected composition draft to pick selected take output-%s, got %+v", out1.ID, draft.Clips)
	}
	jobs, _ := s.database.ListRenderJobs(project)
	tail := s.previousSceneTailOutput(sc1, jobs)
	if tail == nil || tail.ID != out1.ID {
		t.Fatalf("expected chaining tail output to be %s, got %+v", out1.ID, tail)
	}
}

func TestSceneSplitMergeDuplicateAndScriptMove(t *testing.T) {
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()
	ep1 := &models.Script{ProjectID: &project, Title: "Ep 1", Idea: "i", Summary: "s", DraftJSON: []byte(`{}`)}
	ep2 := &models.Script{ProjectID: &project, Title: "Ep 2", Idea: "i2", Summary: "s2", DraftJSON: []byte(`{}`)}
	_ = s.database.CreateScript(ep1)
	_ = s.database.CreateScript(ep2)

	loc := &models.Asset{ProjectID: &project, Type: "location", Name: "Cloud Temple", FilePath: writePicture(t, s, "cloud-temple", 64, 64, 150)}
	_ = s.database.CreateAsset(loc)
	hero := &models.Character{ProjectID: &project, Name: "Wukong", Appearance: "Golden armor"}
	_ = s.database.CreateCharacter(hero)

	sc := &models.Scene{
		ProjectID:        &project,
		ScriptID:         &ep1.ID,
		SceneOrder:       1,
		Title:            "Temple Clash",
		Summary:          "Battle unfolds",
		Duration:         8,
		AspectRatio:      "16:9",
		CharacterIDsJSON: voiceJSON([]string{hero.ID}),
		AssetIDsJSON:     voiceJSON([]string{loc.ID}),
		SceneJSON:        json.RawMessage(`{"generation_brief":{"idea":"Battle","resolution":"720p"},"spoken_lines":[{"id":"l1","character_id":"` + hero.ID + `","language":"English","text":"Look out!","visible":true}]}`),
	}
	_ = s.database.CreateScene(sc)
	sh1 := &models.Shot{SceneID: sc.ID, ShotOrder: 0, Duration: 4, Prompt: "Wide shot"}
	sh2 := &models.Shot{SceneID: sc.ID, ShotOrder: 1, Duration: 4, Prompt: "Close shot"}
	_ = s.database.CreateShot(sh1)
	_ = s.database.CreateShot(sh2)

	// setSceneCast preserves pinned location asset.
	if w := call(t, s, "DELETE", "/scenes/"+sc.ID+"/cast/"+hero.ID, ""); w.Code != http.StatusOK {
		t.Fatalf("remove cast = %d: %s", w.Code, w.Body.String())
	}
	reloaded, _ := s.database.GetScene(sc.ID)
	if !strings.Contains(string(reloaded.AssetIDsJSON), loc.ID) {
		t.Fatalf("setSceneCast wiped pinned location %s: %s", loc.ID, reloaded.AssetIDsJSON)
	}
	_ = call(t, s, "POST", "/scenes/"+sc.ID+"/cast/"+hero.ID, "")

	// Split scene into two.
	sw := call(t, s, "POST", "/scenes/"+sc.ID+"/split", fmt.Sprintf(`{"after_shot_id":%q}`, sh1.ID))
	if sw.Code != http.StatusOK {
		t.Fatalf("split = %d: %s", sw.Code, sw.Body.String())
	}
	var splitRes struct {
		First  models.Scene `json:"first"`
		Second models.Scene `json:"second"`
	}
	_ = json.Unmarshal(sw.Body.Bytes(), &splitRes)
	if splitRes.First.Duration != 4 || splitRes.Second.Duration != 4 {
		t.Fatalf("expected 4s/4s split durations, got %d/%d", splitRes.First.Duration, splitRes.Second.Duration)
	}

	// Merge back into one.
	mw := call(t, s, "POST", "/scenes/merge", fmt.Sprintf(`{"scene_ids":[%q,%q]}`, splitRes.First.ID, splitRes.Second.ID))
	if mw.Code != http.StatusOK {
		t.Fatalf("merge = %d: %s", mw.Code, mw.Body.String())
	}
	var merged models.Scene
	_ = json.Unmarshal(mw.Body.Bytes(), &merged)
	if merged.Duration != 8 {
		t.Fatalf("expected 8s merged duration, got %d", merged.Duration)
	}

	// Move scene to ep2 + verify DB persistence of script_id.
	pw := call(t, s, "PATCH", "/scenes/"+merged.ID, fmt.Sprintf(`{"script_id":%q,"scene_json":{"production":{"video_input":"references"}}}`, ep2.ID))
	if pw.Code != http.StatusOK {
		t.Fatalf("patch scene = %d: %s", pw.Code, pw.Body.String())
	}
	moved, _ := s.database.GetScene(merged.ID)
	if moved.ScriptID == nil || *moved.ScriptID != ep2.ID {
		t.Fatalf("expected script_id persisted as %s, got %v", ep2.ID, moved.ScriptID)
	}
	if len(sceneSpokenLines(moved)) != 1 || sceneBrief(moved).Resolution != "720p" {
		t.Fatalf("partial scene_json patch wiped existing keys: %s", moved.SceneJSON)
	}
}

func TestShotMutationsSyncSceneDurationAndCleanSpokenLines(t *testing.T) {
	s := routerServer(t, http.NotFound)
	project, _ := s.database.GetActiveProjectID()
	hero := &models.Character{ProjectID: &project, Name: "Hero"}
	_ = s.database.CreateCharacter(hero)
	sc := &models.Scene{ProjectID: &project, Title: "Speech Sync", Duration: 4, AspectRatio: "16:9", CharacterIDsJSON: voiceJSON([]string{hero.ID}), SceneJSON: json.RawMessage(`{}`)}
	_ = s.database.CreateScene(sc)
	sh1 := &models.Shot{SceneID: sc.ID, ShotOrder: 0, Duration: 4, Prompt: "Action 1"}
	sh2 := &models.Shot{SceneID: sc.ID, ShotOrder: 1, Duration: 4, Prompt: "Action 2"}
	_ = s.database.CreateShot(sh1)
	_ = s.database.CreateShot(sh2)

	longLine := "This heroic monologue requires far more than four seconds of screen time to finish speaking naturally without getting cut off."
	scFresh, _ := s.database.GetScene(sc.ID)
	_ = s.saveSpokenLines(scFresh, []SpokenLine{{ID: "l1", CharacterID: hero.ID, Language: "English", Text: longLine, Visible: true, ShotID: sh2.ID}})

	// Fit duration should extend sh2 and scene.Duration.
	fw := call(t, s, "POST", "/scenes/"+sc.ID+"/spoken-lines/fit-duration", "")
	if fw.Code != http.StatusOK {
		t.Fatalf("fit-duration = %d: %s", fw.Code, fw.Body.String())
	}
	updatedSh2, _ := s.database.GetShot(sh2.ID)
	if updatedSh2.Duration <= 4 {
		t.Fatalf("expected shot 2 extended past 4s, got %d", updatedSh2.Duration)
	}

	// Deleting sh2 cleans spoken line shot_id and syncs duration when sync_duration=1.
	dw := call(t, s, "DELETE", "/shots/"+sh2.ID+"?sync_duration=1", "")
	if dw.Code != http.StatusOK {
		t.Fatalf("DELETE shot = %d: %s", dw.Code, dw.Body.String())
	}
	afterDel, _ := s.database.GetScene(sc.ID)
	if afterDel.Duration != 4 {
		t.Fatalf("expected scene duration synced to 4s, got %d", afterDel.Duration)
	}
	for _, l := range sceneSpokenLines(afterDel) {
		if l.ShotID == sh2.ID {
			t.Fatalf("deleted shot_id %s still on spoken line", sh2.ID)
		}
	}
}

func TestChatMultiStepBatchPlanAndExpandedMidEditActions(t *testing.T) {
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()
	baseURL := "https://argolink.io/v1"
	_ = s.database.SetProviderSecret("argolink", "k", &baseURL)
	_ = s.database.SetAppSetting("default_video_provider", `"argolink"`)
	_ = s.database.SetAppSetting("video_model", `"seedance-2.0"`)

	sc := &models.Scene{
		ProjectID:        &project,
		SceneOrder:       1,
		Title:            "Sky Bridge",
		Summary:          "Standoff",
		Duration:         5,
		AspectRatio:      "16:9",
		CharacterIDsJSON: []byte(`[]`),
		SceneJSON:        json.RawMessage(`{"generation_brief":{"resolution":"1080p"}}`),
	}
	_ = s.database.CreateScene(sc)
	sh := &models.Shot{SceneID: sc.ID, ShotOrder: 0, Duration: 5, Prompt: "Wide standoff"}
	_ = s.database.CreateShot(sh)

	// Apply a 5-step compound batch referencing $step_0.id!
	planBody := fmt.Sprintf(`{
		"label": "Add Ne Zha and upgrade Sky Bridge",
		"steps": [
			{"action":"create_character","character_changes":{"name":"Ne Zha","appearance":"Red silk ribbons"}},
			{"action":"manage_scene_cast","operation":"add","scene_id":%q,"character_id":"$step_0.id"},
			{"action":"update_scene","scene_id":%q,"scene_changes":{"duration":10,"resolution":"720p"}},
			{"action":"update_shot","shot_id":%q,"shot_changes":{"duration":10,"prompt":"Ne Zha lands on Sky Bridge"}},
			{"action":"update_spoken_lines","scene_id":%q,"spoken_lines_op":{"mode":"replace","lines":[{"id":"l1","character_id":"$step_0.id","language":"English","text":"Step aside!"}]}},
			{"action":"update_scene_production","scene_id":%q,"production_changes":{"video_input":"references"}}
		]
	}`, sc.ID, sc.ID, sh.ID, sc.ID, sc.ID)
	w := call(t, s, "POST", "/chat/apply-plan", planBody)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /chat/apply-plan = %d: %s", w.Code, w.Body.String())
	}
	var res struct {
		AppliedCount    int              `json:"applied_count"`
		BatchRevisionID string           `json:"batch_revision_id"`
		Results         []map[string]any `json:"results"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if res.AppliedCount != 6 || res.BatchRevisionID == "" {
		t.Fatalf("unexpected apply-plan response: %s", w.Body.String())
	}
	charID, _ := res.Results[0]["id"].(string)
	updatedScene, _ := s.database.GetScene(sc.ID)
	if updatedScene.Duration != 10 || sceneBrief(updatedScene).Resolution != "720p" || sceneProduction(updatedScene).VideoInput != "references" {
		t.Fatalf("scene changes not applied: dur=%d brief=%+v prod=%+v", updatedScene.Duration, sceneBrief(updatedScene), sceneProduction(updatedScene))
	}
	if cast := models.IDList(updatedScene.CharacterIDsJSON); len(cast) != 1 || cast[0] != charID {
		t.Fatalf("expected cast [%s], got %v", charID, cast)
	}
	if lines := sceneSpokenLines(updatedScene); len(lines) != 1 || lines[0].CharacterID != charID {
		t.Fatalf("expected spoken line for %s, got %+v", charID, lines)
	}

	// Verify 1-click Undo batch restores everything and deletes Ne Zha!
	uw := call(t, s, "POST", "/revisions/undo-batch", fmt.Sprintf(`{"revision_id":%q}`, res.BatchRevisionID))
	if uw.Code != http.StatusOK {
		t.Fatalf("POST /revisions/undo-batch = %d: %s", uw.Code, uw.Body.String())
	}
	revertedScene, _ := s.database.GetScene(sc.ID)
	if revertedScene.Duration != 5 || sceneBrief(revertedScene).Resolution != "1080p" || sceneProduction(revertedScene).VideoInput != "" {
		t.Fatalf("batch undo did not restore scene: dur=%d brief=%+v prod=%+v", revertedScene.Duration, sceneBrief(revertedScene), sceneProduction(revertedScene))
	}
	if _, err := s.database.GetCharacter(charID); err == nil {
		t.Fatalf("expected created character %s to be deleted by batch undo", charID)
	}
}
