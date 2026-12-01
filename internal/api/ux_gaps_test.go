package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"videoflow-go/internal/costs"
	"videoflow-go/internal/db"
	"videoflow-go/internal/models"
	"videoflow-go/internal/providers"
)

func TestRecoverableProductionPlanReturns200WithBlockedReason(t *testing.T) {
	s := routerServer(t, nil)
	project, err := s.database.GetActiveProjectID()
	if err != nil {
		t.Fatal(err)
	}
	scene := &models.Scene{
		ProjectID:        &project,
		SceneOrder:       1,
		Title:            "Opening",
		Duration:         8,
		AspectRatio:      "16:9",
		CharacterIDsJSON: []byte("[]"),
		SceneJSON:        []byte("{}"),
	}
	if err := s.database.CreateScene(scene); err != nil {
		t.Fatal(err)
	}

	// Missing video provider key: GET must return editable 200 plan with blocked_reason.
	_ = s.database.SetProviderSecret("openrouter", "", nil)
	s.cfg.OpenRouterAPIKey = ""
	if err := s.database.SetAppSettings(map[string]any{
		"default_video_provider": "openrouter",
		"video_model":            "bytedance/seedance-2.0",
	}); err != nil {
		t.Fatal(err)
	}
	res := call(t, s, "GET", "/scenes/"+scene.ID+"/production", "")
	if res.Code != http.StatusOK {
		t.Fatalf("missing key GET /production = %d: %s", res.Code, res.Body.String())
	}
	var plan productionPlan
	if err := json.Unmarshal(res.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Blocked == "" || plan.BlockedReason != "missing_provider_key" || len(plan.Units) != 0 {
		t.Fatalf("unexpected missing-key plan: %+v", plan)
	}

	// Valid video provider key, but scene has no shots yet: returns 200 with blocked_reason=no_shots.
	if err := s.database.SetProviderSecret("fal", "k-fal", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.database.SetAppSettings(map[string]any{
		"default_video_provider": "fal",
		"video_model":            providers.FalVideoModel,
	}); err != nil {
		t.Fatal(err)
	}
	res = call(t, s, "GET", "/scenes/"+scene.ID+"/production", "")
	if res.Code != http.StatusOK {
		t.Fatalf("no shots GET /production = %d: %s", res.Code, res.Body.String())
	}
	plan = productionPlan{}
	if err := json.Unmarshal(res.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Blocked == "" || plan.BlockedReason != "no_shots" || len(plan.Units) != 0 {
		t.Fatalf("unexpected no-shots plan: %+v", plan)
	}
}

func TestProviderTestClearsKeyCheckAndReportsOpenRouterKeyScope(t *testing.T) {
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/key" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":{"label":"ok"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[]}`))
	})

	// Non-VideoHost provider with a remembered rejected key lock is cleared on /test.
	if err := s.database.SetProviderSecret("fal", "k-fal", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.routes().SaveKeyCheck("fal", "k-fal", providers.RejectedKey("fal.ai")); err != nil {
		t.Fatal(err)
	}
	res := call(t, s, "POST", "/settings/providers/fal/test", "")
	if res.Code != http.StatusOK {
		t.Fatalf("fal test = %d: %s", res.Code, res.Body.String())
	}
	var falOut map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &falOut); err != nil {
		t.Fatal(err)
	}
	if falOut["ok"] != true || falOut["checked"] != "key" {
		t.Fatalf("unexpected fal test body: %v", falOut)
	}
	if s.keyCheckView("fal") != nil {
		t.Fatalf("expected fal key check to be cleared, still got %+v", s.keyCheckView("fal"))
	}

	// OpenRouter /test hits /key and reports checked=key.
	res = call(t, s, "POST", "/settings/providers/openrouter/test", "")
	if res.Code != http.StatusOK {
		t.Fatalf("openrouter test = %d: %s", res.Code, res.Body.String())
	}
	var orOut map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &orOut); err != nil {
		t.Fatal(err)
	}
	if orOut["ok"] != true || orOut["checked"] != "key" {
		t.Fatalf("unexpected openrouter test body: %v", orOut)
	}
}

func TestHealthMissingKeysOmitsOpenRouterWhenUnused(t *testing.T) {
	s := routerServer(t, nil)
	s.cfg.OpenRouterAPIKey = ""
	if err := s.database.SetProviderSecret("openrouter", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.database.SetProviderSecret("fal", "k-fal", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.database.SetAppSettings(map[string]any{
		"default_image_provider": "fal",
		"default_video_provider": "fal",
	}); err != nil {
		t.Fatal(err)
	}

	res := call(t, s, "GET", "/health", "")
	if res.Code != http.StatusOK {
		t.Fatalf("GET /health = %d: %s", res.Code, res.Body.String())
	}
	var body struct {
		MissingKeys []string `json:"missing_keys"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(body.MissingKeys, "OPENROUTER_API_KEY") {
		t.Fatalf("OPENROUTER_API_KEY should not be reported when unused: %v", body.MissingKeys)
	}
}

func TestGenerationPrerequisitesCollectsSessionAndMediaBlockers(t *testing.T) {
	s := routerServer(t, nil)
	project, err := s.database.GetActiveProjectID()
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := s.database.ListDirectorSessions(project)
	if err != nil || len(sessions) == 0 {
		t.Fatalf("list sessions: %v %+v", err, sessions)
	}
	ctx := plannerContext(t, s)
	if _, err := s.database.BeginDirectorTurn(sessions[0].ID, project, "req-busy-1", "chat", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.database.SetProviderSecret("fal", "k-fal", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.database.SetAppSettings(map[string]any{
		"default_image_provider": "fal",
		"default_video_provider": "fal",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.routes().SaveKeyCheck("fal", "k-fal", providers.OutOfCredit("fal.ai")); err != nil {
		t.Fatal(err)
	}

	missing := s.generationPrerequisites(ctx, generationBrief{AspectRatio: "16:9"})
	byRoute := map[string]map[string]any{}
	for _, item := range missing {
		route, _ := item["route"].(string)
		byRoute[route] = item
	}
	if len(byRoute) < 3 {
		t.Fatalf("expected local_text, image, and video blockers without early return, got: %+v", missing)
	}
	local := byRoute["local_text"]
	if local["action"] != "cancel_session" || local["session_id"] != sessions[0].ID {
		t.Fatalf("unexpected local_text blocker: %+v", local)
	}
	video := byRoute["video"]
	if video["provider"] != "fal" || video["state"] != string(providers.KeyNoCredit) {
		t.Fatalf("unexpected video blocker: %+v", video)
	}
}

func TestStagesVoicesOptionalityAndClipsProviderBlock(t *testing.T) {
	chars := []stageCharacter{{ID: "c1", Name: "Pip", HasPicture: true, HasVoice: false}}
	scenes := []stageScene{{ID: "s1", Title: "Intro", Progress: progressAt("ready_to_render", "none"), VideoSeconds: 5}}

	together := computeStages(stageInputs{Characters: chars, Scenes: scenes, SoundMode: soundTogether})
	if v := stageByID(t, together, stageVoices); !v.Optional {
		t.Fatalf("expected voices stage optional in together mode, got: %+v", v)
	}

	voiceFirst := computeStages(stageInputs{Characters: chars, Scenes: scenes, SoundMode: soundVoiceFirst})
	if v := stageByID(t, voiceFirst, stageVoices); v.Optional {
		t.Fatalf("expected voices stage required in voice_first mode, got: %+v", v)
	}

	blocked := computeStages(stageInputs{
		Characters:           chars,
		Scenes:               scenes,
		VideoProviderProblem: "fal.ai has no balance",
	})
	clips := stageByID(t, blocked, stageClips)
	if clips.Status != statusBlocked || clips.Next == nil || clips.Next.Action != "open_settings" {
		t.Fatalf("expected clips blocked with open_settings, got: %+v", clips)
	}
}

func TestDeleteProject409IncludesBusySummary(t *testing.T) {
	s := routerServer(t, nil)
	project, err := s.database.GetActiveProjectID()
	if err != nil {
		t.Fatal(err)
	}
	job := &models.RenderJob{
		ProjectID:   &project,
		Provider:    "fal",
		Model:       "seedance-2.0",
		Status:      models.StatusRunning,
		RequestJSON: []byte(`{"prompt":"Opening"}`),
	}
	if err := s.database.CreateRenderJob(job); err != nil {
		t.Fatal(err)
	}
	op := &models.Op{Kind: "storyboard", Status: models.StatusRunning, ProjectID: &project}
	if err := s.database.CreateOp(op); err != nil {
		t.Fatal(err)
	}

	res := call(t, s, "DELETE", "/projects/"+project, "")
	if res.Code != http.StatusConflict {
		t.Fatalf("DELETE busy project = %d: %s", res.Code, res.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	errText, _ := body["error"].(string)
	if body["code"] != "project_busy" || !strings.Contains(errText, "1 background operation(s)") || !strings.Contains(errText, "1 render job(s)") {
		t.Fatalf("unexpected 409 payload: %v", body)
	}
}

func TestCostsReconcilesFalBilledAcrossAllProjects(t *testing.T) {
	s := routerServer(t, nil)
	usageCalled := false
	falSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models/usage":
			usageCalled = true
			_, _ = w.Write([]byte(`{"time_series":[{"results":[{"cost_total":3.5}]}],"has_more":false}`))
		case "/models/pricing":
			_, _ = w.Write([]byte(`{"prices":[]}`))
		default:
			t.Errorf("unexpected fal platform path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	prevURL := falPlatformURL
	falPlatformURL = falSrv.URL
	t.Cleanup(func() {
		falPlatformURL = prevURL
		falSrv.Close()
	})

	p1, err := s.database.GetActiveProjectID()
	if err != nil {
		t.Fatal(err)
	}
	p2, err := s.database.CreateProject("Empty Active", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.database.ActivateProject(p2.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.database.SetProviderSecret("fal", "k-fal", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.database.RecordCost(db.CostEntry{
		Ref:       "fal:cross-project-1",
		ProjectID: p1,
		Category:  "video",
		Provider:  "fal",
		Model:     "seedance-2.0",
		Label:     "Scene clip",
		Quantity:  5,
		Unit:      "seconds",
		Amount:    1.25,
		Basis:     costs.Metered,
		CreatedAt: time.Now().UTC().Add(-2 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	res := call(t, s, "GET", "/costs?reconcile=1", "")
	if res.Code != http.StatusOK {
		t.Fatalf("GET /costs?reconcile=1 = %d: %s", res.Code, res.Body.String())
	}
	var out struct {
		FalBilled *struct {
			Amount *float64 `json:"amount"`
		} `json:"fal_billed"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !usageCalled || out.FalBilled == nil || out.FalBilled.Amount == nil || *out.FalBilled.Amount != 3.5 {
		t.Fatalf("expected fal_billed.amount=3.5 across all_items (usageCalled=%v), got: %s", usageCalled, res.Body.String())
	}
}
