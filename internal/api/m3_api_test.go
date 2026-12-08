package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"videoflow-go/internal/models"
)

func TestRequestReplayNarrowsPaidRequestsAndAllowsCRUD(t *testing.T) {
	s := routerServer(t, fakeChatModel(`{}`))
	// Occupy all 3 paidRequests slots intentionally.
	for range 3 {
		s.paidRequests <- struct{}{}
	}
	defer func() {
		for range 3 {
			<-s.paidRequests
		}
	}()

	// Paid POST should return 429 while all 3 paid slots are full.
	rPaid := call(t, s, "POST", "/chat", `{"message":"hi"}`)
	if rPaid.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on /chat when paidRequests full, got %d", rPaid.Code)
	}

	// Non-paid CRUD POSTs (creating scene, shot, selecting output) must NOT be blocked!
	rScene := call(t, s, "POST", "/scenes", `{"title":"CRUD Scene","summary":"ok","duration":5,"aspect_ratio":"16:9"}`)
	if rScene.Code != http.StatusCreated {
		t.Fatalf("expected CRUD POST /scenes allowed while paidRequests full, got %d: %s", rScene.Code, rScene.Body.String())
	}
	var sc models.Scene
	_ = json.Unmarshal(rScene.Body.Bytes(), &sc)
	rShot := call(t, s, "POST", "/scenes/"+sc.ID+"/shots", `{"prompt":"Shot 1","duration":5}`)
	if rShot.Code != http.StatusCreated {
		t.Fatalf("expected CRUD POST /scenes/{id}/shots allowed while paidRequests full, got %d: %s", rShot.Code, rShot.Body.String())
	}
}

