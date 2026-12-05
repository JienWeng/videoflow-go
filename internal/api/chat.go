package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"videoflow-go/internal/agents"
	"videoflow-go/internal/db"
	"videoflow-go/internal/models"
	"videoflow-go/internal/presets"
)

// chatRequest is one message sent to the assistant.
type chatRequest struct {
	CreationBrief *agents.CreativeBrief `json:"creation_brief"`
	Message       string                `json:"message"`
	History       []map[string]string   `json:"history"`
	Selected      *chatSelection        `json:"selected"`
	Attachments   []string              `json:"attachments"`
	Auto          bool                  `json:"auto"`
	Full          bool                  `json:"full"`
	// Answer is the quick reply the user picked, kept in the decision log.
	Answer *chatAnswer `json:"answer"`
	// Context carries optional live UI hints (workspace, active_composition_rev, playhead_sec, selected_track).
	Context map[string]any `json:"context,omitempty"`
}

// chatTurn is what one chat message is planned against: the request and the project
// as it stood when the message arrived.
type chatTurn struct {
	body            chatRequest
	projectID       string
	attachments     []chatAttachment
	selectedContext json.RawMessage
	scenes          []models.Scene
	chars           []models.Character
	jobs            []models.RenderJob
	assets          []models.Asset
	assetsLoaded    bool
	episodes        []seriesEpisode
	outputs         []map[string]interface{}
	sceneOptions    []map[string]interface{}
	charOptions     []map[string]interface{}
	style           *models.StyleGuide
	progress        projectProgress
	// stages is the project's stage map as the turn began (see stages.go).
	stages stageMap
	// speechFit is, for each scene still to be made whose speech is tight or too long
	// for its clips, the speech budget's verdict (speech_budget.go).
	speechFit []map[string]string
	// videoService is the video service as the planner saw it (chatVideoService).
	videoService map[string]any
	// decisions is the project's decision log as the planner saw it.
	decisions []db.ProjectDecision
	// selfChecks are the pictures and clips whose self-check found problems the user
	// has not settled; a flagged clip lets Full auto ask about re-rendering it.
	selfChecks []selfCheckFlag
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var body chatRequest
	if err := decodeJSON(w, r, &body, 0); err != nil || body.Message == "" {
		http.Error(w, "message is required", http.StatusBadRequest)
		return
	}
	response, failure := s.runChatTurn(r.Context(), body, nil)
	if failure != nil {
		failure.write(w)
		return
	}
	writeJSON(w, http.StatusOK, response)
}

// The phases of a chat turn, in order. POST /a2ui shows each in its surface's /steps.
const (
	chatStepReadProject = "read_project"
	chatStepAskSession  = "ask_ai_session"
	chatStepCheckAnswer = "check_answer"
)

// chatTurnError is why a chat turn stopped, with the HTTP status /chat answers with.
// Code is set for the failures the chat panel acts on (chat_context_invalid).
type chatTurnError struct {
	status  int
	code    string
	message string
}

func (e *chatTurnError) Error() string { return e.message }

// write answers /chat with the failure, as it always has: JSON when it has a code,
// plain text otherwise.
func (e *chatTurnError) write(w http.ResponseWriter) {
	if e.code != "" {
		writeJSON(w, e.status, map[string]string{"code": e.code, "error": e.message})
		return
	}
	http.Error(w, e.message, e.status)
}

func turnFailure(status int, message string) *chatTurnError {
	return &chatTurnError{status: status, message: message}
}

// runChatTurn plans one chat message and returns the /chat response: the action card,
// the pickable options and the project state. POST /chat and POST /a2ui both answer
// through it. onStep, when set, hears each phase start (started) and finish.
func (s *Server) runChatTurn(ctx context.Context, body chatRequest, onStep func(name string, started bool)) (map[string]interface{}, *chatTurnError) {
	open := ""
	step := func(name string) {
		if onStep == nil {
			return
		}
		if open != "" {
			onStep(open, false)
		}
		if open = name; name != "" {
			onStep(name, true)
		}
	}
	defer step("")

	step(chatStepReadProject)
	projectID, _ := s.activeProjectID(ctx)
	turn, status, err := s.newChatTurn(projectID, body)
	if err != nil {
		return nil, turnFailure(status, err.Error())
	}
	// A quick reply settles its question before planning, so this turn already sees it.
	s.recordAnswer(projectID, body.Answer)
	contextJSON, err := s.chatPlannerContext(ctx, turn)
	if err != nil {
		return nil, turnFailure(500, "could not load project connections")
	}
	binding, _ := ctx.Value(directorBindingKey{}).(directorBinding)
	snapshot, err := s.buildDirectorContext(projectID, binding.Selection)
	if err != nil {
		return nil, &chatTurnError{status: 409, code: chatContextInvalid, message: chatContextInvalidMessage}
	}
	// Preserve recent client history as a fallback when no native CLI thread exists yet,
	// avoiding duplicated prompt history when the CLI resumes its own native session.
	if sess, serr := s.directorSession(ctx); serr == nil && sess != nil && strings.TrimSpace(sess.NativeID) != "" {
		turn.body.History = nil
	} else if len(turn.body.History) > 6 {
		turn.body.History = turn.body.History[len(turn.body.History)-6:]
	}
	planCtx, previewDir := chatDirectorContext(ctx, snapshot, turn.body.Message, turn.attachments)
	if previewDir != "" {
		defer os.RemoveAll(previewDir)
	}

	step(chatStepAskSession)
	res, err := s.agents.Chat(planCtx, turn.body.Message, turn.body.History, string(contextJSON))
	if err != nil {
		status := 500
		if errors.Is(err, errDirectorContextChanged) {
			status = 409
		}
		return nil, turnFailure(status, err.Error())
	}

	step(chatStepCheckAnswer)
	if turn.body.Selected != nil {
		current, e := s.chatSelectionContext(projectID, turn.body.Selected)
		if e != nil || !bytes.Equal(current, turn.selectedContext) {
			return nil, turnFailure(409, "Selected item changed during planning; review it and try again")
		}
	}
	intent := s.chatIntent(ctx, turn, res)
	intent["remembered"] = s.rememberDecisions(projectID, res.Remember)
	return s.chatResponse(turn, intent, binding, snapshot)
}

