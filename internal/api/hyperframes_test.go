package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"videoflow-go/internal/models"
)

func TestCompositionRevisionOwnershipAndRunFence(t *testing.T) {
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected provider call") })
	saved := call(t, s, "POST", "/compositions", `{"version":1,"width":640,"height":360,"fps":24,"duration":2,"clips":[],"audio":[],"caption_bindings":[],"captions":[{"id":"cue-1","utterance_id":"line-1","start":0.2,"end":1.5,"text":"Approved text"}]}`)
	if saved.Code != 201 {
		t.Fatal(saved.Code, saved.Body.String())
	}
	var m struct {
		Revision string `json:"revision"`
	}
	if e := json.Unmarshal(saved.Body.Bytes(), &m); e != nil || m.Revision == "" {
		t.Fatal(saved.Body.String())
	}
	bad := call(t, s, "POST", "/compositions/"+m.Revision+"/run", `{"operation":"render","revision":"stale"}`)
	if bad.Code != 409 {
		t.Fatal(bad.Code, bad.Body.String())
	}
	blocked := call(t, s, "POST", "/compositions/"+m.Revision+"/run", `{"operation":"publish","revision":"`+m.Revision+`"}`)
	if blocked.Code != 422 || !strings.Contains(blocked.Body.String(), "unsupported local operation") {
		t.Fatal(blocked.Code, blocked.Body.String())
	}
	other, e := s.database.CreateProject("Other", "isolated")
	if e != nil {
		t.Fatal(e)
	}
	s.database.ActivateProject(other.ID)
	got := call(t, s, "GET", "/compositions/"+m.Revision, "")
	if got.Code != 404 {
		t.Fatal(got.Code, got.Body.String())
	}
}

func TestCompositionSourcesResolvePublicPathsAndOwnedOutputs(t *testing.T) {
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected provider") })
	project, _ := s.database.GetActiveProjectID()
	os.MkdirAll(filepath.Join(s.cfg.StorageRoot, "assets"), 0700)
	os.WriteFile(filepath.Join(s.cfg.StorageRoot, "assets", "existing.mp4"), []byte("local"), 0600)
	a := &models.Asset{ID: "asset-existing", ProjectID: &project, Type: "video_reference", Name: "Existing upload", FilePath: "storage/assets/existing.mp4", TagsJSON: []byte("[]"), MetadataJSON: []byte("{}")}
	if e := s.database.CreateUploadedAsset(a); e != nil {
		t.Fatal(e)
	}
	job := &models.RenderJob{ProjectID: &project, Provider: "local", Model: "fixture", Status: "succeeded", RequestJSON: []byte("{}")}
	if e := s.database.CreateRenderJob(job); e != nil {
		t.Fatal(e)
	}
	out := &models.RenderOutput{RenderJobID: job.ID, VideoPath: "storage/assets/existing.mp4"}
	if e := s.database.CreateRenderOutput(out); e != nil {
		t.Fatal(e)
	}
	paths, items, e := s.compositionSources(project)
	if e != nil {
		t.Fatal(e)
	}
	if paths[a.ID] != filepath.Join(s.cfg.StorageRoot, "assets", "existing.mp4") || paths["output-"+out.ID] == "" || len(items) != 2 {
		t.Fatalf("sources: %#v %#v", paths, items)
	}
	response := call(t, s, "GET", "/compositions/sources", "")
	var sources []map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &sources); err != nil {
		t.Fatal(err)
	}
	for _, source := range sources {
		if source["media_kind"] != "video" {
			t.Fatalf("UI cannot distinguish visual and audio sources: %v", source)
		}
	}
	other, _ := s.database.CreateProject("Other", "isolation")
	paths, items, e = s.compositionSources(other.ID)
	if e != nil || len(paths) != 0 || len(items) != 0 {
		t.Fatal("cross-project sources", paths, items, e)
	}
}

