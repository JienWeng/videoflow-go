package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
	"videoflow-go/internal/models"
)

type AssetUse struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

const assetUsageSQL = `
 SELECT 'scene',id,title FROM scenes WHERE project_id=? AND (EXISTS(SELECT 1 FROM json_tree(CASE WHEN json_valid(asset_ids_json) THEN asset_ids_json ELSE '[]' END) WHERE value=?) OR EXISTS(SELECT 1 FROM json_tree(CASE WHEN json_valid(scene_json) THEN scene_json ELSE '{}' END) WHERE value=?))
 UNION SELECT 'character',id,name FROM characters WHERE project_id=? AND EXISTS(SELECT 1 FROM json_tree(reference_asset_ids_json) WHERE value=?)
 UNION SELECT 'shot',sh.id,sc.title FROM shots sh JOIN scenes sc ON sc.id=sh.scene_id WHERE sc.project_id=? AND (EXISTS(SELECT 1 FROM json_tree(sh.asset_ids_json) WHERE value=?) OR EXISTS(SELECT 1 FROM json_tree(sh.shot_json) WHERE value=?))
 UNION SELECT 'render',id,COALESCE(scene_id,'Video render') FROM render_jobs WHERE project_id=? AND EXISTS(SELECT 1 FROM json_tree(request_json) WHERE value=?)
 UNION SELECT 'version',id,name FROM assets WHERE project_id=? AND id!=? AND EXISTS(SELECT 1 FROM json_tree(metadata_json) WHERE key IN ('source_asset_id','variant_group_id') AND value=?)
 UNION SELECT 'session',ds.id,ds.title FROM director_contexts dc JOIN director_sessions ds ON ds.id=dc.session_id WHERE ds.project_id=? AND EXISTS(SELECT 1 FROM json_tree(dc.selection) WHERE value=?)`

