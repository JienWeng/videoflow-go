package api

import (
	"fmt"
	"strings"

	"videoflow-go/internal/agents"
	"videoflow-go/internal/models"
)

func (s *Server) matchChatAsset(turn *chatTurn, raw string) *models.Asset {
	assets := s.turnAssets(turn)
	raw = strings.TrimSpace(raw)
	if raw == "" && turn.body.Selected != nil && turn.body.Selected.Kind == "asset" {
		raw = turn.body.Selected.ID
	}
	if raw != "" {
		for i := range assets {
			if assets[i].ID == raw {
				return &assets[i]
			}
		}
		for i := range assets {
			if strings.EqualFold(strings.TrimSpace(assets[i].Name), raw) {
				return &assets[i]
			}
		}
		return nil
	}
	if len(assets) == 1 {
		return &assets[0]
	}
	return nil
}

func matchChatCharacter(turn *chatTurn, raw string) *models.Character {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	for i := range turn.chars {
		if turn.chars[i].ID == raw {
			return &turn.chars[i]
		}
	}
	for i := range turn.chars {
		if strings.EqualFold(strings.TrimSpace(turn.chars[i].Name), raw) {
			return &turn.chars[i]
		}
	}
	return nil
}

func matchChatSceneRef(turn *chatTurn, raw string) *models.Scene {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	for i := range turn.scenes {
		if turn.scenes[i].ID == raw {
			return &turn.scenes[i]
		}
	}
	for i := range turn.scenes {
		if strings.EqualFold(strings.TrimSpace(turn.scenes[i].Title), raw) {
			return &turn.scenes[i]
		}
	}
	return nil
}

func (s *Server) matchChatShot(turn *chatTurn, raw string) (*models.Shot, *models.Scene) {
	raw = strings.TrimSpace(raw)
	if raw == "" && turn.body.Selected != nil && turn.body.Selected.Kind == "shot" {
		raw = turn.body.Selected.ID
	}
	if raw == "" {
		return nil, nil
	}
	shot, err := s.database.GetShot(raw)
	if err != nil {
		return nil, nil
	}
	scene, err := s.database.GetScene(shot.SceneID)
	if err != nil || scene.ProjectID == nil || *scene.ProjectID != turn.projectID {
		return nil, nil
	}
	return shot, scene
}

func matchChatEpisode(turn *chatTurn, res *agents.ChatIntentResponse) *seriesEpisode {
	if sid := strings.TrimSpace(res.ScriptID); sid != "" {
		for i := range turn.episodes {
			if turn.episodes[i].ScriptID == sid {
				return &turn.episodes[i]
			}
		}
	}
	if res.EpisodeNumber >= 1 && res.EpisodeNumber <= len(turn.episodes) {
		return &turn.episodes[res.EpisodeNumber-1]
	}
	if sc := matchChatSceneRef(turn, res.SceneID); sc != nil && sc.ScriptID != nil {
		for i := range turn.episodes {
			if turn.episodes[i].ScriptID == *sc.ScriptID {
				return &turn.episodes[i]
			}
		}
	}
	if len(turn.episodes) == 1 {
		return &turn.episodes[0]
	}
	return nil
}

func (s *Server) selectedSceneIDForTurn(turn *chatTurn) string {
	if turn.body.Selected == nil {
		return ""
	}
	if turn.body.Selected.Kind == "scene" {
		if sc := matchChatSceneRef(turn, turn.body.Selected.ID); sc != nil {
			return sc.ID
		}
	}
	if turn.body.Selected.Kind == "shot" {
		if _, sc := s.matchChatShot(turn, turn.body.Selected.ID); sc != nil {
			return sc.ID
		}
	}
	return ""
}

func (s *Server) resolveChatSceneID(turn *chatTurn, res *agents.ChatIntentResponse, intent map[string]interface{}) string {
	if sid, _ := intent["scene_id"].(string); strings.TrimSpace(sid) != "" {
		if sc := matchChatSceneRef(turn, sid); sc != nil {
			return sc.ID
		}
	}
	if sc := matchChatSceneRef(turn, res.SceneID); sc != nil {
		intent["scene_id"] = sc.ID
		return sc.ID
	}
	if sid := s.selectedSceneIDForTurn(turn); sid != "" {
		intent["scene_id"] = sid
		return sid
	}
	if len(turn.scenes) == 1 {
		intent["scene_id"] = turn.scenes[0].ID
		return turn.scenes[0].ID
	}
	return ""
}

