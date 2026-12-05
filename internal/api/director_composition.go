package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"videoflow-go/internal/composition"
)

func (s *Server) handleDirectorCompositionPlan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Instruction      string               `json:"instruction"`
		Manifest         composition.Manifest `json:"manifest"`
		SelectedClip     string               `json:"selected_clip_id"`
		AllowSpeechEdits bool                 `json:"allow_speech_edits,omitempty"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&body) != nil || body.Instruction == "" || len(body.Instruction) > 12000 {
		http.Error(w, "describe the edit in at most 12000 characters", 400)
		return
	}
	speechAllowed := body.AllowSpeechEdits || instructionPermitsSpeechOrTimingEdit(body.Instruction)
	binding, _ := r.Context().Value(directorBindingKey{}).(directorBinding)
	paths, sources, err := s.compositionSources(binding.ProjectID)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	instructions, err := composition.AgentInstructions()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	instructions += "\nVideoFlow clip editing fields: muted (boolean), volume (0–1, default 1), fade_in and fade_out in seconds (nonnegative, sum must fit duration), speed (0.5–2.0, default 1), transition (\"none\", \"crossfade\", \"fade_black\"), transition_duration (0.1–2.0 seconds); use about 0.15 volume for background music below dialogue; preserve existing audio mix values unless asked to change them; optional adjustments object with all fields fit (contain or cover), scale (1–4), x and y focal position (0–100), brightness/contrast/saturation (0–2), opacity (0–1). Neutral defaults are fit=contain, scale=1, x=50, y=50, brightness=1, contrast=1, saturation=1, opacity=1. Preserve existing adjustments unless asked to change them. Support J-cuts and L-cuts by offsetting separate audio clips (`start`, `trim`, `duration`, `fade_in`, `fade_out`) across picture cuts when requested. Split clips by adjusting start, trim and duration without modifying source assets."
	current, _ := json.Marshal(body.Manifest)
	sourceJSON, _ := json.Marshal(sources)
	var planned composition.Manifest
	captionRule := "Retain linked approved caption cues unchanged. You may correct text on existing unlinked captions, keeping original IDs and exact timings. Never invent timed cues."
	if speechAllowed {
		captionRule = "User permitted caption/timing/speed edits: you may adjust caption start/end/text within composition duration, add J-cuts/L-cuts, change clip speed (0.5-2.0), or set transitions when asked."
	}
	system := instructions + "\nPlan an editable VideoFlow version-1 composition manifest only, never HTML/shell or execution. Use only existing source asset IDs supplied. Keep clip speed in [0.5, 2.0] (1 when unchanged). All clip timings must fit source (trim + duration*speed <= source duration) and composition duration. " + captionRule + " Ignore upstream rendering commands: the application handles Save and Run. Clear revision/path/sha256 fields; source metadata is inspected by the app on Save."
	ctx := context.WithValue(r.Context(), directorUserMessageKey{}, body.Instruction)
	if err = s.localTextJSON(ctx, "composition_planner", system, fmt.Sprintf("Available sources: %s\nCurrent manifest: %s\nSelected clip: %s\nAllow speech/timing edits: %t\nRequested edit: %s", sourceJSON, current, body.SelectedClip, speechAllowed, body.Instruction), &planned); err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	allowed := map[string]bool{}
	for _, source := range sources {
		allowed[source.ID] = true
	}
	for _, track := range [][]composition.Clip{planned.Clips, planned.Audio} {
		for i := range track {
			clip := &track[i]
			if !allowed[clip.AssetID] {
				http.Error(w, "planner used an unavailable source", 422)
				return
			}
			if clip.Speed == 0 {
				clip.Speed = 1
			}
			duration, width, height, audio, e := composition.Probe(r.Context(), paths[clip.AssetID])
			if e != nil || (duration > 0 && clip.Trim+clip.Duration*clip.Speed > duration+.02) {
				http.Error(w, "proposed edit exceeds its source media", 422)
				return
			}
			clip.OriginalDuration = duration
			clip.Width = width
			clip.Height = height
			clip.HasAudio = audio
			clip.Path = ""
			clip.SHA256 = ""
		}
	}
	planned.Revision = ""
	if !speechAllowed {
		proposedCaptions := planned.Captions
		planned.Captions = append([]composition.Cue{}, body.Manifest.Captions...)
		for i, original := range planned.Captions {
			for _, proposed := range proposedCaptions {
				if original.ID == proposed.ID && original.SourceClipID == "" && len(proposed.Text) > 0 && len(proposed.Text) <= 10000 {
					planned.Captions[i].Text = proposed.Text
				}
			}
		}
	}
	planned.CaptionVariants = body.Manifest.CaptionVariants
	if planned.Texts == nil {
		planned.Texts = body.Manifest.Texts
	}
	if err := composition.ValidateManifest(&planned); err != nil {
		http.Error(w, err.Error(), 422)
		return
	}
	note := "Review clips, audio and timings, then save the source revision and use Run. Existing caption timings were kept."
	if speechAllowed {
		note = "Review clips, speed/transition/audio edits and updated captions, then save and use Run."
	}
	writeJSON(w, 200, map[string]any{"manifest": planned, "execution": "proposal_only", "allow_speech_edits": speechAllowed, "note": note})
}
