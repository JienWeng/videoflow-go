package media

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type MediaEngine struct {
	ffmpegPath  string
	ffprobePath string
}

func NewMediaEngine() *MediaEngine {
	ffmpeg, _ := exec.LookPath("ffmpeg")
	ffprobe, _ := exec.LookPath("ffprobe")
	return &MediaEngine{ffmpegPath: ffmpeg, ffprobePath: ffprobe}
}

func (m *MediaEngine) Available() bool {
	return m != nil && m.ffmpegPath != ""
}

func (m *MediaEngine) ProbeAvailable() bool {
	return m != nil && m.ffprobePath != ""
}

func (m *MediaEngine) runFFmpeg(ctx context.Context, timeout time.Duration, stdin []byte, args ...string) ([]byte, error) {
	if !m.Available() {
		return nil, fmt.Errorf("ffmpeg is not installed")
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, m.ffmpegPath, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.Bytes(), fmt.Errorf("%s", msg)
	}
	return out.Bytes(), nil
}

func (m *MediaEngine) ExtractAudio(ctx context.Context, videoPath, destPath string) error {
	if !m.Available() {
		return fmt.Errorf("FFmpeg is required to extract video audio")
	}
	if _, err := m.runFFmpeg(ctx, 0, nil, "-y", "-i", videoPath, "-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", destPath); err != nil {
		return fmt.Errorf("extract audio: %w", err)
	}
	return nil
}

// InspectMedia returns the duration of a local audio or video file, or an error when it
// does not contain the expected stream kind.
func (m *MediaEngine) InspectMedia(ctx context.Context, path, kind string) (float64, error) {
	if !m.ProbeAvailable() {
		return 0, fmt.Errorf("FFprobe could not inspect media; install FFmpeg and provide valid audio/video")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, m.ffprobePath, "-v", "error", "-protocol_whitelist", "file,pipe", "-format_whitelist", "wav,mp3,flac,mov,matroska,webm", "-show_entries", "format=duration:stream=codec_type", "-of", "json", path).Output()
	if err != nil || len(raw) > 1<<20 {
		return 0, fmt.Errorf("FFprobe could not inspect media; install FFmpeg and provide valid audio/video")
	}
	var info struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Kind string `json:"codec_type"`
		} `json:"streams"`
	}
	if err = json.Unmarshal(raw, &info); err != nil {
		return 0, fmt.Errorf("invalid media metadata")
	}
	seconds, err := strconv.ParseFloat(info.Format.Duration, 64)
	if err != nil || seconds <= 0 || math.IsInf(seconds, 0) || math.IsNaN(seconds) {
		return 0, fmt.Errorf("invalid media duration")
	}
	audio, video := false, false
	for _, stream := range info.Streams {
		audio = audio || stream.Kind == "audio"
		video = video || stream.Kind == "video"
	}
	if (kind == "video" && !video) || (kind == "audio" && (!audio || video)) {
		return 0, fmt.Errorf("expected %s media stream", kind)
	}
	return seconds, nil
}

// ProbeDuration returns the duration in seconds of any local media file supported by ffprobe.
func (m *MediaEngine) ProbeDuration(ctx context.Context, path string) (float64, error) {
	if !m.ProbeAvailable() {
		return 0, fmt.Errorf("ffprobe is not installed")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, m.ffprobePath, "-v", "error", "-protocol_whitelist", "file,pipe", "-show_entries", "format=duration", "-of", "json", path).Output()
	if err != nil || len(raw) > 1<<20 {
		return 0, fmt.Errorf("ffprobe could not read duration")
	}
	var info struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err = json.Unmarshal(raw, &info); err != nil {
		return 0, err
	}
	seconds, err := strconv.ParseFloat(info.Format.Duration, 64)
	if err != nil || seconds <= 0 || math.IsInf(seconds, 0) || math.IsNaN(seconds) {
		return 0, fmt.Errorf("invalid duration")
	}
	return seconds, nil
}

func (m *MediaEngine) TrimAudioMP3(ctx context.Context, sourcePath, destPath string, seconds int) error {
	_, err := m.runFFmpeg(ctx, 30*time.Second, nil, "-v", "error", "-y", "-protocol_whitelist", "file,pipe", "-i", sourcePath, "-t", fmt.Sprint(seconds), "-vn", "-ac", "1", "-ar", "44100", "-b:a", "96k", "-f", "mp3", destPath)
	return err
}

func (m *MediaEngine) SpeedAudioMP3(ctx context.Context, inPath, outPath string, tempo, maxTempo float64) error {
	if !(tempo > 1 && tempo <= maxTempo) {
		return fmt.Errorf("a voice line is sped up at most %.2f×", maxTempo)
	}
	if _, err := m.runFFmpeg(ctx, 30*time.Second, nil, "-v", "error", "-nostdin", "-protocol_whitelist", "file", "-i", inPath, "-vn", "-filter:a", fmt.Sprintf("atempo=%.3f", tempo), "-ac", "1", "-ar", "44100", "-b:a", "128k", "-f", "mp3", "-y", outPath); err != nil {
		return fmt.Errorf("could not speed up the voice line; install FFmpeg (%v)", err)
	}
	return nil
}

func (m *MediaEngine) WAVToMP3(ctx context.Context, wav []byte) ([]byte, error) {
	out, err := m.runFFmpeg(ctx, 30*time.Second, wav, "-v", "error", "-protocol_whitelist", "pipe", "-f", "wav", "-i", "pipe:0", "-vn", "-ac", "1", "-ar", "44100", "-b:a", "128k", "-f", "mp3", "pipe:1")
	if err != nil || len(out) == 0 {
		return nil, fmt.Errorf("could not turn Google Gemini speech into MP3; install FFmpeg (%v)", err)
	}
	return out, nil
}

