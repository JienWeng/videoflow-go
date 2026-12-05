package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"videoflow-go/internal/composition"
	"videoflow-go/internal/models"
)

func TestCompositionDeleteCaptionsSRTVTTAndImport(t *testing.T) {
	s := routerServer(t, http.NotFound)
	project, _ := s.database.GetActiveProjectID()
	picPath := writePicture(t, s, "comp-frame", 128, 72, 120)
	asset := &models.Asset{
		ProjectID:    &project,
		Type:         "storyboard",
		Name:         "Frame",
		FilePath:     picPath,
		TagsJSON:     json.RawMessage(`[]`),
		MetadataJSON: json.RawMessage(`{"consistency_review":"ready"}`),
	}
	if err := s.database.CreateUploadedAsset(asset); err != nil {
		t.Fatal(err)
	}
	saveReq := fmt.Sprintf(`{
		"version": 1,
		"width": 720,
		"height": 1280,
		"fps": 24,
		"duration": 3,
		"clips": [{"id":"clip-1","asset_id":%q,"start":0,"trim":0,"duration":3,"original_duration":3,"speed":1.5,"transition":"crossfade","transition_duration":0.4}],
		"audio": [],
		"captions": [
			{"id":"cap-1","start":0.2,"end":1.4,"text":"Opening cue"},
			{"id":"cap-2","start":1.6,"end":2.8,"text":"Closing cue"}
		]
	}`, asset.ID)
	sw := call(t, s, "POST", "/compositions", saveReq)
	if sw.Code != http.StatusCreated {
		t.Fatalf("POST /compositions = %d: %s", sw.Code, sw.Body.String())
	}
	var rev1 composition.Manifest
	_ = json.Unmarshal(sw.Body.Bytes(), &rev1)
	if rev1.Revision == "" || rev1.Clips[0].Speed != 1.5 || rev1.Clips[0].Transition != "crossfade" {
		t.Fatalf("unexpected saved manifest: %+v", rev1)
	}

	srtW := call(t, s, "GET", "/compositions/"+rev1.Revision+"/captions.srt", "")
	if srtW.Code != http.StatusOK || !strings.Contains(srtW.Body.String(), "00:00:00,200 --> 00:00:01,400") || !strings.Contains(srtW.Body.String(), "Opening cue") {
		t.Fatalf("GET captions.srt = %d: %s", srtW.Code, srtW.Body.String())
	}
	vttW := call(t, s, "GET", "/compositions/"+rev1.Revision+"/captions.vtt", "")
	if vttW.Code != http.StatusOK || !strings.HasPrefix(vttW.Body.String(), "WEBVTT") || !strings.Contains(vttW.Body.String(), "00:00:01.600 --> 00:00:02.800") {
		t.Fatalf("GET captions.vtt = %d: %s", vttW.Code, vttW.Body.String())
	}

	vttUpdate := "WEBVTT\n\n00:00:00.100 --> 00:00:01.200\nEdited line one\n\n00:00:01.500 --> 00:00:02.700\nEdited line two\n"
	impBody, _ := json.Marshal(map[string]string{"revision": rev1.Revision, "text": vttUpdate})
	iw := call(t, s, "POST", "/compositions/captions/import", string(impBody))
	if iw.Code != http.StatusCreated {
		t.Fatalf("POST /compositions/captions/import = %d: %s", iw.Code, iw.Body.String())
	}
	var impRes struct {
		Revision string            `json:"revision"`
		Cues     []composition.Cue `json:"cues"`
	}
	_ = json.Unmarshal(iw.Body.Bytes(), &impRes)
	if impRes.Revision == "" || impRes.Revision == rev1.Revision || len(impRes.Cues) != 2 || impRes.Cues[0].Text != "Edited line one" {
		t.Fatalf("unexpected import result: %s", iw.Body.String())
	}

	dw := call(t, s, "DELETE", "/compositions/"+rev1.Revision, "")
	if dw.Code != http.StatusOK || !strings.Contains(dw.Body.String(), `"deleted":true`) {
		t.Fatalf("DELETE /compositions/%s = %d: %s", rev1.Revision, dw.Code, dw.Body.String())
	}
	if gw := call(t, s, "GET", "/compositions/"+rev1.Revision, ""); gw.Code != http.StatusNotFound {
		t.Fatalf("expected deleted revision 404, got %d", gw.Code)
	}
	if gw2 := call(t, s, "GET", "/compositions/"+impRes.Revision, ""); gw2.Code != http.StatusOK {
		t.Fatalf("expected imported revision intact, got %d", gw2.Code)
	}
}

