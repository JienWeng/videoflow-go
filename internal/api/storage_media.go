package api

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

var thumbWidths = []int{160, 320, 480, 640, 960}

func snapThumbWidth(requested int) int {
	for _, w := range thumbWidths {
		if requested <= w {
			return w
		}
	}
	return thumbWidths[len(thumbWidths)-1]
}

func isThumbImageExt(ext string) bool {
	switch ext {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif":
		return true
	}
	return false
}

func isThumbVideoExt(ext string) bool {
	switch ext {
	case ".mp4", ".webm", ".mov", ".mkv":
		return true
	}
	return false
}

func (s *Server) resolvePublicStorageFile(rawPath string) (rel string, full string, info os.FileInfo, ok bool) {
	cleaned := strings.TrimPrefix(path.Clean("/"+rawPath), "/")
	if cleaned == "" || cleaned == "." {
		return "", "", nil, false
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", "", nil, false
		}
	}
	absRoot, err := filepath.Abs(s.cfg.StorageRoot)
	if err != nil {
		return "", "", nil, false
	}
	candidate := filepath.Join(absRoot, filepath.FromSlash(cleaned))
	absCandidate, err := filepath.Abs(candidate)
	if err != nil {
		return "", "", nil, false
	}
	if !strings.HasPrefix(absCandidate, absRoot+string(filepath.Separator)) {
		return "", "", nil, false
	}
	fi, err := os.Stat(absCandidate)
	if err != nil || !fi.Mode().IsRegular() {
		return "", "", nil, false
	}
	return cleaned, absCandidate, fi, true
}

func (s *Server) handleStorageFile(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimPrefix(r.URL.Path, "/storage/")
	relPath, fullPath, info, ok := s.resolvePublicStorageFile(raw)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if wRaw := strings.TrimSpace(r.URL.Query().Get("w")); wRaw != "" {
			if reqW, err := strconv.Atoi(wRaw); err == nil && reqW > 0 {
				if thumbPath, handled := s.ensureThumbnail(r, relPath, fullPath, info, snapThumbWidth(reqW)); handled {
					w.Header().Set("Content-Type", "image/jpeg")
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					http.ServeFile(w, r, thumbPath)
					return
				}
			}
		}
	}
	base := filepath.Base(relPath)
	if strings.HasPrefix(relPath, "outputs/") || strings.HasPrefix(base, "asset_") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	http.ServeFile(w, r, fullPath)
}

func (s *Server) ensureThumbnail(r *http.Request, relPath, fullPath string, info os.FileInfo, width int) (string, bool) {
	ext := strings.ToLower(filepath.Ext(fullPath))
	isImg, isVid := isThumbImageExt(ext), isThumbVideoExt(ext)
	if !isImg && !isVid {
		return "", false
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d|%d", relPath, info.ModTime().UnixNano(), info.Size(), width)))
	key := hex.EncodeToString(sum[:])
	cachePath := filepath.Join(s.cfg.StorageRoot, ".thumbs", key+".jpg")
	if fi, err := os.Stat(cachePath); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
		return cachePath, true
	}

	idx := int(sum[0]) % len(s.thumbMu)
	s.thumbMu[idx].Lock()
	defer s.thumbMu[idx].Unlock()

	if fi, err := os.Stat(cachePath); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
		return cachePath, true
	}

	if isVid {
		me := s.mediaEngine()
		if !me.Available() {
			return "", false
		}
		if err := me.ExtractVideoThumbnail(r.Context(), fullPath, cachePath, width); err != nil {
			return "", false
		}
		return cachePath, true
	}

	f, err := os.Open(fullPath)
	if err != nil {
		return "", false
	}
	src, _, err := image.Decode(f)
	_ = f.Close()
	if err != nil {
		return "", false
	}
	bounds := src.Bounds()
	sw, sh := bounds.Dx(), bounds.Dy()
	if sw <= 0 || sh <= 0 {
		return "", false
	}
	// If already within requested dimensions and JPEG, skip re-encoding overhead.
	maxH := width * 2
	if sw <= width && sh <= maxH && (ext == ".jpg" || ext == ".jpeg") {
		return "", false
	}
	tw, th := sw, sh
	if sw > width {
		tw = width
		th = max(1, (sh*width+sw/2)/sw)
	}
	if th > maxH {
		th = maxH
		tw = max(1, (sw*maxH+sh/2)/sh)
	}
	var dstImg image.Image = src
	if tw != sw || th != sh {
		rgba := image.NewRGBA(image.Rect(0, 0, tw, th))
		draw.BiLinear.Scale(rgba, rgba.Bounds(), src, bounds, draw.Over, nil)
		dstImg = rgba
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0755); err != nil {
		return "", false
	}
	tmp := cachePath + ".tmp.jpg"
	out, err := os.Create(tmp)
	if err != nil {
		return "", false
	}
	encodeErr := jpeg.Encode(out, dstImg, &jpeg.Options{Quality: 82})
	closeErr := out.Close()
	if encodeErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		return "", false
	}
	if err := os.Rename(tmp, cachePath); err != nil {
		_ = os.Remove(tmp)
		return "", false
	}
	return cachePath, true
}

func (s *Server) startThumbnailBackfill() {
	if s.database == nil || s.media == nil || !s.media.Available() {
		return
	}
	s.tasks.Add(1)
	go func() {
		defer s.tasks.Done()
		outputs, err := s.database.ListOutputsMissingThumbnail()
		if err != nil || len(outputs) == 0 {
			return
		}
		for _, out := range outputs {
			select {
			case <-s.ctx.Done():
				return
			default:
			}
			full, err := s.storagePath(out.VideoPath)
			if err != nil {
				continue
			}
			if _, err := os.Stat(full); err != nil {
				continue
			}
			ext := filepath.Ext(out.VideoPath)
			thumbRel := strings.TrimSuffix(out.VideoPath, ext) + ".jpg"
			if thumbRel == out.VideoPath {
				thumbRel = out.VideoPath + ".jpg"
			}
			thumbFull, err := s.storagePath(thumbRel)
			if err != nil {
				continue
			}
			if err := s.media.ExtractVideoThumbnail(s.ctx, full, thumbFull, 640); err != nil {
				continue
			}
			_ = s.database.UpdateRenderOutputThumbnail(out.ID, thumbRel)
		}
	}()
}
