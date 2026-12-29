package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"assetroom/internal/sqlitedb"
)

// BackupDatabase 使用 SQLite 在线 VACUUM INTO 导出一致性快照，并以只读模式校验 PRAGMA quick_check 后原子落盘。
func BackupDatabase(ctx context.Context, dbPath, destPath string) error {
	dbPath = strings.TrimSpace(dbPath)
	destPath = strings.TrimSpace(destPath)
	if dbPath == "" || destPath == "" {
		return errors.New("backup: 缺少源数据库或目标路径")
	}
	absDB, err := filepath.Abs(dbPath)
	if err != nil {
		return err
	}
	absDest, err := filepath.Abs(destPath)
	if err != nil {
		return err
	}
	if absDB == absDest {
		return errors.New("backup: 目标路径不能与源数据库相同")
	}

	srcInfo, err := os.Stat(absDB)
	if err != nil {
		return fmt.Errorf("backup: 源数据库不可访问: %w", err)
	}
	if destInfo, derr := os.Stat(absDest); derr == nil {
		if destInfo.IsDir() {
			return errors.New("backup: 目标路径不能为目录")
		}
		if os.SameFile(srcInfo, destInfo) {
			return errors.New("backup: 目标路径不能指向源数据库")
		}
	}
	if err := os.MkdirAll(filepath.Dir(absDest), 0o755); err != nil {
		return err
	}

	rnd := make([]byte, 8)
	if _, err := rand.Read(rnd); err != nil {
		return err
	}
	tmpPath := filepath.Join(filepath.Dir(absDest), ".assetroom-backup-"+hex.EncodeToString(rnd)+".tmp")
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	srcDB, err := sqlitedb.Open(absDB)
	if err != nil {
		return fmt.Errorf("backup: 打开源数据库失败: %w", err)
	}
	_, execErr := srcDB.ExecContext(ctx, "VACUUM INTO ?", tmpPath)
	_ = srcDB.Close()
	if execErr != nil {
		return fmt.Errorf("backup: VACUUM INTO 执行失败: %w", execErr)
	}

	if err := verifyBackupDatabase(ctx, tmpPath); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, absDest); err != nil {
		return fmt.Errorf("backup: 原子落盘失败: %w", err)
	}
	cleanup = false
	return nil
}

func verifyBackupDatabase(ctx context.Context, path string) error {
	chkDB, err := sqlitedb.OpenReadPool(path)
	if err != nil {
		return fmt.Errorf("backup: 打开备份库失败: %w", err)
	}
	defer chkDB.Close()

	var quickCheck string
	if err := chkDB.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&quickCheck); err != nil {
		return fmt.Errorf("backup: quick_check 失败: %w", err)
	}
	if strings.ToLower(strings.TrimSpace(quickCheck)) != "ok" {
		return fmt.Errorf("backup: 完整性校验未通过: %s", quickCheck)
	}

	var userVersion int
	if err := chkDB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&userVersion); err != nil || userVersion <= 0 {
		return fmt.Errorf("backup: schema 版本异常 (%d)", userVersion)
	}
	return nil
}