func chatAssetChanges(res *agents.ChatIntentResponse, asset *models.Asset) map[string]string {
	changes := map[string]string{}
	if res.AssetChanges == nil {
		return changes
	}
	if name := strings.TrimSpace(res.AssetChanges.Name); name != "" && len(name) <= 200 {
		changes["name"] = name
	}
	if desc := strings.TrimSpace(res.AssetChanges.Description); desc != "" && len(desc) <= 8000 {
		changes["description"] = desc
	}
	if rawType := normalizeAssetType(res.AssetChanges.Type); rawType != "" {
		switch rawType {
		case "character_reference", "location", "prop", "other":
			if asset == nil || normalizeAssetType(asset.Type) == "location" || asset.Type == "character_reference" || asset.Type == "prop" || asset.Type == "other" {
				changes["type"] = rawType
			}
		}
	}
	return changes
}

func (s *Server) resolveChatCRUDActions(turn *chatTurn, res *agents.ChatIntentResponse, action string, intent map[string]interface{}) string {
	switch action {
	case "create_character":
		intent["character_changes"] = chatCharacterChanges(res)
		delete(intent, "character_id")
		if strings.TrimSpace(res.SceneID) == "" && (turn.body.Selected == nil || turn.body.Selected.Kind != "scene") {
			delete(intent, "scene_id")
		}
		return action

	case "delete_character":
		if len(turn.chars) == 0 {
			intent["action"] = "unknown"
			intent["reply"] = "There are no characters in this project to delete."
			return "unknown"
		}
		var matched *models.Character
		if res.CharacterID != "" {
			matched = matchChatCharacter(turn, res.CharacterID)
		} else if turn.body.Selected != nil && turn.body.Selected.Kind == "character" {
			matched = matchChatCharacter(turn, turn.body.Selected.ID)
		} else if len(turn.chars) == 1 {
			matched = &turn.chars[0]
		}
		if matched != nil {
			intent["character_id"] = matched.ID
		} else {
			delete(intent, "character_id")
		}
		return action

	case "manage_scene_cast":
		return s.resolveChatManageCast(turn, res, intent)

	case "manage_asset_link":
		return s.resolveChatAssetLink(turn, res, intent)

	case "create_shot":
		if len(turn.scenes) == 0 {
			intent["action"] = "unknown"
			intent["reply"] = "There are no scenes in this project to add a shot to yet."
			return "unknown"
		}
		s.resolveChatSceneID(turn, res, intent)
		dur := 4
		details := map[string]any{}
		if res.ShotDetails != nil {
			if res.ShotDetails.Duration > 0 {
				dur = res.ShotDetails.Duration
				if dur > 12 {
					dur = 12
				}
			}
			if cam := clip(res.ShotDetails.Camera, 120); cam != "" {
				details["camera"] = cam
			}
			if mov := clip(res.ShotDetails.Movement, 120); mov != "" {
				details["movement"] = mov
			}
		}
		details["duration"] = dur
		intent["shot_details"] = details
		return action

	case "delete_shot":
		if len(turn.scenes) == 0 {
			intent["action"] = "unknown"
			intent["reply"] = "There are no scenes or shots in this project."
			return "unknown"
		}
		if shot, shotScene := s.matchChatShot(turn, res.ShotID); shot != nil && shotScene != nil {
			intent["shot_id"] = shot.ID
			intent["scene_id"] = shotScene.ID
		} else {
			s.resolveChatSceneID(turn, res, intent)
		}
		return action

	case "reorder_shots":
		if len(turn.scenes) == 0 {
			intent["action"] = "unknown"
			intent["reply"] = "There are no scenes in this project yet."
			return "unknown"
		}
		sceneID := s.resolveChatSceneID(turn, res, intent)
		if sceneID != "" {
			shots, _ := s.database.ListShots(sceneID)
			if len(shots) < 2 {
				intent["action"] = "unknown"
				intent["reply"] = "This scene needs at least 2 shots before you can reorder them."
				return "unknown"
			}
			byID := make(map[string]models.Shot, len(shots))
			for _, sh := range shots {
				byID[sh.ID] = sh
			}
			seen := make(map[string]bool, len(shots))
			ordered := make([]models.Shot, 0, len(shots))
			for _, wantID := range res.ShotIDs {
				wantID = strings.TrimSpace(wantID)
				if sh, ok := byID[wantID]; ok && !seen[wantID] {
					seen[wantID] = true
					ordered = append(ordered, sh)
				}
			}
			for _, sh := range shots {
				if !seen[sh.ID] {
					seen[sh.ID] = true
					ordered = append(ordered, sh)
				}
			}
			shotIDs := make([]string, 0, len(ordered))
			shotList := make([]map[string]any, 0, len(ordered))
			for i, sh := range ordered {
				shotIDs = append(shotIDs, sh.ID)
				shotList = append(shotList, map[string]any{
					"id":         sh.ID,
					"shot_order": i,
					"prompt":     sh.Prompt,
				})
			}
			intent["shot_ids"] = shotIDs
			intent["shots"] = shotList
		}
		return action

	case "reorder_scenes":
		return resolveChatReorderScenes(turn, res, intent)

	case "tweak_asset":
		if len(s.turnAssets(turn)) == 0 {
			intent["action"] = "unknown"
			intent["reply"] = "There are no images in the Library to tweak yet."
			return "unknown"
		}
		if asset := s.matchChatAsset(turn, res.AssetID); asset != nil {
			if !imageAsset(asset.FilePath) {
				intent["action"] = "unknown"
				intent["reply"] = "Only image assets can be tweaked."
				return "unknown"
			}
			intent["asset_id"] = asset.ID
			intent["asset_name"] = asset.Name
			intent["asset_url"] = "/" + asset.FilePath
		}
		return action

	case "update_asset":
		if len(s.turnAssets(turn)) == 0 {
			intent["action"] = "unknown"
			intent["reply"] = "There are no Library assets to edit yet."
			return "unknown"
		}
		asset := s.matchChatAsset(turn, res.AssetID)
		if asset != nil {
			intent["asset_id"] = asset.ID
			intent["asset_name"] = asset.Name
			if imageAsset(asset.FilePath) {
				intent["asset_url"] = "/" + asset.FilePath
			}
		}
		intent["asset_changes"] = chatAssetChanges(res, asset)
		return action

	case "delete_asset":
		if len(s.turnAssets(turn)) == 0 {
			intent["action"] = "unknown"
			intent["reply"] = "There are no assets in the Library to delete."
			return "unknown"
		}
		if asset := s.matchChatAsset(turn, res.AssetID); asset != nil {
			intent["asset_id"] = asset.ID
			intent["asset_name"] = asset.Name
			if imageAsset(asset.FilePath) {
				intent["asset_url"] = "/" + asset.FilePath
			}
		}
		return action

	case "delete_episode":
		if len(turn.episodes) == 0 {
			intent["action"] = "unknown"
			intent["reply"] = "There are no episodes in this project to delete."
			return "unknown"
		}
		if ep := matchChatEpisode(turn, res); ep != nil {
			intent["script_id"] = ep.ScriptID
			intent["episode_number"] = ep.Number
			intent["episode_title"] = ep.Title
		}
		return action

	case "delete_output":
		if len(turn.outputs) == 0 {
			intent["action"] = "unknown"
			intent["reply"] = "There are no rendered video takes to delete."
			return "unknown"
		}
		return action
	}
	return action
}

