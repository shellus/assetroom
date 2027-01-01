package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"assetroom/internal/bootstrap"
	"assetroom/internal/config"
	"assetroom/internal/store"
	"assetroom/web"
)

const maxJSONBodyBytes = 4 << 20 // 4 MiB JSON 请求体上限

// Options 配置 HTTP Server。
type Options struct {
	Config      *config.Manager
	Store       *store.Store
	WebFS       fs.FS
	Now         func() time.Time
	BuildCommit string
	BuildTime   string
}

// Server 是 assetroom HTTP 服务实例。
type Server struct {
	cfgMgr      *config.Manager
	store       *store.Store
	limiter     *RateLimiter
	webFS       fs.FS
	now         func() time.Time
	buildCommit string
	buildTime   string
	mux         *http.ServeMux
}

func New(opts Options) (*Server, error) {
	if opts.Config == nil || opts.Store == nil {
		return nil, errors.New("server: Config 与 Store 不能为空")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	webFS := opts.WebFS
	if webFS == nil {
		sub, err := fs.Sub(web.DistFS, "dist")
		if err != nil {
			return nil, err
		}
		webFS = sub
	}
	commit := strings.TrimSpace(opts.BuildCommit)
	if commit == "" {
		commit = "dev"
	}
	s := &Server{
		cfgMgr:      opts.Config,
		store:       opts.Store,
		limiter:     NewRateLimiter(nowFn),
		webFS:       webFS,
		now:         nowFn,
		buildCommit: commit,
		buildTime:   strings.TrimSpace(opts.BuildTime),
		mux:         http.NewServeMux(),
	}
	s.registerRoutes()
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "same-origin")
	if strings.HasPrefix(r.URL.Path, "/api/") {
		// 响应可能含凭据明文，禁止浏览器与中间代理缓存
		w.Header().Set("Cache-Control", "no-store")
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) registerRoutes() {
	// 1. 公开引导与健康检查（免鉴权，不含任何私有资产数据）
	s.mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	s.mux.HandleFunc("GET /guide", s.handleGuide)
	s.mux.HandleFunc("GET /README.md", s.handleGuide)
	s.mux.HandleFunc("GET /ar.py", s.handleArPy)

	// 2. 环境端接口（Bearer 环境授权码）
	s.mux.HandleFunc("GET /api/v1/whoami", s.withEnvAuth(s.handleEnvWhoami))
	s.mux.HandleFunc("GET /api/v1/overview", s.withEnvAuth(s.handleEnvOverview))
	s.mux.HandleFunc("GET /api/v1/assets", s.withEnvAuth(s.handleEnvListAssets))
	s.mux.HandleFunc("GET /api/v1/export/hosts.yaml", s.withEnvAuth(s.handleEnvExportHosts))
	s.mux.HandleFunc("GET /api/v1/export/projects.yaml", s.withEnvAuth(s.handleEnvExportProjects))

	s.mux.HandleFunc("GET /api/v1/assets/{kind}/{slug}", s.withEnvAuth(s.handleEnvGetAsset))
	s.mux.HandleFunc("PUT /api/v1/assets/{kind}/{slug}", s.withEnvAuth(s.handleEnvPutAsset))
	s.mux.HandleFunc("POST /api/v1/assets/{kind}/{slug}", s.withEnvAuth(s.handleEnvPutAsset))
	s.mux.HandleFunc("DELETE /api/v1/assets/{kind}/{slug}", s.withEnvAuth(s.handleEnvDeleteAsset))
	s.mux.HandleFunc("POST /api/v1/assets/{kind}/{slug}/delete", s.withEnvAuth(s.handleEnvDeleteAsset))

	s.mux.HandleFunc("GET /api/v1/assets/{kind}/{slug}/revisions", s.withEnvAuth(s.handleEnvListRevisions))
	s.mux.HandleFunc("GET /api/v1/assets/{kind}/{slug}/revisions/{rev}", s.withEnvAuth(s.handleEnvGetRevision))
	s.mux.HandleFunc("GET /api/v1/assets/{kind}/{slug}/raw/{filepath...}", s.withEnvAuth(s.handleEnvGetRawFile))
	s.mux.HandleFunc("GET /api/v1/assets/{kind}/{slug}/archive.tar.gz", s.withEnvAuth(s.handleEnvDownloadArchive))
	s.mux.HandleFunc("POST /api/v1/assets/{kind}/{slug}/archive.tar.gz", s.withEnvAuth(s.handleEnvUploadArchive))
	s.mux.HandleFunc("PUT /api/v1/assets/{kind}/{slug}/archive.tar.gz", s.withEnvAuth(s.handleEnvUploadArchive))

	// 3. 管理后台接口（管理员会话 Cookie + Origin 校验）
	s.mux.HandleFunc("POST /api/v1/admin/session", s.handleAdminLogin)
	s.mux.HandleFunc("GET /api/v1/admin/session", s.handleAdminGetSession)
	s.mux.HandleFunc("DELETE /api/v1/admin/session", s.withAdminAuth(s.handleAdminLogout))
	s.mux.HandleFunc("PUT /api/v1/admin/password", s.withAdminAuth(s.handleAdminUpdatePassword))
	s.mux.HandleFunc("POST /api/v1/admin/password", s.withAdminAuth(s.handleAdminUpdatePassword))

	s.mux.HandleFunc("GET /api/v1/admin/meta", s.withAdminAuth(s.handleAdminMeta))
	s.mux.HandleFunc("GET /api/v1/admin/assets", s.withAdminAuth(s.handleAdminListAssets))
	s.mux.HandleFunc("POST /api/v1/admin/assets/batch-tags", s.withAdminAuth(s.handleAdminBatchTags))
	s.mux.HandleFunc("GET /api/v1/admin/assets/{kind}/{slug}", s.withAdminAuth(s.handleAdminGetAsset))
	s.mux.HandleFunc("PUT /api/v1/admin/assets/{kind}/{slug}", s.withAdminAuth(s.handleAdminPutAsset))
	s.mux.HandleFunc("POST /api/v1/admin/assets/{kind}/{slug}", s.withAdminAuth(s.handleAdminPutAsset))
	s.mux.HandleFunc("DELETE /api/v1/admin/assets/{kind}/{slug}", s.withAdminAuth(s.handleAdminDeleteAsset))
	s.mux.HandleFunc("GET /api/v1/admin/assets/{kind}/{slug}/revisions", s.withAdminAuth(s.handleAdminListRevisions))
	s.mux.HandleFunc("GET /api/v1/admin/assets/{kind}/{slug}/raw/{filepath...}", s.withAdminAuth(s.handleAdminGetRawFile))
	s.mux.HandleFunc("GET /api/v1/admin/assets/{kind}/{slug}/archive.tar.gz", s.withAdminAuth(s.handleAdminDownloadArchive))
	s.mux.HandleFunc("POST /api/v1/admin/assets/{kind}/{slug}/archive.tar.gz", s.withAdminAuth(s.handleAdminUploadArchive))
	s.mux.HandleFunc("POST /api/v1/admin/assets/{kind}/{slug}/undelete", s.withAdminAuth(s.handleAdminUndeleteAsset))
	s.mux.HandleFunc("POST /api/v1/admin/assets/{kind}/{slug}/rollback", s.withAdminAuth(s.handleAdminRollbackAsset))

	s.mux.HandleFunc("GET /api/v1/admin/templates", s.withAdminAuth(s.handleAdminListTemplates))
	s.mux.HandleFunc("POST /api/v1/admin/templates", s.withAdminAuth(s.handleAdminCreateTemplate))
	s.mux.HandleFunc("PUT /api/v1/admin/templates/{id}", s.withAdminAuth(s.handleAdminUpdateTemplate))
	s.mux.HandleFunc("DELETE /api/v1/admin/templates/{id}", s.withAdminAuth(s.handleAdminDeleteTemplate))

	s.mux.HandleFunc("GET /api/v1/admin/environments", s.withAdminAuth(s.handleAdminListEnvironments))
	s.mux.HandleFunc("POST /api/v1/admin/environments/preview", s.withAdminAuth(s.handleAdminPreviewEnvironment))
	s.mux.HandleFunc("GET /api/v1/admin/environments/{id}", s.withAdminAuth(s.handleAdminGetEnvironment))
	s.mux.HandleFunc("POST /api/v1/admin/environments", s.withAdminAuth(s.handleAdminCreateEnvironment))
	s.mux.HandleFunc("PUT /api/v1/admin/environments/{id}", s.withAdminAuth(s.handleAdminUpdateEnvironment))
	s.mux.HandleFunc("POST /api/v1/admin/environments/{id}/rotate-token", s.withAdminAuth(s.handleAdminRotateEnvToken))
	s.mux.HandleFunc("POST /api/v1/admin/environments/{id}/revoke", s.withAdminAuth(s.handleAdminRevokeEnvironment))
	s.mux.HandleFunc("GET /api/v1/admin/environments/{id}/exposed-credentials", s.withAdminAuth(s.handleAdminExposedCredentials))

	s.mux.HandleFunc("GET /api/v1/admin/audit", s.withAdminAuth(s.handleAdminListAudit))

	s.mux.HandleFunc("GET /api/v1/admin/map", s.withAdminAuth(s.handleAdminMap))
	s.mux.HandleFunc("PUT /api/v1/admin/map/positions", s.withAdminAuth(s.handleAdminSaveMapPositions))
	s.mux.HandleFunc("DELETE /api/v1/admin/map/positions", s.withAdminAuth(s.handleAdminResetMapPositions))

	// 4. Web 管理后台静态资源与 SPA 路由兜底
	s.mux.HandleFunc("/", s.handleSPA)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	payload := map[string]any{
		"status":      "ok",
		"commit":      s.buildCommit,
		"server_time": s.now().UTC().UnixMilli(),
	}
	if s.buildTime != "" {
		payload["built_at"] = s.buildTime
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleGuide(w http.ResponseWriter, r *http.Request) {
	base := effectiveBaseURL(r, s.cfgMgr.Current().TrustedProxies)
	content := strings.ReplaceAll(bootstrap.GuideMarkdown, "{{BASE_URL}}", base)
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, content)
}

func (s *Server) handleArPy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/x-python; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="ar.py"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(bootstrap.ArPythonScript)
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, http.StatusNotFound, "not_found", "接口不存在")
		return
	}
	clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if clean == "" {
		clean = "index.html"
	}
	if f, err := s.webFS.Open(clean); err == nil {
		stat, serr := f.Stat()
		_ = f.Close()
		if serr == nil && !stat.IsDir() {
			s.serveEmbeddedFile(w, r, clean)
			return
		}
	}
	// SPA 前端路由回退至 index.html
	if _, err := fs.Stat(s.webFS, "index.html"); err == nil {
		s.serveEmbeddedFile(w, r, "index.html")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "assetroom server is running. Agent guide: /guide\n")
}