func (m *MediaEngine) ConcatAudioMP3(ctx context.Context, files []string, outPath string, leadSeconds, gapSeconds float64) error {
	args := []string{"-v", "error", "-nostdin", "-protocol_whitelist", "file,lavfi", "-f", "lavfi", "-t", fmt.Sprintf("%.3f", leadSeconds), "-i", "anullsrc=r=44100:cl=mono"}
	filter := "[0:a]aformat=sample_rates=44100:channel_layouts=mono[a0];"
	labels := "[a0]"
	for i, file := range files {
		args = append(args, "-i", file)
		filter += fmt.Sprintf("[%d:a]aresample=44100,aformat=sample_rates=44100:channel_layouts=mono,apad=pad_dur=%.3f[a%d];", i+1, gapSeconds, i+1)
		labels += fmt.Sprintf("[a%d]", i+1)
	}
	filter += fmt.Sprintf("%sconcat=n=%d:v=0:a=1[out]", labels, len(files)+1)
	args = append(args, "-filter_complex", filter, "-map", "[out]", "-ac", "1", "-ar", "44100", "-b:a", "128k", "-f", "mp3", "-y", outPath)
	if _, err := m.runFFmpeg(ctx, 60*time.Second, nil, args...); err != nil {
		return fmt.Errorf("could not join the voice lines; install FFmpeg (%v)", err)
	}
	return nil
}

func (m *MediaEngine) ExtractTailFramePNG(ctx context.Context, videoPath string, cutAt float64) ([]byte, error) {
	dur, _ := m.ProbeDuration(ctx, videoPath)
	ts := 0.0
	if cutAt > 0 && (dur <= 0 || cutAt <= dur) {
		ts = math.Max(0, cutAt-0.04)
	} else if dur > 0.08 {
		ts = dur - 0.04
	}
	tsArg := strconv.FormatFloat(ts, 'f', 3, 64)
	if out, err := m.runFFmpeg(ctx, 0, nil, "-y", "-v", "error", "-ss", tsArg, "-i", videoPath, "-frames:v", "1", "-f", "image2pipe", "-vcodec", "png", "-"); err == nil && len(out) > 0 {
		return out, nil
	}
	out, err := m.runFFmpeg(ctx, 0, nil, "-y", "-v", "error", "-sseof", "-0.1", "-i", videoPath, "-frames:v", "1", "-f", "image2pipe", "-vcodec", "png", "-")
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty tail frame output")
	}
	return out, nil
}

func (m *MediaEngine) SampleJPEG(ctx context.Context, timeout time.Duration, inPath, outPattern, filter string, frames int, seekSeconds *float64, overwrite bool) error {
	args := []string{"-v", "error", "-nostdin", "-threads", "2", "-protocol_whitelist", "file,pipe"}
	if seekSeconds != nil {
		args = append(args, "-ss", strconv.FormatFloat(*seekSeconds, 'f', 2, 64))
	}
	args = append(args, "-i", inPath, "-an", "-sn", "-vf", filter, "-frames:v", strconv.Itoa(frames), "-q:v", "4")
	if overwrite {
		args = append(args, "-y")
	}
	args = append(args, outPattern)
	_, err := m.runFFmpeg(ctx, timeout, nil, args...)
	return err
}

// ExtractVideoThumbnail writes a scaled JPEG frame from videoPath to destPath atomically.
func (m *MediaEngine) ExtractVideoThumbnail(ctx context.Context, videoPath, destPath string, maxWidth int) error {
	if !m.Available() {
		return fmt.Errorf("ffmpeg is not installed")
	}
	if maxWidth <= 0 {
		maxWidth = 640
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		return err
	}
	tmp := destPath + ".tmp.jpg"
	scale := fmt.Sprintf("scale='min(%d,iw)':-2", maxWidth)
	tryAt := func(seek string) error {
		_ = os.Remove(tmp)
		args := []string{"-v", "error", "-nostdin", "-y", "-ss", seek, "-i", videoPath, "-frames:v", "1", "-vf", scale, "-q:v", "4", "-f", "image2", tmp}
		if _, err := m.runFFmpeg(ctx, 15*time.Second, nil, args...); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		info, err := os.Stat(tmp)
		if err != nil || info.Size() == 0 {
			_ = os.Remove(tmp)
			return fmt.Errorf("empty thumbnail frame")
		}
		return nil
	}
	if err := tryAt("0.5"); err != nil {
		if err2 := tryAt("0"); err2 != nil {
			return err2
		}
	}
	if err := os.Rename(tmp, destPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (m *MediaEngine) SampleClipFrames(ctx context.Context, videoPath, dir string) ([]string, error) {
	if !m.Available() {
		return nil, fmt.Errorf("ffmpeg is needed to look at a clip")
	}
	duration, err := m.ProbeDuration(ctx, videoPath)
	if err != nil || duration <= 0 {
		return nil, fmt.Errorf("couldn't read the clip's length")
	}
	timestamps := []float64{0, duration / 2, math.Max(0, duration-0.2)}
	if duration >= 5.0 {
		timestamps = []float64{0, duration * 0.25, duration * 0.5, duration * 0.75, math.Max(0, duration-0.2)}
	}
	frames := []string{}
	for i, at := range timestamps {
		out := filepath.Join(dir, fmt.Sprintf("frame-%d.jpg", i+1))
		seek := at
		_ = m.SampleJPEG(ctx, 30*time.Second, videoPath, out, "scale='min(768,iw)':-2", 1, &seek, true)
		if info, e := os.Stat(out); e == nil && info.Size() > 0 {
			frames = append(frames, out)
		}
	}
	if len(frames) == 0 {
		return nil, fmt.Errorf("couldn't sample the clip's frames")
	}
	return frames, nil
}
