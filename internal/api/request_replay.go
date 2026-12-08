package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
)

func isPaidGenerationRequest(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	switch path {
	case "/compositions/localize", "/compositions/voiceover", "/director/composition-plan",
		"/style/reference", "/chat", "/chat/review", "/ideas/develop",
		"/videos/generate", "/render/from-shot", "/assets/generate",
		"/characters/reference-sheets", "/scenes/batch-background", "/autopilot/finish":
		return true
	}
	if strings.HasPrefix(path, "/videos/generate/") || strings.HasPrefix(path, "/voice/samples/") {
		return true
	}
	if strings.HasPrefix(path, "/render-jobs/") && strings.HasSuffix(path, "/resubmit") {
		return true
	}
	if rest, ok := strings.CutPrefix(path, "/scenes/"); ok {
		if _, action, found := strings.Cut(rest, "/"); found {
			switch action {
			case "render", "storyboard", "assets/generate", "voice-tracks", "shots/generate", "refine", "spoken-lines/fit", "spoken-lines/fit-duration", "assets/plan":
				return true
			}
		}
	}
	if rest, ok := strings.CutPrefix(path, "/characters/"); ok {
		if _, action, found := strings.Cut(rest, "/"); found && action == "reference-sheets" {
			return true
		}
	}
	if rest, ok := strings.CutPrefix(path, "/outputs/"); ok {
		if _, action, found := strings.Cut(rest, "/"); found {
			switch action {
			case "retry", "speech-repair", "speech-repair/apply":
				return true
			}
		}
	}
	if rest, ok := strings.CutPrefix(path, "/assets/"); ok {
		if _, action, found := strings.Cut(rest, "/"); found {
			switch action {
			case "tweak", "regenerate":
				return true
			}
		}
	}
	if rest, ok := strings.CutPrefix(path, "/compositions/"); ok {
		if _, action, found := strings.Cut(rest, "/"); found && (action == "listen" || action == "ai-edit") {
			return true
		}
	}
	if rest, ok := strings.CutPrefix(path, "/scripts/"); ok {
		if _, action, found := strings.Cut(rest, "/"); found && action == "ai-edit" {
			return true
		}
	}
	return false
}

// Guard only generation requests, never uploads, static assets or event streams.
func (s *Server) requestReplay(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		paid := isPaidGenerationRequest(r.Method, r.URL.Path)
		if paid {
			select {
			case s.paidRequests <- struct{}{}:
				defer func() { <-s.paidRequests }()
			default:
				http.Error(w, "Three generation requests are already active. Wait for Activity before starting another.", 429)
				return
			}
		}
		if !paid || key == "" {
			next.ServeHTTP(w, r)
			return
		}
		if len(key) > 128 {
			http.Error(w, "invalid request key", 400)
			return
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
		if err != nil || len(data) > 1<<20 {
			http.Error(w, "generation request too large", 413)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		project, err := s.activeProjectID(r.Context())
		if err != nil {
			http.Error(w, "no active project", 400)
			return
		}
		scope := project
		if binding, ok := r.Context().Value(directorBindingKey{}).(directorBinding); ok {
			scope += ":" + binding.SessionID
		}
		digest := sha256.Sum256(append([]byte(scope+":"+r.Method+":"+r.URL.RequestURI()+":"), data...))
		s.recoveryMu.Lock()
		replay, err := s.database.BeginRequest(key, hex.EncodeToString(digest[:]))
		if err != nil {
			s.recoveryMu.Unlock()
			http.Error(w, err.Error(), 409)
			return
		}
		if replay != nil {
			s.recoveryMu.Unlock()
			if replay.Status == 0 {
				writeJSON(w, 409, map[string]any{
					"error":        "This request is running or its response was interrupted. Review Activity or Settings → Advanced before starting another request.",
					"code":         "interrupted_request",
					"recovery_url": "/settings#advanced",
				})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(replay.Status)
			w.Write(replay.Body)
			return
		}
		_ = s.database.SetRequestMeta(key, r.Method, r.URL.Path, project)
		s.activeRequests.Store(key, true)
		s.recoveryMu.Unlock()
		defer s.activeRequests.Delete(key)
		capture := &capturedResponse{header: make(http.Header), status: 200}
		next.ServeHTTP(capture, r)
		if err = s.database.FinishRequest(key, capture.status, capture.body.Bytes()); err != nil {
			http.Error(w, "Could not record operation response. Check Activity before retrying.", 503)
			return
		}
		for k, values := range capture.header {
			w.Header()[k] = values
		}
		w.WriteHeader(capture.status)
		w.Write(capture.body.Bytes())
	})
}

type capturedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *capturedResponse) Header() http.Header         { return w.header }
func (w *capturedResponse) WriteHeader(status int)      { w.status = status }
func (w *capturedResponse) Write(b []byte) (int, error) { return w.body.Write(b) }
