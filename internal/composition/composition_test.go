package composition

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRevisionAndTimeline(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source.mp4")
	os.WriteFile(source, []byte("pixels"), 0600)
	m := Manifest{Version: 1, Width: 640, Height: 360, FPS: 24, Duration: 2, Clips: []Clip{{ID: "clip-1", AssetID: "asset-1", Duration: 2, Speed: 1}}, Captions: []Cue{{ID: "cue-1", Start: .2, End: 1.5, Text: "<approved>"}}}
	revision, err := Save(root, "project", m, map[string]string{"asset-1": source})
	if err != nil {
		t.Fatal(err)
	}
	html, err := os.ReadFile(filepath.Join(root, "project", revision, "index.html"))
	if err != nil || !strings.Contains(string(html), "&lt;approved&gt;") {
		t.Fatalf("unsafe/missing HTML: %s %v", html, err)
	}
	got, err := Load(root, "project", revision)
	if err != nil || got.Clips[0].SHA256 == "" {
		t.Fatal(got, err)
	}
	m.Clips[0].Trim = 1
	if _, err = Save(root, "project", m, map[string]string{"asset-1": source}); err == nil {
		t.Fatal("accepted trim beyond original duration")
	}
}

// A render reads a revision's clips while the same edit can be saved again
// (the editor, or a second "finish the video"). The renderer must only ever see
// whole clips: a clip cut short mid-render froze the rest of that scene.
func TestSavingARevisionAgainNeverShowsAReaderAPartialClip(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "scene.mp4")
	clip := bytes.Repeat([]byte("frame-data"), 800_000)
	os.WriteFile(source, clip, 0600)
	m := Manifest{Version: 1, Width: 720, Height: 1280, FPS: 24, Duration: 10, Clips: []Clip{{ID: "scene", AssetID: "scene", Duration: 10, Speed: 1}}}
	sources := map[string]string{"scene": source}
	revision, err := Save(root, "project", m, sources)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := Load(root, "project", revision)
	staged := filepath.Join(root, "project", revision, saved.Clips[0].Path)

	done := make(chan struct{})
	short := make(chan int, 1)
	go func() {
		defer close(short)
		for {
			select {
			case <-done:
				return
			default:
			}
			if got, e := os.ReadFile(staged); e == nil && len(got) != len(clip) {
				short <- len(got)
				return
			}
		}
	}()
	for i := 0; i < 40; i++ {
		if again, e := Save(root, "project", m, sources); e != nil || again != revision {
			t.Fatal(again, e)
		}
	}
	close(done)
	if n, cut := <-short; cut {
		t.Fatalf("a reader saw the clip cut to %d of %d bytes while the revision was saved again", n, len(clip))
	}
}
func TestStillImageCanBeHeldLongerThanWhenAdded(t *testing.T) {
	root := t.TempDir()
	still := filepath.Join(root, "still.png")
	os.WriteFile(still, []byte("png"), 0600)
	m := Manifest{Version: 1, Width: 640, Height: 360, FPS: 24, Duration: 5, Clips: []Clip{{ID: "still", AssetID: "asset-1", Duration: 4.5, OriginalDuration: 3, Speed: 1}}}
	if _, err := Save(root, "project", m, map[string]string{"asset-1": still}); err != nil {
		t.Fatal("a still added at 3s should stretch to 4.5s:", err)
	}
}
func TestRoundedClipLengthStillSaves(t *testing.T) {
	root := t.TempDir()
	voice := filepath.Join(root, "voice.mp3")
	os.WriteFile(voice, []byte("mp3"), 0600)
	m := Manifest{Version: 1, Width: 640, Height: 360, FPS: 24, Duration: 6, Audio: []Clip{{ID: "v", AssetID: "asset-1", Duration: 5.042, OriginalDuration: 5.0416, Speed: 1}}}
	if _, err := Save(root, "project", m, map[string]string{"asset-1": voice}); err != nil {
		t.Fatal("a millisecond-rounded voice clip should save:", err)
	}
}
func TestRejectsTraversalAndUnsupportedSpeed(t *testing.T) {
	m := Manifest{Version: 1, Width: 640, Height: 360, FPS: 24, Duration: 2, Clips: []Clip{{ID: "x", AssetID: "a", Duration: 2, Speed: 3}}}
	if _, err := Save(t.TempDir(), "../escape", m, nil); err == nil {
		t.Fatal("traversal accepted")
	}
	if _, err := Save(t.TempDir(), "safe", m, nil); err == nil {
		t.Fatal("unsupported speed accepted")
	}
}
func TestVerifyRejectsEditedSource(t *testing.T) {
	root := t.TempDir()
	m := Manifest{Version: 1, Width: 640, Height: 360, FPS: 24, Duration: 2}
	revision, err := Save(root, "project", m, nil)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := Load(root, "project", revision)
	dir := filepath.Join(root, "project", revision)
	if err = Verify(dir, saved); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("tampered"), 0600)
	if Verify(dir, saved) == nil {
		t.Fatal("source mutation accepted")
	}
}

