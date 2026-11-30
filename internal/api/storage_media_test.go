package api

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStorageThumbnailResizeAndCaching(t *testing.T) {
	s := routerServer(t, nil)

	assetsDir := filepath.Join(s.cfg.StorageRoot, "assets")
	if err := os.MkdirAll(assetsDir, 0755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 800, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 800; x++ {
			img.Set(x, y, color.RGBA{R: 180, G: 120, B: 80, A: 255})
		}
	}
	bigPath := filepath.Join(assetsDir, "asset_big.png")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	req := httptest.NewRequest(http.MethodGet, "/storage/assets/asset_big.png?w=160", nil)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for thumbnail, got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("expected image/jpeg Content-Type, got %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("expected immutable Cache-Control, got %q", cc)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode jpeg thumbnail: %v", err)
	}
	if decoded.Bounds().Dx() > 160 || decoded.Bounds().Dx() == 0 {
		t.Fatalf("unexpected thumbnail width %d", decoded.Bounds().Dx())
	}

	// Second request hits disk cache cleanly.
	rec2 := httptest.NewRecorder()
	s.Router().ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/storage/assets/asset_big.png?w=160", nil))
	if rec2.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), rec2.Body.Bytes()) {
		t.Fatalf("cached thumbnail mismatch")
	}

	// Path traversal & hidden dotfile directory access are rejected.
	for _, bad := range []string{"/storage/../secret.txt", "/storage/.thumbs/anything.jpg", "/storage/%2e%2e/secret.txt"} {
		badRec := httptest.NewRecorder()
		s.Router().ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, bad, nil))
		if badRec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for %s, got %d", bad, badRec.Code)
		}
	}

	// Video ?w=320 extraction when ffmpeg is present.
	if s.media != nil && s.media.Available() {
		outputsDir := filepath.Join(s.cfg.StorageRoot, "outputs")
		_ = os.MkdirAll(outputsDir, 0755)
		vidPath := filepath.Join(outputsDir, "clip.mp4")
		ffmpegBin, _ := exec.LookPath("ffmpeg")
		cmd := exec.Command(ffmpegBin, "-v", "error", "-y", "-f", "lavfi", "-i", "color=c=blue:s=320x240:d=1", "-pix_fmt", "yuv420p", vidPath)
		if out, err := cmd.CombinedOutput(); err == nil {
			vRec := httptest.NewRecorder()
			s.Router().ServeHTTP(vRec, httptest.NewRequest(http.MethodGet, "/storage/outputs/clip.mp4?w=320", nil))
			if vRec.Code != http.StatusOK || vRec.Header().Get("Content-Type") != "image/jpeg" {
				t.Fatalf("expected 200 image/jpeg for video thumb, got %d (%s)", vRec.Code, vRec.Header().Get("Content-Type"))
			}
		} else {
			t.Logf("skipping video thumbnail generation check: %v %s", err, string(out))
		}
	}
}
