package agents

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"videoflow-go/internal/presets"
	"videoflow-go/internal/seedance"
	"videoflow-go/internal/speech"
)

// AgentEngine writes the app's text: every call is answered by the selected local
// session through the runner the server supplies.
type AgentEngine struct {
	structuredRunner func(context.Context, string, string, string, any) error
	language         func() string
}

func NewAgentEngine() *AgentEngine { return &AgentEngine{} }

type dialogueLanguageKey struct{}
type storyCharactersKey struct{}

func WithStoryCharacters(ctx context.Context, enabled bool) context.Context {
	return context.WithValue(ctx, storyCharactersKey{}, enabled)
}

func WithDialogueLanguage(ctx context.Context, language string) context.Context {
	return context.WithValue(ctx, dialogueLanguageKey{}, language)
}
func (a *AgentEngine) SetLanguageResolver(resolve func() string) { a.language = resolve }

func (a *AgentEngine) SetStructuredRunner(runner func(context.Context, string, string, string, any) error) {
	a.structuredRunner = runner
}
func (a *AgentEngine) structured(ctx context.Context, name, system, prompt string, target any) error {
	if direction, _ := ctx.Value(creativeDirectionKey{}).(string); direction != "" && !strings.Contains(prompt, direction) {
		system += "\n" + direction
	}
	stage := ""
	if name == "script_agent" {
		stage = "story"
	}
	if name == "shot_agent" {
		stage = "shots"
	}
	if stage != "" {
		prompt += presets.Prompt(presets.From(ctx), stage)
	}
	if a.structuredRunner == nil {
		return fmt.Errorf("no local AI session is available to write this")
	}
	return a.structuredRunner(ctx, name, system+"\nWrite all character dialogue in "+a.dialogueLanguage(ctx)+".", prompt, target)
}

// --- Develop Idea ---

type ConceptOption struct {
	Title      string `json:"title"`
	Premise    string `json:"premise"`
	Hook       string `json:"hook"`
	WhyItWorks string `json:"why_it_works"`
}
type DevelopIdeaResponse struct {
	Options          []ConceptOption `json:"options"`
	RecommendedIndex int             `json:"recommended_index"`
	Reasoning        string          `json:"reasoning"`
}

// UnmarshalJSON accepts old provider replies without advertising the legacy schema to new calls.
func (response *DevelopIdeaResponse) UnmarshalJSON(data []byte) error {
	type canonical DevelopIdeaResponse
	var current canonical
	if err := json.Unmarshal(data, &current); err != nil {
		return err
	}
	*response = DevelopIdeaResponse(current)
	if len(response.Options) > 0 {
		return nil
	}
	// Legacy snake-case names are explicit; unknown historic fields are ignored.
	var legacy struct {
		OptionA        struct{ Title, Hook, Narrative string } `json:"option_a"`
		OptionB        struct{ Title, Hook, Narrative string } `json:"option_b"`
		Recommendation string                                  `json:"recommendation"`
	}
	if err := json.Unmarshal(data, &legacy); err != nil {
		return err
	}
	if legacy.OptionA.Title != "" && legacy.OptionB.Title != "" {
		response.Options = []ConceptOption{{Title: legacy.OptionA.Title, Premise: legacy.OptionA.Narrative, Hook: legacy.OptionA.Hook}, {Title: legacy.OptionB.Title, Premise: legacy.OptionB.Narrative, Hook: legacy.OptionB.Hook}}
		response.Reasoning = legacy.Recommendation
		if strings.EqualFold(strings.TrimSpace(legacy.Recommendation), "B") {
			response.RecommendedIndex = 1
		}
	}
	return nil
}
func (a *AgentEngine) DevelopIdea(ctx context.Context, idea string) (*DevelopIdeaResponse, error) {
	var response DevelopIdeaResponse
	if err := a.structured(ctx, "idea_agent", "Develop two distinct film concepts. Return JSON options (exactly two objects with title, premise, hook, why_it_works), recommended_index (0 or 1), and reasoning.", "Idea: "+idea, &response); err != nil {
		return nil, err
	}
	if len(response.Options) != 2 || response.RecommendedIndex < 0 || response.RecommendedIndex >= 2 {
		return nil, fmt.Errorf("Text engine returned invalid idea options")
	}
	for _, o := range response.Options {
		if strings.TrimSpace(o.Title) == "" || strings.TrimSpace(o.Premise) == "" {
			return nil, fmt.Errorf("Text engine returned incomplete idea options")
		}
	}
	return &response, nil
}

// --- Generate Script & Scenes ---

type SpokenLine struct {
	ID          string `json:"id"`
	CharacterID string `json:"character_id"`
	Language    string `json:"language"`
	Text        string `json:"text"`
	Visible     bool   `json:"visible"`
}
type SceneDraft struct {
	CharacterIDs []string     `json:"character_ids"`
	SpokenLines  []SpokenLine `json:"spoken_lines"`
	Title        string       `json:"title"`
	Summary      string       `json:"summary"`
	Duration     int          `json:"duration"`
	AspectRatio  string       `json:"aspect_ratio"`
}

type ScriptDraft struct {
	Characters []CharacterDraft `json:"characters"`
	Title      string           `json:"title"`
	Summary    string           `json:"summary"`
	Scenes     []SceneDraft     `json:"scenes"`
}

type CharacterDraft struct {
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Appearance  string   `json:"appearance"`
	Personality string   `json:"personality"`
	VoiceRules  []string `json:"voice_rules,omitempty"`
}

