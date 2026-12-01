package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"videoflow-go/internal/db"
	"videoflow-go/internal/models"
	"videoflow-go/internal/providers"
)

func setupFakeFishVoiceCatalog(t *testing.T, s *Server, voices []providers.SpeechVoice) {
	t.Helper()
	fishModels := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"paths":{"/v1/tts":{"post":{"parameters":[{"name":"model","schema":{"default":"s1","enum":["s1"]}}]}}}}`))
	}))
	t.Cleanup(fishModels.Close)
	s.cfg.FishAPIKey = "test-fish-key"
	s.cfg.FishSchemaURL = fishModels.URL

	oldLister := autoSpeechVoiceLister
	autoSpeechVoiceLister = func(_ context.Context, provider, _, _, _, language, _ string) (providers.SpeechVoices, error) {
		out := append([]providers.SpeechVoice(nil), voices...)
		return providers.SpeechVoices{Voices: out}, nil
	}
	t.Cleanup(func() { autoSpeechVoiceLister = oldLister })
}

func TestAutoAssignProjectVoicesPicksDistinctBilingualVoicesAndPreservesUserChoices(t *testing.T) {
	s := routerServer(t, nil)
	setupFakeFishVoiceCatalog(t, s, []providers.SpeechVoice{
		{ID: "v_boy", Name: "XiaoYang", Description: "Energetic boy child voice", Labels: map[string]string{"language": "zh", "tags": "male young boy child energetic bright"}},
		{ID: "v_girl", Name: "XiaoYu", Description: "Sweet bright girl voice", Labels: map[string]string{"language": "zh", "tags": "female young girl child bright cute sweet"}},
		{ID: "v_cat", Name: "XiaoMiao", Description: "Cute playful kitten cartoon voice", Labels: map[string]string{"language": "zh", "tags": "cute playful cartoon character-voice young light"}},
		{ID: "v_narr", Name: "NarratorWarm", Description: "Warm storytelling narrator", Labels: map[string]string{"language": "zh", "tags": "narrator warm clear storytelling"}},
	})
	project, _ := s.database.GetActiveProjectID()

	lele := &models.Character{ProjectID: &project, Name: "乐乐", Description: "主角小男孩"}
	tiantian := &models.Character{ProjectID: &project, Name: "天天", Description: "女主角小女孩"}
	mimi := &models.Character{ProjectID: &project, Name: "咪咪", Description: "乐乐和天天的宠物猫"}
	for _, ch := range []*models.Character{lele, tiantian, mimi} {
		if err := s.database.CreateCharacter(ch); err != nil {
			t.Fatal(err)
		}
	}

	w := call(t, s, "POST", "/voice/auto-assign", `{"enable_voice_first":false}`)
	if w.Code != 200 {
		t.Fatalf("POST /voice/auto-assign: %d %s", w.Code, w.Body.String())
	}
	var res autoVoiceResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Provider != "fish" || len(res.Assigned) != 3 || res.AlreadyConfigured != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	gotByID := map[string]string{}
	seenVoices := map[string]bool{}
	for _, a := range res.Assigned {
		if seenVoices[a.VoiceID] {
			t.Fatalf("duplicate voice assigned across characters: %+v", res.Assigned)
		}
		seenVoices[a.VoiceID] = true
		gotByID[a.CharacterID] = a.VoiceID
	}
	if gotByID[lele.ID] != "v_boy" || gotByID[tiantian.ID] != "v_girl" || gotByID[mimi.ID] != "v_cat" {
		t.Fatalf("mismatch bilingual character assignment: %+v", gotByID)
	}
	if nd, err := s.database.GetDecision(project, voiceTrackNarratorKey); err != nil || !strings.Contains(nd.Value, `"v_narr"`) {
		t.Fatalf("expected narrator voice v_narr, got err=%v dec=%+v", err, nd)
	}

	// Re-running preserves existing profiles and assigns nothing new.
	w2 := call(t, s, "POST", "/voice/auto-assign", `{"enable_voice_first":false}`)
	if w2.Code != 200 {
		t.Fatalf("second POST /voice/auto-assign: %d %s", w2.Code, w2.Body.String())
	}
	var res2 autoVoiceResult
	if err := json.Unmarshal(w2.Body.Bytes(), &res2); err != nil {
		t.Fatal(err)
	}
	if len(res2.Assigned) != 0 || res2.AlreadyConfigured != 3 {
		t.Fatalf("second run should preserve existing profiles: %+v", res2)
	}

	// User-approved custom voice on a new character is never overwritten.
	custom := &models.Character{ProjectID: &project, Name: "爸爸", Description: "温柔的爸爸"}
	if err := s.database.CreateCharacter(custom); err != nil {
		t.Fatal(err)
	}
	customProfile, _ := json.Marshal(voiceProfile{CharacterID: custom.ID, Provider: "fish", Model: "s1", VoiceID: "user_custom_voice", Approved: true})
	if _, err := s.database.SaveVoiceDocument(project, "profile", custom.ID, 0, customProfile); err != nil {
		t.Fatal(err)
	}
	w3 := call(t, s, "POST", "/voice/auto-assign", `{"enable_voice_first":false}`)
	if w3.Code != 200 {
		t.Fatalf("third POST /voice/auto-assign: %d %s", w3.Code, w3.Body.String())
	}
	doc, err := s.database.GetVoiceDocument(project, "profile", custom.ID)
	if err != nil || !strings.Contains(string(doc.Data), `"user_custom_voice"`) {
		t.Fatalf("user custom voice overwritten: err=%v doc=%+v", err, doc)
	}
}

func TestAutoVoiceLockActivatesVoiceFirstWithoutOverridingManualTogether(t *testing.T) {
	s := routerServer(t, nil)
	setupFakeFishVoiceCatalog(t, s, []providers.SpeechVoice{
		{ID: "v_boy", Name: "Boy", Labels: map[string]string{"tags": "male young boy"}},
		{ID: "v_narr", Name: "Narrator", Labels: map[string]string{"tags": "narrator warm"}},
	})
	argo := "https://argolink.io/v1"
	if err := s.database.SetProviderSecret("argolink", "test-argo", &argo); err != nil {
		t.Fatal(err)
	}
	if w := call(t, s, "PUT", "/video-services/routing", `{"mode":"manual","model":"seedance-2.0","provider":"argolink"}`); w.Code != 200 {
		t.Fatalf("set argolink routing: %d %s", w.Code, w.Body.String())
	}

	if w := call(t, s, "GET", "/voice/preferences", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"auto_lock":false`) {
		t.Fatalf("initial preferences: %d %s", w.Code, w.Body.String())
	}
	if w := call(t, s, "PUT", "/voice/preferences", `{"auto_lock":true}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"auto_lock":true`) {
		t.Fatalf("enable auto_lock: %d %s", w.Code, w.Body.String())
	}
	if w := call(t, s, "GET", "/voice/state", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"auto_lock":true`) {
		t.Fatalf("voice state missing auto_lock: %d %s", w.Code, w.Body.String())
	}
	if w := call(t, s, "GET", "/ai/setup", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"auto_lock":true`) {
		t.Fatalf("ai setup missing auto_lock: %d %s", w.Code, w.Body.String())
	}

	project, _ := s.database.GetActiveProjectID()
	hero := &models.Character{ProjectID: &project, Name: "乐乐", Description: "小男孩"}
	if err := s.database.CreateCharacter(hero); err != nil {
		t.Fatal(err)
	}
	res, err := s.ensureAutoVoiceLock(t.Context(), project, nil, "zh", false)
	if err != nil {
		t.Fatalf("ensureAutoVoiceLock: %v", err)
	}
	if res == nil || !res.SoundModeActivated || res.SoundMode != soundVoiceFirst || s.soundMode(project) != soundVoiceFirst {
		t.Fatalf("expected voice_first activated automatically: %+v mode=%s", res, s.soundMode(project))
	}

	// Explicit user choice of "together" is respected on subsequent calls.
	if w := call(t, s, "PUT", "/sound-mode", `{"sound_mode":"together"}`); w.Code != 200 {
		t.Fatalf("set sound-mode together: %d %s", w.Code, w.Body.String())
	}
	res2, err := s.ensureAutoVoiceLock(t.Context(), project, nil, "zh", false)
	if err != nil {
		t.Fatalf("second ensureAutoVoiceLock: %v", err)
	}
	if res2.SoundModeActivated || s.soundMode(project) != soundTogether {
		t.Fatalf("manual together choice overridden: %+v mode=%s", res2, s.soundMode(project))
	}
	if d, _ := s.database.GetDecision(project, soundModeKey); d == nil || d.Source != db.DecisionByUser || d.Value != soundTogether {
		t.Fatalf("sound mode decision lost: %+v", d)
	}
}