// newChatTurn checks the message's attachments and selection and loads the project's
// scenes, characters and finished videos. A failure comes with its HTTP status.
func (s *Server) newChatTurn(projectID string, body chatRequest) (*chatTurn, int, error) {
	attachments, attachErr := s.chatAttachments(projectID, body.Attachments)
	if attachErr != nil {
		return nil, 400, attachErr
	}
	selectedContext, selectionErr := s.chatSelectionContext(projectID, body.Selected)
	if selectionErr != nil {
		return nil, 409, selectionErr
	}
	if selectedContext == nil || body.Selected != nil && body.Selected.Kind == "final_video" {
		// A stale selection is dropped; a final video is only context, it never narrows
		// what the assistant may do.
		body.Selected = nil
	}
	scenes, _ := s.database.ListScenes(projectID)
	chars, _ := s.database.ListCharacters(projectID)
	jobs, _ := s.database.ListRenderJobs(projectID)
	episodes := s.seriesEpisodes(projectID)
	epByScript := make(map[string]seriesEpisode, len(episodes))
	for _, ep := range episodes {
		epByScript[ep.ScriptID] = ep
	}

	outputsList := []map[string]interface{}{}
	for _, j := range jobs {
		outs, _ := s.database.ListOutputsForJob(j.ID)
		unit := renderRequestUnit(j.RequestJSON)
		for _, o := range outs {
			item := map[string]interface{}{
				"id":       o.ID,
				"job_id":   j.ID,
				"video":    o.VideoPath,
				"approved": clipApproved(o.QAJSON),
				"selected": o.Selected,
			}
			if j.SceneID != nil {
				item["scene_id"] = *j.SceneID
			}
			if unit.Key != "" {
				item["unit_index"] = unit.Index
			}
			if j.Provider != "" {
				item["provider"] = j.Provider
			}
			if j.Model != "" {
				item["model"] = j.Model
			}
			if strings.TrimSpace(o.Notes) != "" {
				item["notes"] = o.Notes
			}
			outputsList = append(outputsList, item)
		}
	}

	sceneOptions := []map[string]interface{}{}
	for _, sc := range scenes {
		prod := sceneProduction(&sc)
		brief := sceneBrief(&sc)
		lines := sceneSpokenLines(&sc)
		opt := map[string]interface{}{
			"id":            sc.ID,
			"title":         sc.Title,
			"summary":       sc.Summary,
			"duration":      sc.Duration,
			"aspect_ratio":  sc.AspectRatio,
			"character_ids": sc.CharacterIDsJSON,
			"scene_order":   sc.SceneOrder,
			"production":    prod,
			"resolution":    brief.Resolution,
		}
		if brief.Style != "" {
			opt["style_override"] = brief.Style
		}
		if len(lines) > 0 {
			opt["spoken_lines"] = lines
		}
		if sc.ScriptID != nil && *sc.ScriptID != "" {
			opt["script_id"] = *sc.ScriptID
			if ep, ok := epByScript[*sc.ScriptID]; ok {
				opt["episode_number"] = ep.Number
				opt["episode_title"] = ep.Title
			}
		}
		sceneOptions = append(sceneOptions, opt)
	}

	charOptions := []map[string]interface{}{}
	for _, c := range chars {
		charOptions = append(charOptions, map[string]interface{}{
			"id":   c.ID,
			"name": c.Name, "description": c.Description, "appearance": c.Appearance, "personality": c.Personality, "visual_rules": c.VisualRulesJSON, "voice_rules": c.VoiceRulesJSON, "reference_asset_ids": c.ReferenceAssetIDsJSON,
		})
	}
	return &chatTurn{
		body: body, projectID: projectID, attachments: attachments, selectedContext: selectedContext,
		scenes: scenes, chars: chars, jobs: jobs, episodes: episodes, outputs: outputsList, sceneOptions: sceneOptions, charOptions: charOptions,
	}, 0, nil
}

// chatPlannerContext builds the project context the planner reads, as JSON. It also
// records the project's style and production progress on the turn.
func (s *Server) chatPlannerContext(ctx context.Context, turn *chatTurn) ([]byte, error) {
	projectID, body := turn.projectID, turn.body
	assetContext := s.chatAssetContext(turn)
	graph, graphErr := s.database.GetGraphData(projectID)
	if graphErr != nil {
		return nil, graphErr
	}
	style, _ := s.database.GetStyleGuide(projectID)
	availableStyles := s.chatAvailableStyles(style)
	progress, _ := s.projectProgress(ctx, projectID)
	failedShown, _ := s.database.FailedRendersShown(projectID)
	turn.style, turn.progress = style, progress
	turn.decisions, _ = s.database.ListDecisions(projectID) // an unreadable log reads as empty; the assistant may then ask again
	if in, err := s.stageInputs(ctx, projectID, progress); err == nil {
		turn.stages = computeStages(in)
		turn.speechFit = chatSpeechFit(in.Scenes)
		turn.selfChecks = append(s.flaggedPictures(projectID, turn.chars, turn.scenes), markSpeechRetried(flaggedClips(in.Clips), s.speechRetriedScenes(turn.decisions))...)
	}
	turn.videoService = s.chatVideoService()
	// Enrich scene options with storyboard/reference readiness & blockers.
	for i := range turn.scenes {
		if i < len(turn.sceneOptions) {
			if refs, rerr := s.sceneReferenceState(ctx, &turn.scenes[i]); rerr == nil {
				turn.sceneOptions[i]["storyboard_ready"] = refs["storyboard_ready"] == true
				turn.sceneOptions[i]["references_ready"] = refs["references_ready"] == true
				if aid, _ := refs["active_storyboard_id"].(string); aid != "" {
					turn.sceneOptions[i]["active_storyboard_id"] = aid
				}
				if reason, _ := refs["reference_block_reason"].(string); reason != "" {
					turn.sceneOptions[i]["blocked_reason"] = reason
				}
			}
		}
	}
	payload := map[string]any{
		"stages":                         chatStages(turn.stages),
		"speech_fit":                     turn.speechFit,
		"self_check":                     chatSelfCheck(turn.selfChecks),
		"decided_so_far":                 chatDecidedSoFar(turn.decisions),
		"production_progress":            chatProgress(progress, turn.scenes, turn.episodes),
		"recent_activity":                s.chatActivity(projectID, turn.jobs),
		"available_visual_styles":        availableStyles,
		"available_storytelling_methods": presets.StorytellingPresets(),
		"series":                         map[string]any{"episodes": turn.episodes},
		"video_service":                  turn.videoService,
		"sound_mode":                     s.soundModeView(projectID),
		"episode_sound":                  s.episodeSound(ctx, projectID),
		"voices":                         s.chatVoicesContext(projectID),
		"compositions":                   s.chatCompositionsContext(projectID),
		"app_settings":                   s.chatAppSettingsContext(projectID),
		"failed_video_attempts":          failedShown,
		"assistant_mode":                 chatMode(body.Auto, body.Full),
		"attached_media":                 turn.attachments,
		"current_creation_brief":         body.CreationBrief,
		"style":                          style,
		"assets":                         assetContext,
		"scenes":                         turn.sceneOptions,
		"characters":                     turn.charOptions,
		"outputs":                        turn.outputs,
		"selected_item":                  turn.selectedContext,
		"canvas":                         graph,
		"workflow_policy": map[string]any{
			"image_approval_required":            false,
			"render_audio_modes":                 []string{"native", "silent"},
			"render_strategy":                    "automatic consecutive shot grouping; explicit paid-call plan",
			"source_clip_required_before_render": false,
		},
	}
	if len(body.Context) > 0 {
		payload["ui_context"] = body.Context
	}
	contextJSON, _ := json.Marshal(payload)
	return contextJSON, nil
}

// chatProgress is the part of /production/progress the planner acts on: where each
// scene and its video stand, with the ids its actions need. The stage map carries the
// project-wide summary and next step, so the long per-scene help texts are left out.
func chatProgress(progress projectProgress, sceneList []models.Scene, episodes []seriesEpisode) map[string]any {
	scriptByScene := make(map[string]string, len(sceneList))
	for _, sc := range sceneList {
		if sc.ScriptID != nil {
			scriptByScene[sc.ID] = *sc.ScriptID
		}
	}
	epByScript := make(map[string]seriesEpisode, len(episodes))
	for _, ep := range episodes {
		epByScript[ep.ScriptID] = ep
	}
	scenes := []map[string]any{}
	for _, p := range progress.Scenes {
		scene := map[string]any{"scene_id": p.SceneID, "title": p.Title, "order": p.Order, "stage": p.Stage, "shots": p.Shots, "video": p.Video, "next_action": p.Next.Action}
		if sid := scriptByScene[p.SceneID]; sid != "" {
			scene["script_id"] = sid
			if ep, ok := epByScript[sid]; ok {
				scene["episode_number"] = ep.Number
				scene["episode_title"] = ep.Title
			}
		}
		if p.ReferenceMode {
			scene["reference_mode"] = true
		}
		scenes = append(scenes, scene)
	}
	out := map[string]any{"scenes": scenes, "total": progress.Total, "video_ready": progress.VideoReady, "attention": progress.Attention}
	if progress.Next != nil {
		out["next_scene_id"] = progress.Next.SceneID
	}
	return out
}