func (s *Server) resolveChatManageCast(turn *chatTurn, res *agents.ChatIntentResponse, intent map[string]interface{}) string {
	if len(turn.scenes) == 0 {
		intent["action"] = "unknown"
		intent["reply"] = "There are no scenes in this project yet. Create or add a scene first."
		return "unknown"
	}
	if len(turn.chars) == 0 {
		intent["action"] = "unknown"
		intent["reply"] = "There are no characters in this project yet. Add a character first."
		return "unknown"
	}
	op := strings.ToLower(strings.TrimSpace(res.Operation))
	switch op {
	case "remove", "detach", "delete", "drop":
		op = "remove"
	default:
		op = "add"
	}
	intent["operation"] = op

	targetScenes := []models.Scene{}
	seenScenes := map[string]bool{}
	addScene := func(sc *models.Scene) {
		if sc != nil && !seenScenes[sc.ID] {
			seenScenes[sc.ID] = true
			targetScenes = append(targetScenes, *sc)
		}
	}
	for _, want := range res.SceneIDs {
		addScene(matchChatSceneRef(turn, want))
	}
	if len(targetScenes) == 0 && res.SceneID != "" {
		addScene(matchChatSceneRef(turn, res.SceneID))
	}
	if len(targetScenes) == 0 && turn.body.Selected != nil && turn.body.Selected.Kind == "scene" {
		addScene(matchChatSceneRef(turn, turn.body.Selected.ID))
	}
	if len(targetScenes) == 0 && len(turn.scenes) == 1 {
		addScene(&turn.scenes[0])
	}
	if len(targetScenes) > 0 {
		sceneIDs := make([]string, 0, len(targetScenes))
		sceneList := make([]map[string]any, 0, len(targetScenes))
		for _, sc := range targetScenes {
			sceneIDs = append(sceneIDs, sc.ID)
			sceneList = append(sceneList, map[string]any{"id": sc.ID, "title": sc.Title, "duration": sc.Duration})
		}
		intent["scene_ids"] = sceneIDs
		intent["scenes"] = sceneList
		if len(sceneIDs) == 1 {
			intent["scene_id"] = sceneIDs[0]
		} else {
			delete(intent, "scene_id")
		}
	} else {
		delete(intent, "scene_id")
	}

	targetChars := []models.Character{}
	seenChars := map[string]bool{}
	addChar := func(c *models.Character) {
		if c != nil && !seenChars[c.ID] {
			seenChars[c.ID] = true
			targetChars = append(targetChars, *c)
		}
	}
	for _, want := range res.CharacterIDs {
		addChar(matchChatCharacter(turn, want))
	}
	if len(targetChars) == 0 && res.CharacterID != "" {
		addChar(matchChatCharacter(turn, res.CharacterID))
	}
	if len(targetChars) == 0 && turn.body.Selected != nil && turn.body.Selected.Kind == "character" {
		addChar(matchChatCharacter(turn, turn.body.Selected.ID))
	}
	if len(targetChars) == 0 && len(turn.chars) == 1 {
		addChar(&turn.chars[0])
	}
	if len(targetChars) > 0 {
		charIDs := make([]string, 0, len(targetChars))
		charList := make([]map[string]string, 0, len(targetChars))
		for _, c := range targetChars {
			charIDs = append(charIDs, c.ID)
			charList = append(charList, map[string]string{"id": c.ID, "name": c.Name})
		}
		intent["character_ids"] = charIDs
		intent["characters"] = charList
		if len(charIDs) == 1 {
			intent["character_id"] = charIDs[0]
		} else {
			delete(intent, "character_id")
		}
	} else {
		delete(intent, "character_id")
	}
	return "manage_scene_cast"
}

