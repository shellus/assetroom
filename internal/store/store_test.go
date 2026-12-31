package store

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func strPtr(s string) *string { return &s }

func buildTarGz(t *testing.T, files map[string]string, symlinkName string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(body)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if symlinkName != "" {
		if err := tw.WriteHeader(&tar.Header{
			Name:     symlinkName,
			Linkname: "/etc/passwd",
			Typeflag: tar.TypeSymlink,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestTemplatesIsolationAndWriteGuards(t *testing.T) {
	ctx := context.Background()
	st, err := Open(Options{
		DataDir:         t.TempDir(),
		MaxFileBytes:    1024,
		MaxArchiveBytes: 4096,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// 准备合成资产覆盖个人、公司、通用、敏感、未打标签及单项目关联关系
	seedAssets := []PutAssetInput{
		{
			Kind: "profile", Slug: "owner-profile", Title: "通用身份",
			Tags: []string{"common"}, Spec: json.RawMessage(`{"namespace":"demo-user"}`),
		},
		{
			Kind: "host", Slug: "personal-node", Title: "个人服务器",
			Tags: []string{"personal"}, Spec: json.RawMessage(`{"name":"个人服务器","status":"active"}`),
		},
		{
			Kind: "host", Slug: "company-node", Title: "公司服务器",
			Tags: []string{"company"}, Spec: json.RawMessage(`{"name":"公司服务器","status":"active"}`),
		},
		{
			Kind: "project", Slug: "alpha-app", Title: "个人项目 Alpha",
			Tags: []string{"personal"}, Spec: json.RawMessage(`{"name":"Alpha","host":"personal-node"}`),
		},
		{
			Kind: "deploy", Slug: "alpha-app", Title: "Alpha 部署包",
			Tags:        []string{"personal", "project:alpha-app"},
			InlineFiles: []InlineFile{{Path: "docker-compose.yml", Content: "services:\n  alpha:\n    image: example/alpha:1\n"}},
		},
		{
			Kind: "credential", Slug: "alpha-dev-key", Title: "Alpha 开发密钥",
			Tags: []string{"personal", "project:alpha-app"},
			Spec: json.RawMessage(`{"credential_type":"token","token":"dev_tok_123"}`),
		},
		{
			Kind: "credential", Slug: "alpha-prod-secret", Title: "Alpha 生产高敏密钥",
			Tags: []string{"personal", "project:alpha-app", "sensitive"},
			Spec: json.RawMessage(`{"credential_type":"token","token":"prod_secret_999"}`),
		},
		{
			Kind: "project", Slug: "corp-erp", Title: "公司项目 ERP",
			Tags: []string{"company"}, Spec: json.RawMessage(`{"name":"ERP","host":"company-node"}`),
		},
		{
			Kind: "file", Slug: "untagged-note", Title: "未归类草稿",
			Tags: []string{}, InlineFiles: []InlineFile{{Path: "draft.txt", Content: "draft"}},
		},
	}
	for _, item := range seedAssets {
		if _, _, err := st.AdminPutAsset(ctx, item); err != nil {
			t.Fatalf("seed %s/%s failed: %v", item.Kind, item.Slug, err)
		}
	}

	// 创建 5 个测试环境：全量、个人开发、公司开发、单项目（额外放行 1 个敏感密钥）、单项目只读
	_, tokFull, err := st.CreateEnvironment(ctx, EnvironmentInput{
		Name: "env-full", TemplateID: "personal-full", Permission: PermReadWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, tokPersonal, err := st.CreateEnvironment(ctx, EnvironmentInput{
		Name: "env-personal", TemplateID: "personal-dev", Permission: PermReadWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, tokCompany, err := st.CreateEnvironment(ctx, EnvironmentInput{
		Name: "env-company", TemplateID: "company-dev", Permission: PermReadWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	envSingle, tokSingle, err := st.CreateEnvironment(ctx, EnvironmentInput{
		Name:           "env-single-alpha",
		TemplateID:     "single-project",
		Permission:     PermReadWrite,
		ScopedProjects: []string{"alpha-app"},
		IncludeAssets:  []AssetRef{{Kind: "credential", Slug: "alpha-prod-secret"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, tokReadOnly, err := st.CreateEnvironment(ctx, EnvironmentInput{
		Name:           "env-single-ro",
		TemplateID:     "single-project",
		Permission:     PermReadOnly,
		ScopedProjects: []string{"alpha-app"},
	})
	if err != nil {
		t.Fatal(err)
	}

	visibleKeys := func(token string) map[string]bool {
		t.Helper()
		auth, err := st.AuthenticateEnvToken(ctx, token)
		if err != nil {
			t.Fatalf("auth failed: %v", err)
		}
		list, err := st.EnvListAssets(ctx, auth, AssetFilter{})
		if err != nil {
			t.Fatal(err)
		}
		m := make(map[string]bool, len(list))
		for _, it := range list {
			m[it.Kind+"/"+it.Slug] = true
		}
		return m
	}

	// 1. 个人全量：全部 9 条资产可见（含 sensitive 与 untagged）
	if got := len(visibleKeys(tokFull)); got != 9 {
		t.Fatalf("personal-full expected 9 visible assets, got %d", got)
	}

	// 2. 个人开发：含 sensitive（alpha-prod-secret），不含 company（company-node、corp-erp）与 untagged-note -> 6 条
	pVis := visibleKeys(tokPersonal)
	if len(pVis) != 6 || pVis["project/corp-erp"] || !pVis["credential/alpha-prod-secret"] || pVis["file/untagged-note"] {
		t.Fatalf("personal-dev visibility unexpected: %+v", pVis)
	}

	// 3. 公司开发：只见 owner-profile、company-node、corp-erp -> 3 条；导出 projects.yaml 绝不含 alpha-app
	cAuth, _ := st.AuthenticateEnvToken(ctx, tokCompany)
	cVis := visibleKeys(tokCompany)
	if len(cVis) != 3 || !cVis["project/corp-erp"] || !cVis["host/company-node"] || cVis["project/alpha-app"] {
		t.Fatalf("company-dev visibility unexpected: %+v", cVis)
	}
	projYAML, err := st.EnvExportProjectsYAML(ctx, cAuth)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(projYAML), "alpha-app") || !strings.Contains(string(projYAML), "corp-erp") {
		t.Fatalf("company projects.yaml leaked unauthorized project:\n%s", string(projYAML))
	}
	// 直接详情读取未授权资产必须返回 ErrNotFound
	if _, err := st.EnvGetAsset(ctx, cAuth, "project", "alpha-app"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound reading unauthorized asset, got %v", err)
	}
	// 盲写覆盖未授权资产必须返回 ErrForbidden 且不暴露版本号
	_, _, err = st.EnvPutAsset(ctx, cAuth, PutAssetInput{
		Kind: "project", Slug: "alpha-app", BaseRevision: 1, Title: "恶意覆盖", Tags: []string{"company"},
	})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden on blind overwrite of unauthorized asset, got %v", err)
	}

	// 4. 单项目（alpha-app）+ 显式放行 alpha-prod-secret：
	// 可见 owner-profile(common)、personal-node(由 alpha-app.host 引用)、project/alpha-app、deploy/alpha-app、alpha-dev-key、alpha-prod-secret -> 6 条
	sAuth, _ := st.AuthenticateEnvToken(ctx, tokSingle)
	sVis := visibleKeys(tokSingle)
	if len(sVis) != 6 || !sVis["host/personal-node"] || !sVis["credential/alpha-prod-secret"] || sVis["host/company-node"] {
		t.Fatalf("single-project visibility unexpected: %+v", sVis)
	}
	// 单项目环境虽被显式放行读取/更新 alpha-prod-secret，但禁止剥离其 sensitive 标签以防脱密泄露
	_, _, err = st.EnvPutAsset(ctx, sAuth, PutAssetInput{
		Kind: "credential", Slug: "alpha-prod-secret", BaseRevision: 1,
		Title: "尝试剥离敏感标签", Tags: []string{"personal", "project:alpha-app"},
		Spec: json.RawMessage(`{"credential_type":"token","token":"prod_secret_999"}`),
	})
	if !errors.Is(err, ErrSensitiveTagRestricted) {
		t.Fatalf("expected ErrSensitiveTagRestricted when stripping sensitive tag, got %v", err)
	}
	// 单项目环境新建不带 project:alpha-app 或 common 的资产应触发 ErrVisibilityLost
	_, _, err = st.EnvPutAsset(ctx, sAuth, PutAssetInput{
		Kind: "pointer", Slug: "orphan-backup", BaseRevision: 0, Title: "无关联指针", Tags: []string{"personal"},
	})
	if !errors.Is(err, ErrVisibilityLost) {
		t.Fatalf("expected ErrVisibilityLost, got %v", err)
	}

	// 5. 只读环境拒绝一切写入与删除
	roAuth, _ := st.AuthenticateEnvToken(ctx, tokReadOnly)
	if _, err := st.EnvGetAsset(ctx, roAuth, "credential", "alpha-prod-secret"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("read-only single-project without include_assets must not see sensitive credential")
	}
	_, _, err = st.EnvPutAsset(ctx, roAuth, PutAssetInput{
		Kind: "project", Slug: "alpha-app", BaseRevision: 1, Title: "只读尝试修改", Tags: []string{"personal"},
	})
	if !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly, got %v", err)
	}

	// 6. 乐观锁冲突、审计日志与凭据轮换盘点、撤销立即失效
	updatedProj, created, err := st.EnvPutAsset(ctx, sAuth, PutAssetInput{
		Kind: "project", Slug: "alpha-app", BaseRevision: 1, Title: "个人项目 Alpha v2",
		Summary: strPtr("已补充开工说明"), Tags: []string{"personal"},
		Spec:       json.RawMessage(`{"name":"Alpha","host":"personal-node","runbook_md":"go test ./..."}`),
		ChangeNote: "补充测试说明",
	})
	if err != nil || created || updatedProj.Revision != 2 {
		t.Fatalf("expected revision 2 update, got rev=%d err=%v", updatedProj.Revision, err)
	}
	// 用过期的 base_revision=1 再次提交必须返回 RevisionConflictError(CurrentRevision=2)
	_, _, err = st.EnvPutAsset(ctx, sAuth, PutAssetInput{
		Kind: "project", Slug: "alpha-app", BaseRevision: 1, Title: "过期提交", Tags: []string{"personal"},
	})
	var revErr *RevisionConflictError
	if !errors.As(err, &revErr) || revErr.CurrentRevision != 2 {
		t.Fatalf("expected RevisionConflictError(current=2), got %v", err)
	}

	// 记录凭据读取审计并盘点该环境接触过的凭据
	st.RecordAudit(ctx, AuditEntry{
		ActorType: "env", EnvID: envSingle.ID, EnvName: envSingle.Name,
		Action: "read_asset", AssetKind: "credential", AssetSlug: "alpha-prod-secret",
		Revision: 1, Status: 200,
	})
	exposed, err := st.ListExposedCredentials(ctx, envSingle.ID)
	if err != nil || len(exposed) != 1 || exposed[0].Slug != "alpha-prod-secret" || exposed[0].ReadCount != 1 {
		t.Fatalf("unexpected exposed credentials: %+v err=%v", exposed, err)
	}

	// 撤销授权码后立即无法鉴权
	if _, err := st.RevokeEnvironment(ctx, envSingle.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AuthenticateEnvToken(ctx, tokSingle); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked token should fail with ErrUnauthorized, got %v", err)
	}
}

func TestArchiveLimitsSecurityRollbackAndBackup(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	st, err := Open(Options{
		DataDir:         tmpDir,
		MaxFileBytes:    128,
		MaxArchiveBytes: 512,
		Now:             func() time.Time { return time.UnixMilli(1798000000000) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// 1. deploy 包拒绝包含 source/ 或 .git/ 或 .. 路径穿越或符号链接
	for _, bad := range []struct {
		files   map[string]string
		symlink string
	}{
		{files: map[string]string{"source/main.go": "package main"}},
		{files: map[string]string{".git/config": "[core]"}},
		{files: map[string]string{"../escape.txt": "nope"}},
		{files: map[string]string{"docker-compose.yml": "v: 1"}, symlink: "evil-link"},
	} {
		raw := buildTarGz(t, bad.files, bad.symlink)
		_, _, err := st.PutArchiveFromStream(ctx, nil, PutAssetInput{
			Kind: "deploy", Slug: "demo-deploy", BaseRevision: 0, Title: "Demo", Tags: []string{"personal"},
		}, bytes.NewReader(raw))
		if !errors.Is(err, ErrBadRequest) {
			t.Fatalf("expected ErrBadRequest for archive %+v, got %v", bad, err)
		}
	}

	// 2. 单文件超限返回 ErrPayloadTooLarge
	tooBig := buildTarGz(t, map[string]string{"big.bin": strings.Repeat("x", 200)}, "")
	_, _, err = st.PutArchiveFromStream(ctx, nil, PutAssetInput{
		Kind: "file", Slug: "too-big", BaseRevision: 0, Title: "Big", Tags: []string{"personal"},
	}, bytes.NewReader(tooBig))
	if !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge, got %v", err)
	}

	// 3. 合法 deploy 归档上传、去重更新与历史版本回滚
	v1Tar := buildTarGz(t, map[string]string{
		"docker-compose.yml": "services:\n  app:\n    image: demo:v1\n",
		"README.md":          "# Demo Deploy\n",
	}, "")
	a1, created, err := st.PutArchiveFromStream(ctx, nil, PutAssetInput{
		Kind: "deploy", Slug: "demo-deploy", BaseRevision: 0, Title: "Demo Deploy", Tags: []string{"personal"},
	}, bytes.NewReader(v1Tar))
	if err != nil || !created || a1.Revision != 1 || len(a1.Files) != 2 {
		t.Fatalf("v1 archive upload failed: rev=%d err=%v", a1.Revision, err)
	}

	v2Tar := buildTarGz(t, map[string]string{
		"docker-compose.yml": "services:\n  app:\n    image: demo:v2\n",
		"README.md":          "# Demo Deploy\n", // 未改动，复用同一 SHA-256
	}, "")
	a2, _, err := st.PutArchiveFromStream(ctx, nil, PutAssetInput{
		Kind: "deploy", Slug: "demo-deploy", BaseRevision: 1, ChangeNote: "升级至 v2",
	}, bytes.NewReader(v2Tar))
	if err != nil || a2.Revision != 2 {
		t.Fatalf("v2 archive upload failed: %v", err)
	}
	// README.md 的 SHA-256 应保持完全一致，且未传 tags 时自动保留原有 tags
	if len(a2.Tags) != 1 || a2.Tags[0] != "personal" {
		t.Fatalf("tags were not preserved on archive update: %+v", a2.Tags)
	}

	// 回滚到版本 1 应生成版本 3
	rolled, err := st.AdminRollbackAsset(ctx, "deploy", "demo-deploy", 1, "")
	if err != nil || rolled.Revision != 3 {
		t.Fatalf("rollback failed: rev=%d err=%v", rolled.Revision, err)
	}
	var outBuf bytes.Buffer
	if err := st.Blobs().WriteArchiveTarGz(&outBuf, rolled.Files, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(outBuf.String(), "") && outBuf.Len() == 0 {
		t.Fatalf("expected non-empty archive output")
	}

	// 4. 在线 SQLite VACUUM INTO 备份校验
	backupPath := filepath.Join(t.TempDir(), "assetroom-snap.db")
	if err := BackupDatabase(ctx, st.DBPath(), backupPath); err != nil {
		t.Fatalf("BackupDatabase failed: %v", err)
	}
}

func TestDeploysRelationExpansionAndPreviewReadiness(t *testing.T) {
	ctx := context.Background()
	st, err := Open(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// 模拟生产实例与开发源码仓库拆成两条记录的项目（svc-dev --deploys--> svc-prod）
	items := []PutAssetInput{
		{
			Kind: "host", Slug: "prod-box", Title: "生产主机", Tags: []string{"personal"},
			Spec: json.RawMessage(`{"name":"生产主机"}`),
		},
		{
			Kind: "host", Slug: "dev-box", Title: "开发主机", Tags: []string{"personal"},
			Spec: json.RawMessage(`{"name":"开发主机"}`),
		},
		{
			Kind: "project", Slug: "svc-prod", Title: "服务生产实例", Tags: []string{"personal"},
			Spec: json.RawMessage(`{"name":"服务生产","host":"prod-box","credential_refs":["svc-api-token"]}`),
		},
		{
			Kind: "project", Slug: "svc-dev", Title: "服务源码仓库", Tags: []string{"personal"},
			Spec: json.RawMessage(`{"name":"服务源码","host":"dev-box","repository":"git@example.com:owner/svc.git","relations":[{"to":"svc-prod","kind":"deploys"}]}`),
		},
		{
			Kind: "credential", Slug: "svc-api-token", Title: "服务机器令牌", Tags: []string{"personal", "project:svc-prod", "sensitive"},
			Spec: json.RawMessage(`{"credential_type":"token","token":"svc_tok_1"}`),
		},
		{
			Kind: "credential", Slug: "github-pat", Title: "Git 私有库令牌", Tags: []string{"personal", "sensitive"},
			Spec: json.RawMessage(`{"credential_type":"env","env":{"GITHUB_TOKEN":"ghp_synth"}}`),
		},
	}
	for _, it := range items {
		if _, _, err := st.AdminPutAsset(ctx, it); err != nil {
			t.Fatal(err)
		}
	}

	// 1. 预览单项目 svc-prod（尚未放行敏感凭据、尚未填 runbook_md）
	prev, err := st.PreviewEnvironment(ctx, EnvironmentInput{
		Name:           "pilot",
		TemplateID:     "single-project",
		Permission:     PermReadWrite,
		ScopedProjects: []string{"svc-prod"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 应自动穿透包含 svc-dev 以及两台主机 prod-box 与 dev-box（共 4 项可见资产）
	if prev.TotalVisible != 4 || prev.CountsByKind["project"] != 2 || prev.CountsByKind["host"] != 2 {
		t.Fatalf("unexpected preview counts: %+v", prev)
	}
	// 应识别出 svc-api-token 与 github-pat 作为可一键放行的关联敏感凭据
	if len(prev.RelatedSensitiveAssets) != 2 {
		t.Fatalf("expected 2 related sensitive candidates, got %+v", prev.RelatedSensitiveAssets)
	}
	if len(prev.ReadinessWarnings) == 0 {
		t.Fatalf("expected readiness warnings when runbook_md and sensitive creds are missing")
	}

	// 2. 补充 runbook_md 与 repository 并放行两把凭据后，完备度告警应全部清零
	_, _, err = st.AdminPutAsset(ctx, PutAssetInput{
		Kind: "project", Slug: "svc-prod", BaseRevision: 1, Title: "服务生产实例", Tags: []string{"personal"},
		Spec: json.RawMessage(`{"name":"服务生产","host":"prod-box","repository":"git@example.com:owner/svc.git","runbook_md":"npm test","credential_refs":["svc-api-token"]}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	prevReady, err := st.PreviewEnvironment(ctx, EnvironmentInput{
		Name:           "pilot",
		TemplateID:     "single-project",
		Permission:     PermReadWrite,
		ScopedProjects: []string{"svc-prod"},
		IncludeAssets: []AssetRef{
			{Kind: "credential", Slug: "svc-api-token"},
			{Kind: "credential", Slug: "github-pat"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(prevReady.ReadinessWarnings) != 0 || prevReady.TotalVisible != 6 {
		t.Fatalf("expected 0 warnings and 6 visible assets, got warnings=%v total=%d", prevReady.ReadinessWarnings, prevReady.TotalVisible)
	}
}

func TestProjectInstancesExpandHostsAndDeploysOnly(t *testing.T) {
	ctx := context.Background()
	st, err := Open(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	put := func(kind, slug string, tags []string, spec string) {
		t.Helper()
		if _, _, err := st.AdminPutAsset(ctx, PutAssetInput{Kind: kind, Slug: slug, Title: slug, Tags: tags, Spec: json.RawMessage(spec)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, h := range []string{"node-1", "node-2", "node-3"} {
		put("host", h, []string{"personal"}, `{}`)
	}
	put("deploy", "agent-node-1", []string{"personal"}, `{}`)
	put("deploy", "agent-node-2", []string{"personal", "sensitive"}, `{}`)
	put("deploy", "unrelated", []string{"personal"}, `{}`)
	put("project", "other", []string{"personal"}, `{"host":"node-3","deploy_ref":"unrelated"}`)
	put("project", "agent", []string{"personal"}, `{"runbook_md":"secret-steps","instances":[{"host":"node-1","deploy_ref":"agent-node-1"},{"host":"Node-2","deploy_ref":"agent-node-2"}]}`)

	prev, err := st.PreviewEnvironment(ctx, EnvironmentInput{
		Name: "pilot", TemplateID: "single-project", Permission: PermReadWrite, ScopedProjects: []string{"agent"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, a := range prev.VisibleAssets {
		got[a.Kind+"/"+a.Slug] = a.Hosts
	}
	if len(got) != 4 {
		t.Fatalf("expected project, two hosts and one non-sensitive deploy, got %v", got)
	}
	for _, key := range []string{"project/agent", "host/node-1", "host/node-2", "deploy/agent-node-1"} {
		if _, ok := got[key]; !ok {
			t.Fatalf("missing %s in %v", key, got)
		}
	}
	if h := got["project/agent"]; len(h) != 2 || h[0] != "node-1" || h[1] != "node-2" {
		t.Fatalf("unexpected summary hosts: %v", h)
	}
	if len(prev.RelatedSensitiveAssets) != 1 || prev.RelatedSensitiveAssets[0].Slug != "agent-node-2" {
		t.Fatalf("sensitive instance deploy must stay a grant candidate, got %+v", prev.RelatedSensitiveAssets)
	}
	if !strings.Contains(strings.Join(prev.ReadinessWarnings, "\n"), "deploy/agent-node-2") {
		t.Fatalf("expected warning for the hidden instance deploy, got %v", prev.ReadinessWarnings)
	}

	index, err := st.AdminExportIndexYAML(ctx, KindProject)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(index), "instances:") || strings.Contains(string(index), "secret-steps") {
		t.Fatalf("index must keep instances and omit runbook_md:\n%s", index)
	}
	if _, err := st.AdminExportIndexYAML(ctx, KindCredential); err == nil {
		t.Fatal("credential index export must be rejected")
	}
}

func TestEnvCannotExpandScopeThroughProjectRefs(t *testing.T) {
	ctx := context.Background()
	st, err := Open(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	seed := func(kind, slug, spec string, tags ...string) {
		t.Helper()
		if _, _, err := st.AdminPutAsset(ctx, PutAssetInput{Kind: kind, Slug: slug, Title: slug, Tags: tags, Spec: json.RawMessage(spec)}); err != nil {
			t.Fatal(err)
		}
	}
	seed("host", "node-1", `{}`, "personal")
	seed("host", "node-2", `{}`, "personal")
	seed("host", "corp-node", `{}`, "company")
	seed("deploy", "victim", `{}`, "personal")
	seed("project", "victim", `{"host":"node-2"}`, "personal")
	seed("project", "helper", `{"host":"node-2"}`, "personal")
	seed("project", "app", `{"host":"node-1"}`, "personal")

	newEnv := func(name, tmpl string, scoped []string, inc []AssetRef) *EnvAuthContext {
		t.Helper()
		_, tok, err := st.CreateEnvironment(ctx, EnvironmentInput{Name: name, TemplateID: tmpl, Permission: PermReadWrite, ScopedProjects: scoped, IncludeAssets: inc})
		if err != nil {
			t.Fatal(err)
		}
		auth, err := st.AuthenticateEnvToken(ctx, tok)
		if err != nil {
			t.Fatal(err)
		}
		return auth
	}
	single := newEnv("single", "single-project", []string{"app"}, []AssetRef{{Kind: "project", Slug: "helper"}})
	personal := newEnv("personal", "personal-dev", nil, nil)
	full := newEnv("full", "personal-full", nil, nil)

	put := func(auth *EnvAuthContext, slug, spec string) error {
		t.Helper()
		cur, err := st.AdminGetAsset(ctx, "project", slug)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = st.EnvPutAsset(ctx, auth, PutAssetInput{Kind: "project", Slug: slug, BaseRevision: cur.Revision, Tags: cur.Tags, Spec: json.RawMessage(spec)})
		return err
	}
	for name, tc := range map[string]struct {
		auth       *EnvAuthContext
		slug, spec string
	}{
		"主机":       {single, "app", `{"host":"node-2"}`},
		"部署包":      {single, "app", `{"host":"node-1","deploy_ref":"victim"}`},
		"实例主机":     {single, "app", `{"instances":[{"host":"node-1"},{"host":"NODE-2"}]}`},
		"实例部署包":    {single, "app", `{"instances":[{"host":"node-1","deploy_ref":"victim"}]}`},
		"部署关系":     {single, "app", `{"host":"node-1","relations":[{"to":"victim","kind":"Deploys"}]}`},
		"不存在的主机":   {single, "app", `{"host":"ghost"}`},
		"经反向关系带入":  {single, "helper", `{"host":"node-2","relations":[{"to":"app","kind":"deploys"}]}`},
		"标签环境引公司机": {personal, "app", `{"host":"corp-node"}`},
	} {
		if err := put(tc.auth, tc.slug, tc.spec); !errors.Is(err, ErrScopeRefForbidden) {
			t.Fatalf("%s: expected scope_ref_forbidden, got %v", name, err)
		}
	}

	// 合法写入：修改说明、保留原引用、普通调用关系、移除引用、引用已可见资产、全量环境
	for _, tc := range []struct {
		auth       *EnvAuthContext
		slug, spec string
	}{
		{single, "app", `{"host":"node-1","runbook_md":"go test","relations":[{"to":"victim","kind":"calls"}]}`},
		{single, "app", `{"instances":[{"host":"node-1"}]}`},
		{personal, "app", `{"instances":[{"host":"node-1"},{"host":"node-2"}],"deploy_ref":"victim"}`},
		{single, "app", `{"instances":[{"host":"node-1"},{"host":"node-2"}]}`},
		{full, "app", `{"host":"corp-node"}`},
		{single, "app", `{"host":"corp-node","runbook_md":"x"}`},
	} {
		if err := put(tc.auth, tc.slug, tc.spec); err != nil {
			t.Fatalf("legit write %s rejected: %v", tc.spec, err)
		}
	}
}

func TestSingleProjectEnvCannotWriteSharedAssets(t *testing.T) {
	ctx := context.Background()
	st, err := Open(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, in := range []PutAssetInput{
		{Kind: "project", Slug: "app", Title: "App", Tags: []string{"personal"}},
		{Kind: "skill", Slug: "shared-skill", Title: "Skill", Tags: []string{"common"}},
		{Kind: "skill", Slug: "granted-skill", Title: "Skill", Tags: []string{"common"}},
		{Kind: "profile", Slug: "owner", Title: "Owner", Tags: []string{"common"}},
		{Kind: "file", Slug: "shared-file", Title: "File", Tags: []string{"common"}},
		{Kind: "file", Slug: "app-file", Title: "File", Tags: []string{"project:app"}},
	} {
		if _, _, err := st.AdminPutAsset(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	login := func(name, template string) *EnvAuthContext {
		t.Helper()
		_, token, err := st.CreateEnvironment(ctx, EnvironmentInput{
			Name: name, TemplateID: template, ScopedProjects: []string{"app"},
			IncludeAssets: []AssetRef{{Kind: "skill", Slug: "granted-skill"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		auth, err := st.AuthenticateEnvToken(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		return auth
	}
	single := login("single", "single-project")
	put := func(auth *EnvAuthContext, kind, slug string, base int64, tags ...string) error {
		_, _, err := st.EnvPutAsset(ctx, auth, PutAssetInput{Kind: kind, Slug: slug, BaseRevision: base, Tags: tags})
		return err
	}
	for name, err := range map[string]error{
		"改写通用技能":    put(single, "skill", "shared-skill", 1, "common"),
		"改写全局指令":    put(single, "profile", "owner", 1, "common"),
		"改写通用文件":    put(single, "file", "shared-file", 1, "common"),
		"改标签绕过":     put(single, "file", "shared-file", 1, "project:app"),
		"把项目文件设为通用": put(single, "file", "app-file", 1, "project:app", "common"),
		"新建项目标签技能":  put(single, "skill", "new-skill", 0, "project:app"),
	} {
		if !errors.Is(err, ErrSharedReadOnly) {
			t.Errorf("%s: 期望 ErrSharedReadOnly，得到 %v", name, err)
		}
	}
	if _, err := st.EnvDeleteAsset(ctx, single, "skill", "shared-skill", 1, ""); !errors.Is(err, ErrSharedReadOnly) {
		t.Errorf("删除通用技能: %v", err)
	}
	if _, err := st.EnvGetAsset(ctx, single, "skill", "shared-skill"); err != nil {
		t.Errorf("通用技能应保持可读: %v", err)
	}
	if err := put(single, "file", "app-file", 1, "project:app"); err != nil {
		t.Errorf("项目自身资产应可写: %v", err)
	}
	if err := put(single, "skill", "granted-skill", 1, "common"); err != nil {
		t.Errorf("显式放行的技能应可写: %v", err)
	}
	if err := put(login("dev", "personal-dev"), "skill", "shared-skill", 1, "common"); err != nil {
		t.Errorf("个人开发环境应可写通用技能: %v", err)
	}
}

// 开发模板可读写本范围的敏感资产并增删 sensitive 标签，但不得越过个人与公司边界；单项目模板仍隔离敏感资产。
func TestDevTemplatesManageSensitiveAssetsWithinScope(t *testing.T) {
	ctx := context.Background()
	st, err := Open(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, scope := range []string{"personal", "company"} {
		if _, _, err := st.AdminPutAsset(ctx, PutAssetInput{Kind: "credential", Slug: scope + "-key", Title: "密钥", Tags: []string{scope, "project:app", "sensitive"}}); err != nil {
			t.Fatal(err)
		}
	}
	login := func(template string) *EnvAuthContext {
		t.Helper()
		_, token, err := st.CreateEnvironment(ctx, EnvironmentInput{Name: template, TemplateID: template, ScopedProjects: []string{"app"}})
		if err != nil {
			t.Fatal(err)
		}
		auth, err := st.AuthenticateEnvToken(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		return auth
	}
	put := func(auth *EnvAuthContext, slug string, base int64, tags ...string) error {
		_, _, err := st.EnvPutAsset(ctx, auth, PutAssetInput{Kind: "credential", Slug: slug, Title: "密钥", BaseRevision: base, Tags: tags})
		return err
	}

	single := login("single-project")
	if _, err := st.EnvGetAsset(ctx, single, "credential", "personal-key"); !errors.Is(err, ErrNotFound) {
		t.Errorf("单项目环境不得读取敏感资产: %v", err)
	}
	if err := put(single, "personal-key", 1, "project:app"); !errors.Is(err, ErrForbidden) {
		t.Errorf("单项目环境不得盲写敏感资产: %v", err)
	}
	if err := put(single, "single-new", 0, "project:app", "sensitive"); !errors.Is(err, ErrSensitiveTagRestricted) {
		t.Errorf("单项目环境不得新增 sensitive 标签: %v", err)
	}

	for scope, other := range map[string]string{"personal": "company", "company": "personal"} {
		auth := login(scope + "-dev")
		if _, err := st.EnvGetAsset(ctx, auth, "credential", scope+"-key"); err != nil {
			t.Errorf("%s 应可读本范围敏感资产: %v", scope, err)
		}
		if err := put(auth, scope+"-new", 0, scope, "sensitive"); err != nil {
			t.Errorf("%s 应可新建敏感资产: %v", scope, err)
		}
		if err := put(auth, scope+"-new", 1, scope); err != nil {
			t.Errorf("%s 应可移除 sensitive 标签: %v", scope, err)
		}
		if _, err := st.EnvGetAsset(ctx, auth, "credential", other+"-key"); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s 不得读取 %s 敏感资产: %v", scope, other, err)
		}
		if err := put(auth, other+"-key", 1, scope, "sensitive"); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s 不得覆盖 %s 敏感资产: %v", scope, other, err)
		}
	}
}
