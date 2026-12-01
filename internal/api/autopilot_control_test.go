package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"videoflow-go/internal/models"
)

func TestCastContrastAndReferenceAssetSelfCheckRetry(t *testing.T) {
	s, project := selfCheckServer(t)
	c1 := &models.Character{ProjectID: &project, Name: "Sun Wukong", Appearance: "Golden monkey king in bronze armor and red cape"}
	c2 := &models.Character{ProjectID: &project, Name: "Erlang Shen", Appearance: "Tall silver-armored deity with a third eye"}
	for _, c := range []*models.Character{c1, c2} {
		if e := s.database.CreateCharacter(c); e != nil {
			t.Fatal(e)
		}
	}
	chars, _ := s.database.ListCharacters(project)
	contrast := otherCastContrast(chars, c1.ID)
	if !strings.Contains(contrast, "Erlang Shen") || strings.Contains(contrast, "Sun Wukong") {
		t.Fatalf("unexpected cast contrast for c1: %q", contrast)
	}

	loc := &models.Asset{
		ProjectID:    &project,
		Type:         "location",
		Name:         "Southern Heaven Gate",
		Description:  "Towering jade and gold celestial gate surrounded by rolling clouds",
		FilePath:     writePicture(t, s, "loc-gate", 64, 64, 120),
		TagsJSON:     json.RawMessage(`[]`),
		MetadataJSON: json.RawMessage(`{"consistency_review":"ready","provider":"fal"}`),
	}
	if e := s.database.CreateAsset(loc); e != nil {
		t.Fatal(e)
	}
	sc := &models.Scene{
		ProjectID:        &project,
		Title:            "南天门对峙",
		Summary:          "Sun Wukong faces Erlang Shen at the gate",
		SceneOrder:       1,
		Duration:         6,
		AspectRatio:      "16:9",
		CharacterIDsJSON: voiceJSON([]string{c1.ID, c2.ID}),
		AssetIDsJSON:     voiceJSON([]string{loc.ID}),
		SceneJSON:        []byte(`{"story_asset_ids":["` + loc.ID + `"]}`),
	}
	if e := s.database.CreateScene(sc); e != nil {
		t.Fatal(e)
	}

	runner := &autopilotRunner{s: s, op: &models.Op{ID: "op-ref"}, project: project, body: autopilotRequest{SceneIDs: []string{sc.ID}, FullAuto: true}, scenes: []models.Scene{*sc}}
	targets := runner.autopilotPictureTargets(context.Background())
	foundRef := false
	for _, target := range targets {
		if target.Kind == selfCheckReferenceAsset && target.ID == loc.ID {
			foundRef = true
		}
	}
	if !foundRef {
		t.Fatalf("expected location asset %s in autopilotPictureTargets, got %+v", loc.ID, targets)
	}
	if got := selfCheckKind("location"); got != selfCheckReferenceAsset {
		t.Fatalf("selfCheckKind(location) = %q", got)
	}

	replacement := &models.Asset{
		ProjectID:    &project,
		Type:         "location",
		Name:         "Southern Heaven Gate",
		Description:  loc.Description,
		FilePath:     writePicture(t, s, "loc-gate-2", 64, 64, 180),
		TagsJSON:     json.RawMessage(`[]`),
		MetadataJSON: json.RawMessage(`{"consistency_review":"ready","provider":"fal"}`),
	}
	if e := s.database.CreateAsset(replacement); e != nil {
		t.Fatal(e)
	}
	s.replaceSceneAssetRef(project, loc.ID, replacement.ID)
	updatedScene, _ := s.database.GetScene(sc.ID)
	bound := models.IDList(updatedScene.AssetIDsJSON)
	if len(bound) != 1 || bound[0] != replacement.ID {
		t.Fatalf("expected scene AssetIDsJSON replaced with %s, got %v", replacement.ID, bound)
	}
	oldAsset, _ := s.database.GetAsset(loc.ID)
	if !strings.Contains(string(oldAsset.MetadataJSON), `"rejected"`) {
		t.Fatalf("expected old asset rejected, got %s", oldAsset.MetadataJSON)
	}
}