func characterRulesPrompt(ctx context.Context) string {
	if enabled, _ := ctx.Value(storyCharactersKey{}).(bool); enabled {
		return `
Create character profiles only for additional actors the story actually needs. Return them in characters with a unique short ASCII key (letters, digits, underscore or hyphen), name, description, consistent visual appearance, personality, and 1-3 short voice_rules strings describing consistent age, gender, pitch/timbre and speaking cadence (e.g. "6-year-old boy", "bright clear child voice", "cheerful unhurried pace"). In appearance, describe only permanent physical traits and core wardrobe — never include temporary or plot-dependent props (such as an item that gets lost, put down, or handed off) as always carried; keep props in scene summaries instead. Use only fictional cast names consistently everywhere — never slip real people's names into scenes. Reuse selected existing characters by their exact IDs; never redefine their appearance. Do not invent database IDs. Refer to a new character as new:key in each scene's character_ids and spoken_lines.character_id. Each scene lists only the characters it uses; the narrator has an empty character_id. Keep the total cast to at most eight. Do not create extra portraits, voice profiles or unrelated characters. If no new characters are needed, characters is empty.`
	}
	return "\nDo not create character profiles: characters must be empty. Scene character_ids and spoken_lines.character_id may use only the selected cast's exact IDs, or an empty narrator ID."
}

func scriptVisualLanguageRule(language string) string {
	if speech.Code(language) != "zh" {
		return ""
	}
	return `
Visual language: Because the story language is Chinese, write the episode title, episode summary, each scene's title and summary, and any newly created character's description, appearance, and personality in vivid, cinematic Simplified Chinese (简体中文) with concrete costumes, props, lighting, and atmosphere. Keep JSON keys in English, keep new character keys short ASCII, and keep any existing saved character names verbatim.`
}

func shotVisualLanguageRule(language string) string {
	if speech.Code(language) != "zh" {
		return ""
	}
	return "\n- Visual language: Write each shot's prompt in vivid, cinematic Simplified Chinese (简体中文) (keeping every cast member's exact saved Name verbatim so visual reference matching works cleanly; non-Chinese video models automatically adapt visuals to English at clip composition time). Keep camera and movement in clean standard terms."
}

func (a *AgentEngine) GenerateScript(ctx context.Context, idea string, sceneCount int, targetDuration int, aspectRatio string) (*ScriptDraft, error) {
	if sceneCount <= 0 {
		sceneCount = 3
	}
	if targetDuration <= 0 {
		targetDuration = sceneCount * 5
	}
	if aspectRatio == "" {
		aspectRatio = "9:16"
	}

	lang := a.dialogueLanguage(ctx)
	system := fmt.Sprintf(`You are a scriptwriter. Break down the story idea into exactly %d structured scenes.
Total target duration is %d seconds. Aspect ratio is %s.
Return a title, overall summary, and the list of scenes. For spoken dialogue/narration include spoken_lines with stable unique utterance id, character_id from the selected cast (empty for narrator), language, exact text, and visible indicating on-screen dialogue. Silent scenes have no spoken lines. Never use visual descriptions as spoken text.
%s%s%s`, sceneCount, targetDuration, aspectRatio, ScriptSpeechRules(lang), characterRulesPrompt(ctx), scriptVisualLanguageRule(lang))

	prompt := fmt.Sprintf("Idea: %s", idea)

	var res ScriptDraft
	err := a.structured(ctx, "script_agent", system, prompt, &res)
	if err != nil {
		return nil, err
	}

	if len(res.Scenes) != sceneCount {
		return nil, fmt.Errorf("Text engine returned an unexpected scene count")
	}
	for i := range res.Scenes {
		scene := &res.Scenes[i]
		if scene.Title == "" || scene.Summary == "" || scene.Duration <= 0 {
			return nil, fmt.Errorf("Text engine returned an incomplete scene")
		}
		if scene.AspectRatio == "" {
			scene.AspectRatio = aspectRatio
		}
	}
	a.shortenOverlongScenes(ctx, &res)
	return &res, nil
}

type InsertSceneSummary struct {
	Order       int      `json:"order"`
	Title       string   `json:"title"`
	Summary     string   `json:"summary"`
	Duration    int      `json:"duration"`
	Shots       []string `json:"shots,omitempty"`
	SpokenLines []string `json:"spoken_lines,omitempty"`
}

type InsertCastSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Appearance  string `json:"appearance,omitempty"`
	Personality string `json:"personality,omitempty"`
}

type InsertScenesRequest struct {
	EpisodeTitle     string
	EpisodeSummary   string
	ExistingScenes   []InsertSceneSummary
	ExistingCast     []InsertCastSummary
	InsertAfterLabel string
	Instruction      string
	SceneCount       int
	TargetDuration   int
	AspectRatio      string
	StylePrompt      string
	ConversationMode string
}

