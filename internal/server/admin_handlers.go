package server

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"assetroom/internal/config"
	"assetroom/internal/store"
)

type adminHandlerFunc func(w http.ResponseWriter, r *http.Request, sessionToken, ip string)

func (s *Server) withAdminAuth(next adminHandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg := s.cfgMgr.Current()
		ip := ClientIP(r, cfg.TrustedProxies)
		if !CheckOrigin(r, cfg.TrustedProxies, true) {
			writeError(w, http.StatusForbidden, "invalid_origin", "写请求缺少有效的 Origin 头或与当前站点不匹配")
			return
		}
		ck, err := r.Cookie(AdminCookieName)
		if err != nil || strings.TrimSpace(ck.Value) == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized", "请先使用管理员密码登录")
			return
		}
		ok, err := s.store.ValidateAdminSession(r.Context(), ck.Value)
		if err != nil || !ok {
			clearAdminCookie(w, r, cfg.TrustedProxies)
			limited, retry := s.limiter.RecordFailureAndCheck(ip)
			if limited {
				writeRateLimited(w, retry)
				return
			}
			writeError(w, http.StatusUnauthorized, "unauthorized", "管理员登录会话已失效，请重新登录")
			return
		}
		next(w, r, ck.Value, ip)
	}
}

func (s *Server) handleAdminLogin(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfgMgr.Current()
	ip := ClientIP(r, cfg.TrustedProxies)
	if !CheckOrigin(r, cfg.TrustedProxies, false) {
		writeError(w, http.StatusForbidden, "invalid_origin", "请求 Origin 与当前站点不匹配")
		return
	}
	if ok, retry := s.limiter.AllowAttempt(ip); !ok {
		writeRateLimited(w, retry)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeStoreError(w, err)
		return
	}
	if !config.VerifyPassword(cfg.AdminPasswordHash, req.Password) {
		limited, retry := s.limiter.RecordFailureAndCheck(ip)
		s.store.RecordAudit(r.Context(), store.AuditEntry{
			ActorType: "anon", Action: "admin_login_failed", Status: http.StatusUnauthorized, RemoteIP: ip,
		})
		if limited {
			writeRateLimited(w, retry)
			return
		}
		writeError(w, http.StatusUnauthorized, "unauthorized", "管理员密码错误")
		return
	}
	sessToken, err := s.store.CreateAdminSession(r.Context(), AdminSessionTTL)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	setAdminCookie(w, r, cfg.TrustedProxies, sessToken, int(AdminSessionTTL.Seconds()))
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", Action: "admin_login", Status: http.StatusOK, RemoteIP: ip,
	})
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true})
}

func (s *Server) handleAdminGetSession(w http.ResponseWriter, r *http.Request) {
	ck, err := r.Cookie(AdminCookieName)
	if err != nil || strings.TrimSpace(ck.Value) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		return
	}
	ok, err := s.store.ValidateAdminSession(r.Context(), ck.Value)
	if err != nil || !ok {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		return
	}
	cfg := s.cfgMgr.Current()
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"limits": map[string]any{
			"max_file_bytes":    cfg.MaxFileBytes,
			"max_archive_bytes": cfg.MaxArchiveBytes,
		},
	})
}

func (s *Server) handleAdminLogout(w http.ResponseWriter, r *http.Request, sessionToken, ip string) {
	_ = s.store.DeleteAdminSession(r.Context(), sessionToken)
	clearAdminCookie(w, r, s.cfgMgr.Current().TrustedProxies)
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", Action: "admin_logout", Status: http.StatusNoContent, RemoteIP: ip,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAdminUpdatePassword(w http.ResponseWriter, r *http.Request, sessionToken, ip string) {
	if ok, retry := s.limiter.AllowAttempt(ip); !ok {
		writeRateLimited(w, retry)
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeStoreError(w, err)
		return
	}
	err := s.cfgMgr.UpdateAdminPassword(req.CurrentPassword, req.NewPassword)
	if err != nil {
		if errors.Is(err, config.ErrCurrentPasswordMismatch) {
			limited, retry := s.limiter.RecordFailureAndCheck(ip)
			if limited {
				writeRateLimited(w, retry)
				return
			}
			writeError(w, http.StatusUnauthorized, "unauthorized", "当前管理员密码不正确")
			return
		}
		if errors.Is(err, config.ErrInvalidNewPassword) {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	_ = s.store.DeleteOtherAdminSessions(r.Context(), sessionToken)
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", Action: "admin_change_password", Status: http.StatusOK, RemoteIP: ip,
	})
	writeJSON(w, http.StatusOK, map[string]any{"updated": true})
}

