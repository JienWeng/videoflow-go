package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"videoflow-go/internal/models"
)

func TestChatReturnsRunnableCanonicalActions(t *testing.T) {
	for _, tc := range []struct{ input, want string }{{"add_scene", "generate_script"}, {"create_script", "generate_script"}, {"generate_shots", "generate_shots"}, {"none", "unknown"}, {"invented_action", "unknown"}} {
		t.Run(tc.input, func(t *testing.T) {
			s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/models" {
					w.Write([]byte(`{"data":[{"id":"openai/gpt-4o-mini","architecture":{"output_modalities":["text"]}}]}`))
					return
				}
				content, _ := json.Marshal(map[string]string{"reply": "Scene idea", "action": tc.input})
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(content)}}}})
			})
			result := call(t, s, "POST", "/chat", `{"message":"Write a new scene"}`)
			if result.Code != 200 {
				t.Fatalf("%d %s", result.Code, result.Body.String())
			}
			var body struct{ Intent struct{ Action string } }
			json.Unmarshal(result.Body.Bytes(), &body)
			if body.Intent.Action != tc.want {
				t.Fatalf("dead card action %q; want %q", body.Intent.Action, tc.want)
			}
		})
	}
}

// A selection that no longer exists is dropped, not a reason to refuse the message.
func TestChatDropsAMissingSelectedNode(t *testing.T) {
	s := routerServer(t, nil)
	answer := `{"reply":"Which shot do you mean?","action":"none"}`
	_, prompt := plannerSays(s, &answer)
	result := call(t, s, "POST", "/chat", `{"message":"Change this","selected":{"kind":"shot","id":"missing"}}`)
	if result.Code != 200 || strings.Contains(*prompt, `"id":"missing"`) {
		t.Fatalf("got %d %s", result.Code, result.Body.String())
	}
}

func TestChatUsesOwnedSelectionAndPinsCompatibleAction(t *testing.T) {
	var sawContext bool
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			w.Write([]byte(`{"data":[{"id":"openai/gpt-4o-mini","architecture":{"output_modalities":["text"]}}]}`))
			return
		}
		var payload map[string]any
		json.NewDecoder(r.Body).Decode(&payload)
		raw, _ := json.Marshal(payload)
		sawContext = strings.Contains(string(raw), "name: studio-recovery") && strings.Contains(string(raw), "recent_activity") && strings.Contains(string(raw), "selected_item") && strings.Contains(string(raw), "crimson car") && strings.Contains(string(raw), "canvas") && strings.Contains(string(raw), "workflow_policy") && strings.Contains(string(raw), "Never tell the user to approve images") && strings.Contains(string(raw), "connected camera test")
		content := `{"reply":"Refine selected scene","action":"refine_scene","scene_id":"wrong-scene"}`
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
	})
	created := call(t, s, "POST", "/scenes", `{"title":"Car scene","summary":"crimson car"}`)
	var scene struct {
		ID string `json:"id"`
	}
	json.Unmarshal(created.Body.Bytes(), &scene)
	shot := call(t, s, "POST", "/scenes/"+scene.ID+"/shots", `{"shot_order":1,"duration":4,"prompt":"connected camera test"}`)
	if shot.Code != 201 {
		t.Fatalf("seed shot: %d %s", shot.Code, shot.Body.String())
	}
	payload, _ := json.Marshal(map[string]any{"message": "Make the lighting warmer", "selected": map[string]string{"kind": "scene", "id": scene.ID}})
	result := call(t, s, "POST", "/chat", string(payload))
	if result.Code != 200 {
		t.Fatalf("%d %s", result.Code, result.Body.String())
	}
	var body struct {
		Intent struct {
			SceneID string `json:"scene_id"`
		}
	}
	json.Unmarshal(result.Body.Bytes(), &body)
	if !sawContext || body.Intent.SceneID != scene.ID {
		t.Fatalf("selection not honored: context=%v response=%s", sawContext, result.Body.String())
	}
}

func TestScopedChatRefusesWrongKindAction(t *testing.T) {
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			w.Write([]byte(`{"data":[{"id":"openai/gpt-4o-mini","architecture":{"output_modalities":["text"]}}]}`))
			return
		}
		content := `{"reply":"Render another scene","action":"render_scene"}`
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
	})
	created := call(t, s, "POST", "/characters", `{"name":"Alice"}`)
	var c struct {
		ID string `json:"id"`
	}
	json.Unmarshal(created.Body.Bytes(), &c)
	payload, _ := json.Marshal(map[string]any{"message": "Make this red", "selected": map[string]string{"kind": "character", "id": c.ID}})
	result := call(t, s, "POST", "/chat", string(payload))
	if result.Code != 200 {
		t.Fatal(result.Body.String())
	}
	var body struct{ Intent struct{ Action string } }
	json.Unmarshal(result.Body.Bytes(), &body)
	if body.Intent.Action != "unknown" {
		t.Fatalf("wrong-scope runnable action: %s", result.Body.String())
	}
}

