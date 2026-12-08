package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"videoflow-go/internal/agents"
	"videoflow-go/internal/config"
	"videoflow-go/internal/db"
	"videoflow-go/internal/director"
	"videoflow-go/internal/events"
	"videoflow-go/internal/jobs"
	"videoflow-go/internal/media"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
)

type Server struct {
	directorRunner      *director.Runner
	agentAuth           *director.AuthManager
	agentAuthOnce       sync.Once
	directorCancels     sync.Map
	opCancels           sync.Map
	opSteers            sync.Map
	cfg                 *config.Config
	database            *db.DB
	broker              *events.Broker
	workers             *jobs.WorkerPool
	agents              *agents.AgentEngine
	media               *media.MediaEngine
	router              *chi.Mux
	ctx                 context.Context
	cancel              context.CancelFunc
	tasks               sync.WaitGroup
	activeRequests      sync.Map
	recoveryMu          sync.Mutex
	voiceProfileMu      sync.Mutex
	brandMu             sync.Mutex
	compositionImportMu sync.Mutex
	videoPriceRefresh   sync.Mutex
	keyCheckRefresh     sync.Mutex
	autopilotMu         sync.Mutex
	autopilotOps        map[string]string
	selfCheckMu         sync.Mutex
	selfCheckUsed       map[string][]time.Time
	referenceLocks      sync.Map
	thumbMu             [64]sync.Mutex
	paidRequests        chan struct{}
	operationSlots      chan struct{}
	compositionSlots    chan struct{}
	listenSlots         chan struct{}
	aiEditSlots         chan struct{}
}

func NewServer(
	cfg *config.Config,
	database *db.DB,
	broker *events.Broker,
	workers *jobs.WorkerPool,
	agentsEngine *agents.AgentEngine,
	mediaEngine *media.MediaEngine,
) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		directorRunner: &director.Runner{Codex: cfg.CodexExecutable, Claude: cfg.ClaudeExecutable, Agy: cfg.AgyExecutable},
		ctx:            ctx, cancel: cancel,
		paidRequests:     make(chan struct{}, 3),
		operationSlots:   make(chan struct{}, 3),
		compositionSlots: make(chan struct{}, 2),
		listenSlots:      make(chan struct{}, 1),
		aiEditSlots:      make(chan struct{}, 1),
		autopilotOps:     map[string]string{},
		selfCheckUsed:    map[string][]time.Time{},
		cfg:              cfg,
		database:         database,
		broker:           broker,
		workers:          workers,
		agents:           agentsEngine,
		media:            mediaEngine,
		router:           chi.NewRouter(),
	}
	s.agents.SetLanguageResolver(func() string { return s.routes().Setting("dialogue_language", "English") })
	s.agents.SetStructuredRunner(func(ctx context.Context, name, system, prompt string, target any) error {
		return s.localTextJSON(ctx, name, system, prompt, target)
	})
	s.workers.SetSubmissionValidator(s.validateFrozenVideo)
	s.setupRoutes()
	s.startThumbnailBackfill()
	return s
}

func (s *Server) Close() { s.cancel(); s.tasks.Wait() }

func (s *Server) Router() http.Handler {
	return s.router
}

func (s *Server) Database() *db.DB {
	return s.database
}

var (
	sharedMediaOnce sync.Once
	sharedMedia     *media.MediaEngine
)

func sharedMediaEngine() *media.MediaEngine {
	sharedMediaOnce.Do(func() {
		sharedMedia = media.NewMediaEngine()
	})
	return sharedMedia
}

func (s *Server) mediaEngine() *media.MediaEngine {
	if s != nil && s.media != nil {
		return s.media
	}
	return sharedMediaEngine()
}

func (s *Server) setupRoutes() {
	s.useMiddleware()
	s.registerDirectorRoutes()
	s.registerCompositionRoutes()
	s.registerVoiceCaptionRoutes()
	s.registerServiceRoutes()
	s.registerProjectRoutes()
	s.registerSceneRoutes()
	s.registerAssetRoutes()
	s.registerRenderRoutes()
	s.registerStyleRoutes()
	s.registerSettingsRoutes()
	s.registerPipelineRoutes()
}