func (s *Server) turnAssets(turn *chatTurn) []models.Asset {
	if !turn.assetsLoaded {
		turn.assets, _ = s.database.ListAssets(turn.projectID)
		turn.assetsLoaded = true
	}
	return turn.assets
}

// chatAssetContext lists up to 64 of the project's library items for the planner.
func (s *Server) chatAssetContext(turn *chatTurn) []map[string]any {
	assets := s.turnAssets(turn)
	assetContext := []map[string]any{}
	for i, a := range assets {
		if i >= 64 {
			break
		}
		assetContext = append(assetContext, map[string]any{"id": a.ID, "name": a.Name, "type": a.Type, "character_id": a.CharacterID, "description": a.Description, "metadata": a.MetadataJSON, "reference_usable": models.ReferenceApproved(a.MetadataJSON)})
	}
	return assetContext
}

// chatAvailableStyles lists the visual styles the planner may pick: the project's own
// style first, then the built-in presets, then installed community packs.
func (s *Server) chatAvailableStyles(style *models.StyleGuide) []map[string]string {
	availableStyles := []map[string]string{}
	if style != nil && strings.TrimSpace(style.StylePrompt) != "" {
		availableStyles = append(availableStyles, map[string]string{"id": "project-style", "name": style.Name, "description": style.StylePrompt})
	}
	for _, p := range presets.Builtins().Presets {
		availableStyles = append(availableStyles, map[string]string{"id": p.ID, "name": p.Name, "description": p.Description})
	}
	if packs, _, e := s.presetPacks(); e == nil {
		for _, pack := range packs {
			for _, p := range pack.Presets {
				availableStyles = append(availableStyles, map[string]string{"id": "community:" + pack.ID + ":" + p.ID, "name": p.Name, "description": p.Description})
			}
		}
	}
	return availableStyles
}

// chatDirectorContext adds the director snapshot, the user's message and any attached
// picture previews to the planner's context. When previews were made, it returns the
// folder holding them, for the caller to remove once the reply is sent.
func chatDirectorContext(ctx context.Context, snapshot *directorContext, message string, attachments []chatAttachment) (context.Context, string) {
	ctx = context.WithValue(ctx, directorSnapshotKey{}, snapshot)
	ctx = context.WithValue(ctx, directorUserMessageKey{}, message)
	if previews, dir, e := attachmentPreviews(ctx, attachments); e == nil && len(previews) > 0 {
		return context.WithValue(ctx, directorImagesKey{}, previews), dir
	}
	return ctx, ""
}

// chatIntent turns the planner's answer into the action card: it pins the action to
// the card contract, fills in its targets and keeps it within the user's selection.
func (s *Server) chatIntent(ctx context.Context, turn *chatTurn, res *agents.ChatIntentResponse) map[string]interface{} {
	body := turn.body
	action := chatPlannedAction(turn, res)

	intent := map[string]interface{}{
		"action":      action,
		"reply":       res.Reply,
		"idea":        body.Message,
		"scene_count": 1,
	}
	if ui := sanitizeA2UI(res.UI); ui != nil {
		intent["ui"] = ui
	}

	if action == "generate_script" {
		s.applyChatCreativeBrief(turn, res, intent)
	}
	if v := strings.TrimSpace(res.Instruction); v != "" && len(v) <= 4000 && action != "generate_script" && action != "unknown" {
		// The planner's own worked-out direction fills the button, not the user's raw words.
		intent["idea"] = v
		intent["instruction"] = v
	}
	if action == "update_character" {
		intent["character_changes"] = chatCharacterChanges(res)
	}
	action = s.resolveChatVideoActions(ctx, turn, res, action, intent)
	action = s.resolveChatServiceActions(turn, res, action, intent)
	action = s.resolveChatCharacterSheets(turn, res, action, intent)
	s.chatIntentTargets(turn, res, action, intent)
	action = resolveChatInsertScenes(turn, res, action, intent)
	action = s.resolveChatCRUDActions(turn, res, action, intent)
	action = s.resolveChatExtendedActions(ctx, turn, res, action, intent)
	action = resolveChatSpeechRepair(turn, res, action, intent)
	action = s.resolveChatAIEdit(turn, res, action, intent)
	// Evaluate selection compatibility after action resolution/rewrites.
	selectionApplies := body.Selected != nil && selectedChatActionAllowed(body.Selected.Kind, action)
	action = chatGuardSelection(turn, res, action, selectionApplies, intent)
	s.pinChatSelection(turn, res, action, selectionApplies, intent)
	action = s.enrichChatStoryboardActions(ctx, turn, res, action, intent)
	if action == "style_ingest" && len(turn.attachments) > 0 {
		attIDs := make([]string, 0, len(turn.attachments))
		for _, a := range turn.attachments {
			if a.ID != "" {
				attIDs = append(attIDs, a.ID)
			}
		}
		if len(attIDs) > 0 {
			intent["asset_ids"] = attIDs
		}
	}
	s.resolveChatPlanSteps(ctx, turn, res, intent)
	if action == "unknown" {
		if steps, ok := intent["steps"].([]map[string]any); ok && len(steps) > 0 {
			if firstAct, _ := steps[0]["action"].(string); firstAct != "" {
				action = firstAct
				intent["action"] = action
			}
		}
	}
	intent["decision"] = chatTurnDecision(turn, res, action)
	return intent
}

