package jobs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"videoflow-go/internal/presets"
	"videoflow-go/internal/providers"
	"videoflow-go/internal/routing"

	"videoflow-go/internal/config"
	"videoflow-go/internal/db"
	"videoflow-go/internal/events"
	"videoflow-go/internal/media"
	"videoflow-go/internal/models"
)

type WorkerPool struct {
	validationMu        sync.RWMutex
	submissionValidator func(context.Context, *models.RenderJob) error
	cfg                 *config.Config
	database            *db.DB
	broker              *events.Broker
	media               *media.MediaEngine
	queue               chan string
	semaphore           chan struct{}
	ctx                 context.Context
	cancel              context.CancelFunc
	wg                  sync.WaitGroup
	pollInterval        time.Duration
	activeMu            sync.Mutex
	active              map[string]bool
	cancelMu            sync.Mutex
	jobCancels          map[string]context.CancelFunc
}

func NewWorkerPool(cfg *config.Config, database *db.DB, broker *events.Broker, mediaEngine *media.MediaEngine) *WorkerPool {
	ctx, cancel := context.WithCancel(context.Background())
	return &WorkerPool{
		cfg:          cfg,
		database:     database,
		broker:       broker,
		media:        mediaEngine,
		queue:        make(chan string, 1000),
		semaphore:    make(chan struct{}, cfg.MaxConcurrentPolls),
		ctx:          ctx,
		cancel:       cancel,
		pollInterval: 5 * time.Second,
		active:       make(map[string]bool),
		jobCancels:   make(map[string]context.CancelFunc),
	}
}

func (w *WorkerPool) Start() {
	for i := 0; i < w.cfg.WorkerConcurrency; i++ {
		w.wg.Add(1)
		go w.workerLoop(i)
	}
	log.Printf("Started %d render worker goroutines (max %d concurrent polls)", w.cfg.WorkerConcurrency, w.cfg.MaxConcurrentPolls)
}

func (w *WorkerPool) Stop() {
	w.cancel()
	w.wg.Wait()
}

func (w *WorkerPool) Enqueue(jobID string) {
	select {
	case w.queue <- jobID:
	case <-w.ctx.Done():
	}
}

func (w *WorkerPool) ReconcilePending() int {
	jobs, err := w.database.ListPendingRenderJobs()
	if err != nil {
		log.Printf("Error reconciling pending jobs: %v", err)
		return 0
	}
	for _, j := range jobs {
		w.Enqueue(j.ID)
	}
	if len(jobs) > 0 {
		log.Printf("Reconciled %d in-flight render jobs on startup", len(jobs))
	}
	return len(jobs)
}

func (w *WorkerPool) workerLoop(workerID int) {
	defer w.wg.Done()

	for {
		select {
		case <-w.ctx.Done():
			return
		case jobID := <-w.queue:
			select {
			case w.semaphore <- struct{}{}:
			case <-w.ctx.Done():
				return
			}
			err := w.processJob(jobID)
			<-w.semaphore
			if err != nil {
				log.Printf("[worker %d] job %s failed: %v", workerID, jobID, err)
			}
		}
	}
}

func (w *WorkerPool) processJob(jobID string) (resultErr error) {
	w.activeMu.Lock()
	if w.active[jobID] {
		w.activeMu.Unlock()
		return nil
	}
	w.active[jobID] = true
	w.activeMu.Unlock()
	defer func() { w.activeMu.Lock(); delete(w.active, jobID); w.activeMu.Unlock() }()
	job, err := w.database.GetRenderJob(jobID)
	if err != nil {
		return err
	}
	if job.Status == models.StatusSucceeded || job.Status == models.StatusFailed || job.Status == models.StatusReconciliationRequired || job.Status == models.StatusCanceled {
		return nil
	}
	if (job.ProviderJobID == nil || *job.ProviderJobID == "") && job.Stage != nil && *job.Stage == "submitting" {
		job.Status = models.StatusReconciliationRequired
		message := "The video service may have received this request but never confirmed it. Press Check again, or Stop waiting to make the scene again."
		job.Error = &message
		_, err = w.database.UpdateRenderJobIfNotCanceled(job)
		return err
	}
	ctx, cancel := context.WithTimeout(w.ctx, 30*time.Minute)
	w.cancelMu.Lock()
	w.jobCancels[jobID] = cancel
	w.cancelMu.Unlock()
	defer func() {
		w.cancelMu.Lock()
		delete(w.jobCancels, jobID)
		w.cancelMu.Unlock()
		cancel()
	}()
	defer func() { w.recordJobOutcome(job, resultErr) }()
	resolver := routing.Resolver{Config: w.cfg, DB: w.database}
	client, err := w.resolveJobClient(job, resolver)
	if err != nil {
		return err
	}
	if job.ProviderJobID == nil || *job.ProviderJobID == "" {
		submitted, err := w.submitRender(ctx, job, client, resolver)
		if err != nil || !submitted {
			return err
		}
	}
	return w.pollRender(ctx, job, client)
}