// useMiddleware installs the middleware every route runs through. chi requires it to be
// installed before any route.
func (s *Server) useMiddleware() {
	s.router.Use(middleware.RequestID)
	s.router.Use(s.bindDirectorRequest)
	s.router.Use(s.requestReplay)
	s.router.Use(middleware.RealIP)
	s.router.Use(middleware.Logger)
	s.router.Use(middleware.Recoverer)
	// Every request is cut off after five minutes except the event stream, which stays
	// open for as long as the page does, and a local export, which has its own limit.
	limit := middleware.Timeout(5 * time.Minute)
	s.router.Use(func(next http.Handler) http.Handler {
		limited := limit(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if exemptFromRequestTimeout(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			limited.ServeHTTP(w, r)
		})
	})

	// CORS matching SvelteKit frontend origins
	s.router.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{"http://localhost:5173", "http://127.0.0.1:5173", "http://localhost:4173", "http://127.0.0.1:4173"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS", "PATCH"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token", "Idempotency-Key", "X-Project-Id"},
		AllowCredentials: true,
		MaxAge:           300,
	}))
}

// registerServiceRoutes serves stored files, request recovery, health and the event stream.
func (s *Server) registerServiceRoutes() {
	// Static & cached-thumbnail storage server
	_ = os.MkdirAll(s.cfg.StorageRoot, 0755)
	s.router.Handle("/storage/*", http.HandlerFunc(s.handleStorageFile))

	// Recovery does not submit or retry any paid job.
	s.router.Get("/generation-requests", s.handlePendingRequests)
	s.router.Post("/generation-requests/{key}/acknowledge", s.handleAcknowledgeRequest)

	s.router.Get("/health", s.handleHealth)

	// Server-Sent Events (SSE)
	s.router.Get("/events", s.handleEvents)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	dbOK := s.database != nil && s.database.Ping() == nil
	_, storageErr := os.Stat(s.cfg.StorageRoot)
	storageOK := storageErr == nil
	statusText := "ok"
	code := http.StatusOK
	if !dbOK || !storageOK {
		statusText = "degraded"
		code = http.StatusServiceUnavailable
	}
	resp := map[string]interface{}{
		"status":         statusText,
		"db_ready":       dbOK,
		"storage_ready":  storageOK,
		"media_ready":    s.media.Available(),
		"missing_keys":   s.missingKeys(),
		"image_provider": func() string { p, _ := s.routes().MediaSelection("image"); return p }(),
		"video_provider": func() string { p, _ := s.routes().MediaSelection("video"); return p }(),
		"text_model":     s.cfg.OpenRouterTextModel,
		"image_model":    s.routes().MediaModel("image"),
		"video_model":    s.routes().MediaModel("video"),
		"server":         "videoflow-go-v1",
	}
	writeJSON(w, code, resp)
}

var mediaProviderEnvKey = map[string]string{
	"fal":      "FAL_KEY",
	"byteplus": "BYTEPLUS_API_KEY",
	"gemini":   "GEMINI_API_KEY",
	"openai":   "OPENAI_API_KEY",
	"argolink": "ARGOLINK_API_KEY",
	"custom":   "CUSTOM_API_KEY",
}

// missingKeys names the API keys the selected image, reference and video services still need.
func (s *Server) missingKeys() []string {
	missing := []string{}
	seen := map[string]bool{}
	for _, kind := range []string{"image", "reference", "video"} {
		provider, _ := s.routes().MediaSelection(kind)
		if provider == "" || seen[provider] {
			continue
		}
		seen[provider] = true
		if provider == "openrouter" {
			if _, err := s.routes().Client("openrouter"); err != nil {
				missing = append(missing, "OPENROUTER_API_KEY")
			}
			continue
		}
		if _, _, _, err := s.routes().Credentials(provider); err != nil {
			if envKey := mediaProviderEnvKey[provider]; envKey != "" {
				missing = append(missing, envKey)
			}
		}
	}
	return missing
}

