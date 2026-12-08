package providers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// CustomMediaClient talks to any user-configured OpenAI-compatible image/video generation endpoint
// (self-hosted ComfyUI/vLLM/Diffusers wrappers, Sora/Veo gateways, internal proxies, etc.).
type CustomMediaClient struct {
	mediaHTTP
	model string
}

func NewCustomMediaClient(key, base, model string) *CustomMediaClient {
	h := newMediaHTTP(key, base, "Custom provider", "Bearer ")
	h.limit = 200 << 20
	return &CustomMediaClient{mediaHTTP: h, model: model}
}

func customCapabilitiesModel(id, kind string) Model {
	m := Model{ID: id, Name: id, GenerateAudio: true}
	m.Architecture.Output = []string{kind}
	m.Architecture.Input = []string{"text", "image"}
	if kind == "video" {
		for n := 1; n <= 60; n++ {
			m.Durations = append(m.Durations, n)
		}
		m.AspectRatios = []string{"16:9", "9:16", "1:1", "4:3", "3:4", "4:5", "21:9"}
		m.Resolutions = []string{"480p", "720p", "1080p", "4k"}
		m.FrameImages = []string{"first_frame", "last_frame"}
		m.ReferenceImages = 8
	} else {
		m.AspectRatios = []string{"auto", "21:9", "16:9", "3:2", "4:3", "5:4", "1:1", "4:5", "3:4", "2:3", "9:16"}
		m.SupportedParameters, _ = json.Marshal(map[string]any{
			"aspect_ratio":     map[string]any{"type": "enum", "values": m.AspectRatios},
			"input_references": map[string]any{"type": "range", "min": 1, "max": 14},
		})
	}
	return m
}

func (c *CustomMediaClient) Models(ctx context.Context, kind string) ([]Model, error) {
	if c.base == "" {
		return []Model{}, nil
	}
	raw, err := c.request(ctx, http.MethodGet, "/models", nil)
	if err != nil {
		var httpErr *HTTPError
		if errors.As(err, &httpErr) && httpErr.Status == http.StatusNotFound {
			return []Model{}, nil
		}
		return nil, err
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return []Model{}, nil
	}
	k := kind
	if k != "image" {
		k = "video"
	}
	out := make([]Model, 0, len(parsed.Data))
	for _, item := range parsed.Data {
		if ValidCustomModelSlug(item.ID) {
			out = append(out, customCapabilitiesModel(item.ID, k))
		}
	}
	return out, nil
}

func (c *CustomMediaClient) Model(_ context.Context, id, kind string) (*Model, error) {
	if !ValidCustomModelSlug(id) {
		return nil, fmt.Errorf("custom model %q is invalid", id)
	}
	k := kind
	if k != "image" {
		k = "video"
	}
	m := customCapabilitiesModel(id, k)
	return &m, nil
}

func (c *CustomMediaClient) ValidateImage(_ context.Context, p map[string]any) error {
	id := stringValue(p["model"])
	if !ValidCustomModelSlug(id) {
		return fmt.Errorf("custom image model ID is invalid")
	}
	if strings.TrimSpace(stringValue(p["prompt"])) == "" {
		return fmt.Errorf("image prompt is required")
	}
	return nil
}