func TestCompositionRunBackgroundOpAndCancel(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "hyperframes-slow")
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then\n  echo \"0.9.33\"\n  exit 0\nfi\nsleep 15\nprintf 'late-mp4' > render.mp4\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HYPERFRAMES_BROWSER_PATH", "/bin/true")
	t.Setenv("VIDEOFLOW_HYPERFRAMES_BIN", fakeBin)

	s := routerServer(t, http.NotFound)
	project, _ := s.database.GetActiveProjectID()
	picPath := writePicture(t, s, "export-bg", 128, 72, 180)
	asset := &models.Asset{
		ProjectID:    &project,
		Type:         "storyboard",
		Name:         "Frame",
		FilePath:     picPath,
		TagsJSON:     json.RawMessage(`[]`),
		MetadataJSON: json.RawMessage(`{"consistency_review":"ready"}`),
	}
	_ = s.database.CreateUploadedAsset(asset)
	sw := call(t, s, "POST", "/compositions", fmt.Sprintf(`{"version":1,"width":720,"height":1280,"fps":24,"duration":2,"clips":[{"id":"clip-1","asset_id":%q,"start":0,"trim":0,"duration":2,"original_duration":2,"speed":1}],"captions":[]}`, asset.ID))
	if sw.Code != http.StatusCreated {
		t.Fatalf("save composition = %d: %s", sw.Code, sw.Body.String())
	}
	var m composition.Manifest
	_ = json.Unmarshal(sw.Body.Bytes(), &m)

	rw := call(t, s, "POST", "/compositions/"+m.Revision+"/run?background=true", fmt.Sprintf(`{"operation":"render","revision":%q}`, m.Revision))
	if rw.Code != http.StatusAccepted {
		t.Fatalf("background run = %d: %s", rw.Code, rw.Body.String())
	}
	var started struct {
		OpID string `json:"op_id"`
	}
	_ = json.Unmarshal(rw.Body.Bytes(), &started)
	if started.OpID == "" {
		t.Fatalf("missing op_id in %s", rw.Body.String())
	}

	// Attempting to delete the actively exporting composition returns 409.
	if dw := call(t, s, "DELETE", "/compositions/"+m.Revision, ""); dw.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting exporting revision, got %d (%s)", dw.Code, dw.Body.String())
	}

	cw := call(t, s, "POST", "/ops/"+started.OpID+"/cancel", `{}`)
	if cw.Code != http.StatusOK {
		t.Fatalf("cancel export op = %d: %s", cw.Code, cw.Body.String())
	}
	op := waitForOpDone(t, s, started.OpID)
	if op.Status != models.StatusCanceled {
		t.Fatalf("expected canceled export op, got status=%s err=%v", op.Status, op.Error)
	}
}

