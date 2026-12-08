package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"videoflow-go/internal/agents"
	"videoflow-go/internal/composition"
	"videoflow-go/internal/models"
)

func TestXProjectIdIsolatesRequestsAndFallsBackSafely(t *testing.T) {
	s := routerServer(t, nil)
	projA, err := s.database.GetActiveProjectID()
	if err != nil {
		t.Fatal(err)
	}
	projB, err := s.database.CreateProject("Project Beta", "")
	if err != nil {
		t.Fatal(err)
	}
	// Make Beta the global DB active project.
	if err := s.database.ActivateProject(projB.ID); err != nil {
		t.Fatal(err)
	}
	sceneA := &models.Scene{ProjectID: &projA, SceneOrder: 1, Title: "Alpha Scene", AspectRatio: "16:9", CharacterIDsJSON: []byte("[]"), SceneJSON: []byte("{}")}
	sceneB := &models.Scene{ProjectID: &projB.ID, SceneOrder: 1, Title: "Beta Scene", AspectRatio: "16:9", CharacterIDsJSON: []byte("[]"), SceneJSON: []byte("{}")}
	if err := s.database.CreateScene(sceneA); err != nil {
		t.Fatal(err)
	}
	if err := s.database.CreateScene(sceneB); err != nil {
		t.Fatal(err)
	}

	reqActive := httptest.NewRequest("GET", "/projects/active", nil)
	reqActive.Header.Set("X-Project-Id", projA)
	wActive := httptest.NewRecorder()
	s.Router().ServeHTTP(wActive, reqActive)
	if wActive.Code != http.StatusOK {
		t.Fatalf("GET /projects/active with X-Project-Id = %d: %s", wActive.Code, wActive.Body.String())
	}
	var gotProj models.Project
	_ = json.Unmarshal(wActive.Body.Bytes(), &gotProj)
	if gotProj.ID != projA {
		t.Fatalf("got active project %q with X-Project-Id=%q, want %q", gotProj.ID, projA, projA)
	}

	reqScenes := httptest.NewRequest("GET", "/scenes", nil)
	reqScenes.Header.Set("X-Project-Id", projA)
	wScenes := httptest.NewRecorder()
	s.Router().ServeHTTP(wScenes, reqScenes)
	if wScenes.Code != http.StatusOK || !strings.Contains(wScenes.Body.String(), "Alpha Scene") || strings.Contains(wScenes.Body.String(), "Beta Scene") {
		t.Fatalf("GET /scenes scoped to A unexpected: %d %s", wScenes.Code, wScenes.Body.String())
	}

	// Unknown X-Project-Id falls back safely to global active project (projB).
	reqUnknown := httptest.NewRequest("GET", "/projects/active", nil)
	reqUnknown.Header.Set("X-Project-Id", "nonexistent-proj")
	wUnknown := httptest.NewRecorder()
	s.Router().ServeHTTP(wUnknown, reqUnknown)
	if wUnknown.Code != http.StatusOK {
		t.Fatalf("GET /projects/active fallback = %d: %s", wUnknown.Code, wUnknown.Body.String())
	}
	var fallbackProj models.Project
	_ = json.Unmarshal(wUnknown.Body.Bytes(), &fallbackProj)
	if fallbackProj.ID != projB.ID {
		t.Fatalf("unknown X-Project-Id fell back to %q, want global active %q", fallbackProj.ID, projB.ID)
	}
}

