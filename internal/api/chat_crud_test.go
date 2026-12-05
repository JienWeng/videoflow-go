package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"videoflow-go/internal/agents"
	"videoflow-go/internal/models"
)

func TestRESTCharacterShotAndSceneOrderEndpoints(t *testing.T) {
	s := routerServer(t, nil)
	project, err := s.database.GetActiveProjectID()
	if err != nil {
		t.Fatal(err)
	}

	// Empty character name rejected.
	if w := call(t, s, "POST", "/characters", `{"name":"   "}`); w.Code != http.StatusBadRequest {
		t.Fatalf("empty name = %d, want 400", w.Code)
	}

	// Valid trimmed character created.
	cw := call(t, s, "POST", "/characters", `{"name":"  Erlang Shen  ","appearance":"Three-eyed warrior"}`)
	if cw.Code != http.StatusCreated {
		t.Fatalf("POST /characters = %d: %s", cw.Code, cw.Body.String())
	}
	var ch models.Character
	_ = json.Unmarshal(cw.Body.Bytes(), &ch)
	if ch.Name != "Erlang Shen" {
		t.Fatalf("expected trimmed name Erlang Shen, got %q", ch.Name)
	}

	// Scene creation + cast + character asset.
	sc1 := &models.Scene{ProjectID: &project, SceneOrder: 0, Title: "Gate", AspectRatio: "16:9", CharacterIDsJSON: voiceJSON([]string{ch.ID}), SceneJSON: []byte("{}")}
	sc2 := &models.Scene{ProjectID: &project, SceneOrder: 1, Title: "Palace", AspectRatio: "16:9", CharacterIDsJSON: []byte("[]"), SceneJSON: []byte("{}")}
	if err := s.database.CreateScene(sc1); err != nil {
		t.Fatal(err)
	}
	if err := s.database.CreateScene(sc2); err != nil {
		t.Fatal(err)
	}
	asset := &models.Asset{ProjectID: &project, Type: "character_reference", Name: "Erlang Sheet", FilePath: "erlang.png", CharacterID: &ch.ID}
	if err := s.database.CreateAsset(asset); err != nil {
		t.Fatal(err)
	}

	// Delete character scrubs cast & asset reference.
	if dw := call(t, s, "DELETE", "/characters/"+ch.ID, ""); dw.Code != http.StatusOK {
		t.Fatalf("DELETE /characters = %d: %s", dw.Code, dw.Body.String())
	}
	updatedScene, _ := s.database.GetScene(sc1.ID)
	if cast := models.IDList(updatedScene.CharacterIDsJSON); len(cast) != 0 {
		t.Fatalf("expected empty cast after delete character, got %v", cast)
	}
	updatedAsset, _ := s.database.GetAsset(asset.ID)
	if updatedAsset.CharacterID != nil {
		t.Fatalf("expected nil character_id after delete character, got %v", *updatedAsset.CharacterID)
	}

	// Shots append cleanly when shot_order omitted and clamp duration.
	sh1 := call(t, s, "POST", "/scenes/"+sc1.ID+"/shots", `{}`)
	if sh1.Code != http.StatusCreated {
		t.Fatalf("POST shot 1 = %d: %s", sh1.Code, sh1.Body.String())
	}
	var shot1 models.Shot
	_ = json.Unmarshal(sh1.Body.Bytes(), &shot1)
	if shot1.ShotOrder != 0 || shot1.Duration != 5 {
		t.Fatalf("unexpected shot 1 defaults: order=%d dur=%d", shot1.ShotOrder, shot1.Duration)
	}
	sh2 := call(t, s, "POST", "/scenes/"+sc1.ID+"/shots", `{"prompt":"Charge forward","duration":20}`)
	if sh2.Code != http.StatusCreated {
		t.Fatalf("POST shot 2 = %d: %s", sh2.Code, sh2.Body.String())
	}
	var shot2 models.Shot
	_ = json.Unmarshal(sh2.Body.Bytes(), &shot2)
	if shot2.ShotOrder != 1 || shot2.Duration != 15 {
		t.Fatalf("unexpected appended shot 2: order=%d dur=%d", shot2.ShotOrder, shot2.Duration)
	}

	// Reorder scenes endpoint.
	if rw := call(t, s, "PUT", "/scenes/order", `{"ordered_ids":["only_one"]}`); rw.Code != http.StatusBadRequest {
		t.Fatalf("single-scene reorder = %d, want 400", rw.Code)
	}
	rw := call(t, s, "PUT", "/scenes/order", fmt.Sprintf(`{"ordered_ids":[%q,%q]}`, sc2.ID, sc1.ID))
	if rw.Code != http.StatusOK {
		t.Fatalf("PUT /scenes/order = %d: %s", rw.Code, rw.Body.String())
	}
	var reordered []models.Scene
	_ = json.Unmarshal(rw.Body.Bytes(), &reordered)
	if len(reordered) != 2 || reordered[0].ID != sc2.ID || reordered[1].ID != sc1.ID {
		t.Fatalf("unexpected scene reorder result: %+v", reordered)
	}
}

