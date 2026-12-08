package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"videoflow-go/internal/composition"
	"videoflow-go/internal/models"
)

type compositionRunError struct {
	status  int
	payload any
	err     error
}

func (e *compositionRunError) Error() string { return e.err.Error() }

func (s *Server) registerCompositionRoutes() {
	s.router.Get("/studio/brand", s.handleStudioBrand)
	s.router.Put("/studio/brand", s.handleStudioBrand)
	s.router.Post("/compositions/localize", s.handleLocalizeComposition)
	s.router.Post("/compositions/captions/from-script", s.handleCompositionScriptCaptions)
	s.router.Post("/compositions/voiceover", s.handleCompositionVoiceover)
	s.router.Post("/compositions/voiceover/status", s.handleVoiceoverStatus)
	s.router.Get("/scenes/{id}/composition-draft", s.handleSceneCompositionDraft)
	s.router.Get("/scripts/{id}/composition-draft", s.handleScriptCompositionDraft)
	s.router.Get("/scripts/{id}/sound-plan", s.handleSoundPlan)
	s.router.Put("/scripts/{id}/sound-plan", s.handleSoundPlan)
	s.router.Post("/scripts/{id}/sound-plan/decide", s.handleSoundPlan)
	s.router.Get("/compositions/sources", s.handleCompositionSources)
	s.router.Get("/compositions/sources/{id}", s.handleCompositionSource)
	s.router.Get("/compositions/runtime", s.handleCompositionRuntime)
	s.router.Get("/compositions", s.handleCompositionList)
	s.router.Post("/compositions", s.handleCompositionSave)
	s.router.Get("/compositions/{revision}", s.handleCompositionGet)
	s.router.Delete("/compositions/{revision}", s.handleCompositionDelete)
	s.router.Get("/compositions/{revision}/captions.{format}", s.handleCompositionCaptionsExport)
	s.router.Post("/compositions/captions/import", s.handleCompositionCaptionsImport)
	s.router.Post("/compositions/{revision}/run", s.handleCompositionRun)
	s.registerAIEditRoutes()
}
func (s *Server) compositionRoot() string { return filepath.Join(s.cfg.StorageRoot, "compositions") }
func (s *Server) handleCompositionRuntime(w http.ResponseWriter, r *http.Request) {
	_, e := composition.Runtime()
	message := "Local HyperFrames ready"
	if e != nil {
		message = e.Error()
	}
	writeJSON(w, 200, map[string]interface{}{"ready": e == nil, "version": composition.RuntimeVersion, "source_commit": composition.SourceCommit, "message": message})
}

// handleCompositionList exposes only the active project's revision metadata.
func (s *Server) handleCompositionList(w http.ResponseWriter, r *http.Request) {
	project, err := s.activeProjectID(r.Context())
	if err != nil || !composition.ValidID(project) {
		http.Error(w, "no active project", 400)
		return
	}
	type entry struct {
		Revision     string    `json:"revision"`
		CreatedAt    time.Time `json:"created_at"`
		Duration     float64   `json:"duration"`
		ClipCount    int       `json:"clip_count"`
		CaptionCount int       `json:"caption_count"`
		// AIEdit is set on an AI edit proposal: its label, status and what it changes.
		AIEdit *aiEditNote `json:"ai_edit,omitempty"`
	}
	result := []entry{}
	directory := filepath.Join(s.compositionRoot(), project)
	files, err := os.ReadDir(directory)
	if os.IsNotExist(err) {
		writeJSON(w, 200, result)
		return
	}
	if err != nil {
		http.Error(w, "could not list saved edits", 500)
		return
	}
	for _, file := range files {
		if !file.IsDir() || !composition.ValidID(file.Name()) || file.Type()&os.ModeSymlink != 0 {
			continue
		}
		path := filepath.Join(directory, file.Name(), "manifest.json")
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		manifest, err := composition.Load(s.compositionRoot(), project, file.Name())
		if err != nil {
			continue
		}
		result = append(result, entry{file.Name(), info.ModTime().UTC(), manifest.Duration, len(manifest.Clips), len(manifest.Captions), readAIEditNote(filepath.Join(directory, file.Name()))})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].CreatedAt.Equal(result[j].CreatedAt) {
			return result[i].Revision < result[j].Revision
		}
		return result[i].CreatedAt.After(result[j].CreatedAt)
	})
	writeJSON(w, 200, result)
}