func TestAutopilotCheckpointsConfirmVisualsAndExport(t *testing.T) {
	fastAutopilot(t)
	s, _ := falServer(t, "done")
	project, _ := s.database.GetActiveProjectID()

	hero := &models.Character{ProjectID: &project, Name: "Hero", Appearance: "Gold armor"}
	if e := s.database.CreateCharacter(hero); e != nil {
		t.Fatal(e)
	}
	sheet := &models.Asset{ProjectID: &project, CharacterID: &hero.ID, Type: "character_reference", Name: "Hero reference", FilePath: writePicture(t, s, "hero-ref", 64, 64, 150), TagsJSON: json.RawMessage(`[]`), MetadataJSON: json.RawMessage(`{"consistency_review":"approved","provider":"fal"}`)}
	if e := s.database.CreateAsset(sheet); e != nil {
		t.Fatal(e)
	}
	hero.ReferenceAssetIDsJSON = voiceJSON([]string{sheet.ID})
	_ = s.database.UpdateCharacter(hero)

	script := &models.Script{ProjectID: &project, Idea: "Battle", Title: "Battle", Summary: "Hero battles", DraftJSON: json.RawMessage(`{}`)}
	if e := s.database.CreateScript(script); e != nil {
		t.Fatal(e)
	}
	sc := &models.Scene{
		ProjectID:        &project,
		ScriptID:         &script.ID,
		Title:            "Gate Battle",
		Summary:          "Hero stands ready",
		SceneOrder:       1,
		Duration:         5,
		AspectRatio:      "16:9",
		CharacterIDsJSON: voiceJSON([]string{hero.ID}),
		AssetIDsJSON:     json.RawMessage(`[]`),
		SceneJSON:        json.RawMessage(`{"production":{"audio_mode":"silent","strategy":"auto"}}`),
	}
	if e := s.database.CreateScene(sc); e != nil {
		t.Fatal(e)
	}
	_ = s.database.ReplaceSceneShots(sc, []models.Shot{{ShotOrder: 1, Duration: 5, Prompt: "Hero looks ahead"}})

	oldMaker := autopilotKeyframeMaker
	autopilotKeyframeMaker = func(srv *Server, ctx context.Context, scene *models.Scene, prev, note string) (string, error) {
		rev, _ := srv.sceneInputRevision(scene)
		ctxRev := ""
		if _, snap, e := srv.directorGenerationContext(guidedStoryContext(ctx, *scene.ProjectID, nil), scene.ProjectID, scene.ID, nil); e == nil {
			ctxRev = snap.Revision
		}
		board := &models.Asset{ProjectID: &project, Type: "storyboard", Name: scene.Title + " storyboard", FilePath: writePicture(t, srv, "sb-"+scene.ID, 64, 36, 120), TagsJSON: json.RawMessage(`[]`), MetadataJSON: voiceJSON(map[string]any{"scene_id": scene.ID, "scene_input_revision": rev, "director_context_revision": ctxRev, "consistency_review": "ready"})}
		if e := srv.database.CreateAsset(board); e != nil {
			return "", e
		}
		_, e := srv.attachStoryboard(scene, []models.Asset{*board})
		return board.ID, e
	}
	t.Cleanup(func() { autopilotKeyframeMaker = oldMaker })

	// 1) ConfirmVisuals pauses after preparing visuals, spending 0 video renders.
	w := call(t, s, "POST", "/autopilot/finish?background=true", fmt.Sprintf(`{"script_id":%q,"confirm_visuals":true,"character_pictures":true}`, script.ID))
	if w.Code != 202 {
		t.Fatalf("start confirm_visuals: %d %s", w.Code, w.Body.String())
	}
	var started struct {
		OpID string `json:"op_id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &started)
	op := waitForOpDone(t, s, started.OpID)
	if op.Status != models.StatusSucceeded {
		t.Fatalf("confirm_visuals status=%s err=%v", op.Status, op.Error)
	}
	var visRes struct {
		AwaitingConfirmation bool             `json:"awaiting_confirmation"`
		Checkpoint           string           `json:"checkpoint"`
		References           []map[string]any `json:"references"`
		Photos               []map[string]any `json:"photos"`
		History              []map[string]any `json:"history"`
	}
	if e := json.Unmarshal(op.ResultJSON, &visRes); e != nil || !visRes.AwaitingConfirmation || visRes.Checkpoint != "visuals_ready" || len(visRes.References) != 1 || len(visRes.Photos) != 1 {
		t.Fatalf("unexpected visuals checkpoint result: %s", op.ResultJSON)
	}
	if jobs, _ := s.database.ListRenderJobs(project); len(jobs) != 0 {
		t.Fatalf("confirm_visuals created %d render jobs, want 0", len(jobs))
	}

	// 2) ConfirmExport renders videos and pauses before export.
	w2 := call(t, s, "POST", "/autopilot/finish?background=true", fmt.Sprintf(`{"script_id":%q,"confirm_visuals":false,"confirm_export":true}`, script.ID))
	if w2.Code != 202 {
		t.Fatalf("start confirm_export: %d %s", w2.Code, w2.Body.String())
	}
	var started2 struct {
		OpID string `json:"op_id"`
	}
	_ = json.Unmarshal(w2.Body.Bytes(), &started2)
	deadline := time.Now().Add(10 * time.Second)
	finishedJob := false
	for time.Now().Before(deadline) {
		jobs, _ := s.database.ListRenderJobs(project)
		for i := range jobs {
			if jobs[i].Status == "pending" || jobs[i].Status == "running" {
				outPath := writePicture(t, s, "clip-"+jobs[i].ID, 64, 36, 90)
				_ = s.database.CreateRenderOutput(&models.RenderOutput{RenderJobID: jobs[i].ID, VideoPath: outPath})
				jobs[i].Status = models.StatusSucceeded
				_ = s.database.UpdateRenderJob(&jobs[i])
				finishedJob = true
			}
		}
		if finishedJob {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !finishedJob {
		t.Fatal("timed out waiting for ConfirmExport render job")
	}
	op2 := waitForOpDone(t, s, started2.OpID)
	if op2.Status != models.StatusSucceeded {
		t.Fatalf("confirm_export status=%s err=%v", op2.Status, op2.Error)
	}
	var expRes struct {
		AwaitingConfirmation bool             `json:"awaiting_confirmation"`
		Checkpoint           string           `json:"checkpoint"`
		Clips                []map[string]any `json:"clips"`
	}
	if e := json.Unmarshal(op2.ResultJSON, &expRes); e != nil || !expRes.AwaitingConfirmation || expRes.Checkpoint != "clips_ready" || len(expRes.Clips) != 1 {
		t.Fatalf("unexpected export checkpoint result: %s", op2.ResultJSON)
	}
}

func TestCancelRunningAutopilotOpInterruptsCleanlyAndAllowsRestart(t *testing.T) {
	fastAutopilot(t)
	s, _ := falServer(t, "done")
	project, _ := s.database.GetActiveProjectID()
	script := &models.Script{ProjectID: &project, Idea: "Test", Title: "Test", Summary: "Test", DraftJSON: json.RawMessage(`{}`)}
	if e := s.database.CreateScript(script); e != nil {
		t.Fatal(e)
	}
	sc := renderableScene(t, s, &script.ID, "WaitScene", 1, "auto")

	entered := make(chan struct{})
	release := make(chan struct{})
	oldMaker := autopilotKeyframeMaker
	autopilotKeyframeMaker = func(srv *Server, ctx context.Context, scene *models.Scene, prev, note string) (string, error) {
		close(entered)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-release:
			return "", fmt.Errorf("should have been canceled")
		}
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		autopilotKeyframeMaker = oldMaker
	})

	sc.AssetIDsJSON = json.RawMessage(`[]`)
	_ = s.database.UpdateScene(sc)

	w := call(t, s, "POST", "/autopilot/finish?background=true", fmt.Sprintf(`{"script_id":%q,"keyframes_only":true}`, script.ID))
	if w.Code != 202 {
		t.Fatalf("start keyframes: %d %s", w.Code, w.Body.String())
	}
	var started struct {
		OpID string `json:"op_id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &started)

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for keyframe maker to start")
	}

	cancelResp := call(t, s, "POST", "/ops/"+started.OpID+"/cancel", `{}`)
	if cancelResp.Code != 200 || !strings.Contains(cancelResp.Body.String(), `"canceled":true`) {
		t.Fatalf("cancel response: %d %s", cancelResp.Code, cancelResp.Body.String())
	}

	op := waitForOpDone(t, s, started.OpID)
	if op.Status != models.StatusCanceled {
		t.Fatalf("expected canceled op status, got %q (err=%v result=%s)", op.Status, op.Error, op.ResultJSON)
	}
	var res struct {
		Interrupted bool   `json:"interrupted"`
		Stage       string `json:"stage"`
	}
	if e := json.Unmarshal(op.ResultJSON, &res); e != nil || !res.Interrupted {
		t.Fatalf("expected interrupted result, got %s", op.ResultJSON)
	}

	autopilotKeyframeMaker = func(srv *Server, ctx context.Context, scene *models.Scene, prev, note string) (string, error) {
		board := &models.Asset{ProjectID: &project, Type: "storyboard", Name: "sb", FilePath: writePicture(t, srv, "sb-resumed", 64, 36, 100), TagsJSON: json.RawMessage(`[]`), MetadataJSON: voiceJSON(map[string]any{"scene_id": scene.ID, "consistency_review": "ready"})}
		_ = srv.database.CreateAsset(board)
		_, _ = srv.attachStoryboard(scene, []models.Asset{*board})
		return board.ID, nil
	}
	restart := call(t, s, "POST", "/autopilot/finish?background=true", fmt.Sprintf(`{"script_id":%q,"keyframes_only":true}`, script.ID))
	if restart.Code != 202 {
		t.Fatalf("restart after cancel failed: %d %s", restart.Code, restart.Body.String())
	}
	var restarted struct {
		OpID           string `json:"op_id"`
		AlreadyRunning bool   `json:"already_running"`
	}
	_ = json.Unmarshal(restart.Body.Bytes(), &restarted)
	if restarted.AlreadyRunning || restarted.OpID == "" || restarted.OpID == started.OpID {
		t.Fatalf("expected fresh op after cancel, got %+v (old=%s)", restarted, started.OpID)
	}
	op2 := waitForOpDone(t, s, restarted.OpID)
	if op2.Status != models.StatusSucceeded {
		t.Fatalf("restarted op status=%s err=%v", op2.Status, op2.Error)
	}
}

