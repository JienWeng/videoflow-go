package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"unicode"

	"videoflow-go/internal/db"
	"videoflow-go/internal/models"
	"videoflow-go/internal/providers"
)

const voiceAutoLockSetting = "voice_auto_lock"

// autoSpeechVoiceLister is replaced in unit tests to avoid external HTTP calls.
var autoSpeechVoiceLister = providers.ListSpeechVoices

func (s *Server) voiceAutoLock() bool {
	return s.routes().Setting(voiceAutoLockSetting, "false") == "true"
}

func (s *Server) setVoiceAutoLock(enabled bool) error {
	val := "false"
	if enabled {
		val = "true"
	}
	return s.database.SetAppSetting(voiceAutoLockSetting, string(voiceJSON(val)))
}

func (s *Server) usableVoiceProvider() string {
	candidates := []string{s.primaryVoiceProvider(), "fish", "gemini", "elevenlabs"}
	seen := map[string]bool{}
	for _, p := range candidates {
		if p == "" || seen[p] || !speechProvider(p) {
			continue
		}
		seen[p] = true
		key, _, _, err := s.routes().Credentials(p)
		if err != nil || strings.TrimSpace(key) == "" {
			continue
		}
		if check := s.keyCheckView(p); check != nil && (check.State == providers.KeyRejected || check.State == providers.KeyNoCredit) {
			continue
		}
		return p
	}
	return ""
}

func normalizeVoiceLanguage(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	switch s {
	case "chinese", "mandarin", "中文", "普通话", "zh-cn", "zh-tw", "zh-hans", "zh-hant":
		return "zh"
	case "english":
		return "en"
	case "japanese", "日本語":
		return "ja"
	case "korean", "한국어":
		return "ko"
	case "spanish", "español":
		return "es"
	case "french", "français":
		return "fr"
	case "german", "deutsch":
		return "de"
	}
	if idx := strings.IndexAny(s, "-_"); idx > 0 {
		s = s[:idx]
	}
	if len(s) == 2 {
		return s
	}
	return ""
}

func hasCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func (s *Server) detectProjectVoiceLanguage(project string, scenes []models.Scene, chars []models.Character) string {
	if d, err := s.database.GetDecision(project, "language"); err == nil && d != nil {
		if lang := normalizeVoiceLanguage(d.Value); lang != "" {
			return lang
		}
	}
	if len(scenes) == 0 {
		scenes, _ = s.database.ListScenes(project)
	}
	for i := range scenes {
		if lang := normalizeVoiceLanguage(sceneBrief(&scenes[i]).Language); lang != "" {
			return lang
		}
	}
	for _, c := range chars {
		if hasCJK(c.Name) || hasCJK(c.Description) {
			return "zh"
		}
	}
	for _, sc := range scenes {
		if hasCJK(sc.Title) || hasCJK(sc.Summary) {
			return "zh"
		}
	}
	return ""
}

func characterVoiceQuery(c models.Character) string {
	var rules []string
	_ = json.Unmarshal(c.VoiceRulesJSON, &rules)
	raw := strings.TrimSpace(strings.Join([]string{c.Name, c.Description, c.Appearance, c.Personality, strings.Join(rules, " ")}, " "))
	lower := strings.ToLower(raw)

	var hints []string
	hasGender := false
	containsAny := func(terms ...string) bool {
		for _, t := range terms {
			if strings.Contains(lower, t) {
				return true
			}
		}
		return false
	}

	if containsAny("小男孩", "男孩", "男生", "男主角", "少年", "boy") {
		hints = append(hints, "male young boy child energetic bright")
		hasGender = true
	}
	if containsAny("小女孩", "女孩", "女生", "女主角", "少女", "girl") {
		hints = append(hints, "female young girl child bright cute sweet")
		hasGender = true
	}
	if containsAny("猫", "小猫", "宠物", "狗", "兔", "动物", "cat", "kitten", "pet", "dog") {
		hints = append(hints, "cute playful cartoon character-voice young light")
	}
	if containsAny("爸爸", "叔叔", "男人", "先生", "father", "dad") {
		hints = append(hints, "male warm calm middle-aged")
		hasGender = true
	}
	if containsAny("妈妈", "阿姨", "女人", "女士", "mother", "mom") {
		hints = append(hints, "female warm gentle soft")
		hasGender = true
	}
	if containsAny("爷爷", "老人", "老先生", "grandfather") {
		hints = append(hints, "male deep warm old calm")
		hasGender = true
	}
	if containsAny("奶奶", "老太太", "grandmother") {
		hints = append(hints, "female warm gentle old")
		hasGender = true
	}
	if !hasGender {
		if containsAny("男", "male", "man") {
			hints = append(hints, "male")
		} else if containsAny("女", "female", "woman") {
			hints = append(hints, "female")
		}
	}
	if len(hints) == 0 {
		return raw
	}
	return strings.TrimSpace(raw + " " + strings.Join(hints, " "))
}

