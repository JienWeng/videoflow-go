package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"videoflow-go/internal/db"
	"videoflow-go/internal/models"
)

func TestForceDeleteAssetDetachesAndPreservesDefault409(t *testing.T) {
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()

	bg := &models.Asset{ProjectID: &project, Type: "background", Name: "Sunny Park", FilePath: "storage/park.png"}
	if err := s.database.CreateAsset(bg); err != nil {
		t.Fatal(err)
	}
	char := &models.Character{
		ProjectID:             &project,
		Name:                  "Lele",
		ReferenceAssetIDsJSON: voiceJSON([]string{bg.ID}),
	}
	if err := s.database.CreateCharacter(char); err != nil {
		t.Fatal(err)
	}
	scene := &models.Scene{
		ProjectID:    &project,
		Title:        "Scene One",
		Duration:     5,
		AspectRatio:  "9:16",
		AssetIDsJSON: voiceJSON([]string{bg.ID}),
		SceneJSON: voiceJSON(map[string]any{
			"story_asset_ids":      []string{bg.ID},
			"active_storyboard_id": bg.ID,
			"production": map[string]any{
				"end_transition":     "asset",
				"end_frame_asset_id": bg.ID,
			},
		}),
	}
	if err := s.database.CreateScene(scene); err != nil {
		t.Fatal(err)
	}
	shot := &models.Shot{SceneID: scene.ID, ShotOrder: 0, Duration: 5, Prompt: "Run", AssetIDsJSON: voiceJSON([]string{bg.ID})}
	if err := s.database.CreateShot(shot); err != nil {
		t.Fatal(err)
	}
	sess, err := s.database.CreateDirectorSession(project, "codex", "Main chat")
	if err != nil {
		t.Fatal(err)
	}
	_ = s.database.SetDirectorSelection(sess.ID, project, voiceJSON(map[string]any{"asset_ids": []string{bg.ID}}))

	// Default delete still blocks with 409 when attached.
	if w := call(t, s, "DELETE", "/assets/"+bg.ID, ""); w.Code != 409 {
		t.Fatalf("expected 409 for in-use asset without force=1, got %d %s", w.Code, w.Body.String())
	}

	// Force delete detaches across scene, character, shot, and director context, then deletes.
	w := call(t, s, "DELETE", "/assets/"+bg.ID+"?force=1", "")
	if w.Code != 200 {
		t.Fatalf("force delete = %d %s", w.Code, w.Body.String())
	}
	var res struct {
		Status       string `json:"status"`
		DetachedFrom int    `json:"detached_from"`
	}
	if json.Unmarshal(w.Body.Bytes(), &res) != nil || res.Status != "deleted" || res.DetachedFrom < 4 {
		t.Fatalf("unexpected force delete response: %+v", res)
	}
	if _, err := s.database.GetAsset(bg.ID); err == nil {
		t.Fatal("expected asset row to be deleted")
	}

	scAfter, err := s.database.GetScene(scene.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(scAfter.AssetIDsJSON), bg.ID) || strings.Contains(string(scAfter.SceneJSON), bg.ID) {
		t.Fatalf("scene still references deleted asset: assets=%s meta=%s", scAfter.AssetIDsJSON, scAfter.SceneJSON)
	}
	chAfter, _ := s.database.GetCharacter(char.ID)
	if strings.Contains(string(chAfter.ReferenceAssetIDsJSON), bg.ID) {
		t.Fatalf("character still references deleted asset: %s", chAfter.ReferenceAssetIDsJSON)
	}
	shAfter, _ := s.database.GetShot(shot.ID)
	if strings.Contains(string(shAfter.AssetIDsJSON), bg.ID) {
		t.Fatalf("shot still references deleted asset: %s", shAfter.AssetIDsJSON)
	}
	selAfter, _ := s.database.GetDirectorSelection(sess.ID)
	if strings.Contains(string(selAfter), bg.ID) {
		t.Fatalf("director selection still references deleted asset: %s", selAfter)
	}
}

func TestScriptRenameAndDeleteModes(t *testing.T) {
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()

	makeStory := func(title string) (*models.Script, *models.Scene) {
		sc := &models.Script{ProjectID: &project, Title: title, Idea: "idea", Summary: "sum"}
		if err := s.database.CreateScript(sc); err != nil {
			t.Fatal(err)
		}
		scene := &models.Scene{ProjectID: &project, ScriptID: &sc.ID, Title: title + " Scene", Duration: 5, AspectRatio: "9:16"}
		if err := s.database.CreateScene(scene); err != nil {
			t.Fatal(err)
		}
		return sc, scene
	}

	story1, scene1 := makeStory("Episode 1")
	story2, scene2 := makeStory("Episode 2")

	// Rename story1
	rw := call(t, s, "PATCH", "/scripts/"+story1.ID, `{"title":"  Renamed Episode 1  "}`)
	if rw.Code != 200 {
		t.Fatalf("PATCH script = %d %s", rw.Code, rw.Body.String())
	}
	var renamed models.Script
	_ = json.Unmarshal(rw.Body.Bytes(), &renamed)
	if renamed.Title != "Renamed Episode 1" {
		t.Fatalf("title = %q", renamed.Title)
	}

	// Delete story1 with scenes
	dw1 := call(t, s, "DELETE", "/scripts/"+story1.ID, "")
	if dw1.Code != 200 || !strings.Contains(dw1.Body.String(), `"deleted_scenes":1`) {
		t.Fatalf("DELETE script = %d %s", dw1.Code, dw1.Body.String())
	}
	if _, err := s.database.GetScene(scene1.ID); err == nil {
		t.Fatal("expected scene1 to be deleted with script")
	}

	// Delete story2 keeping scenes
	dw2 := call(t, s, "DELETE", "/scripts/"+story2.ID+"?keep_scenes=1", "")
	if dw2.Code != 200 || !strings.Contains(dw2.Body.String(), `"deleted_scenes":0`) {
		t.Fatalf("DELETE script keep_scenes = %d %s", dw2.Code, dw2.Body.String())
	}
	kept, err := s.database.GetScene(scene2.ID)
	if err != nil || kept.ScriptID != nil {
		t.Fatalf("expected scene2 kept with nil script_id, err=%v kept=%+v", err, kept)
	}
}