// registerProjectRoutes serves projects and their characters.
func (s *Server) registerProjectRoutes() {
	// Projects
	s.router.Get("/projects", s.handleListProjects)
	s.router.Post("/projects", s.handleCreateProject)
	s.router.Get("/projects/active", s.handleGetActiveProject)
	s.router.Post("/projects/{id}/activate", s.handleActivateProject)
	s.router.Patch("/projects/{id}", s.handleUpdateProject)
	s.router.Delete("/projects/{id}", s.handleDeleteProject)
	s.router.Get("/projects/{id}/export", s.handleExportProject)
	s.router.Post("/projects/import", s.handleImportProject)

	// Characters
	s.router.Get("/characters", s.handleListCharacters)
	s.router.Post("/characters", s.handleCreateCharacter)
	s.router.Get("/characters/reference-sheets", s.handleCharacterSheetsPlan)
	s.router.Post("/characters/reference-sheets", s.handleCharacterSheetsBatch)
	s.router.Post("/characters/stand-ins", s.handleStandIns)
	s.router.Get("/characters/{id}", s.handleGetCharacter)
	s.router.Patch("/characters/{id}", s.handleUpdateCharacter)
	s.router.Delete("/characters/{id}", s.handleDeleteCharacter)
	s.router.Post("/characters/{id}/bible", s.handleCharacterBible)
	s.router.Post("/characters/{id}/reference-sheets", s.handleCharacterRefSheets)
}

// registerSceneRoutes serves scenes, shots, revisions, ideas and scripts.
func (s *Server) registerSceneRoutes() {
	// Scenes, Shots, Scripts & Ideas
	s.router.Get("/scenes", s.handleListScenes)
	s.router.Get("/production/progress", s.handleProjectProgress)
	s.router.Get("/stages", s.handleStages)
	s.router.Post("/scenes", s.handleCreateScene)
	s.router.Post("/scenes/insert", s.handleInsertScenes)
	s.router.Put("/scenes/order", s.handleReorderScenes)
	s.router.Get("/scenes/{id}", s.handleGetScene)
	s.router.Patch("/scenes/{id}", s.handleUpdateScene)
	s.router.Post("/scenes/{id}/split", s.handleSplitScene)
	s.router.Post("/scenes/merge", s.handleMergeScenes)
	s.router.Post("/scenes/{id}/duplicate", s.handleDuplicateScene)
	s.router.Put("/scenes/{id}/style", s.handleSceneStyle)
	s.router.Put("/scenes/{id}/spoken-lines", s.handleSceneSpokenLines)
	s.router.Post("/scenes/{id}/spoken-lines/fit", s.handleSceneScriptFit)
	s.router.Post("/scenes/{id}/spoken-lines/fit-duration", s.handleSceneScriptFitDuration)
	s.router.Get("/scenes/{id}/speech-fit", s.handleSceneSpeechFit)
	s.router.Post("/scenes/{id}/speech-fit", s.handleSceneSpeechFit)
	s.router.Delete("/scenes/{id}", s.handleDeleteScene)
	s.router.Post("/scenes/{id}/refine", s.handleRefineScene)
	s.router.Post("/scenes/{id}/render", s.handleRenderScene)
	s.router.Get("/scenes/{id}/production", s.handleProductionPlan)
	s.router.Put("/scenes/{id}/production", s.handleProductionPlan)
	s.router.Get("/scenes/{id}/prompt-preview", s.handleScenePromptPreview)
	s.router.Post("/scenes/{id}/bind-video-asset", s.handleBindVideoAsset)
	s.router.Get("/scenes/{id}/voice-tracks", s.handleSceneVoiceTracks)
	s.router.Post("/scenes/{id}/voice-tracks", s.handleSceneVoiceTracks)
	s.router.Post("/scenes/{id}/voice-track/upload", s.handleUploadSceneVoiceTrack)
	s.router.Get("/sound-mode", s.handleSoundMode)
	s.router.Put("/sound-mode", s.handleSoundMode)
	s.router.Post("/scenes/{id}/storyboard/audit", s.handleStoryboardAudit)
	s.router.Post("/scenes/{id}/storyboard", s.handleStoryboard)
	s.router.Put("/scenes/{id}/storyboard", s.handleSelectStoryboard)
	s.router.Post("/scenes/{id}/storyboard/upload", s.handleUploadStoryboard)
	s.router.Get("/scenes/{id}/references", s.handleSceneReferences)
	s.router.Post("/scenes/batch-background", s.handleBatchBackground)
	s.router.Post("/scenes/{id}/references/{asset_id}", s.handleSetSceneReference)
	s.router.Delete("/scenes/{id}/references/{asset_id}", s.handleSetSceneReference)
	s.router.Post("/scenes/{id}/assets/plan", s.handlePlanSceneAssets)
	s.router.Post("/scenes/{id}/assets/generate", s.handleGenerateSceneAssets)
	s.router.Post("/scenes/{id}/shots/generate", s.handleGenerateShots)
	s.router.Post("/scenes/{id}/cast/{character_id}", s.handleCastMemberAdd)
	s.router.Delete("/scenes/{id}/cast/{character_id}", s.handleCastMemberDelete)
	s.router.Get("/scenes/{id}/revisions", s.handleSceneRevisions)
	s.router.Post("/scenes/conversationalize", s.handleConversationalize)

	s.router.Get("/shots", s.handleListProjectShots)
	s.router.Get("/scenes/{id}/shots", s.handleListShots)
	s.router.Post("/scenes/{id}/shots", s.handleCreateShot)
	s.router.Put("/scenes/{id}/shots/order", s.handleReorderShots)
	s.router.Patch("/shots/{id}", s.handleUpdateShot)
	s.router.Post("/shots/{id}/split", s.handleSplitShot)
	s.router.Post("/shots/merge", s.handleMergeShots)
	s.router.Post("/shots/{id}/duplicate", s.handleDuplicateShot)
	s.router.Delete("/shots/{id}", s.handleDeleteShot)
	s.router.Post("/shots/{id}/refine", s.handleRefineShot)
	s.router.Post("/shots/{id}/assets/{asset_id}", s.handleShotAssetAttach)
	s.router.Delete("/shots/{id}/assets/{asset_id}", s.handleShotAssetDetach)
	s.router.Get("/shots/{id}/revisions", s.handleShotRevisions)
	s.router.Get("/revisions/recent", s.handleRecentRevisions)
	s.router.Post("/revisions/{id}/revert", s.handleRevertRevision)
	s.router.Post("/revisions/undo-batch", s.handleUndoBatchRevision)

	s.router.Post("/ideas/develop", s.handleDevelopIdea)
	s.router.Get("/scripts", s.handleListScripts)
	s.router.Post("/scripts", s.handleCreateScript)
	s.router.Patch("/scripts/{id}", s.handleUpdateScript)
	s.router.Delete("/scripts/{id}", s.handleDeleteScript)
}

