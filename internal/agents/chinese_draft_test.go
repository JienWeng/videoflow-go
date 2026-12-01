package agents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestChineseStoriesInstructChineseVisualDrafting(t *testing.T) {
	engine := NewAgentEngine()

	var scriptSystem string
	engine.SetStructuredRunner(func(_ context.Context, _, system, _ string, target any) error {
		scriptSystem = system
		return json.Unmarshal([]byte(`{"title":"大闹天宫","summary":"孙悟空破南天门","scenes":[{"title":"杀出重围","summary":"孙悟空手持金箍棒突围","duration":6}]}`), target)
	})
	if _, err := engine.GenerateScript(WithDialogueLanguage(context.Background(), "Mandarin"), "孙悟空大闹天宫", 1, 6, "16:9"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(scriptSystem, "Simplified Chinese (简体中文)") || !strings.Contains(scriptSystem, "keep any existing saved character names verbatim") {
		t.Fatalf("GenerateScript missing Chinese visual drafting instruction:\n%s", scriptSystem)
	}

	var insertSystem string
	engine.SetStructuredRunner(func(_ context.Context, _, system, _ string, target any) error {
		insertSystem = system
		return json.Unmarshal([]byte(`{"title":"大闹天宫","summary":"更新梗概","scenes":[{"title":"南天门大战","summary":"云海交锋","duration":8}]}`), target)
	})
	if _, err := engine.InsertScenes(WithDialogueLanguage(context.Background(), "Chinese"), InsertScenesRequest{
		EpisodeTitle: "大闹天宫", InsertAfterLabel: "After Scene 2", Instruction: "Add gate battle", SceneCount: 1, TargetDuration: 8, AspectRatio: "16:9",
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(insertSystem, "Simplified Chinese (简体中文)") {
		t.Fatalf("InsertScenes missing Chinese visual drafting instruction:\n%s", insertSystem)
	}

	var shotSystem string
	engine.SetStructuredRunner(func(_ context.Context, _, system, _ string, target any) error {
		shotSystem = system
		return json.Unmarshal([]byte(`{"shots":[{"shot_order":1,"duration":6,"prompt":"孙悟空踏云冲向南天门","camera":"low angle","movement":"aerial tracking"}]}`), target)
	})
	if _, err := engine.GenerateShots(WithDialogueLanguage(context.Background(), "zh"), "杀出重围", "孙悟空突围", 6); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shotSystem, "Simplified Chinese (简体中文)") {
		t.Fatalf("GenerateShots missing Chinese visual drafting instruction:\n%s", shotSystem)
	}

	// English projects must not receive the Chinese visual drafting directive.
	var enShotSystem string
	engine.SetStructuredRunner(func(_ context.Context, _, system, _ string, target any) error {
		enShotSystem = system
		return json.Unmarshal([]byte(`{"shots":[{"shot_order":1,"duration":5,"prompt":"Hero walks","camera":"wide","movement":"slow push-in"}]}`), target)
	})
	if _, err := engine.GenerateShots(WithDialogueLanguage(context.Background(), "English"), "Walk", "Hero walks", 5); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(enShotSystem, "Simplified Chinese") {
		t.Fatalf("English GenerateShots unexpectedly included Chinese rule:\n%s", enShotSystem)
	}
}
