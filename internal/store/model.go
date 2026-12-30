// Package store 实现 assetroom 的统一版本化资产存储、内容寻址 Blob 管理、可见性求值与审计日志。
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
)

// AssetKind 表示受支持的 8 类资产。
type AssetKind string

const (
	KindProfile    AssetKind = "profile"
	KindHost       AssetKind = "host"
	KindProject    AssetKind = "project"
	KindCredential AssetKind = "credential"
	KindDeploy     AssetKind = "deploy"
	KindSkill      AssetKind = "skill"
	KindFile       AssetKind = "file"
	KindPointer    AssetKind = "pointer"
)

var allKinds = []AssetKind{
	KindProfile,
	KindHost,
	KindProject,
	KindCredential,
	KindDeploy,
	KindSkill,
	KindFile,
	KindPointer,
}

func ValidKind(k string) bool {
	switch AssetKind(k) {
	case KindProfile, KindHost, KindProject, KindCredential, KindDeploy, KindSkill, KindFile, KindPointer:
		return true
	}
	return false
}

func AllKinds() []AssetKind {
	cp := make([]AssetKind, len(allKinds))
	copy(cp, allKinds)
	return cp
}

const (
	PermReadWrite = "read_write"
	PermReadOnly  = "read_only"
)

func ValidPermission(p string) bool {
	return p == PermReadWrite || p == PermReadOnly
}

var (
	slugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	tagRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9:._-]{0,63}$`)
)

// Standard errors mapped to HTTP status codes by server handlers.
var (
	ErrBadRequest             = errors.New("bad_request")
	ErrVisibilityLost         = errors.New("visibility_lost")
	ErrUnauthorized           = errors.New("unauthorized")
	ErrReadOnly               = errors.New("read_only_environment")
	ErrSharedReadOnly         = errors.New("shared_asset_read_only")
	ErrForbidden              = errors.New("forbidden")
	ErrSensitiveTagRestricted = errors.New("sensitive_tag_restricted")
	ErrScopeRefForbidden      = errors.New("scope_ref_forbidden")
	ErrNotFound               = errors.New("not_found")
	ErrAlreadyExists          = errors.New("already_exists")
	ErrPayloadTooLarge        = errors.New("payload_too_large")
	ErrInUse                  = errors.New("resource_in_use")
)

// RevisionConflictError 在乐观锁 base_revision 不匹配时返回服务端当前版本号。
type RevisionConflictError struct {
	BaseRevision    int64
	CurrentRevision int64
}

func (e *RevisionConflictError) Error() string {
	return fmt.Sprintf("资产版本冲突：提交基于版本 %d，服务端当前版本为 %d", e.BaseRevision, e.CurrentRevision)
}

func WrapBadRequest(msg string) error {
	return fmt.Errorf("%w: %s", ErrBadRequest, msg)
}

func NormalizeSlug(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if !slugRE.MatchString(s) {
		return "", WrapBadRequest("标识 slug 必须满足 ^[a-z0-9][a-z0-9._-]{0,63}$")
	}
	return s, nil
}

func NormalizeTag(raw string) (string, error) {
	t := strings.ToLower(strings.TrimSpace(raw))
	if !tagRE.MatchString(t) {
		return "", WrapBadRequest(fmt.Sprintf("标签 %q 格式无效，须满足 ^[a-z0-9][a-z0-9:._-]{0,63}$", raw))
	}
	return t, nil
}

func NormalizeTags(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if strings.TrimSpace(item) == "" {
			continue
		}
		t, err := NormalizeTag(item)
		if err != nil {
			return nil, err
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out, nil
}

// CleanRelativeFilePath 校验并规范化资产内的文件相对路径，拒绝路径穿越以及 deploy 禁止目录。
func CleanRelativeFilePath(kind AssetKind, rawPath string) (string, error) {
	p := strings.ReplaceAll(strings.TrimSpace(rawPath), "\\", "/")
	p = strings.TrimPrefix(p, "./")
	if p == "" || p == "." || strings.HasPrefix(p, "/") {
		return "", WrapBadRequest("文件路径必须为非空相对路径")
	}
	parts := strings.Split(p, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", WrapBadRequest(fmt.Sprintf("文件路径 %q 包含非法路径段", rawPath))
		}
		if kind == KindDeploy && (seg == ".git" || seg == "source") {
			return "", WrapBadRequest("deploy 部署包不允许包含 .git 或 source 代码目录")
		}
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", WrapBadRequest("文件路径非法")
	}
	return cleaned, nil
}

// AssetRef 引用某一项具体资产（用于环境的 include_assets / exclude_assets）。
type AssetRef struct {
	Kind string `json:"kind"`
	Slug string `json:"slug"`
}

func (r AssetRef) Key() string {
	return r.Kind + "/" + r.Slug
}

func NormalizeAssetRefs(raw []AssetRef) ([]AssetRef, error) {
	if len(raw) == 0 {
		return []AssetRef{}, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]AssetRef, 0, len(raw))
	for _, item := range raw {
		k := strings.ToLower(strings.TrimSpace(item.Kind))
		if !ValidKind(k) {
			return nil, WrapBadRequest(fmt.Sprintf("无效的资产类型 %q", item.Kind))
		}
		s, err := NormalizeSlug(item.Slug)
		if err != nil {
			return nil, err
		}
		ref := AssetRef{Kind: k, Slug: s}
		if !seen[ref.Key()] {
			seen[ref.Key()] = true
			out = append(out, ref)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Key() < out[j].Key()
	})
	return out, nil
}

// FileEntry 记录资产中的单个内容寻址文件。
type FileEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Mode   uint32 `json:"mode"`
}

// InlineFile 允许通过 JSON 直接提交文本或 Base64 小文件内容。
type InlineFile struct {
	Path          string `json:"path"`
	Content       string `json:"content,omitempty"`
	ContentBase64 string `json:"content_base64,omitempty"`
	Mode          uint32 `json:"mode,omitempty"`
}

// Asset 是完整资产视图。
type Asset struct {
	ID             int64           `json:"-"`
	Kind           string          `json:"kind"`
	Slug           string          `json:"slug"`
	Title          string          `json:"title"`
	Summary        string          `json:"summary"`
	Tags           []string        `json:"tags"`
	Spec           json.RawMessage `json:"spec"`
	Files          []FileEntry     `json:"files"`
	Revision       int64           `json:"revision"`
	DeletedAt      *int64          `json:"deleted_at,omitempty"`
	CreatedAt      int64           `json:"created_at"`
	UpdatedAt      int64           `json:"updated_at"`
	UpdatedByEnvID string          `json:"updated_by_env_id,omitempty"`
	UpdatedByActor string          `json:"updated_by_actor,omitempty"`
}

// AssetSummary 是列表与总览接口返回的轻量资产摘要。
type AssetSummary struct {
	Kind           string   `json:"kind"`
	Slug           string   `json:"slug"`
	Title          string   `json:"title"`
	Summary        string   `json:"summary"`
	Tags           []string `json:"tags"`
	Hosts          []string `json:"hosts,omitempty"` // 仅多主机项目返回
	FileCount      int      `json:"file_count"`
	TotalBytes     int64    `json:"total_bytes"`
	Revision       int64    `json:"revision"`
	DeletedAt      *int64   `json:"deleted_at,omitempty"`
	ArchivedAt     *int64   `json:"archived_at,omitempty"` // 仅已归档项目返回
	UpdatedAt      int64    `json:"updated_at"`
	UpdatedByActor string   `json:"updated_by_actor,omitempty"`
}

// AssetRevision 是资产的某条历史版本快照。
type AssetRevision struct {
	Revision   int64           `json:"revision"`
	Title      string          `json:"title"`
	Summary    string          `json:"summary"`
	Tags       []string        `json:"tags"`
	Spec       json.RawMessage `json:"spec"`
	Files      []FileEntry     `json:"files"`
	Deleted    bool            `json:"deleted"`
	ChangeNote string          `json:"change_note"`
	Actor      string          `json:"actor"`
	EnvID      string          `json:"env_id,omitempty"`
	CreatedAt  int64           `json:"created_at"`
}

// Template 是授权模板。
type Template struct {
	ID            string   `json:"id"`
	Slug          string   `json:"slug"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	MatchAll      bool     `json:"match_all"`
	ProjectScoped bool     `json:"project_scoped"`
	IncludeTags   []string `json:"include_tags"`
	ExcludeTags   []string `json:"exclude_tags"`
	IsBuiltin     bool     `json:"is_builtin"`
	CreatedAt     int64    `json:"created_at"`
	UpdatedAt     int64    `json:"updated_at"`
}

