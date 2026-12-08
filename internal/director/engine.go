// Package director runs native local agents as planners. Application services execute approved work.
package director

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

type Request struct {
	Engine, Workspace, NativeID, Prompt string
	// Model and Effort are optional overrides; empty keeps the tool's default.
	Model, Effort   string
	ImageGeneration bool
	Images          []string
	// Tools makes a fresh tool turn (tools.go): commands may run in Workspace.
	Tools bool
	// Env is added to a tool turn's environment (its PATH, for the vetted tools).
	Env []string
	// Contain, when set, prepares the process so that cancelling it stops everything
	// it started.
	Contain func(*exec.Cmd)
}
type Runner struct{ Codex, Claude, Agy string }

func SafeEnvironment(environment []string) []string {
	result := []string{}
	for _, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		switch name {
		case "OPENAI_API_KEY", "OPENAI_BASE_URL", "ELEVENLABS_API_KEY", "FISH_API_KEY", "FAL_KEY", "BYTEPLUS_API_KEY", "OPENROUTER_API_KEY", "GEMINI_API_KEY", "ARGOLINK_API_KEY", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN":
			continue
		}
		result = append(result, entry)
	}
	return result
}
func CodexArgs(native string) []string {
	args := []string{"--sandbox", "read-only", "--ask-for-approval", "never", "-c", "features.shell_tool=false", "-c", "features.image_generation=false", "-c", `web_search="disabled"`, "-c", "features.apps=false", "-c", "features.skill_mcp_dependency_install=false", "exec"}
	if native != "" {
		args = append(args, "resume", native)
	}
	return append(args, "--ignore-user-config", "--ignore-rules", "--json", "--skip-git-repo-check", "-")
}
func (r *Runner) Available(engine string) (string, error) {
	var name string
	switch engine {
	case "codex":
		name = r.Codex
	case "claude":
		name = r.Claude
	case "agy":
		name = r.Agy
	default:
		return "", fmt.Errorf("select codex, claude or agy")
	}
	if name == "" {
		name = engine
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%s CLI is not installed on the backend host; install and sign in there", engine)
	}
	return path, nil
}
func (r *Runner) Run(ctx context.Context, request Request, saveNative func(string) error) (json.RawMessage, error) {
	executable, err := r.Available(request.Engine)
	if err != nil {
		return nil, err
	}
	var stagedDir string
	var stagedImages []string
	if request.Engine == "agy" && !request.Tools && !request.ImageGeneration && len(request.Images) > 0 {
		var cleanup func()
		stagedDir, stagedImages, cleanup = stageAgyImages(request.Workspace, request.Images)
		defer cleanup()
	}
	args, stdin, err := turnArgsWithImages(request, stagedDir, stagedImages)
	if err != nil {
		return nil, err
	}
	cmd := turnCommand(ctx, executable, args, request, stdin)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderrTail boundedBuffer
	cmd.Stderr = &stderrTail
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", request.Engine, err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Cancel() // the whole process group of a contained turn
		}
	}()
	scanner := bufio.NewScanner(io.LimitReader(stdout, 8<<20))
	scanner.Buffer(make([]byte, 64<<10), 2<<20)
	turn := &turnReader{engine: request.Engine, native: request.NativeID, saveNative: saveNative}
	for scanner.Scan() {
		if err = turn.read(scanner.Bytes()); err != nil {
			_ = cmd.Cancel() // the whole process group of a contained turn
			_ = cmd.Wait()
			return nil, err
		}
	}
	scanErr := scanner.Err()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if scanErr != nil || waitErr != nil {
		if detail := stderrTail.Summary(); detail != "" {
			return nil, fmt.Errorf("%s process failed or protocol output exceeded limits; check CLI version/authentication (%s)", request.Engine, detail)
		}
		return nil, fmt.Errorf("%s process failed or protocol output exceeded limits; check CLI version/authentication", request.Engine)
	}
	return turn.answer()
}