func TestRejectsUnsupportedCaptionStyle(t *testing.T) {
	m := Manifest{Version: 1, Width: 640, Height: 360, FPS: 24, Duration: 2, CaptionStyle: "unsupported"}
	if _, e := Save(t.TempDir(), "project", m, nil); e == nil {
		t.Fatal("unsupported caption style silently accepted")
	}
}

func TestAudioGainAndFadesAreExportedAndValidated(t *testing.T) {
	source := filepath.Join(t.TempDir(), "music.wav")
	os.WriteFile(source, []byte("fixture"), 0600)
	volume := 0.15
	m := Manifest{Version: 1, Width: 640, Height: 360, FPS: 24, Duration: 8, Audio: []Clip{{ID: "music", AssetID: "sound", Duration: 8, Speed: 1, HasAudio: true, Volume: &volume, FadeIn: 1, FadeOut: 2}}}
	root := t.TempDir()
	rev, e := Save(root, "project", m, map[string]string{"sound": source})
	if e != nil {
		t.Fatal(e)
	}
	saved, e := Load(root, "project", rev)
	if e != nil {
		t.Fatal(e)
	}
	doc := Document(saved)
	for _, attr := range []string{`data-volume="0.15"`, `data-fade-in="1"`, `data-fade-out="2"`} {
		if !strings.Contains(doc, attr) {
			t.Fatal("export lost audio mix", attr, doc)
		}
	}
	volume = 1.2
	if _, e = Save(root, "project", m, map[string]string{"sound": source}); e == nil {
		t.Fatal("invalid volume accepted")
	}
	volume = 0
	m.Audio[0].FadeIn = 9
	if _, e = Save(root, "project", m, map[string]string{"sound": source}); e == nil {
		t.Fatal("fade exceeds clip")
	}
}

