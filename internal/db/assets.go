package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"videoflow-go/internal/models"

	"github.com/google/uuid"
)

const characterColumns = `id, project_id, name, description, appearance, personality, visual_rules_json, voice_rules_json, sample_dialogue, reference_asset_ids_json, authorized_talent, created_at, updated_at`

func scanCharacter(row rowScanner) (models.Character, error) {
	var c models.Character
	var vr, vor, ra string
	if err := row.Scan(
		&c.ID, &c.ProjectID, &c.Name, &c.Description, &c.Appearance, &c.Personality,
		&vr, &vor, &c.SampleDialogue, &ra, &c.AuthorizedTalent, &c.CreatedAt, &c.UpdatedAt,
	); err != nil {
		return c, err
	}
	c.VisualRulesJSON = []byte(vr)
	c.VoiceRulesJSON = []byte(vor)
	c.ReferenceAssetIDsJSON = []byte(ra)
	return c, nil
}

func (d *DB) ListCharacters(projectID string) ([]models.Character, error) {
	rows, err := d.reader().Query(`SELECT `+characterColumns+` FROM characters WHERE project_id = ? ORDER BY created_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var chars []models.Character
	for rows.Next() {
		c, err := scanCharacter(rows)
		if err != nil {
			return nil, err
		}
		chars = append(chars, c)
	}
	return chars, rows.Err()
}

func (d *DB) GetCharacter(id string) (*models.Character, error) {
	c, err := scanCharacter(d.reader().QueryRow(`SELECT `+characterColumns+` FROM characters WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (d *DB) CreateCharacter(c *models.Character) error { return insertCharacter(d.conn, c) }

func insertCharacter(conn sqlExecutor, c *models.Character) error {
	if c.ID == "" {
		c.ID = "char_" + uuid.New().String()[:8]
	}
	now := time.Now().UTC()
	c.CreatedAt = now
	c.UpdatedAt = now
	_, err := conn.Exec(`
		INSERT INTO characters (id, project_id, name, description, appearance, personality, visual_rules_json, voice_rules_json, sample_dialogue, reference_asset_ids_json, authorized_talent, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, c.ID, c.ProjectID, c.Name, c.Description, c.Appearance, c.Personality, jsonOr(c.VisualRulesJSON, "[]"), jsonOr(c.VoiceRulesJSON, "[]"), c.SampleDialogue, jsonOr(c.ReferenceAssetIDsJSON, "[]"), c.AuthorizedTalent, now, now)
	return err
}

func (d *DB) UpdateCharacter(c *models.Character) error {
	expected := c.UpdatedAt
	now := time.Now().UTC()
	c.UpdatedAt = now
	result, err := d.conn.Exec(`
		UPDATE characters
		SET name = ?, description = ?, appearance = ?, personality = ?, visual_rules_json = ?, voice_rules_json = ?, sample_dialogue = ?, reference_asset_ids_json = ?, authorized_talent = ?, updated_at = ?
		WHERE id = ? AND updated_at = ?
	`, c.Name, c.Description, c.Appearance, c.Personality, jsonOr(c.VisualRulesJSON, "[]"), jsonOr(c.VoiceRulesJSON, "[]"), c.SampleDialogue, jsonOr(c.ReferenceAssetIDsJSON, "[]"), c.AuthorizedTalent, now, c.ID, expected)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return fmt.Errorf("record changed during this operation; reload before retrying")
	}
	return nil
}

func (d *DB) DeleteCharacter(id string) error {
	return d.withTx(func(tx *sql.Tx) error {
		var projectID sql.NullString
		if err := tx.QueryRow("SELECT project_id FROM characters WHERE id = ?", id).Scan(&projectID); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM characters WHERE id = ?", id); err != nil {
			return err
		}
		now := time.Now().UTC()
		if projectID.Valid && projectID.String != "" {
			rows, err := tx.Query("SELECT id, character_ids_json, scene_json FROM scenes WHERE project_id = ?", projectID.String)
			if err != nil {
				return err
			}
			type sceneCast struct {
				id        string
				nextCast  string
				nextScene string
				castChg   bool
				sceneChg  bool
			}
			var updates []sceneCast
			for rows.Next() {
				var scID, rawCast, rawScene string
				if err := rows.Scan(&scID, &rawCast, &rawScene); err != nil {
					rows.Close()
					return err
				}
				ids := models.IDList([]byte(rawCast))
				filtered := make([]string, 0, len(ids))
				castRemoved := false
				for _, cid := range ids {
					if cid == id {
						castRemoved = true
						continue
					}
					filtered = append(filtered, cid)
				}
				nextScene, sceneChanged := scrubCharacterFromSceneJSON(rawScene, id)
				if castRemoved || sceneChanged {
					b, _ := json.Marshal(filtered)
					updates = append(updates, sceneCast{
						id:        scID,
						nextCast:  string(b),
						nextScene: nextScene,
						castChg:   castRemoved,
						sceneChg:  sceneChanged,
					})
				}
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()
			for _, u := range updates {
				if u.castChg && u.sceneChg {
					if _, err := tx.Exec("UPDATE scenes SET character_ids_json = ?, scene_json = ?, updated_at = ? WHERE id = ?", u.nextCast, u.nextScene, now, u.id); err != nil {
						return err
					}
				} else if u.castChg {
					if _, err := tx.Exec("UPDATE scenes SET character_ids_json = ?, updated_at = ? WHERE id = ?", u.nextCast, now, u.id); err != nil {
						return err
					}
				} else if u.sceneChg {
					if _, err := tx.Exec("UPDATE scenes SET scene_json = ?, updated_at = ? WHERE id = ?", u.nextScene, now, u.id); err != nil {
						return err
					}
				}
			}
			_, _ = tx.Exec("DELETE FROM voice_documents WHERE project_id = ? AND kind = 'profile' AND id = ?", projectID.String, id)
			_, _ = tx.Exec("DELETE FROM assets WHERE project_id = ? AND id = ?", projectID.String, "voice_sample_"+id)
			_, _ = tx.Exec(
				"DELETE FROM project_decisions WHERE project_id = ? AND key IN (?, ?, ?)",
				projectID.String, "voice:"+id, "voice_sample:"+id, "voice_track_voice:"+id,
			)
		}
		if _, err := tx.Exec("UPDATE assets SET character_id = NULL, updated_at = ? WHERE character_id = ?", now, id); err != nil {
			return err
		}
		return nil
	})
}

func scrubCharacterFromSceneJSON(rawScene, charID string) (string, bool) {
	if rawScene == "" || rawScene == "{}" {
		return rawScene, false
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(rawScene), &doc); err != nil || doc == nil {
		return rawScene, false
	}
	changed := false
	if rawLines, ok := doc["spoken_lines"].([]any); ok {
		for _, item := range rawLines {
			line, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if cid, _ := line["character_id"].(string); cid == charID {
				line["character_id"] = ""
				line["visible"] = false
				changed = true
			}
		}
	}
	if brief, ok := doc["generation_brief"].(map[string]any); ok {
		if rawCids, ok := brief["character_ids"].([]any); ok {
			nextCids := make([]any, 0, len(rawCids))
			briefChanged := false
			for _, v := range rawCids {
				if s, _ := v.(string); s == charID {
					briefChanged = true
					continue
				}
				nextCids = append(nextCids, v)
			}
			if briefChanged {
				brief["character_ids"] = nextCids
				changed = true
			}
		}
	}
	if !changed {
		return rawScene, false
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return rawScene, false
	}
	return string(b), true
}

// --- Assets ---

const assetColumns = `id, project_id, type, name, file_path, tags_json, description, character_id, metadata_json, created_at, updated_at`

func scanAsset(row rowScanner) (models.Asset, error) {
	var a models.Asset
	var tags, meta string
	if err := row.Scan(
		&a.ID, &a.ProjectID, &a.Type, &a.Name, &a.FilePath, &tags, &a.Description,
		&a.CharacterID, &meta, &a.CreatedAt, &a.UpdatedAt,
	); err != nil {
		return a, err
	}
	a.TagsJSON = []byte(tags)
	a.MetadataJSON = []byte(meta)
	return a, nil
}

func (d *DB) ListAssets(projectID string) ([]models.Asset, error) {
	rows, err := d.reader().Query(`SELECT `+assetColumns+` FROM assets WHERE project_id = ? ORDER BY created_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var assets []models.Asset
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, err
		}
		assets = append(assets, a)
	}
	return assets, rows.Err()
}

func (d *DB) GetAsset(id string) (*models.Asset, error) {
	a, err := scanAsset(d.reader().QueryRow(`SELECT `+assetColumns+` FROM assets WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (d *DB) CreateAsset(a *models.Asset) error { return insertAsset(d.conn, a) }

// CreateUploadedAsset commits the asset and its character reference together.
func (d *DB) CreateUploadedAsset(a *models.Asset) error {
	if a.CharacterID == nil {
		return d.CreateAsset(a)
	}
	return d.withTx(func(tx *sql.Tx) error {
		var projectID string
		if err := tx.QueryRow(`SELECT project_id FROM characters WHERE id=?`, *a.CharacterID).Scan(&projectID); err != nil {
			return err
		}
		if a.ProjectID == nil || projectID != *a.ProjectID {
			return fmt.Errorf("character is not in the active project")
		}
		if err := insertAsset(tx, a); err != nil {
			return err
		}
		extension := strings.ToLower(filepath.Ext(a.FilePath))
		if extension == ".png" || extension == ".jpg" || extension == ".jpeg" || extension == ".webp" || extension == ".gif" || extension == ".svg" {
			if _, err := tx.Exec(`UPDATE characters SET reference_asset_ids_json=json_insert(reference_asset_ids_json,'$[#]',?),updated_at=? WHERE id=?`, a.ID, time.Now().UTC(), *a.CharacterID); err != nil {
				return err
			}
		}
		return nil
	})
}

func insertAsset(conn sqlExecutor, a *models.Asset) error {
	if a.ID == "" {
		a.ID = "asset_" + uuid.New().String()[:8]
	}
	now := time.Now().UTC()
	a.CreatedAt = now
	a.UpdatedAt = now
	_, err := conn.Exec(`
		INSERT INTO assets (id, project_id, type, name, file_path, tags_json, description, character_id, metadata_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, a.ID, a.ProjectID, a.Type, a.Name, a.FilePath, jsonOr(a.TagsJSON, "[]"), a.Description, a.CharacterID, jsonOr(a.MetadataJSON, "{}"), now, now)
	return err
}

func (d *DB) UpdateAsset(a *models.Asset) error {
	now := time.Now().UTC()
	a.UpdatedAt = now
	_, err := d.conn.Exec(`
		UPDATE assets
		SET type = ?, name = ?, tags_json = ?, description = ?, character_id = ?, metadata_json = ?, updated_at = ?
		WHERE id = ?
	`, a.Type, a.Name, jsonOr(a.TagsJSON, "[]"), a.Description, a.CharacterID, jsonOr(a.MetadataJSON, "{}"), now, a.ID)
	return err
}

func (d *DB) UpdateAssetFile(id, filePath string, metadata json.RawMessage) error {
	now := time.Now().UTC()
	_, err := d.conn.Exec(`
		UPDATE assets
		SET file_path = ?, metadata_json = ?, updated_at = ?
		WHERE id = ?
	`, filePath, jsonOr(metadata, "{}"), now, id)
	return err
}

func (d *DB) DeleteAsset(id string) error {
	d.syncCostsFor("assets", id)
	_, err := d.conn.Exec("DELETE FROM assets WHERE id = ?", id)
	return err
}

func (d *DB) CountAssetsByFilePath(filePath string) (int, error) {
	if filePath == "" {
		return 0, nil
	}
	var n int
	err := d.reader().QueryRow("SELECT COUNT(*) FROM assets WHERE file_path = ?", filePath).Scan(&n)
	return n, err
}
