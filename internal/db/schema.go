package db

// baseSchema lists the tables and indexes ensured at startup. Versioned schema
// changes after initial creation live in migrations.go.
var baseSchema = []string{projectTables, storyTables, renderTables, workspaceTables, workflowTables}

// projectTables holds the project that owns everything else.
const projectTables = `
	CREATE TABLE IF NOT EXISTS projects (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		description TEXT DEFAULT '',
		is_active BOOLEAN DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	`

// storyTables hold characters, assets and the script broken into scenes and shots.
const storyTables = `
	CREATE TABLE IF NOT EXISTS characters (
		id TEXT PRIMARY KEY,
		project_id TEXT,
		name TEXT NOT NULL,
		description TEXT DEFAULT '',
		appearance TEXT DEFAULT '',
		personality TEXT DEFAULT '',
		visual_rules_json TEXT DEFAULT '[]',
		voice_rules_json TEXT DEFAULT '[]',
		sample_dialogue TEXT DEFAULT '',
		reference_asset_ids_json TEXT DEFAULT '[]',
		authorized_talent INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
	);

	CREATE TABLE IF NOT EXISTS assets (
		id TEXT PRIMARY KEY,
		project_id TEXT,
		type TEXT NOT NULL,
		name TEXT NOT NULL,
		file_path TEXT NOT NULL,
		tags_json TEXT DEFAULT '[]',
		description TEXT DEFAULT '',
		character_id TEXT,
		metadata_json TEXT DEFAULT '{}',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
	);

	CREATE TABLE IF NOT EXISTS scripts (
		id TEXT PRIMARY KEY,
		project_id TEXT,
		idea TEXT DEFAULT '',
		title TEXT DEFAULT '',
		summary TEXT DEFAULT '',
		draft_json TEXT DEFAULT '{}',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
	);

	CREATE TABLE IF NOT EXISTS scenes (
		id TEXT PRIMARY KEY,
		project_id TEXT,
		script_id TEXT,
		scene_order INTEGER DEFAULT 0,
		title TEXT DEFAULT '',
		summary TEXT DEFAULT '',
		duration INTEGER DEFAULT 5,
		aspect_ratio TEXT DEFAULT '16:9',
		character_ids_json TEXT DEFAULT '[]',
		asset_ids_json TEXT DEFAULT '[]',
		scene_json TEXT DEFAULT '{}',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
	);

	CREATE TABLE IF NOT EXISTS shots (
		id TEXT PRIMARY KEY,
		scene_id TEXT NOT NULL,
		shot_order INTEGER DEFAULT 0,
		duration INTEGER DEFAULT 5,
		prompt TEXT DEFAULT '',
		camera TEXT,
		movement TEXT,
		asset_ids_json TEXT DEFAULT '[]',
		shot_json TEXT DEFAULT '{}',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY(scene_id) REFERENCES scenes(id) ON DELETE CASCADE
	);
	`

// renderTables hold video jobs, retries, cleared-attempt markers, and rendered clips.
const renderTables = `
	CREATE TABLE IF NOT EXISTS render_jobs (
		id TEXT PRIMARY KEY,
		project_id TEXT,
		scene_id TEXT,
		shot_id TEXT,
		provider TEXT NOT NULL,
		model TEXT NOT NULL,
		provider_endpoint TEXT NOT NULL DEFAULT '',
		provider_job_id TEXT,
		status TEXT NOT NULL DEFAULT 'pending',
		stage TEXT,
		progress TEXT,
		request_json TEXT DEFAULT '{}',
		response_json TEXT DEFAULT '{}',
		error TEXT,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
	);

	CREATE TABLE IF NOT EXISTS render_outputs (
		id TEXT PRIMARY KEY,
		render_job_id TEXT NOT NULL,
		video_path TEXT NOT NULL,
		thumbnail_path TEXT,
		captioned_path TEXT,
		captions_json TEXT DEFAULT '[]',
		score REAL,
		qa_json TEXT DEFAULT '{}',
		selected BOOLEAN DEFAULT 0,
		notes TEXT DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY(render_job_id) REFERENCES render_jobs(id) ON DELETE CASCADE
	);

	CREATE TABLE IF NOT EXISTS cleared_renders (
		job_id TEXT PRIMARY KEY
	);

	CREATE TABLE IF NOT EXISTS render_retries (
		original_job_id TEXT PRIMARY KEY,
		child_job_id TEXT NOT NULL
	);
	`

