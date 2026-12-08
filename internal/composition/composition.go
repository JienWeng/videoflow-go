// Package composition implements VideoFlow's versioned editing interchange. It
// deliberately supports a disclosed subset rather than discarding HTML effects.
package composition

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const RuntimeVersion = "0.9.33"
const SourceCommit = "e596be16c901639ce6c18032e56924a9d8e1967d"

//go:embed assets/Inter-400.woff2
var captionFont []byte

var safeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type Manifest struct {
	CaptionVariants []CaptionVariant `json:"caption_variants,omitempty"`
	Texts           []TextLayer      `json:"texts,omitempty"`
	CaptionStyle    string           `json:"caption_style"`
	Renderer        string           `json:"renderer"`
	Version         int              `json:"version"`
	Width           int              `json:"width"`
	Height          int              `json:"height"`
	FPS             int              `json:"fps"`
	Duration        float64          `json:"duration"`
	Clips           []Clip           `json:"clips"`
	Audio           []Clip           `json:"audio"`
	Captions        []Cue            `json:"captions"`
	Revision        string           `json:"revision,omitempty"`
}
type CaptionVariant struct {
	Language string `json:"language"`
	Captions []Cue  `json:"captions"`
}
type TextLayer struct {
	ID         string  `json:"id"`
	Text       string  `json:"text"`
	Start      float64 `json:"start"`
	End        float64 `json:"end"`
	Size       int     `json:"size"`
	Color      string  `json:"color"`
	Background string  `json:"background"`
	Font       string  `json:"font"`
	Position   string  `json:"position"`
}

var HexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (t TextLayer) Valid(duration float64) bool {
	return ValidID(t.ID) && strings.TrimSpace(t.Text) != "" && len(t.Text) <= 2000 && t.Start >= 0 && t.End > t.Start && t.End <= duration+0.002 && t.Size >= 12 && t.Size <= 160 && HexColor.MatchString(t.Color) && (t.Background == "transparent" || HexColor.MatchString(t.Background)) && (t.Font == "sans-serif" || t.Font == "serif" || t.Font == "monospace") && (t.Position == "top" || t.Position == "center" || t.Position == "bottom")
}
func (t TextLayer) CSS() string {
	top := "50%"
	if t.Position == "top" {
		top = "15%"
	}
	if t.Position == "bottom" {
		top = "80%"
	}
	return fmt.Sprintf("position:absolute;left:5%%;width:90%%;top:%s;transform:translateY(-50%%);text-align:center;white-space:pre-wrap;color:%s;background:%s;font:%dpx %s", top, t.Color, t.Background, t.Size, t.Font)
}