func TestAIEditAndDirectorCompositionPlanAllowUserRequestedSpeedAndSpeechEdits(t *testing.T) {
	vol := func(v float64) *float64 { return &v }
	base := composition.Manifest{
		Version:  1,
		Width:    160,
		Height:   120,
		FPS:      24,
		Duration: 4,
		Clips:    []composition.Clip{{ID: "c1", AssetID: "a1", Start: 0, Trim: 0, Duration: 4, Speed: 1}},
		Captions: []composition.Cue{{ID: "cap1", UtteranceID: "line-1", Start: 1, End: 2.5, Text: "Hello there", Timing: timingHeard}},
	}
	allowed := map[string]bool{"a1": true}
	media := map[string]float64{"a1": 8}

	proposal := base
	proposal.Clips = []composition.Clip{{ID: "c1", AssetID: "a1", Start: 0, Trim: 0, Duration: 2.5, Speed: 1.5, Transition: "fade_black", TransitionDuration: 0.4}}
	proposal.Duration = 2.5
	proposal.Captions = []composition.Cue{{ID: "cap1", UtteranceID: "line-1", Start: 0.6, End: 1.8, Text: "Hello!", Timing: timingHeard}}

	strictReasons, _ := checkAIEditProposalWithOptions(base, proposal, media, allowed, false, "")
	if len(strictReasons) == 0 {
		t.Fatal("expected unprompted speed + caption change to fail strict AI edit checks")
	}

	userReasons, warnings := checkAIEditProposalWithOptions(base, proposal, media, allowed, true, "Speed up to 1.5x and shorten line")
	if len(userReasons) > 0 || len(warnings) == 0 {
		t.Fatalf("expected user-approved speech/speed edit to pass with warnings, got reasons=%v warnings=%v", userReasons, warnings)
	}

	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe required for director/composition-plan")
	}
	// Director composition plan endpoint accepting speed, transition, J-cut audio, and caption edits.
	s := routerServer(t, http.NotFound)
	project, _ := s.database.GetActiveProjectID()
	vidRel := "storage/jcut.mp4"
	vidFull := filepath.Join(s.cfg.StorageRoot, "jcut.mp4")
	if b, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c=red:s=160x120:r=24", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "5", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-y", vidFull).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg fixture: %v %s", err, b)
	}
	va := &models.Asset{ProjectID: &project, Type: "video", Name: "Scene 1", FilePath: vidRel, TagsJSON: json.RawMessage(`[]`), MetadataJSON: json.RawMessage(`{}`)}
	_ = s.database.CreateUploadedAsset(va)

	jcutAudioVol := *vol(0.8)
	planObj := composition.Manifest{
		Version:  1,
		Width:    160,
		Height:   120,
		FPS:      24,
		Duration: 3,
		Clips: []composition.Clip{{
			ID: "c1", AssetID: va.ID, Start: 0, Trim: 0, Duration: 3, Speed: 1.5, Transition: "fade_black", TransitionDuration: 0.5,
		}},
		Audio: []composition.Clip{{
			ID: "j1", AssetID: va.ID, Start: 0.5, Trim: 1.0, Duration: 2.5, Speed: 1, Volume: &jcutAudioVol, FadeIn: 0.3,
		}},
		Captions: []composition.Cue{{ID: "cap-1", Start: 0.5, End: 2.0, Text: "Custom edited timing"}},
	}
	bPlan, _ := json.Marshal(planObj)
	msg, _ := json.Marshal(string(bPlan))
	fakeCodex := filepath.Join(t.TempDir(), "codex")
	codexScript := "#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '{\"type\":\"thread.started\",\"thread_id\":\"native-edit\"}' '{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":" + string(msg) + "}}' '{\"type\":\"turn.completed\"}'\n"
	if err := os.WriteFile(fakeCodex, []byte(codexScript), 0700); err != nil {
		t.Fatal(err)
	}
	s.directorRunner.Codex = fakeCodex
	_, _ = s.database.CreateDirectorSession(project, "codex", "Editing")

	curManifest := composition.Manifest{
		Version:  1,
		Width:    160,
		Height:   120,
		FPS:      24,
		Duration: 4,
		Clips:    []composition.Clip{{ID: "c1", AssetID: va.ID, Start: 0, Duration: 4, Speed: 1}},
		Captions: []composition.Cue{{ID: "cap-1", Start: 1.0, End: 2.5, Text: "Original"}},
	}
	reqBytes, _ := json.Marshal(map[string]any{
		"instruction":        "Play at 1.5x, fade from black 0.5s, add J-cut audio and shift caption",
		"allow_speech_edits": true,
		"manifest":           curManifest,
	})
	w := call(t, s, "POST", "/director/composition-plan", string(reqBytes))
	if w.Code != http.StatusOK {
		t.Fatalf("POST /director/composition-plan = %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		Manifest composition.Manifest `json:"manifest"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if len(out.Manifest.Clips) != 1 || out.Manifest.Clips[0].Speed != 1.5 || out.Manifest.Clips[0].Transition != "fade_black" || len(out.Manifest.Captions) != 1 || out.Manifest.Captions[0].Start != 0.5 {
		t.Fatalf("unexpected director composition plan output: %+v", out.Manifest)
	}
	_ = time.Now()
}

func TestPhase2InstructionTighteningSpeedSpeechUnknownLang404AndCleanup(t *testing.T) {
	// 1. Tightened instruction gating: bare words no longer bypass hard speech rules.
	for _, benign := range []string{"add crossfade between shots", "make subtitle styling sharper", "fix slow fade in", "clean audio mix"} {
		if instructionPermitsSpeechOrTimingEdit(benign) {
			t.Fatalf("expected benign instruction %q NOT to bypass speech protection", benign)
		}
	}
	for _, explicit := range []string{"speed up to 1.5x", "trim dialogue by 0.5s", "mute speech in clip 1", "shift caption 0.2s"} {
		if !instructionPermitsSpeechOrTimingEdit(explicit) {
			t.Fatalf("expected explicit instruction %q to permit speech/timing edit", explicit)
		}
	}

	// 2. Speed-aware speech check: media length and caption timing scale by clip.Speed.
	base := composition.Manifest{
		Version:  1, Width: 720, Height: 1280, FPS: 24, Duration: 6,
		Clips:    []composition.Clip{{ID: "c1", AssetID: "a1", Start: 0, Trim: 0, Duration: 6, Speed: 1}},
		Captions: []composition.Cue{{ID: "cap1", UtteranceID: "line-1", Start: 1.5, End: 3.0, Text: "Hello!", Timing: timingHeard}},
	}
	proposal := base
	proposal.Duration = 4
	proposal.Clips = []composition.Clip{{ID: "c1", AssetID: "a1", Start: 0, Trim: 0, Duration: 4, Speed: 1.5}}
	proposal.Captions = []composition.Cue{{ID: "cap1", UtteranceID: "line-1", Start: 1.0, End: 2.0, Text: "Hello!", Timing: timingHeard}}
	reasons, warnings := checkAIEditProposalWithOptions(base, proposal, map[string]float64{"a1": 6}, map[string]bool{"a1": true}, true, "speed up 1.5x")
	if len(reasons) > 0 || len(warnings) == 0 {
		t.Fatalf("expected speed-scaled caption check to pass with speed warning only, got reasons=%v warnings=%v", reasons, warnings)
	}
	for _, w := range warnings {
		if strings.Contains(w, "speech cut") || strings.Contains(w, "caption moved off") {
			t.Fatalf("speed-aware check miscalculated scaled speech/caption timing: %q", w)
		}
	}

	// 3. Unknown ?language= on captions export returns 404; pending base delete returns 409; discard cleans ai_edit_media.
	f := newAIEditFixture(t)
	if w404 := call(t, f.s, "GET", "/compositions/"+f.base+"/captions.srt?language=fr", ""); w404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown caption language, got %d: %s", w404.Code, w404.Body.String())
	}

	f.useEditor(t, aiEditGood)
	code, result, body := f.edit(t, `{"revision":"`+f.base+`"}`)
	if code != 200 || result.Revision == "" {
		t.Fatalf("expected ai edit proposal, got %d %s", code, body)
	}
	if len(f.aiEditAssets(t)) != 1 {
		t.Fatalf("expected 1 imported ai_edit_media asset, got %d", len(f.aiEditAssets(t)))
	}
	if dw := call(t, f.s, "DELETE", "/compositions/"+f.base, ""); dw.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting base edit while proposal is pending, got %d: %s", dw.Code, dw.Body.String())
	}
	if dec := call(t, f.s, "POST", "/compositions/"+result.Revision+"/ai-edit", `{"decision":"discard"}`); dec.Code != http.StatusOK {
		t.Fatalf("discard failed: %d %s", dec.Code, dec.Body.String())
	}
	if rem := f.aiEditAssets(t); len(rem) != 0 {
		t.Fatalf("expected orphaned ai_edit_media cleaned on discard, still found %+v", rem)
	}
}