// registerAssetRoutes serves the asset library.
func (s *Server) registerAssetRoutes() {
	// Assets
	s.router.Post("/assets/generate", s.handleGenerateImage)
	s.router.Get("/assets", s.handleListAssets)
	s.router.Get("/assets/types", s.handleAssetTypes)
	s.router.Post("/assets/upload", s.handleUploadAsset)
	s.router.Post("/assets/import-link", s.handleImportLinkAsset)
	s.router.Patch("/assets/{id}", s.handleUpdateAssetDetails)
	s.router.Post("/assets/{id}/replace-file", s.handleReplaceAssetFile)
	s.router.Post("/assets/{id}/tweak", s.handleTweakAsset)
	s.router.Post("/assets/{id}/regenerate", s.handleRegenerateAsset)
	s.router.Get("/assets/{id}/usage", s.handleAssetUsage)
	s.router.Get("/assets/{id}", s.handleGetAsset)
	s.router.Delete("/assets/{id}", s.handleDeleteAsset)
	s.router.Post("/assets/{id}/recognise", s.handleRecogniseAsset)
}

// registerRenderRoutes serves render jobs and their outputs.
func (s *Server) registerRenderRoutes() {
	// Render & Outputs
	s.router.Post("/render/from-shot", s.handleRenderFromShot)
	s.router.Get("/render-jobs", s.handleListRenderJobs)
	s.router.Get("/render-jobs/{id}", s.handleGetRenderJob)
	s.router.Delete("/render-jobs/{id}", s.handleDeleteRenderJob)
	s.router.Post("/render-jobs/{id}/resubmit", s.handleResubmitJob)
	s.registerRenderRecoveryRoutes()

	s.router.Post("/outputs/{id}/select", s.handleSelectRenderOutput)
	s.router.Post("/outputs/{id}/retry", s.handleRetryOutput)
	s.router.Delete("/outputs/{id}", s.handleDeleteOutput)
	s.router.Post("/outputs/{id}/speech-repair", s.handleSpeechRepair)
	s.router.Post("/outputs/{id}/speech-repair/apply", s.handleSpeechRepairApply)
	s.router.Get("/outputs/{id}/download", s.handleDownloadOutput)
}