func (c *CustomMediaClient) GenerateImages(ctx context.Context, p map[string]any) ([]GeneratedImage, error) {
	if err := c.ValidateImage(ctx, p); err != nil {
		return nil, err
	}
	body := map[string]any{
		"model":  stringValue(p["model"]),
		"prompt": stringValue(p["prompt"]),
		"n":      1,
	}
	if a := stringValue(p["aspect_ratio"]); a != "" {
		body["aspect_ratio"] = a
	}
	if refs, err := imageReferences(p); err == nil && len(refs) > 0 {
		body["image_urls"] = refs
	}
	raw, err := c.request(ctx, http.MethodPost, "/images/generations", body)
	if err != nil {
		return nil, err
	}
	var res struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
			URL     string `json:"url"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &res) != nil || len(res.Data) == 0 {
		return nil, fmt.Errorf("custom provider returned no images")
	}
	out := make([]GeneratedImage, 0, len(res.Data))
	for _, item := range res.Data {
		var data []byte
		if item.B64JSON != "" {
			data, err = base64.StdEncoding.DecodeString(item.B64JSON)
			if err != nil {
				return nil, fmt.Errorf("custom provider returned damaged base64 image")
			}
		} else if item.URL != "" {
			data, err = publicMedia(ctx, item.URL, 32<<20, c.base)
			if err != nil {
				return nil, err
			}
		} else {
			continue
		}
		kind := http.DetectContentType(data)
		if !strings.HasPrefix(kind, "image/") {
			return nil, fmt.Errorf("custom provider returned non-image data (%s)", kind)
		}
		out = append(out, GeneratedImage{Data: data, MediaType: kind})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("custom provider returned no images")
	}
	return out, nil
}

func (c *CustomMediaClient) ValidateVideo(_ context.Context, p map[string]any) error {
	id := stringValue(p["model"])
	if !ValidCustomModelSlug(id) {
		return fmt.Errorf("custom video model %q is invalid", id)
	}
	if strings.TrimSpace(stringValue(p["prompt"])) == "" {
		return fmt.Errorf("video prompt is required")
	}
	if _, err := videoFrames(p); err != nil {
		return err
	}
	if _, err := referenceImageURLs(p); err != nil {
		return err
	}
	return nil
}

func (c *CustomMediaClient) CreateVideo(ctx context.Context, p map[string]any) (string, error) {
	if err := c.ValidateVideo(ctx, p); err != nil {
		return "", err
	}
	body := map[string]any{
		"model":  stringValue(p["model"]),
		"prompt": stringValue(p["prompt"]),
	}
	for _, key := range []string{"duration", "aspect_ratio", "resolution", "generate_audio", "seed", "frame_images", "image_urls", "audio_urls"} {
		if v, ok := p[key]; ok && v != nil {
			body[key] = v
		}
	}
	raw, err := c.request(ctx, http.MethodPost, "/videos", body)
	if err != nil {
		return "", err
	}
	var res struct {
		ID        string `json:"id"`
		RequestID string `json:"request_id"`
		TaskID    string `json:"task_id"`
	}
	_ = json.Unmarshal(raw, &res)
	id := res.ID
	if id == "" {
		id = res.RequestID
	}
	if id == "" {
		id = res.TaskID
	}
	if id == "" || strings.ContainsAny(id, "/\\?#") {
		return "", fmt.Errorf("custom provider returned no video job ID")
	}
	return id, nil
}

func (c *CustomMediaClient) GetVideo(ctx context.Context, id string) (string, []string, error) {
	if id == "" || strings.ContainsAny(id, "/\\?#") {
		return "", nil, fmt.Errorf("invalid custom video job ID")
	}
	raw, err := c.request(ctx, http.MethodGet, "/videos/"+url.PathEscape(id), nil)
	if err != nil {
		return "", nil, err
	}
	var res struct {
		Status   string          `json:"status"`
		URL      string          `json:"url"`
		VideoURL string          `json:"video_url"`
		Error    json.RawMessage `json:"error"`
		Video    struct {
			URL string `json:"url"`
		} `json:"video"`
		Output struct {
			URL string `json:"url"`
		} `json:"output"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return "", nil, fmt.Errorf("custom provider returned invalid video status JSON")
	}
	normalized := normalizeOpenRouterStatus(res.Status)
	if normalized == "failed" {
		msg := redactSecret(string(res.Error), c.key)
		return "failed", nil, fmt.Errorf("custom provider video failed: %s", msg)
	}
	if normalized == "pending" || normalized == "running" {
		return normalized, nil, nil
	}
	if normalized != "completed" {
		return "", nil, fmt.Errorf("unknown custom provider job status %q", res.Status)
	}
	link := res.VideoURL
	if link == "" {
		link = res.URL
	}
	if link == "" {
		link = res.Video.URL
	}
	if link == "" {
		link = res.Output.URL
	}
	if link == "" {
		link = strings.TrimRight(c.base, "/") + "/videos/" + url.PathEscape(id) + "/content"
	}
	return "completed", []string{link}, nil
}

func (c *CustomMediaClient) VideoContent(ctx context.Context, id string, index int) ([]byte, error) {
	if index != 0 {
		return nil, fmt.Errorf("provider returned no downloadable video")
	}
	_, urls, err := c.GetVideo(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(urls) == 0 {
		return nil, fmt.Errorf("provider returned no downloadable video")
	}
	link := urls[0]
	var data []byte
	contentPrefix := strings.TrimRight(c.base, "/") + "/videos/"
	if strings.HasPrefix(link, contentPrefix) {
		rel := strings.TrimPrefix(link, strings.TrimRight(c.base, "/"))
		data, err = c.request(ctx, http.MethodGet, rel, nil)
	} else {
		data, err = publicMedia(ctx, link, 200<<20, c.base)
	}
	if err != nil {
		return nil, err
	}
	kind := http.DetectContentType(data)
	if !strings.HasPrefix(kind, "video/") && !strings.HasPrefix(kind, "application/octet-stream") {
		return nil, fmt.Errorf("custom provider returned non-video content (%s)", kind)
	}
	return data, nil
}

func (c *CustomMediaClient) CancelVideo(ctx context.Context, id string) error {
	if id == "" || strings.ContainsAny(id, "/\\?#") {
		return fmt.Errorf("invalid custom video job ID")
	}
	_, err := c.request(ctx, http.MethodDelete, "/videos/"+url.PathEscape(id), nil)
	return err
}