func probeClipMedia(ctx context.Context, c *composition.Clip, path string) (float64, error) {
	duration, width, height, audio, err := composition.Probe(ctx, path)
	if err != nil {
		return 0, err
	}
	c.Width = width
	c.Height = height
	c.HasAudio = audio
	c.Path = ""
	c.SHA256 = ""
	if duration > 0 {
		c.OriginalDuration = duration
	} else {
		c.OriginalDuration = c.Duration*normalizedSpeed(c.Speed) + c.Trim
	}
	return duration, nil
}

func (s *Server) saveComposition(ctx context.Context, project string, m composition.Manifest) (composition.Manifest, int, error) {
	sources, _, e := s.compositionSources(project)
	if e != nil {
		return composition.Manifest{}, 500, e
	}
	for _, clips := range [][]composition.Clip{m.Clips, m.Audio} {
		for i := range clips {
			c := &clips[i]
			path, ok := sources[c.AssetID]
			if !ok {
				return composition.Manifest{}, 400, fmt.Errorf("source asset not in active project")
			}
			if _, err := probeClipMedia(ctx, c, path); err != nil {
				return composition.Manifest{}, 422, err
			}
		}
	}
	revision, e := composition.Save(s.compositionRoot(), project, m, sources)
	if e != nil {
		return composition.Manifest{}, 400, e
	}
	saved, _ := composition.Load(s.compositionRoot(), project, revision)
	return saved, 0, nil
}

func (s *Server) handleCompositionSave(w http.ResponseWriter, r *http.Request) {
	project, e := s.activeProjectID(r.Context())
	if e != nil {
		http.Error(w, "no active project", 400)
		return
	}
	var m composition.Manifest
	if e = json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&m); e != nil {
		http.Error(w, "invalid manifest", 400)
		return
	}
	saved, code, e := s.saveComposition(r.Context(), project, m)
	if e != nil {
		http.Error(w, e.Error(), code)
		return
	}
	writeJSON(w, 201, saved)
}
func (s *Server) handleCompositionGet(w http.ResponseWriter, r *http.Request) {
	project, e := s.activeProjectID(r.Context())
	if e != nil {
		http.Error(w, "no active project", 400)
		return
	}
	m, e := composition.Load(s.compositionRoot(), project, chi.URLParam(r, "revision"))
	if e != nil {
		http.Error(w, "composition not found in active project", 404)
		return
	}
	writeJSON(w, 200, m)
}

func (s *Server) handleCompositionDelete(w http.ResponseWriter, r *http.Request) {
	project, e := s.activeProjectID(r.Context())
	if e != nil || !composition.ValidID(project) {
		http.Error(w, "no active project", 400)
		return
	}
	revision := chi.URLParam(r, "revision")
	if _, e := composition.Load(s.compositionRoot(), project, revision); e != nil {
		http.Error(w, "composition not found in active project", 404)
		return
	}
	if ops, err := s.database.ListOps(project, 20); err == nil {
		for _, op := range ops {
			if op.Status != models.StatusRunning {
				continue
			}
			switch op.Kind {
			case "composition_export", "ai_edit", "listen", "composition_listen", "autopilot":
				if strings.Contains(string(op.ResultJSON), revision) {
					http.Error(w, "cannot delete a composition while an active operation uses it; stop the operation first", 409)
					return
				}
			}
		}
	}
	if entries, err := os.ReadDir(filepath.Join(s.compositionRoot(), project)); err == nil {
		for _, e := range entries {
			if !e.IsDir() || !composition.ValidID(e.Name()) || e.Name() == revision {
				continue
			}
			if note := readAIEditNote(s.revisionDir(project, e.Name())); note != nil && note.Status == aiEditProposed && note.BaseRevision == revision {
				http.Error(w, "cannot delete an edit while an AI proposal based on it is awaiting review; accept or discard the proposal first", 409)
				return
			}
		}
	}
	dir := filepath.Join(s.compositionRoot(), project, revision)
	if err := os.RemoveAll(dir); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	s.cleanupOrphanedAIEditMedia(project)
	s.broker.Publish(map[string]any{"type": "project_updated", "project_id": project, "deleted_revision": revision})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "revision": revision})
}