// enrichChatStoryboardActions enforces scene-image readiness in non-FullAuto chat actions
// and decorates storyboard cards with current-image preview / tweak state.
func (s *Server) enrichChatStoryboardActions(ctx context.Context, turn *chatTurn, res *agents.ChatIntentResponse, action string, intent map[string]interface{}) string {
	findScene := func(id string) *models.Scene {
		for i := range turn.scenes {
			if turn.scenes[i].ID == id {
				return &turn.scenes[i]
			}
		}
		if id != "" {
			if sc, err := s.database.GetScene(id); err == nil {
				return sc
			}
		}
		return nil
	}
	if action == "render_scene" && !turn.body.Full {
		if sid, _ := intent["scene_id"].(string); sid != "" {
			if scene := findScene(sid); scene != nil {
				if plan, err := s.sceneProductionPlan(ctx, scene); err == nil && plan.StoryboardRequired && plan.Calls > 0 {
					action = "storyboard"
					intent["action"] = "storyboard"
					if strings.TrimSpace(res.Instruction) == "" {
						intent["idea"] = ""
					}
					intent["reply"] = fmt.Sprintf("Let’s make and review the scene image for “%s” first before spending video credits.", scene.Title)
				}
			}
		}
	}
	if action == "storyboard" {
		sid, _ := intent["scene_id"].(string)
		scene := findScene(sid)
		var source *models.Asset
		if scene != nil {
			if boards, err := s.sceneStoryboardList(turn.projectID, scene.ID); err == nil {
				source = latestSceneStoryboard(scene, boards)
			}
		}
		if source != nil {
			intent["has_storyboard"] = true
			intent["current_storyboard_url"] = "/" + source.FilePath
		}
		if res.EditCurrent != nil {
			intent["edit_current"] = *res.EditCurrent
		} else {
			intent["edit_current"] = source != nil && strings.TrimSpace(res.Instruction) != ""
		}
	}
	if (action == "finish_video" || action == "render_scenes") && !turn.body.Full {
		targetScenes := []models.Scene{}
		if ids, _ := intent["scene_ids"].([]string); len(ids) > 0 {
			want := map[string]bool{}
			for _, id := range ids {
				want[id] = true
			}
			for _, sc := range turn.scenes {
				if want[sc.ID] {
					targetScenes = append(targetScenes, sc)
				}
			}
		} else if scriptID, _ := intent["script_id"].(string); scriptID != "" {
			for _, sc := range turn.scenes {
				if sc.ScriptID != nil && *sc.ScriptID == scriptID {
					targetScenes = append(targetScenes, sc)
				}
			}
		}
		sort.SliceStable(targetScenes, func(i, j int) bool {
			return targetScenes[i].SceneOrder < targetScenes[j].SceneOrder
		})
		if len(targetScenes) > 0 {
			if problem, missing := s.autopilotStoryboardProblem(ctx, turn.projectID, targetScenes); problem != "" {
				intent["needs_storyboards"] = true
				intent["missing_storyboard_scenes"] = missing
			}
		}
	}
	return action
}

// chatTurnDecision validates the planner's ask-or-decide choice for the action the
// turn ends with, and applies Full auto's rule on questions.
func chatTurnDecision(turn *chatTurn, res *agents.ChatIntentResponse, action string) chatDecision {
	decision := normalizeChatDecision(res.Decision, action)
	decision = applySettledAsk(decision, action, turn.body.Message, turn.decisions)
	if turn.body.Full {
		decision = applyFullAutoAsk(decision, action, chatInputMissing(turn), turn.clipFlagged())
	}
	return decision
}

// plannerAsks says whether the turn's reply, with action, would wait for the user's
// answer. A step the server does at once while planning must then wait too.
func plannerAsks(turn *chatTurn, res *agents.ChatIntentResponse, action string) bool {
	return chatTurnDecision(turn, res, action).Mode == decisionAsk
}

// chatPlannedAction is the planner's action on the card contract. A retired one-off clip
// replaces the planner's reply, and "try again" without a finished video makes the scene.
func chatPlannedAction(turn *chatTurn, res *agents.ChatIntentResponse) string {
	action := canonicalChatAction(res.Action)
	if res.Action == "make_clip" {
		// The one-off clip from a picture was removed; a planner that still answers
		// with it must not leave its promise standing.
		res.Reply = retiredClipReply
	}
	// retry_render redoes a finished video. When there is no finished video to redo (the
	// scene's video failed or was never made), "try again" means making the scene video.
	if action == "retry_render" && !(turn.body.Selected != nil && turn.body.Selected.Kind == "output") {
		finished := res.OutputID == "" && len(turn.outputs) == 1
		for _, output := range turn.outputs {
			finished = finished || output["id"] == res.OutputID
		}
		if !finished {
			action = "render_scene"
		}
	}
	return action
}

// applyChatCreativeBrief fills a new story's card: the merged creative brief, a series'
// next episode, the chosen style and the question the user answers to confirm.
func (s *Server) applyChatCreativeBrief(turn *chatTurn, res *agents.ChatIntentResponse, intent map[string]interface{}) {
	body, style := turn.body, turn.style
	brief := mergeCreativeBrief(body.CreationBrief, res.CreationBrief, body.Message)
	if res.NextEpisode || (body.CreationBrief != nil && strings.Contains(body.CreationBrief.Instruction, "of a series. Story so far")) {
		if cast, number := s.continueSeries(turn.projectID, &brief, body.CreationBrief != nil); number > 0 {
			intent["cast_ids"] = cast
			intent["episode_number"] = number
		}
	}
	fillCreativeBriefDefaults(&brief, style != nil && strings.TrimSpace(style.StylePrompt) != "")
	if brief.PresetID == "project-style" {
		if style != nil {
			brief.StyleFingerprint = creativeStyleFingerprint(style)
		}
	} else if brief.PresetID != "" {
		if p, e := s.findPreset(brief.PresetID); e == nil {
			brief.StyleFingerprint = creativeStyleFingerprint(p)
		}
	}
	intent["creation_brief"] = brief
	intent["idea"] = brief.Idea
	intent["scene_count"] = brief.SceneCount
	intent["reply"] = creativeBriefQuestion(brief)
	// The fixed question is English. When the user writes another language, keep the
	// planner's own question, which it writes in the user's language.
	if lang := strings.ToLower(strings.TrimSpace(res.UserLanguage)); lang != "" && !strings.HasPrefix(lang, "en") && strings.TrimSpace(res.Reply) != "" {
		intent["reply"] = res.Reply
	} else if number, ok := intent["episode_number"].(int); ok {
		intent["reply"] = fmt.Sprintf("Episode %d: %s\n\n%s", number, brief.Idea, intent["reply"])
	}
}

// chatCharacterChanges keeps the planner's non-empty, bounded character edits.
func chatCharacterChanges(res *agents.ChatIntentResponse) map[string]any {
	changes := map[string]any{}
	if c := res.CharacterChanges; c != nil {
		if name := strings.TrimSpace(c.Name); name != "" && len(name) <= 120 {
			changes["name"] = name
		}
		for key, value := range map[string]string{"appearance": c.Appearance, "description": c.Description, "personality": c.Personality} {
			if v := strings.TrimSpace(value); v != "" && len(v) <= 4000 {
				changes[key] = v
			}
		}
		if len(c.VisualRules) > 0 {
			changes["visual_rules"] = c.VisualRules
		}
		if len(c.VoiceRules) > 0 {
			changes["voice_rules"] = c.VoiceRules
		}
		if sd := strings.TrimSpace(c.SampleDialogue); sd != "" && len(sd) <= 4000 {
			changes["sample_dialogue"] = sd
		}
		if len(c.ReferenceAssetIDs) > 0 {
			changes["reference_asset_ids"] = c.ReferenceAssetIDs
		}
	}
	return changes
}