// Environment 是已登记的 Agent 运行环境。
type Environment struct {
	ID                     string     `json:"id"`
	Name                   string     `json:"name"`
	Description            string     `json:"description"`
	TemplateID             string     `json:"template_id"`
	TemplateSlug           string     `json:"template_slug"`
	TemplateName           string     `json:"template_name"`
	Permission             string     `json:"permission"`
	ScopedProjects         []string   `json:"scoped_projects"`
	IncludeAssets          []AssetRef `json:"include_assets"`
	ExcludeAssets          []AssetRef `json:"exclude_assets"`
	TokenPrefix            string     `json:"token_prefix"`
	ExpiresAt              *int64     `json:"expires_at,omitempty"`
	RevokedAt              *int64     `json:"revoked_at,omitempty"`
	LastUsedAt             *int64     `json:"last_used_at,omitempty"`
	ExposedCredentialCount int        `json:"exposed_credential_count"`
	CreatedAt              int64      `json:"created_at"`
	UpdatedAt              int64      `json:"updated_at"`
}

// AuditEntry 是单条访问或变更审计日志。
type AuditEntry struct {
	ID        int64  `json:"id"`
	TS        int64  `json:"ts"`
	ActorType string `json:"actor_type"`
	EnvID     string `json:"env_id,omitempty"`
	EnvName   string `json:"env_name,omitempty"`
	Action    string `json:"action"`
	AssetKind string `json:"asset_kind,omitempty"`
	AssetSlug string `json:"asset_slug,omitempty"`
	Revision  int64  `json:"revision,omitempty"`
	Status    int    `json:"status"`
	RemoteIP  string `json:"remote_ip,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

// ExposedCredential 汇总某个环境曾读取过的凭据资产，供退役或泄露后轮换盘点。
type ExposedCredential struct {
	Slug         string   `json:"slug"`
	Title        string   `json:"title"`
	Tags         []string `json:"tags"`
	ReadCount    int64    `json:"read_count"`
	FirstReadAt  int64    `json:"first_read_at"`
	LastReadAt   int64    `json:"last_read_at"`
	LastRevision int64    `json:"last_revision"`
}