type boundedBuffer struct {
	buf bytes.Buffer
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	const limit = 4096
	if b.buf.Len() < limit {
		rem := limit - b.buf.Len()
		if len(p) > rem {
			_, _ = b.buf.Write(p[:rem])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *boundedBuffer) Summary() string {
	lines := strings.Split(strings.TrimSpace(b.buf.String()), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.Contains(strings.ToLower(line), "token") || strings.Contains(strings.ToLower(line), "bearer ") {
			continue
		}
		if len(line) > 200 {
			return line[:200]
		}
		return line
	}
	return ""
}

const agyNoToolsSettings = `{"agentMode":"","toolPermission":"strict","allowNonWorkspaceAccess":false,"disableSlashCommands":true,"permissions":{"deny":["command(*)","write_file(*)","read_file(*)","read_url(*)","execute_url(*)","download_url(*)","mcp(*)"]}}`

// turnArgs builds the CLI arguments for one turn and the text sent on its stdin.
func turnArgs(request Request) ([]string, string, error) {
	return turnArgsWithImages(request, "", nil)
}

func turnArgsWithImages(request Request, stagedDir string, stagedImages []string) ([]string, string, error) {
	if request.Tools {
		args, err := toolArgs(request)
		if err != nil {
			return nil, "", err
		}
		args = withModelArgs(request, args)
		if request.Engine == "agy" {
			stdin, err := agyStreamInput(request.Prompt)
			return args, stdin, err
		}
		return args, request.Prompt, nil
	}
	args := CodexArgs(request.NativeID)
	if request.ImageGeneration {
		if request.Engine != "codex" || request.NativeID != "" {
			return nil, "", fmt.Errorf("image generation requires an isolated Codex turn")
		}
		args = CodexImageArgs(request.Images)
	}
	if request.Engine == "claude" {
		args = []string{"--restricted", "-p", "--output-format", "stream-json", "--verbose", "--tools", "", "--disallowedTools", "mcp__*", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`, "--setting-sources", ""}
		if request.NativeID != "" {
			args = append(args, "--resume", request.NativeID)
		}
	}
	if request.Engine == "agy" {
		settings := agyNoToolsSettings
		prompt := request.Prompt
		if stagedDir != "" && len(stagedImages) > 0 {
			settings = agyImageSettings(stagedDir)
			prompt = "Inspect these attached image file(s) using read_file before answering (this read-only image inspection is allowed even if instructions below forbid side-effect tools):\n" + strings.Join(stagedImages, "\n") + "\n\n" + prompt
		}
		args = []string{"--input-format", "stream-json", "--output-format", "stream-json", "--disable-slash-commands", "--settings", settings}
		if request.NativeID != "" {
			args = append(args, "--conversation", request.NativeID)
		}
		args = withModelArgs(request, args)
		stdin, err := agyStreamInput(prompt)
		return args, stdin, err
	}
	if !request.ImageGeneration {
		args = withModelArgs(request, args)
	}
	if !request.ImageGeneration && len(request.Images) > 0 {
		return withAttachedImages(request, args)
	}
	return args, request.Prompt, nil
}

// withModelArgs adds the chosen model and reasoning effort independently.
func withModelArgs(request Request, args []string) []string {
	model := ""
	if ValidModel(request.Model) {
		model = request.Model
	}
	effort := ""
	if ValidEffort(request.Engine, request.Effort) {
		effort = request.Effort
	}
	if request.Engine == "claude" {
		if model != "" {
			args = append(args, "--model", model)
		}
		if effort != "" {
			args = append(args, "--effort", effort)
		}
		return args
	}
	if request.Engine == "agy" {
		if model != "" {
			args = append(args, "--model", model)
		}
		if effort != "" && !agyModelHasEffortSuffix(model) {
			args = append(args, "--effort", effort)
		}
		return args
	}
	overrides := []string{}
	if model != "" {
		overrides = append(overrides, "-c", `model="`+model+`"`)
	}
	if effort != "" {
		overrides = append(overrides, "-c", `model_reasoning_effort="`+effort+`"`)
	}
	return append(overrides, args...) // global options go before "exec"
}

// withAttachedImages attaches media for the planner to look at. It never gains tools or
// file access.
func withAttachedImages(request Request, args []string) ([]string, string, error) {
	if request.Engine == "claude" {
		stdin, err := claudeImageInput(request.Prompt, request.Images)
		if err != nil {
			return nil, "", err
		}
		return append(args, "--input-format", "stream-json"), stdin, nil
	}
	last := len(args) - 1 // keep the trailing "-" (prompt from stdin)
	withImages := append([]string{}, args[:last]...)
	for _, path := range request.Images {
		withImages = append(withImages, "--image="+path)
	}
	return append(withImages, "-"), request.Prompt, nil
}

// turnCommand prepares the CLI process without the service API keys in its environment.
func turnCommand(ctx context.Context, executable string, args []string, request Request, stdin string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = request.Workspace
	if request.Tools {
		cmd.Env = append(ToolEnvironment(os.Environ()), request.Env...)
	} else {
		cmd.Env = SafeEnvironment(os.Environ())
		if request.ImageGeneration {
			filtered := make([]string, 0, len(cmd.Env))
			for _, entry := range cmd.Env {
				key, _, _ := strings.Cut(entry, "=")
				if key != "ANTHROPIC_API_KEY" {
					filtered = append(filtered, entry)
				}
			}
			cmd.Env = filtered
		}
	}
	if request.Engine == "agy" {
		cmd.Env = append(cmd.Env, "AGY_CLI_DISABLE_AUTO_UPDATE=true", "NO_COLOR=1")
	}
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = 2 * time.Second
	if request.Contain != nil {
		request.Contain(cmd)
	}
	return cmd
}

// turnEvent is one line of the CLI's JSON protocol output (Codex or Claude Code).
type turnEvent struct {
	Type      string `json:"type"`
	ThreadID  string `json:"thread_id"`
	SessionID string `json:"session_id"`
	Subtype   string `json:"subtype"`
	IsError   bool   `json:"is_error"`
	Result    string `json:"result"`
	Item      struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"item"`
}

// turnReader follows a turn's protocol events: the native session it belongs to, the
// answer so far and whether the turn completed.
type turnReader struct {
	engine     string
	native     string
	result     string
	completed  bool
	saveNative func(string) error
}

type agyTurnEvent struct {
	Event          string `json:"event"`
	ConversationID string `json:"conversation_id"`
	Error          string `json:"error"`
	Message        string `json:"message"`
	Result         *struct {
		ConversationID string `json:"conversation_id"`
		Status         string `json:"status"`
		Response       string `json:"response"`
		Error          string `json:"error"`
	} `json:"result"`
}

// read handles one protocol event. An error ends the turn.
func (t *turnReader) read(line []byte) error {
	if t.engine == "agy" {
		return t.readAgy(line)
	}
	var event turnEvent
	if json.Unmarshal(line, &event) != nil {
		return fmt.Errorf("%s returned an invalid protocol event", t.engine)
	}
	id := event.ThreadID
	if t.engine == "claude" {
		id = event.SessionID
	}
	if id != "" {
		if len(id) > 160 || (t.native != "" && t.native != id) {
			return fmt.Errorf("native session identity mismatch")
		}
		if t.native == "" {
			t.native = id
		}
		if err := t.saveNative(id); err != nil {
			return err
		}
	}
	switch event.Type {
	case "item.completed":
		if event.Item.Type == "agent_message" {
			t.result = event.Item.Text
		}
	case "turn.completed":
		t.completed = true
	case "turn.failed", "error":
		return fmt.Errorf("%s couldn't answer. It may be signed out or out of usage: check it in Settings → AI connections, or switch the conversation to another AI, then try again", EngineLabel(t.engine))
	case "result":
		if event.IsError || event.Subtype != "success" {
			return fmt.Errorf("%s couldn't answer. It may be signed out or out of usage: check it in Settings → AI connections, or switch the conversation to another AI, then try again", EngineLabel(t.engine))
		}
		t.result = event.Result
		t.completed = true
	}
	return nil
}

func (t *turnReader) readAgy(line []byte) error {
	var event agyTurnEvent
	if json.Unmarshal(line, &event) != nil {
		return fmt.Errorf("%s returned an invalid protocol event", t.engine)
	}
	id := event.ConversationID
	if event.Result != nil && event.Result.ConversationID != "" {
		if id != "" && id != event.Result.ConversationID {
			return fmt.Errorf("native session identity mismatch")
		}
		id = event.Result.ConversationID
	}
	if id != "" {
		if len(id) > 160 || (t.native != "" && t.native != id) {
			return fmt.Errorf("native session identity mismatch")
		}
		if t.native == "" {
			t.native = id
		}
		if err := t.saveNative(id); err != nil {
			return err
		}
	}
	if event.Event == "error" || (event.Event != "result" && strings.TrimSpace(event.Error) != "") {
		msg := strings.TrimSpace(event.Error)
		if msg == "" {
			msg = strings.TrimSpace(event.Message)
		}
		if msg == "" {
			return fmt.Errorf("%s couldn't answer. It may be signed out or out of usage: check it in Settings → AI connections, or switch the conversation to another AI, then try again", EngineLabel(t.engine))
		}
		return fmt.Errorf("%s error: %s", EngineLabel(t.engine), msg)
	}
	if event.Event == "result" {
		if event.Result == nil || event.Result.Status != "SUCCESS" {
			return fmt.Errorf("%s couldn't answer. It may be signed out or out of usage: check it in Settings → AI connections, or switch the conversation to another AI, then try again", EngineLabel(t.engine))
		}
		t.result = event.Result.Response
		t.completed = true
	}
	return nil
}

// answer is the structured JSON a finished turn replied with.
func (t *turnReader) answer() (json.RawMessage, error) {
	if !t.completed || t.native == "" || strings.TrimSpace(t.result) == "" {
		return nil, fmt.Errorf("%s turn was interrupted or returned no result; it will not be replayed automatically", t.engine)
	}
	structured, ok := structuredJSON(t.result)
	if !ok {
		return nil, fmt.Errorf("%s returned invalid structured JSON; review the session before retrying", t.engine)
	}
	return structured, nil
}

// structuredJSON finds the JSON answer in an agent's reply. Agents are told to answer
// with JSON alone, but now and then one wraps it in a code fence or adds a sentence
// before or after it; the first complete object or array in the reply is the answer.
func structuredJSON(reply string) (json.RawMessage, bool) {
	reply = strings.TrimSpace(reply)
	if json.Valid([]byte(reply)) {
		return json.RawMessage(reply), reply != ""
	}
	for start := strings.IndexAny(reply, "{["); start >= 0; {
		var value json.RawMessage
		if json.NewDecoder(strings.NewReader(reply[start:])).Decode(&value) == nil {
			return value, true
		}
		next := strings.IndexAny(reply[start+1:], "{[")
		if next < 0 {
			break
		}
		start += next + 1
	}
	return nil, false
}

// Shape supplies field names and slice element shapes without coupling native agents to a provider SDK.
func Shape(t reflect.Type) any {
	if t == nil {
		return nil
	}
	if t.Kind() == reflect.Pointer {
		return Shape(t.Elem())
	}
	if t == reflect.TypeOf(json.RawMessage{}) {
		return map[string]any{}
	}
	switch t.Kind() {
	case reflect.Struct:
		fields := map[string]any{}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			name := strings.Split(f.Tag.Get("json"), ",")[0]
			if name == "-" {
				continue
			}
			if name == "" {
				name = f.Name
			}
			fields[name] = Shape(f.Type)
		}
		return fields
	case reflect.Array, reflect.Slice:
		return []any{Shape(t.Elem())}
	case reflect.Map:
		return map[string]any{}
	case reflect.String:
		return ""
	case reflect.Bool:
		return false
	default:
		return 0
	}
}

// EngineLabel returns the user-facing display name for a local director engine.
func EngineLabel(engine string) string {
	switch engine {
	case "claude":
		return "Claude Code"
	case "agy":
		return "Gemini (AGY)"
	default:
		return "Codex"
	}
}

func agyStreamInput(prompt string) (string, error) {
	line, err := json.Marshal(map[string]any{
		"event": "user",
		"message": map[string]any{
			"content": prompt,
		},
	})
	if err != nil {
		return "", err
	}
	return string(line) + "\n", nil
}

func stageAgyImages(workspace string, images []string) (string, []string, func()) {
	dir, err := os.MkdirTemp(workspace, ".videoflow-images-")
	if err != nil {
		return "", nil, func() {}
	}
	staged := []string{}
	for i, path := range images {
		data, err := os.ReadFile(path)
		if err != nil || len(data) == 0 || len(data) > 4<<20 {
			continue
		}
		ext := strings.ToLower(filepath.Ext(path))
		switch ext {
		case ".jpg", ".jpeg", ".png", ".gif", ".webp":
		default:
			ext = ".jpg"
		}
		dest := filepath.Join(dir, fmt.Sprintf("img-%d%s", i, ext))
		if err := os.WriteFile(dest, data, 0400); err != nil {
			continue
		}
		staged = append(staged, dest)
	}
	if len(staged) == 0 {
		_ = os.RemoveAll(dir)
		return "", nil, func() {}
	}
	return dir, staged, func() { _ = os.RemoveAll(dir) }
}

func agyImageSettings(stagedDir string) string {
	raw, _ := json.Marshal(map[string]any{
		"agentMode":               "",
		"toolPermission":          "request-review",
		"allowNonWorkspaceAccess": false,
		"disableSlashCommands":    true,
		"permissions": map[string]any{
			"allow": []string{"read_file(" + stagedDir + ")"},
			"deny":  []string{"command(*)", "write_file(*)", "read_url(*)", "execute_url(*)", "download_url(*)", "mcp(*)"},
		},
	})
	return string(raw)
}

// claudeImageInput is one stream-json user message carrying the images and the prompt.
func claudeImageInput(prompt string, images []string) (string, error) {
	content := []map[string]any{}
	for _, path := range images {
		data, err := os.ReadFile(path)
		if err != nil || len(data) > 4<<20 {
			continue // Unreadable or oversized previews are left out rather than failing the turn.
		}
		media := "image/jpeg"
		switch strings.ToLower(filepath.Ext(path)) {
		case ".png":
			media = "image/png"
		case ".gif":
			media = "image/gif"
		case ".webp":
			media = "image/webp"
		}
		content = append(content, map[string]any{"type": "image", "source": map[string]string{"type": "base64", "media_type": media, "data": base64.StdEncoding.EncodeToString(data)}})
	}
	content = append(content, map[string]any{"type": "text", "text": prompt})
	line, err := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}})
	return string(line) + "\n", err
}

// ValidModel accepts a model alias or full name; empty means the default.
func ValidModel(model string) bool {
	if len(model) > 80 {
		return false
	}
	for _, r := range model {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-:[]", r)) {
			return false
		}
	}
	return true
}

// Efforts lists the reasoning levels each tool accepts, lowest first.
func Efforts(engine string) []string {
	if engine == "claude" || engine == "agy" {
		return []string{"low", "medium", "high", "xhigh", "max"}
	}
	return []string{"low", "medium", "high", "xhigh"}
}

func ValidEffort(engine, effort string) bool {
	if effort == "" {
		return true
	}
	for _, e := range Efforts(engine) {
		if e == effort {
			return true
		}
	}
	return false
}
