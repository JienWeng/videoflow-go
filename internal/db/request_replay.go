package db

import (
	"database/sql"
	"fmt"
	"strings"
)

type Replay struct {
	Status int
	Body   []byte
}

// A pending response is deliberately retained after a crash: its side effects are uncertain.
func (d *DB) BeginRequest(key, fingerprint string) (*Replay, error) {
	tx, err := d.conn.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var previous string
	var r Replay
	err = tx.QueryRow(`SELECT fingerprint,status,body FROM generation_requests g WHERE request_key=? OR (fingerprint=? AND (status=0 OR (status=202 AND (EXISTS(SELECT 1 FROM ops o WHERE o.id=json_extract(CAST(g.body AS TEXT),'$.op_id') AND (o.status IN ('running','reconciliation_required') OR (o.status='succeeded' AND EXISTS(SELECT 1 FROM json_each(o.result_json,'$.render_job_ids') ids JOIN render_jobs j ON j.id=ids.value WHERE j.status IN ('pending','running','reconciliation_required'))))) OR EXISTS(SELECT 1 FROM render_jobs WHERE id=json_extract(CAST(g.body AS TEXT),'$.job_id') AND status IN ('pending','running','reconciliation_required')))))) ORDER BY (request_key=?) DESC LIMIT 1`, key, fingerprint, key).Scan(&previous, &r.Status, &r.Body)
	if err == nil {
		if previous != fingerprint {
			return nil, fmt.Errorf("request key was used for different inputs")
		}
		return &r, tx.Commit()
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	if _, err = tx.Exec(`INSERT INTO generation_requests(request_key,fingerprint)VALUES(?,?)`, key, fingerprint); err != nil {
		return nil, err
	}
	return nil, tx.Commit()
}
func (d *DB) SetRequestMeta(key, method, path, projectID string) error {
	_, err := d.conn.Exec(`UPDATE generation_requests SET method=?,path=?,project_id=? WHERE request_key=?`, method, path, projectID, key)
	return err
}

func (d *DB) FinishRequest(key string, status int, body []byte) error {
	_, err := d.conn.Exec(`UPDATE generation_requests SET status=?,body=? WHERE request_key=?`, status, body, key)
	return err
}

func describeGenerationRequest(method, path string) string {
	switch {
	case path == "/chat":
		return "Chat message"
	case path == "/chat/review":
		return "Specialist review"
	case path == "/ideas/develop":
		return "Story idea expansion"
	case path == "/videos/generate" || strings.HasPrefix(path, "/videos/generate/"):
		return "Story generation"
	case path == "/director/composition-plan":
		return "AI video edit plan"
	case path == "/style/reference":
		return "Style analysis"
	case path == "/compositions/localize":
		return "Caption translation"
	case path == "/render/from-shot":
		return "Shot render"
	case strings.HasPrefix(path, "/render-jobs/") && strings.HasSuffix(path, "/resubmit"):
		return "Clip re-render"
	case strings.Contains(path, "/storyboard"):
		return "Scene image generation"
	case strings.Contains(path, "/render"):
		return "Scene video render"
	case strings.Contains(path, "/shots"):
		return "Shot planning"
	case strings.HasPrefix(path, "/characters/"):
		return "Character picture or bio generation"
	case strings.HasPrefix(path, "/scenes/"):
		return "Scene generation"
	case method != "" && path != "":
		return method + " " + path
	default:
		return "Interrupted generation request"
	}
}

func (d *DB) PendingRequests() ([]map[string]string, error) {
	rows, err := d.conn.Query(`SELECT g.request_key,g.created_at,COALESCE(g.method,''),COALESCE(g.path,''),COALESCE(g.project_id,''),COALESCE(p.name,'') FROM generation_requests g LEFT JOIN projects p ON p.id=g.project_id WHERE g.status=0 OR (g.status=202 AND EXISTS(SELECT 1 FROM ops WHERE id=json_extract(CAST(g.body AS TEXT),'$.op_id') AND status='reconciliation_required')) ORDER BY g.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []map[string]string{}
	for rows.Next() {
		var key, at, method, path, projectID, projectName string
		if err = rows.Scan(&key, &at, &method, &path, &projectID, &projectName); err != nil {
			return nil, err
		}
		item := map[string]string{"key": key, "created_at": at, "label": describeGenerationRequest(method, path)}
		if method != "" {
			item["method"] = method
		}
		if path != "" {
			item["path"] = path
		}
		if projectID != "" {
			item["project_id"] = projectID
		}
		if projectName != "" {
			item["project_name"] = projectName
		}
		result = append(result, item)
	}
	return result, rows.Err()
}
func (d *DB) AcknowledgeRequest(key, reason string) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var eligible int
	if err = tx.QueryRow(`SELECT count(*) FROM generation_requests g WHERE request_key=? AND (status=0 OR (status=202 AND EXISTS(SELECT 1 FROM ops WHERE id=json_extract(CAST(g.body AS TEXT),'$.op_id') AND status='reconciliation_required')))`, key).Scan(&eligible); err != nil {
		return err
	}
	if eligible != 1 {
		return fmt.Errorf("request is not awaiting recovery")
	}
	if _, err = tx.Exec(`UPDATE ops SET status='failed' WHERE status='reconciliation_required' AND id=(SELECT json_extract(CAST(body AS TEXT),'$.op_id') FROM generation_requests WHERE request_key=?)`, key); err != nil {
		return err
	}
	result, err := tx.Exec(`UPDATE generation_requests SET status=409,body='{"detail":"Interrupted request reviewed. Starting again is a new generation and may incur another charge."}' WHERE request_key=? AND (status=0 OR status=202)`, key)
	if err != nil {
		return err
	}
	n, _ := result.RowsAffected()
	if n != 1 {
		return fmt.Errorf("request is not awaiting recovery")
	}
	if _, err = tx.Exec(`INSERT INTO generation_recovery_audit(request_key,reason)VALUES(?,?)`, key, reason); err != nil {
		return err
	}
	return tx.Commit()
}