func TestChatCRUDActionsResolutionSelectionAndDestructiveGates(t *testing.T) {
	s := routerServer(t, nil)
	project, err := s.database.GetActiveProjectID()
	if err != nil {
		t.Fatal(err)
	}

	char := &models.Character{ProjectID: &project, Name: "Wukong", Appearance: "Golden armor", VisualRulesJSON: []byte("[]"), VoiceRulesJSON: []byte("[]"), ReferenceAssetIDsJSON: []byte("[]")}
	if err := s.database.CreateCharacter(char); err != nil {
		t.Fatal(err)
	}
	script := &models.Script{ProjectID: &project, Title: "Heaven Rebellion", DraftJSON: []byte("{}")}
	if err := s.database.CreateScript(script); err != nil {
		t.Fatal(err)
	}
	sc1 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 0, Title: "Southern Gate", AspectRatio: "16:9", CharacterIDsJSON: []byte("[]"), SceneJSON: []byte("{}")}
	sc2 := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 1, Title: "Jade Hall", AspectRatio: "16:9", CharacterIDsJSON: voiceJSON([]string{char.ID}), SceneJSON: []byte("{}")}
	if err := s.database.CreateScene(sc1); err != nil {
		t.Fatal(err)
	}
	if err := s.database.CreateScene(sc2); err != nil {
		t.Fatal(err)
	}
	sh1 := &models.Shot{SceneID: sc1.ID, ShotOrder: 0, Duration: 4, Prompt: "Wide gate"}
	sh2 := &models.Shot{SceneID: sc1.ID, ShotOrder: 1, Duration: 4, Prompt: "Close helm"}
	if err := s.database.CreateShot(sh1); err != nil {
		t.Fatal(err)
	}
	if err := s.database.CreateShot(sh2); err != nil {
		t.Fatal(err)
	}

	// Create image + audio files under storage root for asset tests.
	imgPath := "staff.png"
	if err := os.WriteFile(filepath.Join(s.cfg.StorageRoot, imgPath), []byte("png"), 0644); err != nil {
		t.Fatal(err)
	}
	propAsset := &models.Asset{ProjectID: &project, Type: "prop", Name: "Golden Staff", FilePath: imgPath}
	charAsset := &models.Asset{ProjectID: &project, Type: "character_reference", Name: "Wukong Sheet", FilePath: imgPath}
	audioAsset := &models.Asset{ProjectID: &project, Type: "audio_reference", Name: "Battle Drum", FilePath: "drum.wav"}
	for _, a := range []*models.Asset{propAsset, charAsset, audioAsset} {
		if err := s.database.CreateAsset(a); err != nil {
			t.Fatal(err)
		}
	}
	job := &models.RenderJob{ProjectID: &project, SceneID: &sc1.ID, Provider: "gemini", Model: "m", Status: "succeeded"}
	if err := s.database.CreateRenderJob(job); err != nil {
		t.Fatal(err)
	}
	out := &models.RenderOutput{RenderJobID: job.ID, VideoPath: "clip1.mp4"}
	if err := s.database.CreateRenderOutput(out); err != nil {
		t.Fatal(err)
	}

	var agentReply string
	s.agents.SetStructuredRunner(func(_ context.Context, name, _sys, _prompt string, target any) error {
		if name != "intent_agent" {
			t.Fatalf("unexpected agent %s", name)
		}
		return json.Unmarshal([]byte(agentReply), target)
	})

	postChat := func(body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		w := call(t, s, "POST", "/chat", string(raw))
		if w.Code != http.StatusOK {
			t.Fatalf("POST /chat = %d: %s", w.Code, w.Body.String())
		}
		var resp map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. create_character + update_character rename + options.assets/episodes populated.
	agentReply = `{"action":"create_character","character_changes":{"name":"Nezha","appearance":"Lotus armor","personality":"Fearless"},"reply":"Adding Nezha."}`
	resp := postChat(map[string]any{"message": "add character Nezha"})
	intent := resp["intent"].(map[string]any)
	if intent["action"] != "create_character" || intent["character_id"] != nil {
		t.Fatalf("unexpected create_character intent: %v", intent)
	}
	if chChanges := intent["character_changes"].(map[string]any); chChanges["name"] != "Nezha" {
		t.Fatalf("missing character_changes.name: %v", chChanges)
	}
	opts := resp["options"].(map[string]any)
	if len(opts["assets"].([]any)) != 3 || len(opts["episodes"].([]any)) != 1 {
		t.Fatalf("expected options.assets(3) & options.episodes(1), got assets=%d episodes=%d", len(opts["assets"].([]any)), len(opts["episodes"].([]any)))
	}

	agentReply = `{"action":"update_character","character_id":"Wukong","character_changes":{"name":"Great Sage"},"reply":"Renaming Wukong."}`
	renameResp := postChat(map[string]any{"message": "rename Wukong to Great Sage"})
	renameIntent := renameResp["intent"].(map[string]any)
	if renameIntent["character_id"] != char.ID || renameIntent["character_changes"].(map[string]any)["name"] != "Great Sage" {
		t.Fatalf("unexpected rename intent: %v", renameIntent)
	}

	// 2. manage_scene_cast + manage_asset_link.
	agentReply = `{"action":"manage_scene_cast","operation":"add","scene_id":"Southern Gate","character_id":"Wukong","reply":"Adding Wukong to cast."}`
	castIntent := postChat(map[string]any{"message": "put Wukong in Southern Gate"})["intent"].(map[string]any)
	if castIntent["operation"] != "add" || castIntent["scene_id"] != sc1.ID || castIntent["character_id"] != char.ID {
		t.Fatalf("unexpected manage_scene_cast: %v", castIntent)
	}

	agentReply = `{"action":"manage_asset_link","operation":"attach","asset_id":"Golden Staff","scene_id":"Southern Gate","reply":"Attaching staff."}`
	linkIntent := postChat(map[string]any{"message": "attach Golden Staff to Southern Gate"})["intent"].(map[string]any)
	if linkIntent["action"] != "manage_asset_link" || linkIntent["asset_id"] != propAsset.ID || linkIntent["scene_id"] != sc1.ID {
		t.Fatalf("unexpected manage_asset_link: %v", linkIntent)
	}

	// Attaching character_reference asset directly to scene rejects gracefully.
	agentReply = `{"action":"manage_asset_link","operation":"attach","asset_id":"Wukong Sheet","scene_id":"Southern Gate","reply":"Attaching sheet."}`
	badLinkIntent := postChat(map[string]any{"message": "attach Wukong Sheet to Southern Gate"})["intent"].(map[string]any)
	if badLinkIntent["action"] != "unknown" {
		t.Fatalf("expected unknown for character_reference scene attach, got %v", badLinkIntent)
	}

	// Attaching any asset to a selected shot succeeds and pins shot + scene.
	agentReply = `{"action":"manage_asset_link","operation":"attach","asset_id":"Golden Staff","reply":"Attaching to shot."}`
	shotLinkIntent := postChat(map[string]any{"message": "attach Golden Staff here", "selected": map[string]string{"id": sh1.ID, "kind": "shot"}})["intent"].(map[string]any)
	if shotLinkIntent["action"] != "manage_asset_link" || shotLinkIntent["shot_id"] != sh1.ID || shotLinkIntent["scene_id"] != sc1.ID {
		t.Fatalf("unexpected shot link intent: %v", shotLinkIntent)
	}

	// 3. create_shot + reorder_shots (appends omitted shots) + reorder_scenes.
	agentReply = `{"action":"create_shot","scene_id":"Southern Gate","instruction":"Sparks fly off the gate","shot_details":{"duration":3,"camera":"low angle","movement":"whip pan"},"reply":"Adding shot."}`
	createShotIntent := postChat(map[string]any{"message": "add a low angle shot to Southern Gate"})["intent"].(map[string]any)
	if createShotIntent["action"] != "create_shot" || createShotIntent["scene_id"] != sc1.ID {
		t.Fatalf("unexpected create_shot intent: %v", createShotIntent)
	}
	if sd := createShotIntent["shot_details"].(map[string]any); sd["duration"] != float64(3) || sd["camera"] != "low angle" {
		t.Fatalf("unexpected shot_details: %v", sd)
	}

	agentReply = fmt.Sprintf(`{"action":"reorder_shots","scene_id":%q,"shot_ids":[%q],"reply":"Moving shot 2 first."}`, sc1.ID, sh2.ID)
	reorderShotsIntent := postChat(map[string]any{"message": "move shot 2 first"})["intent"].(map[string]any)
	shotIDs := reorderShotsIntent["shot_ids"].([]any)
	if len(shotIDs) != 2 || shotIDs[0] != sh2.ID || shotIDs[1] != sh1.ID {
		t.Fatalf("expected [sh2, sh1], got %v", shotIDs)
	}

	agentReply = `{"action":"reorder_scenes","scene_ids":["Jade Hall","Southern Gate"],"reply":"Swapping scenes."}`
	reorderScenesIntent := postChat(map[string]any{"message": "put Jade Hall before Southern Gate"})["intent"].(map[string]any)
	sceneIDs := reorderScenesIntent["scene_ids"].([]any)
	if len(sceneIDs) != 2 || sceneIDs[0] != sc2.ID || sceneIDs[1] != sc1.ID {
		t.Fatalf("expected [sc2, sc1], got %v", sceneIDs)
	}

	// 4. tweak_asset (pins selected asset + rejects non-image) + update_asset.
	agentReply = `{"action":"tweak_asset","instruction":"make staff glow gold","reply":"Tweaking image."}`
	tweakIntent := postChat(map[string]any{"message": "make it glow gold", "selected": map[string]string{"id": propAsset.ID, "kind": "asset"}})["intent"].(map[string]any)
	if tweakIntent["action"] != "tweak_asset" || tweakIntent["asset_id"] != propAsset.ID {
		t.Fatalf("expected pinned asset tweak, got %v", tweakIntent)
	}

	agentReply = `{"action":"tweak_asset","asset_id":"Battle Drum","instruction":"louder","reply":"Tweaking drum."}`
	badTweak := postChat(map[string]any{"message": "tweak Battle Drum image"})["intent"].(map[string]any)
	if badTweak["action"] != "unknown" {
		t.Fatalf("expected unknown for non-image tweak_asset, got %v", badTweak)
	}

	agentReply = `{"action":"update_asset","asset_id":"Golden Staff","asset_changes":{"name":"Ruyi Jingu Bang","type":"prop","description":"Enchanted iron pillar"},"reply":"Updating staff details."}`
	updAssetIntent := postChat(map[string]any{"message": "rename Golden Staff"})["intent"].(map[string]any)
	if updAssetIntent["asset_id"] != propAsset.ID || updAssetIntent["asset_changes"].(map[string]any)["name"] != "Ruyi Jingu Bang" {
		t.Fatalf("unexpected update_asset intent: %v", updAssetIntent)
	}

	// 5. Destructive delete actions keep "ask" decision mode even in Full auto.
	for _, tc := range []struct {
		name  string
		reply string
		field string
		want  string
	}{
		{"delete_character", `{"action":"delete_character","character_id":"Wukong","reply":"Delete Wukong?","decision":{"mode":"ask","reason":"destructive","question":"Delete Wukong?","options":[{"label":"Delete","value":"yes"}]}}`, "character_id", char.ID},
		{"delete_shot", fmt.Sprintf(`{"action":"delete_shot","shot_id":%q,"reply":"Delete shot?","decision":{"mode":"ask","reason":"destructive","question":"Delete shot?","options":[{"label":"Delete","value":"yes"}]}}`, sh1.ID), "shot_id", sh1.ID},
		{"delete_asset", `{"action":"delete_asset","asset_id":"Golden Staff","reply":"Delete staff?","decision":{"mode":"ask","reason":"destructive","question":"Delete staff?","options":[{"label":"Delete","value":"yes"}]}}`, "asset_id", propAsset.ID},
		{"delete_episode", `{"action":"delete_episode","episode_number":1,"reply":"Delete ep 1?","decision":{"mode":"ask","reason":"destructive","question":"Delete episode 1?","options":[{"label":"Delete","value":"yes"}]}}`, "script_id", script.ID},
		{"delete_output", fmt.Sprintf(`{"action":"delete_output","output_id":%q,"reply":"Delete take?","decision":{"mode":"ask","reason":"destructive","question":"Delete take?","options":[{"label":"Delete","value":"yes"}]}}`, out.ID), "output_id", out.ID},
	} {
		agentReply = tc.reply
		delIntent := postChat(map[string]any{"message": tc.name, "auto": true, "full": true})["intent"].(map[string]any)
		if delIntent["action"] != tc.name || delIntent[tc.field] != tc.want {
			t.Fatalf("%s resolution failed: %v", tc.name, delIntent)
		}
		if dec := delIntent["decision"].(map[string]any); dec["mode"] != decisionAsk {
			t.Fatalf("%s: expected destructive decision.mode=ask in full auto, got %v", tc.name, dec)
		}
	}
}

