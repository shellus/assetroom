package server

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"assetroom/internal/store"
)

type envHandlerFunc func(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, ip string)

func extractBearerToken(r *http.Request) string {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(hdr) > 7 && strings.EqualFold(hdr[:7], "Bearer ") {
		return strings.TrimSpace(hdr[7:])
	}
	return ""
}

func (s *Server) withEnvAuth(next envHandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg := s.cfgMgr.Current()
		ip := ClientIP(r, cfg.TrustedProxies)
		if !CheckOrigin(r, cfg.TrustedProxies, false) {
			writeError(w, http.StatusForbidden, "invalid_origin", "请求 Origin 头与当前站点不一致")
			return
		}
		tok := extractBearerToken(r)
		if tok == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized", "缺少 Authorization: Bearer <环境授权码>")
			return
		}
		// 先查高熵 SHA-256 令牌哈希：合法环境授权码直接放行，绝不被他人刷错凭证触发的 IP 限流误伤。
		auth, err := s.store.AuthenticateEnvToken(r.Context(), tok)
		if err != nil {
			// 超限后不再逐条落库，避免匿名请求无限增大审计表
			if limited, retry := s.limiter.RecordFailureAndCheck(ip); limited {
				writeRateLimited(w, retry)
				return
			}
			s.store.RecordAudit(r.Context(), store.AuditEntry{
				ActorType: "anon",
				Action:    "env_auth_failed",
				Status:    http.StatusUnauthorized,
				RemoteIP:  ip,
			})
			writeError(w, http.StatusUnauthorized, "unauthorized", "环境授权码无效、已撤销或已过期")
			return
		}
		next(w, r, auth, ip)
	}
}

func (s *Server) handleEnvWhoami(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, _ string) {
	cfg := s.cfgMgr.Current()
	writeJSON(w, http.StatusOK, map[string]any{
		"environment": map[string]any{
			"id":              auth.Env.ID,
			"name":            auth.Env.Name,
			"permission":      auth.Env.Permission,
			"template_slug":   auth.Env.TemplateSlug,
			"template_name":   auth.Env.TemplateName,
			"scoped_projects": auth.Env.ScopedProjects,
			"expires_at":      auth.Env.ExpiresAt,
		},
		"limits": map[string]any{
			"max_file_bytes":    cfg.MaxFileBytes,
			"max_archive_bytes": cfg.MaxArchiveBytes,
		},
	})
}

func (s *Server) handleEnvOverview(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, ip string) {
	items, err := s.store.EnvListAssets(r.Context(), auth, store.AssetFilter{})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
		Action: "overview", Status: http.StatusOK, RemoteIP: ip,
	})
	if strings.EqualFold(r.URL.Query().Get("format"), "md") {
		full := r.URL.Query().Get("full") == "1" || strings.EqualFold(r.URL.Query().Get("full"), "true")
		archived, err := s.store.EnvListAssets(r.Context(), auth, store.AssetFilter{Archived: store.ArchiveOnly})
		if err != nil {
			writeStoreError(w, err)
			return
		}
		md := store.FormatOverviewMarkdownWithOptions(auth.Env, items, len(archived), full)
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, md)
		return
	}
	cfg := s.cfgMgr.Current()
	writeJSON(w, http.StatusOK, map[string]any{
		"environment": map[string]any{
			"id":              auth.Env.ID,
			"name":            auth.Env.Name,
			"permission":      auth.Env.Permission,
			"template_slug":   auth.Env.TemplateSlug,
			"template_name":   auth.Env.TemplateName,
			"scoped_projects": auth.Env.ScopedProjects,
		},
		"limits": map[string]any{
			"max_file_bytes":    cfg.MaxFileBytes,
			"max_archive_bytes": cfg.MaxArchiveBytes,
		},
		"assets": items,
	})
}