// updateJobProgress saves the job's status, stage and progress and tells listeners.
func (w *WorkerPool) updateJobProgress(job *models.RenderJob, status, stage, progress string) error {
	job.Status = status
	job.Stage = &stage
	job.Progress = &progress
	updated, err := w.database.UpdateRenderJobIfNotCanceled(job)
	if err != nil {
		return err
	}
	if !updated {
		job.Status = models.StatusCanceled
		return context.Canceled
	}
	w.broker.Publish(map[string]any{"type": "job_updated", "job_id": job.ID, "status": status, "stage": stage, "progress": progress, "project_id": job.ProjectID})
	if status == models.StatusSucceeded && job.ProjectID != nil {
		_ = w.database.SyncCosts(*job.ProjectID)
	}
	return nil
}

// CancelJob interrupts an in-flight render job's worker context if active on this pool.
func (w *WorkerPool) CancelJob(jobID string) bool {
	w.cancelMu.Lock()
	cancel := w.jobCancels[jobID]
	w.cancelMu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

// recordJobOutcome notes the service's answer and saves a failure or cancelation on the job.
func (w *WorkerPool) recordJobOutcome(job *models.RenderJob, resultErr error) {
	if fresh, err := w.database.GetRenderJob(job.ID); err == nil && fresh != nil && fresh.Status == models.StatusCanceled {
		job.Status = models.StatusCanceled
		return
	}
	if errors.Is(resultErr, context.Canceled) {
		if w.ctx.Err() == nil && job.Status != models.StatusCanceled && job.Status != models.StatusReconciliationRequired {
			msg := "Canceled by user."
			job.Error = &msg
			if err := w.updateJobProgress(job, models.StatusCanceled, models.StatusCanceled, msg); err != nil {
				log.Printf("persist render cancel: %v", err)
			}
		}
		return
	}
	// A service that refuses its key or says the account is empty stops counting as
	// connected right away; a finished video shows it works again.
	if resultErr != nil || job.Status == models.StatusSucceeded {
		routing.Resolver{Config: w.cfg, DB: w.database}.NoteServiceAnswer(job.Provider, resultErr)
	}
	if resultErr != nil && !errors.Is(resultErr, context.Canceled) && w.ctx.Err() == nil && job.Status != models.StatusReconciliationRequired {
		message := resultErr.Error()
		job.Error = &message
		status, stage := models.StatusFailed, models.StatusFailed
		if job.ProviderJobID != nil && *job.ProviderJobID != "" && job.Status != models.StatusFailed {
			status, stage = models.StatusReconciliationRequired, "polling"
		}
		if err := w.updateJobProgress(job, status, stage, message); err != nil {
			log.Printf("persist render failure: %v", err)
		}
	}
}

// resolveJobClient fills in the job's provider and model and returns the client for
// the endpoint the job is pinned to.
func (w *WorkerPool) resolveJobClient(job *models.RenderJob, resolver routing.Resolver) (providers.MediaClient, error) {
	provider := job.Provider
	if provider == "" {
		provider = "fal"
	}
	job.Provider = provider
	if job.Model == "" {
		job.Model = resolver.DefaultMediaModel(provider, "video")
	}
	client, endpoint, err := resolver.Media(provider, job.Model, job.ProviderEndpoint)
	if err != nil {
		return nil, err
	}
	pinned, err := w.database.PinRenderEndpoint(job.ID, endpoint)
	if err != nil {
		return nil, err
	}
	job.ProviderEndpoint = pinned
	if pinned != endpoint {
		client, _, err = resolver.Media(provider, job.Model, pinned)
		if err != nil {
			return nil, err
		}
	}
	return client, nil
}

// submitRender builds the request and sends it to the provider. It reports false
// when another worker already claimed the submission.
func (w *WorkerPool) submitRender(ctx context.Context, job *models.RenderJob, client providers.MediaClient, resolver routing.Resolver) (bool, error) {
	payload, err := w.buildRenderPayload(ctx, job, client, resolver)
	if err != nil {
		return false, err
	}
	if err = w.resolveJobDependency(ctx, payload); err != nil {
		return false, err
	}
	if err = w.encodeReferenceFiles(payload); err != nil {
		return false, err
	}
	job.RequestJSON, err = json.Marshal(payload)
	if err != nil {
		return false, err
	}
	if err = w.validateSubmission(ctx, job); err != nil {
		return false, err
	}
	upstreamPayload := providerVideoPayload(payload)
	if err = client.ValidateVideo(ctx, upstreamPayload); err != nil {
		return false, err
	}
	claimed, e := w.database.ClaimRenderSubmission(job.ID, job.Model, job.RequestJSON)
	if e != nil {
		return false, e
	}
	if !claimed {
		return false, nil
	}
	job.Status = models.StatusRunning
	stage := "submitting"
	job.Stage = &stage

	id, e := client.CreateVideo(ctx, upstreamPayload)
	if e != nil {
		var rejected *providers.HTTPError
		if errors.As(e, &rejected) && rejected.Status >= 400 && rejected.Status < 500 && rejected.Status != 408 && rejected.Status != 409 {
			return false, e
		}
		// ClaimRenderSubmission already set stage='submitting'. Even on cancellation, the HTTP POST
		// may have reached the provider, so require reconciliation instead of silently canceling.
		job.Status = models.StatusReconciliationRequired
		message := "The video service may have received this request but never confirmed it. Press Check again, or Stop waiting to make the scene again. (" + e.Error() + ")"
		if errors.Is(e, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			message = "Stopped while sending this video request; the video service may still have received it. Press Check again, or Stop waiting to make the scene again."
		}
		job.Error = &message
		if _, saveErr := w.database.UpdateRenderJobIfNotCanceled(job); saveErr != nil {
			return false, saveErr
		}
		return false, e
	}
	job.ProviderJobID = &id
	// Save the upstream ID before polling, so restart resumes rather than submits again.
	if err = w.updateJobProgress(job, "running", "polling", "Waiting for provider video"); err != nil {
		return false, err
	}
	return true, nil
}

// buildRenderPayload turns the stored request into the provider request: allowed
// fields only, with prompt, model, duration, aspect ratio and first frame filled in.
func (w *WorkerPool) buildRenderPayload(ctx context.Context, job *models.RenderJob, client providers.MediaClient, resolver routing.Resolver) (map[string]any, error) {
	payload := map[string]any{}
	if len(job.RequestJSON) > 0 {
		if err := json.Unmarshal(job.RequestJSON, &payload); err != nil {
			return nil, fmt.Errorf("invalid render request: %w", err)
		}
	}
	// Only fields in the provider contract are forwarded. Local IDs never leave the app.
	allowed := map[string]bool{"final_prompt": true, "prompt": true, "duration": true, "aspect_ratio": true, "resolution": true, "generate_audio": true, "seed": true, "frame_images": true, "input_references": true, "provider": true, "director_context": true, "director_keyframe": true, "director_end_frame": true, "end_frame_asset_id": true, "end_frame_label": true, "visual_correction": true, "voice_policy": true, "voice_track": true, "depends_on_job_id": true, "request_fingerprint": true, "audio_mode": true, "music_prompt": true, "render_unit": true, "render_plan_id": true, "scene_input_revision": true, "image_urls": true, "video_input": true, "reference_pictures": true, "audio_urls": true, "reference_voices": true}
	for key := range payload {
		if !allowed[key] {
			delete(payload, key)
		}
	}
	var cachedScene *models.Scene
	sceneLoaded := false
	getScene := func() *models.Scene {
		if !sceneLoaded && job.SceneID != nil {
			cachedScene, _ = w.database.GetScene(*job.SceneID)
			sceneLoaded = true
		}
		return cachedScene
	}
	var cachedModel *providers.Model
	getModel := func() (*providers.Model, error) {
		if cachedModel != nil {
			return cachedModel, nil
		}
		model, err := client.Model(ctx, job.Model, "video")
		if err != nil {
			return nil, err
		}
		cachedModel = model
		return cachedModel, nil
	}

	nativeAudio := false
	if policy, ok := payload["voice_policy"].(map[string]any); ok {
		nativeAudio = policy["mode"] == "native"
		payload["generate_audio"] = nativeAudio
	}
	// A planned scene clip carries its finished prompt, written for the video model
	// from the scene's records. Any other clip gets its prompt assembled here.
	prompt, _ := payload["final_prompt"].(string)
	if strings.TrimSpace(prompt) == "" {
		var err error
		if prompt, err = w.assembledPrompt(job, getScene(), payload, resolver, nativeAudio); err != nil {
			return nil, err
		}
	}
	delete(payload, "final_prompt")
	payload["prompt"] = prompt
	if job.Model == "" {
		job.Model = resolver.DefaultMediaModel(job.Provider, "video")
	}
	payload["model"] = job.Model
	// Local durations may be storyboard timings. Only explicitly supplied generation durations are sent unchanged.
	if _, ok := payload["duration"]; !ok {
		model, err := getModel()
		if err != nil {
			return nil, err
		}
		if err := w.applyPlannedDuration(job, getScene(), model, payload); err != nil {
			return nil, err
		}
	}
	if _, ok := payload["aspect_ratio"]; !ok {
		aspect := resolver.Setting("default_aspect_ratio", "9:16")
		if scene := getScene(); scene != nil && scene.AspectRatio != "" {
			aspect = scene.AspectRatio
		}
		payload["aspect_ratio"] = aspect
	}
	// Use a generated storyboard as the first frame only when the selected model supports it and this unit is not chained from a prior clip.
	if _, explicit := payload["frame_images"]; !explicit && payload["depends_on_job_id"] == nil && payload["input_references"] == nil && payload["video_input"] != "references" && job.SceneID != nil && job.ProjectID != nil {
		model, err := getModel()
		if err != nil {
			return nil, err
		}
		if err := w.attachStoryboardFirstFrame(job, getScene(), model, payload); err != nil {
			return nil, err
		}
	}
	return payload, nil
}

// applyPlannedDuration picks the shortest duration the model supports that covers the
// shot's or scene's planned length.
func (w *WorkerPool) applyPlannedDuration(job *models.RenderJob, scene *models.Scene, model *providers.Model, payload map[string]any) error {
	target := 4
	if scene != nil {
		target = scene.Duration
	}
	if job.ShotID != nil {
		if shot, e := w.database.GetShot(*job.ShotID); e == nil {
			target = shot.Duration
		}
	}
	chosen := 0
	for _, duration := range model.Durations {
		if duration >= target && (chosen == 0 || duration < chosen) {
			chosen = duration
		}
	}
	if chosen == 0 {
		return fmt.Errorf("planned clip duration %ds exceeds or cannot be verified against this model's supported durations; shorten the scene or choose a suitable model", target)
	}
	if chosen > 0 {
		payload["duration"] = chosen
	}
	return nil
}

// attachStoryboardFirstFrame sends the scene's approved storyboard as the first frame
// when the model accepts one.
func (w *WorkerPool) attachStoryboardFirstFrame(job *models.RenderJob, scene *models.Scene, model *providers.Model, payload map[string]any) error {
	supports := false
	for _, frame := range model.FrameImages {
		if frame == "first_frame" {
			supports = true
		}
	}
	if !supports {
		if scene != nil {
			var brief map[string]map[string]json.RawMessage
			_ = json.Unmarshal(scene.SceneJSON, &brief) // unreadable scene metadata has no references
			if refs := models.IDList(brief["generation_brief"]["reference_asset_ids"]); len(refs) > 0 {
				return fmt.Errorf("selected video model cannot use the character-conditioned keyframe; select a first-frame model")
			}
		}
	}
	if supports {
		assets, e := w.database.ListAssets(*job.ProjectID)
		if e != nil {
			return e
		}
		approved := map[string]bool{}
		if scene != nil {
			ids := models.IDList(scene.AssetIDsJSON)
			for _, id := range ids {
				approved[id] = true
			}
		}
		blockedReview := false
		for _, asset := range assets {
			var meta struct {
				SceneID string `json:"scene_id"`
			}
			_ = json.Unmarshal(asset.MetadataJSON, &meta) // unreadable metadata belongs to no scene
			if asset.Type == "storyboard" && meta.SceneID == *job.SceneID && approved[asset.ID] {
				if !models.ReferenceApproved(asset.MetadataJSON) {
					blockedReview = true
					continue
				}
				image, e := media.ImageDataURL(w.cfg.StorageRoot, asset.FilePath)
				if e != nil {
					return e
				}
				payload["frame_images"] = []map[string]any{{"type": "image_url", "image_url": map[string]string{"url": image}, "frame_type": "first_frame"}}
				break
			}
		}
		if blockedReview && payload["frame_images"] == nil {
			return fmt.Errorf("generated reference is excluded; replace it before video generation")
		}
	}
	return nil
}

// encodeReferenceFiles replaces local reference images and voice samples in the
// payload with the data itself, so the provider receives sendable values.
func (w *WorkerPool) resolveJobDependency(ctx context.Context, payload map[string]any) error {
	depID, _ := payload["depends_on_job_id"].(string)
	depID = strings.TrimSpace(depID)
	if depID == "" {
		return nil
	}
	interval := w.pollInterval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	for {
		dep, err := w.database.GetRenderJob(depID)
		if err != nil {
			return fmt.Errorf("previous clip %s is unavailable: %w", depID, err)
		}
		if dep.Status == models.StatusSucceeded {
			outputs, err := w.database.ListOutputsForJob(depID)
			if err != nil {
				return err
			}
			videoRel := ""
			for _, o := range outputs {
				if o.Selected && strings.TrimSpace(o.VideoPath) != "" {
					videoRel = o.VideoPath
					break
				}
			}
			if videoRel == "" {
				for i := len(outputs) - 1; i >= 0; i-- {
					if strings.TrimSpace(outputs[i].VideoPath) != "" {
						videoRel = outputs[i].VideoPath
						break
					}
				}
			}
			if videoRel == "" {
				return fmt.Errorf("previous clip %s completed without an output video", depID)
			}
			fullPath, err := media.StoragePath(w.cfg.StorageRoot, videoRel)
			if err != nil {
				return err
			}
			pngBytes, err := w.media.ExtractTailFramePNG(ctx, fullPath, 0)
			if err != nil {
				return fmt.Errorf("failed extracting final frame from previous clip %s: %w", depID, err)
			}
			dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
			first := map[string]any{
				"type":       "image_url",
				"image_url":  map[string]any{"url": dataURL},
				"frame_type": "first_frame",
			}
			var existing []any
			if cur, ok := payload["frame_images"].([]any); ok {
				existing = cur
			} else if raw, err := json.Marshal(payload["frame_images"]); err == nil {
				_ = json.Unmarshal(raw, &existing)
			}
			merged := []any{first}
			for _, item := range existing {
				if m, ok := item.(map[string]any); ok && m["frame_type"] == "first_frame" {
					continue
				}
				merged = append(merged, item)
			}
			payload["frame_images"] = merged
			return nil
		}
		if dep.Status == models.StatusFailed || dep.Status == models.StatusCanceled {
			return fmt.Errorf("previous clip %s failed or was canceled", depID)
		}
		timer := time.NewTimer(interval)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}

func (w *WorkerPool) encodeReferenceFiles(payload map[string]any) error {
	if err := w.encodeFrameReferences(payload); err != nil {
		return err
	}
	// Reference pictures are kept as files until now and sent as the pictures themselves.
	if refs, ok := payload["image_urls"].([]any); ok {
		for i, ref := range refs {
			path, _ := ref.(string)
			if path != "" && !strings.HasPrefix(path, "https://") && !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "data:") {
				encoded, e := media.ImageDataURL(w.cfg.StorageRoot, path)
				if e != nil {
					return e
				}
				refs[i] = encoded
			}
		}
	}
	// Voice samples too: each is the app's own short MP3.
	if voices, ok := payload["audio_urls"].([]any); ok {
		for i, voice := range voices {
			path, _ := voice.(string)
			if path != "" && !strings.HasPrefix(path, "https://") && !strings.HasPrefix(path, "data:") {
				full, e := media.StoragePath(w.cfg.StorageRoot, path)
				if e != nil {
					return e
				}
				data, e := os.ReadFile(full)
				if e != nil {
					return fmt.Errorf("a character's voice sample is missing; save it again in Voices")
				}
				voices[i] = "data:audio/mpeg;base64," + base64.StdEncoding.EncodeToString(data)
			}
		}
	}
	return nil
}

// encodeFrameReferences checks frame_images and input_references and inlines any
// local image paths as data URLs.
func (w *WorkerPool) encodeFrameReferences(payload map[string]any) error {
	for _, key := range []string{"frame_images", "input_references"} {
		if raw, ok := payload[key]; ok {
			data, _ := json.Marshal(raw)
			var refs []map[string]any
			if json.Unmarshal(data, &refs) != nil {
				return fmt.Errorf("invalid %s", key)
			}
			for _, ref := range refs {
				image, ok := ref["image_url"].(map[string]any)
				if !ok || ref["type"] != "image_url" {
					return fmt.Errorf("only image_url references are supported")
				}
				path, _ := image["url"].(string)
				if path == "" {
					return fmt.Errorf("reference URL is required")
				}
				if !strings.HasPrefix(path, "https://") && !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "data:image/") {
					encoded, e := media.ImageDataURL(w.cfg.StorageRoot, path)
					if e != nil {
						return e
					}
					image["url"] = encoded
				}
			}
			payload[key] = refs
		}
	}
	return nil
}