func (s *Server) handleCompositionCaptionsExport(w http.ResponseWriter, r *http.Request) {
	project, e := s.activeProjectID(r.Context())
	if e != nil {
		http.Error(w, "no active project", 400)
		return
	}
	revision := chi.URLParam(r, "revision")
	format := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "format")))
	if format != "srt" && format != "vtt" {
		http.Error(w, "unsupported caption format; use srt or vtt", 400)
		return
	}
	m, e := composition.Load(s.compositionRoot(), project, revision)
	if e != nil {
		http.Error(w, "composition not found in active project", 404)
		return
	}
	cues := m.Captions
	if lang := strings.TrimSpace(r.URL.Query().Get("language")); lang != "" {
		found := false
		for _, v := range m.CaptionVariants {
			if strings.EqualFold(v.Language, lang) {
				cues = v.Captions
				found = true
				break
			}
		}
		if !found {
			http.Error(w, fmt.Sprintf("caption language %q not found", lang), http.StatusNotFound)
			return
		}
	}
	var out string
	var contentType string
	if format == "vtt" {
		out = composition.ExportVTT(cues)
		contentType = "text/vtt; charset=utf-8"
	} else {
		out = composition.ExportSRT(cues)
		contentType = "application/x-subrip; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="captions.%s"`, format))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(out))
}

func (s *Server) handleCompositionCaptionsImport(w http.ResponseWriter, r *http.Request) {
	project, e := s.activeProjectID(r.Context())
	if e != nil || !composition.ValidID(project) {
		http.Error(w, "no active project", 400)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512<<10))
	if err != nil {
		http.Error(w, "subtitle payload too large or unreadable", 400)
		return
	}
	text := string(raw)
	revision := strings.TrimSpace(r.URL.Query().Get("revision"))
	var payload struct {
		Text     string `json:"text"`
		Revision string `json:"revision"`
	}
	if strings.HasPrefix(strings.TrimSpace(text), "{") && json.Unmarshal(raw, &payload) == nil {
		text = payload.Text
		if payload.Revision != "" {
			revision = strings.TrimSpace(payload.Revision)
		}
	}
	cues, err := composition.ParseSRTOrVTT(text)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if revision == "" {
		writeJSON(w, http.StatusOK, map[string]any{"cues": cues})
		return
	}
	m, e := composition.Load(s.compositionRoot(), project, revision)
	if e != nil {
		http.Error(w, "composition not found in active project", 404)
		return
	}
	for _, c := range cues {
		if c.End > m.Duration+0.002 {
			http.Error(w, fmt.Sprintf("subtitle cue %q ends at %.2fs beyond composition length %.2fs", c.Text, c.End, m.Duration), 400)
			return
		}
	}
	m.Captions = cues
	saved, code, err := s.saveComposition(r.Context(), project, m)
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"cues": saved.Captions, "revision": saved.Revision, "manifest": saved})
}