func parseCommaOrMulti(vals []string) []string {
	var out []string
	for _, v := range vals {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func archivedParam(v string) store.ArchiveFilter {
	if v == "1" || strings.EqualFold(v, "true") {
		return store.ArchiveOnly
	}
	return store.ArchiveExclude
}

func (s *Server) handleEnvListAssets(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, ip string) {
	q := r.URL.Query()
	items, err := s.store.EnvListAssets(r.Context(), auth, store.AssetFilter{
		Kinds:    parseCommaOrMulti(q["kind"]),
		Tags:     parseCommaOrMulti(q["tag"]),
		Query:    q.Get("q"),
		Archived: archivedParam(q.Get("archived")),
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
		Action: "list_assets", Status: http.StatusOK, RemoteIP: ip,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"total":  len(items),
		"assets": items,
	})
}

func (s *Server) handleEnvExportHosts(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, ip string) {
	data, err := s.store.EnvExportHostsYAML(r.Context(), auth)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
		Action: "export_hosts", AssetKind: "host", Status: http.StatusOK, RemoteIP: ip,
	})
	w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleEnvExportProjects(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, ip string) {
	data, err := s.store.EnvExportProjectsYAML(r.Context(), auth)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
		Action: "export_projects", AssetKind: "project", Status: http.StatusOK, RemoteIP: ip,
	})
	w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleEnvGetAsset(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, ip string) {
	kind := r.PathValue("kind")
	slug := r.PathValue("slug")
	asset, err := s.store.EnvGetAsset(r.Context(), auth, kind, slug)
	if err != nil {
		status := writeStoreError(w, err)
		s.store.RecordAudit(r.Context(), store.AuditEntry{
			ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
			Action: "read_asset", AssetKind: strings.ToLower(kind), AssetSlug: strings.ToLower(slug),
			Status: status, RemoteIP: ip,
		})
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
		Action: "read_asset", AssetKind: asset.Kind, AssetSlug: asset.Slug,
		Revision: asset.Revision, Status: http.StatusOK, RemoteIP: ip,
	})
	writeJSON(w, http.StatusOK, asset)
}

type putAssetReq struct {
	BaseRevision int64              `json:"base_revision"`
	Title        string             `json:"title"`
	Summary      *string            `json:"summary"`
	Tags         []string           `json:"tags"`
	Spec         json.RawMessage    `json:"spec"`
	InlineFiles  []store.InlineFile `json:"inline_files"`
	ReplaceFiles bool               `json:"replace_files"`
	ChangeNote   string             `json:"change_note"`
}

func (s *Server) handleEnvPutAsset(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, ip string) {
	kind := r.PathValue("kind")
	slug := r.PathValue("slug")
	var req putAssetReq
	if err := decodeJSONBody(r, &req); err != nil {
		status := writeStoreError(w, err)
		s.store.RecordAudit(r.Context(), store.AuditEntry{
			ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
			Action: "write_asset", AssetKind: strings.ToLower(kind), AssetSlug: strings.ToLower(slug),
			Status: status, RemoteIP: ip,
		})
		return
	}
	asset, created, err := s.store.EnvPutAsset(r.Context(), auth, store.PutAssetInput{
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
		status := writeStoreError(w, err)
		s.store.RecordAudit(r.Context(), store.AuditEntry{
			ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
			Action: "write_asset", AssetKind: strings.ToLower(kind), AssetSlug: strings.ToLower(slug),
			Status: status, RemoteIP: ip, Detail: err.Error(),
		})
		return
	}
	status := http.StatusOK
	action := "update_asset"
	if created {
		status = http.StatusCreated
		action = "create_asset"
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
		Action: action, AssetKind: asset.Kind, AssetSlug: asset.Slug,
		Revision: asset.Revision, Status: status, RemoteIP: ip, Detail: req.ChangeNote,
	})
	writeJSON(w, status, asset)
}

func parseDeleteInput(r *http.Request) (int64, string, error) {
	var baseRev int64
	note := r.URL.Query().Get("note")
	if qRev := strings.TrimSpace(r.URL.Query().Get("base_revision")); qRev != "" {
		v, err := strconv.ParseInt(qRev, 10, 64)
		if err != nil || v <= 0 {
			return 0, "", store.WrapBadRequest("base_revision 必须为正整数")
		}
		baseRev = v
	}
	if r.ContentLength != 0 && r.Body != nil {
		var body struct {
			BaseRevision *int64 `json:"base_revision"`
			ChangeNote   string `json:"change_note"`
		}
		data, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if len(strings.TrimSpace(string(data))) > 0 {
			if err := json.Unmarshal(data, &body); err != nil {
				return 0, "", store.WrapBadRequest("JSON 解析失败")
			}
			if body.BaseRevision != nil {
				if *body.BaseRevision <= 0 {
					return 0, "", store.WrapBadRequest("base_revision 必须为正整数")
				}
				baseRev = *body.BaseRevision
			}
			if body.ChangeNote != "" {
				note = body.ChangeNote
			}
		}
	}
	if baseRev <= 0 {
		return 0, "", store.WrapBadRequest("删除操作必须提供当前 base_revision")
	}
	return baseRev, note, nil
}