func TestSyncCostsCanceledWithProviderIDAndClearedUnconfirmed(t *testing.T) {
	s := routerServer(t, fakeChatModel(`{}`))
	project, _ := s.database.GetActiveProjectID()

	// 1) Canceled WITH ProviderJobID -> unconfirmed entry created.
	pid := "upstream-1"
	jWith := &models.RenderJob{ProjectID: &project, Provider: "fal", Model: "bytedance/seedance-2.0/fast/image-to-video", Status: models.StatusCanceled, ProviderJobID: &pid, RequestJSON: []byte(`{"duration":5,"resolution":"720p"}`)}
	// 2) Canceled WITHOUT ProviderJobID -> ignored (no spend).
	jWithout := &models.RenderJob{ProjectID: &project, Provider: "fal", Model: "bytedance/seedance-2.0/fast/image-to-video", Status: models.StatusCanceled, RequestJSON: []byte(`{"duration":5,"resolution":"720p"}`)}
	// 3) ReconciliationRequired -> unconfirmed entry created, then cleared when succeeded.
	pidRec := "upstream-2"
	jRec := &models.RenderJob{ProjectID: &project, Provider: "fal", Model: "bytedance/seedance-2.0/fast/image-to-video", Status: models.StatusReconciliationRequired, ProviderJobID: &pidRec, RequestJSON: []byte(`{"duration":5,"resolution":"720p"}`)}
	for _, j := range []*models.RenderJob{jWith, jWithout, jRec} {
		if err := s.database.CreateRenderJob(j); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.database.SyncCosts(project); err != nil {
		t.Fatal(err)
	}
	entries, _ := s.database.ListCosts(project)
	refs := map[string]bool{}
	for _, e := range entries {
		refs[e.Ref] = true
	}
	if !refs["job-unconfirmed:"+jWith.ID] || refs["job-unconfirmed:"+jWithout.ID] || !refs["job-unconfirmed:"+jRec.ID] {
		t.Fatalf("unexpected initial cost refs: %+v", refs)
	}

	// Now jRec completes cleanly: stale job-unconfirmed must be deleted and replaced by job:<id>.
	jRec.Status = models.StatusSucceeded
	if err := s.database.UpdateRenderJob(jRec); err != nil {
		t.Fatal(err)
	}
	if err := s.database.SyncCosts(project); err != nil {
		t.Fatal(err)
	}
	entries, _ = s.database.ListCosts(project)
	refs = map[string]bool{}
	for _, e := range entries {
		refs[e.Ref] = true
	}
	if refs["job-unconfirmed:"+jRec.ID] || !refs["job:"+jRec.ID] {
		t.Fatalf("expected stale unconfirmed cleaned on success and job:<id> recorded, got %+v", refs)
	}
}

func TestAutopilotCountSceneVideosWaitsForSiblingsAndIncludesUpstreamDetail(t *testing.T) {
	s := routerServer(t, fakeChatModel(`{}`))
	project, _ := s.database.GetActiveProjectID()
	sc1 := &models.Scene{ProjectID: &project, SceneOrder: 1, Title: "Opening", Duration: 5, AspectRatio: "16:9", CharacterIDsJSON: []byte("[]"), SceneJSON: []byte("{}")}
	sc2 := &models.Scene{ProjectID: &project, SceneOrder: 2, Title: "Ending", Duration: 5, AspectRatio: "16:9", CharacterIDsJSON: []byte("[]"), SceneJSON: []byte("{}")}
	_ = s.database.CreateScene(sc1)
	_ = s.database.CreateScene(sc2)

	failMsg := "provider rejected prompt: safety policy violation"
	j1 := &models.RenderJob{ProjectID: &project, SceneID: &sc1.ID, Provider: "fal", Model: "m", Status: models.StatusFailed, Error: &failMsg}
	j2 := &models.RenderJob{ProjectID: &project, SceneID: &sc2.ID, Provider: "fal", Model: "m", Status: models.StatusRunning}
	_ = s.database.CreateRenderJob(j1)
	_ = s.database.CreateRenderJob(j2)

	runner := &autopilotRunner{s: s, project: project, scenes: []models.Scene{*sc1, *sc2}}
	waiting := map[string][]string{sc1.ID: {j1.ID}, sc2.ID: {j2.ID}}

	// Poll 1: sibling j2 is still running -> must NOT abort prematurely!
	pending, done, _, err := runner.countSceneVideos(context.Background(), waiting)
	if err != nil || pending != 1 || done != 0 {
		t.Fatalf("expected waiting for sibling scene (pending=1, err=nil), got pending=%d done=%d err=%v", pending, done, err)
	}

	// Sibling j2 completes -> Poll 2 surfaces Opening failure with upstream detail.
	j2.Status = models.StatusSucceeded
	_ = s.database.UpdateRenderJob(j2)
	pending, done, _, err = runner.countSceneVideos(context.Background(), waiting)
	if err == nil || pending != 0 || done != 1 || !strings.Contains(err.Error(), "safety policy violation") {
		t.Fatalf("expected failure with upstream detail after sibling completed, got pending=%d done=%d err=%v", pending, done, err)
	}
}

func TestSettingsAppCustomProviderFallbackAndAllowCustomFlag(t *testing.T) {
	t.Setenv("VIDEOFLOW_ALLOW_CUSTOM_ENDPOINTS", "true")
	t.Setenv("VIDEOFLOW_ALLOWED_PRIVATE_HOSTS", "10.0.0.5")

	s := routerServer(t, fakeChatModel(`{}`))
	rGet := call(t, s, "GET", "/settings/app", "")
	var app map[string]any
	_ = json.Unmarshal(rGet.Body.Bytes(), &app)
	if app["allow_custom_endpoints"] != true {
		t.Fatalf("expected allow_custom_endpoints=true, got %v", app["allow_custom_endpoints"])
	}

	rPutProv := call(t, s, "PUT", "/settings/providers/custom", `{"api_key":"ck","base_url":"http://10.0.0.5:9000/v1"}`)
	if rPutProv.Code != http.StatusOK {
		t.Fatalf("PUT custom provider = %d: %s", rPutProv.Code, rPutProv.Body.String())
	}

	rPutApp := call(t, s, "PUT", "/settings/app", `{"default_video_provider":"custom","video_model":"my-custom-sora-2","video_fallback_providers":["fal","byteplus"]}`)
	if rPutApp.Code != http.StatusOK {
		t.Fatalf("PUT app custom provider + fallbacks = %d: %s", rPutApp.Code, rPutApp.Body.String())
	}
	var updated map[string]any
	_ = json.Unmarshal(rPutApp.Body.Bytes(), &updated)
	if updated["default_video_provider"] != "custom" || updated["video_model"] != "my-custom-sora-2" {
		t.Fatalf("unexpected custom provider selection: %v", updated)
	}
}