func pickDistinctVoice(voices []providers.SpeechVoice, query string, used map[string]bool) (*providers.SpeechVoice, string) {
	if len(voices) == 0 {
		return nil, "no voices available"
	}
	candidates := make([]providers.SpeechVoice, 0, len(voices))
	for _, v := range voices {
		if !used[v.ID] {
			candidates = append(candidates, v)
		}
	}
	if len(candidates) == 0 {
		candidates = append(candidates, voices...)
	}
	return voiceMatch(candidates, query)
}

type autoVoiceAssignment struct {
	CharacterID   string `json:"character_id"`
	CharacterName string `json:"character_name"`
	Provider      string `json:"provider"`
	VoiceID       string `json:"voice_id"`
	VoiceName     string `json:"voice_name"`
	Reason        string `json:"reason,omitempty"`
}

type autoVoiceResult struct {
	Provider           string                `json:"provider"`
	Language           string                `json:"language,omitempty"`
	Assigned           []autoVoiceAssignment `json:"assigned"`
	AlreadyConfigured  int                   `json:"already_configured"`
	SoundMode          string                `json:"sound_mode"`
	SoundModeActivated bool                  `json:"sound_mode_activated"`
	AutoLock           bool                  `json:"auto_lock"`
}

func (s *Server) autoAssignProjectVoices(ctx context.Context, project string, charIDs []string, languageHint string) (*autoVoiceResult, error) {
	allChars, err := s.database.ListCharacters(project)
	if err != nil {
		return nil, err
	}
	targets := allChars
	if len(charIDs) > 0 {
		want := make(map[string]bool, len(charIDs))
		for _, id := range charIDs {
			if id != "" {
				want[id] = true
			}
		}
		filtered := make([]models.Character, 0, len(allChars))
		for _, c := range allChars {
			if want[c.ID] {
				filtered = append(filtered, c)
			}
		}
		targets = filtered
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].ID < targets[j].ID })

	docs, err := s.database.ListVoiceDocuments(project, "profile")
	if err != nil {
		return nil, err
	}
	revByChar := map[string]int{}
	approvedByChar := map[string]bool{}
	used := map[string]bool{}
	for _, doc := range docs {
		revByChar[doc.ID] = doc.Revision
		var p voiceProfile
		if json.Unmarshal(doc.Data, &p) == nil && p.Approved {
			choice := voiceChoice{Provider: p.Provider, VoiceID: p.VoiceID, Model: p.Model}
			if choice.usable() {
				approvedByChar[doc.ID] = true
				used[p.VoiceID] = true
			}
		}
	}

	missing := []models.Character{}
	alreadyConfigured := 0
	for _, c := range targets {
		if approvedByChar[c.ID] {
			alreadyConfigured++
		} else {
			missing = append(missing, c)
		}
	}

	narratorUsable := false
	if d, derr := s.database.GetDecision(project, voiceTrackNarratorKey); derr == nil && d != nil {
		var nv voiceChoice
		if json.Unmarshal([]byte(d.Value), &nv) == nil && nv.usable() {
			narratorUsable = true
			used[nv.VoiceID] = true
		}
	}

	out := &autoVoiceResult{
		Provider:          s.usableVoiceProvider(),
		Assigned:          []autoVoiceAssignment{},
		AlreadyConfigured: alreadyConfigured,
		SoundMode:         s.soundMode(project),
		AutoLock:          s.voiceAutoLock(),
	}
	if len(missing) == 0 && narratorUsable {
		return out, nil
	}

	provider := out.Provider
	if provider == "" {
		return nil, fmt.Errorf("connect Fish Audio, Google Gemini or ElevenLabs in Settings first")
	}
	lang := normalizeVoiceLanguage(languageHint)
	if lang == "" {
		lang = s.detectProjectVoiceLanguage(project, nil, allChars)
	}
	out.Language = lang

	fetchCatalog := func(p, l string) (providers.SpeechVoices, error) {
		key, base, _, credErr := s.routes().Credentials(p)
		if credErr != nil {
			return providers.SpeechVoices{}, credErr
		}
		return autoSpeechVoiceLister(ctx, p, key, base, "", l, "")
	}

	list, listErr := fetchCatalog(provider, lang)
	if (listErr != nil || len(list.Voices) == 0) && lang != "" {
		list, listErr = fetchCatalog(provider, "")
	}
	if (listErr != nil || len(list.Voices) == 0) && provider != "gemini" {
		if gkey, _, _, gerr := s.routes().Credentials("gemini"); gerr == nil && strings.TrimSpace(gkey) != "" {
			if check := s.keyCheckView("gemini"); check == nil || (check.State != providers.KeyRejected && check.State != providers.KeyNoCredit) {
				if gList, gListErr := fetchCatalog("gemini", lang); gListErr == nil && len(gList.Voices) > 0 {
					provider = "gemini"
					list = gList
					listErr = nil
				}
			}
		}
	}
	if listErr != nil {
		return nil, listErr
	}
	if len(list.Voices) == 0 {
		return nil, fmt.Errorf("%s returned no available voices", provider)
	}
	if _, err = s.resolveSpeechModel(ctx, provider, "auto", lang); err != nil {
		return nil, err
	}
	out.Provider = provider

	nameByID := make(map[string]string, len(list.Voices))
	for _, v := range list.Voices {
		nameByID[v.ID] = v.Name
	}

	s.voiceProfileMu.Lock()
	defer s.voiceProfileMu.Unlock()

	// Refresh latest revisions under lock so concurrent profile writes do not conflict.
	if freshDocs, derr := s.database.ListVoiceDocuments(project, "profile"); derr == nil {
		for _, doc := range freshDocs {
			revByChar[doc.ID] = doc.Revision
		}
	}

	for _, c := range missing {
		best, reason := pickDistinctVoice(list.Voices, characterVoiceQuery(c), used)
		if best == nil || !providers.SafeSpeechID(best.ID) {
			continue
		}
		p := voiceProfile{
			CharacterID: c.ID,
			Provider:    provider,
			Model:       "auto",
			VoiceID:     best.ID,
			Approved:    true,
		}
		if _, err := s.database.SaveVoiceDocument(project, "profile", c.ID, revByChar[c.ID], voiceJSON(p)); err != nil {
			return nil, err
		}
		display := strings.TrimSpace(best.Name)
		if display == "" {
			display = nameByID[best.ID]
		}
		if display == "" {
			display = best.ID
		}
		s.recordDecision(project, "voice:"+c.ID, provider+" voice "+best.ID+" ("+display+")")
		used[best.ID] = true
		out.Assigned = append(out.Assigned, autoVoiceAssignment{
			CharacterID:   c.ID,
			CharacterName: c.Name,
			Provider:      provider,
			VoiceID:       best.ID,
			VoiceName:     display,
			Reason:        reason,
		})
	}

	if !narratorUsable {
		best, _ := pickDistinctVoice(list.Voices, "narrator warm clear storytelling", used)
		if best != nil && providers.SafeSpeechID(best.ID) {
			nv := voiceChoice{Provider: provider, VoiceID: best.ID, Model: "auto"}
			raw, _ := json.Marshal(nv)
			_, _ = s.database.SetDecision(project, voiceTrackNarratorKey, string(raw), db.DecisionByAssistant, true)
		}
	}

	return out, nil
}

