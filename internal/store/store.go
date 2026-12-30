package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"assetroom/internal/sqlitedb"
	"gopkg.in/yaml.v3"
)

// Store 封装 SQLite 数据库与内容寻址 Blob 存储，提供统一鉴权与版本化资产操作。
type Store struct {
	db              *sql.DB
	readDB          *sql.DB
	blobs           *BlobStore
	dbPath          string
	dataDir         string
	maxFileBytes    int64
	maxArchiveBytes int64
	now             func() time.Time
}

// Options 配置 Store 初始化参数。
type Options struct {
	DataDir         string
	DBPath          string
	MaxFileBytes    int64
	MaxArchiveBytes int64
	Now             func() time.Time
}

func Open(opts Options) (*Store, error) {
	if strings.TrimSpace(opts.DataDir) == "" {
		return nil, errors.New("store: DataDir 不能为空")
	}
	absDataDir, err := filepath.Abs(opts.DataDir)
	if err != nil {
		return nil, err
	}
	dbPath := strings.TrimSpace(opts.DBPath)
	if dbPath == "" {
		dbPath = filepath.Join(absDataDir, "assetroom.db")
	} else if !filepath.IsAbs(dbPath) {
		dbPath = filepath.Join(absDataDir, dbPath)
	}
	maxFile := opts.MaxFileBytes
	if maxFile <= 0 {
		maxFile = 20 << 20
	}
	maxArchive := opts.MaxArchiveBytes
	if maxArchive < maxFile {
		maxArchive = 50 << 20
		if maxArchive < maxFile {
			maxArchive = maxFile
		}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	blobs, err := NewBlobStore(absDataDir)
	if err != nil {
		return nil, err
	}
	db, err := sqlitedb.Open(dbPath)
	if err != nil {
		return nil, err
	}
	if err := sqlitedb.Migrate(db, migrations); err != nil {
		_ = db.Close()
		return nil, err
	}
	readDB, err := sqlitedb.OpenReadPool(dbPath)
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	st := &Store{
		db:              db,
		readDB:          readDB,
		blobs:           blobs,
		dbPath:          dbPath,
		dataDir:         absDataDir,
		maxFileBytes:    maxFile,
		maxArchiveBytes: maxArchive,
		now:             nowFn,
	}
	if err := st.seedBuiltinTemplates(context.Background()); err != nil {
		_ = st.Close()
		return nil, err
	}
	return st, nil
}

func (s *Store) Close() error {
	var firstErr error
	if s.readDB != nil {
		if err := s.readDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.db != nil {
		if err := s.db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Store) DBPath() string         { return s.dbPath }
func (s *Store) DataDir() string        { return s.dataDir }
func (s *Store) Blobs() *BlobStore      { return s.blobs }
func (s *Store) MaxFileBytes() int64    { return s.maxFileBytes }
func (s *Store) MaxArchiveBytes() int64 { return s.maxArchiveBytes }
func (s *Store) NowMillis() int64       { return s.now().UTC().UnixMilli() }

func (s *Store) seedBuiltinTemplates(ctx context.Context) error {
	now := s.NowMillis()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, b := range builtinTemplates {
		incJSON, _ := json.Marshal(b.IncludeTags)
		excJSON, _ := json.Marshal(b.ExcludeTags)
		matchAll := 0
		if b.MatchAll {
			matchAll = 1
		}
		projScoped := 0
		if b.ProjectScoped {
			projScoped = 1
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO templates (id, slug, name, description, match_all, project_scoped, include_tags_json, exclude_tags_json, is_builtin, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
			ON CONFLICT(slug) DO NOTHING
		`, b.ID, b.Slug, b.Name, b.Description, matchAll, projScoped, string(incJSON), string(excJSON), now, now)
		if err != nil {
			return fmt.Errorf("初始化内置授权模板 %s 失败: %w", b.Slug, err)
		}
	}
	return tx.Commit()
}

func randomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func generateID(prefix string) (string, error) {
	h, err := randomHex(10)
	if err != nil {
		return "", err
	}
	return prefix + "_" + h, nil
}

func generateEnvToken() (plain, hash, prefix string, err error) {
	h, err := randomHex(18) // 144 bit 熵
	if err != nil {
		return "", "", "", err
	}
	plain = "ar_" + h
	sum := sha256.Sum256([]byte(plain))
	hash = hex.EncodeToString(sum[:])
	prefix = plain[:11]
	return plain, hash, prefix, nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

// ============================================================================
// Admin Sessions
// ============================================================================

func (s *Store) CreateAdminSession(ctx context.Context, ttl time.Duration) (string, error) {
	raw, err := randomHex(24)
	if err != nil {
		return "", err
	}
	token := "adm_" + raw
	h := hashToken(token)
	now := s.NowMillis()
	exp := s.now().UTC().Add(ttl).UnixMilli()
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO admin_sessions (token_hash, created_at, expires_at, last_seen_at)
		VALUES (?, ?, ?, ?)
	`, h, now, exp, now)
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s *Store) ValidateAdminSession(ctx context.Context, rawToken string) (bool, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return false, nil
	}
	h := hashToken(rawToken)
	now := s.NowMillis()
	var exp int64
	err := s.readDB.QueryRowContext(ctx, `SELECT expires_at FROM admin_sessions WHERE token_hash = ?`, h).Scan(&exp)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if exp <= now {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM admin_sessions WHERE token_hash = ?`, h)
		return false, nil
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE admin_sessions SET last_seen_at = ? WHERE token_hash = ?`, now, h)
	return true, nil
}

func (s *Store) DeleteAdminSession(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM admin_sessions WHERE token_hash = ?`, hashToken(rawToken))
	return err
}

func (s *Store) DeleteOtherAdminSessions(ctx context.Context, keepRawToken string) error {
	if strings.TrimSpace(keepRawToken) == "" {
		_, err := s.db.ExecContext(ctx, `DELETE FROM admin_sessions`)
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM admin_sessions WHERE token_hash != ?`, hashToken(keepRawToken))
	return err
}

// ============================================================================
// Templates
// ============================================================================

type TemplateInput struct {
	Slug          string   `json:"slug"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	MatchAll      bool     `json:"match_all"`
	ProjectScoped bool     `json:"project_scoped"`
	IncludeTags   []string `json:"include_tags"`
	ExcludeTags   []string `json:"exclude_tags"`
}

func scanTemplate(scanner interface{ Scan(dest ...any) error }) (Template, error) {
	var t Template
	var matchAll, projScoped, builtin int
	var incJSON, excJSON string
	err := scanner.Scan(&t.ID, &t.Slug, &t.Name, &t.Description, &matchAll, &projScoped, &incJSON, &excJSON, &builtin, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return Template{}, err
	}
	t.MatchAll = matchAll != 0
	t.ProjectScoped = projScoped != 0
	t.IsBuiltin = builtin != 0
	_ = json.Unmarshal([]byte(incJSON), &t.IncludeTags)
	_ = json.Unmarshal([]byte(excJSON), &t.ExcludeTags)
	if t.IncludeTags == nil {
		t.IncludeTags = []string{}
	}
	if t.ExcludeTags == nil {
		t.ExcludeTags = []string{}
	}
	return t, nil
}

func (s *Store) ListTemplates(ctx context.Context) ([]Template, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, slug, name, description, match_all, project_scoped, include_tags_json, exclude_tags_json, is_builtin, created_at, updated_at
		FROM templates
		ORDER BY is_builtin DESC, created_at ASC, slug ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Template, 0, 8)
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GetTemplateByIDOrSlug(ctx context.Context, idOrSlug string) (Template, error) {
	key := strings.TrimSpace(idOrSlug)
	row := s.readDB.QueryRowContext(ctx, `
		SELECT id, slug, name, description, match_all, project_scoped, include_tags_json, exclude_tags_json, is_builtin, created_at, updated_at
		FROM templates
		WHERE id = ? OR slug = ?
	`, key, strings.ToLower(key))
	t, err := scanTemplate(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Template{}, ErrNotFound
	}
	return t, err
}

func (s *Store) CreateTemplate(ctx context.Context, in TemplateInput) (Template, error) {
	slug, err := NormalizeSlug(in.Slug)
	if err != nil {
		return Template{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return Template{}, WrapBadRequest("模板名称长度必须为 1 至 64 字符")
	}
	incTags, err := NormalizeTags(in.IncludeTags)
	if err != nil {
		return Template{}, err
	}
	excTags, err := NormalizeTags(in.ExcludeTags)
	if err != nil {
		return Template{}, err
	}
	id, err := generateID("tmpl")
	if err != nil {
		return Template{}, err
	}
	incJSON, _ := json.Marshal(incTags)
	excJSON, _ := json.Marshal(excTags)
	now := s.NowMillis()
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO templates (id, slug, name, description, match_all, project_scoped, include_tags_json, exclude_tags_json, is_builtin, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
	`, id, slug, name, strings.TrimSpace(in.Description), boolToInt(in.MatchAll), boolToInt(in.ProjectScoped), string(incJSON), string(excJSON), now, now)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Template{}, ErrAlreadyExists
		}
		return Template{}, err
	}
	return s.GetTemplateByIDOrSlug(ctx, id)
}