// InsertScenes writes new scenes that slot cleanly into an existing episode while
// maintaining continuity, style, cast IDs, and spoken-line budgets.
func (a *AgentEngine) InsertScenes(ctx context.Context, req InsertScenesRequest) (*ScriptDraft, error) {
	count := req.SceneCount
	if count <= 0 {
		count = 1
	} else if count > 6 {
		count = 6
	}
	targetDuration := req.TargetDuration
	if targetDuration <= 0 {
		targetDuration = count * 9
	}
	aspectRatio := strings.TrimSpace(req.AspectRatio)
	if aspectRatio == "" {
		aspectRatio = "16:9"
	}

	lang := a.dialogueLanguage(ctx)
	system := fmt.Sprintf(`You are a scriptwriter inserting %d new scene(s) into an existing episode at: %s.
Return ONLY the %d newly inserted scene(s) in "scenes" in playback order — NEVER repeat, rewrite, or include the existing scenes.
Set title to the episode title and summary to the updated arc summary.
Total duration across the new scene(s) should be around %d seconds (each scene between 4 and 12 seconds), with aspect_ratio %s.
Keep full continuity (characters, POV, props, tone, language, and narrative bridge) with the scenes immediately before and after the insertion point.
For spoken dialogue/narration include spoken_lines with stable unique utterance id, character_id from the selected cast (empty for narrator), language, exact text, and visible indicating on-screen dialogue. Silent scenes have no spoken lines. Never use visual descriptions as spoken text.
%s%s%s`, count, req.InsertAfterLabel, count, targetDuration, aspectRatio, ScriptSpeechRules(lang), characterRulesPrompt(ctx), scriptVisualLanguageRule(lang))

	existingJSON, _ := json.Marshal(req.ExistingScenes)
	castJSON, _ := json.Marshal(req.ExistingCast)
	prompt := fmt.Sprintf(
		"Episode Title: %s\nEpisode Summary: %s\nVisual Style: %s\nConversation Mode: %s\nSelected Cast (reuse exact IDs where applicable): %s\nInsertion Point: %s\nExisting Scenes (keep intact; do NOT return these): %s\nInstruction for new scene(s): %s",
		req.EpisodeTitle,
		req.EpisodeSummary,
		req.StylePrompt,
		req.ConversationMode,
		string(castJSON),
		req.InsertAfterLabel,
		string(existingJSON),
		req.Instruction,
	)

	var res ScriptDraft
	if err := a.structured(ctx, "script_agent", system, prompt, &res); err != nil {
		return nil, err
	}
	if len(res.Scenes) != count {
		return nil, fmt.Errorf("Text engine returned an unexpected scene count")
	}
	perScene := max(4, min(12, targetDuration/count))
	for i := range res.Scenes {
		scene := &res.Scenes[i]
		if strings.TrimSpace(scene.Title) == "" || strings.TrimSpace(scene.Summary) == "" {
			return nil, fmt.Errorf("Text engine returned an incomplete scene")
		}
		if scene.Duration <= 0 {
			scene.Duration = perScene
		} else if scene.Duration < 4 {
			scene.Duration = 4
		} else if scene.Duration > 12 {
			scene.Duration = 12
		}
		if strings.TrimSpace(scene.AspectRatio) == "" {
			scene.AspectRatio = aspectRatio
		}
	}
	a.shortenOverlongScenes(ctx, &res)
	return &res, nil
}

// dialogueLanguage is the language dialogue is written in, as structured() tells the writer.
func (a *AgentEngine) dialogueLanguage(ctx context.Context) string {
	if value, _ := ctx.Value(dialogueLanguageKey{}).(string); value != "" {
		return value
	}
	if a.language != nil {
		if l := a.language(); l != "" {
			return l
		}
	}
	return "English"
}

// ScriptSpeechRules tells a script writer how much dialogue a scene holds in a language:
// enough that the speakers talk through most of each scene (70–90 % of its seconds at a
// calm pace), never more, in short lines that each fit one shot.
func ScriptSpeechRules(language string) string {
	unit := "words"
	if speech.CharBased(language) {
		unit = "characters"
	}
	r := speech.RateFor(language, nil)
	rate := r.Words
	if unit == "characters" {
		rate = r.Chars
	}
	eight, ten, shot := speech.BudgetFor(8, language, nil), speech.BudgetFor(10, language, nil), speech.BudgetFor(3, language, nil)
	return fmt.Sprintf(`Spoken lines are spoken inside the scene's video, so write enough for the speakers to talk through most of each scene, and never more than fits: in total aim for 70-90%% of the scene's seconds at a calm pace, leaving a breath at the end. In %s that is about %.1f %s a second: an 8-second scene holds %d-%d %s in total, a 10-second scene %d-%d. Do not write one short line for a whole scene. Split the dialogue into short lines of one breath each (one sentence or two short clauses, at most about %d %s), so each line can be spoken within a single 2-4 second shot. Leave room for the sound: one music track runs under the whole film and each scene has its own ambience, so give each scene a moment without speech (about a second before the first line, or a pause between lines) where they are heard; the 70-90%% target already leaves it, so stay inside it. Always finish the final spoken line at least 1.0-1.5 seconds before the scene ends so the last sentence completes cleanly and visual motion settles before transitioning to the next scene.`,
		language, rate, unit, eight.Low, eight.High, unit, ten.Low, ten.High, shot.High, unit)
}

// shortenOverlongScenes asks the writer once to shorten the dialogue of scenes whose
// lines cannot be said in the scene's seconds, and keeps a rewrite only when it is
// shorter. It never asks twice: what still does not fit is flagged before rendering.
func (a *AgentEngine) shortenOverlongScenes(ctx context.Context, script *ScriptDraft) {
	type overlong struct {
		Scene   int          `json:"scene"`
		Seconds int          `json:"seconds"`
		Target  string       `json:"target"`
		Lines   []SpokenLine `json:"spoken_lines"`
	}
	used := func(lines []SpokenLine) float64 {
		in := []speech.Line{}
		for _, l := range lines {
			in = append(in, speech.Line{ID: l.ID, Text: l.Text, Language: l.Language, Hint: -1})
		}
		f := speech.FitLines(in, 0, nil)
		return f.Used
	}
	language := a.dialogueLanguage(ctx)
	over := []overlong{}
	for i, scene := range script.Scenes {
		avail := math.Max(1, float64(scene.Duration)-speech.TailBuffer(float64(scene.Duration)))
		if len(scene.SpokenLines) > 0 && used(scene.SpokenLines) > avail {
			b := speech.BudgetFor(avail, language, nil)
			over = append(over, overlong{Scene: i + 1, Seconds: scene.Duration, Target: fmt.Sprintf("%d-%d %s in total (finishing at least %.1f s before scene end)", b.Low, b.High, b.Unit, speech.TailBuffer(float64(scene.Duration))), Lines: scene.SpokenLines})
		}
	}
	if len(over) == 0 {
		return
	}
	facts, _ := json.Marshal(over)
	var res struct {
		Scenes []struct {
			Scene int          `json:"scene"`
			Lines []SpokenLine `json:"spoken_lines"`
		} `json:"scenes"`
	}
	system := `These scenes have more dialogue than can be said in their seconds. Shorten ONLY their spoken lines to the target length: keep each line's id, speaker (character_id), language and visible flag, keep the meaning and order, cut words rather than lines, and keep every line short enough to say in one breath. Return JSON {"scenes": [{"scene": <number>, "spoken_lines": [...]}]} with every scene you were given.`
	if err := a.structured(ctx, "script_fit_agent", system, string(facts), &res); err != nil {
		return // the long lines stay; the speech budget flags them before any video is made
	}
	for _, fixed := range res.Scenes {
		i := fixed.Scene - 1
		if i < 0 || i >= len(script.Scenes) || len(fixed.Lines) == 0 {
			continue
		}
		before := script.Scenes[i].SpokenLines
		speakers := map[string]bool{}
		for _, l := range before {
			speakers[l.CharacterID] = true
		}
		ok := true
		for _, l := range fixed.Lines {
			ok = ok && strings.TrimSpace(l.Text) != "" && speakers[l.CharacterID]
		}
		if ok && used(fixed.Lines) < used(before) {
			script.Scenes[i].SpokenLines = fixed.Lines
		}
	}
}

