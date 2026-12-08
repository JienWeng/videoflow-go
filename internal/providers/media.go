package providers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// VideoCanceler is optionally implemented by video providers that support upstream cancellation.
type VideoCanceler interface {
	CancelVideo(ctx context.Context, id string) error
}

// MediaClient is the server's canonical media boundary; text stays on OpenRouter.
type MediaClient interface {
	Models(context.Context, string) ([]Model, error)
	Model(context.Context, string, string) (*Model, error)
	ValidateImage(context.Context, map[string]any) error
	GenerateImages(context.Context, map[string]any) ([]GeneratedImage, error)
	ValidateVideo(context.Context, map[string]any) error
	CreateVideo(context.Context, map[string]any) (string, error)
	GetVideo(context.Context, string) (string, []string, error)
	VideoContent(context.Context, string, int) ([]byte, error)
}

const FalURL = "https://queue.fal.run"
const BytePlusURL = "https://ark.ap-southeast.bytepluses.com/api/v3"
const FalImageModel = "fal-ai/nano-banana-2"
const FalVideoModel = "bytedance/seedance-2.0/fast/image-to-video"
const BytePlusVideoModel = "dreamina-seedance-2-0-260128"

var (
	errInvalidBase64         = errors.New("invalid base64 data")
	errUnsupportedRasterType = errors.New("unsupported raster image type")
)

func redactSecret(text, secret string) string {
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[redacted]")
}

// parseBase64DataURL extracts the MIME type and base64 payload from a data URL whose
// MIME type starts with prefix (e.g. "image/" or "audio/").
func parseBase64DataURL(raw, prefix string) (mimeType, encoded string, ok bool) {
	if !strings.HasPrefix(raw, "data:") {
		return "", "", false
	}
	header, payload, found := strings.Cut(strings.TrimPrefix(raw, "data:"), ",")
	if !found || !strings.HasSuffix(header, ";base64") {
		return "", "", false
	}
	mimeType = strings.TrimSuffix(header, ";base64")
	if !strings.HasPrefix(mimeType, prefix) {
		return "", "", false
	}
	return mimeType, payload, true
}

func exceedsBase64Bytes(encoded string, maxRawBytes int) bool {
	return len(encoded) > base64.StdEncoding.EncodedLen(maxRawBytes)
}

func decodeRasterBase64(encoded string) (string, []byte, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) == 0 {
		return "", nil, errInvalidBase64
	}
	kind := http.DetectContentType(data)
	switch kind {
	case "image/png", "image/jpeg", "image/webp":
		return kind, data, nil
	default:
		return kind, nil, errUnsupportedRasterType
	}
}

type mediaHTTP struct {
	key, base, provider, auth string
	// header, when set, carries the bare key instead of Authorization (Google's x-goog-api-key).
	header string
	// headers carries optional static request headers (e.g. OpenRouter app headers).
	headers map[string]string
	// limit caps a response body; zero means 8 MiB.
	limit int64
	// errorLimit caps the error body kept in an HTTPError; zero means 1000 bytes.
	errorLimit int
	client     *http.Client
}

func newMediaHTTP(key, base, provider, auth string) mediaHTTP {
	return mediaHTTP{key: key, base: strings.TrimRight(base, "/"), provider: provider, auth: auth, client: &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return fmt.Errorf("provider API redirects are not followed")
	}}}
}
func (c *mediaHTTP) request(ctx context.Context, method, path string, payload any) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	return c.requestBody(ctx, method, path, "application/json", body)
}

func parseRetryAfter(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs < 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if at, err := http.ParseTime(raw); err == nil {
		d := time.Until(at)
		if d < 0 {
			return 0
		}
		return d
	}
	return 0
}