type Adjustments struct {
	Fit        string  `json:"fit"`
	Scale      float64 `json:"scale"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	Brightness float64 `json:"brightness"`
	Contrast   float64 `json:"contrast"`
	Saturation float64 `json:"saturation"`
	Opacity    float64 `json:"opacity"`
}

func (a Adjustments) Valid() bool {
	return (a.Fit == "contain" || a.Fit == "cover") && a.Scale >= 1 && a.Scale <= 4 && a.X >= 0 && a.X <= 100 && a.Y >= 0 && a.Y <= 100 && a.Brightness >= 0 && a.Brightness <= 2 && a.Contrast >= 0 && a.Contrast <= 2 && a.Saturation >= 0 && a.Saturation <= 2 && a.Opacity >= 0 && a.Opacity <= 1
}
func (a Adjustments) CSS() string {
	return fmt.Sprintf("object-fit:%s;object-position:%g%% %g%%;transform:scale(%g);transform-origin:%g%% %g%%;filter:brightness(%g) contrast(%g) saturate(%g);opacity:%g", a.Fit, a.X, a.Y, a.Scale, a.X, a.Y, a.Brightness, a.Contrast, a.Saturation, a.Opacity)
}
func (a Adjustments) CSSWithTransition() string {
	return fmt.Sprintf("object-fit:%s;object-position:%g%% %g%%;transform:scale(%g);transform-origin:%g%% %g%%;filter:brightness(var(--vf-tr-bright,1)) brightness(%g) contrast(%g) saturate(%g);opacity:calc(%g * var(--vf-tr-opacity,1))", a.Fit, a.X, a.Y, a.Scale, a.X, a.Y, a.Brightness, a.Contrast, a.Saturation, a.Opacity)
}

type Clip struct {
	Overlay            *OverlayBox  `json:"overlay,omitempty"`
	Volume             *float64     `json:"volume,omitempty"`
	FadeIn             float64      `json:"fade_in,omitempty"`
	FadeOut            float64      `json:"fade_out,omitempty"`
	Muted              bool         `json:"muted,omitempty"`
	Role               string       `json:"role,omitempty"`
	Adjustments        *Adjustments `json:"adjustments,omitempty"`
	HasAudio           bool         `json:"has_audio"`
	ID                 string       `json:"id"`
	AssetID            string       `json:"asset_id"`
	SHA256             string       `json:"sha256,omitempty"`
	Path               string       `json:"path,omitempty"`
	Start              float64      `json:"start"`
	Trim               float64      `json:"trim"`
	Duration           float64      `json:"duration"`
	OriginalDuration   float64      `json:"original_duration"`
	Speed              float64      `json:"speed"`
	Transition         string       `json:"transition,omitempty"`
	TransitionDuration float64      `json:"transition_duration,omitempty"`
	Width              int          `json:"width"`
	Height             int          `json:"height"`
}
type OverlayBox struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func (b OverlayBox) Valid() bool {
	return b.X >= 0 && b.Y >= 0 && b.Width > 0 && b.Height > 0 && b.X+b.Width <= 100 && b.Y+b.Height <= 100
}
func (b OverlayBox) CSS() string {
	return fmt.Sprintf("left:%g%%;top:%g%%;right:auto;bottom:auto;width:%g%%;height:%g%%", b.X, b.Y, b.Width, b.Height)
}

type Cue struct {
	SourceClipID string  `json:"source_clip_id,omitempty"`
	CharacterID  string  `json:"character_id,omitempty"`
	Language     string  `json:"language,omitempty"`
	ID           string  `json:"id"`
	UtteranceID  string  `json:"utterance_id"`
	Start        float64 `json:"start"`
	End          float64 `json:"end"`
	Text         string  `json:"text"`
	// Timing says how the time was found: "heard" (when the words are spoken in the
	// clip's own sound), "estimated" (spread over the shot) or "voice" (a voice-over
	// line speaks it). Scripted is the script's wording when Text shows what was
	// actually heard instead.
	Timing   string `json:"timing,omitempty"`
	Scripted string `json:"scripted,omitempty"`
}

func ValidID(s string) bool { return safeID.MatchString(s) }
func Load(root, project, revision string) (Manifest, error) {
	var m Manifest
	if !ValidID(project) || !ValidID(revision) {
		return m, fmt.Errorf("invalid project or revision")
	}
	b, e := os.ReadFile(filepath.Join(root, project, revision, "manifest.json"))
	if e == nil {
		e = json.Unmarshal(b, &m)
	}
	return m, e
}

const MaxCompositionDuration = 3600.0
const maxCompositionMediaBytes int64 = 2 << 30

// ValidateManifest normalizes optional defaults and validates all structural, timing,
// transition, audio, overlay, adjustment, caption, text, and variant fields on m.
func ValidateManifest(m *Manifest) error {
	if m == nil {
		return fmt.Errorf("missing manifest")
	}
	if m.Version != 1 || m.Width < 16 || m.Width > 3840 || m.Height < 16 || m.Height > 3840 || m.FPS < 1 || m.FPS > 60 || !(m.Duration > 0 && m.Duration <= MaxCompositionDuration) {
		return fmt.Errorf("invalid manifest dimensions, version or duration")
	}
	if m.CaptionStyle == "" {
		m.CaptionStyle = "default"
	}
	switch m.CaptionStyle {
	case "default", "compact", "large":
	default:
		return fmt.Errorf("unsupported caption style; use default, compact or large")
	}
	seen := map[string]bool{}
	checkClips := func(clips []Clip) error {
		for i := range clips {
			c := &clips[i]
			if !ValidID(c.ID) || seen[c.ID] {
				return fmt.Errorf("clip id %q is missing, not allowed, or used twice", c.ID)
			}
			if !ValidID(c.AssetID) {
				return fmt.Errorf("clip %s has an invalid media id", c.ID)
			}
			if c.Speed == 0 {
				c.Speed = 1
			}
			if c.Speed < 0.5 || c.Speed > 2.0 {
				return fmt.Errorf("clip %s speed %v must be between 0.5 and 2.0", c.ID, c.Speed)
			}
			if !(c.Start >= 0 && c.Trim >= 0 && c.Duration > 0) {
				return fmt.Errorf("clip %s needs a start and trim of 0 or more and a length above 0 (start %.3fs, trim %.3fs, length %.3fs)", c.ID, c.Start, c.Trim, c.Duration)
			}
			switch c.Transition {
			case "", "none":
				c.Transition = ""
				c.TransitionDuration = 0
			case "crossfade", "fade_black":
				if c.TransitionDuration == 0 {
					c.TransitionDuration = min(0.5, c.Duration/2)
				}
				if c.Duration < 0.1 {
					if c.TransitionDuration <= 0 || c.TransitionDuration > c.Duration+0.002 {
						return fmt.Errorf("clip %s transition duration %.2gs must fit within clip duration %.2gs", c.ID, c.TransitionDuration, c.Duration)
					}
				} else {
					if c.TransitionDuration < 0.1 || c.TransitionDuration > 2.0 {
						return fmt.Errorf("clip %s transition duration %.2g must be between 0.1 and 2.0 seconds", c.ID, c.TransitionDuration)
					}
					if c.TransitionDuration > c.Duration+0.002 {
						return fmt.Errorf("clip %s transition duration %.2gs exceeds clip duration %.2gs", c.ID, c.TransitionDuration, c.Duration)
					}
				}
			default:
				return fmt.Errorf("clip %s has unsupported transition %q; use crossfade, fade_black, or none", c.ID, c.Transition)
			}
			// Times are kept to milliseconds, so a clip may end a hair past a rounded length.
			if c.Start+c.Duration > m.Duration+0.002 {
				return fmt.Errorf("clip %s ends at %.3fs, after the end of the video (%.3fs); lengthen the video or shorten the clip", c.ID, c.Start+c.Duration, m.Duration)
			}
			if c.Volume != nil && !(*c.Volume >= 0 && *c.Volume <= 1) {
				return fmt.Errorf("clip %s audio volume %.3g must be between 0 and 1", c.ID, *c.Volume)
			}
			switch strings.ToLower(strings.TrimSpace(c.Role)) {
			case "", "dialogue", "voiceover", "sfx", "ambience", "music":
				c.Role = strings.ToLower(strings.TrimSpace(c.Role))
			default:
				return fmt.Errorf("clip %s has unsupported role %q", c.ID, c.Role)
			}
			if !(c.FadeIn >= 0 && c.FadeOut >= 0 && c.FadeIn+c.FadeOut <= c.Duration+0.002) {
				return fmt.Errorf("clip %s fades (fade_in %.3gs + fade_out %.3gs) must be >= 0 and fit within duration %.3gs", c.ID, c.FadeIn, c.FadeOut, c.Duration)
			}
			if c.Adjustments != nil && !c.Adjustments.Valid() {
				return fmt.Errorf("invalid framing or color adjustment")
			}
			if c.Overlay != nil && !c.Overlay.Valid() {
				return fmt.Errorf("invalid overlay placement")
			}
			seen[c.ID] = true
		}
		return nil
	}
	if err := checkClips(m.Clips); err != nil {
		return err
	}
	if err := checkClips(m.Audio); err != nil {
		return err
	}
	for _, c := range m.Captions {
		if !ValidID(c.ID) || seen[c.ID] || !(c.Start >= 0 && c.End > c.Start && c.End <= m.Duration+0.002) || strings.TrimSpace(c.Text) == "" {
			return fmt.Errorf("captions require unique IDs and explicit valid timings")
		}
		seen[c.ID] = true
	}
	for _, t := range m.Texts {
		if !t.Valid(m.Duration) || seen[t.ID] {
			return fmt.Errorf("invalid text layer")
		}
		seen[t.ID] = true
	}
	if len(m.CaptionVariants) > 30 {
		return fmt.Errorf("too many caption variants")
	}
	for _, variant := range m.CaptionVariants {
		if strings.TrimSpace(variant.Language) == "" || len(variant.Language) > 80 || len(variant.Captions) > 500 {
			return fmt.Errorf("invalid caption variant")
		}
		ids := map[string]bool{}
		for _, cue := range variant.Captions {
			if !ValidID(cue.ID) || ids[cue.ID] || !(cue.Start >= 0 && cue.End > cue.Start && cue.End <= m.Duration+0.002) || strings.TrimSpace(cue.Text) == "" {
				return fmt.Errorf("invalid translated caption timings")
			}
			ids[cue.ID] = true
		}
	}
	return nil
}

func Save(root, project string, m Manifest, sources map[string]string) (string, error) {
	if !ValidID(project) {
		return "", fmt.Errorf("invalid manifest dimensions, version or duration")
	}
	if err := ValidateManifest(&m); err != nil {
		return "", err
	}
	mediaSources := map[string]string{}
	counted := map[string]bool{}
	hashes := map[string]string{}
	var totalBytes int64
	prepare := func(clips []Clip) error {
		for i := range clips {
			c := &clips[i]
			if c.OriginalDuration == 0 {
				c.OriginalDuration = c.Duration
			}
			p, ok := sources[c.AssetID]
			if !ok {
				return fmt.Errorf("asset %s unavailable in project", c.AssetID)
			}
			ext := strings.ToLower(filepath.Ext(p))
			if isStillImage(ext) {
				// A still can be held for any length; its "original" length covers playback span at any speed.
				c.Trim, c.OriginalDuration = 0, c.Duration*c.Speed
			}
			// Allow rounding: clip lengths are kept to milliseconds, probes are finer.
			span := c.Duration * c.Speed
			if c.Trim+span > c.OriginalDuration+0.02 {
				if c.Speed != 1 {
					return fmt.Errorf("clip %s uses %.3fs of its media (from %.3fs in, for %.3fs at %gx) but the media is only %.3fs long; make the clip shorter or trim less", c.ID, c.Trim+span, c.Trim, c.Duration, c.Speed, c.OriginalDuration)
				}
				return fmt.Errorf("clip %s uses %.3fs of its media (from %.3fs in, for %.3fs) but the media is only %.3fs long; make the clip shorter or trim less", c.ID, c.Trim+c.Duration, c.Trim, c.Duration, c.OriginalDuration)
			}
			switch ext {
			case ".mp4", ".webm", ".mov", ".png", ".jpg", ".jpeg", ".webp", ".wav", ".mp3", ".m4a", ".ogg", ".aac", ".flac", ".opus":
			default:
				return fmt.Errorf("unsupported asset format")
			}
			info, e := os.Lstat(p)
			if e != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("source must be a regular local file")
			}
			if !counted[p] {
				counted[p] = true
				totalBytes += info.Size()
				if totalBytes > maxCompositionMediaBytes {
					return fmt.Errorf("composition unique source media exceeds 2 GiB")
				}
			}
			sha, hasHash := hashes[p]
			if !hasHash {
				sha, e = hashFileSHA256(p)
				if e != nil {
					return e
				}
				hashes[p] = sha
			}
			c.SHA256 = sha
			c.Path = "assets/" + c.SHA256 + ext
			mediaSources[c.Path] = p
		}
		return nil
	}
	if e := prepare(m.Clips); e != nil {
		return "", e
	}
	if e := prepare(m.Audio); e != nil {
		return "", e
	}
	m.Renderer = "videoflow-hyperframes-v1:" + SourceCommit
	m.Revision = ""
	b, _ := json.Marshal(m)
	sum := sha256.Sum256(b)
	revision := hex.EncodeToString(sum[:])
	m.Revision = revision
	b, _ = json.MarshalIndent(m, "", "  ")
	dir := filepath.Join(root, project, revision)
	if e := os.MkdirAll(filepath.Join(dir, "assets"), 0700); e != nil {
		return "", e
	}
	if e := replaceFile(filepath.Join(dir, "assets", "captions.woff2"), captionFont); e != nil {
		return "", e
	}
	for dstRel, srcPath := range mediaSources {
		if e := replaceFileFromSource(filepath.Join(dir, dstRel), srcPath); e != nil {
			return "", e
		}
	}
	if e := replaceFile(filepath.Join(dir, "index.html"), []byte(Document(m))); e != nil {
		return "", e
	}
	return revision, replaceFile(filepath.Join(dir, "manifest.json"), b)
}

func hashFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func replaceFileFromSource(dst, src string) error {
	if _, err := os.Lstat(dst); err == nil {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".saving-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(tmpPath)
	if err := os.Link(src, tmpPath); err == nil {
		if err := os.Rename(tmpPath, dst); err == nil {
			return nil
		}
		_ = os.Remove(tmpPath)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.CreateTemp(filepath.Dir(dst), ".saving-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = io.Copy(f, in); err == nil {
		err = f.Chmod(0600)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), dst)
}

// replaceFile swaps in a complete file. Saving an edit again rewrites its
// revision, which a render may be reading; writing in place would show that
// render a truncated clip, and it would freeze on the clip's last frame.
func replaceFile(path string, data []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".saving-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(data); e == nil {
		e = f.Chmod(0600)
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
func Document(m Manifest) string {
	var b strings.Builder
	// Caption size follows the video's short side so text reads the same on a
	// 640p preview and a 1080p export (about 5% of the short side by default).
	short := m.Width
	if m.Height < short {
		short = m.Height
	}
	factor := 0.05
	switch m.CaptionStyle {
	case "compact":
		factor = 0.036
	case "large":
		factor = 0.07
	}
	captionSize := int(float64(short)*factor + 0.5)
	var transitionCSS strings.Builder
	hasCrossfade, hasFadeBlack := false, false
	for _, c := range m.Clips {
		if c.Duration <= 0 {
			continue
		}
		adjCSS := ""
		if c.Adjustments == nil {
			adjCSS = "opacity:var(--vf-tr-opacity,1);filter:brightness(var(--vf-tr-bright,1));"
		}
		switch c.Transition {
		case "crossfade":
			td := c.TransitionDuration
			if td <= 0 {
				td = min(0.5, c.Duration/2)
			}
			if td > c.Duration {
				td = c.Duration
			}
			if td > 0 {
				hasCrossfade = true
				fmt.Fprintf(&transitionCSS, `[id="%s"]{%sanimation:vf-crossfade %gs ease-out both;animation-delay:%gs}`, html.EscapeString(c.ID), adjCSS, td, c.Start)
			}
		case "fade_black":
			td := c.TransitionDuration
			if td <= 0 {
				td = min(0.5, c.Duration/2)
			}
			if td > c.Duration {
				td = c.Duration
			}
			if td > 0 {
				hasFadeBlack = true
				fmt.Fprintf(&transitionCSS, `[id="%s"]{%sanimation:vf-fade-black %gs ease-out both;animation-delay:%gs}`, html.EscapeString(c.ID), adjCSS, td, c.Start)
			}
		}
	}
	extraStyle := ""
	if hasCrossfade || hasFadeBlack {
		extraStyle += `@property --vf-tr-opacity{syntax:"<number>";inherits:false;initial-value:1}`
		extraStyle += `@property --vf-tr-bright{syntax:"<number>";inherits:false;initial-value:1}`
		if hasCrossfade {
			extraStyle += "@keyframes vf-crossfade{from{--vf-tr-opacity:0}to{--vf-tr-opacity:1}}"
		}
		if hasFadeBlack {
			extraStyle += "@keyframes vf-fade-black{0%{--vf-tr-opacity:0;--vf-tr-bright:0}100%{--vf-tr-opacity:1;--vf-tr-bright:1}}"
		}
		extraStyle += transitionCSS.String()
	}
	fmt.Fprintf(&b, `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; media-src 'self' blob:; img-src 'self' blob: data:; script-src 'self' 'unsafe-inline' blob:; connect-src 'self'; worker-src blob:; font-src 'self' data:; style-src 'unsafe-inline'"><style>@font-face{font-family:VideoFlowCaptions;src:url(assets/captions.woff2)}html,body{margin:0;background:#111}#root{position:relative;overflow:hidden;width:%dpx;height:%dpx}.clip{position:absolute;inset:0;width:100%%;height:100%%;object-fit:contain}.caption{inset:auto 5%% 8%%;height:auto;width:90%%;color:white;text-align:center;font:700 %dpx/1.25 VideoFlowCaptions,sans-serif;text-shadow:-2px -2px 0 #000,2px -2px 0 #000,-2px 2px 0 #000,2px 2px 0 #000,0 3px 8px rgba(0,0,0,.8)}%s</style></head><body><div id="root" data-composition-id="root" data-no-timeline data-width="%d" data-height="%d" data-duration="%g" data-fps="%d">`, m.Width, m.Height, captionSize, extraStyle, m.Width, m.Height, m.Duration, m.FPS)
	for _, group := range []struct {
		clips []Clip
		audio bool
	}{{m.Clips, false}, {m.Audio, true}} {
		for _, c := range group.clips {
			tag := "video"
			if group.audio {
				tag = "audio"
			} else if strings.Contains(".png.jpg.jpeg.webp", filepath.Ext(c.Path)) {
				tag = "img"
			}
			audioAttribute := "muted"
			if c.HasAudio && !c.Muted {
				audioAttribute = `data-has-audio="true"`
			}
			if c.Volume != nil {
				audioAttribute += fmt.Sprintf(` data-volume="%g"`, *c.Volume)
			}
			if c.FadeIn > 0 {
				audioAttribute += fmt.Sprintf(` data-fade-in="%g"`, c.FadeIn)
			}
			if c.FadeOut > 0 {
				audioAttribute += fmt.Sprintf(` data-fade-out="%g"`, c.FadeOut)
			}
			rateAttr := ""
			if c.Speed > 0 && c.Speed != 1 {
				rateAttr = fmt.Sprintf(` data-playback-rate="%g"`, c.Speed)
			}
			style := ""
			if c.Adjustments != nil && c.Adjustments.Valid() {
				adjStyle := c.Adjustments.CSS()
				if c.Transition == "crossfade" || c.Transition == "fade_black" {
					adjStyle = c.Adjustments.CSSWithTransition()
				}
				style = ` style="` + adjStyle + `"`
			}
			if c.Overlay != nil && c.Overlay.Valid() {
				style = ` style="` + c.Overlay.CSS() + `;` + strings.TrimSuffix(strings.TrimPrefix(style, ` style="`), `"`) + `"`
			}
			fmt.Fprintf(&b, `<%s id="%s" class="clip"%s src="%s" data-start="%g" data-duration="%g" data-media-start="%g"%s %s></%s>`, tag, c.ID, style, c.Path, c.Start, c.Duration, c.Trim, rateAttr, audioAttribute, tag)
		}
	}
	for _, c := range m.Captions {
		fmt.Fprintf(&b, `<div id="%s" class="clip caption" data-start="%g" data-duration="%g">%s</div>`, c.ID, c.Start, c.End-c.Start, html.EscapeString(c.Text))
	}
	for _, t := range m.Texts {
		if t.Valid(m.Duration) {
			fmt.Fprintf(&b, `<div id="%s" style="%s" data-start="%g" data-duration="%g">%s</div>`, t.ID, t.CSS(), t.Start, t.End-t.Start, html.EscapeString(t.Text))
		}
	}
	b.WriteString("</div></body></html>")
	return b.String()
}