func (s *Server) handleAdminMeta(w http.ResponseWriter, r *http.Request, _, _ string) {
	all, _, err := s.store.AdminListAssets(r.Context(), store.AssetFilter{})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	countsByKind := make(map[string]int)
	tagCounts := make(map[string]int)
	untaggedCount := 0
	type projectOption struct {
		Slug  string `json:"slug"`
		Title string `json:"title"`
	}
	var projects []projectOption

	for _, a := range all {
		countsByKind[a.Kind]++
		if len(a.Tags) == 0 {
			untaggedCount++
		}
		for _, t := range a.Tags {
			tagCounts[t]++
		}
		if a.Kind == string(store.KindProject) {
			projects = append(projects, projectOption{Slug: a.Slug, Title: a.Title})
		}
	}
	type tagStat struct {
		Tag   string `json:"tag"`
		Count int    `json:"count"`
	}
	tags := make([]tagStat, 0, len(tagCounts))
	for k, c := range tagCounts {
		tags = append(tags, tagStat{Tag: k, Count: c})
	}
	sort.Slice(tags, func(i, j int) bool {
		if tags[i].Count != tags[j].Count {
			return tags[i].Count > tags[j].Count
		}
		return tags[i].Tag < tags[j].Tag
	})
	if projects == nil {
		projects = []projectOption{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kinds":          store.AllKinds(),
		"total_assets":   len(all),
		"untagged_count": untaggedCount,
		"counts_by_kind": countsByKind,
		"tags":           tags,
		"projects":       projects,
	})
}

func parseIntDefault(s string, def int) int {
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	return v
}

func (s *Server) handleAdminListAssets(w http.ResponseWriter, r *http.Request, _, _ string) {
	q := r.URL.Query()
	limit := parseIntDefault(q.Get("limit"), 50)
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	offset := parseIntDefault(q.Get("offset"), 0)
	if offset < 0 {
		offset = 0
	}
	items, total, err := s.store.AdminListAssets(r.Context(), store.AssetFilter{
		Kinds:          parseCommaOrMulti(q["kind"]),
		Tags:           parseCommaOrMulti(q["tag"]),
		UntaggedOnly:   strings.EqualFold(q.Get("untagged"), "true") || q.Get("untagged") == "1",
		IncludeDeleted: strings.EqualFold(q.Get("include_deleted"), "true") || q.Get("include_deleted") == "1",
		Query:          q.Get("q"),
		Archived:       archivedParam(q.Get("archived")),
		Limit:          limit,
		Offset:         offset,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total":  total,
		"limit":  limit,
		"offset": offset,
		"assets": items,
	})
}

func (s *Server) handleAdminGetAsset(w http.ResponseWriter, r *http.Request, _, _ string) {
	asset, err := s.store.AdminGetAsset(r.Context(), r.PathValue("kind"), r.PathValue("slug"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, asset)
}

func (s *Server) handleAdminPutAsset(w http.ResponseWriter, r *http.Request, _, ip string) {
	kind := r.PathValue("kind")
	slug := r.PathValue("slug")
	var req putAssetReq
	if err := decodeJSONBody(r, &req); err != nil {
		writeStoreError(w, err)
		return
	}
	asset, created, err := s.store.AdminPutAsset(r.Context(), store.PutAssetInput{
		Kind:            kind,
		Slug:            slug,
		BaseRevision:    req.BaseRevision,
		Title:           req.Title,
		Summary:         req.Summary,
		Tags:            req.Tags,
		Spec:            req.Spec,
		KeepSpecIfEmpty: len(req.Spec) == 0,
		InlineFiles:     req.InlineFiles,
		ReplaceFiles:    req.ReplaceFiles,
		ChangeNote:      req.ChangeNote,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	status := http.StatusOK
	action := "admin_update_asset"
	if created {
		status = http.StatusCreated
		action = "admin_create_asset"
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", Action: action, AssetKind: asset.Kind, AssetSlug: asset.Slug,
		Revision: asset.Revision, Status: status, RemoteIP: ip, Detail: req.ChangeNote,
	})
	writeJSON(w, status, asset)
}

func (s *Server) handleAdminDeleteAsset(w http.ResponseWriter, r *http.Request, _, ip string) {
	kind := r.PathValue("kind")
	slug := r.PathValue("slug")
	var baseRev int64
	if qRev := strings.TrimSpace(r.URL.Query().Get("base_revision")); qRev != "" {
		baseRev, _ = strconv.ParseInt(qRev, 10, 64)
	}
	nextRev, err := s.store.AdminDeleteAsset(r.Context(), kind, slug, baseRev, r.URL.Query().Get("note"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", Action: "admin_delete_asset", AssetKind: strings.ToLower(kind), AssetSlug: strings.ToLower(slug),
		Revision: nextRev, Status: http.StatusOK, RemoteIP: ip,
	})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "revision": nextRev})
}