// --- Generate Shots ---

type ShotDraft struct {
	Order    int    `json:"shot_order"`
	Duration int    `json:"duration"`
	Prompt   string `json:"prompt"`
	Camera   string `json:"camera"`
	Movement string `json:"movement"`
	// LineIDs are the scene's spoken lines said in this shot, when lines were given.
	LineIDs []string `json:"spoken_line_ids,omitempty"`
}

// shotProposal accepts numeric AI timings without changing the integer timing
// contract used by saved shots, the editor and video providers.
type shotProposal struct {
	Order    int      `json:"shot_order"`
	Duration float64  `json:"duration"`
	Prompt   string   `json:"prompt"`
	Camera   string   `json:"camera"`
	Movement string   `json:"movement"`
	LineIDs  []string `json:"spoken_line_ids,omitempty"`
}

// ShotLine is a spoken line the shot planner places in a shot.
type ShotLine struct {
	ID      string  `json:"id"`
	Speaker string  `json:"speaker"`
	Text    string  `json:"text"`
	Seconds float64 `json:"seconds_to_say"`
}

// GenerateShots plans a scene's shots. With lines, each shot also says which of the
// scene's spoken lines are said in it, and is planned long enough to say them.
func (a *AgentEngine) GenerateShots(ctx context.Context, title, summary string, duration int, lines ...ShotLine) ([]ShotDraft, error) {
	if duration <= 0 {
		return nil, fmt.Errorf("scene duration must be positive")
	}
	system := fmt.Sprintf("You are a cinematographer. Break down the scene into %d to %d detailed camera shots (angles, movements, and visual prompts for video generation AI). Return shots in playback order with shot_order numbered from 1. Each shot must include a nonempty visual prompt. Use positive whole-second shot durations totaling exactly %d seconds.\n- For scenes of 4 seconds or longer, keep each shot at least 2 seconds whenever possible so movement and camera moves flow smoothly with natural follow-through instead of jarring 1-second micro-cuts.\n%s%s", min(2, duration), min(4, duration), duration, seedance.ShotRules, shotVisualLanguageRule(a.dialogueLanguage(ctx)))
	prompt := fmt.Sprintf("Scene Title: %s\nSummary: %s\nTotal Duration: %d seconds", title, summary, duration)
	if len(lines) > 0 {
		system += "\n- Spoken lines: the scene's lines are given with how many seconds each takes to say. Put each line in exactly one shot, in the given order, by listing its id in that shot's spoken_line_ids. Show the speaker of a character's line on screen in that shot. Give a shot with lines at least the seconds its lines take plus a breath (about 0.4 s between lines); never put more speech in a shot than its seconds hold. Never place a spoken line in a 1-second final shot, and ensure the final shot reserves at least 1.0-1.5 seconds of non-speaking visual follow-through and settle after the last spoken line ends (or end with a 1-2 second silent settle shot)."
		raw, _ := json.Marshal(lines)
		prompt += "\nSpoken lines (in order): " + string(raw)
	}
	var res struct {
		Shots []shotProposal `json:"shots"`
	}
	if err := a.structured(ctx, "shot_agent", system, prompt, &res); err != nil {
		return nil, err
	}
	if len(res.Shots) == 0 {
		return nil, fmt.Errorf("Text engine returned no shots")
	}
	if len(res.Shots) > duration {
		return nil, fmt.Errorf("Text engine returned more shots than fit in the scene's whole-second duration")
	}
	total := 0.0
	for i, shot := range res.Shots {
		if strings.TrimSpace(shot.Prompt) == "" {
			return nil, fmt.Errorf("Shot %d is missing its visual prompt. Generate shots again or add the shot manually in the scene studio.", i+1)
		}
		if shot.Duration <= 0 || math.IsNaN(shot.Duration) || math.IsInf(shot.Duration, 0) {
			return nil, fmt.Errorf("Shot %d has an invalid duration. Generate shots again using positive durations in seconds.", i+1)
		}
		total += shot.Duration
	}
	if math.IsInf(total, 0) {
		return nil, fmt.Errorf("Text engine returned invalid shot durations")
	}
	// Array order is the playback order. Number locally: omitted, duplicated or
	// sparse model numbering must not discard an otherwise valid shot plan.
	shots := make([]ShotDraft, len(res.Shots))
	ideal := make([]float64, len(shots))
	used := 0
	known, placed := map[string]bool{}, map[string]bool{}
	for _, l := range lines {
		known[l.ID] = true
	}
	for i, shot := range res.Shots {
		// Each known line is kept once, in the first shot that names it.
		for _, id := range shot.LineIDs {
			if known[id] && !placed[id] {
				shots[i].LineIDs = append(shots[i].LineIDs, id)
				placed[id] = true
			}
		}
	}
	for i, shot := range res.Shots {
		ideal[i] = (shot.Duration / total) * float64(duration)
		// Reserve a second for every remaining shot before accumulating, so
		// minimum durations cannot push the total past the scene or overflow.
		seconds := duration
		if ideal[i] < float64(duration) {
			seconds = max(1, int(math.Floor(ideal[i])))
		}
		seconds = min(seconds, duration-used-(len(res.Shots)-i-1))
		shots[i] = ShotDraft{Order: i + 1, Duration: seconds, Prompt: shot.Prompt, Camera: shot.Camera, Movement: shot.Movement, LineIDs: shots[i].LineIDs}
		used += seconds
	}
	// Largest-deficit rounding keeps the exact scene total, gives each shot at
	// least one second, and resolves equal remainders in original shot order.
	for used < duration {
		best := 0
		gap := math.Inf(-1)
		for i, shot := range shots {
			candidate := ideal[i] - float64(shot.Duration)
			if candidate > gap {
				best = i
				gap = candidate
			}
		}
		shots[best].Duration++
		used++
	}
	return shots, nil
}

