package director

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestToolTurnsAreFreshSandboxedAndOffline(t *testing.T) {
	codex, _, err := turnArgs(Request{Engine: "codex", Tools: true, Prompt: "edit"})
	joined := strings.Join(codex, " ")
	if err != nil || !strings.Contains(joined, "--sandbox workspace-write") || !strings.Contains(joined, "sandbox_workspace_write.network_access=false") || !strings.Contains(joined, `web_search="disabled"`) || !strings.Contains(joined, "--ephemeral") || strings.Contains(joined, "resume") || strings.Contains(joined, "read-only") {
		t.Fatalf("%v %v", codex, err)
	}
	claude, _, err := turnArgs(Request{Engine: "claude", Tools: true, Prompt: "edit", Model: "opus", Effort: "low"})
	joined = strings.Join(claude, " ")
	if err != nil || !strings.Contains(joined, "--tools "+editorTools) || !strings.Contains(joined, "WebFetch,WebSearch,mcp__*") || !strings.Contains(joined, `"allowedDomains":[]`) || strings.Contains(joined, "--resume") || !strings.Contains(joined, "--model opus") {
		t.Fatalf("%v %v", claude, err)
	}
	agy, agyStdin, err := turnArgs(Request{Engine: "agy", Tools: true, Workspace: "/tmp/ws", Prompt: "edit", Model: "gemini-4-neon", Effort: "low"})
	joined = strings.Join(agy, " ")
	if err != nil || !strings.Contains(joined, "--input-format stream-json") || !strings.Contains(joined, "--output-format stream-json") || !strings.Contains(joined, "--mode accept-edits") || !strings.Contains(joined, "--sandbox") || !strings.Contains(joined, `"proceed-in-sandbox"`) || !strings.Contains(joined, `"write_file(/tmp/ws)"`) || !strings.Contains(joined, `"read_url(*)"`) || !strings.Contains(joined, `"execute_url(*)"`) || !strings.Contains(joined, `"mcp(*)"`) || !strings.Contains(joined, `"command(curl)"`) || !strings.Contains(joined, "--model gemini-4-neon") || !strings.Contains(joined, "--effort low") {
		t.Fatalf("%v %v", agy, err)
	}
	var ev struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err = json.Unmarshal([]byte(agyStdin), &ev); err != nil || ev.Event != "user" || ev.Message.Content != "edit" {
		t.Fatalf("unexpected agy stdin %q err %v", agyStdin, err)
	}
	for _, r := range []Request{
		{Engine: "codex", Tools: true, NativeID: "chat-session"},
		{Engine: "codex", Tools: true, Images: []string{"a.png"}},
		{Engine: "codex", Tools: true, ImageGeneration: true},
		{Engine: "agy", Tools: true, NativeID: "chat-session"},
		{Engine: "agy", Tools: true, Images: []string{"a.png"}},
		{Engine: "agy", Tools: true, ImageGeneration: true},
	} {
		if _, _, err = turnArgs(r); err == nil {
			t.Fatalf("a tool turn must be a fresh session: %+v", r)
		}
	}
}

func TestToolEnvironmentHoldsNoKeysOrSecrets(t *testing.T) {
	env := ToolEnvironment([]string{"PATH=/bin", "HOME=/home/v", "OPENAI_API_KEY=x", "ANTHROPIC_API_KEY=x", "GEMINI_API_KEY=x", "FAL_KEY=x", "GITHUB_TOKEN=x", "DB_PASSWORD=x", "AWS_REGION=x", "MY_SECRET=x", "VIDEOFLOW_EARSHOT_BIN=/opt/earshot/bin/earshot"})
	if strings.Join(env, " ") != "PATH=/bin HOME=/home/v VIDEOFLOW_EARSHOT_BIN=/opt/earshot/bin/earshot" {
		t.Fatal(env)
	}
}
