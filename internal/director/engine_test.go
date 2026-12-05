package director

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexResumesExactSessionAndRequiresCompletion(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "codex")
	script := `#!/bin/sh
cat > /dev/null
printf '%s\n' '{"type":"thread.started","thread_id":"native-123"}' '{"type":"item.completed","item":{"type":"agent_message","text":"{\"reply\":\"hello\"}"}}' '{"type":"turn.completed"}'
`
	if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	runner := Runner{Codex: executable}
	var native string
	result, err := runner.Run(context.Background(), Request{Engine: "codex", Workspace: dir, NativeID: "native-123", Prompt: "test"}, func(id string) error { native = id; return nil })
	if err != nil || native != "native-123" || !strings.Contains(string(result), "hello") {
		t.Fatalf("result %s native %s err %v", result, native, err)
	}
	args := CodexArgs("native-123")
	if strings.Contains(strings.Join(args, " "), "--last") || !strings.Contains(strings.Join(args, " "), "resume native-123") {
		t.Fatal(args)
	}
	os.WriteFile(executable, []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '{\"type\":\"thread.started\",\"thread_id\":\"native-123\"}'\n"), 0700)
	if _, err = runner.Run(context.Background(), Request{Engine: "codex", Workspace: dir, Prompt: "test"}, func(string) error { return nil }); err == nil {
		t.Fatal("truncated turn accepted")
	}
}
func TestClaudeRejectsFailureAndWrongNativeSession(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "claude")
	os.WriteFile(executable, []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '{\"type\":\"result\",\"subtype\":\"success\",\"session_id\":\"wrong\",\"result\":\"{}\"}'\n"), 0700)
	_, err := (&Runner{Claude: executable}).Run(context.Background(), Request{Engine: "claude", Workspace: dir, NativeID: "expected", Prompt: "hello"}, func(string) error { return nil })
	if err == nil {
		t.Fatal("wrong session accepted")
	}
}
func TestNativeEnvironmentRemovesMediaCredentials(t *testing.T) {
	env := SafeEnvironment([]string{"HOME=/tmp/home", "PATH=/bin", "FAL_KEY=secret", "FISH_API_KEY=secret", "ELEVENLABS_API_KEY=secret", "OPENROUTER_API_KEY=secret", "BYTEPLUS_API_KEY=secret", "ANTHROPIC_API_KEY=auth", "CODEX_HOME=/tmp/codex"})
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "ELEVENLABS_API_KEY") || strings.Contains(joined, "FISH_API_KEY") || strings.Contains(joined, "FAL_KEY") || strings.Contains(joined, "OPENROUTER") || strings.Contains(joined, "BYTEPLUS") {
		t.Fatal("provider keys inherited")
	}
	if !strings.Contains(joined, "ANTHROPIC_API_KEY=auth") {
		t.Fatal("native auth removed")
	}
}

func TestClaudeImageInputCarriesImagesThenPrompt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jpg")
	os.WriteFile(path, []byte("jpegbytes"), 0600)
	line, err := claudeImageInput("describe it", []string{path, filepath.Join(t.TempDir(), "missing.jpg")})
	var message struct {
		Type    string
		Message struct {
			Content []struct {
				Type   string
				Text   string
				Source struct {
					MediaType string `json:"media_type"`
				}
			}
		}
	}
	if err != nil || json.Unmarshal([]byte(line), &message) != nil || message.Type != "user" {
		t.Fatal(err, line)
	}
	c := message.Message.Content
	if len(c) != 2 || c[0].Type != "image" || c[0].Source.MediaType != "image/jpeg" || c[1].Text != "describe it" {
		t.Fatalf("%+v", c)
	}
}