func TestDeleteRenderOutputAndJobBehavior(t *testing.T) {
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()
	scenes := storyScenes(t, s, "Clip Scene")
	sceneID := scenes[0].ID

	// Old job + output (not selected) and newer job + selected output
	oldJob := &models.RenderJob{ProjectID: &project, SceneID: &sceneID, Provider: "argolink", Model: "seedance-2.0", Status: models.StatusSucceeded, RequestJSON: []byte(`{"render_unit":{"index":0}}`)}
	_ = s.database.CreateRenderJob(oldJob)
	oldRel := "storage/outputs/old.mp4"
	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, "outputs/old.mp4"), []byte("old"), 0600)
	oldOut := &models.RenderOutput{RenderJobID: oldJob.ID, VideoPath: oldRel, Selected: false}
	_ = s.database.CreateRenderOutputAndSelect(oldOut)

	newJob := &models.RenderJob{ProjectID: &project, SceneID: &sceneID, Provider: "argolink", Model: "seedance-2.0", Status: models.StatusSucceeded, RequestJSON: []byte(`{"render_unit":{"index":0}}`)}
	_ = s.database.CreateRenderJob(newJob)
	newRel := "storage/outputs/new.mp4"
	newThumb := "storage/outputs/new.jpg"
	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, "outputs/new.mp4"), []byte("new"), 0600)
	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, "outputs/new.jpg"), []byte("jpg"), 0600)
	newOut := &models.RenderOutput{RenderJobID: newJob.ID, VideoPath: newRel, ThumbnailPath: &newThumb, Selected: true}
	_ = s.database.CreateRenderOutputAndSelect(newOut)

	// Deleting selected newOut promotes oldOut and removes unreferenced files.
	if w := call(t, s, "DELETE", "/outputs/"+newOut.ID, ""); w.Code != 200 {
		t.Fatalf("DELETE output = %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(s.cfg.StorageRoot, "outputs/new.mp4")); !os.IsNotExist(err) {
		t.Fatalf("expected unreferenced video file removed, err=%v", err)
	}
	promoted, err := s.database.GetRenderOutput(oldOut.ID)
	if err != nil || !promoted.Selected {
		t.Fatalf("expected sibling take promoted to selected=true, err=%v out=%+v", err, promoted)
	}

	// Active/running job cannot be deleted (409).
	activeJob := &models.RenderJob{ProjectID: &project, SceneID: &sceneID, Provider: "argolink", Model: "seedance-2.0", Status: models.StatusRunning}
	_ = s.database.CreateRenderJob(activeJob)
	if w := call(t, s, "DELETE", "/render-jobs/"+activeJob.ID, ""); w.Code != 409 {
		t.Fatalf("expected 409 for active render job, got %d %s", w.Code, w.Body.String())
	}

	// Deleting finished oldJob cascades oldOut and deletes old.mp4.
	if w := call(t, s, "DELETE", "/render-jobs/"+oldJob.ID, ""); w.Code != 200 {
		t.Fatalf("DELETE render job = %d %s", w.Code, w.Body.String())
	}
	if _, err := s.database.GetRenderOutput(oldOut.ID); err == nil {
		t.Fatal("expected oldOut cascaded on job delete")
	}
	if _, err := os.Stat(filepath.Join(s.cfg.StorageRoot, "outputs/old.mp4")); !os.IsNotExist(err) {
		t.Fatalf("expected old.mp4 removed after job delete, err=%v", err)
	}
}

func TestDirectorSessionRenameAndDelete(t *testing.T) {
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()

	first, err := s.database.CreateDirectorSession(project, "codex", "First")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.database.CreateDirectorSession(project, "claude", "Second")
	if err != nil {
		t.Fatal(err)
	}

	// Rename first
	rw := call(t, s, "PATCH", "/director/sessions/"+first.ID, `{"title":"Renamed Chat"}`)
	if rw.Code != 200 {
		t.Fatalf("PATCH session = %d %s", rw.Code, rw.Body.String())
	}
	var updated db.DirectorSession
	_ = json.Unmarshal(rw.Body.Bytes(), &updated)
	if updated.Title != "Renamed Chat" {
		t.Fatalf("expected Renamed Chat, got %q", updated.Title)
	}

	// Delete selected session (`second`): promotes `first` to selected=true.
	dw := call(t, s, "DELETE", "/director/sessions/"+second.ID, "")
	if dw.Code != 200 {
		t.Fatalf("DELETE session = %d %s", dw.Code, dw.Body.String())
	}
	firstAfter, err := s.database.GetDirectorSession(first.ID, project)
	if err != nil || !firstAfter.Selected {
		t.Fatalf("expected first session promoted to selected, err=%v got=%+v", err, firstAfter)
	}

	// Running session cannot be deleted (409).
	if _, err := s.database.BeginDirectorTurn(first.ID, project, "req-1", "chat", nil); err != nil {
		t.Fatal(err)
	}
	if w := call(t, s, "DELETE", "/director/sessions/"+first.ID, ""); w.Code != 409 {
		t.Fatalf("expected 409 when deleting running session, got %d %s", w.Code, w.Body.String())
	}
}
