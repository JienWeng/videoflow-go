package director

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeCLI(t *testing.T, name, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func waitFor(t *testing.T, m *AuthManager, engine, status string) AuthState {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s := m.Status(context.Background(), engine)
		if s.Login != nil && s.Login.Status == status {
			return s
		}
		time.Sleep(50 * time.Millisecond)
	}
	s := m.Status(context.Background(), engine)
	t.Fatalf("want %s, got %+v", status, s.Login)
	return s
}

func TestCodexDeviceLoginShowsLinkAndCode(t *testing.T) {
	codex := fakeCLI(t, "codex", `
if [ "$1 $2" = "login status" ]; then [ -f "$0.done" ] && { echo "Logged in using ChatGPT"; exit 0; }; echo "Not logged in"; exit 1; fi
printf '\033[94mhttps://auth.openai.com/codex/device\033[0m\n   \033[94mABCD-12345\033[0m\n'
sleep 0.3; touch "$0.done"`)
	m := NewAuthManager(&Runner{Codex: codex})
	if m.Status(context.Background(), "codex").SignedIn {
		t.Fatal("should start signed out")
	}
	login, err := m.Start("codex")
	if err != nil || login.Status != "waiting" || login.URL != "https://auth.openai.com/codex/device" || login.Code != "ABCD-12345" || login.NeedsCode {
		t.Fatalf("%+v %v", login, err)
	}
	s := waitFor(t, m, "codex", "complete")
	if !s.SignedIn || s.Method != "ChatGPT" || s.Login.Code != "" {
		t.Fatalf("%+v %+v", s, s.Login)
	}
}

func TestClaudeLoginAcceptsPastedCode(t *testing.T) {
	claude := fakeCLI(t, "claude", `
if [ "$1 $2" = "auth status" ]; then [ -f "$0.done" ] && echo '{"loggedIn":true,"authMethod":"claude.ai"}' || echo '{"loggedIn":false}'; exit 0; fi
echo "If the browser didn't open, visit: https://claude.com/cai/oauth/authorize?code=true&state=x"
printf 'Paste code here if prompted > '
read code; [ "$code" = "good#state" ] || { echo "Invalid code"; exit 1; }; touch "$0.done"`)
	m := NewAuthManager(&Runner{Claude: claude})
	login, err := m.Start("claude")
	if err != nil || login.Status != "waiting" || !login.NeedsCode || !strings.HasPrefix(login.URL, "https://claude.com/cai/oauth/authorize") {
		t.Fatalf("%+v %v", login, err)
	}
	if err = m.SubmitCode("claude", "bad\ninjected"); err == nil {
		t.Fatal("multi-line code accepted")
	}
	if err = m.SubmitCode("claude", "  good#state "); err != nil {
		t.Fatal(err)
	}
	s := waitFor(t, m, "claude", "complete")
	if !s.SignedIn || s.Method != "Claude subscription" {
		t.Fatalf("%+v", s)
	}
}

func TestClaudeLoginReportsRejectedCodeWithoutEchoingIt(t *testing.T) {
	claude := fakeCLI(t, "claude", `
if [ "$1 $2" = "auth status" ]; then echo '{"loggedIn":false}'; exit 0; fi
echo "visit: https://claude.com/cai/oauth/authorize?state=secret-state"
read code; echo "Invalid code: $code"; exit 1`)
	m := NewAuthManager(&Runner{Claude: claude})
	if _, err := m.Start("claude"); err != nil {
		t.Fatal(err)
	}
	if err := m.SubmitCode("claude", "private-code"); err != nil {
		t.Fatal(err)
	}
	s := waitFor(t, m, "claude", "failed")
	if strings.Contains(s.Login.Message, "private-code") || strings.Contains(s.Login.Message, "secret-state") || s.Login.URL != "" {
		t.Fatalf("leaked: %+v", s.Login)
	}
}