// --- Classify Chat Intent ---

type ChatIntentResponse struct {
	CreationBrief *CreativeBrief `json:"creation_brief,omitempty"`
	AssetType     string         `json:"asset_type,omitempty"`
	Reply         string         `json:"reply"`
	Action        string         `json:"action"` // canonical action-card action, or none
	// Steps allows planning up to 8 ordered compound steps for multi-part user requests.
	Steps        []ChatActionStep `json:"steps,omitempty"`
	SceneCount   int              `json:"scene_count,omitempty"`
	SceneID      string           `json:"scene_id,omitempty"`
	AfterSceneID string           `json:"after_scene_id,omitempty"`
	AfterShotID  string           `json:"after_shot_id,omitempty"`
	ShotID       string           `json:"shot_id,omitempty"`
	ShotIDs      []string         `json:"shot_ids,omitempty"`
	MergeIDs     []string         `json:"merge_ids,omitempty"`
	CharacterID  string           `json:"character_id,omitempty"`
	// CharacterIDs names the characters generate_character_references draws; empty means
	// every character without a reference picture.
	CharacterIDs        []string `json:"character_ids,omitempty"`
	AssetID             string   `json:"asset_id,omitempty"`
	OutputID            string   `json:"output_id,omitempty"`
	ScriptID            string   `json:"script_id,omitempty"`
	EpisodeTitle        string   `json:"episode_title,omitempty"`
	OpID                string   `json:"op_id,omitempty"`
	RevisionID          string   `json:"revision_id,omitempty"`
	BatchID             string   `json:"batch_id,omitempty"`
	Operation           string   `json:"operation,omitempty"`
	EditorPanel         string   `json:"editor_panel,omitempty"`
	TargetDuration      int      `json:"target_duration,omitempty"`
	TargetLanguage      string   `json:"target_language,omitempty"`
	CompositionRevision string   `json:"composition_revision,omitempty"`
	AllowSpeechEdits    *bool    `json:"allow_speech_edits,omitempty"`
	SteeringNote        string   `json:"steering_note,omitempty"`
	PauseAfterStage     *bool    `json:"pause_after_stage,omitempty"`
	SkipSceneIDs        []string `json:"skip_scene_ids,omitempty"`
	SkipSteps           []string `json:"skip_steps,omitempty"`
	// UserLanguage is the ISO 639-1 code of the language the user writes in.
	UserLanguage      string              `json:"user_language,omitempty"`
	CharacterChanges  *CharacterChanges   `json:"character_changes,omitempty"`
	AssetChanges      *AssetChanges       `json:"asset_changes,omitempty"`
	AssetReview       *AssetReviewChanges `json:"asset_review,omitempty"`
	SceneChanges      *SceneChanges       `json:"scene_changes,omitempty"`
	ProductionChanges *ProductionChanges  `json:"production_changes,omitempty"`
	ShotChanges       *ShotChanges        `json:"shot_changes,omitempty"`
	SpokenLinesOp     *SpokenLinesOp      `json:"spoken_lines_op,omitempty"`
	VoiceChanges      *VoiceChanges       `json:"voice_changes,omitempty"`
	StyleChanges      *StyleChanges       `json:"style_changes,omitempty"`
	SettingsChanges   *SettingsChanges    `json:"settings_changes,omitempty"`
	BrandChanges      *BrandChanges       `json:"brand_changes,omitempty"`
	ShotDetails       *ShotDetails        `json:"shot_details,omitempty"`
	// EpisodeNumber names the episode a finish_video or render_scenes request is about (0 = newest).
	EpisodeNumber int `json:"episode_number,omitempty"`
	// SceneIDs names the scenes render_scenes makes; empty means every scene of the
	// episode that has no video yet.
	SceneIDs []string `json:"scene_ids,omitempty"`
	// JobID is the waiting video request check_video, stop_waiting, or cancel_render_job settles.
	JobID string `json:"job_id,omitempty"`
	// SwitchTo names the video service switch_video_service moves to: an id from
	// video_service.can_switch_to, or "cheapest".
	SwitchTo string `json:"switch_to,omitempty"`
	// SoundMode is what set_sound_mode sets: "together" or "voice_first".
	SoundMode string `json:"sound_mode,omitempty"`
	// Music is the music direction set_music saves on an episode ("none" removes it).
	Music string `json:"music,omitempty"`
	// NextEpisode marks a new story that continues this project's series.
	NextEpisode bool `json:"next_episode,omitempty"`
	// Instruction is the planner's own complete direction for the button it offers.
	Instruction string `json:"instruction,omitempty"`
	// EditCurrent says whether a storyboard action edits the scene's existing opening image
	// via image-to-image (true) or draws a fresh one from scratch (false).
	EditCurrent *bool `json:"edit_current,omitempty"`
	// Decision says whether the planner acts, asks or only informs, with the
	// assumptions it made. The server validates it (internal/api/chat_decision.go).
	Decision *ChatDecision `json:"decision,omitempty"`
	// Remember is what the planner wants kept in the project's decision log.
	Remember []RememberItem `json:"remember,omitempty"`
	// UI is an optional small A2UI interface (basic-catalog components) for a question,
	// choice or comparison. The server checks it against an allowlist (internal/api/a2ui_catalog.go).
	UI json.RawMessage `json:"ui,omitempty"`
}

