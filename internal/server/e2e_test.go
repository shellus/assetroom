package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"assetroom/internal/config"
	"assetroom/internal/importer"
	"assetroom/internal/store"
)

func setupTestServer(t *testing.T) (*httptest.Server, *store.Store, string) {
	t.Helper()
	adminPass := "test-admin-pass-123"
	hash, err := config.HashPassword(adminPass)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	cfgMgr := config.NewMemory(config.Config{
		Listen:            "127.0.0.1:0",
		DataDir:           dataDir,
		MaxFileBytes:      2 << 20,
		MaxArchiveBytes:   10 << 20,
		TrustedProxies:    []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
		AdminPasswordHash: hash,
	})
	st, err := store.Open(store.Options{
		DataDir:         dataDir,
		MaxFileBytes:    2 << 20,
		MaxArchiveBytes: 10 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv, err := New(Options{
		Config:      cfgMgr,
		Store:       st,
		BuildCommit: "test-sha-1234567",
		BuildTime:   "2026-12-28T00:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts, st, adminPass
}

func TestAdminSecuritySharedIPRateLimitAndArPyEndToEnd(t *testing.T) {
	ts, st, adminPass := setupTestServer(t)
	ctx := context.Background()

	// 1. 测试公开健康检查与引导端点 /guide、/ar.py 免鉴权可访问且不含敏感信息
	healthResp, err := http.Get(ts.URL + "/api/v1/health")
	if err != nil || healthResp.StatusCode != http.StatusOK {
		t.Fatalf("/api/v1/health failed: %v", err)
	}
	var healthPayload map[string]any
	_ = json.NewDecoder(healthResp.Body).Decode(&healthPayload)
	healthResp.Body.Close()
	if healthPayload["status"] != "ok" || healthPayload["commit"] != "test-sha-1234567" {
		t.Fatalf("unexpected /api/v1/health payload: %+v", healthPayload)
	}

	guideResp, err := http.Get(ts.URL + "/guide")
	if err != nil || guideResp.StatusCode != http.StatusOK {
		t.Fatalf("/guide failed: %v", err)
	}
	guideBytes, _ := io.ReadAll(guideResp.Body)
	guideResp.Body.Close()
	if !strings.Contains(string(guideBytes), ts.URL) {
		t.Fatalf("/guide did not substitute base URL")
	}

	arResp, err := http.Get(ts.URL + "/ar.py")
	if err != nil || arResp.StatusCode != http.StatusOK {
		t.Fatalf("/ar.py download failed: %v", err)
	}
	arBytes, _ := io.ReadAll(arResp.Body)
	arResp.Body.Close()

	workDir := t.TempDir()
	arScriptPath := filepath.Join(workDir, "ar.py")
	if err := os.WriteFile(arScriptPath, arBytes, 0o755); err != nil {
		t.Fatal(err)
	}

	// 2. 导入合成 user-context 目录验证默认主机继承与个人/公司自动归类
	ucDir := filepath.Join(t.TempDir(), "user-context")
	if err := os.MkdirAll(filepath.Join(ucDir, "rules"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(ucDir, "rules", "user-profile.md"), []byte("# Profile\n- DRY rule\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ucDir, "hosts.yaml"), []byte(`version: 1
hosts:
  home-nas:
    name: Home NAS
    description: Personal storage and compose host
  corp-vm:
    name: Corporate VM
    description: Internal company dev machine
`), 0o644)
	_ = os.WriteFile(filepath.Join(ucDir, "projects.yaml"), []byte(`projects_defaults:
  host: home-nas
systems:
  core-chain:
    name: Core Chain
    members: [demo-service]
    description: Demo chain
projects:
  demo-service:
    name: Demo Service
    description: Personal pilot service
    runtime: compose
    deploy: /data/compose/demo-service
  corp-portal:
    host: corp-vm
    name: Corporate Portal
    description: Company internal portal
    repository: git@git.corp.invalid:team/corp-portal.git
`), 0o644)

	impRes, err := importer.ImportUserContext(ctx, st, importer.UserContextOptions{
		Dir:             ucDir,
		ProfileSlug:     "owner",
		DefaultScopeTag: "personal",
		CompanyHosts:    []string{"corp-vm"},
		CompanyPattern:  "corp\\.invalid",
	})
	if err != nil {
		t.Fatalf("ImportUserContext failed: %v", err)
	}
	if impRes.ProfilesImported != 1 || impRes.HostsImported != 2 || impRes.ProjectsImported != 2 {
		t.Fatalf("unexpected import counts: %+v", impRes)
	}

	// 导入一个通用 Skill 与一个绑定 demo-service 的凭据
	skillSrc := filepath.Join(t.TempDir(), "find-docs")
	_ = os.MkdirAll(skillSrc, 0o755)
	_ = os.WriteFile(filepath.Join(skillSrc, "SKILL.md"), []byte("---\nname: find-docs\n---\n# Find Docs\n"), 0o644)
	if _, err := importer.ImportDirectoryAsset(ctx, st, importer.DirectoryImportOptions{
		Kind: "skill", Slug: "find-docs", Title: "Find Docs", Tags: []string{"common"}, Dir: skillSrc,
	}); err != nil {
		t.Fatal(err)
	}
	_, _, err = st.AdminPutAsset(ctx, store.PutAssetInput{
		Kind: "credential", Slug: "demo-api-key", Title: "Demo API Key",
		Tags: []string{"personal", "project:demo-service"},
		Spec: json.RawMessage(`{"credential_type":"env","env":{"DEMO_SECRET_VAL":"top_secret_val_42"}}`),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 3. 管理员登录、Origin 保护校验与通过管理 API 签发“单项目”环境授权码
	jar, _ := cookiejar.New(nil)
	adminClient := &http.Client{Jar: jar}

	loginReq, _ := http.NewRequest("POST", ts.URL+"/api/v1/admin/session", strings.NewReader(`{"password":"`+adminPass+`"}`))
	loginReq.Header.Set("Origin", ts.URL)
	loginResp, err := adminClient.Do(loginReq)
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("admin login failed: status=%v err=%v", loginResp.StatusCode, err)
	}
	loginResp.Body.Close()

	// 不带 Origin 的 Cookie 写请求必须被 403 invalid_origin 拦截
	noOriginReq, _ := http.NewRequest("POST", ts.URL+"/api/v1/admin/environments", strings.NewReader(`{"name":"x","template_id":"personal-dev"}`))
	noOriginResp, err := adminClient.Do(noOriginReq)
	if err != nil || noOriginResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without Origin on admin cookie write, got %v", noOriginResp.StatusCode)
	}
	noOriginResp.Body.Close()

	createEnvBody := `{"name":"cloud-pilot","template_id":"single-project","permission":"read_write","scoped_projects":["demo-service"]}`
	createReq, _ := http.NewRequest("POST", ts.URL+"/api/v1/admin/environments", strings.NewReader(createEnvBody))
	createReq.Header.Set("Origin", ts.URL)
	createResp, err := adminClient.Do(createReq)
	if err != nil || createResp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(createResp.Body)
		t.Fatalf("create environment failed: %d %s", createResp.StatusCode, string(b))
	}
	var createdEnvPayload struct {
		Environment      store.Environment `json:"environment"`
		Token            string            `json:"token"`
		OnboardingPrompt string            `json:"onboarding_prompt"`
	}
	_ = json.NewDecoder(createResp.Body).Decode(&createdEnvPayload)
	createResp.Body.Close()
	envToken := createdEnvPayload.Token
	if !strings.HasPrefix(envToken, "ar_") || !strings.Contains(createdEnvPayload.OnboardingPrompt, "/guide") {
		t.Fatalf("unexpected token or onboarding prompt: %+v", createdEnvPayload)
	}

	// 4. 验证共享源 IP（如 SNI 转发）下的抗封锁特性：
	// 连续发送 18 次无效 Bearer 触发 429 后，携带合法 envToken 的请求依然必须 200 正常通过！
	var saw429 bool
	for i := 0; i < 18; i++ {
		badReq, _ := http.NewRequest("GET", ts.URL+"/api/v1/whoami", nil)
		badReq.Header.Set("Authorization", "Bearer ar_invalid_scanner_token_000000")
		badResp, err := http.DefaultClient.Do(badReq)
		if err != nil {
			t.Fatal(err)
		}
		if badResp.StatusCode == http.StatusTooManyRequests {
			saw429 = true
		}
		badResp.Body.Close()
	}
	if !saw429 {
		t.Fatalf("expected invalid token flood to trigger 429")
	}
	goodReq, _ := http.NewRequest("GET", ts.URL+"/api/v1/whoami", nil)
	goodReq.Header.Set("Authorization", "Bearer "+envToken)
	goodResp, err := http.DefaultClient.Do(goodReq)
	if err != nil || goodResp.StatusCode != http.StatusOK {
		t.Fatalf("valid token should NOT be locked out by shared-IP scanner 429, got status=%v", goodResp.StatusCode)
	}
	goodResp.Body.Close()

	// 5. 使用真实的 Python 运行 ar.py 走完完整 Agent 工作流（若环境有 python3 / python）
	pyBin := "python"
	if _, err := exec.LookPath(pyBin); err != nil {
		pyBin = "python3"
	}
	if _, err := exec.LookPath(pyBin); err != nil {
		t.Skip("python not installed in test runner")
	}

	runAr := func(args ...string) (string, string, error) {
		cmd := exec.Command(pyBin, append([]string{arScriptPath}, args...)...)
		cmd.Dir = workDir
		cmd.Env = append(os.Environ(),
			"ASSETROOM_URL="+ts.URL,
			"ASSETROOM_TOKEN="+envToken,
			"PYTHONIOENCODING=utf-8",
		)
		var outB, errB bytes.Buffer
		cmd.Stdout = &outB
		cmd.Stderr = &errB
		err := cmd.Run()
		return outB.String(), errB.String(), err
	}

	// 5a) overview 应包含 demo-service、home-nas（通过默认主机继承自动关联！）、find-docs、demo-api-key，且绝不含 corp-portal / corp-vm
	ovOut, ovErr, err := runAr("overview")
	if err != nil {
		t.Fatalf("ar.py overview failed: %v stderr=%s", err, ovErr)
	}
	for _, mustHave := range []string{"project/demo-service", "host/home-nas", "skill/find-docs", "credential/demo-api-key"} {
		if !strings.Contains(ovOut, mustHave) {
			t.Fatalf("overview missing %s:\n%s", mustHave, ovOut)
		}
	}
	for _, mustNotHave := range []string{"corp-portal", "corp-vm"} {
		if strings.Contains(ovOut, mustNotHave) {
			t.Fatalf("overview leaked unauthorized company asset %s:\n%s", mustNotHave, ovOut)
		}
	}

	// 5b) 新建并推送 deploy/demo-service 部署包，再拉取、修改、diff 并推送 v2
	deployInitDir := filepath.Join(workDir, "deploy-init")
	_ = os.MkdirAll(deployInitDir, 0o755)
	_ = os.WriteFile(filepath.Join(deployInitDir, "docker-compose.yml"), []byte("services:\n  demo:\n    image: demo:1.0\n"), 0o644)
	_ = os.WriteFile(filepath.Join(deployInitDir, "README.md"), []byte("# Demo Deploy\n"), 0o644)

	if out, serr, err := runAr("push", "deploy/demo-service", deployInitDir, "--title", "Demo 部署包", "--tags", "personal,project:demo-service", "--base-rev", "0", "-m", "首次上传部署包"); err != nil {
		t.Fatalf("ar.py push v1 failed: %v out=%s err=%s", err, out, serr)
	}

	pulledDir := filepath.Join(workDir, "pulled-deploy")
	if out, serr, err := runAr("pull", "deploy/demo-service", "-o", pulledDir); err != nil {
		t.Fatalf("ar.py pull failed: %v out=%s err=%s", err, out, serr)
	}
	_ = os.WriteFile(filepath.Join(pulledDir, "docker-compose.yml"), []byte("services:\n  demo:\n    image: demo:1.1\n"), 0o644)

	diffOut, diffErr, err := runAr("diff", pulledDir, "--remote")
	if err != nil || !strings.Contains(diffOut, "docker-compose.yml") || !strings.Contains(diffOut, "+    image: demo:1.1") {
		t.Fatalf("ar.py diff unexpected: err=%v stderr=%s out=\n%s", err, diffErr, diffOut)
	}

	if out, serr, err := runAr("push", pulledDir, "-m", "升级镜像至 1.1"); err != nil {
		t.Fatalf("ar.py push v2 failed: %v out=%s err=%s", err, out, serr)
	}

	// 用过期 base_revision=1 推送应返回 409 冲突
	if _, serr, err := runAr("push", pulledDir, "--base-rev", "1", "-m", "冲突测试"); err == nil || !strings.Contains(serr, "revision_conflict") {
		t.Fatalf("expected revision_conflict on stale push, got err=%v stderr=%s", err, serr)
	}

	// 5c) skill install 到自定义目录
	skillTarget := filepath.Join(workDir, "agent-skills")
	if out, serr, err := runAr("skill", "install", "find-docs", "--target", skillTarget); err != nil {
		t.Fatalf("ar.py skill install failed: %v out=%s err=%s", err, out, serr)
	}
	if _, err := os.Stat(filepath.Join(skillTarget, "find-docs", "SKILL.md")); err != nil {
		t.Fatalf("SKILL.md not installed: %v", err)
	}

	// 5d) exec --cred 注入子进程环境变量而不向终端直接暴露明文（子进程仅验证长度与哈希）
	execOut, execErr, err := runAr("exec", "--cred", "demo-api-key", "--", pyBin, "-c",
		"import os, hashlib; v = os.environ['DEMO_SECRET_VAL']; print('LEN=' + str(len(v)) + ' SHA=' + hashlib.sha256(v.encode()).hexdigest()[:12])")
	if err != nil {
		t.Fatalf("ar.py exec failed: %v stderr=%s", err, execErr)
	}
	if strings.Contains(execOut, "top_secret_val_42") || !strings.Contains(execOut, "LEN=17") {
		t.Fatalf("ar.py exec output unexpected: %s", execOut)
	}

	// 6. 管理端盘点该环境接触过的凭据应包含 demo-api-key
	expResp, err := adminClient.Get(ts.URL + "/api/v1/admin/environments/" + createdEnvPayload.Environment.ID + "/exposed-credentials")
	if err != nil || expResp.StatusCode != http.StatusOK {
		t.Fatalf("exposed-credentials failed: %v", err)
	}
	var expBody struct {
		Credentials []store.ExposedCredential `json:"credentials"`
	}
	_ = json.NewDecoder(expResp.Body).Decode(&expBody)
	expResp.Body.Close()
	if len(expBody.Credentials) != 1 || expBody.Credentials[0].Slug != "demo-api-key" {
		t.Fatalf("expected demo-api-key in exposed credentials, got %+v", expBody.Credentials)
	}

	// 7. 测试 setup-git 与 setup-ssh（使用独立临时 HOME 目录，绝不触碰宿主机真实用户目录）
	_, _, err = st.AdminPutAsset(ctx, store.PutAssetInput{
		Kind: "credential", Slug: "synth-git", Title: "Synthetic Git Token",
		Tags: []string{"personal", "project:demo-service"},
		Spec: json.RawMessage(`{"credential_type":"env","env":{"GITHUB_TOKEN":"ghp_synthetic_token_xyz"}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = st.AdminPutAsset(ctx, store.PutAssetInput{
		Kind: "credential", Slug: "synth-ssh", Title: "Synthetic SSH Key",
		Tags:        []string{"personal", "project:demo-service"},
		Spec:        json.RawMessage(`{"credential_type":"ssh","ssh_config":"Host demo-box\n  HostName 198.51.100.10\n  Port 2222\n  User ops\n"}`),
		InlineFiles: []store.InlineFile{{Path: "id_ed25519", Content: "-----BEGIN OPENSSH PRIVATE KEY-----\nsynthetic\n-----END OPENSSH PRIVATE KEY-----\n", Mode: 0o600}},
	})
	if err != nil {
		t.Fatal(err)
	}

	fakeHome := filepath.Join(t.TempDir(), "fakehome")
	_ = os.MkdirAll(fakeHome, 0o700)
	runArIsolatedHome := func(args ...string) (string, string, error) {
		cmd := exec.Command(pyBin, append([]string{arScriptPath}, args...)...)
		cmd.Dir = workDir
		cmd.Env = append(os.Environ(),
			"ASSETROOM_URL="+ts.URL,
			"ASSETROOM_TOKEN="+envToken,
			"HOME="+fakeHome,
			"USERPROFILE="+fakeHome,
			"GIT_CONFIG_GLOBAL="+filepath.Join(fakeHome, ".gitconfig"),
			"PYTHONIOENCODING=utf-8",
		)
		var outB, errB bytes.Buffer
		cmd.Stdout = &outB
		cmd.Stderr = &errB
		err := cmd.Run()
		return outB.String(), errB.String(), err
	}

	if out, serr, err := runArIsolatedHome("setup-git", "--cred", "synth-git"); err != nil {
		t.Fatalf("setup-git first run failed: %v out=%s err=%s", err, out, serr)
	}
	// 连续第二次执行验证多值 insteadOf 与 credential.helper 重置的幂等性
	if out, serr, err := runArIsolatedHome("setup-git", "--cred", "synth-git"); err != nil {
		t.Fatalf("setup-git idempotent second run failed: %v out=%s err=%s", err, out, serr)
	}
	gitCredBytes, err := os.ReadFile(filepath.Join(fakeHome, ".git-credentials"))
	if err != nil || !strings.Contains(string(gitCredBytes), "ghp_synthetic_token_xyz@github.com") {
		t.Fatalf("unexpected .git-credentials: err=%v content=%s", err, string(gitCredBytes))
	}
	if bytes.Contains(gitCredBytes, []byte("\r")) {
		t.Fatalf(".git-credentials must use LF line endings for git credential-store compatibility")
	}
	// 直接调用 git credential fill 验证 Git 内置 credential-store 能真实读取到令牌且不弹交互提示
	fillCmd := exec.Command("git", "credential", "fill")
	fillCmd.Dir = workDir
	fillCmd.Env = append(os.Environ(),
		"HOME="+fakeHome,
		"USERPROFILE="+fakeHome,
		"GIT_CONFIG_GLOBAL="+filepath.Join(fakeHome, ".gitconfig"),
		"GIT_TERMINAL_PROMPT=0",
	)
	fillCmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\n\n")
	fillOut, err := fillCmd.CombinedOutput()
	if err != nil || !strings.Contains(string(fillOut), "password=ghp_synthetic_token_xyz") {
		t.Fatalf("git credential fill failed: err=%v out=%s", err, string(fillOut))
	}
	gitCfgBytes, err := os.ReadFile(filepath.Join(fakeHome, ".gitconfig"))
	if err != nil || !strings.Contains(string(gitCfgBytes), "helper = \n") && !strings.Contains(string(gitCfgBytes), "helper = \r\n") && !strings.Contains(string(gitCfgBytes), "helper =\n") {
		t.Fatalf("expected system credential.helper reset in .gitconfig, err=%v content=%s", err, string(gitCfgBytes))
	}
	if !strings.Contains(string(gitCfgBytes), "store --file=") {
		t.Fatalf("expected explicit store --file in .gitconfig, got: %s", string(gitCfgBytes))
	}

	if out, serr, err := runArIsolatedHome("setup-ssh", "--cred", "synth-ssh"); err != nil {
		t.Fatalf("setup-ssh failed: %v out=%s err=%s", err, out, serr)
	}
	sshConfBytes, err := os.ReadFile(filepath.Join(fakeHome, ".ssh", "assetroom_synth-ssh.conf"))
	if err != nil || !strings.Contains(string(sshConfBytes), "Host demo-box") {
		t.Fatalf("unexpected ssh conf: err=%v content=%s", err, string(sshConfBytes))
	}

	// 8. 验证 overview 默认单行精简（不隐藏条目但截断超长摘要）与 --full 展开完整摘要，以及 workon 与 status 命令
	longSummary := strings.Repeat("这是一段用于验证总览单行精简截断而完整保留条目的长摘要说明文字。", 4)
	existingProj, err := st.AdminGetAsset(ctx, "project", "demo-service")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = st.AdminPutAsset(ctx, store.PutAssetInput{
		BaseRevision: existingProj.Revision,
		Kind:         "project",
		Slug:         "demo-service",
		Title:        existingProj.Title,
		Summary:      &longSummary,
		Tags:         existingProj.Tags,
		Spec:         json.RawMessage(`{"name":"示例服务","repository":"git@example.com:owner/demo-service.git","host":"home-nas","runtime":"compose","deploy_ref":"demo-service","credential_refs":["demo-api-key","ungranted-prod-secret"],"runbook_md":"## 构建测试\n运行 go test ./..."}`),
	})
	if err != nil {
		t.Fatal(err)
	}

	ovConcise, serr, err := runAr("overview")
	if err != nil {
		t.Fatalf("overview concise failed: %v err=%s", err, serr)
	}
	if !strings.Contains(ovConcise, "project/demo-service") || strings.Contains(ovConcise, longSummary) {
		t.Fatalf("expected concise overview to list project/demo-service with truncated summary, got: %s", ovConcise)
	}

	ovFull, serr, err := runAr("overview", "--full")
	if err != nil {
		t.Fatalf("overview --full failed: %v err=%s", err, serr)
	}
	if !strings.Contains(ovFull, longSummary) {
		t.Fatalf("expected overview --full to contain full summary, got: %s", ovFull)
	}

	// 主机带 runbook_md 时，workon 只提示查看命令，不展开正文
	homeNAS, err := st.AdminGetAsset(ctx, "host", "home-nas")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = st.AdminPutAsset(ctx, store.PutAssetInput{
		BaseRevision: homeNAS.Revision,
		Kind:         "host",
		Slug:         "home-nas",
		Title:        homeNAS.Title,
		Tags:         homeNAS.Tags,
		Spec:         json.RawMessage(`{"name":"示例主机","description":"示例用途","runbook_md":"host-runbook-body"}`),
	}); err != nil {
		t.Fatal(err)
	}

	workonOut, serr, err := runAr("workon", "demo-service")
	if err != nil {
		t.Fatalf("ar.py workon failed: %v err=%s", err, serr)
	}
	for _, mustHave := range []string{
		"project/demo-service",
		"host/home-nas",
		"python3 ar.py get host/home-nas",
		"[已就绪] `credential/demo-api-key`",
		"[未放行] `credential/ungranted-prod-secret`",
		"[可拉取] `deploy/demo-service`",
		"运行 go test ./...",
	} {
		if !strings.Contains(workonOut, mustHave) {
			t.Fatalf("workon output missing %q:\n%s", mustHave, workonOut)
		}
	}
	if strings.Contains(workonOut, "host-runbook-body") {
		t.Fatalf("workon must not expand host runbook_md:\n%s", workonOut)
	}

	// 验证 status：刚推送过的 deployDir 应为干净同步，修改文件后应检出本地未推送变更
	statusClean, serr, err := runAr("status", workDir)
	if err != nil {
		t.Fatalf("ar.py status clean failed: %v err=%s", err, serr)
	}
	if !strings.Contains(statusClean, "本地干净") || !strings.Contains(statusClean, "deploy/demo-service") {
		t.Fatalf("unexpected clean status output:\n%s", statusClean)
	}

	if err := os.WriteFile(filepath.Join(pulledDir, "extra.env.example"), []byte("PORT=8080\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	statusDirty, serr, err := runAr("status", workDir)
	if err != nil {
		t.Fatalf("ar.py status dirty failed: %v err=%s", err, serr)
	}
	if !strings.Contains(statusDirty, "本地修改 +1 ~0 -0") || !strings.Contains(statusDirty, "extra.env.example") {
		t.Fatalf("unexpected dirty status output:\n%s", statusDirty)
	}
}
