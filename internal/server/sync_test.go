package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"assetroom/internal/store"
)

type syncEnv struct {
	t      *testing.T
	ts     *httptest.Server
	st     *store.Store
	py     string
	script string
	home   string
	envID  string
	token  string
}

func newSyncEnv(t *testing.T) *syncEnv {
	t.Helper()
	py := "python"
	if _, err := exec.LookPath(py); err != nil {
		py = "python3"
	}
	if _, err := exec.LookPath(py); err != nil {
		t.Skip("python not installed in test runner")
	}
	ts, st, _ := setupTestServer(t)
	script, err := filepath.Abs(filepath.Join("..", "bootstrap", "ar.py"))
	if err != nil {
		t.Fatal(err)
	}
	e := &syncEnv{t: t, ts: ts, st: st, py: py, script: script, home: filepath.Join(t.TempDir(), "home")}
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(e.home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.putSkill("demo-skill", 0, map[string]string{"SKILL.md": skillMD("v1"), "scripts/run.py": "print(1)\n", "old.md": "old\n"})
	e.put(store.PutAssetInput{Kind: "profile", Slug: "owner", Title: "规则", Tags: []string{"common"},
		Spec: json.RawMessage(`{"conventions_md":"通用规则","conventions_extra":{"codex":"仅 Codex"}}`)})
	e.put(store.PutAssetInput{Kind: "project", Slug: "app", Title: "App", Tags: []string{"personal"},
		Spec: json.RawMessage(`{"name":"App","description":"demo","host":"node-1"}`)})
	e.put(store.PutAssetInput{Kind: "host", Slug: "node-1", Title: "节点", Tags: []string{"personal"}, Spec: json.RawMessage(`{}`)})
	e.put(store.PutAssetInput{Kind: "credential", Slug: "api", Title: "密钥", Tags: []string{"personal"},
		Spec:        json.RawMessage(`{"env":{"SYNTH_KEY":"synthetic-value"}}`),
		InlineFiles: []store.InlineFile{{Path: "id_demo", Content: "synthetic-key-file\n"}}, ReplaceFiles: true})
	e.put(store.PutAssetInput{Kind: "credential", Slug: "hidden", Title: "未授权", Tags: []string{"personal", "sensitive"},
		Spec: json.RawMessage(`{"token":"must-not-leak"}`)})
	env, tok, err := st.CreateEnvironment(context.Background(), store.EnvironmentInput{
		Name: "sync", TemplateID: "personal-dev", Permission: store.PermReadWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.envID, e.token = env.ID, tok
	return e
}

func (e *syncEnv) put(in store.PutAssetInput) {
	e.t.Helper()
	if _, _, err := e.st.AdminPutAsset(context.Background(), in); err != nil {
		e.t.Fatal(err)
	}
}

func (e *syncEnv) putSkill(slug string, base int64, files map[string]string) {
	e.t.Helper()
	in := store.PutAssetInput{Kind: "skill", Slug: slug, BaseRevision: base, Title: slug, Tags: []string{"common"}, ReplaceFiles: true}
	for p, c := range files {
		in.InlineFiles = append(in.InlineFiles, store.InlineFile{Path: p, Content: c})
	}
	e.put(in)
}

func (e *syncEnv) run(args ...string) (string, string, error) {
	cmd := exec.Command(e.py, append([]string{e.script}, args...)...)
	cmd.Dir = e.t.TempDir()
	for _, kv := range os.Environ() {
		switch strings.SplitN(kv, "=", 2)[0] {
		case "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "ASSETROOM_CACHE_DIR":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "ASSETROOM_URL="+e.ts.URL, "ASSETROOM_TOKEN="+e.token, "HOME="+e.home, "USERPROFILE="+e.home,
		"PYTHONIOENCODING=utf-8", "PYTHONDONTWRITEBYTECODE=1", "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1")
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	return out.String(), errOut.String(), err
}

func (e *syncEnv) must(args ...string) (string, string) {
	e.t.Helper()
	out, serr, err := e.run(args...)
	if err != nil {
		e.t.Fatalf("ar.py %v failed: %v\nstdout=%s\nstderr=%s", args, err, out, serr)
	}
	return out, serr
}

func (e *syncEnv) path(rel string) string { return filepath.Join(e.home, filepath.FromSlash(rel)) }

func (e *syncEnv) read(rel string) string {
	b, err := os.ReadFile(e.path(rel))
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func (e *syncEnv) write(rel, content string) {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Dir(e.path(rel)), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(e.path(rel), []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *syncEnv) want(rel, content string) {
	e.t.Helper()
	if got := e.read(rel); got != content {
		e.t.Fatalf("%s = %q, want %q", rel, got, content)
	}
}

func skillMD(body string) string {
	return "---\nname: demo\ndescription: demo\n---\n" + body + "\n"
}

func TestPushValidatesSkill(t *testing.T) {
	t.Parallel()
	e := newSyncEnv(t)
	e.must("sync")
	dir := e.path(".claude/skills/demo-skill")
	reject := func(content, want string) {
		t.Helper()
		e.write(".claude/skills/demo-skill/SKILL.md", content)
		if _, serr, err := e.run("push", dir); err == nil || !strings.Contains(serr, want) {
			t.Fatalf("应拒绝推送（%s）: %v %s", want, err, serr)
		}
	}
	reject("没有元数据\n", "YAML 元数据")
	reject("---\nname: demo\n---\n", "name 与 description")
	if err := os.Remove(e.path(".claude/skills/demo-skill/SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if _, serr, err := e.run("push", dir); err == nil || !strings.Contains(serr, "缺少 SKILL.md") {
		t.Fatalf("应拒绝缺少 SKILL.md: %v %s", err, serr)
	}

	// Windows 换行符在推送时统一，推送后本地与服务端一致
	e.write(".claude/skills/demo-skill/SKILL.md", strings.ReplaceAll(skillMD("v2"), "\n", "\r\n"))
	e.must("push", dir)
	e.want(".claude/skills/demo-skill/SKILL.md", skillMD("v2"))
	if _, serr := e.must("sync"); strings.Contains(serr, "本地修改") {
		t.Fatalf("推送后不应仍显示本地修改: %s", serr)
	}
	e.want(".agents/skills/demo-skill/SKILL.md", skillMD("v2"))

	if _, err := e.st.AdminBatchUpdateTags(context.Background(), []store.AssetRef{{Kind: "skill", Slug: "demo-skill"}}, []string{"vendor"}, nil); err != nil {
		t.Fatal(err)
	}
	e.must("sync")
	reject(skillMD("hack"), "第三方技能")
	e.must("push", dir, "--vendor")
}

func TestSyncInstallsAndUpdatesIncrementally(t *testing.T) {
	t.Parallel()
	e := newSyncEnv(t)
	e.must("sync")
	e.want(".claude/skills/demo-skill/SKILL.md", skillMD("v1"))
	e.want(".agents/skills/demo-skill/scripts/run.py", "print(1)\n")
	e.want(".claude/CLAUDE.md", "通用规则\n")
	e.want(".codex/AGENTS.md", "通用规则\n\n仅 Codex\n")
	if !strings.HasPrefix(e.read(".local/bin/ar.py"), "#!") {
		t.Fatal("sync 应把 ar.py 安装到固定位置")
	}
	if _, err := os.Stat(e.path(".gemini")); err == nil {
		t.Fatal("未安装的 Agent 不应生成目录")
	}
	creds, err := e.st.ListExposedCredentials(context.Background(), e.envID)
	if err != nil || len(creds) != 1 || creds[0].Slug != "api" {
		t.Fatalf("同步的凭据应计入已接触清单且不含未授权凭据: %+v %v", creds, err)
	}

	if out, _ := e.must("sync"); !strings.Contains(out, "更新 0 项") {
		t.Fatalf("无变化时不应重新下载: %s", out)
	}

	// 更新只替换受管文件，保留运行时产物
	e.write(".claude/skills/demo-skill/node_modules/dep/index.js", "dep\n")
	e.putSkill("demo-skill", 1, map[string]string{"SKILL.md": skillMD("v2"), "scripts/run.py": "print(1)\n"})
	if out, _ := e.must("sync"); !strings.Contains(out, "更新 1 项") {
		t.Fatalf("应只更新 1 项: %s", out)
	}
	e.want(".claude/skills/demo-skill/SKILL.md", skillMD("v2"))
	e.want(".claude/skills/demo-skill/old.md", "<missing>")
	e.want(".claude/skills/demo-skill/node_modules/dep/index.js", "dep\n")

	// 仅改标签也会刷新缓存
	if _, err := e.st.AdminBatchUpdateTags(context.Background(), []store.AssetRef{{Kind: "host", Slug: "node-1"}}, []string{"extra"}, nil); err != nil {
		t.Fatal(err)
	}
	e.must("sync")
	e.ts.Close()
	if out, _ := e.must("list", "--tag", "extra"); !strings.Contains(out, "host/node-1") {
		t.Fatalf("缓存未反映标签变化: %s", out)
	}
}

func TestSyncProtectsLocalContent(t *testing.T) {
	t.Parallel()
	e := newSyncEnv(t)
	// 其他工具已安装的技能与指令：默认不碰，--adopt 才接管
	e.write(".claude/skills/demo-skill/SKILL.md", "other tool\n")
	e.write(".claude/CLAUDE.md", "other rules\n")
	_, serr := e.must("sync")
	e.want(".claude/skills/demo-skill/SKILL.md", "other tool\n")
	e.want(".claude/CLAUDE.md", "other rules\n")
	if strings.Count(serr, "--adopt") != 2 {
		t.Fatalf("应提示两处未接管内容: %s", serr)
	}
	e.must("sync", "--adopt")
	e.want(".claude/skills/demo-skill/SKILL.md", skillMD("v1"))
	e.want(".claude/CLAUDE.md", "通用规则\n")

	// 本地修改在更新、接管和资产删除时都保留，可直接推送
	e.write(".claude/skills/demo-skill/SKILL.md", skillMD("local edit"))
	e.write(".claude/CLAUDE.md", "local rules\n")
	e.putSkill("other-skill", 0, map[string]string{"SKILL.md": "x\n"})
	if _, serr := e.must("sync", "--adopt"); !strings.Contains(serr, "未推送的本地修改: SKILL.md") {
		t.Fatalf("应提示本地修改: %s", serr)
	}
	e.want(".claude/skills/demo-skill/SKILL.md", skillMD("local edit"))
	e.want(".claude/CLAUDE.md", "local rules\n")
	e.write(".claude/skills/demo-skill/__pycache__/run.pyc", "cache")
	e.must("push", e.path(".claude/skills/demo-skill"), "-m", "改进")
	a, err := e.st.AdminGetAsset(context.Background(), "skill", "demo-skill")
	if err != nil || a.Revision != 2 || len(a.Files) != 3 {
		t.Fatalf("推送结果异常（不应包含运行时产物）: %+v %v", a, err)
	}
	e.must("sync")
	e.want(".agents/skills/demo-skill/SKILL.md", skillMD("local edit"))

	e.write(".agents/skills/demo-skill/SKILL.md", "unpushed\n")
	if _, err := e.st.AdminDeleteAsset(context.Background(), "skill", "demo-skill", 2, ""); err != nil {
		t.Fatal(err)
	}
	e.must("sync")
	e.want(".claude/skills/demo-skill/SKILL.md", "<missing>")
	e.want(".agents/skills/demo-skill/SKILL.md", "unpushed\n")
}

func TestSyncFailureNeverRemovesContent(t *testing.T) {
	t.Parallel()
	e := newSyncEnv(t)
	e.must("sync")

	// 中断后重跑：磁盘已是新内容但状态仍为进行中，不应误判为本地修改
	state := e.path(".claude/skills/demo-skill/.assetroom-state.json")
	var m map[string]any
	b, _ := os.ReadFile(state)
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m["pending_files"] = m["files"]
	m["files"] = map[string]string{"SKILL.md": "0000", "scripts/run.py": "0000"}
	b, _ = json.Marshal(m)
	_ = os.WriteFile(state, b, 0o644)
	if _, serr := e.must("sync"); strings.Contains(serr, "本地修改") {
		t.Fatalf("中断恢复被误判: %s", serr)
	}
	if strings.Contains(e.read(".claude/skills/demo-skill/.assetroom-state.json"), "pending_files") {
		t.Fatal("恢复后仍标记为进行中")
	}

	// 可见资产清零时保留本地内容
	refs := []store.AssetRef{{Kind: "skill", Slug: "demo-skill"}, {Kind: "profile", Slug: "owner"}, {Kind: "project", Slug: "app"},
		{Kind: "host", Slug: "node-1"}, {Kind: "credential", Slug: "api"}}
	in := store.EnvironmentInput{Name: "sync", TemplateID: "personal-dev", Permission: store.PermReadWrite, ExcludeAssets: refs}
	if _, err := e.st.UpdateEnvironment(context.Background(), e.envID, in); err != nil {
		t.Fatal(err)
	}
	if _, serr, err := e.run("sync"); err == nil || !strings.Contains(serr, "0 项可见资产") {
		t.Fatalf("应拒绝清空: %v %s", err, serr)
	}
	e.want(".claude/skills/demo-skill/SKILL.md", skillMD("v1"))

	// 收回单项授权：对应技能移除
	in.ExcludeAssets = refs[:1]
	if _, err := e.st.UpdateEnvironment(context.Background(), e.envID, in); err != nil {
		t.Fatal(err)
	}
	e.must("sync")
	e.want(".claude/skills/demo-skill/SKILL.md", "<missing>")

	// 授权码撤销：报错、不删除、也不回退到缓存
	if _, err := e.st.RevokeEnvironment(context.Background(), e.envID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.run("sync"); err == nil {
		t.Fatal("撤销后 sync 应失败")
	}
	if out, _, err := e.run("get", "credential/api"); err == nil {
		t.Fatalf("撤销后不应从缓存读取: %s", out)
	}
	if _, serr := e.must("sync", "--if-stale", "0s"); !strings.Contains(serr, "继续使用现有内容") {
		t.Fatalf("--if-stale 失败应仅提示: %s", serr)
	}
	e.want(".claude/CLAUDE.md", "通用规则\n")
}

func TestOfflineReadsFromCache(t *testing.T) {
	t.Parallel()
	e := newSyncEnv(t)
	e.must("sync", "--target", "none")
	online := map[string]string{}
	reads := [][]string{
		{"whoami"}, {"overview"}, {"overview", "--full"}, {"list", "--kind", "project,host"}, {"list", "--q", "app"}, {"list", "--tag", "personal", "--tag", "common"},
		{"get", "project/app"}, {"get", "skill/demo-skill", "--raw", "scripts/run.py"}, {"get", "credential/api", "--env-export"},
		{"export", "hosts"}, {"export", "projects"}, {"workon", "app"},
		{"exec", "--cred", "api", "--", e.py, "-c", "import os;print(os.environ['SYNTH_KEY'], open(os.environ['ASSETROOM_CRED_FILE_API']).read())"},
	}
	for _, args := range reads {
		online[strings.Join(args, " ")], _ = e.must(args...)
	}
	e.ts.Close()
	var wg sync.WaitGroup // Windows 上每次连接被拒约耗时 2 秒，并发执行
	for _, args := range reads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, serr, err := e.run(args...)
			if want := online[strings.Join(args, " ")]; err != nil || out != want {
				t.Errorf("离线 %v 与在线输出不一致: %v\n在线:%s\n离线:%s\n%s", args, err, want, out, serr)
			}
			if strings.Count(serr, "离线缓存") != 1 {
				t.Errorf("离线 %v 应提示一次缓存时间: %s", args, serr)
			}
		}()
	}
	wg.Wait()
	dir := filepath.Join(t.TempDir(), "pulled")
	e.must("pull", "skill/demo-skill", "-o", dir)
	if b, _ := os.ReadFile(filepath.Join(dir, "SKILL.md")); string(b) != skillMD("v1") {
		t.Fatalf("离线 pull 内容错误: %q", b)
	}
	if _, serr, err := e.run("set", "project/app", "--title", "改"); err == nil || !strings.Contains(serr, "offline_read_only") {
		t.Fatalf("离线写入应拒绝: %v %s", err, serr)
	}
	if out, serr, err := e.run("get", "credential/hidden"); err == nil || strings.Contains(out+serr, "must-not-leak") {
		t.Fatalf("缓存泄露未授权凭据: %s %s", out, serr)
	}
	if _, _, err := e.run("sync"); err == nil {
		t.Fatal("离线 sync 应失败")
	}
}

func TestSyncStaleCheckIsolationAndLogout(t *testing.T) {
	t.Parallel()
	e := newSyncEnv(t)
	iso := filepath.Join(t.TempDir(), "iso")
	e.must("sync", "--home", iso, "--target", "claude")
	if _, err := os.Stat(filepath.Join(iso, ".claude", "skills", "demo-skill", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	e.want(".claude/skills/demo-skill/SKILL.md", "<missing>")
	if _, err := os.Stat(e.path(".cache")); err == nil {
		t.Fatal("--home 不应写入真实用户目录")
	}

	e.must("sync")
	e.putSkill("demo-skill", 1, map[string]string{"SKILL.md": skillMD("v2")})
	e.must("sync", "--if-stale", "1h")
	e.want(".claude/skills/demo-skill/SKILL.md", skillMD("v1"))
	if out, _ := e.must("sync", "--if-stale", "0s"); strings.Contains(out, "已同步") {
		t.Fatalf("会话启动调用应保持安静: %s", out)
	}
	e.want(".claude/skills/demo-skill/SKILL.md", skillMD("v2"))

	e.write(".agents/skills/demo-skill/SKILL.md", "unpushed\n")
	e.must("logout")
	e.want(".claude/skills/demo-skill/SKILL.md", "<missing>")
	e.want(".claude/CLAUDE.md", "<missing>")
	e.want(".agents/skills/demo-skill/SKILL.md", "unpushed\n")
	left, _ := filepath.Glob(e.path(".cache/assetroom/*/index.json"))
	if len(left) != 0 {
		t.Fatalf("logout 后仍有缓存: %v", left)
	}

	// 缓存不得落在 Git 工作区内
	if err := os.MkdirAll(e.path(".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, serr, err := e.run("sync"); err == nil || !strings.Contains(serr, "Git 工作区") {
		t.Fatalf("应拒绝写入 Git 工作区: %v %s", err, serr)
	}
}
