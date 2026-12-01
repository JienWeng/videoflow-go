package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"videoflow-go/internal/models"
)

func TestSlimDirectorTurnsRenderJobsOutputsSelectAndProjectShots(t *testing.T) {
	s := routerServer(t, nil)

	projectID, err := s.database.GetActiveProjectID()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Slim /director/sessions/{id}/turns strips huge internal prompts by default,
	//    while keeping user_message and supporting ?full=1.
	sess, err := s.database.CreateDirectorSession(projectID, "codex", "Perf")
	if err != nil {
		t.Fatal(err)
	}
	hugePrompt := strings.Repeat("system context block ", 400)
	reqJSON, _ := json.Marshal(map[string]any{
		"user_message": "make a cartoon",
		"prompt":       hugePrompt,
		"attachments":  []string{"a1"},
	})
	turn, err := s.database.BeginDirectorTurn(sess.ID, projectID, "req-1", "chat", reqJSON)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.database.FinishDirectorTurn(turn.ID, models.StatusSucceeded, json.RawMessage(`{"reply":"Sure!"}`), "")

	slimRec := call(t, s, "GET", "/director/sessions/"+sess.ID+"/turns", "")
	if slimRec.Code != http.StatusOK {
		t.Fatalf("slim turns %d: %s", slimRec.Code, slimRec.Body.String())
	}
	if strings.Contains(slimRec.Body.String(), "system context block") {
		t.Fatalf("expected huge prompt to be stripped from slim /turns response")
	}
	if !strings.Contains(slimRec.Body.String(), `"user_message":"make a cartoon"`) {
		t.Fatalf("expected user_message preserved, got %s", slimRec.Body.String())
	}
	fullRec := call(t, s, "GET", "/director/sessions/"+sess.ID+"/turns?full=1", "")
	if fullRec.Code != http.StatusOK || !strings.Contains(fullRec.Body.String(), "system context block") {
		t.Fatalf("expected ?full=1 to retain full request_json")
	}

	// 2. Scenes + batch GET /shots
	scene1 := &models.Scene{ProjectID: &projectID, Title: "S1", Summary: "S1", Duration: 5, AspectRatio: "9:16"}
	scene2 := &models.Scene{ProjectID: &projectID, Title: "S2", Summary: "S2", Duration: 5, AspectRatio: "9:16"}
	if err := s.database.CreateScene(scene1); err != nil {
		t.Fatal(err)
	}
	if err := s.database.CreateScene(scene2); err != nil {
		t.Fatal(err)
	}
	_ = s.database.CreateShot(&models.Shot{SceneID: scene1.ID, ShotOrder: 0, Duration: 3, Prompt: "First"})
	_ = s.database.CreateShot(&models.Shot{SceneID: scene2.ID, ShotOrder: 0, Duration: 4, Prompt: "Second"})

	shotsRec := call(t, s, "GET", "/shots", "")
	if shotsRec.Code != http.StatusOK {
		t.Fatalf("GET /shots %d: %s", shotsRec.Code, shotsRec.Body.String())
	}
	var allShots []models.Shot
	if err := json.Unmarshal(shotsRec.Body.Bytes(), &allShots); err != nil || len(allShots) != 2 {
		t.Fatalf("expected 2 project shots, got %d (%v)", len(allShots), err)
	}

	// 3. Render jobs ?include=outputs&summary=1 & single chosen take
	reqPayload, _ := json.Marshal(map[string]any{
		"prompt":         strings.Repeat("long scene prompt ", 200),
		"audio_mode":     "native",
		"generate_audio": true,
		"render_unit":    map[string]any{"index": 0, "count": 1},
	})
	j1 := &models.RenderJob{ProjectID: &projectID, SceneID: &scene1.ID, Provider: "gemini", Model: "m", Status: models.StatusSucceeded, RequestJSON: reqPayload}
	j2 := &models.RenderJob{ProjectID: &projectID, SceneID: &scene1.ID, Provider: "gemini", Model: "m", Status: models.StatusSucceeded, RequestJSON: reqPayload}
	if err := s.database.CreateRenderJobs([]*models.RenderJob{j1, j2}); err != nil {
		t.Fatal(err)
	}
	o1 := &models.RenderOutput{RenderJobID: j1.ID, VideoPath: "storage/outputs/t1.mp4", Selected: true}
	o2 := &models.RenderOutput{RenderJobID: j2.ID, VideoPath: "storage/outputs/t2.mp4", Selected: true}
	if err := s.database.CreateRenderOutputAndSelect(o1); err != nil {
		t.Fatal(err)
	}
	if err := s.database.CreateRenderOutputAndSelect(o2); err != nil {
		t.Fatal(err)
	}
	gotO1, _ := s.database.GetRenderOutput(o1.ID)
	gotO2, _ := s.database.GetRenderOutput(o2.ID)
	if gotO1.Selected || !gotO2.Selected {
		t.Fatalf("expected only newest take o2 selected, got o1=%v o2=%v", gotO1.Selected, gotO2.Selected)
	}

	// Switch chosen take back to o1 via POST /outputs/{id}/select
	selRec := httptest.NewRecorder()
	s.Router().ServeHTTP(selRec, httptest.NewRequest(http.MethodPost, "/outputs/"+o1.ID+"/select", nil))
	if selRec.Code != http.StatusOK {
		t.Fatalf("select output %d: %s", selRec.Code, selRec.Body.String())
	}
	gotO1, _ = s.database.GetRenderOutput(o1.ID)
	gotO2, _ = s.database.GetRenderOutput(o2.ID)
	if !gotO1.Selected || gotO2.Selected {
		t.Fatalf("expected o1 selected after switch, got o1=%v o2=%v", gotO1.Selected, gotO2.Selected)
	}

	jobsRec := call(t, s, "GET", "/render-jobs?include=outputs&summary=1", "")
	if jobsRec.Code != http.StatusOK {
		t.Fatalf("GET /render-jobs?include=outputs&summary=1 %d: %s", jobsRec.Code, jobsRec.Body.String())
	}
	if strings.Contains(jobsRec.Body.String(), "long scene prompt") {
		t.Fatalf("expected summary=1 to omit long prompt")
	}
	var jobsOut []struct {
		ID      string                `json:"id"`
		Outputs []models.RenderOutput `json:"outputs"`
	}
	if err := json.Unmarshal(jobsRec.Body.Bytes(), &jobsOut); err != nil || len(jobsOut) != 2 {
		t.Fatalf("unexpected jobsOut: %v %+v", err, jobsOut)
	}
	if len(jobsOut[0].Outputs) != 1 || len(jobsOut[1].Outputs) != 1 {
		t.Fatalf("expected embedded outputs on both jobs, got %+v", jobsOut)
	}
}