// resolveChatVideoActions fills the targets of the actions that make or check scene
// videos. An action with nothing to act on becomes "unknown" with a reply saying why.
func (s *Server) resolveChatVideoActions(ctx context.Context, turn *chatTurn, res *agents.ChatIntentResponse, action string, intent map[string]interface{}) string {
	scenes, progress := turn.scenes, turn.progress
	episodes := s.seriesEpisodes(turn.projectID)
	if action == "finish_video" {
		if script := chatEpisodeScript(scenes, episodes, res); script == "" {
			action = "unknown"
			intent["action"] = action
			intent["reply"] = "There is no story to finish yet. Tell me your idea and I'll plan one."
		} else {
			intent["script_id"] = script
		}
	}
	if action == "generate_storyboards" {
		if script := chatEpisodeScript(scenes, episodes, res); script == "" {
			action = "unknown"
			intent["action"] = action
			intent["reply"] = "There is no story to make scene photos for yet. Tell me your idea and I'll plan one."
		} else {
			intent["script_id"] = script
		}
	}
	if action == "set_scene_background" {
		action = s.resolveChatBackgroundAction(turn, episodes, res, intent)
	}
	if action == "render_scenes" {
		batch := chatSceneBatch(scenes, episodes, progress, res)
		ids := []string{}
		for _, scene := range batch {
			ids = append(ids, scene["id"].(string))
		}
		if len(batch) == 0 {
			action = "unknown"
			intent["action"] = action
			intent["reply"] = "Every scene there already has a video or is being made. Say “finish the video” and I'll join them and export it."
		} else {
			intent["scene_ids"], intent["scenes"] = ids, batch
		}
	}
	if action == "check_video" || action == "stop_waiting" {
		if waiting := chatWaitingScene(progress, scenes, res, turn.body.Selected); waiting == nil {
			action = "unknown"
			intent["action"] = action
			intent["reply"] = "No scene is waiting on an answer from the video service right now, so there is nothing to check."
		} else {
			intent["job_id"], intent["scene_id"], intent["scene_title"], intent["service"], intent["waiting_reason"] = waiting.Video.JobID, waiting.SceneID, waiting.Title, waiting.Video.Service, waiting.Video.Reason
		}
	}
	if action == "set_music" && plannerAsks(turn, res, action) {
		// Saving the music is done at once, so a reply that asks first saves nothing.
		action = "unknown"
		intent["action"] = action
	}
	if action == "set_music" {
		// Saving the direction is free and done at once; making the videos again is the
		// paid step, offered as one button with its price.
		if batch, reply := s.chatSetMusic(ctx, scenes, s.seriesEpisodes(turn.projectID), res); len(batch) == 0 {
			action = "unknown"
			intent["action"], intent["reply"] = action, reply
		} else {
			ids := []string{}
			for _, scene := range batch {
				ids = append(ids, scene["id"].(string))
			}
			action = "render_scenes"
			intent["action"], intent["reply"], intent["scene_ids"], intent["scenes"] = action, reply, ids, batch
		}
	}
	return action
}

func (s *Server) resolveChatBackgroundAction(turn *chatTurn, episodes []seriesEpisode, res *agents.ChatIntentResponse, intent map[string]interface{}) string {
	assets := s.turnAssets(turn)
	locations := []models.Asset{}
	for _, a := range assets {
		if isLocationType(a.Type) {
			locations = append(locations, a)
		}
	}
	var matched *models.Asset
	wantAsset := strings.TrimSpace(res.AssetID)
	for i := range locations {
		a := &locations[i]
		if wantAsset != "" && (a.ID == wantAsset || strings.EqualFold(strings.TrimSpace(a.Name), wantAsset)) {
			matched = a
			break
		}
	}
	if matched == nil && wantAsset == "" && len(locations) == 1 {
		matched = &locations[0]
	}
	if matched == nil {
		intent["action"] = "unknown"
		intent["reply"] = "I couldn't find that background in the Library. Upload or generate a background first, then apply it to your scenes."
		return "unknown"
	}
	var meta map[string]any
	_ = json.Unmarshal(matched.MetadataJSON, &meta)
	if meta["consistency_review"] == "rejected" {
		intent["action"] = "unknown"
		intent["reply"] = "That background was rejected and cannot be used. Pick or generate another background."
		return "unknown"
	}
	if _, err := s.imageURL(matched); err != nil {
		intent["action"] = "unknown"
		intent["reply"] = "That background's image is unavailable right now. Upload or generate a background first."
		return "unknown"
	}
	targets := []models.Scene{}
	seen := map[string]bool{}
	addScene := func(sc models.Scene) {
		if !seen[sc.ID] {
			seen[sc.ID] = true
			targets = append(targets, sc)
		}
	}
	if len(res.SceneIDs) > 0 {
		for _, want := range res.SceneIDs {
			for _, sc := range turn.scenes {
				if namesScene(want, sc) {
					addScene(sc)
				}
			}
		}
	} else if strings.TrimSpace(res.SceneID) != "" {
		for _, sc := range turn.scenes {
			if namesScene(res.SceneID, sc) {
				addScene(sc)
			}
		}
	} else if turn.body.Selected != nil && turn.body.Selected.Kind == "scene" {
		for _, sc := range turn.scenes {
			if sc.ID == turn.body.Selected.ID {
				addScene(sc)
			}
		}
	} else if script := chatEpisodeScript(turn.scenes, episodes, res); script != "" {
		for _, sc := range turn.scenes {
			if sc.ScriptID != nil && *sc.ScriptID == script {
				addScene(sc)
			}
		}
	} else {
		for _, sc := range turn.scenes {
			addScene(sc)
		}
	}
	if len(targets) == 0 {
		intent["action"] = "unknown"
		intent["reply"] = "There are no scenes in this story to apply a background to yet. Plan the scenes first."
		return "unknown"
	}
	targetIDs := make([]string, 0, len(targets))
	targetList := make([]map[string]any, 0, len(targets))
	for _, sc := range targets {
		targetIDs = append(targetIDs, sc.ID)
		targetList = append(targetList, map[string]any{"id": sc.ID, "title": sc.Title})
	}
	intent["asset_id"] = matched.ID
	intent["asset_name"] = matched.Name
	intent["scene_ids"] = targetIDs
	intent["scenes"] = targetList
	if len(targetIDs) == 1 {
		intent["scene_id"] = targetIDs[0]
	}
	return "set_scene_background"
}

// resolveChatServiceActions handles clearing failed videos (done at once, it is free),
// switching the video service and which editor panel to open.
func (s *Server) resolveChatServiceActions(turn *chatTurn, res *agents.ChatIntentResponse, action string, intent map[string]interface{}) string {
	if action == "clear_failed_videos" && plannerAsks(turn, res, action) {
		// Clearing is done at once, so a reply that asks first clears nothing.
		action = "unknown"
		intent["action"] = action
	}
	if action == "clear_failed_videos" {
		// Free and nothing is deleted, so the assistant does it straight away.
		switch n, e := s.database.ClearFailedRenders(turn.projectID); {
		case e != nil:
			action = "unknown"
			intent["action"], intent["reply"] = action, "I could not clear the failed videos just now. Ask me again in a moment."
		case n == 0:
			action = "unknown"
			intent["action"], intent["reply"] = action, "There are no failed video attempts left to clear."
		default:
			intent["cleared"], intent["reply"] = n, clearedFailedReply(n)
		}
	}
	if action == setSoundModeAction {
		action = s.chatSoundMode(turn.projectID, res, intent)
	}
	if action == "switch_video_service" {
		if choice, why := s.chatVideoSwitch(res.SwitchTo); choice == nil {
			action = "unknown"
			intent["action"] = action
			intent["reply"] = why
		} else {
			intent["video_switch"] = choice
		}
	}
	if action == "open_editor" {
		switch res.EditorPanel {
		case "voice", "music", "captions", "export":
			intent["editor_panel"] = res.EditorPanel
		default:
			intent["editor_panel"] = "edit"
		}
	}
	return action
}

