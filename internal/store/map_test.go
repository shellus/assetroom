package store

import (
	"context"
	"path/filepath"
	"testing"

	"assetroom/internal/sqlitedb"
)

func TestMapPositionsAfterUpgradeFromFirstSchema(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := sqlitedb.Open(filepath.Join(dir, "assetroom.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlitedb.Migrate(db, migrations[:1]); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// 连续打开两次：首次升级旧库，再次打开不应重复执行迁移或丢失位置
	for i := 0; i < 2; i++ {
		st, err := Open(Options{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := st.SaveMapPositions(ctx, map[string]MapPosition{"host/node-1": {X: 1, Y: 2}}); err != nil {
				t.Fatal(err)
			}
		}
		m, err := st.AdminAssetMap(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if m.Positions["host/node-1"] != (MapPosition{X: 1, Y: 2}) {
			t.Fatalf("位置未保存: %v", m.Positions)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