func (s *Store) UpdateTemplate(ctx context.Context, id string, in TemplateInput) (Template, error) {
	existing, err := s.GetTemplateByIDOrSlug(ctx, id)
	if err != nil {
		return Template{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return Template{}, WrapBadRequest("模板名称长度必须为 1 至 64 字符")
	}
	slug := existing.Slug
	if !existing.IsBuiltin && strings.TrimSpace(in.Slug) != "" {
		slug, err = NormalizeSlug(in.Slug)
		if err != nil {
			return Template{}, err
		}
	}
	incTags, err := NormalizeTags(in.IncludeTags)
	if err != nil {
		return Template{}, err
	}
	excTags, err := NormalizeTags(in.ExcludeTags)
	if err != nil {
		return Template{}, err
	}
	incJSON, _ := json.Marshal(incTags)
	excJSON, _ := json.Marshal(excTags)
	now := s.NowMillis()
	_, err = s.db.ExecContext(ctx, `
		UPDATE templates
		SET slug = ?, name = ?, description = ?, match_all = ?, project_scoped = ?, include_tags_json = ?, exclude_tags_json = ?, updated_at = ?
		WHERE id = ?
	`, slug, name, strings.TrimSpace(in.Description), boolToInt(in.MatchAll), boolToInt(in.ProjectScoped), string(incJSON), string(excJSON), now, existing.ID)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Template{}, ErrAlreadyExists
		}
		return Template{}, err
	}
	return s.GetTemplateByIDOrSlug(ctx, existing.ID)
}

func (s *Store) DeleteTemplate(ctx context.Context, id string) error {
	existing, err := s.GetTemplateByIDOrSlug(ctx, id)
	if err != nil {
		return err
	}
	if existing.IsBuiltin {
		return WrapBadRequest("内置授权模板不允许删除，只允许调整规则")
	}
	var count int
	if err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM environments WHERE template_id = ?`, existing.ID).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return ErrInUse
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM templates WHERE id = ?`, existing.ID)
	return err
}

// ============================================================================
// Environments & Token Authentication
// ============================================================================

type EnvironmentInput struct {
	Name           string     `json:"name"`
	Description    string     `json:"description"`
	TemplateID     string     `json:"template_id"`
	Permission     string     `json:"permission"`
	ScopedProjects []string   `json:"scoped_projects"`
	IncludeAssets  []AssetRef `json:"include_assets"`
	ExcludeAssets  []AssetRef `json:"exclude_assets"`
	ExpiresAt      *int64     `json:"expires_at"`
}

func normalizeProjectSlugs(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		if strings.TrimSpace(p) == "" {
			continue
		}
		slug, err := NormalizeSlug(p)
		if err != nil {
			return nil, err
		}
		if !seen[slug] {
			seen[slug] = true
			out = append(out, slug)
		}
	}
	sort.Strings(out)
	return out, nil
}

const selectEnvironmentQuery = `
SELECT e.id, e.name, e.description, e.template_id, t.slug, t.name, e.permission,
       e.scoped_projects_json, e.include_assets_json, e.exclude_assets_json,
       e.token_prefix, e.expires_at, e.revoked_at, e.last_used_at,
       (SELECT COUNT(DISTINCT al.asset_slug) FROM audit_logs al WHERE al.env_id = e.id AND al.asset_kind = 'credential' AND al.action LIKE 'read%' AND al.status = 200),
       e.created_at, e.updated_at
FROM environments e
JOIN templates t ON t.id = e.template_id
`

func scanEnvironment(scanner interface{ Scan(dest ...any) error }) (Environment, error) {
	var e Environment
	var scopedJSON, incJSON, excJSON string
	var expAt, revAt, usedAt sql.NullInt64
	err := scanner.Scan(
		&e.ID, &e.Name, &e.Description, &e.TemplateID, &e.TemplateSlug, &e.TemplateName, &e.Permission,
		&scopedJSON, &incJSON, &excJSON,
		&e.TokenPrefix, &expAt, &revAt, &usedAt,
		&e.ExposedCredentialCount, &e.CreatedAt, &e.UpdatedAt,
	)
	if err != nil {
		return Environment{}, err
	}
	_ = json.Unmarshal([]byte(scopedJSON), &e.ScopedProjects)
	_ = json.Unmarshal([]byte(incJSON), &e.IncludeAssets)
	_ = json.Unmarshal([]byte(excJSON), &e.ExcludeAssets)
	if e.ScopedProjects == nil {
		e.ScopedProjects = []string{}
	}
	if e.IncludeAssets == nil {
		e.IncludeAssets = []AssetRef{}
	}
	if e.ExcludeAssets == nil {
		e.ExcludeAssets = []AssetRef{}
	}
	if expAt.Valid {
		v := expAt.Int64
		e.ExpiresAt = &v
	}
	if revAt.Valid {
		v := revAt.Int64
		e.RevokedAt = &v
	}
	if usedAt.Valid {
		v := usedAt.Int64
		e.LastUsedAt = &v
	}
	return e, nil
}

