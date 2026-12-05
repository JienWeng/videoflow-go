package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"

	"videoflow-go/internal/models"
)

func TestInsertScenesShiftsOrderCreatesCastAndGeneratesShots(t *testing.T) {
	s := routerServer(t, nil)
	project, err := s.database.GetActiveProjectID()
	if err != nil {
		t.Fatal(err)
	}
	wukong := &models.Character{
		ProjectID:             &project,
		Name:                  "Sun Wukong",
		Appearance:            "Golden monkey king in red armor",
		VisualRulesJSON:       []byte("[]"),
		VoiceRulesJSON:        []byte(`["bright heroic tenor"]`),
		ReferenceAssetIDsJSON: []byte("[]"),
	}
	if err := s.database.CreateCharacter(wukong); err != nil {
		t.Fatal(err)
	}
	script := &models.Script{ProjectID: &project, Title: "Havoc in Heaven", Summary: "Rebellion", DraftJSON: []byte("{}")}
	if err := s.database.CreateScript(script); err != nil {
		t.Fatal(err)
	}
	origIDs := make([]string, 5)
	for i := range origIDs {
		sc := &models.Scene{
			ProjectID:        &project,
			ScriptID:         &script.ID,
			SceneOrder:       i + 1,
			Title:            fmt.Sprintf("Scene %d", i+1),
			Summary:          fmt.Sprintf("Beat %d", i+1),
			Duration:         10,
			AspectRatio:      "16:9",
			CharacterIDsJSON: voiceJSON([]string{wukong.ID}),
			SceneJSON:        []byte(`{"generation_brief":{"aspect_ratio":"16:9","language":"Mandarin","conversation_mode":"dialogue","style":"cinematic"}}`),
		}
		if err := s.database.CreateScene(sc); err != nil {
			t.Fatal(err)
		}
		origIDs[i] = sc.ID
	}

	var scriptPrompt string
	s.agents.SetStructuredRunner(func(_ context.Context, name, _sys, prompt string, target any) error {
		switch name {
		case "script_agent":
			scriptPrompt = prompt
			raw := fmt.Sprintf(`{
				"title": "Havoc in Heaven",
				"summary": "Expanded arc",
				"characters": [
					{"key":"erlang","name":"Erlang Shen","description":"Celestial general","appearance":"Three-eyed warrior in silver armor","personality":"stern","voice_rules":["deep baritone"]},
					{"key":"unused","name":"Unused Guard","description":"Extra","appearance":"Armored guard","personality":"quiet"}
				],
				"scenes": [
					{"title":"杀出重围","summary":"Wukong fights through the siege","duration":10,"aspect_ratio":"16:9","character_ids":[%q],"spoken_lines":[{"id":"l_a1","character_id":%q,"language":"Mandarin","text":"跟我冲！","visible":true}]},
					{"title":"南天门大战","summary":"Wukong duels Erlang Shen at the gate","duration":10,"aspect_ratio":"16:9","character_ids":[%q,"new:erlang"],"spoken_lines":[{"id":"l_b1","character_id":"new:erlang","language":"Mandarin","text":"休走！","visible":true}]}
				]
			}`, wukong.ID, wukong.ID, wukong.ID)
			return json.Unmarshal([]byte(raw), target)
		case "shot_agent":
			return json.Unmarshal([]byte(`{
				"shots": [
					{"shot_order":1,"duration":5,"prompt":"Wide charge","camera":"wide","movement":"dolly"},
					{"shot_order":2,"duration":5,"prompt":"Clash of weapons","camera":"medium","movement":"tracking"}
				]
			}`), target)
		default:
			t.Fatalf("unexpected agent %s", name)
			return nil
		}
	})

	body := fmt.Sprintf(`{"script_id":%q,"after_scene_id":%q,"scene_count":2,"instruction":"Add breakout and gate duel"}`, script.ID, origIDs[2])
	res := call(t, s, "POST", "/scenes/insert?background=true", body)
	if res.Code != http.StatusAccepted {
		t.Fatalf("POST /scenes/insert = %d: %s", res.Code, res.Body.String())
	}
	var started struct {
		OpID string `json:"op_id"`
	}
	_ = json.Unmarshal(res.Body.Bytes(), &started)
	op := waitOpDone(t, s, started.OpID)
	if op.Status != models.StatusSucceeded {
		t.Fatalf("op failed: %s (err=%v)", op.Status, op.Error)
	}
	if !strings.Contains(scriptPrompt, wukong.ID) || !strings.Contains(scriptPrompt, "Scene 3") {
		t.Fatalf("expected existing cast ID and scene context in prompt: %s", scriptPrompt)
	}

	scenes, err := s.database.ListScenes(project)
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(scenes, func(i, j int) bool { return scenes[i].SceneOrder < scenes[j].SceneOrder })
	if len(scenes) != 7 {
		t.Fatalf("got %d scenes, want 7", len(scenes))
	}
	wantTitles := []string{"Scene 1", "Scene 2", "Scene 3", "杀出重围", "南天门大战", "Scene 4", "Scene 5"}
	for i, sc := range scenes {
		if sc.SceneOrder != i+1 || sc.Title != wantTitles[i] {
			t.Fatalf("scene[%d] = order=%d title=%q, want order=%d title=%q", i, sc.SceneOrder, sc.Title, i+1, wantTitles[i])
		}
		if sc.ScriptID == nil || *sc.ScriptID != script.ID {
			t.Fatalf("scene[%d] lost script_id: %v", i, sc.ScriptID)
		}
	}
	for _, insertedIdx := range []int{3, 4} {
		shots, err := s.database.ListShots(scenes[insertedIdx].ID)
		if err != nil || len(shots) != 2 {
			t.Fatalf("inserted scene %q shots = %d (err=%v), want 2", scenes[insertedIdx].Title, len(shots), err)
		}
	}

	chars, err := s.database.ListCharacters(project)
	if err != nil {
		t.Fatal(err)
	}
	if len(chars) != 2 {
		t.Fatalf("expected unused draft character pruned (want 2 chars, got %d: %+v)", len(chars), chars)
	}
}

