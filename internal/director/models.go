package director

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const agyModelsCacheTTL = 5 * time.Minute

var agyModelsCache struct {
	mu        sync.Mutex
	path      string
	models    []string
	fetchedAt time.Time
}

// ResetAgyModelsCache clears the cached `agy models` list (intended for tests).
func ResetAgyModelsCache() {
	agyModelsCache.mu.Lock()
	agyModelsCache.path = ""
	agyModelsCache.models = nil
	agyModelsCache.fetchedAt = time.Time{}
	agyModelsCache.mu.Unlock()
}

var defaultAgyModels = []string{
	"gemini-4-neon",
	"gemini-4-carbon",
	"gemini-4-hydrogen",
	"gemini-3.8-flash",
	"gemini-3.1-pro",
}

var agyEffortSuffixes = []string{"-xhigh", "-high", "-medium", "-low", "-max"}

func copyDefaultAgyModels() []string {
	out := make([]string, len(defaultAgyModels))
	copy(out, defaultAgyModels)
	return out
}

func agyModelHasEffortSuffix(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	for _, suffix := range agyEffortSuffixes {
		if strings.HasSuffix(lower, suffix) && len(lower) > len(suffix) {
			return true
		}
	}
	return false
}

func stripAgyEffortSuffix(model string) string {
	lower := strings.ToLower(strings.TrimSpace(model))
	for _, suffix := range agyEffortSuffixes {
		if strings.HasSuffix(lower, suffix) && len(lower) > len(suffix) {
			return model[:len(model)-len(suffix)]
		}
	}
	return model
}

// ParseAgyModels parses `agy models` output into deduplicated base model slugs.
// It falls back to the curated default list if no models were parsed.
func ParseAgyModels(output string) []string {
	cleaned := ansiPattern.ReplaceAllString(output, "")
	seen := map[string]bool{}
	models := []string{}
	for _, rawLine := range strings.Split(cleaned, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "fetching") || strings.HasPrefix(lower, "error") || strings.HasPrefix(lower, "warning") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		slug := strings.TrimSpace(fields[0])
		if slug == "" || strings.HasSuffix(slug, ":") || !ValidModel(slug) {
			continue
		}
		base := stripAgyEffortSuffix(slug)
		if base == "" || !ValidModel(base) || seen[base] {
			continue
		}
		seen[base] = true
		models = append(models, base)
	}
	if len(models) == 0 {
		return copyDefaultAgyModels()
	}
	return models
}

// AgyModels returns available AGY model family slugs, querying the local CLI
// briefly when available (with a 5-minute TTL cache) and falling back to curated defaults.
func AgyModels(ctx context.Context, runner *Runner) []string {
	if runner == nil {
		return copyDefaultAgyModels()
	}
	path, err := runner.Available("agy")
	if err != nil {
		return copyDefaultAgyModels()
	}
	agyModelsCache.mu.Lock()
	if agyModelsCache.path == path && len(agyModelsCache.models) > 0 && time.Since(agyModelsCache.fetchedAt) < agyModelsCacheTTL {
		out := append([]string(nil), agyModelsCache.models...)
		agyModelsCache.mu.Unlock()
		return out
	}
	agyModelsCache.mu.Unlock()

	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(checkCtx, path, "models")
	cmd.Env = append(SafeEnvironment(os.Environ()), "AGY_CLI_DISABLE_AUTO_UPDATE=true", "NO_COLOR=1")
	out, err := cmd.Output()
	if err != nil {
		return copyDefaultAgyModels()
	}
	parsed := ParseAgyModels(string(out))
	agyModelsCache.mu.Lock()
	agyModelsCache.path = path
	agyModelsCache.models = append([]string(nil), parsed...)
	agyModelsCache.fetchedAt = time.Now()
	agyModelsCache.mu.Unlock()
	return parsed
}