// pollRender waits for the provider job to finish and saves its videos.
func (w *WorkerPool) pollRender(ctx context.Context, job *models.RenderJob, client providers.MediaClient) error {
	pollFailures := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		status, urls, e := client.GetVideo(ctx, *job.ProviderJobID)
		if e != nil {
			if errors.Is(e, context.Canceled) || ctx.Err() != nil {
				return ctx.Err()
			}
			if status == models.StatusFailed || status == "canceled" || status == "cancelled" || status == "expired" {
				job.Status = models.StatusFailed
				return e
			}
			pollFailures++
			if pollFailures >= 12 {
				return e
			}
			var rejected *providers.HTTPError
			if errors.As(e, &rejected) && rejected.Status >= 400 && rejected.Status < 500 && rejected.Status != 408 && rejected.Status != 429 {
				return e
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(w.pollInterval):
				continue
			}
		}
		pollFailures = 0
		switch status {
		case "completed":
			return w.saveRenderOutputs(ctx, job, client, len(urls))
		case models.StatusFailed, "canceled", "cancelled", "expired":
			job.Status = models.StatusFailed
			return fmt.Errorf("Provider video job %s", status)
		case models.StatusPending, models.StatusRunning:
		default:
			return fmt.Errorf("unknown provider video status %q", status)
		}
		timer := time.NewTimer(w.pollInterval)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}

