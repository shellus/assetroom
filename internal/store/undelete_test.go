package store

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestUndeleteRestoresContentBeforeDeletion(t *testing.T) {
	ctx := context.Background()
	st, err := Open(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	put := func(base int64, title, spec string, tags ...string) Asset {
		t.Helper()
		sum := title + "简介"
		a, _, err := st.AdminPutAsset(ctx, PutAssetInput{Kind: "project", Slug: "demo", BaseRevision: base,
			Title: title, Summary: &sum, Tags: tags, Spec: json.RawMessage(spec)})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first := put(0, "旧名称", `{"description":"旧"}`, "personal")
	if _, err := st.AdminUndeleteAsset(ctx, "project", "demo", first.Revision); err == nil {
		t.Fatal("未删除的资产不应能撤销删除")
	}
	latest := put(first.Revision, "新名称", `{"description":"新"}`, "company", "sensitive")
	deletedRev, err := st.AdminDeleteAsset(ctx, "project", "demo", latest.Revision, "")
	if err != nil {
		t.Fatal(err)
	}
	var conflict *RevisionConflictError
	if _, err := st.AdminUndeleteAsset(ctx, "project", "demo", latest.Revision); !errors.As(err, &conflict) {
		t.Fatalf("版本过期应冲突: %v", err)
	}
	got, err := st.AdminUndeleteAsset(ctx, "project", "demo", deletedRev)
	if err != nil {
		t.Fatal(err)
	}
	if got.DeletedAt != nil || got.Revision != deletedRev+1 || got.Title != latest.Title || got.Summary != latest.Summary ||
		string(got.Spec) != string(latest.Spec) || !reflect.DeepEqual(got.Tags, latest.Tags) {
		t.Fatalf("应还原为删除前内容:\n%+v\n%+v", latest, got)
	}
}