func (c *mediaHTTP) requestBody(ctx context.Context, method, path, contentType string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if c.header != "" {
		req.Header.Set(c.header, c.key)
	} else {
		req.Header.Set("Authorization", c.auth+c.key)
	}
	req.Header.Set("Content-Type", contentType)
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	res, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s request failed: %s", c.provider, redactSecret(err.Error(), c.key))
	}
	defer res.Body.Close()
	limit := c.limit
	if limit <= 0 {
		limit = 8 << 20
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s response too large", c.provider)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		message := redactSecret(string(data), c.key)
		keep := c.errorLimit
		if keep <= 0 {
			keep = 1000
		}
		if len(message) > keep {
			message = message[:keep]
		}
		return nil, &HTTPError{Provider: c.provider, Status: res.StatusCode, Message: message, RetryAfter: parseRetryAfter(res.Header.Get("Retry-After"))}
	}
	return data, nil
}
func mediaCatalog(provider, modality string) []Model {
	models := []Model{}
	add := func(id, kind string, frames bool) {
		m := Model{ID: id, Name: id}
		m.Architecture.Output = []string{kind}
		m.Architecture.Input = []string{"text"}
		m.AspectRatios = []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"}
		if kind == "video" {
			for n := 4; n <= 15; n++ {
				m.Durations = append(m.Durations, n)
			}
			m.Resolutions = []string{"480p", "720p"}
			if id == BytePlusVideoModel || strings.Contains(id, "seedance-2.5") || id == "bytedance/seedance-2.0/image-to-video" {
				m.Resolutions = append(m.Resolutions, "1080p")
			}
			m.GenerateAudio = true
			if frames {
				m.FrameImages = []string{"first_frame", "last_frame"}
				m.Architecture.Input = append(m.Architecture.Input, "image")
			}
		}
		if kind == "image" {
			m.AspectRatios = []string{"auto", "21:9", "16:9", "3:2", "4:3", "5:4", "1:1", "4:5", "3:4", "2:3", "9:16"}
			m.Architecture.Input = append(m.Architecture.Input, "image")
			m.SupportedParameters, _ = json.Marshal(map[string]any{"aspect_ratio": map[string]any{"type": "enum", "values": m.AspectRatios}, "input_references": map[string]any{"type": "range", "min": 1, "max": 14}})
		}
		if modality == kind {
			models = append(models, m)
		}
	}
	switch provider {
	case "fal":
		add(FalImageModel, "image", false)
		add(FalImageModel+"/edit", "image", false)
		add(FalVideoModel, "video", true)
		add("bytedance/seedance-2.0/image-to-video", "video", true)
		add("bytedance/seedance-2.0/fast/text-to-video", "video", false)
		add("bytedance/seedance-2.0/mini/image-to-video", "video", true)
		add("bytedance/seedance-2.5/image-to-video", "video", true)
	case "byteplus":
		add(BytePlusVideoModel, "video", true)
		add("dreamina-seedance-2-0-fast-260128", "video", true)
	}
	return models
}

// ValidCustomModelSlug reports whether a user-supplied model ID is syntactically safe for
// building provider request paths without path traversal or retired-model bypasses.
func ValidCustomModelSlug(id string) bool {
	if id == "" || len(id) > 200 || id == RetiredFalReferenceVideoModel {
		return false
	}
	if strings.HasPrefix(id, "/") || strings.HasSuffix(id, "/") || strings.Contains(id, "..") {
		return false
	}
	if strings.ContainsAny(id, " \t\r\n?#\\%") {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x20 || id[i] == 0x7f {
			return false
		}
	}
	return true
}

func isOpenRouterOnlyNamespace(id string) bool {
	for _, prefix := range []string{"google/", "openai/", "anthropic/", "meta-llama/", "x-ai/", "mistralai/", "qwen/", "deepseek/"} {
		if strings.HasPrefix(strings.ToLower(id), prefix) {
			return true
		}
	}
	return false
}