func TestInsertScenesAtStartAndEnd(t *testing.T) {
	s := routerServer(t, nil)
	project, err := s.database.GetActiveProjectID()
	if err != nil {
		t.Fatal(err)
	}
	script := &models.Script{ProjectID: &project, Title: "Short Story", DraftJSON: []byte("{}")}
	if err := s.database.CreateScript(script); err != nil {
		t.Fatal(err)
	}
	for i, title := range []string{"First", "Second"} {
		if err := s.database.CreateScene(&models.Scene{
			ProjectID:        &project,
			ScriptID:         &script.ID,
			SceneOrder:       i + 1,
			Title:            title,
			Summary:          title,
			Duration:         6,
			AspectRatio:      "16:9",
			CharacterIDsJSON: []byte("[]"),
			SceneJSON:        []byte("{}"),
		}); err != nil {
			t.Fatal(err)
		}
	}

	nextTitle := "Prologue"
	s.agents.SetStructuredRunner(func(_ context.Context, name, _sys, _prompt string, target any) error {
		if name != "script_agent" {
			t.Fatalf("unexpected agent %s", name)
		}
		return json.Unmarshal([]byte(fmt.Sprintf(`{
			"title":"Short Story",
			"scenes":[{"title":%q,"summary":"New beat","duration":6,"aspect_ratio":"16:9","character_ids":[],"spoken_lines":[]}]
		}`, nextTitle)), target)
	})

	insert := func(after string) {
		body := fmt.Sprintf(`{"script_id":%q,"after_scene_id":%q,"scene_count":1,"instruction":"Add scene","generate_shots":false}`, script.ID, after)
		res := call(t, s, "POST", "/scenes/insert?background=true", body)
		if res.Code != http.StatusAccepted {
			t.Fatalf("insert (%q) = %d: %s", after, res.Code, res.Body.String())
		}
		var started struct {
			OpID string `json:"op_id"`
		}
		_ = json.Unmarshal(res.Body.Bytes(), &started)
		op := waitOpDone(t, s, started.OpID)
		if op.Status != models.StatusSucceeded {
			t.Fatalf("insert (%q) failed: %v", after, op.Error)
		}
	}

	insert("start")
	nextTitle = "Epilogue"
	insert("")

	scenes, err := s.database.ListScenes(project)
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(scenes, func(i, j int) bool { return scenes[i].SceneOrder < scenes[j].SceneOrder })
	want := []string{"Prologue", "First", "Second", "Epilogue"}
	if len(scenes) != len(want) {
		t.Fatalf("got %d scenes, want %d", len(scenes), len(want))
	}
	for i, title := range want {
		if scenes[i].SceneOrder != i+1 || scenes[i].Title != title {
			t.Fatalf("scene[%d] = (%d, %q), want (%d, %q)", i, scenes[i].SceneOrder, scenes[i].Title, i+1, title)
		}
	}
}