func (s *Server) resolveChatAssetLink(turn *chatTurn, res *agents.ChatIntentResponse, intent map[string]interface{}) string {
	if len(s.turnAssets(turn)) == 0 {
		intent["action"] = "unknown"
		intent["reply"] = "There are no assets in the Library to attach yet. Generate or upload an asset first."
		return "unknown"
	}
	op := strings.ToLower(strings.TrimSpace(res.Operation))
	switch op {
	case "detach", "remove", "unlink", "delete":
		op = "detach"
	default:
		op = "attach"
	}
	intent["operation"] = op

	asset := s.matchChatAsset(turn, res.AssetID)
	var shot *models.Shot
	var shotScene *models.Scene
	if strings.TrimSpace(res.ShotID) != "" || (strings.TrimSpace(res.SceneID) == "" && turn.body.Selected != nil && turn.body.Selected.Kind == "shot") {
		shot, shotScene = s.matchChatShot(turn, res.ShotID)
	}
	if shot != nil && shotScene != nil {
		intent["shot_id"] = shot.ID
		intent["scene_id"] = shotScene.ID
	} else {
		delete(intent, "shot_id")
		s.resolveChatSceneID(turn, res, intent)
	}

	if op == "attach" && shot == nil && asset != nil && asset.Type != "prop" && !isLocationType(asset.Type) {
		intent["action"] = "unknown"
		intent["reply"] = fmt.Sprintf("“%s” is a %s asset. Scene links only accept prop or location assets — add characters to scene cast instead, or attach the asset to a specific shot.", asset.Name, asset.Type)
		return "unknown"
	}
	if asset != nil {
		intent["asset_id"] = asset.ID
		intent["asset_name"] = asset.Name
		if imageAsset(asset.FilePath) {
			intent["asset_url"] = "/" + asset.FilePath
		}
	}
	return "manage_asset_link"
}

func resolveChatReorderScenes(turn *chatTurn, res *agents.ChatIntentResponse, intent map[string]interface{}) string {
	if len(turn.scenes) < 2 {
		intent["action"] = "unknown"
		intent["reply"] = "Add at least 2 scenes before reordering them."
		return "unknown"
	}
	seen := map[string]bool{}
	matched := make([]models.Scene, 0, len(turn.scenes))
	addScene := func(sc *models.Scene) {
		if sc != nil && !seen[sc.ID] {
			seen[sc.ID] = true
			matched = append(matched, *sc)
		}
	}
	for _, want := range res.SceneIDs {
		addScene(matchChatSceneRef(turn, want))
	}
	if len(matched) < 2 {
		matched = matched[:0]
		seen = map[string]bool{}
		epScript := chatEpisodeScript(turn.scenes, turn.episodes, res)
		for i := range turn.scenes {
			sc := &turn.scenes[i]
			if epScript == "" || (sc.ScriptID != nil && *sc.ScriptID == epScript) {
				addScene(sc)
			}
		}
		if len(matched) < 2 {
			matched = matched[:0]
			seen = map[string]bool{}
			for i := range turn.scenes {
				addScene(&turn.scenes[i])
			}
		}
	}
	if len(matched) < 2 {
		intent["action"] = "unknown"
		intent["reply"] = "This episode needs at least 2 scenes to reorder."
		return "unknown"
	}
	ids := make([]string, 0, len(matched))
	list := make([]map[string]any, 0, len(matched))
	for _, sc := range matched {
		ids = append(ids, sc.ID)
		list = append(list, map[string]any{"id": sc.ID, "title": sc.Title, "duration": sc.Duration})
	}
	intent["scene_ids"] = ids
	intent["scenes"] = list
	return "reorder_scenes"
}