func (s *Server) ensureAutoVoiceLock(ctx context.Context, project string, scenes []models.Scene, languageHint string, allowSamples bool) (*autoVoiceResult, error) {
	if !s.voiceAutoLock() {
		return nil, nil
	}
	if len(scenes) == 0 {
		scenes, _ = s.database.ListScenes(project)
	}
	castSeen := map[string]bool{}
	castIDs := []string{}
	allSilent := len(scenes) > 0
	for i := range scenes {
		sc := &scenes[i]
		brief := sceneBrief(sc)
		if brief.ConversationMode != "silent" {
			allSilent = false
		}
		for _, id := range append(models.IDList(sc.CharacterIDsJSON), brief.CharacterIDs...) {
			if id != "" && !castSeen[id] {
				castSeen[id] = true
				castIDs = append(castIDs, id)
			}
		}
	}
	lang := normalizeVoiceLanguage(languageHint)
	if lang == "" {
		chars, _ := s.database.ListCharacters(project)
		lang = s.detectProjectVoiceLanguage(project, scenes, chars)
	}
	res, err := s.autoAssignProjectVoices(ctx, project, castIDs, lang)
	if err != nil {
		return nil, err
	}

	videoProvider, _ := s.routes().MediaSelection("video")
	if !allSilent && hostTakesVoice(videoProvider) {
		if d, derr := s.database.GetDecision(project, soundModeKey); derr != nil || d == nil || strings.TrimSpace(d.Value) == "" {
			if err := s.setSoundMode(project, soundVoiceFirst, db.DecisionByAssistant); err == nil {
				res.SoundMode = soundVoiceFirst
				res.SoundModeActivated = true
			}
		}
	}

	if allowSamples && s.soundMode(project) == soundTogether && hostTakesVoice(videoProvider) {
		sampled := map[string]bool{}
		for i := range scenes {
			sc := &scenes[i]
			plan, perr := s.sceneProductionPlan(ctx, sc)
			if perr != nil || plan.VideoInput != inputReferences {
				continue
			}
			for _, line := range sceneSpokenLines(sc) {
				cid := line.CharacterID
				if cid == "" || strings.TrimSpace(line.Text) == "" || sampled[cid] {
					continue
				}
				sampled[cid] = true
				if s.voiceSample(project, cid) != nil {
					continue
				}
				if ch, cerr := s.database.GetCharacter(cid); cerr == nil && ch.ProjectID != nil && *ch.ProjectID == project {
					_, _ = s.createVoiceSampleFromSaved(ctx, project, ch, lang)
				}
			}
		}
	}

	res.SoundMode = s.soundMode(project)
	return res, nil
}

