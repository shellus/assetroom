package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"assetroom/internal/store"
)

func TestAdminMapDataAndPositions(t *testing.T) {
	ts, st, adminPass := setupTestServer(t)
	ctx := context.Background()
	put := func(kind, slug, spec string) {
		t.Helper()
		if _, _, err := st.AdminPutAsset(ctx, store.PutAssetInput{Kind: kind, Slug: slug, Title: slug,
			Tags: []string{"personal"}, Spec: json.RawMessage(spec)}); err != nil {
			t.Fatal(err)
		}
	}
	put("host", "map-node", `{"kind":"vm","platform":"linux","runbook_md":"long-runbook","ip":"192.0.2.10"}`)
	put("project", "map-app", `{"purpose":"backup","language":"go","runbook_md":"long-runbook","instances":[{"host":"map-node","runtime":"compose"}]}`)
	put("project", "map-old", `{"archive":{"archived_at":1000,"reason":"停用"}}`)
	put("credential", "map-key", `{"token":"must-not-leak","env":{"K":"must-not-leak"},"private_key":"must-not-leak","usage_md":"must-not-leak","target_host":"map-node","instances":[{"host":"map-node","path":"~/.config/demo"}]}`)

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	do := func(method, path, body, origin string, want int) string {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s %s: status=%d want=%d %s", method, path, body, resp.StatusCode, want, b)
		}
		return string(b)
	}
	const mapPath, posPath = "/api/v1/admin/map", "/api/v1/admin/map/positions"
	valid := `{"positions":{"host/map-node":{"x":10.5,"y":-20},"forge/git.example.com":{"x":1,"y":2}}}`

	// 未登录以及环境授权码都不能访问
	do("GET", mapPath, "", "", http.StatusUnauthorized)
	do("PUT", posPath, valid, ts.URL, http.StatusUnauthorized)
	_, token, err := st.CreateEnvironment(ctx, store.EnvironmentInput{Name: "map-env", TemplateID: "personal-full", Permission: store.PermReadWrite})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", ts.URL+mapPath, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("环境授权码不应能读取地图: %d", resp.StatusCode)
	}

	do("POST", "/api/v1/admin/session", `{"password":"`+adminPass+`"}`, ts.URL, http.StatusOK)
	do("PUT", posPath, valid, "", http.StatusForbidden)

	body := do("GET", mapPath, "", "", http.StatusOK)
	for _, s := range []string{"map-node", "map-app", `"purpose":"backup"`, `"language":"go"`, `"positions":{}`, `"map-key"`, `"target_host":"map-node"`} {
		if !strings.Contains(body, s) {
			t.Fatalf("地图缺少 %s: %s", s, body)
		}
	}
	for _, s := range []string{"long-runbook", "192.0.2.10", "map-old", "must-not-leak"} {
		if strings.Contains(body, s) {
			t.Fatalf("地图不应包含 %s", s)
		}
	}

	positions := func() map[string]store.MapPosition {
		t.Helper()
		var m store.AssetMap
		if err := json.Unmarshal([]byte(do("GET", mapPath, "", "", http.StatusOK)), &m); err != nil {
			t.Fatal(err)
		}
		return m.Positions
	}
	do("PUT", posPath, valid, ts.URL, http.StatusNoContent)
	do("PUT", posPath, `{"positions":{"host/map-node":{"x":30,"y":40}}}`, ts.URL, http.StatusNoContent)
	got := positions()
	if len(got) != 2 || got["host/map-node"] != (store.MapPosition{X: 30, Y: 40}) || got["forge/git.example.com"] != (store.MapPosition{X: 1, Y: 2}) {
		t.Fatalf("应只更新传入的节点: %v", got)
	}
	for _, bad := range []string{`{}`, `{"positions":{}}`, `{"positions":{"credential/x":{"x":1,"y":1}}}`, `{"positions":{"host/x":{"x":1e9,"y":1}}}`} {
		do("PUT", posPath, bad, ts.URL, http.StatusBadRequest)
	}
	do("DELETE", posPath, "", ts.URL, http.StatusNoContent)
	if got := positions(); len(got) != 0 {
		t.Fatalf("重置后应为空: %v", got)
	}
}