// ChatActionStep is one ordered step in a compound multi-step plan (steps[]).
// Earlier newly created entities can be referenced in later steps using "$step_0.id".
type ChatActionStep struct {
	Action              string              `json:"action"`
	Summary             string              `json:"summary,omitempty"`
	SceneID             string              `json:"scene_id,omitempty"`
	AfterSceneID        string              `json:"after_scene_id,omitempty"`
	AfterShotID         string              `json:"after_shot_id,omitempty"`
	SceneIDs            []string            `json:"scene_ids,omitempty"`
	ShotID              string              `json:"shot_id,omitempty"`
	ShotIDs             []string            `json:"shot_ids,omitempty"`
	MergeIDs            []string            `json:"merge_ids,omitempty"`
	CharacterID         string              `json:"character_id,omitempty"`
	CharacterIDs        []string            `json:"character_ids,omitempty"`
	AssetID             string              `json:"asset_id,omitempty"`
	AssetType           string              `json:"asset_type,omitempty"`
	OutputID            string              `json:"output_id,omitempty"`
	ScriptID            string              `json:"script_id,omitempty"`
	EpisodeNumber       int                 `json:"episode_number,omitempty"`
	EpisodeTitle        string              `json:"episode_title,omitempty"`
	SceneCount          int                 `json:"scene_count,omitempty"`
	Operation           string              `json:"operation,omitempty"`
	JobID               string              `json:"job_id,omitempty"`
	OpID                string              `json:"op_id,omitempty"`
	RevisionID          string              `json:"revision_id,omitempty"`
	BatchID             string              `json:"batch_id,omitempty"`
	SwitchTo            string              `json:"switch_to,omitempty"`
	SoundMode           string              `json:"sound_mode,omitempty"`
	Music               string              `json:"music,omitempty"`
	EditorPanel         string              `json:"editor_panel,omitempty"`
	TargetDuration      int                 `json:"target_duration,omitempty"`
	TargetLanguage      string              `json:"target_language,omitempty"`
	CompositionRevision string              `json:"composition_revision,omitempty"`
	AllowSpeechEdits    *bool               `json:"allow_speech_edits,omitempty"`
	SteeringNote        string              `json:"steering_note,omitempty"`
	PauseAfterStage     *bool               `json:"pause_after_stage,omitempty"`
	SkipSceneIDs        []string            `json:"skip_scene_ids,omitempty"`
	SkipSteps           []string            `json:"skip_steps,omitempty"`
	Instruction         string              `json:"instruction,omitempty"`
	EditCurrent         *bool               `json:"edit_current,omitempty"`
	CharacterChanges    *CharacterChanges   `json:"character_changes,omitempty"`
	AssetChanges        *AssetChanges       `json:"asset_changes,omitempty"`
	AssetReview         *AssetReviewChanges `json:"asset_review,omitempty"`
	SceneChanges        *SceneChanges       `json:"scene_changes,omitempty"`
	ProductionChanges   *ProductionChanges  `json:"production_changes,omitempty"`
	ShotChanges         *ShotChanges        `json:"shot_changes,omitempty"`
	SpokenLinesOp       *SpokenLinesOp      `json:"spoken_lines_op,omitempty"`
	VoiceChanges        *VoiceChanges       `json:"voice_changes,omitempty"`
	StyleChanges        *StyleChanges       `json:"style_changes,omitempty"`
	SettingsChanges     *SettingsChanges    `json:"settings_changes,omitempty"`
	BrandChanges        *BrandChanges       `json:"brand_changes,omitempty"`
	ShotDetails         *ShotDetails        `json:"shot_details,omitempty"`
}

// ChatDecision is the planner's ask-or-decide choice for one turn.
type ChatDecision struct {
	// Mode is "act" (go ahead with the action), "ask" (one question the user must
	// answer first) or "inform" (an answer, no step to take).
	Mode string `json:"mode"`
	// Assumptions are the choices made without asking, each one short line.
	Assumptions []string `json:"assumptions,omitempty"`
	// Question and Options are set only to ask; options become quick replies.
	Question string           `json:"question,omitempty"`
	Options  []DecisionOption `json:"options,omitempty"`
	// Reason is why asking is needed: "missing_input", "expensive", "options",
	// "confirm_plan" or "destructive".
	Reason string `json:"reason,omitempty"`
	// Key is the decision-log key the answer settles, such as "aspect_ratio".
	Key string `json:"key,omitempty"`
}

// DecisionOption is one quick reply to a question: Label is shown, Value is sent.
type DecisionOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// RememberItem is one decision-log entry the planner asks to keep.
type RememberItem struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// CharacterChanges is the full rewritten text of each saved character field the user wants changed.
type CharacterChanges struct {
	Name              string   `json:"name,omitempty"`
	Appearance        string   `json:"appearance,omitempty"`
	Description       string   `json:"description,omitempty"`
	Personality       string   `json:"personality,omitempty"`
	VisualRules       []string `json:"visual_rules,omitempty"`
	VoiceRules        []string `json:"voice_rules,omitempty"`
	SampleDialogue    string   `json:"sample_dialogue,omitempty"`
	ReferenceAssetIDs []string `json:"reference_asset_ids,omitempty"`
}

// SceneChanges holds direct metadata and brief edits for update_scene.
type SceneChanges struct {
	Title            string `json:"title,omitempty"`
	Summary          string `json:"summary,omitempty"`
	Duration         int    `json:"duration,omitempty"`
	AspectRatio      string `json:"aspect_ratio,omitempty"`
	ScriptID         string `json:"script_id,omitempty"`
	Resolution       string `json:"resolution,omitempty"`
	Language         string `json:"language,omitempty"`
	ConversationMode string `json:"conversation_mode,omitempty"`
	StylePresetID    string `json:"style_preset_id,omitempty"`
	StylePrompt      string `json:"style_prompt,omitempty"`
}