func TestAgyResumesExactConversationAndParsesStreamJSON(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "agy")
	script := `#!/bin/sh
args="$*"
stdin=$(cat)
case "$args" in
  *"--input-format stream-json"*"--output-format stream-json"*"--conversation native-agy"*"--model gemini-4-neon"*"--effort high"*) ;;
  *) echo "unexpected args: $args" >&2; exit 2 ;;
esac
case "$stdin" in
  *'"event":"user"'*'"content":"test"'*) ;;
  *) echo "unexpected stdin: $stdin" >&2; exit 2 ;;
esac
printf '%s\n' \
  '{"event":"init","conversation_id":"native-agy","init":{"permission_mode":"strict"}}' \
  '{"event":"step_update","step_update":{"conversation_id":"native-agy","step_index":0,"state":"DONE","step_type":"agent_response","text_delta":"{\"reply\":\"hello agy\"}"}}' \
  '{"event":"result","result":{"conversation_id":"native-agy","status":"SUCCESS","response":"{\"reply\":\"hello agy\"}"}}'
`
	if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	runner := Runner{Agy: executable}
	var native string
	result, err := runner.Run(context.Background(), Request{
		Engine:    "agy",
		Workspace: dir,
		NativeID:  "native-agy",
		Model:     "gemini-4-neon",
		Effort:    "high",
		Prompt:    "test",
	}, func(id string) error { native = id; return nil })
	if err != nil || native != "native-agy" || !strings.Contains(string(result), "hello agy") {
		t.Fatalf("result %s native %s err %v", result, native, err)
	}

	// Suffix-pinned model slugs must not pass a separate --effort flag.
	suffixedArgs, _, err := turnArgs(Request{Engine: "agy", Workspace: dir, Model: "gemini-4-neon-high", Effort: "low", Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(suffixedArgs, " "), "--effort") {
		t.Fatalf("expected --effort omitted for suffixed model: %v", suffixedArgs)
	}

	// Mismatched conversation ID fails.
	if _, err = runner.Run(context.Background(), Request{Engine: "agy", Workspace: dir, NativeID: "wrong-id", Prompt: "test"}, func(string) error { return nil }); err == nil {
		t.Fatal("mismatched agy conversation accepted")
	}

	// Error status fails cleanly.
	os.WriteFile(executable, []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '{\"event\":\"result\",\"result\":{\"conversation_id\":\"native-agy\",\"status\":\"ERROR\",\"error\":\"authentication required\"}}'\n"), 0700)
	if _, err = runner.Run(context.Background(), Request{Engine: "agy", Workspace: dir, Prompt: "test"}, func(string) error { return nil }); err == nil {
		t.Fatal("error result accepted")
	}

	// Truncated turn without result event fails cleanly.
	os.WriteFile(executable, []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '{\"event\":\"init\",\"conversation_id\":\"native-agy\"}'\n"), 0700)
	if _, err = runner.Run(context.Background(), Request{Engine: "agy", Workspace: dir, Prompt: "test"}, func(string) error { return nil }); err == nil {
		t.Fatal("truncated agy turn accepted")
	}
}

func TestAgyImageTurnStagesReadOnlyImagesAndAllowsViewFile(t *testing.T) {
	ws := t.TempDir()
	imgSrc := filepath.Join(t.TempDir(), "frame.png")
	if err := os.WriteFile(imgSrc, []byte("pngbytes"), 0600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(t.TempDir(), "agy")
	script := `#!/bin/sh
args="$*"
stdin=$(cat)
case "$args" in
  *".videoflow-images-"*) ;;
  *) echo "missing staged dir in args: $args" >&2; exit 2 ;;
esac
case "$args" in
  *'"command(*)"'*) ;;
  *) echo "missing command(*) deny: $args" >&2; exit 2 ;;
esac
case "$args" in
  *'"write_file(*)"'*) ;;
  *) echo "missing write_file(*) deny: $args" >&2; exit 2 ;;
esac
case "$args" in
  *'"read_file('*'"'*) ;;
  *) echo "missing read_file allow: $args" >&2; exit 2 ;;
esac
case "$stdin" in
  *"read_file"*) ;;
  *) echo "missing read_file instruction in stdin: $stdin" >&2; exit 2 ;;
esac
case "$stdin" in
  *".videoflow-images-"*"img-0.png"*) ;;
  *) echo "missing staged image in stdin: $stdin" >&2; exit 2 ;;
esac
printf '%s\n' \
  '{"event":"init","conversation_id":"img-conv"}' \
  '{"event":"result","result":{"conversation_id":"img-conv","status":"SUCCESS","response":"{\"ok\":true}"}}'
`
	if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	result, err := (&Runner{Agy: executable}).Run(context.Background(), Request{
		Engine:    "agy",
		Workspace: ws,
		Prompt:    "describe picture",
		Images:    []string{imgSrc},
	}, func(string) error { return nil })
	if err != nil || string(result) != `{"ok":true}` {
		t.Fatalf("result %s err %v", result, err)
	}
	leftover, _ := filepath.Glob(filepath.Join(ws, ".videoflow-images-*"))
	if len(leftover) != 0 {
		t.Fatalf("staged image dir was not cleaned up: %v", leftover)
	}
}

func TestPhase3AgyMaxEffortIndependentValidationAndErrorEvents(t *testing.T) {
	if !ValidEffort("agy", "max") {
		t.Fatal("expected agy to accept max effort")
	}

	// Independent model/effort validation: invalid effort does not strip a valid model, and vice versa.
	argsModel, _, err := turnArgs(Request{Engine: "claude", Model: "claude-sonnet-4-5", Effort: "bogus", Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argsModel, " ")
	if !strings.Contains(joined, "--model claude-sonnet-4-5") || strings.Contains(joined, "--effort") {
		t.Fatalf("unexpected independent model args: %v", argsModel)
	}

	// Non-result agy error events fail cleanly with their message.
	dir := t.TempDir()
	executable := filepath.Join(dir, "agy")
	script := "#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '{\"event\":\"init\",\"conversation_id\":\"c1\"}' '{\"event\":\"error\",\"error\":\"quota exceeded\"}'\n"
	if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Runner{Agy: executable}).Run(context.Background(), Request{Engine: "agy", Workspace: dir, Prompt: "hi"}, func(string) error { return nil }); err == nil || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("expected error from agy error event, got %v", err)
	}
}

func TestParseAgyModelsStripsEffortSuffixAndDeduplicates(t *testing.T) {
	raw := "\nFetching available models...\n" +
		"gemini-4-neon-high\tGemini 4 Neon (High)\n" +
		"gemini-4-neon-xhigh\tGemini 4 Neon (XHigh)\n" +
		"gemini-4-carbon-medium\tGemini 4 Carbon (Medium)\n" +
		"gemini-3.8-flash-low\tGemini 3.8 Flash (Low)\n" +
		"Error: Something extra\n"
	got := ParseAgyModels(raw)
	want := []string{"gemini-4-neon", "gemini-4-carbon", "gemini-3.8-flash"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	fallback := ParseAgyModels("Fetching available models...\nError: Please sign in.\n")
	if len(fallback) == 0 || fallback[0] != "gemini-4-neon" {
		t.Fatalf("unexpected fallback %v", fallback)
	}
}