// resolveChatCharacterSheets lists the characters generate_character_references draws
// and its picture calls, for the button to show before anything is spent: the ones the
// planner named (by id or name), or else every character without a usable picture.
func (s *Server) resolveChatCharacterSheets(turn *chatTurn, res *agents.ChatIntentResponse, action string, intent map[string]interface{}) string {
	if action == standInAction {
		// replace_real_people: the named characters, or (none named) every one who could
		// be read as a real person, which the endpoint decides.
		ids, list := []string{}, []map[string]string{}
		for _, want := range res.CharacterIDs {
			for _, c := range turn.chars {
				if c.ID == want || strings.EqualFold(strings.TrimSpace(want), strings.TrimSpace(c.Name)) {
					ids, list = append(ids, c.ID), append(list, map[string]string{"id": c.ID, "name": c.Name})
				}
			}
		}
		intent["character_ids"], intent["characters"] = ids, list
		return action
	}
	if action != "generate_character_references" {
		return action
	}
	named := []string{}
	for _, want := range res.CharacterIDs {
		for _, c := range turn.chars {
			if c.ID == want || strings.EqualFold(strings.TrimSpace(want), strings.TrimSpace(c.Name)) {
				named = append(named, c.ID)
			}
		}
	}
	chars, err := s.sheetCharacters(turn.projectID, named)
	if err != nil || len(chars) == 0 {
		action = "unknown"
		intent["action"] = action
		intent["reply"] = "Every character already has a reference picture, so there is nothing to make. To redo one, say which character."
		return action
	}
	ids, list := []string{}, []map[string]string{}
	for _, c := range chars {
		ids = append(ids, c.ID)
		list = append(list, map[string]string{"id": c.ID, "name": c.Name})
	}
	intent["character_ids"], intent["characters"], intent["image_calls"] = ids, list, len(chars)*characterSheetImageCalls
	return action
}

// chatIntentTargets fills the asset type, scene count and the scene, character and
// finished video the planner named, matching IDs first and scene titles as a fallback.
func (s *Server) chatIntentTargets(turn *chatTurn, res *agents.ChatIntentResponse, action string, intent map[string]interface{}) {
	scenes, chars, progress := turn.scenes, turn.chars, turn.progress
	switch res.AssetType {
	case "prop", "location", "background", "other":
		intent["asset_type"] = res.AssetType
	}
	if action != "generate_script" && res.SceneCount >= 1 && res.SceneCount <= 20 {
		intent["scene_count"] = res.SceneCount
	}
	for _, scene := range scenes {
		if scene.ID == res.SceneID || (res.SceneID == "" && len(scenes) == 1) {
			intent["scene_id"] = scene.ID
		}
	}
	if _, ok := intent["scene_id"]; !ok && sceneScopedAction(action) {
		// Agents sometimes name the scene instead of its ID; fall back to the title, then
		// to the scene the progress check already recommends for this same action.
		for _, scene := range scenes {
			if res.SceneID != "" && strings.EqualFold(strings.TrimSpace(res.SceneID), strings.TrimSpace(scene.Title)) {
				intent["scene_id"] = scene.ID
			}
		}
		if _, ok := intent["scene_id"]; !ok && progress.Next != nil && progress.Next.Next.Action == action {
			intent["scene_id"] = progress.Next.SceneID
		}
	}
	for _, character := range chars {
		if character.ID == res.CharacterID || (res.CharacterID == "" && len(chars) == 1) || (res.CharacterID != "" && strings.EqualFold(strings.TrimSpace(res.CharacterID), strings.TrimSpace(character.Name))) {
			intent["character_id"] = character.ID
			break
		}
	}
	if shotID := strings.TrimSpace(res.ShotID); shotID != "" {
		if shot, err := s.database.GetShot(shotID); err == nil {
			for _, sc := range scenes {
				if sc.ID == shot.SceneID {
					intent["shot_id"] = shot.ID
					intent["scene_id"] = sc.ID
					break
				}
			}
		}
	}
	for _, output := range turn.outputs {
		if output["id"] == res.OutputID || (res.OutputID == "" && len(turn.outputs) == 1) {
			intent["output_id"] = output["id"]
		}
	}
}

// chatGuardSelection keeps an action outside the user's selection from running unless
// it clearly names its own target or is a project-level step.
func chatGuardSelection(turn *chatTurn, res *agents.ChatIntentResponse, action string, selectionApplies bool, intent map[string]interface{}) string {
	if turn.body.Selected == nil || selectionApplies {
		return action
	}
	// Outside the selection only a clearly named target or a project-level step may run.
	named := action == "generate_script" || action == "insert_scenes" || action == "create_character" || action == "delete_episode" || action == "reorder_scenes" || action == "generate_image" || action == "style_ingest" || action == "generate_storyboards" || (action == "set_scene_background" && (strings.TrimSpace(res.AssetID) != "" || len(res.SceneIDs) > 0))
	for _, scene := range turn.scenes {
		if sceneScopedAction(action) && res.SceneID != "" && (scene.ID == res.SceneID || strings.EqualFold(strings.TrimSpace(res.SceneID), strings.TrimSpace(scene.Title))) {
			named = true
		}
	}
	if action == "manage_scene_cast" {
		if ids, _ := intent["scene_ids"].([]string); len(ids) > 0 && len(res.SceneIDs) > 0 {
			named = true
		}
	}
	for _, character := range turn.chars {
		if (action == "generate_character_reference" || action == "update_character" || action == "delete_character" || action == "generate_character_bible" || action == "assign_voice") &&
			res.CharacterID != "" &&
			(res.CharacterID == character.ID || strings.EqualFold(strings.TrimSpace(res.CharacterID), strings.TrimSpace(character.Name))) {
			named = true
		}
	}
	if action == "tweak_asset" || action == "update_asset" || action == "review_asset" || action == "regenerate_asset" || action == "recognise_asset" || action == "delete_asset" || action == "manage_asset_link" || action == "select_storyboard" {
		if strings.TrimSpace(res.AssetID) != "" {
			if aid, _ := intent["asset_id"].(string); aid != "" {
				named = true
			}
		}
	}
	if action == "refine_shot" || action == "update_shot" || action == "split_shot" || action == "duplicate_shot" || action == "render_shot" || action == "delete_shot" {
		if sid, _ := intent["shot_id"].(string); sid != "" && strings.TrimSpace(res.ShotID) != "" {
			named = true
		}
	}
	if action == "merge_shots" {
		if len(res.MergeIDs) >= 2 || len(res.ShotIDs) >= 2 {
			named = true
		}
	}
	if action == "retry_render" || action == "delete_output" || action == "select_take" || action == speechRepairAction {
		if oid, _ := intent["output_id"].(string); oid != "" && strings.TrimSpace(res.OutputID) != "" {
			named = true
		}
	}
	if action == "run_selfcheck" || action == "accept_selfcheck" {
		if (res.OutputID != "" && intent["output_id"] != "") || (res.AssetID != "" && intent["asset_id"] != "") {
			named = true
		}
	}
	if !named {
		action = "unknown"
		intent["action"] = action
		intent["reply"] = "I'm not sure which item you mean. Tell me the scene or character by name, or clear the selection above the message box to work on the whole project. Nothing was changed."
	}
	return action
}