func (s *Server) serveEmbeddedFile(w http.ResponseWriter, r *http.Request, relPath string) {
	data, err := fs.ReadFile(s.webFS, relPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ext := path.Ext(relPath)
	ct := mime.TypeByExtension(ext)
	if ct == "" {
		switch ext {
		case ".js", ".mjs":
			ct = "application/javascript; charset=utf-8"
		case ".css":
			ct = "text/css; charset=utf-8"
		case ".svg":
			ct = "image/svg+xml"
		default:
			ct = "application/octet-stream"
		}
	}
	w.Header().Set("Content-Type", ct)
	if strings.HasPrefix(relPath, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// ============================================================================
// Common JSON & Error Mapping Helpers
// ============================================================================

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"code":    code,
		"message": message,
	})
}

func writeRateLimited(w http.ResponseWriter, retryAfter time.Duration) {
	secs := int(math.Ceil(retryAfter.Seconds()))
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeError(w, http.StatusTooManyRequests, "rate_limited", "鉴权失败次数过多，请稍后重试")
}

func writeStoreError(w http.ResponseWriter, err error) int {
	var revErr *store.RevisionConflictError
	if errors.As(err, &revErr) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":             "revision_conflict",
			"message":          revErr.Error(),
			"current_revision": revErr.CurrentRevision,
		})
		return http.StatusConflict
	}
	switch {
	case errors.Is(err, store.ErrVisibilityLost):
		writeError(w, http.StatusBadRequest, "visibility_lost", "写入后的标签集合会导致当前环境自身失去可见性，请补充匹配当前模板的标签")
		return http.StatusBadRequest
	case errors.Is(err, store.ErrBadRequest):
		msg := strings.TrimPrefix(err.Error(), "bad_request: ")
		writeError(w, http.StatusBadRequest, "bad_request", msg)
		return http.StatusBadRequest
	case errors.Is(err, store.ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, "unauthorized", "环境授权码无效、已撤销或已过期")
		return http.StatusUnauthorized
	case errors.Is(err, store.ErrReadOnly):
		writeError(w, http.StatusForbidden, "read_only_environment", "当前环境为只读权限，禁止写入或删除资产")
		return http.StatusForbidden
	case errors.Is(err, store.ErrSharedReadOnly):
		writeError(w, http.StatusForbidden, "shared_asset_read_only", "单项目环境不能修改技能、全局指令或通用资产；确有需要时由管理员在该环境中单独放行此资产")
		return http.StatusForbidden
	case errors.Is(err, store.ErrScopeRefForbidden):
		writeError(w, http.StatusForbidden, "scope_ref_forbidden", "项目新增的主机、部署包或 deploys 关系引用了当前环境不可见的资产，请由管理员在后台修改")
		return http.StatusForbidden
	case errors.Is(err, store.ErrSensitiveTagRestricted):
		writeError(w, http.StatusForbidden, "sensitive_tag_restricted", "当前环境的授权模板不含敏感资产，禁止新增或移除 sensitive 标签")
		return http.StatusForbidden
	case errors.Is(err, store.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "无权访问或修改该资产")
		return http.StatusForbidden
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "目标资源不存在")
		return http.StatusNotFound
	case errors.Is(err, store.ErrAlreadyExists):
		writeError(w, http.StatusConflict, "already_exists", "同名资源已存在（更新已有资产请传入当前 base_revision）")
		return http.StatusConflict
	case errors.Is(err, store.ErrInUse):
		writeError(w, http.StatusConflict, "conflict", "该授权模板正被环境使用，无法删除")
		return http.StatusConflict
	case errors.Is(err, store.ErrPayloadTooLarge):
		msg := strings.TrimPrefix(err.Error(), "payload_too_large: ")
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", msg)
		return http.StatusRequestEntityTooLarge
	default:
		log.Printf("内部错误: %v", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "服务端内部错误，详情见服务端日志")
		return http.StatusInternalServerError
	}
}

func decodeJSONBody(r *http.Request, dst any) error {
	defer r.Body.Close()
	lr := &io.LimitedReader{R: r.Body, N: maxJSONBodyBytes + 1}
	data, err := io.ReadAll(lr)
	if err != nil {
		return store.WrapBadRequest("读取请求体失败")
	}
	if int64(len(data)) > maxJSONBodyBytes {
		return fmt.Errorf("%w: JSON 请求体超过 %d 字节上限", store.ErrPayloadTooLarge, maxJSONBodyBytes)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return store.WrapBadRequest("请求体不能为空")
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	if err := dec.Decode(dst); err != nil {
		return store.WrapBadRequest("JSON 解析失败")
	}
	return nil
}