func (s *Server) handleAdminListRevisions(w http.ResponseWriter, r *http.Request, _, _ string) {
	revs, err := s.store.ListAssetRevisions(r.Context(), nil, r.PathValue("kind"), r.PathValue("slug"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revisions": revs})
}

func (s *Server) handleAdminGetRawFile(w http.ResponseWriter, r *http.Request, _, _ string) {
	_, _, _ = s.serveAssetRawFile(w, r, nil, r.PathValue("kind"), r.PathValue("slug"), r.PathValue("filepath"))
}

func (s *Server) handleAdminDownloadArchive(w http.ResponseWriter, r *http.Request, _, _ string) {
	_, _, _ = s.serveAssetArchive(w, r, nil, r.PathValue("kind"), r.PathValue("slug"))
}

func (s *Server) handleAdminUploadArchive(w http.ResponseWriter, r *http.Request, _, ip string) {
	defer r.Body.Close()
	kind := r.PathValue("kind")
	slug := r.PathValue("slug")
	in, err := parseArchiveUploadParams(r, kind, slug)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	asset, created, err := s.store.PutArchiveFromStream(r.Context(), nil, in, r.Body)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", Action: "admin_upload_archive", AssetKind: asset.Kind, AssetSlug: asset.Slug,
		Revision: asset.Revision, Status: status, RemoteIP: ip, Detail: in.ChangeNote,
	})
	writeJSON(w, status, asset)
}

func (s *Server) handleAdminUndeleteAsset(w http.ResponseWriter, r *http.Request, _, ip string) {
	var req struct {
		BaseRevision int64 `json:"base_revision"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeStoreError(w, err)
		return
	}
	asset, err := s.store.AdminUndeleteAsset(r.Context(), r.PathValue("kind"), r.PathValue("slug"), req.BaseRevision)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", Action: "admin_undelete_asset", AssetKind: asset.Kind, AssetSlug: asset.Slug,
		Revision: asset.Revision, Status: http.StatusOK, RemoteIP: ip,
	})
	writeJSON(w, http.StatusOK, asset)
}

func (s *Server) handleAdminRollbackAsset(w http.ResponseWriter, r *http.Request, _, ip string) {
	var req struct {
		TargetRevision int64  `json:"target_revision"`
		ChangeNote     string `json:"change_note"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeStoreError(w, err)
		return
	}
	if req.TargetRevision <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "target_revision 必须大于 0")
		return
	}
	asset, err := s.store.AdminRollbackAsset(r.Context(), r.PathValue("kind"), r.PathValue("slug"), req.TargetRevision, req.ChangeNote)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", Action: "admin_rollback_asset", AssetKind: asset.Kind, AssetSlug: asset.Slug,
		Revision: asset.Revision, Status: http.StatusOK, RemoteIP: ip,
		Detail: fmt.Sprintf("回滚至版本 %d", req.TargetRevision),
	})
	writeJSON(w, http.StatusOK, asset)
}