// saveRenderOutputs downloads each finished video not yet saved and records it as an
// output of the job.
func (w *WorkerPool) saveRenderOutputs(ctx context.Context, job *models.RenderJob, client providers.MediaClient, urlCount int) error {
	count := urlCount
	if count == 0 {
		count = 1
	}
	existing, e := w.database.ListOutputsForJob(job.ID)
	if e != nil {
		return e
	}
	if len(existing) >= count {
		return w.updateJobProgress(job, "succeeded", "done", "Video downloaded")
	}
	if err := w.updateJobProgress(job, "running", "downloading", "Downloading provider video"); err != nil {
		return err
	}
	completed := map[string]bool{}
	for _, output := range existing {
		completed[output.VideoPath] = true
	}
	for index := 0; index < count; index++ {
		public := filepath.ToSlash(filepath.Join("storage", "outputs", fmt.Sprintf("%s-%d.mp4", job.ID, index)))
		if completed[public] {
			continue
		}
		data, e := client.VideoContent(ctx, *job.ProviderJobID, index)
		if e != nil {
			return e
		}
		filename := fmt.Sprintf("%s-%d.mp4", job.ID, index)
		path := filepath.Join(w.cfg.StorageRoot, "outputs", filename)
		if e = os.MkdirAll(filepath.Dir(path), 0755); e != nil {
			return e
		}
		if e = os.WriteFile(path+".part", data, 0644); e != nil {
			return e
		}
		if e = os.Rename(path+".part", path); e != nil {
			return e
		}
		output := &models.RenderOutput{RenderJobID: job.ID, VideoPath: filepath.ToSlash(filepath.Join("storage", "outputs", filename)), CaptionsJSON: json.RawMessage(`[]`), QAJSON: json.RawMessage(`{"status":"not_run"}`), Selected: index == 0}
		if w.media != nil && w.media.Available() {
			thumbFile := fmt.Sprintf("%s-%d.jpg", job.ID, index)
			thumbFull := filepath.Join(w.cfg.StorageRoot, "outputs", thumbFile)
			if thumbErr := w.media.ExtractVideoThumbnail(ctx, path, thumbFull, 640); thumbErr == nil {
				thumbRel := filepath.ToSlash(filepath.Join("storage", "outputs", thumbFile))
				output.ThumbnailPath = &thumbRel
			}
		}
		if e = w.database.CreateRenderOutputAndSelect(output); e != nil {
			return e
		}
		w.broker.Publish(map[string]any{"type": "job_updated", "job_id": job.ID, "status": models.StatusRunning, "output_id": output.ID, "project_id": job.ProjectID})
	}
	return w.updateJobProgress(job, "succeeded", "done", "Video downloaded")
}