func (s *Server) runComposition(ctx context.Context, project, revision, operation, expectedRevision string) (map[string]any, error) {
	m, e := composition.Load(s.compositionRoot(), project, revision)
	if e != nil {
		return nil, &compositionRunError{status: 404, err: fmt.Errorf("composition not found in active project")}
	}
	if expectedRevision != m.Revision {
		return nil, &compositionRunError{status: 409, err: fmt.Errorf("exact source revision required")}
	}
	// The final video is made only from approved clips.
	if operation == "render" {
		if unapproved := s.compositionUnapproved(project, m); len(unapproved) > 0 {
			msg := unapprovedMessage(unapproved)
			return nil, &compositionRunError{
				status:  409,
				payload: map[string]any{"error": msg, "code": "clips_not_approved", "unapproved": unapproved},
				err:     fmt.Errorf("%s", msg),
			}
		}
	}
	// Exports run one at a time on this server; a second one waits its turn.
	select {
	case s.compositionSlots <- struct{}{}:
		defer func() { <-s.compositionSlots }()
	case <-ctx.Done():
		return nil, &compositionRunError{status: 409, err: fmt.Errorf("stopped while waiting for another export to finish")}
	}
	dir := filepath.Join(s.compositionRoot(), project, revision)
	if e = composition.Verify(dir, m); e != nil {
		return nil, &compositionRunError{status: 409, err: e}
	}
	log, e := composition.Run(ctx, dir, operation)
	if e != nil {
		return nil, &compositionRunError{
			status:  422,
			payload: map[string]string{"error": e.Error(), "log": log},
			err:     e,
		}
	}
	result := map[string]any{"revision": revision, "operation": operation, "log": log}
	if operation == "snapshot" {
		files, _ := filepath.Glob(filepath.Join(dir, "snapshots", "*.png"))
		urls := []string{}
		for _, file := range files {
			urls = append(urls, "/storage/compositions/"+project+"/"+revision+"/snapshots/"+filepath.Base(file))
		}
		result["snapshots"] = urls
	}
	if operation == "render" {
		s.compositionImportMu.Lock()
		defer s.compositionImportMu.Unlock()
		p := filepath.Join(dir, "render.mp4")
		if stat, err := os.Stat(p); err != nil || stat.Size() == 0 {
			return nil, &compositionRunError{status: 500, err: fmt.Errorf("render produced no output")}
		}
		derivedID := "asset_" + uuid.NewString()[:8]
		derivedPath := filepath.Join(s.cfg.StorageRoot, "assets", derivedID+".mp4")
		if e = os.MkdirAll(filepath.Dir(derivedPath), 0755); e != nil {
			return nil, &compositionRunError{status: 500, err: e}
		}
		if e = copyFileStreaming(derivedPath, p); e != nil {
			return nil, &compositionRunError{status: 500, err: e}
		}
		meta, _ := json.Marshal(map[string]any{"composition_revision": revision, "source_manifest": filepath.Join(dir, "manifest.json"), "hyperframes_version": composition.RuntimeVersion, "source_assets": append(m.Clips, m.Audio...)})
		a := &models.Asset{ID: derivedID, ProjectID: &project, Type: "output_video", Name: "Edited video · " + time.Now().Format("Jan 2, 3:04 PM") + ".mp4", FilePath: derivedPath, TagsJSON: []byte("[]"), MetadataJSON: meta}
		if e = s.database.CreateUploadedAsset(a); e != nil {
			return nil, &compositionRunError{status: 500, err: e}
		}
		result["asset"] = a
		result["asset_url"] = "/storage/assets/" + derivedID + ".mp4"
	}
	return result, nil
}

