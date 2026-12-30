package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"assetroom/internal/store"
)

func TestArchivedProjectHiddenFromDefaultsAndRestorable(t *testing.T) {
	e := newSyncEnv(t)
	e.put(store.PutAssetInput{Kind: "project", Slug: "secret-app", Title: "未授权项目", Tags: []string{"personal", "sensitive"},
		Spec: json.RawMessage(`{"archive":{"archived_at":1000,"reason":"hidden-reason"}}`)})
	auth := []string{"--url", e.ts.URL, "--token", e.token}
	run := func(ok bool, args ...string) string {
		t.Helper()
		out, errOut, err := e.run(append(append([]string{}, auth...), args...)...)
		if (err == nil) != ok {
			t.Fatalf("%v: err=%v\n%s\n%s", args, err, out, errOut)
		}
		return out + errOut
	}
	want := func(text string, present bool, subs ...string) {
		t.Helper()
		for _, s := range subs {
			if strings.Contains(text, s) != present {
				t.Fatalf("contains(%q) 应为 %v:\n%s", s, present, text)
			}
		}
	}

	run(true, "archive", "app", "--reason", "被取代", "--location", "示例仓库", "--restore", "重新部署", "--date", "2026-01-02")
	for _, args := range [][]string{{"overview"}, {"overview", "--json"}, {"list"}, {"export", "projects"}} {
		want(run(true, args...), false, "project/app", `"slug":"app"`, "被取代", "secret-app")
	}
	want(run(true, "overview"), true, "已归档项目**：1 个")
	archived := run(true, "list", "--archived")
	want(archived, true, "project/app", "归档于 2026-01-02")
	want(archived, false, "secret-app", "host/node-1")
	want(run(true, "workon", "app"), true, "已于 2026-01-02 归档", "被取代", "示例仓库", "重新部署")
	want(run(true, "get", "project/app"), true, `"description": "demo"`)

	// 再次归档只更新填写的内容，保留原日期与位置
	run(true, "archive", "app", "--reason", "新原因")
	want(run(true, "workon", "app"), true, "2026-01-02", "新原因", "示例仓库")

	preview, err := e.st.PreviewEnvironment(context.Background(), store.EnvironmentInput{TemplateID: "personal-dev"})
	if err != nil {
		t.Fatal(err)
	}
	if preview.CountsByKind["project"] != 0 {
		t.Fatalf("归档项目不应计入预览: %v", preview.CountsByKind)
	}

	run(true, "unarchive", "app")
	want(run(true, "list"), true, "project/app")
	want(run(true, "list", "--archived"), true, "无可见资产")
	run(false, "unarchive", "app")
	run(false, "archive", "host/node-1", "--reason", "x")

	for _, bad := range []string{`{"archive":{}}`, `{"archive":{"archived_at":1}}`, `{"archive":{"reason":"x"}}`, `{"archive":"x"}`} {
		if _, _, err := e.st.AdminPutAsset(context.Background(), store.PutAssetInput{Kind: "project", Slug: "bad", Title: "bad", Spec: json.RawMessage(bad)}); err == nil {
			t.Fatalf("应拒绝 %s", bad)
		}
	}
}

func TestReadOnlyEnvCannotArchive(t *testing.T) {
	e := newSyncEnv(t)
	_, token, err := e.st.CreateEnvironment(context.Background(), store.EnvironmentInput{
		Name: "ro", TemplateID: "personal-dev", Permission: store.PermReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out, _, err := e.run("--url", e.ts.URL, "--token", token, "archive", "app", "--reason", "x"); err == nil {
		t.Fatalf("只读环境不应能归档: %s", out)
	}
	out, _, err := e.run("--url", e.ts.URL, "--token", token, "list")
	if err != nil || !strings.Contains(out, "project/app") {
		t.Fatalf("项目应保持在用: %v %s", err, out)
	}
}