func (s *Server) handleEnvDeleteAsset(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, ip string) {
	kind := r.PathValue("kind")
	slug := r.PathValue("slug")
	baseRev, note, err := parseDeleteInput(r)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	nextRev, err := s.store.EnvDeleteAsset(r.Context(), auth, kind, slug, baseRev, note)
	if err != nil {
		status := writeStoreError(w, err)
		s.store.RecordAudit(r.Context(), store.AuditEntry{
			ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
			Action: "delete_asset", AssetKind: strings.ToLower(kind), AssetSlug: strings.ToLower(slug),
			Status: status, RemoteIP: ip, Detail: err.Error(),
		})
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
		Action: "delete_asset", AssetKind: strings.ToLower(kind), AssetSlug: strings.ToLower(slug),
		Revision: nextRev, Status: http.StatusOK, RemoteIP: ip, Detail: note,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":  true,
		"revision": nextRev,
	})
}

func (s *Server) handleEnvListRevisions(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, ip string) {
	revs, err := s.store.ListAssetRevisions(r.Context(), auth, r.PathValue("kind"), r.PathValue("slug"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	// 过滤掉曾带有当前环境不可见标签的历史版本
	visible := make([]store.AssetRevision, 0, len(revs))
	for _, rev := range revs {
		if auth.IsVisible(r.PathValue("kind"), r.PathValue("slug"), rev.Tags) {
			visible = append(visible, rev)
		}
	}
	// 历史版本含完整 spec，凭据的旧值同样计入“已接触凭据”
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
		Action: "read_revisions", AssetKind: strings.ToLower(r.PathValue("kind")), AssetSlug: strings.ToLower(r.PathValue("slug")),
		Status: http.StatusOK, RemoteIP: ip,
	})
	writeJSON(w, http.StatusOK, map[string]any{"revisions": visible})
}

func (s *Server) handleEnvGetRevision(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, ip string) {
	kind := r.PathValue("kind")
	slug := r.PathValue("slug")
	revNum, err := strconv.ParseInt(r.PathValue("rev"), 10, 64)
	if err != nil || revNum <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "无效的版本号")
		return
	}
	rev, err := s.store.GetAssetRevision(r.Context(), auth, kind, slug, revNum)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
		Action: "read_revision", AssetKind: strings.ToLower(kind), AssetSlug: strings.ToLower(slug),
		Revision: rev.Revision, Status: http.StatusOK, RemoteIP: ip,
	})
	writeJSON(w, http.StatusOK, rev)
}

func (s *Server) serveAssetRawFile(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, kind, slug, filePath string) (int64, int, error) {
	filePath = strings.TrimPrefix(strings.ReplaceAll(filePath, "\\", "/"), "/")
	var files []store.FileEntry
	var revision int64
	if qRev := strings.TrimSpace(r.URL.Query().Get("rev")); qRev != "" {
		revNum, err := strconv.ParseInt(qRev, 10, 64)
		if err != nil || revNum <= 0 {
			return 0, writeStoreError(w, store.WrapBadRequest("rev 参数无效")), store.ErrBadRequest
		}
		snap, err := s.store.GetAssetRevision(r.Context(), auth, kind, slug, revNum)
		if err != nil {
			return 0, writeStoreError(w, err), err
		}
		files = snap.Files
		revision = snap.Revision
	} else if auth != nil {
		a, err := s.store.EnvGetAsset(r.Context(), auth, kind, slug)
		if err != nil {
			return 0, writeStoreError(w, err), err
		}
		files = a.Files
		revision = a.Revision
	} else {
		a, err := s.store.AdminGetAsset(r.Context(), kind, slug)
		if err != nil {
			return 0, writeStoreError(w, err), err
		}
		files = a.Files
		revision = a.Revision
	}

	var target *store.FileEntry
	for i := range files {
		if files[i].Path == filePath {
			target = &files[i]
			break
		}
	}
	if target == nil {
		return revision, writeStoreError(w, store.ErrNotFound), store.ErrNotFound
	}
	f, size, err := s.store.Blobs().Open(target.SHA256)
	if err != nil {
		return revision, writeStoreError(w, err), err
	}
	defer f.Close()

	ct := mime.TypeByExtension(path.Ext(target.Path))
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	// 文件内容由环境端上传，与管理后台同源；沙箱化以阻止其中的脚本借管理员会话执行
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("X-Assetroom-Revision", strconv.FormatInt(revision, 10))
	w.Header().Set("X-Assetroom-SHA256", target.SHA256)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
	return revision, http.StatusOK, nil
}

func (s *Server) handleEnvGetRawFile(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, ip string) {
	kind := r.PathValue("kind")
	slug := r.PathValue("slug")
	fp := r.PathValue("filepath")
	rev, status, _ := s.serveAssetRawFile(w, r, auth, kind, slug, fp)
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
		Action: "read_raw_file", AssetKind: strings.ToLower(kind), AssetSlug: strings.ToLower(slug),
		Revision: rev, Status: status, RemoteIP: ip, Detail: fp,
	})
}