func assetUses(query interface {
	Query(string, ...any) (*sql.Rows, error)
}, project, id string) ([]AssetUse, error) {
	rows, err := query.Query(assetUsageSQL, project, id, id, project, id, project, id, id, project, id, project, id, id, project, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []AssetUse{}
	for rows.Next() {
		var use AssetUse
		if err = rows.Scan(&use.Kind, &use.ID, &use.Name); err != nil {
			return nil, err
		}
		result = append(result, use)
	}
	return result, rows.Err()
}
func (d *DB) AssetUses(project, id string) ([]AssetUse, error) {
	return assetUses(d.reader(), project, id)
}

// DeleteUnusedAsset keeps shared/frozen references valid and checks ownership in the same transaction.
func (d *DB) DeleteUnusedAsset(project, id string) ([]AssetUse, error) {
	tx, err := d.conn.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var owned string
	if err = tx.QueryRow(`SELECT id FROM assets WHERE id=? AND project_id=?`, id, project).Scan(&owned); err != nil {
		return nil, err
	}
	uses, err := assetUses(tx, project, id)
	if err != nil {
		return nil, err
	}
	if len(uses) > 0 {
		return uses, nil
	}
	if _, err = tx.Exec(`DELETE FROM assets WHERE id=? AND project_id=?`, id, project); err != nil {
		return nil, err
	}
	return uses, tx.Commit()
}

func stripStringID(ids []string, target string) ([]string, bool) {
	out := make([]string, 0, len(ids))
	changed := false
	for _, item := range ids {
		if item == target {
			changed = true
			continue
		}
		out = append(out, item)
	}
	return out, changed
}

func stripJSONSliceField(obj map[string]json.RawMessage, key, target string) bool {
	raw, ok := obj[key]
	if !ok {
		return false
	}
	var ids []string
	if json.Unmarshal(raw, &ids) != nil {
		return false
	}
	next, changed := stripStringID(ids, target)
	if !changed {
		return false
	}
	encoded, err := json.Marshal(next)
	if err != nil {
		return false
	}
	obj[key] = encoded
	return true
}

func stripSceneMetadataID(sceneRaw []byte, target string) ([]byte, bool) {
	var doc map[string]json.RawMessage
	if json.Unmarshal(sceneRaw, &doc) != nil || doc == nil {
		return sceneRaw, false
	}
	changed := stripJSONSliceField(doc, "story_asset_ids", target)
	if sbRaw, ok := doc["active_storyboard_id"]; ok {
		var sb string
		if json.Unmarshal(sbRaw, &sb) == nil && sb == target {
			delete(doc, "active_storyboard_id")
			changed = true
		}
	}
	if briefRaw, ok := doc["generation_brief"]; ok {
		var brief map[string]json.RawMessage
		if json.Unmarshal(briefRaw, &brief) == nil && brief != nil && stripJSONSliceField(brief, "reference_asset_ids", target) {
			doc["generation_brief"], _ = json.Marshal(brief)
			changed = true
		}
	}
	if prodRaw, ok := doc["production"]; ok {
		var prod map[string]json.RawMessage
		if json.Unmarshal(prodRaw, &prod) == nil && prod != nil {
			var endID, endTrans string
			_ = json.Unmarshal(prod["end_frame_asset_id"], &endID)
			_ = json.Unmarshal(prod["end_transition"], &endTrans)
			if endID == target {
				delete(prod, "end_frame_asset_id")
				if endTrans == "asset" {
					delete(prod, "end_transition")
				}
				doc["production"], _ = json.Marshal(prod)
				changed = true
			}
		}
	}
	if !changed {
		return sceneRaw, false
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return sceneRaw, false
	}
	return out, true
}

func stripDirectorSelectionID(raw []byte, target string) ([]byte, bool) {
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil || doc == nil {
		return raw, false
	}
	changed := false
	for k, v := range doc {
		switch typed := v.(type) {
		case string:
			if typed == target {
				delete(doc, k)
				changed = true
			}
		case []any:
			kept := make([]any, 0, len(typed))
			sliceChanged := false
			for _, elem := range typed {
				if s, ok := elem.(string); ok && s == target {
					sliceChanged = true
					continue
				}
				kept = append(kept, elem)
			}
			if sliceChanged {
				doc[k] = kept
				changed = true
			}
		}
	}
	if !changed {
		return raw, false
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return raw, false
	}
	return out, true
}

// ForceDeleteAsset detaches id from active scenes, characters, shots, asset version links
// and chat selections, then removes the asset row atomically.
func (d *DB) ForceDeleteAsset(project, id string) (int, error) {
	// Sync cost entries before opening the write transaction (SQLite single-writer rule).
	_ = d.SyncCosts(project)
	tx, err := d.conn.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var owned string
	if err = tx.QueryRow(`SELECT id FROM assets WHERE id=? AND project_id=?`, id, project).Scan(&owned); err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	detached := 0

	// 1. Scenes (asset_ids_json + scene_json)
	type sceneRow struct {
		id       string
		assetIDs []byte
		meta     []byte
	}
	sRows, err := tx.Query(`SELECT id, asset_ids_json, scene_json FROM scenes WHERE project_id=?`, project)
	if err != nil {
		return 0, err
	}
	var scenes []sceneRow
	for sRows.Next() {
		var sr sceneRow
		var aids, sjson string
		if err = sRows.Scan(&sr.id, &aids, &sjson); err != nil {
			sRows.Close()
			return 0, err
		}
		sr.assetIDs, sr.meta = []byte(aids), []byte(sjson)
		scenes = append(scenes, sr)
	}
	sRows.Close()
	if err = sRows.Err(); err != nil {
		return 0, err
	}
	for _, sr := range scenes {
		nextIDs, changedIDs := stripStringID(models.IDList(sr.assetIDs), id)
		nextMeta, changedMeta := stripSceneMetadataID(sr.meta, id)
		if !changedIDs && !changedMeta {
			continue
		}
		aidsBytes := sr.assetIDs
		if changedIDs {
			aidsBytes, _ = json.Marshal(nextIDs)
		}
		if _, err = tx.Exec(`UPDATE scenes SET asset_ids_json=?, scene_json=?, updated_at=? WHERE id=? AND project_id=?`, string(aidsBytes), string(nextMeta), now, sr.id, project); err != nil {
			return 0, err
		}
		detached++
	}

	// 2. Characters (reference_asset_ids_json)
	cRows, err := tx.Query(`SELECT id, reference_asset_ids_json FROM characters WHERE project_id=?`, project)
	if err != nil {
		return 0, err
	}
	type charRow struct {
		id   string
		refs []byte
	}
	var chars []charRow
	for cRows.Next() {
		var cr charRow
		var raw string
		if err = cRows.Scan(&cr.id, &raw); err != nil {
			cRows.Close()
			return 0, err
		}
		cr.refs = []byte(raw)
		chars = append(chars, cr)
	}
	cRows.Close()
	if err = cRows.Err(); err != nil {
		return 0, err
	}
	for _, cr := range chars {
		nextRefs, changed := stripStringID(models.IDList(cr.refs), id)
		if !changed {
			continue
		}
		raw, _ := json.Marshal(nextRefs)
		if _, err = tx.Exec(`UPDATE characters SET reference_asset_ids_json=?, updated_at=? WHERE id=? AND project_id=?`, string(raw), now, cr.id, project); err != nil {
			return 0, err
		}
		detached++
	}

	// 3. Shots (asset_ids_json)
	shRows, err := tx.Query(`SELECT sh.id, sh.asset_ids_json FROM shots sh JOIN scenes sc ON sc.id=sh.scene_id WHERE sc.project_id=?`, project)
	if err != nil {
		return 0, err
	}
	type shotRow struct {
		id   string
		aids []byte
	}
	var shots []shotRow
	for shRows.Next() {
		var shr shotRow
		var raw string
		if err = shRows.Scan(&shr.id, &raw); err != nil {
			shRows.Close()
			return 0, err
		}
		shr.aids = []byte(raw)
		shots = append(shots, shr)
	}
	shRows.Close()
	if err = shRows.Err(); err != nil {
		return 0, err
	}
	for _, shr := range shots {
		nextIDs, changed := stripStringID(models.IDList(shr.aids), id)
		if !changed {
			continue
		}
		raw, _ := json.Marshal(nextIDs)
		if _, err = tx.Exec(`UPDATE shots SET asset_ids_json=?, updated_at=? WHERE id=?`, string(raw), now, shr.id); err != nil {
			return 0, err
		}
		detached++
	}

	// 4. Other asset version links (source_asset_id / variant_group_id)
	vRows, err := tx.Query(`SELECT id, metadata_json FROM assets WHERE project_id=? AND id!=?`, project, id)
	if err != nil {
		return 0, err
	}
	type verRow struct {
		id   string
		meta string
	}
	var vers []verRow
	for vRows.Next() {
		var vr verRow
		if err = vRows.Scan(&vr.id, &vr.meta); err != nil {
			vRows.Close()
			return 0, err
		}
		vers = append(vers, vr)
	}
	vRows.Close()
	if err = vRows.Err(); err != nil {
		return 0, err
	}
	for _, vr := range vers {
		var meta map[string]json.RawMessage
		if json.Unmarshal([]byte(vr.meta), &meta) != nil || meta == nil {
			continue
		}
		var src string
		if json.Unmarshal(meta["source_asset_id"], &src) == nil && src == id {
			delete(meta, "source_asset_id")
			raw, _ := json.Marshal(meta)
			if _, err = tx.Exec(`UPDATE assets SET metadata_json=?, updated_at=? WHERE id=? AND project_id=?`, string(raw), now, vr.id, project); err != nil {
				return 0, err
			}
			detached++
		}
	}

	// 5. Director context selections
	dcRows, err := tx.Query(`SELECT dc.session_id, dc.selection FROM director_contexts dc JOIN director_sessions ds ON ds.id=dc.session_id WHERE ds.project_id=?`, project)
	if err != nil {
		return 0, err
	}
	type dcRow struct {
		sessionID string
		selection string
	}
	var dcs []dcRow
	for dcRows.Next() {
		var r dcRow
		if err = dcRows.Scan(&r.sessionID, &r.selection); err != nil {
			dcRows.Close()
			return 0, err
		}
		dcs = append(dcs, r)
	}
	dcRows.Close()
	if err = dcRows.Err(); err != nil {
		return 0, err
	}
	for _, r := range dcs {
		nextSel, changed := stripDirectorSelectionID([]byte(r.selection), id)
		if !changed {
			continue
		}
		if _, err = tx.Exec(`UPDATE director_contexts SET selection=? WHERE session_id=?`, string(nextSel), r.sessionID); err != nil {
			return 0, err
		}
		detached++
	}

	if _, err = tx.Exec(`DELETE FROM assets WHERE id=? AND project_id=?`, id, project); err != nil {
		return 0, err
	}
	return detached, tx.Commit()
}

// SetSceneReference changes both the canonical conditioning list and the graph association atomically.
func (d *DB) SetSceneReference(project, sceneID, assetID string, attach bool, replace string, expected time.Time) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw, allRaw []byte
	var updated time.Time
	if err = tx.QueryRow(`SELECT scene_json,asset_ids_json,updated_at FROM scenes WHERE id=? AND project_id=?`, sceneID, project).Scan(&raw, &allRaw, &updated); err != nil {
		return err
	}
	if !updated.Equal(expected) {
		return fmt.Errorf("scene changed; refresh references before changing them")
	}
	if attach {
		var owned string
		if err = tx.QueryRow(`SELECT id FROM assets WHERE id=? AND project_id=? AND type IN ('prop','location','background')`, assetID, project).Scan(&owned); err != nil {
			return fmt.Errorf("asset is no longer available in this project")
		}
	}
	var metadata map[string]json.RawMessage
	if err = json.Unmarshal(raw, &metadata); err != nil {
		return err
	}
	if metadata == nil {
		metadata = map[string]json.RawMessage{}
	}
	refs, all := models.IDList(metadata["story_asset_ids"]), models.IDList(allRaw)
	update := func(ids []string) []string {
		result := []string{}
		seen := false
		for _, id := range ids {
			if id == assetID {
				if !attach || seen {
					continue
				}
				seen = true
			}
			result = append(result, id)
		}
		if attach && !seen {
			result = append(result, assetID)
		}
		return result
	}
	if replace != "" {
		found := false
		for _, id := range append(refs, all...) {
			if id == replace {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("the version being replaced is no longer selected")
		}
	}
	removed := assetID
	if attach {
		removed = replace
	}
	removeID := func(ids []string) []string {
		result := []string{}
		for _, id := range ids {
			if id != removed {
				result = append(result, id)
			}
		}
		return result
	}
	if replace != "" {
		refs = removeID(refs)
		all = removeID(all)
	}
	if removed != "" {
		var brief map[string]json.RawMessage
		if json.Unmarshal(metadata["generation_brief"], &brief) == nil && brief != nil {
			var oldRefs []string
			if json.Unmarshal(brief["reference_asset_ids"], &oldRefs) == nil {
				brief["reference_asset_ids"], _ = json.Marshal(removeID(oldRefs))
				metadata["generation_brief"], _ = json.Marshal(brief)
			}
		}
	}
	metadata["story_asset_ids"], _ = json.Marshal(update(refs))
	raw, _ = json.Marshal(metadata)
	allRaw, _ = json.Marshal(update(all))
	if _, err = tx.Exec(`UPDATE scenes SET scene_json=?,asset_ids_json=?,updated_at=? WHERE id=? AND project_id=?`, string(raw), string(allRaw), time.Now().UTC(), sceneID, project); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) UpdateAssetDetails(asset *models.Asset, expected time.Time) error {
	result, err := d.conn.Exec(`UPDATE assets SET name=?,type=?,description=?,metadata_json=?,updated_at=? WHERE id=? AND project_id=? AND updated_at=?`, asset.Name, asset.Type, asset.Description, string(asset.MetadataJSON), time.Now().UTC(), asset.ID, asset.ProjectID, expected)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows != 1 {
		return fmt.Errorf("asset changed; reload before saving")
	}
	return nil
}