func TestBrokerSubscribeProjectFiltersByProjectID(t *testing.T) {
	s := routerServer(t, nil)
	chA := s.broker.SubscribeProject("proj_A")
	defer s.broker.Unsubscribe(chA)

	s.broker.Publish(map[string]any{"type": "job_updated", "project_id": "proj_B", "job_id": "jB"})
	s.broker.Publish(map[string]any{"type": "job_updated", "project_id": "proj_A", "job_id": "jA"})

	select {
	case msg := <-chA:
		if !strings.Contains(msg, `"jA"`) {
			t.Fatalf("expected proj_A event first, got %s", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for proj_A event")
	}

	select {
	case extra := <-chA:
		t.Fatalf("unexpected leaked event from proj_B: %s", extra)
	default:
	}
}

func TestFilmSpeechAndSceneCompositionHandleVoiceTrackPrefixAndLength(t *testing.T) {
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()
	spans, timing := s.filmSpeech(project, composition.Manifest{
		Audio: []composition.Clip{{ID: "va1", AssetID: "voicetrack_line1", Start: 1.5, Duration: 2.5}},
	})
	if len(spans) != 1 || spans[0].Start != 1.5 || spans[0].End != 4.0 || timing != timingHeard {
		t.Fatalf("filmSpeech(voicetrack_) = %+v timing=%q, want 1 span [1.5..4.0] heard", spans, timing)
	}

	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	dir := filepath.Join(s.cfg.StorageRoot, "p0vf")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	vidFull := filepath.Join(dir, "clip6s.mp4")
	audFull := filepath.Join(dir, "vt55s.mp3")
	if out, err := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "color=c=black:s=320x240:r=24:d=6", "-f", "lavfi", "-i", "anullsrc=r=24000:cl=mono", "-t", "6", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", vidFull).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg vid failed: %v (%s)", err, out)
	}
	if out, err := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "anullsrc=r=24000:cl=mono", "-t", "5.5", "-c:a", "libmp3lame", audFull).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg mp3 failed: %v (%s)", err, out)
	}

	vtAsset := &models.Asset{
		ID:        "voicetrack_long1",
		ProjectID: &project,
		Type:      "voice",
		Name:      "Voice track",
		FilePath:  "storage/p0vf/vt55s.mp3",
	}
	if err := s.database.CreateUploadedAsset(vtAsset); err != nil {
		t.Fatal(err)
	}
	scene := &models.Scene{
		ProjectID:        &project,
		SceneOrder:       1,
		Title:            "Voice First Extended",
		Duration:         4,
		AspectRatio:      "16:9",
		CharacterIDsJSON: []byte("[]"),
		SceneJSON:        voiceJSON(map[string]any{"production": productionSettings{AudioMode: "native"}}),
	}
	if err := s.database.CreateScene(scene); err != nil {
		t.Fatal(err)
	}
	job := &models.RenderJob{
		ProjectID:   &project,
		SceneID:     &scene.ID,
		Provider:    "argolink",
		Model:       "seedance-2.0",
		Status:      models.StatusSucceeded,
		RequestJSON: voiceJSON(map[string]any{"voice_track": vtAsset.ID, "duration": 6}),
	}
	if err := s.database.CreateRenderJob(job); err != nil {
		t.Fatal(err)
	}
	out := &models.RenderOutput{
		RenderJobID: job.ID,
		VideoPath:   "storage/p0vf/clip6s.mp4",
		Selected:    true,
	}
	if err := s.database.CreateRenderOutputAndSelect(out); err != nil {
		t.Fatal(err)
	}

	draft, err := s.sceneCompositionDraft(context.Background(), scene)
	if err != nil {
		t.Fatalf("sceneCompositionDraft failed: %v", err)
	}
	if len(draft.Clips) != 1 || len(draft.Audio) != 1 {
		t.Fatalf("unexpected draft tracks: clips=%d audio=%d", len(draft.Clips), len(draft.Audio))
	}
	if draft.Clips[0].Duration < 5.4 {
		t.Fatalf("expected clip.Duration extended to cover 5.5s voice track, got %.3f", draft.Clips[0].Duration)
	}
	if draft.Audio[0].Duration < 5.4 {
		t.Fatalf("expected voice audio track preserved at ~5.5s, got %.3f", draft.Audio[0].Duration)
	}
}

func TestRenderNegativesAppendedToFinalPrompt(t *testing.T) {
	s, _ := falServer(t, "done")
	scene := renderableScene(t, s, nil, "Neg Check", 1, "auto")
	if err := s.database.SetAppSetting("render_negatives", `["watermark","extra hands"]`); err != nil {
		t.Fatal(err)
	}
	preview := sceneClipPrompts(t, s, scene.ID, false)
	if len(preview) != 1 {
		t.Fatalf("expected 1 preview clip, got %d", len(preview))
	}
	if !strings.Contains(preview[0].Prompt, "Avoid: watermark, extra hands") {
		t.Fatalf("expected render_negatives appended to final_prompt, got:\n%s", preview[0].Prompt)
	}
}

