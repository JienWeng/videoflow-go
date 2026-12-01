package api

import (
	"context"
	"encoding/json"
	"fmt"
	"videoflow-go/internal/director"
	"videoflow-go/internal/models"
	"videoflow-go/internal/providers"
)

func (s *Server) generationPrerequisites(ctx context.Context, brief generationBrief) []map[string]any {
	missing := []map[string]any{}
	add := func(route, reason string, extra ...map[string]any) {
		setting := "/settings#providers"
		if route == "local_text" {
			setting = "/settings#ai"
		} else if route == "duration" {
			setting = ""
		}
		item := map[string]any{"route": route, "setting": setting, "reason": reason}
		for _, m := range extra {
			for k, v := range m {
				item[k] = v
			}
		}
		missing = append(missing, item)
	}
	providerMeta := func(provider string) map[string]any {
		extra := map[string]any{}
		if provider != "" {
			extra["provider"] = provider
			if check := s.keyCheckView(provider); check != nil && (check.State == providers.KeyNoCredit || check.State == providers.KeyRejected) {
				extra["state"] = string(check.State)
			}
		}
		return extra
	}
	if problem, extra := s.localTextProblemDetail(ctx, "plan this story"); problem != "" {
		add("local_text", problem, extra)
	}
	needsSheets := brief.CreateCharacters
	for _, id := range brief.CharacterIDs {
		c, e := s.database.GetCharacter(id)
		if e != nil {
			continue
		}
		refs := models.IDList(c.ReferenceAssetIDsJSON)
		needsSheets = needsSheets || len(refs) == 0
	}
	nativeImages := s.preferCodexImages(ctx)
	if needsSheets && !nativeImages {
		if problem, extra := s.referenceImageProblemDetail(ctx); problem != "" {
			add("reference", problem, extra)
		}
	}
	if !nativeImages {
		refProvider, _ := s.routes().MediaSelection("image")
		if problem := s.serviceProblem(refProvider); problem != "" {
			add("image", problem, providerMeta(refProvider))
		} else {
			client, provider, imageModel, err := s.selectedMedia(ctx, "image")
			if err != nil {
				add("image", err.Error(), providerMeta(provider))
			} else {
				image, err := client.Model(ctx, imageModel, "image")
				if err != nil {
					add("image", err.Error(), providerMeta(provider))
				} else if len(brief.ReferenceAssetIDs) > 0 || needsSheets {
					var caps map[string]json.RawMessage
					_ = json.Unmarshal(image.SupportedParameters, &caps) // unreadable parameters mean no reference support
					if caps["input_references"] == nil {
						add("image", "Selected image model does not support character references; choose a reference-capable image model before generating")
					}
				}
				imagePayload := map[string]any{"model": imageModel, "prompt": "preflight", "aspect_ratio": brief.AspectRatio}
				if len(brief.ReferenceAssetIDs) > 0 || needsSheets {
					refs := []map[string]any{}
					for range max(1, len(brief.ReferenceAssetIDs)) {
						refs = append(refs, map[string]any{"type": "image_url", "image_url": map[string]string{"url": "data:image/png;base64,iVBORw0KGgo="}})
					}
					imagePayload["input_references"] = refs
				}
				if err := client.ValidateImage(ctx, imagePayload); err != nil {
					add("image", err.Error(), providerMeta(provider))
				}
			}
		}
	}
	vidProvider, _ := s.routes().MediaSelection("video")
	if problem := s.serviceProblem(vidProvider); problem != "" {
		add("video", problem, providerMeta(vidProvider))
		return missing
	}
	videoClient, provider, videoModel, err := s.selectedMedia(ctx, "video")
	if err != nil {
		add("video", err.Error(), providerMeta(provider))
		return missing
	}
	video, err := videoClient.Model(ctx, videoModel, "video")
	if err != nil {
		add("video", err.Error(), providerMeta(provider))
		return missing
	}
	supported := false
	for _, a := range video.AspectRatios {
		supported = supported || a == brief.AspectRatio
	}
	if !supported {
		add("video", "Selected video model does not support aspect ratio "+brief.AspectRatio)
	}
	if brief.SceneCount > 0 && brief.TargetDuration > 0 {
		maxDur := 0
		for _, duration := range video.Durations {
			if duration > maxDur {
				maxDur = duration
			}
		}
		if maxDur > 0 {
			target := (brief.TargetDuration + brief.SceneCount - 1) / brief.SceneCount
			if target > maxDur {
				need := (brief.TargetDuration + maxDur - 1) / maxDur
				add("duration", fmt.Sprintf("A %d-second video needs at least %d scenes, because this video model makes clips of up to %d seconds. Set Scenes to %d or more (step 3, Length & scenes), or shorten the video.", brief.TargetDuration, need, maxDur, need), map[string]any{"step": 2})
			}
		}
	}
	if len(brief.ReferenceAssetIDs) > 0 || needsSheets {
		conditioned := false
		for _, f := range video.FrameImages {
			conditioned = conditioned || f == "first_frame"
		}
		if !conditioned {
			add("video", "Selected video model cannot use the character-conditioned keyframe; select a first-frame model")
		}
	}
	return missing
}

// localTextProblem says why the selected local AI session cannot take a turn now, or ""
// when it can. task finishes "… is signed out, so it can't …".
func (s *Server) localTextProblem(ctx context.Context, task string) string {
	msg, _ := s.localTextProblemDetail(ctx, task)
	return msg
}

func (s *Server) localTextProblemDetail(ctx context.Context, task string) (string, map[string]any) {
	session, err := s.directorSession(ctx)
	if err != nil {
		return err.Error(), nil
	}
	if _, err = s.directorRunner.Available(session.Engine); err != nil {
		return err.Error(), nil
	}
	if s.authManager().Status(ctx, session.Engine).SignedOut {
		return director.EngineLabel(session.Engine) + " is signed out, so it can't " + task + ". Switch to a connected AI, or sign in again.", map[string]any{"engine": session.Engine}
	}
	if session.Status != "ready" {
		return "The AI session is busy with another request. Wait for it to finish, or stop it.", map[string]any{"action": "cancel_session", "session_id": session.ID, "engine": session.Engine}
	}
	return "", nil
}

// referenceImageProblem says why the selected picture service cannot make a character
// sheet (a missing key, or a model that refuses a square picture), or "" when it can.
// It only reads the service's catalog; nothing is generated.
func (s *Server) referenceImageProblem(ctx context.Context) string {
	msg, _ := s.referenceImageProblemDetail(ctx)
	return msg
}

func (s *Server) referenceImageProblemDetail(ctx context.Context) (string, map[string]any) {
	provider, _ := s.routes().MediaSelection("reference")
	if problem := s.serviceProblem(provider); problem != "" {
		extra := map[string]any{"provider": provider}
		if check := s.keyCheckView(provider); check != nil && (check.State == providers.KeyNoCredit || check.State == providers.KeyRejected) {
			extra["state"] = string(check.State)
		}
		return problem, extra
	}
	client, provider, model, err := s.selectedMedia(ctx, "reference")
	if err != nil {
		return err.Error(), map[string]any{"provider": provider}
	}
	if err = client.ValidateImage(ctx, map[string]any{"model": model, "prompt": "preflight", "aspect_ratio": "1:1"}); err != nil {
		return err.Error(), map[string]any{"provider": provider}
	}
	return "", nil
}
