package api

import (
	"fmt"
	"net/http"
	"strings"
	"sync"

	"videoflow-go/internal/costs"
	"videoflow-go/internal/providers"
)

// AI setup: one answer to "which AI does each job right now, and is it ready?".
// The choices themselves are changed through the routes that already own them.

type aiChoice struct {
	Service     string `json:"service"` // who does the job, in plain words
	Model       string `json:"model"`
	Ready       bool   `json:"ready"`
	KeySaved    bool   `json:"key_saved,omitempty"`
	KeyRejected bool   `json:"key_rejected,omitempty"`
	NoCredit    bool   `json:"no_credit,omitempty"`
	Note        string `json:"note"` // why this one, or what is missing
}

func (s *Server) registerAISetupRoute() {
	s.router.Get("/ai/setup", s.handleAISetup)
}

func (s *Server) handleAISetup(w http.ResponseWriter, r *http.Request) {
	s.refreshKeyChecks()
	ctx, routes := r.Context(), s.routes()
	connected := routes.Connected
	hasKey := func(provider string) bool {
		_, _, _, err := routes.Credentials(provider)
		return err == nil
	}
	optionEntry := func(id, text string) map[string]any {
		entry := map[string]any{"id": id, "label": text, "ready": connected(id)}
		if check := s.keyCheckView(id); check != nil && (check.State == providers.KeyRejected || check.State == providers.KeyNoCredit) {
			entry["key_state"] = string(check.State)
		}
		return entry
	}
	label := func(provider string) string {
		if host := costs.HostByName(provider); host != nil {
			return host.Label
		}
		return serviceLabel(provider)
	}

	// Assistant: the conversation selected in this project. Check all three engines in parallel.
	engineNames := []string{"claude", "codex", "agy"}
	engineReady := make([]bool, len(engineNames))
	engineSignedOut := make([]bool, len(engineNames))
	var wg sync.WaitGroup
	authMgr := s.authManager()
	for i, name := range engineNames {
		wg.Add(1)
		go func(idx int, engine string) {
			defer wg.Done()
			_, err := s.directorRunner.Available(engine)
			st := authMgr.Status(ctx, engine)
			engineReady[idx] = err == nil && st.SignedIn
			engineSignedOut[idx] = err != nil || !st.SignedIn
		}(i, name)
	}
	wg.Wait()
	engines := map[string]bool{}
	for i, name := range engineNames {
		engines[name] = engineReady[i]
	}
	assistant := map[string]any{"ready": false, "engines": engines}
	if session, err := s.directorSession(ctx); err == nil {
		assistant["session_id"], assistant["engine"], assistant["title"] = session.ID, session.Engine, session.Title
		assistant["model"], assistant["effort"], assistant["ready"] = session.Model, session.Effort, engines[session.Engine]
		for i, name := range engineNames {
			if name == session.Engine {
				assistant["signed_out"] = engineSignedOut[i]
			}
		}
	}

	// Looking at pictures: the assistant's own local session reads them.
	vision := aiChoice{Service: "Local AI session", Note: "Choose a Claude Code, Codex or Gemini (AGY) session in Studio chat."}
	if engine, ok := assistant["engine"].(string); ok {
		vision = aiChoice{Service: label(engine), Ready: assistant["ready"] == true, Note: "The assistant's own session reads pictures itself. No extra charge."}
		vision.Model, _ = assistant["model"].(string)
		if !vision.Ready {
			vision.Note = "Connect " + label(engine) + " below so the assistant can read uploaded pictures."
		}
	}

	// Pictures: Codex draws them itself when the conversation runs on Codex; otherwise a paid service does.
	pictures := aiChoice{}
	provider, model := routes.MediaSelection("image")
	if s.preferCodexImages(ctx) {
		pictures = aiChoice{Service: "Codex", Model: "built-in picture maker", Ready: true, KeySaved: true, Note: "Used because this conversation runs on Codex. No charge per picture."}
	} else {
		pictures = aiChoice{Service: label(provider), Model: model, Ready: connected(provider), KeySaved: hasKey(provider)}
		if check := s.keyCheckView(provider); check != nil {
			pictures.KeyRejected = check.State == providers.KeyRejected
			pictures.NoCredit = check.State == providers.KeyNoCredit
		}
		if provider == "openai" {
			pictures.Note = "Used whenever an OpenAI key is saved, unless Google Gemini is chosen. About $0.15 per picture."
		}
		if price, ok := costs.GeminiImagePrices[model]; ok && provider == "gemini" {
			pictures.Note = fmt.Sprintf("About $%.3f per picture.", price)
		}
		if problem := s.serviceProblem(provider); problem != "" {
			pictures.Note = problem
		} else if !pictures.Ready {
			pictures.Note = "Add a key for " + pictures.Service + " in AI connections."
		}
	}

	// The services pictures can be sent to. A service chosen here is used, whichever keys are saved.
	pictureService := map[string]any{"provider": provider, "model": model}
	choices := []string{"openai", "fal", "openrouter", "gemini", "custom"}
	options := []map[string]any{}
	for _, name := range choices {
		options = append(options, optionEntry(name, label(name)))
	}
	pictureService["options"] = options
	if provider == "gemini" {
		models := []map[string]any{}
		for _, m := range providers.GeminiImageModels {
			entry := map[string]any{"id": m.ID, "label": m.Label}
			if price, ok := costs.GeminiImagePrices[m.ID]; ok {
				entry["per_picture"] = price
			}
			models = append(models, entry)
		}
		pictureService["models"] = models
	}

	// Video: one service, picked by hand or by price.
	provider, model = routes.MediaSelection("video")
	video := map[string]any{"service": label(provider), "provider": provider, "model": model, "ready": connected(provider), "key_saved": hasKey(provider), "routing": routes.Setting("video_routing", "manual"), "family": costs.FamilyOf(provider, model)}
	if check := s.keyCheckView(provider); check != nil && check.State == providers.KeyRejected {
		video["key_rejected"], video["note"] = true, check.Message
	} else if check != nil && check.State == providers.KeyNoCredit {
		video["no_credit"], video["note"] = true, check.Message
	}
	settings, _ := s.database.AppSettingsSnapshot()
	if price, ok := costs.HostPrice(provider, costs.FamilyOf(provider, model), "720p", "16:9", costs.LiveFromSettings(settings)); ok {
		video["per_second"] = price
	}
	for _, f := range costs.Families {
		if f.ID == video["family"] {
			video["family_label"] = f.Label
		}
	}

	// Voice: the service that speaks narration and dialogue.
	primary := s.primaryVoiceProvider()
	voices := []map[string]any{}
	for _, name := range []string{"fish", "elevenlabs", "gemini"} {
		voices = append(voices, optionEntry(name, label(name)))
	}
	voice := map[string]any{"provider": primary, "service": label(primary), "ready": connected(primary), "key_saved": hasKey(primary), "auto_lock": s.voiceAutoLock(), "options": voices}
	if check := s.keyCheckView(primary); check != nil && check.State == providers.KeyRejected {
		voice["key_rejected"], voice["note"] = true, check.Message
	} else if check != nil && check.State == providers.KeyNoCredit {
		voice["no_credit"], voice["note"] = true, check.Message
	} else if !hasKey(primary) {
		voice["note"] = "Add a key for " + label(primary) + " in AI connections."
	}

	// Listening to clips to time captions uses OpenAI or Google Gemini.
	listener := s.listener()
	listenKey, _, _, _ := routes.Credentials(listener)
	listening := aiChoice{Service: label(listener), Model: providers.OpenAISpeechModel, Ready: strings.TrimSpace(listenKey) != "" && connected(listener), KeySaved: strings.TrimSpace(listenKey) != ""}
	if listener == "gemini" {
		listening.Model = providers.GeminiTranscribeModel
	}
	if check := s.keyCheckView(listener); check != nil {
		listening.KeyRejected = check.State == providers.KeyRejected
		listening.NoCredit = check.State == providers.KeyNoCredit
	}
	if !listening.Ready {
		if problem := s.serviceProblem(listener); problem != "" {
			listening.Note = problem
		} else {
			listening.Note = "Add an OpenAI or Google Gemini key in AI connections. Without one, captions keep their estimated times."
		}
	}
	listenOptions := []map[string]any{}
	for _, name := range []string{"openai", "gemini"} {
		listenOptions = append(listenOptions, optionEntry(name, label(name)))
	}
	writeJSON(w, 200, map[string]any{
		"assistant": assistant, "pictures": pictures, "picture_service": pictureService, "video": video, "voice": voice,
		"vision":    vision,
		"listening": listening, "listening_service": map[string]any{"provider": listener, "options": listenOptions},
	})
}