func catalogModel(provider, id, kind string) (*Model, error) {
	if provider == "fal" && kind == "video" && id == RetiredFalReferenceVideoModel {
		return nil, ErrRetiredClip
	}
	for _, m := range mediaCatalog(provider, kind) {
		if m.ID == id {
			return &m, nil
		}
	}
	if !ValidCustomModelSlug(id) {
		return nil, fmt.Errorf("%s model %q is not a supported %s endpoint", provider, id, kind)
	}
	switch provider {
	case "fal":
		if !strings.Contains(id, "/") || isOpenRouterOnlyNamespace(id) {
			return nil, fmt.Errorf("%s model %q is not a supported %s endpoint", provider, id, kind)
		}
		m := Model{ID: id, Name: id}
		m.Architecture.Output = []string{kind}
		m.Architecture.Input = []string{"text"}
		if kind == "video" {
			for n := 4; n <= 15; n++ {
				m.Durations = append(m.Durations, n)
			}
			m.AspectRatios = []string{"16:9", "9:16", "1:1", "4:3", "3:4", "4:5", "21:9"}
			m.Resolutions = []string{"480p", "720p", "1080p"}
			m.GenerateAudio = true
			if !strings.HasSuffix(id, "/text-to-video") {
				m.FrameImages = []string{"first_frame", "last_frame"}
				m.Architecture.Input = append(m.Architecture.Input, "image")
			}
			return &m, nil
		}
		if kind == "image" {
			m.AspectRatios = []string{"auto", "21:9", "16:9", "3:2", "4:3", "5:4", "1:1", "4:5", "3:4", "2:3", "9:16"}
			m.Architecture.Input = append(m.Architecture.Input, "image")
			m.SupportedParameters, _ = json.Marshal(map[string]any{"aspect_ratio": map[string]any{"type": "enum", "values": m.AspectRatios}, "input_references": map[string]any{"type": "range", "min": 1, "max": 14}})
			return &m, nil
		}
	case "byteplus":
		if kind == "video" && !strings.Contains(id, "/") {
			m := Model{ID: id, Name: id, GenerateAudio: true}
			m.Architecture.Output = []string{"video"}
			m.Architecture.Input = []string{"text", "image"}
			m.AspectRatios = []string{"16:9", "9:16", "1:1", "4:3", "3:4", "4:5", "21:9"}
			for n := 4; n <= 15; n++ {
				m.Durations = append(m.Durations, n)
			}
			m.Resolutions = []string{"480p", "720p", "1080p"}
			m.FrameImages = []string{"first_frame", "last_frame"}
			return &m, nil
		}
	}
	return nil, fmt.Errorf("%s model %q is not a supported %s endpoint", provider, id, kind)
}
func imageReferences(payload map[string]any) ([]string, error) {
	raw, ok := payload["input_references"]
	if !ok {
		return nil, nil
	}
	data, _ := json.Marshal(raw)
	var refs []struct {
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if json.Unmarshal(data, &refs) != nil || len(refs) == 0 {
		return nil, fmt.Errorf("invalid image references")
	}
	urls := []string{}
	for _, r := range refs {
		if strings.TrimSpace(r.ImageURL.URL) == "" {
			return nil, fmt.Errorf("reference image URL is required")
		}
		urls = append(urls, r.ImageURL.URL)
	}
	return urls, nil
}

type canonicalFrame struct {
	FrameType string `json:"frame_type"`
	ImageURL  struct {
		URL string `json:"url"`
	} `json:"image_url"`
}

func videoFrames(payload map[string]any) ([]canonicalFrame, error) {
	var frames []canonicalFrame
	if raw, ok := payload["frame_images"]; ok {
		data, _ := json.Marshal(raw)
		if json.Unmarshal(data, &frames) != nil {
			return nil, fmt.Errorf("invalid frame images")
		}
	}
	for _, f := range frames {
		if strings.TrimSpace(f.ImageURL.URL) == "" {
			return nil, fmt.Errorf("frame URL is required")
		}
	}
	return frames, nil
}
func validateMediaVideo(provider string, ctx context.Context, p map[string]any) error {
	id, _ := p["model"].(string)
	if provider == "fal" && id == RetiredFalReferenceVideoModel {
		return ErrRetiredClip
	}
	m, err := catalogModel(provider, id, "video")
	if err != nil {
		return err
	}
	if err = m.validateVideo(p); err != nil {
		return err
	}
	for key := range p {
		switch key {
		case "model", "prompt", "duration", "aspect_ratio", "resolution", "generate_audio", "seed", "frame_images":
		default:
			return fmt.Errorf("%s does not support video field %s", provider, key)
		}
	}
	frames, err := videoFrames(p)
	if err != nil {
		return err
	}
	first := false
	for _, f := range frames {
		first = first || f.FrameType == "first_frame"
	}
	if provider == "fal" && strings.HasSuffix(id, "/image-to-video") && !first {
		return fmt.Errorf("selected fal model requires a first-frame image; generate a keyframe or select text-to-video")
	}
	if len(frames) > 0 && !first {
		return fmt.Errorf("a last frame requires a first frame")
	}
	return nil
}
func videoBytes(ctx context.Context, c MediaClient, id string, index int, base string) ([]byte, error) {
	_, urls, err := c.GetVideo(ctx, id)
	if err != nil {
		return nil, err
	}
	if index < 0 || index >= len(urls) {
		return nil, fmt.Errorf("provider returned no downloadable video")
	}
	return publicMedia(ctx, urls[index], 200<<20, base)
}
