package store

var migrations = []string{
	// Migration 1: v1 initial schema
	`
CREATE TABLE templates (
	id                TEXT PRIMARY KEY,
	slug              TEXT NOT NULL UNIQUE,
	name              TEXT NOT NULL,
	description       TEXT NOT NULL DEFAULT '',
	match_all         INTEGER NOT NULL DEFAULT 0,
	project_scoped    INTEGER NOT NULL DEFAULT 0,
	include_tags_json TEXT NOT NULL DEFAULT '[]',
	exclude_tags_json TEXT NOT NULL DEFAULT '[]',
	is_builtin        INTEGER NOT NULL DEFAULT 0,
	created_at        INTEGER NOT NULL,
	updated_at        INTEGER NOT NULL
);

CREATE TABLE environments (
	id                   TEXT PRIMARY KEY,
	name                 TEXT NOT NULL UNIQUE COLLATE NOCASE,
	description          TEXT NOT NULL DEFAULT '',
	template_id          TEXT NOT NULL REFERENCES templates(id),
	permission           TEXT NOT NULL DEFAULT 'read_write',
	scoped_projects_json TEXT NOT NULL DEFAULT '[]',
	include_assets_json  TEXT NOT NULL DEFAULT '[]',
	exclude_assets_json  TEXT NOT NULL DEFAULT '[]',
	token_hash           TEXT NOT NULL UNIQUE,
	token_prefix         TEXT NOT NULL,
	expires_at           INTEGER,
	revoked_at           INTEGER,
	last_used_at         INTEGER,
	created_at           INTEGER NOT NULL,
	updated_at           INTEGER NOT NULL
);

CREATE INDEX idx_environments_template ON environments(template_id);

CREATE TABLE assets (
	id                INTEGER PRIMARY KEY AUTOINCREMENT,
	kind              TEXT NOT NULL,
	slug              TEXT NOT NULL,
	title             TEXT NOT NULL,
	summary           TEXT NOT NULL DEFAULT '',
	tags_json         TEXT NOT NULL DEFAULT '[]',
	spec_json         TEXT NOT NULL DEFAULT '{}',
	files_json        TEXT NOT NULL DEFAULT '[]',
	revision          INTEGER NOT NULL DEFAULT 1,
	deleted_at        INTEGER,
	created_at        INTEGER NOT NULL,
	updated_at        INTEGER NOT NULL,
	updated_by_env_id TEXT NOT NULL DEFAULT '',
	updated_by_actor  TEXT NOT NULL DEFAULT '',
	UNIQUE(kind, slug)
);

CREATE INDEX idx_assets_kind_deleted ON assets(kind, deleted_at);
CREATE INDEX idx_assets_updated_at ON assets(updated_at DESC);

CREATE TABLE asset_tags (
	asset_id INTEGER NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	tag      TEXT NOT NULL,
	PRIMARY KEY (asset_id, tag)
);

CREATE INDEX idx_asset_tags_tag ON asset_tags(tag, asset_id);

CREATE TABLE asset_revisions (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	asset_id    INTEGER NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	revision    INTEGER NOT NULL,
	title       TEXT NOT NULL,
	summary     TEXT NOT NULL DEFAULT '',
	tags_json   TEXT NOT NULL DEFAULT '[]',
	spec_json   TEXT NOT NULL DEFAULT '{}',
	files_json  TEXT NOT NULL DEFAULT '[]',
	deleted     INTEGER NOT NULL DEFAULT 0,
	change_note TEXT NOT NULL DEFAULT '',
	actor       TEXT NOT NULL DEFAULT '',
	env_id      TEXT NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL,
	UNIQUE(asset_id, revision)
);

CREATE TABLE blobs (
	sha256     TEXT PRIMARY KEY,
	size       INTEGER NOT NULL,
	created_at INTEGER NOT NULL
);

CREATE TABLE admin_sessions (
	token_hash   TEXT PRIMARY KEY,
	created_at   INTEGER NOT NULL,
	expires_at   INTEGER NOT NULL,
	last_seen_at INTEGER NOT NULL
);

CREATE TABLE audit_logs (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	ts         INTEGER NOT NULL,
	actor_type TEXT NOT NULL,
	env_id     TEXT NOT NULL DEFAULT '',
	env_name   TEXT NOT NULL DEFAULT '',
	action     TEXT NOT NULL,
	asset_kind TEXT NOT NULL DEFAULT '',
	asset_slug TEXT NOT NULL DEFAULT '',
	revision   INTEGER NOT NULL DEFAULT 0,
	status     INTEGER NOT NULL DEFAULT 200,
	remote_ip  TEXT NOT NULL DEFAULT '',
	detail     TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_audit_logs_ts ON audit_logs(ts DESC, id DESC);
CREATE INDEX idx_audit_logs_env_kind ON audit_logs(env_id, asset_kind, ts DESC);
`,
	// Migration 2: 资产地图中手动拖动过的节点位置（纯界面状态，不属于资产内容）
	`
CREATE TABLE map_positions (
	node       TEXT PRIMARY KEY,
	x          REAL NOT NULL,
	y          REAL NOT NULL,
	updated_at INTEGER NOT NULL
);
`,
}

type builtinTemplateSeed struct {
	ID            string
	Slug          string
	Name          string
	Description   string
	MatchAll      bool
	ProjectScoped bool
	IncludeTags   []string
	ExcludeTags   []string
}

var builtinTemplates = []builtinTemplateSeed{
	{
		ID:          "tmpl_personal_full",
		Slug:        "personal-full",
		Name:        "个人全量",
		Description: "包含个人与公司的全部资产（含敏感凭据与未打标签资产），仅用于完全信任的主力环境。",
		MatchAll:    true,
		IncludeTags: []string{},
		ExcludeTags: []string{},
	},
	{
		ID:          "tmpl_personal_dev",
		Slug:        "personal-dev",
		Name:        "个人开发",
		Description: "包含全部个人资产（含敏感凭据）与通用 Skill，不含公司资产，用于自己信任的环境。",
		IncludeTags: []string{"personal", "common"},
		ExcludeTags: []string{"company"},
	},
	{
		ID:          "tmpl_company_dev",
		Slug:        "company-dev",
		Name:        "公司开发",
		Description: "包含全部公司资产（含敏感凭据），加上通用 Skill 与个人信息，不含个人资产，用于自己信任的环境。",
		IncludeTags: []string{"company", "common"},
		ExcludeTags: []string{"personal"},
	},
	{
		ID:            "tmpl_single_project",
		Slug:          "single-project",
		Name:          "单项目",
		Description:   "仅开放环境所选目标项目及其关联主机、部署包、项目凭据与通用资产，默认不含敏感凭据。",
		ProjectScoped: true,
		IncludeTags:   []string{"common"},
		ExcludeTags:   []string{"sensitive"},
	},
}