func TestChatAttachmentsAcceptsAudioWithoutFrameExtraction(t *testing.T) {
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()
	audioDir := filepath.Join(s.cfg.StorageRoot, "audio")
	if err := os.MkdirAll(audioDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(audioDir, "line.wav"), []byte("RIFF\x00\x00\x00\x00WAVEfmt "), 0600); err != nil {
		t.Fatal(err)
	}
	a := &models.Asset{
		ProjectID: &project,
		Type:      "voice",
		Name:      "studio-vo.wav",
		FilePath:  "storage/audio/line.wav",
	}
	if err := s.database.CreateUploadedAsset(a); err != nil {
		t.Fatal(err)
	}
	atts, err := s.chatAttachments(project, []string{a.ID})
	if err != nil {
		t.Fatalf("chatAttachments rejected audio: %v", err)
	}
	if len(atts) != 1 || atts[0].Kind != "audio" {
		t.Fatalf("unexpected attachment: %+v", atts)
	}
	previews, dir, err := attachmentPreviews(context.Background(), atts)
	if dir != "" {
		defer os.RemoveAll(dir)
	}
	if err != nil {
		t.Fatalf("attachmentPreviews failed on audio attachment: %v", err)
	}
	if len(previews) != 0 {
		t.Fatalf("expected 0 image previews for audio, got %d", len(previews))
	}
}

func TestListDirectorTurnsReturnsNewest200Chronologically(t *testing.T) {
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()
	sess, err := s.database.CreateDirectorSession(project, "claude", "History cap check")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 205; i++ {
		turn, err := s.database.BeginDirectorTurn(sess.ID, project, fmt.Sprintf("req-%03d", i), "chat", json.RawMessage(fmt.Sprintf(`{"n":%d}`, i)))
		if err != nil {
			t.Fatalf("BeginDirectorTurn %d: %v", i, err)
		}
		if err := s.database.FinishDirectorTurn(turn.ID, models.StatusSucceeded, json.RawMessage(`{}`), ""); err != nil {
			t.Fatalf("FinishDirectorTurn %d: %v", i, err)
		}
	}
	turns, err := s.database.ListDirectorTurns(sess.ID, project)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 200 {
		t.Fatalf("expected 200 turns, got %d", len(turns))
	}
	if string(turns[0].RequestJSON) != `{"n":5}` || string(turns[199].RequestJSON) != `{"n":204}` {
		t.Fatalf("expected turns[0]=n:5 and turns[199]=n:204, got first=%s last=%s", turns[0].RequestJSON, turns[199].RequestJSON)
	}
}

func TestApplyChatPlanPartialFailurePreservesBatchUndo(t *testing.T) {
	s := routerServer(t, nil)
	project, _ := s.database.GetActiveProjectID()
	sc := &models.Scene{ProjectID: &project, SceneOrder: 1, Title: "Original Title", AspectRatio: "16:9", CharacterIDsJSON: []byte("[]"), SceneJSON: []byte("{}")}
	if err := s.database.CreateScene(sc); err != nil {
		t.Fatal(err)
	}
	reqBody, _ := json.Marshal(map[string]any{
		"label": "partial failure test",
		"steps": []agents.ChatActionStep{
			{Action: "update_scene", SceneID: sc.ID, SceneChanges: &agents.SceneChanges{Title: "Renamed Before Fail"}},
			{Action: "update_shot", ShotID: "shot_does_not_exist", ShotChanges: &agents.ShotChanges{Prompt: "nope"}},
		},
	})
	rw := call(t, s, "POST", "/chat/apply-plan", string(reqBody))
	if rw.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on partial batch failure, got %d: %s", rw.Code, rw.Body.String())
	}
	var resp struct {
		Error           string `json:"error"`
		AppliedCount    int    `json:"applied_count"`
		BatchRevisionID string `json:"batch_revision_id"`
	}
	if err := json.Unmarshal(rw.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.AppliedCount != 1 || resp.BatchRevisionID == "" {
		t.Fatalf("expected applied_count=1 and non-empty batch_revision_id, got %+v", resp)
	}
	// Verify step 0 applied, then undo with batch_revision_id.
	mid, _ := s.database.GetScene(sc.ID)
	if mid.Title != "Renamed Before Fail" {
		t.Fatalf("expected step 0 scene rename before undo, got %q", mid.Title)
	}
	uw := call(t, s, "POST", "/revisions/undo-batch", fmt.Sprintf(`{"revision_id":%q}`, resp.BatchRevisionID))
	if uw.Code != http.StatusOK {
		t.Fatalf("POST /revisions/undo-batch = %d: %s", uw.Code, uw.Body.String())
	}
	reverted, _ := s.database.GetScene(sc.ID)
	if reverted.Title != "Original Title" {
		t.Fatalf("expected reverted scene title, got %q", reverted.Title)
	}
}