func TestCancelOrphanedOpMarksCanceledAndFinishedIsIdempotent(t *testing.T) {
	s, _ := falServer(t, "done")
	project, _ := s.database.GetActiveProjectID()
	orphan := &models.Op{Kind: "autopilot", Status: models.StatusRunning, ProjectID: &project}
	if e := s.database.CreateOp(orphan); e != nil {
		t.Fatal(e)
	}

	w := call(t, s, "POST", "/ops/"+orphan.ID+"/cancel", `{}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"canceled":true`) || !strings.Contains(w.Body.String(), `"status":"canceled"`) {
		t.Fatalf("orphan cancel response: %d %s", w.Code, w.Body.String())
	}
	updated, err := s.database.GetOp(orphan.ID)
	if err != nil || updated.Status != models.StatusCanceled {
		t.Fatalf("orphan DB status = %q, err=%v", updated.Status, err)
	}

	wAgain := call(t, s, "POST", "/ops/"+orphan.ID+"/cancel", `{}`)
	if wAgain.Code != 200 || !strings.Contains(wAgain.Body.String(), `"already_finished":true`) || !strings.Contains(wAgain.Body.String(), `"canceled":true`) {
		t.Fatalf("second cancel response: %d %s", wAgain.Code, wAgain.Body.String())
	}
}

func waitForOpDone(t *testing.T, s *Server, opID string) *models.Op {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		op, err := s.database.GetOp(opID)
		if err == nil && op.Status != models.StatusRunning && op.Status != models.StatusPending {
			return op
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("op %s did not reach terminal state in time", opID)
	return nil
}