func TestAgyLoginAcceptsPastedCodeOrCallbackURL(t *testing.T) {
	agy := fakeCLI(t, "agy", `
if [ "$1" = "models" ]; then
  if [ -f "$0.done" ]; then
    printf 'gemini-4-neon-high\tGemini 4 Neon (High)\n'
    exit 0
  fi
  echo "Fetching available models..."
  echo "Error: Please sign in to view available models. Launch the CLI without arguments to sign in."
  exit 1
fi
if [ "$1 $2" = "acp --login" ]; then
  echo "Open this link in a browser to log in with Google:"
  echo "  https://accounts.google.com/o/oauth2/auth?response_type=code&state=s"
  echo "Then paste the authorization code, or the full URL of the page you land on, and press Enter:"
  read code
  case "$code" in
    *"code=good"*|"good-code") touch "$0.done"; exit 0 ;;
    *) echo "couldn't log in: token exchange failed: oauth2: \"invalid_grant\": $code"; exit 1 ;;
  esac
fi`)
	m := NewAuthManager(&Runner{Agy: agy})
	initState := m.Status(context.Background(), "agy")
	if initState.SignedIn || !initState.SignedOut {
		t.Fatalf("should start signed out: %+v", initState)
	}
	login, err := m.Start("agy")
	if err != nil || login.Status != "waiting" || !login.NeedsCode || !strings.HasPrefix(login.URL, "https://accounts.google.com/o/oauth2/auth") {
		t.Fatalf("%+v %v", login, err)
	}
	if err = m.SubmitCode("agy", "https://antigravity.google/oauth-callback?code=good"); err != nil {
		t.Fatal(err)
	}
	s := waitFor(t, m, "agy", "complete")
	if !s.SignedIn || s.Method != "Google account" {
		t.Fatalf("%+v", s)
	}

	// Rejected code never leaks back in failure message or URL.
	os.Remove(agy + ".done")
	m2 := NewAuthManager(&Runner{Agy: agy})
	if _, err := m2.Start("agy"); err != nil {
		t.Fatal(err)
	}
	if err := m2.SubmitCode("agy", "secret-bad-code"); err != nil {
		t.Fatal(err)
	}
	s2 := waitFor(t, m2, "agy", "failed")
	if strings.Contains(s2.Login.Message, "secret-bad-code") || s2.Login.URL != "" {
		t.Fatalf("leaked: %+v", s2.Login)
	}
}

func TestAgyModelsCacheAndAuthCoalescing(t *testing.T) {
	ResetAgyModelsCache()
	defer ResetAgyModelsCache()
	agy := fakeCLI(t, "agy", `
printf 'x' >> "$0.count"
sleep 0.05
printf 'gemini-4-neon-high\tGemini 4 Neon\n'
`)
	r := &Runner{Agy: agy}
	m1 := AgyModels(context.Background(), r)
	m2 := AgyModels(context.Background(), r)
	if len(m1) != 1 || m1[0] != "gemini-4-neon" || len(m2) != 1 {
		t.Fatalf("unexpected cached models: %v / %v", m1, m2)
	}
	countRaw, err := os.ReadFile(agy + ".count")
	if err != nil || len(countRaw) != 1 {
		t.Fatalf("expected AgyModels CLI invoked once via cache, got %q (%v)", string(countRaw), err)
	}
}

func TestTransientAuthCrashIsNotCachedAsDefinitiveSignedOut(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "agy")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'temporary crash' >&2\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	mgr := NewAuthManager(&Runner{Agy: script})
	st1 := mgr.Status(context.Background(), "agy")
	if st1.SignedIn {
		t.Fatal("expected crash not to report signed in")
	}
	// Replace script with working output; because crash was non-definitive, Status should re-probe immediately.
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'gemini-4-neon\tGemini 4 Neon'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	st2 := mgr.Status(context.Background(), "agy")
	if !st2.SignedIn {
		t.Fatalf("expected transient crash not to be cached for cacheTTL; got %+v", st2)
	}
}