func TestDeleteAssetAndProjectGarbageCollectUnreferencedFilesOnly(t *testing.T) {
	s := routerServer(t, nil)
	projA, _ := s.database.GetActiveProjectID()
	projB, err := s.database.CreateProject("Shared Holder", "")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.cfg.StorageRoot, "gc")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	soloAssetFile := filepath.Join(dir, "solo.png")
	sharedFile := filepath.Join(dir, "shared.png")
	projAssetFile := filepath.Join(dir, "proj_asset.png")
	projOutFile := filepath.Join(dir, "proj_out.mp4")
	for _, p := range []string{soloAssetFile, sharedFile, projAssetFile, projOutFile} {
		if err := os.WriteFile(p, []byte("bytes"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	aSolo := &models.Asset{ProjectID: &projA, Type: "prop", Name: "Solo", FilePath: "storage/gc/solo.png"}
	aSharedA := &models.Asset{ProjectID: &projA, Type: "prop", Name: "Shared A", FilePath: "storage/gc/shared.png"}
	aSharedB := &models.Asset{ProjectID: &projB.ID, Type: "prop", Name: "Shared B", FilePath: "storage/gc/shared.png"}
	aProjA := &models.Asset{ProjectID: &projA, Type: "prop", Name: "Proj A", FilePath: "storage/gc/proj_asset.png"}
	for _, a := range []*models.Asset{aSolo, aSharedA, aSharedB, aProjA} {
		if err := s.database.CreateUploadedAsset(a); err != nil {
			t.Fatal(err)
		}
	}
	jobA := &models.RenderJob{ProjectID: &projA, Provider: "fal", Model: "seedance-2.0", Status: models.StatusSucceeded}
	if err := s.database.CreateRenderJob(jobA); err != nil {
		t.Fatal(err)
	}
	if err := s.database.CreateRenderOutput(&models.RenderOutput{RenderJobID: jobA.ID, VideoPath: "storage/gc/proj_out.mp4"}); err != nil {
		t.Fatal(err)
	}

	// Deleting aSolo removes its disk file; deleting aSharedA keeps shared.png while projB uses it.
	if w := call(t, s, "DELETE", "/assets/"+aSolo.ID, ""); w.Code != http.StatusOK {
		t.Fatalf("DELETE solo asset = %d: %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(soloAssetFile); !os.IsNotExist(err) {
		t.Fatalf("expected solo.png deleted on disk, stat err=%v", err)
	}
	if w := call(t, s, "DELETE", "/assets/"+aSharedA.ID, ""); w.Code != http.StatusOK {
		t.Fatalf("DELETE shared A asset = %d: %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(sharedFile); err != nil {
		t.Fatalf("expected shared.png preserved on disk while used by projB: %v", err)
	}

	// Deleting projA removes its unreferenced asset and render output files, while shared.png remains.
	reqDelProj := httptest.NewRequest("DELETE", "/projects/"+projA, bytes.NewReader(nil))
	wDelProj := httptest.NewRecorder()
	s.Router().ServeHTTP(wDelProj, reqDelProj)
	if wDelProj.Code != http.StatusOK {
		t.Fatalf("DELETE /projects/%s = %d: %s", projA, wDelProj.Code, wDelProj.Body.String())
	}
	if _, err := os.Stat(projAssetFile); !os.IsNotExist(err) {
		t.Fatalf("expected proj_asset.png deleted after project delete, stat err=%v", err)
	}
	if _, err := os.Stat(projOutFile); !os.IsNotExist(err) {
		t.Fatalf("expected proj_out.mp4 deleted after project delete, stat err=%v", err)
	}
	if _, err := os.Stat(sharedFile); err != nil {
		t.Fatalf("expected shared.png still preserved after projA delete: %v", err)
	}
}