func TestChatInsertScenesAndEmptyGenerateScenesFallback(t *testing.T) {
	s := routerServer(t, nil)
	project, err := s.database.GetActiveProjectID()
	if err != nil {
		t.Fatal(err)
	}
	script := &models.Script{ProjectID: &project, Title: "Episode 1", DraftJSON: []byte("{}")}
	if err := s.database.CreateScript(script); err != nil {
		t.Fatal(err)
	}
	var sceneIDs []string
	for i, title := range []string{"Opening", "Heavenly Siege", "Finale"} {
		sc := &models.Scene{
			ProjectID:        &project,
			ScriptID:         &script.ID,
			SceneOrder:       i + 1,
			Title:            title,
			Summary:          title,
			Duration:         8,
			AspectRatio:      "16:9",
			CharacterIDsJSON: []byte("[]"),
			SceneJSON:        []byte("{}"),
		}
		if err := s.database.CreateScene(sc); err != nil {
			t.Fatal(err)
		}
		sceneIDs = append(sceneIDs, sc.ID)
	}

	var agentAnswer string
	s.agents.SetStructuredRunner(func(_ context.Context, name, _sys, _prompt string, target any) error {
		if name != "intent_agent" {
			t.Fatalf("unexpected agent %s", name)
		}
		return json.Unmarshal([]byte(agentAnswer), target)
	})

	postChat := func(msg string) map[string]any {
		res := call(t, s, "POST", "/chat", fmt.Sprintf(`{"message":%q}`, msg))
		if res.Code != http.StatusOK {
			t.Fatalf("POST /chat = %d: %s", res.Code, res.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out["intent"].(map[string]any)
	}

	// Explicit insert_scenes resolves target scene title to its ID and episode script_id.
	agentAnswer = `{"action":"insert_scenes","after_scene_id":"Heavenly Siege","scene_count":2,"instruction":"Wukong duels Erlang Shen","reply":"Adding two duel scenes."}`
	intent := postChat("add two duel scenes after Heavenly Siege")
	if intent["action"] != "insert_scenes" || intent["after_scene_id"] != sceneIDs[1] || intent["script_id"] != script.ID || intent["scene_count"] != float64(2) {
		t.Fatalf("unexpected insert_scenes intent: %v", intent)
	}
	if _, hasSceneID := intent["scene_id"]; hasSceneID {
		t.Fatalf("insert_scenes should not keep ambiguous scene_id: %v", intent)
	}

	// Empty-target generate_scenes with scene_count/instruction coerces safely into insert_scenes.
	agentAnswer = `{"action":"generate_scenes","scene_id":"","scene_count":2,"instruction":"Wukong breaks the siege","reply":"Adding two scenes."}`
	coerced := postChat("just add the scenes then")
	if coerced["action"] != "insert_scenes" || coerced["script_id"] != script.ID || coerced["scene_count"] != float64(2) {
		t.Fatalf("expected coercion to insert_scenes, got: %v", coerced)
	}

	// Explicit scene_id on generate_scenes keeps expand-scene behavior intact.
	agentAnswer = fmt.Sprintf(`{"action":"generate_scenes","scene_id":%q,"reply":"Expanding Opening shots."}`, sceneIDs[0])
	expand := postChat("expand shots for Opening")
	if expand["action"] != "generate_scenes" || expand["scene_id"] != sceneIDs[0] {
		t.Fatalf("explicit generate_scenes altered unexpectedly: %v", expand)
	}
}