func (s *Server) handleCompositionRun(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	project, e := s.activeProjectID(r.Context())
	if e != nil {
		http.Error(w, "no active project", 400)
		return
	}
	revision := chi.URLParam(r, "revision")
	var body struct {
		Operation string `json:"operation"`
		Revision  string `json:"revision"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body) != nil {
		http.Error(w, "exact source revision required", 409)
		return
	}
	if r.URL.Query().Get("background") == "true" {
		m, loadErr := composition.Load(s.compositionRoot(), project, revision)
		if loadErr != nil {
			http.Error(w, "composition not found in active project", 404)
			return
		}
		if body.Revision != m.Revision {
			http.Error(w, "exact source revision required", 409)
			return
		}
		if body.Operation == "render" {
			if unapproved := s.compositionUnapproved(project, m); len(unapproved) > 0 {
				msg := unapprovedMessage(unapproved)
				writeJSON(w, 409, map[string]any{"error": msg, "code": "clips_not_approved", "unapproved": unapproved})
				return
			}
		}
		initRaw, _ := json.Marshal(map[string]any{
			"revision":    revision,
			"operation":   body.Operation,
			"stage":       "Exporting video…",
			"phase":       "exporting",
			"cancellable": true,
		})
		op := &models.Op{Kind: "composition_export", ProjectID: &project, ResultJSON: initRaw}
		s.operation(w, r, op, func(ctx context.Context) (any, error) {
			ctx = context.WithValue(ctx, projectIDKey{}, project)
			return s.runComposition(ctx, project, revision, body.Operation, body.Revision)
		})
		return
	}
	result, err := s.runComposition(r.Context(), project, revision, body.Operation, body.Revision)
	if err != nil {
		var runErr *compositionRunError
		if errors.As(err, &runErr) {
			if runErr.payload != nil {
				writeJSON(w, runErr.status, runErr.payload)
				return
			}
			http.Error(w, runErr.Error(), runErr.status)
			return
		}
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, 200, result)
}

// compositionSources only resolves database-owned sources through the shared
// storage resolver; client-supplied paths never enter the source map.
type compositionSource struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Type         string `json:"type"`
	MediaKind    string `json:"media_kind"`
	URL          string `json:"url"`
	ThumbnailURL string `json:"thumbnail_url,omitempty"`
}

func (s *Server) compositionSources(project string) (map[string]string, []compositionSource, error) {
	paths := map[string]string{}
	items := []compositionSource{}
	add := func(id, name, kind, path, thumbPath string) {
		full, e := s.storagePath(path)
		if e != nil {
			return
		}
		info, e := os.Lstat(full)
		if e != nil || !info.Mode().IsRegular() {
			return
		}
		paths[id] = full
		mediaKind := "unknown"
		switch strings.ToLower(filepath.Ext(full)) {
		case ".png", ".jpg", ".jpeg", ".webp":
			mediaKind = "image"
		case ".mp4", ".webm", ".mov":
			mediaKind = "video"
		case ".wav", ".mp3", ".m4a", ".aac", ".flac", ".ogg", ".opus":
			mediaKind = "audio"
		}
		if thumbPath == "" && (mediaKind == "video" || mediaKind == "image") {
			thumbPath = path
		}
		items = append(items, compositionSource{ID: id, Name: name, Type: kind, MediaKind: mediaKind, URL: path, ThumbnailURL: thumbPath})
	}
	assets, e := s.database.ListAssets(project)
	if e != nil {
		return nil, nil, e
	}
	for _, a := range assets {
		if a.ProjectID != nil && *a.ProjectID == project {
			add(a.ID, a.Name, a.Type, a.FilePath, "")
		}
	}
	jobs, e := s.database.ListRenderJobs(project)
	if e != nil {
		return nil, nil, e
	}
	sceneTitles := map[string]string{}
	if scenes, err := s.database.ListScenes(project); err == nil {
		for _, sc := range scenes {
			sceneTitles[sc.ID] = sc.Title
		}
	}
	succeededJobIDs := []string{}
	for _, job := range jobs {
		if job.ProjectID != nil && *job.ProjectID == project && job.Status == models.StatusSucceeded {
			succeededJobIDs = append(succeededJobIDs, job.ID)
		}
	}
	outputsByJob, e := s.database.ListOutputsByJobIDs(succeededJobIDs)
	if e != nil {
		return nil, nil, e
	}
	for _, job := range jobs {
		if job.ProjectID == nil || *job.ProjectID != project || job.Status != models.StatusSucceeded {
			continue
		}
		outputs := outputsByJob[job.ID]
		name := "Scene video"
		if job.SceneID != nil {
			if title, ok := sceneTitles[*job.SceneID]; ok && title != "" {
				name = title
			}
		}
		if u := renderRequestUnit(job.RequestJSON); u.Count > 1 {
			name = fmt.Sprintf("%s · part %d of %d", name, u.Index+1, u.Count)
		}
		for i, out := range outputs {
			label := name
			if i > 0 {
				label = fmt.Sprintf("%s (take %d)", name, i+1)
			}
			thumb := ""
			if out.ThumbnailPath != nil && *out.ThumbnailPath != "" {
				thumb = *out.ThumbnailPath
			}
			add("output-"+out.ID, label, "output_video", out.VideoPath, thumb)
		}
	}
	return paths, items, nil
}
func (s *Server) handleCompositionSources(w http.ResponseWriter, r *http.Request) {
	project, e := s.activeProjectID(r.Context())
	if e != nil {
		http.Error(w, "no active project", 400)
		return
	}
	_, items, e := s.compositionSources(project)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	writeJSON(w, 200, items)
}

// Resolve and probe a single project-owned source for non-destructive editing.
func (s *Server) handleCompositionSource(w http.ResponseWriter, r *http.Request) {
	project, err := s.activeProjectID(r.Context())
	if err != nil {
		http.Error(w, "no active project", 400)
		return
	}
	paths, items, err := s.compositionSources(project)
	if err != nil {
		http.Error(w, "could not load media sources", 500)
		return
	}
	id := chi.URLParam(r, "id")
	path, ok := paths[id]
	if !ok {
		http.Error(w, "source not found in this project", 404)
		return
	}
	duration, width, height, audio, err := composition.Probe(r.Context(), path)
	if err != nil {
		http.Error(w, err.Error(), 422)
		return
	}
	for _, item := range items {
		if item.ID == id {
			writeJSON(w, 200, map[string]any{"source": item, "duration": duration, "width": width, "height": height, "has_audio": audio})
			return
		}
	}
}

func copyFileStreaming(dst, src string) error {
	_ = os.Remove(dst)
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".copy-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = io.Copy(tmp, in); err == nil {
		err = tmp.Chmod(0600)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}