func (s *Store) ListEnvironments(ctx context.Context) ([]Environment, error) {
	rows, err := s.readDB.QueryContext(ctx, selectEnvironmentQuery+` ORDER BY e.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Environment, 0, 16)
	for rows.Next() {
		e, err := scanEnvironment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) GetEnvironment(ctx context.Context, id string) (Environment, error) {
	row := s.readDB.QueryRowContext(ctx, selectEnvironmentQuery+` WHERE e.id = ?`, strings.TrimSpace(id))
	e, err := scanEnvironment(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Environment{}, ErrNotFound
	}
	return e, err
}

func (s *Store) CreateEnvironment(ctx context.Context, in EnvironmentInput) (Environment, string, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return Environment{}, "", WrapBadRequest("环境名称长度必须为 1 至 64 字符")
	}
	perm := strings.TrimSpace(in.Permission)
	if perm == "" {
		perm = PermReadWrite
	}
	if !ValidPermission(perm) {
		return Environment{}, "", WrapBadRequest("permission 只能为 read_write 或 read_only")
	}
	tmpl, err := s.GetTemplateByIDOrSlug(ctx, in.TemplateID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Environment{}, "", WrapBadRequest("指定的授权模板不存在")
		}
		return Environment{}, "", err
	}
	scoped, err := normalizeProjectSlugs(in.ScopedProjects)
	if err != nil {
		return Environment{}, "", err
	}
	incRefs, err := NormalizeAssetRefs(in.IncludeAssets)
	if err != nil {
		return Environment{}, "", err
	}
	excRefs, err := NormalizeAssetRefs(in.ExcludeAssets)
	if err != nil {
		return Environment{}, "", err
	}
	id, err := generateID("env")
	if err != nil {
		return Environment{}, "", err
	}
	plainToken, tokenHash, tokenPrefix, err := generateEnvToken()
	if err != nil {
		return Environment{}, "", err
	}
	scopedJSON, _ := json.Marshal(scoped)
	incJSON, _ := json.Marshal(incRefs)
	excJSON, _ := json.Marshal(excRefs)
	now := s.NowMillis()

	_, err = s.db.ExecContext(ctx, `
		INSERT INTO environments (id, name, description, template_id, permission, scoped_projects_json, include_assets_json, exclude_assets_json, token_hash, token_prefix, expires_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, name, strings.TrimSpace(in.Description), tmpl.ID, perm, string(scopedJSON), string(incJSON), string(excJSON), tokenHash, tokenPrefix, nullableInt64(in.ExpiresAt), now, now)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Environment{}, "", ErrAlreadyExists
		}
		return Environment{}, "", err
	}
	env, err := s.GetEnvironment(ctx, id)
	return env, plainToken, err
}

func (s *Store) UpdateEnvironment(ctx context.Context, id string, in EnvironmentInput) (Environment, error) {
	existing, err := s.GetEnvironment(ctx, id)
	if err != nil {
		return Environment{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return Environment{}, WrapBadRequest("环境名称长度必须为 1 至 64 字符")
	}
	perm := strings.TrimSpace(in.Permission)
	if !ValidPermission(perm) {
		return Environment{}, WrapBadRequest("permission 只能为 read_write 或 read_only")
	}
	tmpl, err := s.GetTemplateByIDOrSlug(ctx, in.TemplateID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Environment{}, WrapBadRequest("指定的授权模板不存在")
		}
		return Environment{}, err
	}
	scoped, err := normalizeProjectSlugs(in.ScopedProjects)
	if err != nil {
		return Environment{}, err
	}
	incRefs, err := NormalizeAssetRefs(in.IncludeAssets)
	if err != nil {
		return Environment{}, err
	}
	excRefs, err := NormalizeAssetRefs(in.ExcludeAssets)
	if err != nil {
		return Environment{}, err
	}
	scopedJSON, _ := json.Marshal(scoped)
	incJSON, _ := json.Marshal(incRefs)
	excJSON, _ := json.Marshal(excRefs)
	now := s.NowMillis()

	_, err = s.db.ExecContext(ctx, `
		UPDATE environments
		SET name = ?, description = ?, template_id = ?, permission = ?, scoped_projects_json = ?, include_assets_json = ?, exclude_assets_json = ?, expires_at = ?, updated_at = ?
		WHERE id = ?
	`, name, strings.TrimSpace(in.Description), tmpl.ID, perm, string(scopedJSON), string(incJSON), string(excJSON), nullableInt64(in.ExpiresAt), now, existing.ID)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Environment{}, ErrAlreadyExists
		}
		return Environment{}, err
	}
	return s.GetEnvironment(ctx, existing.ID)
}

func (s *Store) RotateEnvironmentToken(ctx context.Context, id string) (Environment, string, error) {
	existing, err := s.GetEnvironment(ctx, id)
	if err != nil {
		return Environment{}, "", err
	}
	plainToken, tokenHash, tokenPrefix, err := generateEnvToken()
	if err != nil {
		return Environment{}, "", err
	}
	now := s.NowMillis()
	_, err = s.db.ExecContext(ctx, `
		UPDATE environments
		SET token_hash = ?, token_prefix = ?, revoked_at = NULL, updated_at = ?
		WHERE id = ?
	`, tokenHash, tokenPrefix, now, existing.ID)
	if err != nil {
		return Environment{}, "", err
	}
	env, err := s.GetEnvironment(ctx, existing.ID)
	return env, plainToken, err
}

func (s *Store) RevokeEnvironment(ctx context.Context, id string) (Environment, error) {
	existing, err := s.GetEnvironment(ctx, id)
	if err != nil {
		return Environment{}, err
	}
	now := s.NowMillis()
	_, err = s.db.ExecContext(ctx, `
		UPDATE environments SET revoked_at = ?, updated_at = ? WHERE id = ?
	`, now, now, existing.ID)
	if err != nil {
		return Environment{}, err
	}
	return s.GetEnvironment(ctx, existing.ID)
}