func (s *Server) handleAdminBatchTags(w http.ResponseWriter, r *http.Request, _, ip string) {
	var req struct {
		Assets     []store.AssetRef `json:"assets"`
		AddTags    []string         `json:"add_tags"`
		RemoveTags []string         `json:"remove_tags"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeStoreError(w, err)
		return
	}
	if len(req.Assets) == 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "请至少选择一条资产")
		return
	}
	changed, err := s.store.AdminBatchUpdateTags(r.Context(), req.Assets, req.AddTags, req.RemoveTags)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", Action: "admin_batch_tags", Status: http.StatusOK, RemoteIP: ip,
		Detail: fmt.Sprintf("批量更新 %d/%d 条资产标签", changed, len(req.Assets)),
	})
	writeJSON(w, http.StatusOK, map[string]any{"updated_count": changed})
}

func (s *Server) handleAdminListTemplates(w http.ResponseWriter, r *http.Request, _, _ string) {
	list, err := s.store.ListTemplates(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": list})
}

func (s *Server) handleAdminCreateTemplate(w http.ResponseWriter, r *http.Request, _, ip string) {
	var in store.TemplateInput
	if err := decodeJSONBody(r, &in); err != nil {
		writeStoreError(w, err)
		return
	}
	tmpl, err := s.store.CreateTemplate(r.Context(), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", Action: "create_template", Status: http.StatusCreated, RemoteIP: ip, Detail: tmpl.Slug,
	})
	writeJSON(w, http.StatusCreated, tmpl)
}

func (s *Server) handleAdminUpdateTemplate(w http.ResponseWriter, r *http.Request, _, ip string) {
	var in store.TemplateInput
	if err := decodeJSONBody(r, &in); err != nil {
		writeStoreError(w, err)
		return
	}
	tmpl, err := s.store.UpdateTemplate(r.Context(), r.PathValue("id"), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", Action: "update_template", Status: http.StatusOK, RemoteIP: ip, Detail: tmpl.Slug,
	})
	writeJSON(w, http.StatusOK, tmpl)
}

func (s *Server) handleAdminDeleteTemplate(w http.ResponseWriter, r *http.Request, _, ip string) {
	id := r.PathValue("id")
	if err := s.store.DeleteTemplate(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", Action: "delete_template", Status: http.StatusNoContent, RemoteIP: ip, Detail: id,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAdminListEnvironments(w http.ResponseWriter, r *http.Request, _, _ string) {
	list, err := s.store.ListEnvironments(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"environments": list})
}

func (s *Server) handleAdminPreviewEnvironment(w http.ResponseWriter, r *http.Request, _, _ string) {
	var in store.EnvironmentInput
	if err := decodeJSONBody(r, &in); err != nil {
		writeStoreError(w, err)
		return
	}
	prev, err := s.store.PreviewEnvironment(r.Context(), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prev)
}

func (s *Server) handleAdminGetEnvironment(w http.ResponseWriter, r *http.Request, _, _ string) {
	env, err := s.store.GetEnvironment(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, env)
}

func buildOnboardingPrompt(baseURL, token string, env store.Environment) string {
	targetHint := "当前环境可见的项目"
	if len(env.ScopedProjects) > 0 {
		targetHint = "项目 " + strings.Join(env.ScopedProjects, "、")
	}
	return fmt.Sprintf(
		"阅读 %s/guide ，使用环境变量 ASSETROOM_URL=%s 与 ASSETROOM_TOKEN=%s 下载 ar.py 查看当前可用资产，准备开始 %s 的工作。",
		baseURL, baseURL, token, targetHint,
	)
}

func (s *Server) handleAdminCreateEnvironment(w http.ResponseWriter, r *http.Request, _, ip string) {
	var in store.EnvironmentInput
	if err := decodeJSONBody(r, &in); err != nil {
		writeStoreError(w, err)
		return
	}
	env, plainToken, err := s.store.CreateEnvironment(r.Context(), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	base := effectiveBaseURL(r, s.cfgMgr.Current().TrustedProxies)
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", EnvID: env.ID, EnvName: env.Name,
		Action: "create_environment", Status: http.StatusCreated, RemoteIP: ip,
		Detail: fmt.Sprintf("template=%s perm=%s", env.TemplateSlug, env.Permission),
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"environment":       env,
		"token":             plainToken,
		"onboarding_prompt": buildOnboardingPrompt(base, plainToken, env),
	})
}

func (s *Server) handleAdminUpdateEnvironment(w http.ResponseWriter, r *http.Request, _, ip string) {
	var in store.EnvironmentInput
	if err := decodeJSONBody(r, &in); err != nil {
		writeStoreError(w, err)
		return
	}
	env, err := s.store.UpdateEnvironment(r.Context(), r.PathValue("id"), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", EnvID: env.ID, EnvName: env.Name,
		Action: "update_environment", Status: http.StatusOK, RemoteIP: ip,
		Detail: fmt.Sprintf("template=%s perm=%s", env.TemplateSlug, env.Permission),
	})
	writeJSON(w, http.StatusOK, env)
}

func (s *Server) handleAdminRotateEnvToken(w http.ResponseWriter, r *http.Request, _, ip string) {
	env, plainToken, err := s.store.RotateEnvironmentToken(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	base := effectiveBaseURL(r, s.cfgMgr.Current().TrustedProxies)
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", EnvID: env.ID, EnvName: env.Name,
		Action: "rotate_environment_token", Status: http.StatusOK, RemoteIP: ip,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"environment":       env,
		"token":             plainToken,
		"onboarding_prompt": buildOnboardingPrompt(base, plainToken, env),
	})
}

func (s *Server) handleAdminRevokeEnvironment(w http.ResponseWriter, r *http.Request, _, ip string) {
	env, err := s.store.RevokeEnvironment(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "admin", EnvID: env.ID, EnvName: env.Name,
		Action: "revoke_environment", Status: http.StatusOK, RemoteIP: ip,
	})
	writeJSON(w, http.StatusOK, env)
}

func (s *Server) handleAdminExposedCredentials(w http.ResponseWriter, r *http.Request, _, _ string) {
	list, err := s.store.ListExposedCredentials(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"credentials": list})
}

func (s *Server) handleAdminListAudit(w http.ResponseWriter, r *http.Request, _, _ string) {
	q := r.URL.Query()
	limit := parseIntDefault(q.Get("limit"), 100)
	offset := parseIntDefault(q.Get("offset"), 0)
	items, total, err := s.store.ListAuditLogs(r.Context(), store.AuditFilter{
		EnvID:     q.Get("env_id"),
		AssetKind: q.Get("asset_kind"),
		AssetSlug: q.Get("asset_slug"),
		Action:    q.Get("action"),
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total":  total,
		"limit":  limit,
		"offset": offset,
		"logs":   items,
	})
}