func TestCompositionPublicSourceRenderIntegration(t *testing.T) {
	fixture := os.Getenv("VIDEOFLOW_HF_TEST_MEDIA")
	if fixture == "" {
		t.Skip("opt-in real local composition integration")
	}
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) { t.Fatal("unexpected provider call") })
	project, _ := s.database.GetActiveProjectID()
	data, e := os.ReadFile(fixture)
	if e != nil {
		t.Fatal(e)
	}
	os.MkdirAll(filepath.Join(s.cfg.StorageRoot, "outputs"), 0700)
	os.WriteFile(filepath.Join(s.cfg.StorageRoot, "outputs", "existing.mp4"), data, 0600)
	job := &models.RenderJob{ProjectID: &project, Provider: "local", Model: "fixture", Status: "succeeded", RequestJSON: []byte("{}")}
	if e = s.database.CreateRenderJob(job); e != nil {
		t.Fatal(e)
	}
	out := &models.RenderOutput{RenderJobID: job.ID, VideoPath: "storage/outputs/existing.mp4"}
	if e = s.database.CreateRenderOutput(out); e != nil {
		t.Fatal(e)
	}
	// The final render uses only approved clips.
	if e = s.database.SetRenderOutputNote(out.ID, "approval", json.RawMessage(`{"status":"approved","by":"user"}`)); e != nil {
		t.Fatal(e)
	}
	body := fmt.Sprintf(`{"version":1,"width":640,"height":360,"fps":24,"duration":2,"clips":[{"id":"source","asset_id":%q,"start":0,"trim":0,"duration":2,"speed":1}],"audio":[],"caption_bindings":[],"captions":[{"id":"cue-1","utterance_id":"line-1","start":0.2,"end":1.5,"text":"Approved script"}],"texts":[{"id":"title-card","text":"Pawprints to Mama","start":0,"end":2,"size":48,"color":"#FFFFFF","background":"#112233","font":"serif","position":"center"}]}`, "output-"+out.ID)
	saved := call(t, s, "POST", "/compositions", body)
	if saved.Code != 201 {
		t.Fatal(saved.Code, saved.Body.String())
	}
	var m struct {
		Revision string `json:"revision"`
	}
	json.Unmarshal(saved.Body.Bytes(), &m)
	for _, operation := range []string{"lint", "snapshot", "render"} {
		got := call(t, s, "POST", "/compositions/"+m.Revision+"/run", fmt.Sprintf(`{"revision":%q,"operation":%q}`, m.Revision, operation))
		if got.Code != 200 {
			t.Fatal(operation, got.Code, got.Body.String())
		}
		if operation == "render" {
			var result struct {
				Asset models.Asset `json:"asset"`
			}
			if e = json.Unmarshal(got.Body.Bytes(), &result); e != nil {
				t.Fatal(e)
			}
			if result.Asset.ID == "" || !strings.Contains(string(result.Asset.MetadataJSON), "output-"+out.ID) {
				t.Fatal("missing derived provenance", got.Body.String())
			}
			if stat, e := os.Stat(result.Asset.FilePath); e != nil || stat.Size() == 0 {
				t.Fatal("no derived media", e)
			}
		}
	}
}

func TestCompositionListIsProjectScoped(t *testing.T) {
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected provider call") })
	for _, duration := range []int{2, 3} {
		saved := call(t, s, "POST", "/compositions", fmt.Sprintf(`{"version":1,"width":640,"height":360,"fps":24,"duration":%d,"clips":[],"audio":[],"captions":[]}`, duration))
		if saved.Code != http.StatusCreated {
			t.Fatal(saved.Code, saved.Body.String())
		}
	}
	response := call(t, s, "GET", "/compositions", "")
	if response.Code != http.StatusOK {
		t.Fatal(response.Code, response.Body.String())
	}
	var entries []struct {
		Revision  string `json:"revision"`
		CreatedAt string `json:"created_at"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &entries); err != nil || len(entries) != 2 {
		t.Fatalf("list: %s, %v", response.Body.String(), err)
	}
	for _, entry := range entries {
		if entry.Revision == "" || entry.CreatedAt == "" {
			t.Fatal("missing revision/time", entry)
		}
		loaded := call(t, s, "GET", "/compositions/"+entry.Revision, "")
		if loaded.Code != 200 {
			t.Fatal(loaded.Body.String())
		}
	}
	other, err := s.database.CreateProject("Separate edits", "")
	if err != nil {
		t.Fatal(err)
	}
	s.database.ActivateProject(other.ID)
	isolated := call(t, s, "GET", "/compositions", "")
	if isolated.Code != 200 || strings.TrimSpace(isolated.Body.String()) != "[]" {
		t.Fatal(isolated.Code, isolated.Body.String())
	}
}

func TestCompositionSourceMetadataScopesToProject(t *testing.T) {
	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected provider call") })
	if r := call(t, s, "GET", "/compositions/sources/not-owned", ""); r.Code != 404 {
		t.Fatal(r.Code, r.Body.String())
	}
}