// AuthenticateEnvToken 校验环境授权码（含撤销与过期检查），更新最后活跃时间并构造权限求值上下文。
func (s *Store) AuthenticateEnvToken(ctx context.Context, rawToken string) (*EnvAuthContext, error) {
	rawToken = strings.TrimSpace(rawToken)
	if !strings.HasPrefix(rawToken, "ar_") || len(rawToken) < 16 {
		return nil, ErrUnauthorized
	}
	h := hashToken(rawToken)
	row := s.readDB.QueryRowContext(ctx, selectEnvironmentQuery+` WHERE e.token_hash = ?`, h)
	env, err := scanEnvironment(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	now := s.NowMillis()
	if env.RevokedAt != nil {
		return nil, ErrUnauthorized
	}
	if env.ExpiresAt != nil && *env.ExpiresAt <= now {
		return nil, ErrUnauthorized
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE environments SET last_used_at = ? WHERE id = ?`, now, env.ID)
	env.LastUsedAt = &now

	return s.buildEnvContextFromQuerier(ctx, s.readDB, env)
}

type sqlQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Store) buildEnvContextFromQuerier(ctx context.Context, q sqlQuerier, env Environment) (*EnvAuthContext, error) {
	tRow := q.QueryRowContext(ctx, `
		SELECT id, slug, name, description, match_all, project_scoped, include_tags_json, exclude_tags_json, is_builtin, created_at, updated_at
		FROM templates WHERE id = ?
	`, env.TemplateID)
	tmpl, err := scanTemplate(tRow)
	if err != nil {
		return nil, err
	}

	projSpecs := make(map[string]json.RawMessage)
	if tmpl.ProjectScoped && len(env.ScopedProjects) > 0 {
		rows, err := q.QueryContext(ctx, `
			SELECT slug, spec_json FROM assets
			WHERE kind = ? AND deleted_at IS NULL
		`, string(KindProject))
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var slug, specStr string
			if err := rows.Scan(&slug, &specStr); err != nil {
				return nil, err
			}
			projSpecs[slug] = json.RawMessage(specStr)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return BuildEnvAuthContext(env, tmpl, projSpecs), nil
}

// ============================================================================
// Unified Asset Operations (Env & Admin share single versioned transaction core)
// ============================================================================

type AssetFilter struct {
	Archived       ArchiveFilter
	Kinds          []string
	Tags           []string
	UntaggedOnly   bool
	IncludeDeleted bool
	Query          string
	Limit          int
	Offset         int
}

type PutAssetInput struct {
	Kind            string          `json:"kind"`
	Slug            string          `json:"slug"`
	BaseRevision    int64           `json:"base_revision"`
	Title           string          `json:"title"`
	Summary         *string         `json:"summary,omitempty"`
	Tags            []string        `json:"tags"`
	KeepTagsIfEmpty bool            `json:"-"`
	Spec            json.RawMessage `json:"spec,omitempty"`
	KeepSpecIfEmpty bool            `json:"-"`
	Files           []FileEntry     `json:"files,omitempty"`
	InlineFiles     []InlineFile    `json:"inline_files,omitempty"`
	ReplaceFiles    bool            `json:"replace_files,omitempty"`
	ChangeNote      string          `json:"change_note"`
}

func scanAsset(scanner interface{ Scan(dest ...any) error }) (Asset, error) {
	var a Asset
	var tagsStr, specStr, filesStr string
	var delAt sql.NullInt64
	err := scanner.Scan(
		&a.ID, &a.Kind, &a.Slug, &a.Title, &a.Summary,
		&tagsStr, &specStr, &filesStr, &a.Revision, &delAt,
		&a.CreatedAt, &a.UpdatedAt, &a.UpdatedByEnvID, &a.UpdatedByActor,
	)
	if err != nil {
		return Asset{}, err
	}
	_ = json.Unmarshal([]byte(tagsStr), &a.Tags)
	if a.Tags == nil {
		a.Tags = []string{}
	}
	if strings.TrimSpace(specStr) == "" {
		a.Spec = json.RawMessage(`{}`)
	} else {
		a.Spec = json.RawMessage(specStr)
	}
	_ = json.Unmarshal([]byte(filesStr), &a.Files)
	if a.Files == nil {
		a.Files = []FileEntry{}
	}
	if delAt.Valid {
		v := delAt.Int64
		a.DeletedAt = &v
	}
	return a, nil
}

func toSummary(a Asset) AssetSummary {
	var total int64
	for _, f := range a.Files {
		total += f.Size
	}
	var hosts []string
	if a.Kind == string(KindProject) {
		if meta := parseProjectRelationMeta(a.Spec); len(meta.Instances) > 0 {
			hosts = meta.hosts()
		}
	}
	return AssetSummary{
		Kind:           a.Kind,
		Slug:           a.Slug,
		Title:          a.Title,
		Summary:        a.Summary,
		Tags:           a.Tags,
		Hosts:          hosts,
		FileCount:      len(a.Files),
		TotalBytes:     total,
		Revision:       a.Revision,
		DeletedAt:      a.DeletedAt,
		ArchivedAt:     a.archivedAt(),
		UpdatedAt:      a.UpdatedAt,
		UpdatedByActor: a.UpdatedByActor,
	}
}

func (s *Store) queryAssetsRaw(ctx context.Context, filter AssetFilter) ([]Asset, error) {
	var where []string
	var args []any

	if !filter.IncludeDeleted {
		where = append(where, "deleted_at IS NULL")
	}
	if len(filter.Kinds) > 0 {
		ph := make([]string, 0, len(filter.Kinds))
		for _, k := range filter.Kinds {
			k = strings.ToLower(strings.TrimSpace(k))
			if k == "" {
				continue
			}
			if !ValidKind(k) {
				return nil, WrapBadRequest(fmt.Sprintf("不支持的资产类型 %q", k))
			}
			ph = append(ph, "?")
			args = append(args, k)
		}
		if len(ph) > 0 {
			where = append(where, fmt.Sprintf("kind IN (%s)", strings.Join(ph, ",")))
		}
	}
	if filter.UntaggedOnly {
		where = append(where, "tags_json = '[]'")
	}
	for _, t := range filter.Tags {
		nt, err := NormalizeTag(t)
		if err != nil {
			return nil, err
		}
		where = append(where, "EXISTS (SELECT 1 FROM asset_tags at WHERE at.asset_id = assets.id AND at.tag = ?)")
		args = append(args, nt)
	}
	if q := strings.ToLower(strings.TrimSpace(filter.Query)); q != "" {
		like := "%" + q + "%"
		where = append(where, "(LOWER(slug) LIKE ? OR LOWER(title) LIKE ? OR LOWER(summary) LIKE ? OR LOWER(tags_json) LIKE ?)")
		args = append(args, like, like, like, like)
	}

	sqlStr := `
		SELECT id, kind, slug, title, summary, tags_json, spec_json, files_json, revision, deleted_at, created_at, updated_at, updated_by_env_id, updated_by_actor
		FROM assets
	`
	if len(where) > 0 {
		sqlStr += " WHERE " + strings.Join(where, " AND ")
	}
	sqlStr += " ORDER BY kind ASC, slug ASC"

	rows, err := s.readDB.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Asset, 0, 32)
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, err
		}
		if filter.Archived.keeps(a) {
			out = append(out, a)
		}
	}
	return out, rows.Err()
}

// EnvListAssets 返回当前环境可见的资产摘要列表（严格经 EnvAuthContext 过滤）。
func (s *Store) EnvListAssets(ctx context.Context, auth *EnvAuthContext, filter AssetFilter) ([]AssetSummary, error) {
	filter.IncludeDeleted = false
	filter.UntaggedOnly = false
	all, err := s.queryAssetsRaw(ctx, filter)
	if err != nil {
		return nil, err
	}
	out := make([]AssetSummary, 0, len(all))
	for _, a := range all {
		if auth.IsVisible(a.Kind, a.Slug, a.Tags) {
			out = append(out, toSummary(a))
		}
	}
	return out, nil
}

// AdminListAssets 返回管理后台的全量分页资产摘要与总数。
func (s *Store) AdminListAssets(ctx context.Context, filter AssetFilter) ([]AssetSummary, int, error) {
	all, err := s.queryAssetsRaw(ctx, filter)
	if err != nil {
		return nil, 0, err
	}
	total := len(all)
	start := filter.Offset
	if start < 0 {
		start = 0
	}
	if start > total {
		start = total
	}
	end := total
	if filter.Limit > 0 && start+filter.Limit < end {
		end = start + filter.Limit
	}
	out := make([]AssetSummary, 0, end-start)
	for _, a := range all[start:end] {
		out = append(out, toSummary(a))
	}
	return out, total, nil
}

func (s *Store) getAssetRawFromQuerier(ctx context.Context, q sqlQuerier, kind, slug string) (*Asset, error) {
	k := strings.ToLower(strings.TrimSpace(kind))
	if !ValidKind(k) {
		return nil, WrapBadRequest(fmt.Sprintf("不支持的资产类型 %q", kind))
	}
	ns, err := NormalizeSlug(slug)
	if err != nil {
		return nil, err
	}
	row := q.QueryRowContext(ctx, `
		SELECT id, kind, slug, title, summary, tags_json, spec_json, files_json, revision, deleted_at, created_at, updated_at, updated_by_env_id, updated_by_actor
		FROM assets WHERE kind = ? AND slug = ?
	`, k, ns)
	a, err := scanAsset(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// EnvGetAsset 读取单个对当前环境可见且未删除的资产；未授权资产一律返回 ErrNotFound 防枚举。
func (s *Store) EnvGetAsset(ctx context.Context, auth *EnvAuthContext, kind, slug string) (Asset, error) {
	a, err := s.getAssetRawFromQuerier(ctx, s.readDB, kind, slug)
	if err != nil {
		return Asset{}, err
	}
	if a == nil || a.DeletedAt != nil || !auth.IsVisible(a.Kind, a.Slug, a.Tags) {
		return Asset{}, ErrNotFound
	}
	return *a, nil
}

// AdminGetAsset 读取单个资产（包含已软删除资产）。
func (s *Store) AdminGetAsset(ctx context.Context, kind, slug string) (Asset, error) {
	a, err := s.getAssetRawFromQuerier(ctx, s.readDB, kind, slug)
	if err != nil {
		return Asset{}, err
	}
	if a == nil {
		return Asset{}, ErrNotFound
	}
	return *a, nil
}

func (s *Store) ListAssetRevisions(ctx context.Context, auth *EnvAuthContext, kind, slug string) ([]AssetRevision, error) {
	var assetID int64
	if auth != nil {
		a, err := s.EnvGetAsset(ctx, auth, kind, slug)
		if err != nil {
			return nil, err
		}
		assetID = a.ID
	} else {
		a, err := s.AdminGetAsset(ctx, kind, slug)
		if err != nil {
			return nil, err
		}
		assetID = a.ID
	}

	rows, err := s.readDB.QueryContext(ctx, `
		SELECT revision, title, summary, tags_json, spec_json, files_json, deleted, change_note, actor, env_id, created_at
		FROM asset_revisions
		WHERE asset_id = ?
		ORDER BY revision DESC
	`, assetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]AssetRevision, 0, 16)
	for rows.Next() {
		var r AssetRevision
		var tagsStr, specStr, filesStr string
		var delInt int
		if err := rows.Scan(&r.Revision, &r.Title, &r.Summary, &tagsStr, &specStr, &filesStr, &delInt, &r.ChangeNote, &r.Actor, &r.EnvID, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Deleted = delInt != 0
		_ = json.Unmarshal([]byte(tagsStr), &r.Tags)
		if r.Tags == nil {
			r.Tags = []string{}
		}
		r.Spec = json.RawMessage(specStr)
		_ = json.Unmarshal([]byte(filesStr), &r.Files)
		if r.Files == nil {
			r.Files = []FileEntry{}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetAssetRevision(ctx context.Context, auth *EnvAuthContext, kind, slug string, rev int64) (AssetRevision, error) {
	revs, err := s.ListAssetRevisions(ctx, auth, kind, slug)
	if err != nil {
		return AssetRevision{}, err
	}
	for _, r := range revs {
		if r.Revision == rev {
			// 环境端读取历史版本时同样不得越权泄露曾带禁用标签的版本
			if auth != nil && !auth.IsVisible(kind, slug, r.Tags) {
				return AssetRevision{}, ErrNotFound
			}
			return r, nil
		}
	}
	return AssetRevision{}, ErrNotFound
}

func (s *Store) materializeInlineFiles(kind AssetKind, inlines []InlineFile) ([]FileEntry, error) {
	seen := make(map[string]bool, len(inlines))
	out := make([]FileEntry, 0, len(inlines))
	var total int64
	for _, inf := range inlines {
		cleanPath, err := CleanRelativeFilePath(kind, inf.Path)
		if err != nil {
			return nil, err
		}
		if seen[cleanPath] {
			return nil, WrapBadRequest(fmt.Sprintf("重复的文件路径 %q", cleanPath))
		}
		seen[cleanPath] = true

		var rawBytes []byte
		if inf.ContentBase64 != "" {
			rawBytes, err = base64.StdEncoding.DecodeString(inf.ContentBase64)
			if err != nil {
				return nil, WrapBadRequest(fmt.Sprintf("文件 %q 的 Base64 内容无效", cleanPath))
			}
		} else {
			rawBytes = []byte(inf.Content)
		}
		if int64(len(rawBytes)) > s.maxFileBytes {
			return nil, fmt.Errorf("%w: 文件 %q 超过单文件大小上限 %d 字节", ErrPayloadTooLarge, cleanPath, s.maxFileBytes)
		}
		total += int64(len(rawBytes))
		if total > s.maxArchiveBytes {
			return nil, fmt.Errorf("%w: 文件总大小超过上限 %d 字节", ErrPayloadTooLarge, s.maxArchiveBytes)
		}
		shaHex, size, err := s.blobs.PutBytes(rawBytes, s.maxFileBytes)
		if err != nil {
			return nil, err
		}
		out = append(out, FileEntry{
			Path:   cleanPath,
			SHA256: shaHex,
			Size:   size,
			Mode:   normalizeFileMode(inf.Mode),
		})
	}
	if kind == KindFile && len(out) > 1 {
		return nil, WrapBadRequest("file 类型资产只能包含单个文件")
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out, nil
}

// EnvPutAsset 以环境身份创建或更新资产（在同一写事务中执行可见性校验、防越权与 base_revision 乐观锁）。
func (s *Store) EnvPutAsset(ctx context.Context, auth *EnvAuthContext, in PutAssetInput) (Asset, bool, error) {
	return s.putAssetInternal(ctx, auth, "env:"+auth.Env.Name, auth.Env.ID, in)
}

// AdminPutAsset 以管理员身份创建或更新任意资产。
func (s *Store) AdminPutAsset(ctx context.Context, in PutAssetInput) (Asset, bool, error) {
	return s.putAssetInternal(ctx, nil, "admin", "", in)
}

func (s *Store) putAssetInternal(ctx context.Context, auth *EnvAuthContext, actor, envID string, in PutAssetInput) (Asset, bool, error) {
	k := strings.ToLower(strings.TrimSpace(in.Kind))
	if !ValidKind(k) {
		return Asset{}, false, WrapBadRequest(fmt.Sprintf("不支持的资产类型 %q", in.Kind))
	}
	slug, err := NormalizeSlug(in.Slug)
	if err != nil {
		return Asset{}, false, err
	}
	if in.BaseRevision < 0 {
		return Asset{}, false, WrapBadRequest("base_revision 不能为负数")
	}

	var prebuiltFiles []FileEntry
	hasNewFiles := false
	if len(in.Files) > 0 {
		prebuiltFiles = make([]FileEntry, len(in.Files))
		copy(prebuiltFiles, in.Files)
		hasNewFiles = true
	} else if len(in.InlineFiles) > 0 {
		prebuiltFiles, err = s.materializeInlineFiles(AssetKind(k), in.InlineFiles)
		if err != nil {
			return Asset{}, false, err
		}
		hasNewFiles = true
	} else if in.ReplaceFiles {
		prebuiltFiles = []FileEntry{}
		hasNewFiles = true
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Asset{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	// 在写事务内刷新最新环境权限上下文与当前资产版本，消除并发 TOCTOU。
	var txAuth *EnvAuthContext
	if auth != nil {
		txAuth, err = s.buildEnvContextFromQuerier(ctx, tx, auth.Env)
		if err != nil {
			return Asset{}, false, err
		}
	}

	existing, err := s.getAssetRawFromQuerier(ctx, tx, k, slug)
	if err != nil {
		return Asset{}, false, err
	}

	// 校验权限前先防止盲写未授权资产（返回 403 而不是暴露 409 当前版本号）
	var finalTags []string
	if in.KeepTagsIfEmpty && len(in.Tags) == 0 && existing != nil {
		finalTags = existing.Tags
	} else {
		finalTags, err = NormalizeTags(in.Tags)
		if err != nil {
			return Asset{}, false, err
		}
	}

	if txAuth != nil {
		if err := txAuth.ValidateWrite(k, slug, existing, finalTags); err != nil {
			return Asset{}, false, err
		}
	}

	created := false
	var nextRev int64
	if existing == nil {
		if in.BaseRevision != 0 {
			return Asset{}, false, ErrNotFound
		}
		created = true
		nextRev = 1
	} else if existing.DeletedAt != nil {
		if in.BaseRevision != 0 && in.BaseRevision != existing.Revision {
			return Asset{}, false, &RevisionConflictError{BaseRevision: in.BaseRevision, CurrentRevision: existing.Revision}
		}
		created = true
		nextRev = existing.Revision + 1
	} else {
		if in.BaseRevision == 0 {
			return Asset{}, false, ErrAlreadyExists
		}
		if in.BaseRevision != existing.Revision {
			return Asset{}, false, &RevisionConflictError{BaseRevision: in.BaseRevision, CurrentRevision: existing.Revision}
		}
		nextRev = existing.Revision + 1
	}

	title := strings.TrimSpace(in.Title)
	if title == "" && existing != nil {
		title = existing.Title
	}
	if title == "" {
		title = slug
	}
	if utf8.RuneCountInString(title) > 128 {
		return Asset{}, false, WrapBadRequest("资产标题长度不能超过 128 字符")
	}

	summary := ""
	if in.Summary != nil {
		summary = strings.TrimSpace(*in.Summary)
	} else if existing != nil {
		summary = existing.Summary
	}
	if utf8.RuneCountInString(summary) > 256 {
		return Asset{}, false, WrapBadRequest("资产摘要长度不能超过 256 字符")
	}

	specBytes := []byte(`{}`)
	if len(bytes.TrimSpace(in.Spec)) > 0 {
		var tmp any
		if err := json.Unmarshal(in.Spec, &tmp); err != nil {
			return Asset{}, false, WrapBadRequest("spec 必须为合法 JSON 对象")
		}
		if _, ok := tmp.(map[string]any); !ok {
			return Asset{}, false, WrapBadRequest("spec 顶层必须为 JSON 对象")
		}
		specBytes = in.Spec
	} else if in.KeepSpecIfEmpty && existing != nil {
		specBytes = existing.Spec
	}
	if err := validateArchive(AssetKind(k), specBytes); err != nil {
		return Asset{}, false, err
	}

	if txAuth != nil && k == string(KindProject) {
		if err := s.validateProjectScopeRefs(ctx, tx, txAuth, slug, existing, specBytes); err != nil {
			return Asset{}, false, err
		}
	}

	finalFiles := []FileEntry{}
	if hasNewFiles {
		finalFiles = prebuiltFiles
	} else if existing != nil {
		finalFiles = existing.Files
	}

	tagsJSON, _ := json.Marshal(finalTags)
	filesJSON, _ := json.Marshal(finalFiles)
	now := s.NowMillis()

	for _, fe := range finalFiles {
		_, err := tx.ExecContext(ctx, `INSERT INTO blobs (sha256, size, created_at) VALUES (?, ?, ?) ON CONFLICT(sha256) DO NOTHING`, fe.SHA256, fe.Size, now)
		if err != nil {
			return Asset{}, false, err
		}
	}

	var assetID int64
	if existing == nil {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO assets (kind, slug, title, summary, tags_json, spec_json, files_json, revision, deleted_at, created_at, updated_at, updated_by_env_id, updated_by_actor)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?)
		`, k, slug, title, summary, string(tagsJSON), string(specBytes), string(filesJSON), nextRev, now, now, envID, actor)
		if err != nil {
			return Asset{}, false, err
		}
		assetID, err = res.LastInsertId()
		if err != nil {
			return Asset{}, false, err
		}
	} else {
		assetID = existing.ID
		_, err := tx.ExecContext(ctx, `
			UPDATE assets
			SET title = ?, summary = ?, tags_json = ?, spec_json = ?, files_json = ?, revision = ?, deleted_at = NULL, updated_at = ?, updated_by_env_id = ?, updated_by_actor = ?
			WHERE id = ?
		`, title, summary, string(tagsJSON), string(specBytes), string(filesJSON), nextRev, now, envID, actor, assetID)
		if err != nil {
			return Asset{}, false, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM asset_tags WHERE asset_id = ?`, assetID); err != nil {
			return Asset{}, false, err
		}
	}

	for _, t := range finalTags {
		if _, err := tx.ExecContext(ctx, `INSERT INTO asset_tags (asset_id, tag) VALUES (?, ?)`, assetID, t); err != nil {
			return Asset{}, false, err
		}
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO asset_revisions (asset_id, revision, title, summary, tags_json, spec_json, files_json, deleted, change_note, actor, env_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)
	`, assetID, nextRev, title, summary, string(tagsJSON), string(specBytes), string(filesJSON), strings.TrimSpace(in.ChangeNote), actor, envID, now)
	if err != nil {
		return Asset{}, false, err
	}

	updated, err := s.getAssetRawFromQuerier(ctx, tx, k, slug)
	if err != nil || updated == nil {
		return Asset{}, false, fmt.Errorf("读取更新后的资产失败: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Asset{}, false, err
	}
	return *updated, created, nil
}

// validateProjectScopeRefs 阻止环境端通过改写项目的主机、部署包或 deploys 关系扩大自身或其他单项目环境的可见范围。
// 新增引用必须指向当前环境已可见的资产；不存在与不可见返回同一错误，避免被用来探测资产是否存在。
func (s *Store) validateProjectScopeRefs(ctx context.Context, q sqlQuerier, auth *EnvAuthContext, slug string, existing *Asset, spec json.RawMessage) error {
	if auth.Template.MatchAll {
		return nil
	}
	var oldSpec json.RawMessage
	if existing != nil && existing.DeletedAt == nil {
		oldSpec = existing.Spec
	}
	for _, ref := range addedScopeRefs(oldSpec, spec) {
		if ref.Kind == string(KindProject) && ref.Slug == slug {
			continue
		}
		target, err := s.getAssetRawFromQuerier(ctx, q, ref.Kind, ref.Slug)
		if err != nil {
			return err
		}
		if target == nil || target.DeletedAt != nil || !auth.IsVisible(target.Kind, target.Slug, target.Tags) {
			return ErrScopeRefForbidden
		}
	}
	// 关系也可能让既有项目进入范围并带入其原有引用，因此再按写入后的结果核对一次。
	for _, ref := range auth.scopeExpansion(slug, spec) {
		if ref.Kind == string(KindProject) && ref.Slug == slug {
			continue
		}
		target, err := s.getAssetRawFromQuerier(ctx, q, ref.Kind, ref.Slug)
		if err != nil {
			return err
		}
		if target != nil && target.DeletedAt == nil && !auth.IsVisible(target.Kind, target.Slug, target.Tags) &&
			!hasExcludedTag(auth, target.Tags) {
			return ErrScopeRefForbidden
		}
	}
	return nil
}

// hasExcludedTag 判断资产是否被模板排除标签挡住；这类资产即使进入范围也不会变为可见。
func hasExcludedTag(auth *EnvAuthContext, tags []string) bool {
	for _, t := range tags {
		if auth.tmplExcludeTags[strings.ToLower(t)] {
			return true
		}
	}
	return false
}

// PutArchiveFromStream 解包 .tar.gz 流并创建或更新资产（环境端或管理端共用）。
func (s *Store) PutArchiveFromStream(ctx context.Context, auth *EnvAuthContext, in PutAssetInput, r io.Reader) (Asset, bool, error) {
	k := strings.ToLower(strings.TrimSpace(in.Kind))
	if !ValidKind(k) {
		return Asset{}, false, WrapBadRequest(fmt.Sprintf("不支持的资产类型 %q", in.Kind))
	}
	// 先做一次快速写权限预检，避免只读环境白传大文件流
	if auth != nil && auth.Env.Permission != PermReadWrite {
		return Asset{}, false, ErrReadOnly
	}
	entries, err := s.blobs.ReadArchiveTarGz(AssetKind(k), r, s.maxFileBytes, s.maxArchiveBytes)
	if err != nil {
		return Asset{}, false, err
	}
	in.Files = entries
	in.ReplaceFiles = true
	in.KeepTagsIfEmpty = true
	in.KeepSpecIfEmpty = true
	if auth != nil {
		return s.EnvPutAsset(ctx, auth, in)
	}
	return s.AdminPutAsset(ctx, in)
}

func (s *Store) EnvDeleteAsset(ctx context.Context, auth *EnvAuthContext, kind, slug string, baseRevision int64, note string) (int64, error) {
	return s.deleteAssetInternal(ctx, auth, "env:"+auth.Env.Name, auth.Env.ID, kind, slug, baseRevision, note)
}

func (s *Store) AdminDeleteAsset(ctx context.Context, kind, slug string, baseRevision int64, note string) (int64, error) {
	return s.deleteAssetInternal(ctx, nil, "admin", "", kind, slug, baseRevision, note)
}

func (s *Store) deleteAssetInternal(ctx context.Context, auth *EnvAuthContext, actor, envID, kind, slug string, baseRevision int64, note string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := s.getAssetRawFromQuerier(ctx, tx, kind, slug)
	if err != nil {
		return 0, err
	}
	if auth != nil {
		txAuth, err := s.buildEnvContextFromQuerier(ctx, tx, auth.Env)
		if err != nil {
			return 0, err
		}
		if err := txAuth.ValidateDelete(existing); err != nil {
			return 0, err
		}
	} else if existing == nil || existing.DeletedAt != nil {
		return 0, ErrNotFound
	}

	if baseRevision > 0 && baseRevision != existing.Revision {
		return 0, &RevisionConflictError{BaseRevision: baseRevision, CurrentRevision: existing.Revision}
	}

	nextRev := existing.Revision + 1
	now := s.NowMillis()
	tagsJSON, _ := json.Marshal(existing.Tags)
	filesJSON, _ := json.Marshal(existing.Files)

	_, err = tx.ExecContext(ctx, `
		UPDATE assets SET deleted_at = ?, revision = ?, updated_at = ?, updated_by_env_id = ?, updated_by_actor = ?
		WHERE id = ?
	`, now, nextRev, now, envID, actor, existing.ID)
	if err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM asset_tags WHERE asset_id = ?`, existing.ID)
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(note) == "" {
		note = "软删除资产"
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO asset_revisions (asset_id, revision, title, summary, tags_json, spec_json, files_json, deleted, change_note, actor, env_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)
	`, existing.ID, nextRev, existing.Title, existing.Summary, string(tagsJSON), string(existing.Spec), string(filesJSON), strings.TrimSpace(note), actor, envID, now)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return nextRev, nil
}

// AdminUndeleteAsset 撤销删除：按删除时留存的内容原样还原，不涉及历史版本选择。
func (s *Store) AdminUndeleteAsset(ctx context.Context, kind, slug string, baseRevision int64) (Asset, error) {
	existing, err := s.AdminGetAsset(ctx, kind, slug)
	if err != nil {
		return Asset{}, err
	}
	if existing.DeletedAt == nil {
		return Asset{}, WrapBadRequest("资产没有被删除，无需撤销")
	}
	if baseRevision != existing.Revision {
		return Asset{}, &RevisionConflictError{BaseRevision: baseRevision, CurrentRevision: existing.Revision}
	}
	// 删除记录保存了删除时的完整内容，包括已从索引移除的标签
	snap, err := s.GetAssetRevision(ctx, nil, kind, slug, existing.Revision)
	if err != nil {
		return Asset{}, err
	}
	asset, _, err := s.AdminPutAsset(ctx, PutAssetInput{
		Kind:         existing.Kind,
		Slug:         existing.Slug,
		BaseRevision: existing.Revision,
		Title:        snap.Title,
		Summary:      &snap.Summary,
		Tags:         snap.Tags,
		Spec:         snap.Spec,
		Files:        snap.Files,
		ReplaceFiles: true,
		ChangeNote:   "撤销删除",
	})
	return asset, err
}

// AdminRollbackAsset 将资产恢复到指定历史版本（生成 current_revision + 1 的新版本记录）。
func (s *Store) AdminRollbackAsset(ctx context.Context, kind, slug string, targetRev int64, note string) (Asset, error) {
	existing, err := s.AdminGetAsset(ctx, kind, slug)
	if err != nil {
		return Asset{}, err
	}
	revSnap, err := s.GetAssetRevision(ctx, nil, kind, slug, targetRev)
	if err != nil {
		return Asset{}, err
	}
	if revSnap.Deleted {
		return Asset{}, WrapBadRequest("目标历史版本为删除记录，请选择未删除版本进行回滚")
	}
	if strings.TrimSpace(note) == "" {
		note = fmt.Sprintf("回滚至版本 %d", targetRev)
	}
	summary := revSnap.Summary
	baseRev := existing.Revision
	if existing.DeletedAt != nil {
		baseRev = existing.Revision
	}
	asset, _, err := s.AdminPutAsset(ctx, PutAssetInput{
		Kind:         existing.Kind,
		Slug:         existing.Slug,
		BaseRevision: baseRev,
		Title:        revSnap.Title,
		Summary:      &summary,
		Tags:         revSnap.Tags,
		Spec:         revSnap.Spec,
		Files:        revSnap.Files,
		ReplaceFiles: true,
		ChangeNote:   note,
	})
	return asset, err
}

// AdminBatchUpdateTags 批量为多条资产添加或移除标签，每条实际发生变化的资产递增版本号。
func (s *Store) AdminBatchUpdateTags(ctx context.Context, targets []AssetRef, addTags, removeTags []string) (int, error) {
	refs, err := NormalizeAssetRefs(targets)
	if err != nil {
		return 0, err
	}
	addNorm, err := NormalizeTags(addTags)
	if err != nil {
		return 0, err
	}
	remNorm, err := NormalizeTags(removeTags)
	if err != nil {
		return 0, err
	}
	remSet := make(map[string]bool, len(remNorm))
	for _, t := range remNorm {
		remSet[t] = true
	}

	changed := 0
	for _, ref := range refs {
		cur, err := s.AdminGetAsset(ctx, ref.Kind, ref.Slug)
		if err != nil || cur.DeletedAt != nil {
			continue
		}
		mergedMap := make(map[string]bool)
		for _, t := range cur.Tags {
			if !remSet[t] {
				mergedMap[t] = true
			}
		}
		for _, t := range addNorm {
			if !remSet[t] {
				mergedMap[t] = true
			}
		}
		nextTags := make([]string, 0, len(mergedMap))
		for t := range mergedMap {
			nextTags = append(nextTags, t)
		}
		sort.Strings(nextTags)
		if equalStrings(cur.Tags, nextTags) {
			continue
		}
		summary := cur.Summary
		_, _, err = s.AdminPutAsset(ctx, PutAssetInput{
			Kind:            cur.Kind,
			Slug:            cur.Slug,
			BaseRevision:    cur.Revision,
			Title:           cur.Title,
			Summary:         &summary,
			Tags:            nextTags,
			Spec:            cur.Spec,
			KeepSpecIfEmpty: true,
			ChangeNote:      "管理员批量更新标签",
		})
		if err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

// ============================================================================
// Filtered YAML Exports & Markdown Overview
// ============================================================================

// exportIndexYAML 将 host 或 project 资产导出为 hosts.yaml / projects.yaml；auth 为 nil 时导出全部。
func (s *Store) exportIndexYAML(ctx context.Context, auth *EnvAuthContext, kind AssetKind, omit ...string) ([]byte, error) {
	all, err := s.queryAssetsRaw(ctx, AssetFilter{Kinds: []string{string(kind)}})
	if err != nil {
		return nil, err
	}
	entries := make(map[string]map[string]any)
	for _, a := range all {
		if auth != nil && !auth.IsVisible(a.Kind, a.Slug, a.Tags) {
			continue
		}
		entry := make(map[string]any)
		_ = json.Unmarshal(a.Spec, &entry)
		if _, ok := entry["name"]; !ok && a.Title != "" {
			entry["name"] = a.Title
		}
		if _, ok := entry["description"]; !ok && a.Summary != "" {
			entry["description"] = a.Summary
		}
		for _, k := range omit {
			delete(entry, k)
		}
		entries[a.Slug] = entry
	}
	doc := map[string]any{string(kind) + "s": entries}
	if kind == KindHost {
		doc["version"] = 1
	}
	return yaml.Marshal(doc)
}

// AdminExportIndexYAML 导出全部主机或项目索引，供 user-context 等离线副本使用；开工说明篇幅较大，不写入索引。
func (s *Store) AdminExportIndexYAML(ctx context.Context, kind AssetKind) ([]byte, error) {
	if kind != KindHost && kind != KindProject {
		return nil, WrapBadRequest("仅支持导出 host 或 project 索引")
	}
	return s.exportIndexYAML(ctx, nil, kind, "runbook_md")
}

// EnvExportHostsYAML 动态导出仅含当前环境可见主机的 hosts.yaml。
func (s *Store) EnvExportHostsYAML(ctx context.Context, auth *EnvAuthContext) ([]byte, error) {
	return s.exportIndexYAML(ctx, auth, KindHost)
}

// EnvExportProjectsYAML 动态导出仅含当前环境可见项目的 projects.yaml（绝不泄露未授权项目名）。
func (s *Store) EnvExportProjectsYAML(ctx context.Context, auth *EnvAuthContext) ([]byte, error) {
	return s.exportIndexYAML(ctx, auth, KindProject)
}

func truncateOverviewSummary(s string, maxRunes int) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if maxRunes <= 0 {
		return clean
	}
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}
	return string(runes[:maxRunes-1]) + "…"
}

// FormatOverviewMarkdown 将当前环境与可见资产列表渲染为单行精简的全局 Markdown 目录（完整列出全部可见项，不隐藏条目）。
func FormatOverviewMarkdown(env Environment, items []AssetSummary) string {
	return FormatOverviewMarkdownWithOptions(env, items, 0, false)
}

// FormatOverviewMarkdownWithOptions 支持默认单行精简摘要（full=false，约 60 字）或展开完整摘要（full=true）；archived 为未列出的归档项目数。
func FormatOverviewMarkdownWithOptions(env Environment, items []AssetSummary, archived int, full bool) string {
	var sb strings.Builder
	sb.WriteString("# assetroom 环境资产总览\n\n")
	sb.WriteString(fmt.Sprintf("- **当前环境**：`%s`（权限：`%s`，模板：`%s`）\n", env.Name, env.Permission, env.TemplateName))
	if len(env.ScopedProjects) > 0 {
		sb.WriteString(fmt.Sprintf("- **限定项目**：`%s`\n", strings.Join(env.ScopedProjects, "`, `")))
	}
	sb.WriteString(fmt.Sprintf("- **可见资产总数**：%d\n", len(items)))
	if archived > 0 {
		sb.WriteString(fmt.Sprintf("- **已归档项目**：%d 个，未列出；用 `python3 ar.py list --archived` 查看\n", archived))
	}
	sb.WriteString("- **按需聚焦**：确定目标项目后执行 `python3 ar.py workon <project-slug>` 获取完整开工说明与关联资源，切勿批量拉取无关项目或安装全部 Skill。\n\n")

	maxSummaryRunes := 60
	if full {
		maxSummaryRunes = 0
	}

	grouped := make(map[string][]AssetSummary)
	for _, it := range items {
		grouped[it.Kind] = append(grouped[it.Kind], it)
	}
	for _, k := range allKinds {
		list := grouped[string(k)]
		if len(list) == 0 {
			continue
		}
		sb.WriteString(fmt.Sprintf("## %s (%d)\n\n", k, len(list)))
		for _, it := range list {
			tagPart := ""
			if len(it.Tags) > 0 {
				tagPart = " [" + strings.Join(it.Tags, ", ") + "]"
			}
			sumPart := ""
			if it.Summary != "" {
				sumPart = " — " + truncateOverviewSummary(it.Summary, maxSummaryRunes)
			}
			sb.WriteString(fmt.Sprintf("- `%s/%s` (rev %d) **%s**%s%s\n", it.Kind, it.Slug, it.Revision, it.Title, tagPart, sumPart))
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// ============================================================================
// Audit Logs & Exposed Credential Tracking
// ============================================================================

type AuditFilter struct {
	EnvID     string
	AssetKind string
	AssetSlug string
	Action    string
	Limit     int
	Offset    int
}

func (s *Store) RecordAudit(ctx context.Context, entry AuditEntry) {
	if entry.TS == 0 {
		entry.TS = s.NowMillis()
	}
	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO audit_logs (ts, actor_type, env_id, env_name, action, asset_kind, asset_slug, revision, status, remote_ip, detail)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, entry.TS, entry.ActorType, entry.EnvID, entry.EnvName, entry.Action, entry.AssetKind, entry.AssetSlug, entry.Revision, entry.Status, entry.RemoteIP, entry.Detail)
}

func (s *Store) ListAuditLogs(ctx context.Context, filter AuditFilter) ([]AuditEntry, int, error) {
	var where []string
	var args []any
	if v := strings.TrimSpace(filter.EnvID); v != "" {
		where = append(where, "env_id = ?")
		args = append(args, v)
	}
	if v := strings.ToLower(strings.TrimSpace(filter.AssetKind)); v != "" {
		where = append(where, "asset_kind = ?")
		args = append(args, v)
	}
	if v := strings.ToLower(strings.TrimSpace(filter.AssetSlug)); v != "" {
		where = append(where, "asset_slug = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Action); v != "" {
		where = append(where, "action = ?")
		args = append(args, v)
	}

	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	var total int
	if err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs`+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	limit := filter.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	queryArgs := append(append([]any(nil), args...), limit, offset)
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, ts, actor_type, env_id, env_name, action, asset_kind, asset_slug, revision, status, remote_ip, detail
		FROM audit_logs
	`+whereSQL+` ORDER BY ts DESC, id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]AuditEntry, 0, limit)
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.TS, &e.ActorType, &e.EnvID, &e.EnvName, &e.Action, &e.AssetKind, &e.AssetSlug, &e.Revision, &e.Status, &e.RemoteIP, &e.Detail); err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// ListExposedCredentials 汇总指定环境曾成功读取过的全部 credential 资产，供轮换密钥盘点。
func (s *Store) ListExposedCredentials(ctx context.Context, envID string) ([]ExposedCredential, error) {
	if _, err := s.GetEnvironment(ctx, envID); err != nil {
		return nil, err
	}
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT al.asset_slug,
		       COALESCE(a.title, al.asset_slug),
		       COALESCE(a.tags_json, '[]'),
		       COUNT(*),
		       MIN(al.ts),
		       MAX(al.ts),
		       MAX(al.revision)
		FROM audit_logs al
		LEFT JOIN assets a ON a.kind = 'credential' AND a.slug = al.asset_slug
		WHERE al.env_id = ? AND al.asset_kind = 'credential' AND al.action LIKE 'read%' AND al.status = 200
		GROUP BY al.asset_slug
		ORDER BY MAX(al.ts) DESC
	`, strings.TrimSpace(envID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ExposedCredential, 0, 8)
	for rows.Next() {
		var item ExposedCredential
		var tagsStr string
		if err := rows.Scan(&item.Slug, &item.Title, &tagsStr, &item.ReadCount, &item.FirstReadAt, &item.LastReadAt, &item.LastRevision); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tagsStr), &item.Tags)
		if item.Tags == nil {
			item.Tags = []string{}
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func nullableInt64(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