func TestChatPlanFreeActionsAndExportCostClass(t *testing.T) {
	if got := chatActionCostClass("export_composition"); got != "free" {
		t.Fatalf("chatActionCostClass(export_composition) = %q, want free", got)
	}

	s, _ := falServer(t, "done")
	project, _ := s.database.GetActiveProjectID()
	char := &models.Character{ProjectID: &project, Name: "Nezha", Appearance: "Armor", VisualRulesJSON: []byte("[]"), VoiceRulesJSON: []byte("[]"), ReferenceAssetIDsJSON: []byte("[]")}
	if err := s.database.CreateCharacter(char); err != nil {
		t.Fatal(err)
	}
	script := &models.Script{ProjectID: &project, Title: "Lotus", DraftJSON: []byte("{}")}
	if err := s.database.CreateScript(script); err != nil {
		t.Fatal(err)
	}
	sc := &models.Scene{ProjectID: &project, ScriptID: &script.ID, SceneOrder: 1, Title: "Shore", Duration: 4, AspectRatio: "16:9", CharacterIDsJSON: voiceJSON([]string{char.ID}), SceneJSON: []byte("{}")}
	if err := s.database.CreateScene(sc); err != nil {
		t.Fatal(err)
	}
	_ = s.database.CreateShot(&models.Shot{SceneID: sc.ID, ShotOrder: 0, Duration: 4, Prompt: "Shore"})

	sheetPath := "nezha.png"
	clipPath := "shore.mp4"
	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, sheetPath), []byte("png"), 0644)
	_ = os.WriteFile(filepath.Join(s.cfg.StorageRoot, clipPath), []byte("mp4"), 0644)
	sheetAsset := &models.Asset{ProjectID: &project, Type: "character_reference", Name: "Nezha Sheet", FilePath: sheetPath, CharacterID: &char.ID, MetadataJSON: []byte(`{"provider":"gemini"}`)}
	_ = s.database.CreateAsset(sheetAsset)
	propAsset := &models.Asset{ProjectID: &project, Type: "prop", Name: "Universe Ring", FilePath: sheetPath, MetadataJSON: []byte(`{"provider":"gemini"}`)}
	_ = s.database.CreateAsset(propAsset)
	job := &models.RenderJob{ProjectID: &project, SceneID: &sc.ID, Provider: "fal", Model: "m", Status: "succeeded"}
	_ = s.database.CreateRenderJob(job)
	out := &models.RenderOutput{RenderJobID: job.ID, VideoPath: clipPath}
	_ = s.database.CreateRenderOutput(out)

	// Seed failing self-check records on clip output, character sheet, and prop asset.
	failRes := selfCheckResult{Verdict: "issue", Score: 40}
	if target, err := s.selfCheckTarget(project, selfCheckClip, out.ID); err != nil {
		t.Fatal(err)
	} else if err := s.saveSelfCheck(target, selfCheckRecord{Kind: selfCheckClip, ID: out.ID, Result: failRes}); err != nil {
		t.Fatal(err)
	}
	if target, err := s.selfCheckTarget(project, selfCheckCharacterSheet, sheetAsset.ID); err != nil {
		t.Fatal(err)
	} else if err := s.saveSelfCheck(target, selfCheckRecord{Kind: selfCheckCharacterSheet, ID: sheetAsset.ID, Result: failRes}); err != nil {
		t.Fatal(err)
	}
	if target, err := s.selfCheckTarget(project, selfCheckReferenceAsset, propAsset.ID); err != nil {
		t.Fatal(err)
	} else if err := s.saveSelfCheck(target, selfCheckRecord{Kind: selfCheckReferenceAsset, ID: propAsset.ID, Result: failRes}); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	resClip, _, err := s.executeFreePlanStep(ctx, project, agents.ChatActionStep{Action: "accept_selfcheck", OutputID: out.ID})
	if err != nil || resClip["kind"] != selfCheckClip {
		t.Fatalf("accept_selfcheck clip failed: res=%v err=%v", resClip, err)
	}
	resChar, _, err := s.executeFreePlanStep(ctx, project, agents.ChatActionStep{Action: "accept_selfcheck", AssetID: sheetAsset.ID})
	if err != nil || resChar["kind"] != selfCheckCharacterSheet {
		t.Fatalf("accept_selfcheck character_sheet failed: res=%v err=%v", resChar, err)
	}
	resProp, _, err := s.executeFreePlanStep(ctx, project, agents.ChatActionStep{Action: "accept_selfcheck", AssetID: propAsset.ID})
	if err != nil || resProp["kind"] != selfCheckReferenceAsset {
		t.Fatalf("accept_selfcheck reference_asset failed: res=%v err=%v", resProp, err)
	}

	// Verify set_music persists music direction onto the scene/episode.
	resMusic, _, err := s.executeFreePlanStep(ctx, project, agents.ChatActionStep{Action: "set_music", ScriptID: script.ID, EpisodeNumber: 1, Music: "dramatic guzheng"})
	if err != nil || !strings.Contains(fmt.Sprint(resMusic["reply"]), "dramatic guzheng") {
		t.Fatalf("set_music failed: res=%v err=%v", resMusic, err)
	}
	updatedSc, err := s.database.GetScene(sc.ID)
	if err != nil || sceneProduction(updatedSc).MusicPrompt != "dramatic guzheng" {
		t.Fatalf("expected persisted scene music 'dramatic guzheng', got %+v (err=%v)", sceneProduction(updatedSc), err)
	}
}