// pinChatSelection points the action at the selected item, unless the planner named a
// different scene.
func (s *Server) pinChatSelection(turn *chatTurn, res *agents.ChatIntentResponse, action string, selectionApplies bool, intent map[string]interface{}) {
	selected := turn.body.Selected
	namedOtherScene := false
	for _, scene := range turn.scenes {
		if selected != nil && selected.Kind == "scene" && scene.ID != selected.ID && (scene.ID == res.SceneID || (res.SceneID != "" && strings.EqualFold(strings.TrimSpace(res.SceneID), strings.TrimSpace(scene.Title)))) {
			namedOtherScene = true
		}
	}
	if !selectionApplies || namedOtherScene {
		return
	}
	switch selected.Kind {
	case "character":
		if _, named := intent["character_id"]; !named || res.CharacterID == "" || action == "generate_character_reference" || action == "update_character" || action == "delete_character" || action == "generate_character_bible" || action == "assign_voice" {
			intent["character_id"] = selected.ID
		}
		if action == "manage_scene_cast" && len(res.CharacterIDs) == 0 && strings.TrimSpace(res.CharacterID) == "" {
			intent["character_id"] = selected.ID
			intent["character_ids"] = []string{selected.ID}
			if c := matchChatCharacter(turn, selected.ID); c != nil {
				intent["characters"] = []map[string]string{{"id": c.ID, "name": c.Name}}
			}
		}
	case "scene":
		if action == "generate_scenes" || action == "refine_scene" || action == "update_scene" || action == "update_scene_production" || action == "split_scene" || action == "duplicate_scene" || action == "render_scene" || action == "audit_storyboard" || action == "storyboard" || action == "select_storyboard" || action == "generate_shots" || action == "delete_scene" || action == "create_shot" || action == "reorder_shots" || action == "update_spoken_lines" || action == "fit_script" || action == "fit_script_duration" || action == "generate_assets" || action == "plan_assets" || (action == "manage_scene_cast" && len(res.SceneIDs) == 0) || (action == "manage_asset_link" && strings.TrimSpace(res.ShotID) == "") || (action == "delete_shot" && strings.TrimSpace(res.ShotID) == "") || action == makeVoiceTracksAction || (action == "set_scene_background" && len(res.SceneIDs) == 0) {
			intent["scene_id"] = selected.ID
		}
	case "shot":
		if action == "refine_shot" || action == "update_shot" || action == "split_shot" || action == "duplicate_shot" || action == "render_shot" || action == "delete_shot" || (action == "manage_asset_link" && strings.TrimSpace(res.ShotID) == "") {
			if shot, err := s.database.GetShot(selected.ID); err == nil {
				intent["shot_id"] = shot.ID
				intent["scene_id"] = shot.SceneID
			}
		} else if action == "reorder_shots" {
			if shot, err := s.database.GetShot(selected.ID); err == nil {
				intent["scene_id"] = shot.SceneID
			}
		}
	case "asset":
		if (action == "tweak_asset" || action == "update_asset" || action == "review_asset" || action == "regenerate_asset" || action == "recognise_asset" || action == "delete_asset" || action == "manage_asset_link" || action == "set_scene_background" || action == "select_storyboard" || action == "run_selfcheck" || action == "accept_selfcheck") && strings.TrimSpace(res.AssetID) == "" {
			intent["asset_id"] = selected.ID
			if a := s.matchChatAsset(turn, selected.ID); a != nil {
				intent["asset_name"] = a.Name
				if imageAsset(a.FilePath) {
					intent["asset_url"] = "/" + a.FilePath
				}
			}
		}
	case "output":
		if action == "retry_render" || action == "delete_output" || action == "select_take" || action == "run_selfcheck" || action == "accept_selfcheck" {
			intent["output_id"] = selected.ID
		}
	case "render_job":
		if action == "cancel_render_job" || action == "check_video" || action == "stop_waiting" {
			intent["job_id"] = selected.ID
		}
	}
}

// chatResponse is the action card, the pickable options and the project state, after
// checking the director context did not change while planning and recording the
// proposal.
func (s *Server) chatResponse(turn *chatTurn, intent map[string]interface{}, binding directorBinding, snapshot *directorContext) (map[string]interface{}, *chatTurnError) {
	projectID := turn.projectID
	rawAssets := s.turnAssets(turn)
	assetOptions := make([]map[string]any, 0, len(rawAssets))
	for _, a := range rawAssets {
		assetOptions = append(assetOptions, map[string]any{
			"id":          a.ID,
			"name":        a.Name,
			"type":        a.Type,
			"description": a.Description,
			"file_path":   a.FilePath,
			"is_image":    imageAsset(a.FilePath),
		})
	}
	episodes := turn.episodes
	if episodes == nil {
		episodes = []seriesEpisode{}
	}
	options := map[string]interface{}{
		"scenes":     turn.sceneOptions,
		"characters": turn.charOptions,
		"outputs":    turn.outputs,
		"assets":     assetOptions,
		"episodes":   episodes,
	}

	state, err := s.projectState(projectID)
	if err != nil {
		return nil, turnFailure(500, "failed to load project state")
	}

	response := map[string]interface{}{
		"intent":   intent,
		"options":  options,
		"state":    state,
		"warnings": []string{},
	}

	currentSelectionRaw, _ := s.database.GetDirectorSelection(binding.SessionID)
	var currentSelection directorSelection
	_ = json.Unmarshal(currentSelectionRaw, &currentSelection) // a missing or unreadable selection reads as none; the revision check rejects it
	current, err := s.buildDirectorContext(projectID, currentSelection)
	if err != nil || ((len(currentSelection.CharacterIDs) > 0 || len(currentSelection.AssetIDs) > 0) && current.Revision != snapshot.Revision) {
		return nil, turnFailure(409, errDirectorContextChanged.Error())
	}
	selection, _ := json.Marshal(binding.Selection)
	id, err := s.database.CreateDirectorProposal(binding.SessionID, projectID, snapshot.Revision, selection)
	if err != nil {
		return nil, turnFailure(500, err.Error())
	}
	intent["director_proposal"] = id
	response["session_id"] = binding.SessionID
	response["context_revision"] = snapshot.Revision
	response["warnings"] = snapshot.Warnings
	return response, nil
}

// Keep model output on the action-card contract, including legacy agent replies.
func canonicalChatAction(action string) string {
	switch action {
	case "create_script", "add_scene":
		return "generate_script"
	case "open_editor", "open_voices", "watch_videos", "open_settings",
		"finish_video", "resync_export", "render_scenes", "check_video", "stop_waiting",
		"switch_video_service", "clear_failed_videos", "set_music", standInAction, setSoundModeAction,
		makeVoiceTracksAction, approveClipsAction, "update_character", "create_character",
		"delete_character", "generate_character_bible", "assign_voice", "auto_assign_voices",
		"update_voice_preferences", "manage_scene_cast", "manage_asset_link",
		"create_scene", "update_scene", "update_scene_production", "split_scene", "merge_scenes", "duplicate_scene", "rename_episode", "conversationalize_scenes",
		"create_shot", "update_shot", "split_shot", "merge_shots", "duplicate_shot", "delete_shot",
		"reorder_shots", "reorder_scenes", "update_spoken_lines", "fit_script_duration",
		"tweak_asset", "update_asset", "review_asset", "regenerate_asset", "recognise_asset", "delete_asset", "select_storyboard",
		"delete_episode", "delete_output", "select_take", "run_selfcheck", "accept_selfcheck",
		"undo_edit", "cancel_op", "cancel_render_job", "steer_op", "update_settings", "update_style",
		"edit_timeline", "generate_captions", "localize_captions", "generate_voiceover",
		"accept_ai_edit", "discard_ai_edit", "listen_composition", "export_composition", "update_brand",
		"generate_image", "generate_character_reference", "generate_character_references",
		"generate_script", "insert_scenes", "generate_scenes", "generate_shots", "audit_storyboard",
		"storyboard", "render_scene", "render_shot", "retry_render", "generate_assets",
		"refine_scene", "refine_shot", "delete_scene", "style_ingest", "plan_assets", "fit_script",
		"set_scene_background", "generate_storyboards", speechRepairAction, aiEditAction:
		return action
	default:
		return "unknown"
	}
}