// Opt-in local verification fixture, never provider-generated media.
func TestWriteAudioExportVerificationFixture(t *testing.T) {
	root := os.Getenv("VIDEOFLOW_AUDIO_VERIFY_DIR")
	if root == "" {
		t.Skip("optional local export fixture")
	}
	os.MkdirAll(root, 0700)
	for _, cmd := range [][]string{{"-v", "error", "-f", "lavfi", "-i", "color=c=blue:s=144x256", "-frames:v", "1", "-threads", "1", "-y", filepath.Join(root, "frame.png")}, {"-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "4", "-y", filepath.Join(root, "tone.wav")}} {
		if out, e := exec.Command("ffmpeg", cmd...).CombinedOutput(); e != nil {
			t.Fatal(e, string(out))
		}
	}
	gain := 0.15
	m := Manifest{Version: 1, Width: 144, Height: 256, FPS: 24, Duration: 4, Clips: []Clip{{ID: "frame", AssetID: "frame", Duration: 4, Speed: 1}}, Audio: []Clip{{ID: "music", AssetID: "music", Duration: 4, Speed: 1, HasAudio: true, Volume: &gain, FadeIn: 0.4, FadeOut: 1}}}
	rev, e := Save(root, "verification", m, map[string]string{"frame": filepath.Join(root, "frame.png"), "music": filepath.Join(root, "tone.wav")})
	if e != nil {
		t.Fatal(e)
	}
	os.WriteFile(filepath.Join(root, "revision.txt"), []byte(rev), 0600)
}

func TestClipEndingAMillisecondPastTheLengthSavesButFarPastIsExplained(t *testing.T) {
	root := t.TempDir()
	voice := filepath.Join(root, "voice.mp3")
	os.WriteFile(voice, []byte("mp3"), 0600)
	sources := map[string]string{"asset-1": voice}
	near := Manifest{Version: 1, Width: 640, Height: 360, FPS: 24, Duration: 15.802, Audio: []Clip{{ID: "v", AssetID: "asset-1", Start: 12.3456, Duration: 3.4567, OriginalDuration: 3.4567, Speed: 1}}}
	if _, err := Save(root, "project", near, sources); err != nil {
		t.Fatal("a clip ending under a millisecond past a rounded length should save:", err)
	}
	far := near
	far.Audio = []Clip{{ID: "v", AssetID: "asset-1", Start: 12, Duration: 5, OriginalDuration: 5, Speed: 1}}
	_, err := Save(root, "project", far, sources)
	if err == nil || !strings.Contains(err.Error(), "after the end of the video") {
		t.Fatalf("a clip far past the end should be refused with a clear reason, got %v", err)
	}
	speed := near
	speed.Audio = []Clip{{ID: "v", AssetID: "asset-1", Duration: 2, OriginalDuration: 6, Speed: 2.5}}
	if _, err = Save(root, "project", speed, sources); err == nil || !strings.Contains(err.Error(), "must be between 0.5 and 2.0") {
		t.Fatalf("an out-of-range speed should say so, got %v", err)
	}
}

func TestSpeedPlaybackRateTransitionsAndLegacyHashInvariance(t *testing.T) {
	root := t.TempDir()
	clipPath := filepath.Join(root, "clip.mp4")
	os.WriteFile(clipPath, []byte("mp4bytes"), 0600)
	sources := map[string]string{"a1": clipPath}

	legacy := Manifest{
		Version:  1,
		Width:    720,
		Height:   1280,
		FPS:      24,
		Duration: 4,
		Clips:    []Clip{{ID: "c1", AssetID: "a1", Start: 0, Duration: 4, OriginalDuration: 4, Speed: 1}},
	}
	rev1, err := Save(root, "legacy", legacy, sources)
	if err != nil {
		t.Fatal(err)
	}
	legacyHTML := Document(Manifest{Version: 1, Width: 720, Height: 1280, FPS: 24, Duration: 4, Clips: []Clip{{ID: "c1", Path: "assets/test.mp4", Duration: 4, Speed: 1}}})
	if strings.Contains(legacyHTML, "data-playback-rate") || strings.Contains(legacyHTML, "vf-crossfade") || strings.Contains(legacyHTML, "vf-fade-black") {
		t.Fatalf("legacy Document should emit no playback rate or transition styles: %s", legacyHTML)
	}
	if rev2, err := Save(root, "legacy", legacy, sources); err != nil || rev1 != rev2 {
		t.Fatalf("legacy revision hash changed: %s vs %s (%v)", rev1, rev2, err)
	}

	styled := Manifest{
		Version:  1,
		Width:    720,
		Height:   1280,
		FPS:      24,
		Duration: 2,
		Clips:    []Clip{{ID: "c1", AssetID: "a1", Start: 0, Duration: 2, OriginalDuration: 4, Speed: 1.5, Transition: "crossfade", TransitionDuration: 0.4}},
	}
	revStyled, err := Save(root, "styled", styled, sources)
	if err != nil {
		t.Fatalf("styled Save failed: %v", err)
	}
	loaded, _ := Load(root, "styled", revStyled)
	html := Document(loaded)
	if !strings.Contains(html, `data-playback-rate="1.5"`) || !strings.Contains(html, `vf-crossfade`) {
		t.Fatalf("expected playback rate and crossfade CSS in Document HTML: %s", html)
	}
}

func TestTrimPastTheMediaNamesTheClipAndTheNumbers(t *testing.T) {
	root := t.TempDir()
	voice := filepath.Join(root, "voice.mp3")
	os.WriteFile(voice, []byte("mp3"), 0600)
	m := Manifest{Version: 1, Width: 640, Height: 360, FPS: 24, Duration: 10, Audio: []Clip{{ID: "line-7", AssetID: "asset-1", Duration: 6, OriginalDuration: 4, Speed: 1}}}
	_, err := Save(root, "project", m, map[string]string{"asset-1": voice})
	if err == nil || !strings.Contains(err.Error(), "line-7") || !strings.Contains(err.Error(), "6.000s") || !strings.Contains(err.Error(), "4.000s") {
		t.Fatalf("the error should name the clip and say how long it is against the media, got %v", err)
	}
}

// What Voice from script makes when it replaces a clip's own voices: the clip muted
// (volume 0), and voice lines cut to their slot a few milliseconds before the end of
// their file, ending on the millisecond-rounded length of the edit.
func TestMutedClipAndVoiceLinesFittedToTheMillisecondSave(t *testing.T) {
	root := t.TempDir()
	video := filepath.Join(root, "clip.mp4")
	voice := filepath.Join(root, "voice.mp3")
	os.WriteFile(video, []byte("mp4"), 0600)
	os.WriteFile(voice, []byte("mp3"), 0600)
	zero := 0.0
	sources := map[string]string{"output-1": video, "voice-1": voice}
	m := Manifest{Version: 1, Width: 720, Height: 1280, FPS: 24, Duration: 18.001,
		Clips: []Clip{{ID: "c1", AssetID: "output-1", Start: 10, Duration: 8, OriginalDuration: 8.0416, Speed: 1, HasAudio: true, Muted: true, Volume: &zero}},
		Audio: []Clip{
			// 2.75 s slot, file 2.768 s long: stops at the slot, inside the file.
			{ID: "v1", AssetID: "voice-1", Start: 10.6, Duration: 2.75, OriginalDuration: 2.768, Speed: 1, HasAudio: true},
			// 14.2 + 3.801 = 18.001 in floating point is 18.000999…, the edit's end.
			{ID: "v2", AssetID: "voice-1", Start: 14.2, Duration: 3.801, OriginalDuration: 3.801, Speed: 1, HasAudio: true},
		},
		Captions: []Cue{{ID: "cue1", Start: 10.52, End: 12.7, Text: "他从一万年后回来，", Timing: "heard"}, {ID: "cue2", Start: 14.12, End: 18, Text: "守住这台机器不要让任", Timing: "heard", Scripted: "守住这台机器，不要让任何人靠近。"}},
	}
	revision, err := Save(root, "project", m, sources)
	if err != nil {
		t.Fatal("the voiced edit should save:", err)
	}
	saved, err := Load(root, "project", revision)
	if err != nil || saved.Captions[1].Scripted == "" || saved.Captions[1].Timing != "heard" || !saved.Clips[0].Muted {
		t.Fatalf("%v %+v", err, saved)
	}
	// A voice line longer than its file is still refused, with the numbers.
	m.Audio[0].Duration = 2.8
	if _, err := Save(root, "project", m, sources); err == nil || !strings.Contains(err.Error(), "2.800s") {
		t.Fatalf("a voice line past its file should be refused, got %v", err)
	}
}

func TestValidateManifestAndTransitionCSS(t *testing.T) {
	bad := Manifest{Version: 1, Width: 640, Height: 360, FPS: 24, Duration: 4, CaptionStyle: "neon"}
	if err := ValidateManifest(&bad); err == nil || !strings.Contains(err.Error(), "caption style") {
		t.Fatalf("expected caption style validation error, got %v", err)
	}

	short := Manifest{
		Version: 1, Width: 640, Height: 360, FPS: 24, Duration: 1,
		Clips: []Clip{{ID: "1clip", AssetID: "a1", Start: 0, Duration: 0.05, Speed: 1, Transition: "crossfade"}},
	}
	if err := ValidateManifest(&short); err != nil {
		t.Fatalf("expected <0.1s clip with default transition_duration to normalize cleanly, got %v", err)
	}

	adj := Adjustments{Fit: "cover", Scale: 1.1, X: 50, Y: 50, Brightness: 1.3, Contrast: 1.1, Saturation: 0.9, Opacity: 0.7}
	html := Document(Manifest{
		Version: 1, Width: 640, Height: 360, FPS: 24, Duration: 2,
		Clips: []Clip{{
			ID: "1clip", Path: "assets/clip.mp4", Start: 0, Duration: 2, Speed: 1,
			Transition: "crossfade", TransitionDuration: 0.4, Adjustments: &adj,
		}},
	})
	for _, want := range []string{`[id="1clip"]`, `@property --vf-tr-opacity`, `var(--vf-tr-bright,1)`, `calc(0.7 * var(--vf-tr-opacity,1))`} {
		if !strings.Contains(html, want) {
			t.Fatalf("expected %q in transition+adjustments Document HTML: %s", want, html)
		}
	}
}

func TestSaveDeduplicatesSharedMediaAcrossClipsAndVerifies(t *testing.T) {
	root := t.TempDir()
	shared := filepath.Join(root, "shared.mp4")
	if err := os.WriteFile(shared, []byte("shared-video-bytes-0123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{
		"out-a": shared,
		"out-b": shared,
	}
	m := Manifest{
		Version:  1,
		Width:    720,
		Height:   1280,
		FPS:      24,
		Duration: 6,
		Clips: []Clip{
			{ID: "c1", AssetID: "out-a", Start: 0, Duration: 3, OriginalDuration: 3, Speed: 1},
			{ID: "c2", AssetID: "out-b", Start: 3, Duration: 3, OriginalDuration: 3, Speed: 1},
		},
	}
	rev, err := Save(root, "project", m, sources)
	if err != nil {
		t.Fatalf("Save with shared source failed: %v", err)
	}
	loaded, err := Load(root, "project", rev)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.Clips[0].Path != loaded.Clips[1].Path {
		t.Fatalf("expected shared assets to resolve to identical content-addressed path: %s vs %s", loaded.Clips[0].Path, loaded.Clips[1].Path)
	}
	if err := Verify(filepath.Join(root, "project", rev), loaded); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
}
