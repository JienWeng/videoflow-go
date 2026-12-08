package routing

import (
	"path/filepath"
	"strings"
	"testing"
	"videoflow-go/internal/config"
	"videoflow-go/internal/db"
	"videoflow-go/internal/providers"
)

func TestCustomProviderAndOptInEndpoints(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	t.Setenv("VIDEOFLOW_ALLOW_CUSTOM_ENDPOINTS", "")
	t.Setenv("VIDEOFLOW_ALLOWED_PRIVATE_HOSTS", "")
	r := Resolver{Config: config.Load(), DB: d}

	if ValidProviderURL("custom", "http://10.20.0.5:8080/v1") {
		t.Fatal("private http URL accepted when VIDEOFLOW_ALLOW_CUSTOM_ENDPOINTS is disabled")
	}
	if !ValidProviderURL("custom", "https://video-gw.example.com/v1") {
		t.Fatal("valid HTTPS custom provider URL rejected")
	}

	// Custom provider without base URL errors cleanly.
	if err := d.SetProviderSecret("custom", "k1", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := r.Credentials("custom"); err == nil || !strings.Contains(err.Error(), "base URL") {
		t.Fatalf("expected missing base URL error, got %v", err)
	}

	// Opt-in custom endpoints allow private IP in allowlist.
	t.Setenv("VIDEOFLOW_ALLOW_CUSTOM_ENDPOINTS", "1")
	t.Setenv("VIDEOFLOW_ALLOWED_PRIVATE_HOSTS", "10.20.0.5")
	customURL := "http://10.20.0.5:8080/v1"
	if !ValidProviderURL("custom", customURL) || !ValidBaseURL(customURL) || !ValidProviderURL("gemini", customURL) {
		t.Fatal("opt-in custom endpoints did not allow allowlisted private endpoint")
	}
	if err := d.SetProviderSecret("custom", "k1", &customURL); err != nil {
		t.Fatal(err)
	}
	client, ep, err := r.Media("custom", "my-sora", "")
	if err != nil || ep != customURL {
		t.Fatalf("r.Media custom failed: ep=%q err=%v", ep, err)
	}
	if _, ok := client.(*providers.CustomMediaClient); !ok {
		t.Fatalf("expected *providers.CustomMediaClient, got %T", client)
	}
	if _, err := r.Client("custom"); err == nil {
		t.Fatal("expected text Client rejected for media-only custom provider")
	}
}
