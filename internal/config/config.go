package config

import (
	"os"
	"strconv"
	"strings"
)

type Config struct {
	DisableCodexImages   bool
	AllowCustomEndpoints bool
	AllowedPrivateHosts  []string
	OpenAIAPIKey         string
	OpenAIBaseURL        string
	OpenAIImageModel     string
	CodexExecutable      string
	ClaudeExecutable     string
	AgyExecutable        string
	ElevenAPIKey         string
	ElevenBaseURL        string
	FishSchemaURL        string
	FishAPIKey           string
	FishBaseURL          string
	FalAPIKey            string
	GeminiAPIKey         string
	FalBaseURL           string
	BytePlusAPIKey       string
	BytePlusBaseURL      string
	CustomAPIKey         string
	CustomBaseURL        string
	Port                 int
	StorageRoot          string
	DatabasePath         string
	WorkerConcurrency    int
	MaxConcurrentPolls   int
	OpenRouterAPIKey     string
	OpenRouterBaseURL    string
	OpenRouterTextModel  string
	OpenRouterImageModel string
	OpenRouterVideoModel string
}

func Load() *Config {
	allowCustom := strings.EqualFold(strings.TrimSpace(os.Getenv("VIDEOFLOW_ALLOW_CUSTOM_ENDPOINTS")), "true") ||
		strings.TrimSpace(os.Getenv("VIDEOFLOW_ALLOW_CUSTOM_ENDPOINTS")) == "1"
	var privateHosts []string
	for _, h := range strings.Split(os.Getenv("VIDEOFLOW_ALLOWED_PRIVATE_HOSTS"), ",") {
		if trimmed := strings.TrimSpace(h); trimmed != "" {
			privateHosts = append(privateHosts, trimmed)
		}
	}
	cfg := &Config{
		DisableCodexImages:   os.Getenv("VIDEOFLOW_DISABLE_CODEX_IMAGES") == "1",
		AllowCustomEndpoints: allowCustom,
		AllowedPrivateHosts:  privateHosts,
		OpenAIAPIKey:         os.Getenv("OPENAI_API_KEY"), OpenAIBaseURL: os.Getenv("OPENAI_BASE_URL"), OpenAIImageModel: os.Getenv("OPENAI_IMAGE_MODEL"),
		CodexExecutable: os.Getenv("VIDEOFLOW_CODEX_BIN"), ClaudeExecutable: os.Getenv("VIDEOFLOW_CLAUDE_BIN"), AgyExecutable: os.Getenv("VIDEOFLOW_AGY_BIN"),
		ElevenAPIKey: os.Getenv("ELEVENLABS_API_KEY"), ElevenBaseURL: "https://api.elevenlabs.io",
		FishAPIKey: os.Getenv("FISH_API_KEY"), FishBaseURL: "https://api.fish.audio",
		FalAPIKey: os.Getenv("FAL_KEY"), GeminiAPIKey: os.Getenv("GEMINI_API_KEY"), FalBaseURL: "https://queue.fal.run", BytePlusAPIKey: os.Getenv("BYTEPLUS_API_KEY"), BytePlusBaseURL: "https://ark.ap-southeast.bytepluses.com/api/v3",
		CustomAPIKey:         os.Getenv("CUSTOM_API_KEY"),
		CustomBaseURL:        strings.TrimRight(strings.TrimSpace(os.Getenv("CUSTOM_BASE_URL")), "/"),
		Port:                 8000,
		StorageRoot:          "storage",
		DatabasePath:         "db.sqlite",
		WorkerConcurrency:    5,
		MaxConcurrentPolls:   10,
		OpenRouterBaseURL:    "https://openrouter.ai/api/v1",
		OpenRouterTextModel:  "openai/gpt-4o-mini",
		OpenRouterImageModel: "openai/gpt-image-2",
		OpenRouterVideoModel: "bytedance/seedance-2.0",
	}

	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("FAL_BASE_URL")), "/"); v != "" {
		cfg.FalBaseURL = v
	}
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("BYTEPLUS_BASE_URL")), "/"); v != "" {
		cfg.BytePlusBaseURL = v
	}
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("OPENROUTER_BASE_URL")), "/"); v != "" {
		cfg.OpenRouterBaseURL = v
	}
	if v := os.Getenv("VIDEOFLOW_WORKER_CONCURRENCY"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			if n < 1 {
				n = 1
			} else if n > 32 {
				n = 32
			}
			cfg.WorkerConcurrency = n
		}
	}
	if v := os.Getenv("VIDEOFLOW_MAX_CONCURRENT_POLLS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			if n < 1 {
				n = 1
			} else if n > 64 {
				n = 64
			}
			cfg.MaxConcurrentPolls = n
		}
	}

	if p := os.Getenv("PORT"); p != "" {
		if val, err := strconv.Atoi(p); err == nil {
			cfg.Port = val
		}
	}
	if s := os.Getenv("STORAGE_ROOT"); s != "" {
		cfg.StorageRoot = s
	}
	if d := os.Getenv("DATABASE_PATH"); d != "" {
		cfg.DatabasePath = d
	}
	if orKey := os.Getenv("OPENROUTER_API_KEY"); orKey != "" {
		cfg.OpenRouterAPIKey = orKey
	}
	for name, target := range map[string]*string{"OPENROUTER_TEXT_MODEL": &cfg.OpenRouterTextModel, "OPENROUTER_IMAGE_MODEL": &cfg.OpenRouterImageModel, "OPENROUTER_VIDEO_MODEL": &cfg.OpenRouterVideoModel} {
		if value := os.Getenv(name); value != "" {
			*target = value
		}
	}
	return cfg
}