func TestOpenEditorActionIsFreeNavigationWithKnownPanel(t *testing.T) {
	if canonicalChatAction("open_editor") != "open_editor" || !selectedChatActionAllowed("output", "open_editor") || !selectedChatActionAllowed("scene", "open_editor") {
		t.Fatal("open_editor must be a supported action for any selection")
	}
}

func fakeChatModel(content string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			w.Write([]byte(`{"data":[{"id":"openai/gpt-4o-mini","architecture":{"output_modalities":["text"]}}]}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
	}
}

func TestChatUpdateCharacterKeepsOnlyRealFieldsForTheResolvedCharacter(t *testing.T) {
	s := routerServer(t, fakeChatModel(`{"reply":"Here is the new look.","action":"update_character","character_changes":{"appearance":"  Enormous fluffy all-black cat, green eyes  ","personality":"   "}}`))
	call(t, s, "POST", "/characters", `{"name":"Giant Cat","appearance":"Orange tabby"}`)
	result := call(t, s, "POST", "/chat", `{"message":"make the cat black"}`)
	var body struct {
		Intent struct {
			Action           string            `json:"action"`
			CharacterID      string            `json:"character_id"`
			CharacterChanges map[string]string `json:"character_changes"`
		}
	}
	if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &body) != nil {
		t.Fatal(result.Code, result.Body.String())
	}
	if body.Intent.Action != "update_character" || body.Intent.CharacterID == "" || body.Intent.CharacterChanges["appearance"] != "Enormous fluffy all-black cat, green eyes" || len(body.Intent.CharacterChanges) != 1 {
		t.Fatalf("%+v", body.Intent)
	}
}

func TestChatStoryQuestionFollowsTheUsersLanguage(t *testing.T) {
	for _, tc := range []struct{ lang, reply, want string }{
		{"es", "¿Qué estilo visual prefieres?", "¿Qué estilo visual prefieres?"},
		{"en", "Which style?", "Before I create the story"},
		{"", "Which style?", "Before I create the story"},
	} {
		content, _ := json.Marshal(map[string]any{"reply": tc.reply, "action": "generate_script", "user_language": tc.lang, "creation_brief": map[string]any{"idea": "Un gato que baila"}})
		s := routerServer(t, fakeChatModel(string(content)))
		result := call(t, s, "POST", "/chat", `{"message":"hazme un video de un gato que baila"}`)
		var body struct{ Intent struct{ Reply string } }
		json.Unmarshal(result.Body.Bytes(), &body)
		if !strings.HasPrefix(body.Intent.Reply, tc.want) {
			t.Fatalf("lang %q: reply %q", tc.lang, body.Intent.Reply)
		}
	}
}

// The one-off "make a clip from this photo" step was removed: a planner that still
// answers with it gets no button, and the user is pointed at making a scene.
func TestChatNoLongerOffersOneOffClipFromAPhoto(t *testing.T) {
	answer := `{"reply":"I'll make him dance.","action":"make_clip","clip_prompt":"The man from the image dances energetically","clip_duration":8}`
	asked := ""
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			sent, _ := io.ReadAll(r.Body)
			asked += string(sent)
		}
		fakeChatModel(answer)(w, r)
	})
	project, _ := s.database.GetActiveProjectID()
	if e := s.database.CreateAsset(&models.Asset{ID: "asset_photo", ProjectID: &project, Type: "other", Name: "man.jpg", FilePath: "storage/assets/asset_photo.jpg", TagsJSON: []byte("[]"), MetadataJSON: []byte("{}")}); e != nil {
		t.Fatal(e)
	}
	result := call(t, s, "POST", "/chat", `{"message":"make him dance","attachments":["asset_photo"]}`)
	var body struct {
		Intent struct {
			Action, Reply string
			Clip          any
		}
	}
	if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &body) != nil {
		t.Fatal(result.Code, result.Body.String())
	}
	if body.Intent.Action != "unknown" || body.Intent.Clip != nil || !strings.Contains(body.Intent.Reply, "scene") || strings.Contains(body.Intent.Reply, "I'll make him dance") {
		t.Fatalf("%+v", body.Intent)
	}
	if canonicalChatAction("make_clip") != "unknown" || selectedChatActionAllowed("scene", "make_clip") {
		t.Fatal("make_clip is still an action")
	}
	if asked == "" || strings.Contains(asked, "make_clip") || strings.Contains(asked, "clip_prompt") {
		t.Fatal("the planner is still offered make_clip")
	}
}

func TestTryAgainWithNoFinishedVideoBecomesMakingTheSceneVideo(t *testing.T) {
	answer := `{"reply":"I can redo it.","action":"retry_render","scene_id":"Not to Mourn"}`
	s := routerServer(t, fakeChatModel(answer))
	project, _ := s.database.GetActiveProjectID()
	for i, title := range []string{"The Quiet End", "Not to Mourn"} {
		if e := s.database.CreateScene(&models.Scene{ProjectID: &project, SceneOrder: i + 1, Title: title, Duration: 10, AspectRatio: "9:16", CharacterIDsJSON: []byte("[]"), SceneJSON: []byte("{}")}); e != nil {
			t.Fatal(e)
		}
	}
	w := call(t, s, "POST", "/chat", `{"message":"try again"}`)
	var body struct {
		Intent struct {
			Action  string
			SceneID string `json:"scene_id"`
		}
	}
	if e := json.Unmarshal(w.Body.Bytes(), &body); e != nil || w.Code != 200 {
		t.Fatalf("chat: %d %s", w.Code, w.Body.String())
	}
	scenes, _ := s.database.ListScenes(project)
	want := ""
	for _, scene := range scenes {
		if scene.Title == "Not to Mourn" {
			want = scene.ID
		}
	}
	// With no finished video there is nothing to pick in an "Output" list, so the card
	// must be the one that makes the named scene's video.
	if body.Intent.Action != "render_scene" || body.Intent.SceneID != want {
		t.Fatalf("action = %q scene = %q, want render_scene on %q", body.Intent.Action, body.Intent.SceneID, want)
	}
}

func TestChatIncludesEpisodeMetadataAndDistinguishesDuplicateSceneTitles(t *testing.T) {
	var plannerPrompt string
	answer := `{"reply":"Which episode do you mean?","action":"none","decision":{"mode":"ask","reason":"options","question":"Pick the scene to edit:","options":[{"label":"Ep 1 · We Are Friends","value":"Delete Ep 1 We Are Friends"},{"label":"Ep 2 · We Are Friends","value":"Delete Ep 2 We Are Friends"}]}}`
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			raw, _ := io.ReadAll(r.Body)
			plannerPrompt = string(raw)
		}
		fakeChatModel(answer)(w, r)
	})
	project, _ := s.database.GetActiveProjectID()
	ep1 := &models.Script{ProjectID: &project, Title: "Episode One", Summary: "First episode", DraftJSON: []byte("{}")}
	ep2 := &models.Script{ProjectID: &project, Title: "Episode Two", Summary: "Second episode", DraftJSON: []byte("{}")}
	if err := s.database.CreateScript(ep1); err != nil {
		t.Fatal(err)
	}
	if err := s.database.CreateScript(ep2); err != nil {
		t.Fatal(err)
	}
	if err := s.database.CreateScene(&models.Scene{ProjectID: &project, ScriptID: &ep1.ID, SceneOrder: 1, Title: "We Are Friends", Summary: "On the bench", Duration: 8, AspectRatio: "9:16", CharacterIDsJSON: []byte("[]"), SceneJSON: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	if err := s.database.CreateScene(&models.Scene{ProjectID: &project, ScriptID: &ep2.ID, SceneOrder: 3, Title: "We Are Friends", Summary: "Under the big tree", Duration: 8, AspectRatio: "9:16", CharacterIDsJSON: []byte("[]"), SceneJSON: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	w := call(t, s, "POST", "/chat", `{"message":"what is next?"}`)
	if w.Code != 200 {
		t.Fatalf("chat: %d %s", w.Code, w.Body.String())
	}
	var body struct {
		Options struct {
			Scenes []struct {
				ID            string `json:"id"`
				Title         string `json:"title"`
				ScriptID      string `json:"script_id"`
				EpisodeNumber int    `json:"episode_number"`
				EpisodeTitle  string `json:"episode_title"`
				SceneOrder    int    `json:"scene_order"`
			} `json:"scenes"`
		} `json:"options"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Options.Scenes) != 2 {
		t.Fatalf("expected 2 scenes, got %+v", body.Options.Scenes)
	}
	byScript := map[string]struct {
		num, order int
		title      string
	}{}
	for _, sc := range body.Options.Scenes {
		byScript[sc.ScriptID] = struct {
			num, order int
			title      string
		}{sc.EpisodeNumber, sc.SceneOrder, sc.EpisodeTitle}
	}
	if byScript[ep1.ID].num != 1 || byScript[ep1.ID].order != 1 || byScript[ep1.ID].title != "Episode One" {
		t.Fatalf("ep1 metadata wrong: %+v", byScript[ep1.ID])
	}
	if byScript[ep2.ID].num != 2 || byScript[ep2.ID].order != 3 || byScript[ep2.ID].title != "Episode Two" {
		t.Fatalf("ep2 metadata wrong: %+v", byScript[ep2.ID])
	}
	var req struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(plannerPrompt), &req); err != nil || len(req.Messages) == 0 {
		t.Fatalf("unmarshal planner request: err=%v body=%s", err, plannerPrompt)
	}
	var joined strings.Builder
	for _, m := range req.Messages {
		joined.WriteString(m.Content)
		joined.WriteByte('\n')
	}
	content := joined.String()
	if !strings.Contains(content, `"production_progress"`) || !strings.Contains(content, `"episode_number":1`) || !strings.Contains(content, `"episode_number":2`) || !strings.Contains(content, `"episode_title":"Episode Two"`) {
		t.Fatalf("planner production_progress missing episode metadata: %s", content)
	}
}
