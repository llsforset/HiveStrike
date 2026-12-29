package board

import "database/sql"

func migrateExtensionTables(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS app_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS data_mask_hits (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			kind TEXT NOT NULL,
			category TEXT NOT NULL,
			by_finder TEXT NOT NULL,
			action TEXT NOT NULL,
			head TEXT NOT NULL,
			placeholder TEXT NOT NULL,
			value TEXT NOT NULL,
			session_id TEXT NOT NULL DEFAULT '',
			length INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_data_mask_hits_created ON data_mask_hits(created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_data_mask_hits_kind ON data_mask_hits(kind, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_data_mask_hits_session ON data_mask_hits(session_id, created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS remote_servers (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			host TEXT NOT NULL,
			port INTEGER NOT NULL DEFAULT 22,
			username TEXT NOT NULL DEFAULT 'root',
			auth_type TEXT NOT NULL DEFAULT 'password',
			secret_enc TEXT NOT NULL DEFAULT '',
			passphrase_enc TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS egress_profiles (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			active INTEGER NOT NULL DEFAULT 0,
			config_json TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS egress_command_lists (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			commands_json TEXT NOT NULL,
			is_default INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS manual_tasks (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			kind TEXT NOT NULL DEFAULT 'pentest',
			write_policy TEXT NOT NULL DEFAULT '',
			addresses_json TEXT NOT NULL DEFAULT '[]',
			workspace_dir TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '',
			goals_json TEXT NOT NULL DEFAULT '[]',
			rules_json TEXT NOT NULL DEFAULT '[]',
			forbidden_json TEXT NOT NULL DEFAULT '[]',
			credentials_json TEXT NOT NULL DEFAULT '[]',
			deliverables_json TEXT NOT NULL DEFAULT '[]',
			status TEXT NOT NULL DEFAULT 'active',
			session_id TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS user_chat_sessions (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			task_id TEXT NOT NULL DEFAULT '',
			draft_json TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'draft',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS user_chat_messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			role TEXT NOT NULL,
			body TEXT NOT NULL,
			meta_json TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			FOREIGN KEY (session_id) REFERENCES user_chat_sessions(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_user_chat_messages_sess ON user_chat_messages(session_id, id ASC)`,
		`CREATE TABLE IF NOT EXISTS task_deliverables (
			id TEXT PRIMARY KEY,
			challenge_id TEXT NOT NULL,
			version INTEGER NOT NULL,
			logical_name TEXT NOT NULL,
			rel_path TEXT NOT NULL,
			sha256 TEXT NOT NULL DEFAULT '',
			size_bytes INTEGER NOT NULL DEFAULT 0,
			change_summary TEXT NOT NULL DEFAULT '',
			created_by_operator TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'checking',
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_task_deliverables_chal_ver ON task_deliverables(challenge_id, version DESC)`,
		`CREATE TABLE IF NOT EXISTS task_acceptance_checks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			challenge_id TEXT NOT NULL,
			deliverable_version INTEGER NOT NULL,
			deliverable_sha256 TEXT NOT NULL DEFAULT '',
			check_key TEXT NOT NULL,
			label TEXT NOT NULL,
			kind TEXT NOT NULL DEFAULT 'auto',
			required INTEGER NOT NULL DEFAULT 1,
			status TEXT NOT NULL DEFAULT 'pending_human',
			detail TEXT NOT NULL DEFAULT '',
			checker TEXT NOT NULL DEFAULT '',
			checked_at INTEGER NOT NULL,
			UNIQUE(challenge_id, deliverable_version, check_key)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_task_checks_chal_ver ON task_acceptance_checks(challenge_id, deliverable_version DESC)`,
		`CREATE TABLE IF NOT EXISTS task_checklists (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			challenge_id TEXT NOT NULL,
			item_key TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			owner_operator TEXT NOT NULL DEFAULT '',
			evidence_artifact_id TEXT NOT NULL DEFAULT '',
			finding_fact_id TEXT NOT NULL DEFAULT '',
			notes TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			UNIQUE(challenge_id, item_key)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_task_checklists_chal_status ON task_checklists(challenge_id, status, id ASC)`,
		`CREATE TABLE IF NOT EXISTS task_runtime_state (
			challenge_id TEXT PRIMARY KEY,
			phase TEXT NOT NULL DEFAULT '',
			round_num INTEGER NOT NULL DEFAULT 1,
			updated_at INTEGER NOT NULL
		)`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}