func (s *Server) serveAssetArchive(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, kind, slug string) (int64, int, error) {
	var files []store.FileEntry
	var revision int64
	var updatedAt int64
	if qRev := strings.TrimSpace(r.URL.Query().Get("rev")); qRev != "" {
		revNum, err := strconv.ParseInt(qRev, 10, 64)
		if err != nil || revNum <= 0 {
			return 0, writeStoreError(w, store.WrapBadRequest("rev 参数无效")), store.ErrBadRequest
		}
		snap, err := s.store.GetAssetRevision(r.Context(), auth, kind, slug, revNum)
		if err != nil {
			return 0, writeStoreError(w, err), err
		}
		files = snap.Files
		revision = snap.Revision
		updatedAt = snap.CreatedAt
	} else if auth != nil {
		a, err := s.store.EnvGetAsset(r.Context(), auth, kind, slug)
		if err != nil {
			return 0, writeStoreError(w, err), err
		}
		files = a.Files
		revision = a.Revision
		updatedAt = a.UpdatedAt
	} else {
		a, err := s.store.AdminGetAsset(r.Context(), kind, slug)
		if err != nil {
			return 0, writeStoreError(w, err), err
		}
		files = a.Files
		revision = a.Revision
		updatedAt = a.UpdatedAt
	}
	if len(files) == 0 {
		return revision, writeStoreError(w, store.WrapBadRequest("该资产不包含可下载的文件树")), store.ErrBadRequest
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ToLower(slug)+`.tar.gz"`)
	w.Header().Set("X-Assetroom-Revision", strconv.FormatInt(revision, 10))
	w.WriteHeader(http.StatusOK)
	_ = s.store.Blobs().WriteArchiveTarGz(w, files, time.UnixMilli(updatedAt))
	return revision, http.StatusOK, nil
}

func (s *Server) handleEnvDownloadArchive(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, ip string) {
	kind := r.PathValue("kind")
	slug := r.PathValue("slug")
	rev, status, _ := s.serveAssetArchive(w, r, auth, kind, slug)
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
		Action: "read_archive", AssetKind: strings.ToLower(kind), AssetSlug: strings.ToLower(slug),
		Revision: rev, Status: status, RemoteIP: ip,
	})
}

func parseArchiveUploadParams(r *http.Request, kind, slug string) (store.PutAssetInput, error) {
	q := r.URL.Query()
	revStr := strings.TrimSpace(q.Get("base_revision"))
	if revStr == "" {
		revStr = strings.TrimSpace(r.Header.Get("X-Assetroom-Base-Revision"))
	}
	if revStr == "" {
		return store.PutAssetInput{}, store.WrapBadRequest("缺少 base_revision 查询参数（新建资产传 0，更新传当前 revision）")
	}
	baseRev, err := strconv.ParseInt(revStr, 10, 64)
	if err != nil || baseRev < 0 {
		return store.PutAssetInput{}, store.WrapBadRequest("base_revision 必须为非负整数")
	}
	var summaryPtr *string
	if q.Has("summary") {
		v := q.Get("summary")
		summaryPtr = &v
	}
	var tags []string
	if rawTags := strings.TrimSpace(q.Get("tags")); rawTags != "" {
		tags = parseCommaOrMulti([]string{rawTags})
	}
	return store.PutAssetInput{
		Kind:         kind,
		Slug:         slug,
		BaseRevision: baseRev,
		Title:        q.Get("title"),
		Summary:      summaryPtr,
		Tags:         tags,
		ChangeNote:   q.Get("note"),
	}, nil
}

func (s *Server) handleEnvUploadArchive(w http.ResponseWriter, r *http.Request, auth *store.EnvAuthContext, ip string) {
	defer r.Body.Close()
	kind := r.PathValue("kind")
	slug := r.PathValue("slug")
	in, err := parseArchiveUploadParams(r, kind, slug)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	asset, created, err := s.store.PutArchiveFromStream(r.Context(), auth, in, r.Body)
	if err != nil {
		status := writeStoreError(w, err)
		s.store.RecordAudit(r.Context(), store.AuditEntry{
			ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
			Action: "upload_archive", AssetKind: strings.ToLower(kind), AssetSlug: strings.ToLower(slug),
			Status: status, RemoteIP: ip, Detail: err.Error(),
		})
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	s.store.RecordAudit(r.Context(), store.AuditEntry{
		ActorType: "env", EnvID: auth.Env.ID, EnvName: auth.Env.Name,
		Action: "upload_archive", AssetKind: asset.Kind, AssetSlug: asset.Slug,
		Revision: asset.Revision, Status: status, RemoteIP: ip, Detail: in.ChangeNote,
	})
	writeJSON(w, status, asset)
}
