package seedance

import (
	"embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The BytePlus prompt guides for the Seedance 2.0 and 2.5 series, kept as a playbook:
// a short index that always applies, and one section per topic. A clip's writer is
// given the index and only the sections that clip needs, so it applies the guidance in
// full without wading through parts that do not concern it.
//
//go:embed guide/*.md
var guide embed.FS

func section(name string) string {
	text, err := guide.ReadFile("guide/" + name + ".md")
	if err != nil {
		panic("seedance: missing guide section " + name)
	}
	body := strings.TrimSpace(string(text))
	// A leading HTML comment records the section's source and date checked; the
	// writer does not need it.
	if strings.HasPrefix(body, "<!--") {
		if end := strings.Index(body, "-->"); end >= 0 {
			body = strings.TrimSpace(body[end+3:])
		}
	}
	return body
}

// Sections names the playbook sections a clip's writer reads, in reading order.
func Sections(c Clip) []string {
	series := "2.0"
	if c.timed() {
		series = "2.5"
	}
	names := []string{"index"}
	if c.dialect() != dialectSeedance {
		if len(c.References) > 0 {
			// Non-Seedance models describe reference images naturally and reject Seedance @Image tags.
			names = append(names, "shots-"+series, "action", "camera")
		} else {
			names = append(names, "first-frame", "shots-"+series, "action", "camera")
		}
	} else {
		frame := "first-frame"
		if len(c.References) > 0 {
			frame = "references"
		}
		names = append(names, "bindings", frame, "shots-"+series, "action", "camera")
	}
	if c.omni() {
		names = append(names, "omni-visual")
	}
	if c.Audio == Native {
		if c.speaks() && c.omni() {
			names = append(names, "speech-omni")
		} else if c.speaks() {
			names = append(names, "speech-"+series)
		}
		names = append(names, "music-"+series)
	}
	return append(names, "constraints", "example-"+series)
}

func (c Clip) speaks() bool {
	for _, l := range c.Lines {
		if strings.TrimSpace(l.Text) != "" {
			return true
		}
	}
	return false
}

func (c Clip) taskInstruction() string {
	tail := c.TailBuffer
	if tail <= 0 {
		tail = 1.2
	}
	if c.chineseModel() {
		tagLine := "- `@Image 1`/`@Audio 1` 标签一字不差；台词保持原语言原文且仅出现一次。\n"
		shotSpec := `按顺序标注“镜头1：”“镜头2：”（遵循指南不写秒数/时间戳），台词原样放进 {...}。`
		if c.timed() {
			shotSpec = `按顺序标注连续时间轴“镜头1 (0-Ns)：”“镜头2 (N-Ms)：”（与秒数一致、无断档），台词原样放进 "..." 并标明说话人。`
		} else if c.generic() {
			tagLine = "- 用自然语言指代人物与参考图（切勿使用 `@Image` 或 `@Audio` 标签）；台词保持原语言原文并放入双引号，仅出现一次。\n"
			shotSpec = `按顺序标注“镜头1：”“镜头2：”，台词原样放进 "..." 并标明说话人。`
		}
		constraint := "结尾写中文约束：无字幕，无文字，无Logo，无水印；面部稳定流畅无闪烁。"
		if c.AllowBrandText {
			constraint = "结尾写中文约束：无字幕，无水印；面部稳定流畅无闪烁。"
		}
		if c.Audio != Native {
			constraint += "写明：无音频，纯画面。"
		} else if c.Music == "" {
			constraint += "写明：无背景音乐，仅人声、环境音与动作音效。"
		}
		tailRule := "动作在片尾前自然收尾并留出简短定格缓冲，绝不在动作中途生硬截断。"
		if c.Audio == Native && c.speaks() {
			tailRule = fmt.Sprintf("台词必须在片尾前至少%s秒自然说完，片尾留出简短无台词的动作收尾与画面平稳过渡缓冲，绝不在句中或动作中途生硬截断。", seconds(tail))
		}
		directorTitle := "Seedance 电影导演"
		if c.generic() {
			directorTitle = "AI 电影导演"
		}
		return "\n\n# Your task\n" +
			"你是" + directorTitle + "，请严格依据 facts 用极具电影实拍质感的**简体中文**撰写电影级中文分镜提示词，忠实保留全部剧情、角色、动作、运镜与音效：\n" +
			tagLine +
			"- 按题材匹配动能：神话/武侠/空战史诗用地道中文大片视听词（电影级实拍质感、腾云驾雾、神光威压、凌空高速跟拍、气浪冲击波、体积光），每镜一条清晰运动轨迹；" + tailRule + "\n" +
			"- " + shotSpec + "\n" +
			"- 画风与角色外貌各只写一次，总长控制在 3000 字符内。" + constraint + "\n" +
			`返回 JSON：{"prompt": "..."}。`
	}
	speechEndRule := ""
	if c.Audio == Native && c.speaks() {
		speechEndRule = fmt.Sprintf(" All spoken lines must finish at least %ss before the clip ends, leaving a quiet settle beat.", seconds(tail))
	}
	return "\n\n# Your task\nWrite one prompt for the clip in the facts. Use every shot in order (\"Shot 1\", \"Shot 2\", ...), adding specific movement, physical emotion, one camera move, sound, and smooth settle follow-through (for epic/aerial battles, sweeping momentum, scale, rim light, and cloud-parallax along one readable path per shot), keeping what happens, who is in it and where." + speechEndRule + " Write in English; keep spoken lines verbatim in their own language. Say look/cast once, keep under 3,000 characters, return JSON: {\"prompt\": \"...\"}."
}

// Brief is what the AI prompt writer is asked: the playbook for this clip, and the
// facts of the clip with a plain draft to improve on.
func Brief(c Clip) (system, facts string) {
	parts := []string{}
	for _, name := range Sections(c) {
		parts = append(parts, section(name))
	}
	system = strings.Join(parts, "\n\n") + c.taskInstruction()

	type line struct {
		Speaker  string `json:"speaker"`
		Text     string `json:"text"`
		Language string `json:"language,omitempty"`
		// At is when the line is said in the clip (Gemini Omni only), from the speech budget.
		At string `json:"at,omitempty"`
	}
	type shot struct {
		Number  int    `json:"number"`
		Seconds int    `json:"seconds,omitempty"`
		Framing string `json:"framing,omitempty"`
		Move    string `json:"camera_move,omitempty"`
		Action  string `json:"what_happens"`
		Lines   []line `json:"spoken_here,omitempty"`
	}
	speech := "nobody speaks"
	if c.Audio != Native {
		speech = "no audio at all"
	} else if c.speaks() && c.Narration {
		speech = "an unseen narrator tells it; nobody on screen speaks"
	} else if c.speaks() {
		speech = "the characters talk to each other on screen"
	}
	doc := map[string]any{
		"model": c.Family, "look": c.Style, "summary": c.Summary, "mood": c.Tone, "speech": speech, "language": c.Language,
		"music": c.Music, "cast": c.Cast, "connected_places_and_props": c.Things, "first_frame": "a storyboard picture of the opening is sent as the first frame",
		"ending_settle": "complete the final movement smoothly and hold a brief natural visual settle beat before the clip ends so it never cuts mid-action",
		"draft":         Compose(c),
	}
	if c.Audio == Native && c.speaks() {
		tail := c.TailBuffer
		if tail <= 0 {
			tail = 1.2
		}
		doc["end_buffer"] = fmt.Sprintf("all spoken lines must finish completely at least %ss before the clip ends, leaving a clean non-speaking settle beat at the tail", seconds(tail))
	}
	if len(c.References) > 0 {
		pictures := []map[string]any{}
		for i, ref := range c.References {
			if c.dialect() != dialectSeedance {
				pictures = append(pictures, map[string]any{
					"image_index":     i + 1,
					"order":           ordinal(i),
					"shows":           ref.Kind,
					"name":            ref.Name,
					"reference_sheet": ref.Sheet,
					"binding_rule":    fmt.Sprintf("describe naturally as the %s reference image and name it %s; never use @Image tags", ordinal(i), ref.Name),
				})
			} else {
				pictures = append(pictures, map[string]any{"tag": Tag(i), "shows": ref.Kind, "name": ref.Name, "reference_sheet": ref.Sheet})
			}
		}
		delete(doc, "first_frame")
		doc["reference_pictures"] = pictures
	} else if c.ChainedFrom != "" {
		doc["first_frame"] = fmt.Sprintf("the exact final frame of the previous scene (%s) is sent as the first frame; continue seamlessly from it in continuous motion with no jump cut or pose reset", c.ChainedFrom)
	}
	if c.EndFrame != "" {
		doc["last_frame"] = fmt.Sprintf("the provided closing frame (%s) is sent as the last frame; land smoothly and continuously on its exact framing, lighting, and positions", c.EndFrame)
	}
	if c.VisualCorrection != "" {
		doc["visual_fix_from_review"] = strings.TrimSpace(c.VisualCorrection)
	}
	if len(c.Voices) > 0 {
		if c.generic() {
			voices := []map[string]any{}
			for _, name := range c.Voices {
				voices = append(voices, map[string]any{"character": name, "instruction": "keep character voice natural and consistent without @Audio tags"})
			}
			doc["character_voices"] = voices
		} else {
			voices := []map[string]any{}
			for i, name := range c.Voices {
				voices = append(voices, map[string]any{"tag": VoiceTag(i), "is_the_voice_of": name})
			}
			doc["voice_recordings_sent_name_each_by_its_tag"] = voices
		}
	}
	if c.VoiceTrack {
		if c.generic() {
			doc["dialogue_track"] = "A finished dialogue track is provided; describe natural lip-sync timing without @Audio tags."
		} else {
			doc["dialogue_track"] = VoiceTrackRule + " Say this in the prompt, naming @Audio 1."
		}
	}
	if c.Audio == Native && c.Music == "" {
		doc["music"] = "none"
		if c.MusicInEdit {
			doc["music"] = "none in this clip: one music track is laid under the whole film in the edit, so the clip has voices, ambience and action sounds only; say there is no music"
		}
	}
	if c.Audio == Native {
		doc["ambience"] = c.ambience() + " (the scene's steady background sound: keep it the same in every shot, under the voices)"
	}
	shots, loose := []shot{}, []line{}
	for i, s := range c.Shots {
		shots = append(shots, shot{Number: i + 1, Seconds: s.Seconds, Framing: s.Framing, Move: s.Move, Action: s.Action})
	}
	for _, l := range c.Lines {
		if strings.TrimSpace(l.Text) == "" || c.Audio != Native {
			continue
		}
		who := l.Speaker
		if who == "" {
			who = "Narrator"
		}
		said := line{Speaker: who, Text: SpokenText(l.Text), Language: l.Language}
		if c.omni() && l.Until > l.At {
			said.At = fmt.Sprintf("%s-%ss", seconds(l.At), seconds(l.Until))
		}
		if l.Shot >= 1 && l.Shot <= len(shots) {
			shots[l.Shot-1].Lines = append(shots[l.Shot-1].Lines, said)
		} else {
			loose = append(loose, said)
		}
	}
	doc["shots"] = shots
	if len(loose) > 0 {
		doc["spoken_lines_to_place_in_the_shot_they_fit"] = loose
	}
	raw, _ := json.MarshalIndent(doc, "", " ")
	return system, string(raw)
}

var (
	// imageTagsRe finds mentions of numbered pictures ("@Image 2", "@image2", "Image 2").
	imageTagsRe = regexp.MustCompile(`(?i)@?\bimage ?([0-9]+)\b`)
	// atImageTagRe specifically catches @Image N tags which Gemini Omni should never receive.
	atImageTagRe = regexp.MustCompile(`(?i)@image ?([0-9]+)\b`)
	// audioTagsRe finds mentions of numbered voice recordings ("@Audio 1").
	audioTagsRe = regexp.MustCompile(`(?i)@audio ?([0-9]+)\b`)
	// shotLabelsRe finds numbered English ("Shot 1") or Chinese ("镜头1", "分镜 1") shot headers.
	shotLabelsRe  = regexp.MustCompile(`(?i)(?:\bshot|镜头|分镜)\s*([0-9]+)\b`)
	noSubtitleZHR = regexp.MustCompile(`(?:无|没有|不要|不含|不生成|禁止|去除|避免).{0,6}字幕`)
	noMusicZHR    = regexp.MustCompile(`(?:无|没有|不要|不含|不加|禁止|避免).{0,6}(?:背景音乐|配乐|音乐|bgm|BGM)`)
	noAudioZHR    = regexp.MustCompile(`(?:无|没有|不要|不含|禁止).{0,4}(?:音频|声音)|纯画面无声|静音`)
	internalID    = regexp.MustCompile(`\b(char|asset|scene|shot|project|job|script|output)_[0-9a-f]{6,}\b`)
)

func hasTag(re *regexp.Regexp, prompt string, n int) bool {
	want := strconv.Itoa(n)
	for _, m := range re.FindAllStringSubmatch(prompt, -1) {
		if m[1] == want {
			return true
		}
	}
	return false
}

func hasNoSubtitles(lower, prompt string) bool {
	return strings.Contains(lower, "subtitle") || noSubtitleZHR.MatchString(prompt)
}

func hasNoMusic(lower, prompt string) bool {
	return strings.Contains(lower, "no bgm") ||
		strings.Contains(lower, "no music") ||
		strings.Contains(lower, "no background music") ||
		noMusicZHR.MatchString(prompt)
}

func hasNoAudio(lower, prompt string) bool {
	return strings.Contains(lower, "no audio") || noAudioZHR.MatchString(prompt)
}

// Check says whether a written prompt may be sent for this clip. It guards the facts
// the writer must not change; how well the prompt is directed is the writer's job.
func Check(c Clip, prompt string) error {
	prompt = strings.TrimSpace(prompt)
	lower := strings.ToLower(prompt)
	switch {
	case prompt == "":
		return fmt.Errorf("empty prompt")
	case utf8.RuneCountInString(prompt) > 4000:
		return fmt.Errorf("prompt is %d characters; the guides ask for concise prompts", utf8.RuneCountInString(prompt))
	case internalID.MatchString(prompt) || strings.Contains(prompt, `{"`):
		return fmt.Errorf("prompt contains internal ids or raw data")
	case !hasNoSubtitles(lower, prompt):
		return fmt.Errorf("prompt does not rule out subtitles")
	}
	for i := range c.Shots {
		if !hasTag(shotLabelsRe, prompt, i+1) {
			return fmt.Errorf("shot %d is missing", i+1)
		}
	}
	if hasTag(shotLabelsRe, prompt, len(c.Shots)+1) {
		return fmt.Errorf("prompt has more shots than the scene")
	}
	if c.dialect() != dialectSeedance {
		if atImageTagRe.MatchString(prompt) {
			if c.omni() {
				return fmt.Errorf("Gemini Omni prompts should describe reference images naturally instead of using @Image tags")
			}
			return fmt.Errorf("generic video prompts should describe reference images naturally instead of using @Image tags")
		}
		for _, ref := range c.References {
			if name := strings.TrimSpace(ref.Name); name != "" && !strings.Contains(lower, strings.ToLower(name)) {
				return fmt.Errorf("reference %s %q is never named", ref.Kind, ref.Name)
			}
		}
	} else {
		for i := range c.References {
			if !hasTag(imageTagsRe, prompt, i+1) {
				return fmt.Errorf("reference picture %s is never named", Tag(i))
			}
		}
		if hasTag(imageTagsRe, prompt, len(c.References)+1) {
			return fmt.Errorf("prompt names a picture past the %d that are sent", len(c.References))
		}
	}
	if c.generic() {
		if audioTagsRe.MatchString(prompt) {
			return fmt.Errorf("generic video prompts should not use @Audio tags")
		}
	} else {
		for i := range c.Voices {
			if !hasTag(audioTagsRe, prompt, i+1) {
				return fmt.Errorf("voice recording %s is never named", VoiceTag(i))
			}
		}
		sent := len(c.Voices)
		if c.VoiceTrack {
			sent = 1
			if !hasTag(audioTagsRe, prompt, 1) {
				return fmt.Errorf("the dialogue track @Audio 1 is never named")
			}
		}
		if hasTag(audioTagsRe, prompt, sent+1) {
			return fmt.Errorf("prompt names a voice recording past the %d that are sent", sent)
		}
	}
	for _, l := range c.Lines {
		text := SpokenText(strings.TrimSpace(l.Text))
		if text == "" {
			continue
		}
		if n := countSpokenOccurrences(prompt, text); c.Audio == Native && n != 1 {
			return fmt.Errorf("spoken line %q appears %d times; it must appear exactly once, word for word", text, n)
		} else if c.Audio != Native && n != 0 {
			return fmt.Errorf("a spoken line appears in a silent clip")
		}
	}
	noMusic := hasNoMusic(lower, prompt)
	switch {
	case c.Audio != Native && !hasNoAudio(lower, prompt):
		return fmt.Errorf("a silent clip must say there is no audio")
	case c.Audio == Native && c.Music == "" && !noMusic:
		return fmt.Errorf("no music was asked for, and the prompt does not rule it out")
	case c.Audio == Native && c.Music != "" && noMusic:
		return fmt.Errorf("music was asked for, and the prompt rules it out")
	}
	return nil
}

func countSpokenOccurrences(prompt, text string) int {
	if utf8.RuneCountInString(text) >= 6 {
		return strings.Count(prompt, text)
	}
	delimited := 0
	for _, wrapped := range []string{"{" + text + "}", `"` + text + `"`, "“" + text + "”"} {
		delimited += strings.Count(prompt, wrapped)
	}
	return delimited
}