// ProductionChanges holds per-scene production controls for update_scene_production.
type ProductionChanges struct {
	VideoInput      string            `json:"video_input,omitempty"`    // "first_frame" | "references" | ""
	Transition      string            `json:"transition,omitempty"`     // "auto" | "last_frame" | "storyboard"
	EndTransition   string            `json:"end_transition,omitempty"` // "open" | "next_storyboard" | "asset"
	EndFrameAssetID string            `json:"end_frame_asset_id,omitempty"`
	AudioMode       string            `json:"audio_mode,omitempty"` // "native" | "silent"
	Strategy        string            `json:"strategy,omitempty"`   // "auto" | "shots"
	MusicPrompt     string            `json:"music_prompt,omitempty"`
	DialogueShots   map[string]string `json:"dialogue_shots,omitempty"`
}

// ShotChanges holds direct shot field edits for update_shot.
type ShotChanges struct {
	Prompt            string `json:"prompt,omitempty"`
	Duration          int    `json:"duration,omitempty"`
	Camera            string `json:"camera,omitempty"`
	Movement          string `json:"movement,omitempty"`
	SyncSceneDuration *bool  `json:"sync_scene_duration,omitempty"`
}

// SpokenLineInput represents one line item for update_spoken_lines.
type SpokenLineInput struct {
	ID          string   `json:"id,omitempty"`
	CharacterID string   `json:"character_id,omitempty"`
	Language    string   `json:"language,omitempty"`
	Text        string   `json:"text,omitempty"`
	Visible     *bool    `json:"visible,omitempty"`
	ShotID      string   `json:"shot_id,omitempty"`
	StartHint   *float64 `json:"start_hint,omitempty"`
}

// SpokenLinesOp modifies spoken dialogue lines on a scene without losing unrelated lines.
type SpokenLinesOp struct {
	Mode    string            `json:"mode"` // "replace" | "add" | "update" | "delete" | "reorder" | "fit_duration"
	Lines   []SpokenLineInput `json:"lines,omitempty"`
	LineIDs []string          `json:"line_ids,omitempty"`
}

// VoiceChanges assigns character voices or toggles project voice preferences.
type VoiceChanges struct {
	CharacterID     string `json:"character_id,omitempty"`
	Provider        string `json:"provider,omitempty"`
	Model           string `json:"model,omitempty"`
	VoiceID         string `json:"voice_id,omitempty"`
	Approved        *bool  `json:"approved,omitempty"`
	VoiceAutoLock   *bool  `json:"voice_auto_lock,omitempty"`
	PrimaryProvider string `json:"primary_provider,omitempty"`
}

// StyleChanges edits the project StyleGuide and optionally propagates to scenes.
type StyleChanges struct {
	Name              string `json:"name,omitempty"`
	StylePrompt       string `json:"style_prompt,omitempty"`
	Palette           string `json:"palette,omitempty"`
	Lighting          string `json:"lighting,omitempty"`
	Audience          string `json:"audience,omitempty"`
	Tone              string `json:"tone,omitempty"`
	PropagateToScenes *bool  `json:"propagate_to_scenes,omitempty"`
}

// SettingsChanges edits project/app generation defaults and self-check mode.
type SettingsChanges struct {
	SelfCheckMode        string `json:"self_check_mode,omitempty"` // "balanced" | "strict" | "off"
	DefaultAspectRatio   string `json:"default_aspect_ratio,omitempty"`
	DefaultSceneDuration int    `json:"default_scene_duration,omitempty"`
	DialogueLanguage     string `json:"dialogue_language,omitempty"`
	ImageProvider        string `json:"image_provider,omitempty"`
	ImageModel           string `json:"image_model,omitempty"`
}

// AssetReviewChanges holds review state, locked traits, and replacement flags for review_asset/update_asset/regenerate_asset.
type AssetReviewChanges struct {
	Status          string            `json:"status,omitempty"` // "approved" | "rejected" | "ready"
	LockedTraits    map[string]string `json:"locked_traits,omitempty"`
	ReplaceInScenes *bool             `json:"replace_in_scenes,omitempty"`
}

// BrandChanges updates studio branding defaults.
type BrandChanges struct {
	Name        string `json:"name,omitempty"`
	Color       string `json:"color,omitempty"`
	Font        string `json:"font,omitempty"`
	LogoAssetID string `json:"logo_asset_id,omitempty"`
}

// AssetChanges holds editable metadata fields for update_asset.
type AssetChanges struct {
	Name        string `json:"name,omitempty"`
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
}

// ShotDetails carries optional timing and camera metadata for create_shot.
type ShotDetails struct {
	Duration int    `json:"duration,omitempty"`
	Camera   string `json:"camera,omitempty"`
	Movement string `json:"movement,omitempty"`
}

// chatSystemPrompt is the assistant's standing instructions, kept in its own file so
// changes to it can be read and reviewed.
//
//go:embed chat_prompt.md
var chatSystemPrompt string

func (a *AgentEngine) Chat(ctx context.Context, message string, history []map[string]string, projectContext ...string) (*ChatIntentResponse, error) {
	system := chatSystemPrompt

	system += "\n\n" + StudioRecovery
	historyBytes, _ := json.Marshal(history)
	prompt := fmt.Sprintf("Conversation history: %s\nUser message: %s\nProject context: %s", string(historyBytes), message, strings.Join(projectContext, "\n"))

	var res ChatIntentResponse
	err := a.structured(ctx, "intent_agent", system, prompt, &res)
	if err != nil {
		return nil, err
	}

	return &res, nil
}

// --- Fit Script To Shots ---

