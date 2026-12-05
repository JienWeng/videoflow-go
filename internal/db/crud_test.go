package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"videoflow-go/internal/models"
)

func TestDeleteCharacterScrubsCastsAndAssets(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	project, _ := d.GetActiveProjectID()
	charA := models.Character{ID: "char_a", ProjectID: &project, Name: "Hero"}
	charB := models.Character{ID: "char_b", ProjectID: &project, Name: "Sidekick"}
	if err := d.CreateCharacter(&charA); err != nil {
		t.Fatal(err)
	}
	if err := d.CreateCharacter(&charB); err != nil {
		t.Fatal(err)
	}

	sc := models.Scene{
		ID:               "scene_1",
		ProjectID:        &project,
		Title:            "Opening",
		CharacterIDsJSON: json.RawMessage(`["char_a","char_b"]`),
	}
	if err := d.CreateScene(&sc); err != nil {
		t.Fatal(err)
	}
	asset := models.Asset{
		ID:          "asset_1",
		ProjectID:   &project,
		Type:        "character_reference",
		Name:        "Hero Sheet",
		FilePath:    "hero.png",
		CharacterID: &charA.ID,
	}
	if err := d.CreateAsset(&asset); err != nil {
		t.Fatal(err)
	}

	if err := d.DeleteCharacter(charA.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteCharacter("char_missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for missing character, got %v", err)
	}

	gotScene, err := d.GetScene(sc.ID)
	if err != nil {
		t.Fatal(err)
	}
	cast := models.IDList(gotScene.CharacterIDsJSON)
	if len(cast) != 1 || cast[0] != "char_b" {
		t.Fatalf("expected cast [char_b], got %v", cast)
	}

	gotAsset, err := d.GetAsset(asset.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotAsset.CharacterID != nil {
		t.Fatalf("expected asset character_id to be nil, got %v", *gotAsset.CharacterID)
	}
}

func TestReorderScenesFullAndSubset(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	project, _ := d.GetActiveProjectID()
	ep1 := "script_ep1"
	ep2 := "script_ep2"
	for i, s := range []models.Scene{
		{ID: "sc_1", ProjectID: &project, ScriptID: &ep1, SceneOrder: 0, Title: "Ep1 A"},
		{ID: "sc_2", ProjectID: &project, ScriptID: &ep1, SceneOrder: 1, Title: "Ep1 B"},
		{ID: "sc_3", ProjectID: &project, ScriptID: &ep2, SceneOrder: 2, Title: "Ep2 C"},
		{ID: "sc_4", ProjectID: &project, ScriptID: &ep2, SceneOrder: 3, Title: "Ep2 D"},
	} {
		_ = i
		sc := s
		if err := d.CreateScene(&sc); err != nil {
			t.Fatal(err)
		}
	}

	if err := d.ReorderScenes(project, []string{"sc_1"}); err == nil {
		t.Fatal("expected error for fewer than 2 scenes")
	}
	if err := d.ReorderScenes(project, []string{"sc_1", "sc_1"}); err == nil {
		t.Fatal("expected error for duplicate scene IDs")
	}
	if err := d.ReorderScenes(project, []string{"sc_1", "sc_foreign"}); err == nil {
		t.Fatal("expected error for missing scene ID")
	}

	// Reorder subset (episode 2 only) preserves episode 1 at indices 0, 1.
	if err := d.ReorderScenes(project, []string{"sc_4", "sc_3"}); err != nil {
		t.Fatal(err)
	}
	scenes, err := d.ListScenes(project)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"sc_1", "sc_2", "sc_4", "sc_3"}
	if len(scenes) != len(want) {
		t.Fatalf("expected %d scenes, got %d", len(want), len(scenes))
	}
	for i, w := range want {
		if scenes[i].ID != w || scenes[i].SceneOrder != i {
			t.Fatalf("position %d: got (%s, order %d), want (%s, order %d)", i, scenes[i].ID, scenes[i].SceneOrder, w, i)
		}
	}

	// Full reorder across project.
	if err := d.ReorderScenes(project, []string{"sc_3", "sc_1", "sc_4", "sc_2"}); err != nil {
		t.Fatal(err)
	}
	scenes, _ = d.ListScenes(project)
	wantFull := []string{"sc_3", "sc_1", "sc_4", "sc_2"}
	for i, w := range wantFull {
		if scenes[i].ID != w || scenes[i].SceneOrder != i {
			t.Fatalf("full reorder pos %d: got %s/%d, want %s/%d", i, scenes[i].ID, scenes[i].SceneOrder, w, i)
		}
	}
}