// Verify refuses local source edits or replaced imported media. Edits must be
// saved through a new manifest revision before any preview/render operation.
func Verify(dir string, m Manifest) error {
	fontData, fontErr := os.ReadFile(filepath.Join(dir, "assets", "captions.woff2"))
	if fontErr != nil || string(fontData) != string(captionFont) {
		return fmt.Errorf("caption font changed")
	}
	revision := m.Revision
	m.Revision = ""
	b, _ := json.Marshal(m)
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != revision {
		return fmt.Errorf("manifest revision mismatch")
	}
	m.Revision = revision
	b, e := os.ReadFile(filepath.Join(dir, "index.html"))
	// Edits saved before the caption font was allowed inline carry the earlier policy.
	current := Document(m)
	if earlier := strings.Replace(current, "font-src 'self' data:", "font-src 'self'", 1); e != nil || (string(b) != current && string(b) != earlier) {
		return fmt.Errorf("composition source changed; save a new manifest revision")
	}
	for _, track := range [][]Clip{m.Clips, m.Audio} {
		for _, c := range track {
			ext := filepath.Ext(c.Path)
			if c.Path != "assets/"+c.SHA256+ext || !safeID.MatchString(c.SHA256) {
				return fmt.Errorf("invalid asset path")
			}
			p := filepath.Join(dir, c.Path)
			info, e := os.Lstat(p)
			if e != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("invalid source asset")
			}
			sum, e := hashFileSHA256(p)
			if e != nil {
				return e
			}
			if sum != c.SHA256 {
				return fmt.Errorf("source asset changed")
			}
		}
	}
	return nil
}

func isStillImage(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp":
		return true
	}
	return false
}