// FitShot is one shot a scene's spoken lines are fitted to.
type FitShot struct {
	Number  int    `json:"shot"`
	Seconds int    `json:"seconds"`
	Action  string `json:"what_happens"`
	// Target is how much speech the shot should hold ("8-10 characters"); Most is the
	// most it holds at all.
	Target string `json:"target_length"`
	Most   string `json:"holds_at_most"`
}

// FitLine is a spoken line as it is now, with the shot it is in and how long it takes.
type FitLine struct {
	ID          string  `json:"id"`
	CharacterID string  `json:"character_id"`
	Speaker     string  `json:"speaker"`
	Text        string  `json:"text"`
	Shot        int     `json:"shot"`
	Seconds     float64 `json:"seconds_to_say"`
}

// FittedLine is a rewritten line and the shot it is spoken in, counted from 1.
type FittedLine struct {
	ID          string `json:"id"`
	CharacterID string `json:"character_id"`
	Text        string `json:"text"`
	Shot        int    `json:"shot"`
}

// FitScript rewrites only a scene's spoken lines so each shot's lines fill most of its
// seconds and never more. One turn; the caller checks the answer.
func (a *AgentEngine) FitScript(ctx context.Context, title, summary, language string, shots []FitShot, lines []FitLine, speakers map[string]string) ([]FittedLine, error) {
	totalSeconds := 0
	for _, sh := range shots {
		totalSeconds += sh.Seconds
	}
	tail := speech.TailBuffer(float64(totalSeconds))
	system := fmt.Sprintf(`You fit a scene's spoken script to its shots. Rewrite ONLY the spoken lines; the shots, their seconds and what happens in them stay as they are.
- Each shot's lines together should take 70-90%% of the shot's seconds at a calm pace (its target_length) and must never take more than holds_at_most. A shot may stay silent when the story wants a pause, but the scene as a whole should be spoken through most of its time; add words or a short line where a shot is nearly empty.
- Reserve at least %.1f seconds free of speech at the end of the final shot (end_buffer_seconds) so the last spoken line completes cleanly before cutting to the next scene.
- Keep the language (%s), who speaks, the meaning and the order of the story. You may shorten, lengthen, split a line in two (the new part gets a new id: the old id with "_b"), merge two lines of the same speaker, or move a line to a neighbouring shot.
- Use only the speakers given (character_id; empty for the narrator). Never add a speaker.
- Lines are said one at a time, with a breath between them. Keep each line to one breath.
Return JSON {"lines": [{"id": "...", "character_id": "...", "text": "...", "shot": <number from 1>}]} in speaking order.`, tail, language)
	facts := map[string]any{"scene": title, "summary": summary, "language": language, "end_buffer_seconds": tail, "speakers": speakers, "shots": shots, "lines": lines}
	return a.rewriteLines(ctx, "script_fit_agent", system, facts, shots, lines, speakers)
}

// RepairScript rewrites the spoken lines of one clip the speech check flagged (cut off,
// words changed, lines missing) shorter and simpler, so the video model can say them
// whole: heard are the check's findings in words. Only these lines are given; each
// stays with its speaker and in its shot. One turn; the caller checks the answer.
func (a *AgentEngine) RepairScript(ctx context.Context, title, summary, language string, shots []FitShot, lines []FitLine, speakers map[string]string, heard []string) ([]FittedLine, error) {
	totalSeconds := 0
	for _, sh := range shots {
		totalSeconds += sh.Seconds
	}
	tail := speech.TailBuffer(float64(totalSeconds))
	system := fmt.Sprintf(`A video clip was made from these spoken lines, and listening to it showed the video model could not say them as written (see what_was_heard). Rewrite ONLY these lines SHORTER and SIMPLER so they are easy to say whole in the time.
- Each shot's lines together should take 60-75%% of the shot's seconds at a calm pace (its target_length) and must never take more than holds_at_most. Every line must come out shorter than it is now.
- Reserve at least %.1f seconds free of speech at the end of the final shot (end_buffer_seconds) so the final sentence finishes cleanly before the clip ends.
- Keep the language (%s), the meaning, the order, who speaks each line and the shot each line is in. Use plain everyday words, no lists, no names the video model could stumble on. Do not add, merge or split lines; keep every id.
- Use only the speakers given (character_id; empty for the narrator). Never add a speaker.
Return JSON {"lines": [{"id": "...", "character_id": "...", "text": "...", "shot": <number from 1>}]} in speaking order.`, tail, language)
	facts := map[string]any{"scene": title, "summary": summary, "language": language, "end_buffer_seconds": tail, "speakers": speakers, "shots": shots, "lines": lines, "what_was_heard": heard}
	return a.rewriteLines(ctx, "speech_repair_agent", system, facts, shots, lines, speakers)
}

// rewriteLines asks the writer once and checks every line has text, a known speaker
// and a shot the scene has.
func (a *AgentEngine) rewriteLines(ctx context.Context, name, system string, facts map[string]any, shots []FitShot, lines []FitLine, speakers map[string]string) ([]FittedLine, error) {
	raw, _ := json.Marshal(facts)
	var res struct {
		Lines []FittedLine `json:"lines"`
	}
	if err := a.structured(ctx, name, system, string(raw), &res); err != nil {
		return nil, err
	}
	if len(res.Lines) == 0 && len(lines) > 0 {
		return nil, fmt.Errorf("the writer returned no spoken lines")
	}
	for i, l := range res.Lines {
		if strings.TrimSpace(l.Text) == "" {
			return nil, fmt.Errorf("line %d came back empty", i+1)
		}
		if _, ok := speakers[l.CharacterID]; !ok {
			return nil, fmt.Errorf("line %d is given to a speaker who is not in the scene", i+1)
		}
		if l.Shot < 1 || l.Shot > len(shots) {
			return nil, fmt.Errorf("line %d is placed in shot %d, which the scene does not have", i+1, l.Shot)
		}
	}
	return res.Lines, nil
}