func sceneScopedAction(action string) bool {
	switch action {
	case "generate_scenes", "storyboard", "select_storyboard", "audit_storyboard", "render_scene",
		"generate_shots", "refine_scene", "update_scene", "update_scene_production", "split_scene",
		"duplicate_scene", "delete_scene", "create_shot", "update_shot", "split_shot", "duplicate_shot",
		"delete_shot", "reorder_shots", "manage_scene_cast", "manage_asset_link", "generate_assets",
		"plan_assets", "fit_script", "fit_script_duration", "update_spoken_lines",
		"set_scene_background", makeVoiceTracksAction:
		return true
	}
	return false
}

// resolveChatInsertScenes resolves insert_scenes (and coerces a mistargeted generate_scenes
// with no target scene_id into insert_scenes when an episode already exists).
func resolveChatInsertScenes(turn *chatTurn, res *agents.ChatIntentResponse, action string, intent map[string]interface{}) string {
	if action == "generate_scenes" {
		sid, _ := intent["scene_id"].(string)
		if strings.TrimSpace(sid) == "" && len(turn.scenes) > 0 &&
			(res.SceneCount > 0 || strings.TrimSpace(res.AfterSceneID) != "" || strings.TrimSpace(res.Instruction) != "") {
			action = "insert_scenes"
			intent["action"] = action
		}
	}
	if action != "insert_scenes" {
		return action
	}
	if len(turn.scenes) == 0 && len(turn.episodes) == 0 {
		intent["action"] = "unknown"
		intent["reply"] = "There is no episode to add scenes to yet. Tell me your story idea and I'll create one first."
		return "unknown"
	}
	afterRaw := strings.TrimSpace(res.AfterSceneID)
	if afterRaw == "" {
		afterRaw = strings.TrimSpace(res.SceneID)
	}
	var afterScene *models.Scene
	afterID := ""
	switch strings.ToLower(afterRaw) {
	case "start":
		afterID = "start"
	case "", "end":
		afterID = ""
	default:
		for i := range turn.scenes {
			sc := &turn.scenes[i]
			if sc.ID == afterRaw || strings.EqualFold(strings.TrimSpace(sc.Title), afterRaw) {
				afterScene = sc
				afterID = sc.ID
				break
			}
		}
	}
	if afterID == "" && afterRaw == "" && turn.body.Selected != nil && turn.body.Selected.Kind == "scene" {
		for i := range turn.scenes {
			if turn.scenes[i].ID == turn.body.Selected.ID {
				afterScene = &turn.scenes[i]
				afterID = afterScene.ID
				break
			}
		}
	}
	delete(intent, "scene_id")
	intent["after_scene_id"] = afterID
	scriptID := ""
	if afterScene != nil && afterScene.ScriptID != nil && *afterScene.ScriptID != "" {
		scriptID = *afterScene.ScriptID
	} else {
		scriptID = chatEpisodeScript(turn.scenes, turn.episodes, res)
	}
	if scriptID != "" {
		intent["script_id"] = scriptID
	}
	count := res.SceneCount
	if count < 1 {
		count = 1
	} else if count > 6 {
		count = 6
	}
	intent["scene_count"] = count
	return action
}

// retiredClipReply is what the user is told when a one-off clip from a picture is asked for.
const retiredClipReply = "I can't make a one-off clip straight from a picture any more. Clips are made by rendering a scene: tell me what should happen and I'll write a short scene for it. Your picture is saved in the Library; connect it to the scene's character or place and the clip is made from it."

func chatMode(auto, full bool) string {
	if full {
		return "full auto: the user wants the finished video end-to-end with as few clicks as possible. For a new story they confirm the plan once; the app then makes character pictures, Scene 1 and hard-cut opening images (chained scenes skip throwaway storyboards), auto-remakes bad pictures once, renders chained videos, automatically retries a flagged speech clip OR visually bad clip once, runs ai_edit once, joins with captions and music, and exports the final video, using image and video credits. Say that confirming is the only click. Free planning and CRUD steps (insert_scenes, create_character, manage_scene_cast, manage_asset_link, create_shot, reorder_shots, reorder_scenes, update_asset) and check_video start by themselves, and finish_video, render_scenes, generate_character_references, generate_character_reference, generate_scenes, storyboard, tweak_asset, audit_storyboard, generate_assets, render_scene, render_shot, retry_render, generate_image, replace_real_people, make_voice_tracks, approve_clips and fit_script start by themselves as soon as they are ready (fit_script also saves the fitted lines); repair_clip_speech also starts by itself, but only once per clip: it is the one automatic re-render a clip whose speech the check flagged gets, and after it the clip is asked about; finishing the video also runs ai_edit once and keeps its proposal only when every check passes, and an ai_edit card starts by itself; only destructive deletes (delete_scene, delete_character, delete_shot, delete_asset, delete_episode, delete_output) and edits to a character's details wait for the user; finish_video and render_scenes first make the missing reference pictures of the scenes' characters, all at once, so never offer per-character picture buttons first. Decide every detail yourself and never ask the user to press per-scene buttons. The only questions allowed are the one plan confirmation, a destructive step, a required input that is missing, and about a flagged clip: for its speech only once its one automatic retry is done (say you already shortened the line and re-rendered it once) or when it spoke the wrong language or nothing; any other question is overruled and the step goes ahead."
	}
	if auto {
		return "auto: free steps (review images first — insert_scenes, create_character, manage_scene_cast, manage_asset_link, create_shot, reorder_shots, reorder_scenes, update_asset, refine_scene, refine_shot, generate_shots, plan_assets, set_scene_background, check_video, approve_clips, export_composition) and opening image prep (generate_character_references, generate_character_reference, storyboard, generate_storyboards, tweak_asset) start by themselves so opening photos are ready fast, and ai_edit also starts automatically (proposing a non-destructive edit for user review on standalone ai_edit, and auto-accepting & exporting during Autopilot join/export when every check passes), while ALWAYS pausing before any video rendering (render_scene, render_scenes, finish_video) so the user can review and tweak pictures, backgrounds, and start/end transitions before spending video credits. Steps that render or delete things (delete_scene, delete_character, delete_shot, delete_asset, delete_episode, delete_output) still wait for the user's click, and so does update_character (check the rewritten details first), and so does provider-switching set_sound_mode, and so does fit_script (the user sees the script before and after and chooses), and so does repair_clip_speech (the user sees the shorter lines and the price of the new clip, then chooses); say so. Decide details yourself and do not ask for confirmation of free or opening-image steps."
	}
	return "manual: every step waits for the user to press its button (planning, images, backgrounds, and video renders), except approve_clips, which starts by itself when the user asks to approve the videos; say you are approving them now."
}

// chatSpeechFit tells the assistant which scenes still to be made cannot say their lines
// in time, or only just, so it can offer fit_script before their video is made.
func chatSpeechFit(scenes []stageScene) []map[string]string {
	out := []map[string]string{}
	for _, sc := range scenes {
		if sc.Speech == "tight" || sc.Speech == "too_long" {
			out = append(out, map[string]string{"scene_id": sc.ID, "title": sc.Title, "verdict": sc.Speech, "summary": sc.SpeechSummary})
		}
	}
	return out
}