// registerStyleRoutes serves style presets, preset packs and the project style.
func (s *Server) registerStyleRoutes() {
	// Style Guide
	s.router.Get("/style-presets", s.handlePresetCatalog)
	s.router.Post("/preset-packs/preview", s.handlePresetPack)
	s.router.Post("/preset-packs/import", s.handlePresetPack)
	s.router.Delete("/preset-packs/{id}", s.handleDeletePresetPack)
	s.router.Get("/preset-packs/{id}/export", s.handleExportPresetPack)
	s.router.Get("/style", s.handleGetStyle)
	s.router.Patch("/style", s.handleUpdateStyle)
	s.router.Post("/style/ingest", s.handleIngestStyle)
	s.router.Post("/style/reference", s.handleAnalyzeStyleReference)
}

// registerSettingsRoutes serves app settings, providers and connections.
func (s *Server) registerSettingsRoutes() {
	// Settings
	s.router.Get("/settings/app", s.handleGetAppSettings)
	s.router.Put("/settings/app", s.handlePutAppSettings)
	s.router.Get("/settings/providers", s.handleListProviders)
	s.router.Get("/settings/providers/{name}", s.handleGetProviderConfig)
	s.router.Put("/settings/providers/{name}", s.handlePutProviderConfig)
	s.router.Post("/settings/providers/{name}/test", s.handleTestProvider)
	s.router.Get("/settings/providers/{name}/models", s.handleDiscoverModels)
	s.router.Post("/settings/providers/{name}/verify-model", s.handleVerifyModel)
	s.router.Get("/settings/connection-presets", s.handleConnectionPresets)
	s.router.Post("/settings/connections", s.handleCreateConnection)
}

// registerPipelineRoutes serves chat, the guided video pipeline, operations and the graph.
func (s *Server) registerPipelineRoutes() {
	// Chat Assistant
	s.router.Post("/chat", s.handleChat)
	// The same chat turn over A2UI, streamed (a2ui.go).
	s.router.Post("/a2ui", s.handleA2UI)
	s.router.Post("/chat/apply-plan", s.handleApplyChatPlan)

	// Videos (Guided Pipeline)
	s.router.Get("/videos/preflight", s.handleVideoPreflight)
	s.router.Post("/videos/generate", s.handleGenerateVideo)

	// Ops
	s.router.Get("/ops/{id}", s.handleGetOp)
	s.router.Post("/ops/{id}/cancel", s.handleCancelOp)
	s.router.Post("/ops/{id}/steer", s.handleSteerOp)
	s.router.Get("/ops", s.handleListOps)

	// Graph Canvas
	s.router.Get("/graph", s.handleGetGraph)
}

func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

const defaultJSONLimit = int64(1 << 20)

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = defaultJSONLimit
	}
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes)).Decode(dst)
}

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	err := decodeJSON(w, r, dst, maxBytes)
	if err == io.EOF {
		return nil
	}
	return err
}

func (s *Server) handleGetGraph(w http.ResponseWriter, r *http.Request) {
	projectID, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", http.StatusInternalServerError)
		return
	}

	graphData, err := s.database.GetGraphData(projectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	s.storyGraph(projectID, graphData)
	writeJSON(w, http.StatusOK, graphData)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	// The server's five-minute write limit would end the stream; this one has none.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	w.WriteHeader(http.StatusOK)
	flusher.Flush() // the page learns the stream is open without waiting for the first message
	projectFilter := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectFilter != "" {
		if _, err := s.database.GetProject(projectFilter); err != nil {
			projectFilter = ""
		}
	}
	ch := s.broker.SubscribeProject(projectFilter)
	defer s.broker.Unsubscribe(ch)

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			fmt.Fprint(w, msg)
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
		}
	}
}

// exemptFromRequestTimeout names the requests that are allowed to outlast five minutes:
// the event stream, an A2UI chat request (it may follow a background op), and running a local export (a render can take far longer on a small
// machine; composition.Run enforces its own limit).
func exemptFromRequestTimeout(path string) bool {
	return path == "/events" || path == "/a2ui" || (strings.HasPrefix(path, "/compositions/") && strings.HasSuffix(path, "/run"))
}