// assembledPrompt builds the prompt of a clip that has no finished prompt of its own:
// the request's text, or the shot's or scene's, followed by the project's standing
// directions.
func (w *WorkerPool) assembledPrompt(job *models.RenderJob, scene *models.Scene, payload map[string]any, resolver routing.Resolver, nativeAudio bool) (string, error) {
	prompt, _ := payload["prompt"].(string)
	if strings.TrimSpace(prompt) == "" && job.ShotID != nil {
		shot, err := w.database.GetShot(*job.ShotID)
		if err != nil {
			return "", err
		}
		prompt = shot.Prompt
	}
	if strings.TrimSpace(prompt) == "" && job.SceneID != nil {
		if scene == nil {
			return "", fmt.Errorf("scene not found")
		}
		var err error
		if prompt, err = ScenePrompt(w.database, scene); err != nil {
			return "", err
		}
	}
	if strings.TrimSpace(prompt) == "" {
		return "", fmt.Errorf("a video prompt or scene/shot is required")
	}
	if negatives := resolver.StringListSetting("render_negatives", []string{"blurry", "low quality", "distorted", "watermark"}); len(negatives) > 0 {
		prompt += "\nAvoid: " + strings.Join(negatives, ", ")
	}
	language := resolver.Setting("dialogue_language", "English")
	if scene != nil {
		// Explicit tags below preserve the persisted brief across later settings changes.
		var raw map[string]map[string]any
		_ = json.Unmarshal(scene.SceneJSON, &raw) // unreadable scene metadata has no saved brief
		brief := raw["generation_brief"]
		if data, err := json.Marshal(brief["creative_preset"]); err == nil {
			var preset *presets.Preset
			if json.Unmarshal(data, &preset) == nil {
				prompt += presets.Prompt(preset, "video")
			}
		}
		if value, ok := brief["language"].(string); ok && value != "" {
			language = value
		}
		for _, key := range []string{"style", "tone", "audience", "platform", "instruction", "conversation_mode", "character_notes"} {
			if value, ok := brief[key].(string); ok && value != "" {
				prompt += "\n" + key + ": " + value
			}
		}
	}
	prompt += "\nSpoken dialogue language: " + language
	if nativeAudio {
		prompt += "\nFinal audio requirement: generate synchronized native audio as specified above."
	} else if payload["voice_policy"] != nil {
		prompt += "\nFinal audio requirement: silent clip. No dialogue, narration or other generated sound."
	}
	return prompt, nil
}

// ScenePrompt is the text of a scene clip whose request came with none: the scene's
// title and summary, then its shots in order.
func ScenePrompt(database *db.DB, scene *models.Scene) (string, error) {
	prompt := scene.Title + ". " + scene.Summary
	shots, err := database.ListShots(scene.ID)
	if err != nil {
		return "", err
	}
	for _, shot := range shots {
		prompt += fmt.Sprintf("\nShot %d (%ds): %s", shot.ShotOrder, shot.Duration, shot.Prompt)
	}
	return prompt, nil
}
