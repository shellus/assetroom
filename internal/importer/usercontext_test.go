package importer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"assetroom/internal/store"
)

func TestImportDirectoryKeepsMetadataOnUpdate(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(store.Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dir := t.TempDir()
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "app.conf"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("v1")
	first, err := ImportDirectoryAsset(ctx, st, DirectoryImportOptions{
		Kind: "deploy", Slug: "demo", Title: "示例部署", Summary: "示例摘要", Dir: dir,
		Tags: []string{"personal", "sensitive"}, Spec: json.RawMessage(`{"target_host":"node-1"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	write("v2")
	got, err := ImportDirectoryAsset(ctx, st, DirectoryImportOptions{Kind: "deploy", Slug: "demo", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != first.Title || got.Summary != first.Summary || len(got.Tags) != 2 || string(got.Spec) != string(first.Spec) {
		t.Fatalf("metadata must be kept, got %+v", got)
	}
	if got.Files[0].SHA256 == first.Files[0].SHA256 {
		t.Fatal("file content was not updated")
	}

	for kind, want := range map[string]int{"deploy": 0, "skill": 1} {
		a, err := ImportDirectoryAsset(ctx, st, DirectoryImportOptions{Kind: kind, Slug: "fresh", Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		if len(a.Tags) != want || a.Title != "fresh" {
			t.Fatalf("unexpected defaults for new %s: %+v", kind, a)
		}
	}
}