// workspaceTables hold style, background operations, settings, connections and revision history.
const workspaceTables = `
	CREATE TABLE IF NOT EXISTS style_guides (
		id TEXT PRIMARY KEY,
		project_id TEXT,
		name TEXT DEFAULT 'Default',
		style_prompt TEXT DEFAULT '',
		palette TEXT DEFAULT '',
		lighting TEXT DEFAULT '',
		audience TEXT DEFAULT '',
		tone TEXT DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
	);

	CREATE TABLE IF NOT EXISTS ops (
		id TEXT PRIMARY KEY,
		kind TEXT NOT NULL,
		status TEXT DEFAULT 'running',
		scene_id TEXT,
		output_id TEXT,
		project_id TEXT,
		error TEXT,
		result_json TEXT DEFAULT '{}',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS app_settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS provider_secrets (
		provider TEXT PRIMARY KEY,
		api_key TEXT DEFAULT '',
		base_url TEXT,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS connections (
		name TEXT PRIMARY KEY,
		label TEXT NOT NULL,
		preset TEXT NOT NULL,
		protocol TEXT NOT NULL,
		base_url TEXT,
		model TEXT DEFAULT '',
		mode TEXT DEFAULT 'auto',
		vision BOOLEAN DEFAULT 1,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS revisions (
		id TEXT PRIMARY KEY,
		entity_type TEXT NOT NULL,
		entity_id TEXT NOT NULL,
		snapshot_json TEXT NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	`

// workflowTables hold director sessions, voice profiles/samples, cost ledger, and replay guards.
const workflowTables = `
	CREATE TABLE IF NOT EXISTS director_sessions (
		id TEXT PRIMARY KEY,
		project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		engine TEXT NOT NULL,
		native_id TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'ready',
		selected INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		model TEXT NOT NULL DEFAULT '',
		effort TEXT NOT NULL DEFAULT ''
	);
	CREATE UNIQUE INDEX IF NOT EXISTS director_selected ON director_sessions(project_id) WHERE selected=1;

	CREATE TABLE IF NOT EXISTS director_turns (
		id TEXT PRIMARY KEY,
		session_id TEXT NOT NULL REFERENCES director_sessions(id) ON DELETE CASCADE,
		request_id TEXT NOT NULL,
		kind TEXT NOT NULL,
		status TEXT NOT NULL,
		request_json TEXT NOT NULL,
		result_json TEXT NOT NULL DEFAULT 'null',
		error TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		UNIQUE(session_id, request_id)
	);

	CREATE TABLE IF NOT EXISTS director_contexts (
		session_id TEXT PRIMARY KEY REFERENCES director_sessions(id) ON DELETE CASCADE,
		selection TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS director_proposals (
		id TEXT PRIMARY KEY,
		session_id TEXT NOT NULL REFERENCES director_sessions(id) ON DELETE CASCADE,
		project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		revision TEXT NOT NULL,
		selection TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS voice_documents (
		project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		kind TEXT NOT NULL,
		id TEXT NOT NULL,
		revision INTEGER NOT NULL,
		data TEXT NOT NULL,
		PRIMARY KEY(project_id, kind, id)
	);

	CREATE TABLE IF NOT EXISTS cost_entries (
		ref TEXT PRIMARY KEY,
		project_id TEXT NOT NULL,
		script_id TEXT NOT NULL DEFAULT '',
		scene_id TEXT NOT NULL DEFAULT '',
		category TEXT NOT NULL,
		provider TEXT NOT NULL,
		model TEXT NOT NULL DEFAULT '',
		label TEXT NOT NULL DEFAULT '',
		quantity REAL NOT NULL DEFAULT 0,
		unit TEXT NOT NULL DEFAULT '',
		amount REAL NOT NULL DEFAULT 0,
		basis TEXT NOT NULL,
		created_at TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS cost_entries_project ON cost_entries(project_id, created_at);

	CREATE TABLE IF NOT EXISTS generation_requests (
		request_key TEXT PRIMARY KEY,
		fingerprint TEXT NOT NULL,
		status INTEGER NOT NULL DEFAULT 0,
		body BLOB NOT NULL DEFAULT '',
		method TEXT NOT NULL DEFAULT '',
		path TEXT NOT NULL DEFAULT '',
		project_id TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS generation_request_fingerprint ON generation_requests(fingerprint);

	CREATE TABLE IF NOT EXISTS generation_recovery_audit (
		request_key TEXT NOT NULL,
		reason TEXT NOT NULL,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	CREATE INDEX IF NOT EXISTS idx_scenes_project ON scenes(project_id, scene_order);
	CREATE INDEX IF NOT EXISTS idx_shots_scene ON shots(scene_id, shot_order);
	CREATE INDEX IF NOT EXISTS idx_assets_project ON assets(project_id, created_at);
	CREATE INDEX IF NOT EXISTS idx_render_jobs_project ON render_jobs(project_id, created_at);
	CREATE INDEX IF NOT EXISTS idx_render_outputs_job ON render_outputs(render_job_id, created_at);
	CREATE INDEX IF NOT EXISTS idx_ops_project ON ops(project_id, status, created_at);
	CREATE INDEX IF NOT EXISTS idx_revisions_entity ON revisions(entity_type, entity_id, created_at);
	CREATE INDEX IF NOT EXISTS idx_director_turns_session ON director_turns(session_id, created_at);
	`
