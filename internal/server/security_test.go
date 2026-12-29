package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"assetroom/internal/config"
	"assetroom/internal/store"
)

func TestResponseHardeningAndAuditCoverage(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(store.Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := New(Options{Config: config.NewMemory(config.Config{}), Store: st})
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []store.PutAssetInput{
		{Kind: "file", Slug: "page", Tags: []string{"common"}, InlineFiles: []store.InlineFile{{Path: "page.html", Content: "<script>alert(1)</script>"}}},
		{Kind: "credential", Slug: "demo-key", Tags: []string{"common"}},
	} {
		if _, _, err := st.AdminPutAsset(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	env, token, err := st.CreateEnvironment(ctx, store.EnvironmentInput{Name: "full", TemplateID: "personal-full"})
	if err != nil {
		t.Fatal(err)
	}
	session, err := st.CreateAdminSession(ctx, AdminSessionTTL)
	if err != nil {
		t.Fatal(err)
	}
	do := func(path string, prepare func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		prepare(req)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	asEnv := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
	asAdmin := func(r *http.Request) { r.AddCookie(&http.Cookie{Name: AdminCookieName, Value: session}) }

	for path, prepare := range map[string]func(*http.Request){
		"/api/v1/assets/file/page/raw/page.html":       asEnv,
		"/api/v1/admin/assets/file/page/raw/page.html": asAdmin,
	} {
		rec := do(path, prepare)
		csp := rec.Header().Get("Content-Security-Policy")
		if rec.Code != http.StatusOK || !strings.HasPrefix(csp, "sandbox;") || strings.Contains(csp, "allow-scripts") {
			t.Errorf("%s 未沙箱化: status=%d csp=%q", path, rec.Code, csp)
		}
		if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s 缺少安全响应头: %v", path, rec.Header())
		}
	}

	if rec := do("/api/v1/assets/credential/demo-key/revisions", asEnv); rec.Code != http.StatusOK {
		t.Fatalf("读取历史版本: %d", rec.Code)
	}
	exposed, err := st.ListExposedCredentials(ctx, env.ID)
	if err != nil || len(exposed) != 1 || exposed[0].Slug != "demo-key" {
		t.Errorf("读取凭据历史版本应计入已接触凭据: %+v err=%v", exposed, err)
	}

	for i := 0; i < authMaxPerMin*3; i++ {
		do("/api/v1/whoami", func(r *http.Request) { r.Header.Set("Authorization", "Bearer ar_invalid_token_000") })
	}
	_, total, err := st.ListAuditLogs(ctx, store.AuditFilter{Action: "env_auth_failed"})
	if err != nil || total != authMaxPerMin {
		t.Errorf("超限后的失败鉴权不应继续写入审计表: total=%d err=%v", total, err)
	}
}