func TestAutopilotAutoVoiceLockBuildsVoiceTracksWithoutManualVoiceSetup(t *testing.T) {
	said := fakeSpeech(t, "0.6")
	s, scene := referenceScene(t)
	project := *scene.ProjectID
	setupFakeFishVoiceCatalog(t, s, []providers.SpeechVoice{
		{ID: "v_chen", Name: "Chen", Description: "calm male voice", Labels: map[string]string{"tags": "male calm warm"}},
		{ID: "v_visitor", Name: "Visitor", Description: "clear female voice", Labels: map[string]string{"tags": "female clear"}},
		{ID: "v_narr", Name: "Narrator", Description: "warm narrator", Labels: map[string]string{"tags": "narrator warm"}},
	})
	if err := s.setVoiceAutoLock(true); err != nil {
		t.Fatal(err)
	}
	cast := models.IDList(scene.CharacterIDsJSON)
	shots, _ := s.database.ListShots(scene.ID)
	var doc map[string]any
	_ = json.Unmarshal(scene.SceneJSON, &doc)
	if doc == nil {
		doc = map[string]any{}
	}
	doc["spoken_lines"] = []map[string]any{
		{"id": "l1", "character_id": cast[0], "text": "Look at the skyline tonight.", "shot_id": shots[0].ID},
	}
	doc["production"] = map[string]any{
		"audio_mode":     "native",
		"dialogue_shots": map[string]string{"l1": shots[0].ID},
	}
	scene.SceneJSON = voiceJSON(doc)
	if err := s.database.UpdateScene(scene); err != nil {
		t.Fatal(err)
	}
	scene, _ = s.database.GetScene(scene.ID)

	res, err := s.ensureAutoVoiceLock(t.Context(), project, []models.Scene{*scene}, "en", true)
	if err != nil {
		t.Fatalf("ensureAutoVoiceLock: %v", err)
	}
	if res.SoundMode != soundVoiceFirst || len(res.Assigned) == 0 {
		t.Fatalf("expected voice_first & assigned voices: %+v", res)
	}
	tracks, err := s.sceneVoiceTracks(t.Context(), scene, true)
	if err != nil {
		t.Fatalf("sceneVoiceTracks: %v", err)
	}
	if len(tracks) != 1 || !tracks[0].Ready || tracks[0].AssetID == "" || len(*said) == 0 {
		t.Fatalf("unexpected voice tracks: tracks=%+v said=%v", tracks, *said)
	}
	plan, err := s.sceneProductionPlan(t.Context(), scene)
	if err != nil {
		t.Fatalf("sceneProductionPlan: %v", err)
	}
	if plan.SoundMode != soundVoiceFirst || plan.VideoInput != inputReferences || plan.Blocked != "" {
		t.Fatalf("unexpected production plan: soundMode=%q videoInput=%q blocked=%q", plan.SoundMode, plan.VideoInput, plan.Blocked)
	}
}