func (s *Server) handleVoiceAutoAssign(w http.ResponseWriter, r *http.Request) {
	project, ok := s.voiceProject(w, r)
	if !ok {
		return
	}
	var body struct {
		EnableVoiceFirst *bool `json:"enable_voice_first"`
		IncludeSamples   bool  `json:"include_samples"`
		EnableAutoLock   *bool `json:"enable_auto_lock"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "invalid voice auto-assign request: "+err.Error(), 400)
		return
	} else if err == nil {
		if err2 := decoder.Decode(&struct{}{}); err2 != io.EOF {
			http.Error(w, "invalid trailing request body", 400)
			return
		}
	}

	if body.EnableAutoLock != nil {
		if err := s.setVoiceAutoLock(*body.EnableAutoLock); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
	}

	res, err := s.autoAssignProjectVoices(r.Context(), project, nil, "")
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	wantVoiceFirst := body.EnableVoiceFirst == nil || *body.EnableVoiceFirst
	if wantVoiceFirst {
		videoProvider, _ := s.routes().MediaSelection("video")
		if hostTakesVoice(videoProvider) && s.soundMode(project) != soundVoiceFirst {
			if err := s.setSoundMode(project, soundVoiceFirst, db.DecisionByUser); err == nil {
				res.SoundMode = soundVoiceFirst
				res.SoundModeActivated = true
			}
		}
	}

	if body.IncludeSamples {
		chars, _ := s.database.ListCharacters(project)
		lang := res.Language
		if lang == "" {
			lang = s.detectProjectVoiceLanguage(project, nil, chars)
		}
		for i := range chars {
			c := &chars[i]
			if s.voiceSample(project, c.ID) != nil {
				continue
			}
			_, _ = s.createVoiceSampleFromSaved(r.Context(), project, c, lang)
		}
	}

	res.SoundMode = s.soundMode(project)
	res.AutoLock = s.voiceAutoLock()
	writeJSON(w, 200, res)
}
