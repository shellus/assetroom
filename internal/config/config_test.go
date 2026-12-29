package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestLoadUpgradesUnicodePlaintextAndPreservesComments(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	secret := "资产室-初始密码-αβγ-123"
	orig := `# 顶部注释应保留
version: 1
listen: "127.0.0.1:8090"
data_dir: "./data"
# 文件大小限制注释
max_file_bytes: 20971520
trusted_proxies:
  - "127.0.0.1/32"
admin:
  # 管理员密码注释
  password: "` + secret + `"
`
	if err := os.WriteFile(cfgPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	mgr, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	cur := mgr.Current()
	if !strings.HasPrefix(cur.AdminPasswordHash, "$2a$12$") && !strings.HasPrefix(cur.AdminPasswordHash, "$2b$12$") {
		t.Fatalf("unexpected hash prefix: %s", cur.AdminPasswordHash[:7])
	}
	if !VerifyPassword(cur.AdminPasswordHash, secret) {
		t.Fatalf("VerifyPassword returned false for upgraded Unicode password")
	}

	afterBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	after := string(afterBytes)
	if strings.Contains(after, secret) {
		t.Fatalf("plaintext secret remained on disk after upgrade")
	}
	for _, wantComment := range []string{"# 顶部注释应保留", "# 文件大小限制注释", "# 管理员密码注释"} {
		if !strings.Contains(after, wantComment) {
			t.Fatalf("comment %q was not preserved", wantComment)
		}
	}
	// 字段顺序保持不变
	if !(strings.Index(after, "version:") < strings.Index(after, "listen:") &&
		strings.Index(after, "listen:") < strings.Index(after, "data_dir:") &&
		strings.Index(after, "data_dir:") < strings.Index(after, "admin:")) {
		t.Fatalf("field order changed unexpectedly:\n%s", after)
	}

	// 再次加载不应重复生成新哈希
	mgr2, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("second Load failed: %v", err)
	}
	if mgr2.Current().AdminPasswordHash != cur.AdminPasswordHash {
		t.Fatalf("hash changed on second load")
	}
}

func TestAllowedAndRejectedBcryptPrefixes(t *testing.T) {
	baseHash, err := bcrypt.GenerateFromPassword([]byte("synthetic-pass-123"), 10)
	if err != nil {
		t.Fatal(err)
	}
	tail := string(baseHash)[4:] // 去掉 "$2a$"

	for _, prefix := range []string{"$2a$", "$2b$", "$2y$"} {
		dir := t.TempDir()
		p := filepath.Join(dir, "config.yaml")
		h := prefix + tail
		content := "version: 1\nlisten: \"127.0.0.1:8090\"\ndata_dir: \"./data\"\nadmin:\n  password: \"" + h + "\"\n"
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		mgr, err := Load(p)
		if err != nil {
			t.Fatalf("expected prefix %s to pass, got error: %v", prefix, err)
		}
		if !VerifyPassword(mgr.Current().AdminPasswordHash, "synthetic-pass-123") {
			t.Fatalf("VerifyPassword failed for prefix %s", prefix)
		}
	}

	for _, bad := range []string{"$2x$" + tail, "$2$" + tail, "$2b$12$short", "$2a$99$" + tail[3:]} {
		dir := t.TempDir()
		p := filepath.Join(dir, "config.yaml")
		content := "version: 1\nlisten: \"127.0.0.1:8090\"\ndata_dir: \"./data\"\nadmin:\n  password: \"" + bad + "\"\n"
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(p)
		if err == nil {
			t.Fatalf("expected invalid $2* value %q to be rejected", bad)
		}
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("error leaked secret value")
		}
	}
}

func Test72ByteBoundaryInConfigAndVerify(t *testing.T) {
	exact72 := strings.Repeat("a", 72)
	over73 := exact72 + "b"

	dir := t.TempDir()
	pOver := filepath.Join(dir, "over.yaml")
	contentOver := "version: 1\nlisten: \"127.0.0.1:8090\"\ndata_dir: \"./data\"\nadmin:\n  password: \"" + over73 + "\"\n"
	if err := os.WriteFile(pOver, []byte(contentOver), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(pOver); err == nil {
		t.Fatalf("expected >72 byte password in config to fail")
	} else if strings.Contains(err.Error(), exact72) {
		t.Fatalf("error leaked password")
	}

	pExact := filepath.Join(dir, "exact.yaml")
	contentExact := "version: 1\nlisten: \"127.0.0.1:8090\"\ndata_dir: \"./data\"\nadmin:\n  password: \"" + exact72 + "\"\n"
	if err := os.WriteFile(pExact, []byte(contentExact), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr, err := Load(pExact)
	if err != nil {
		t.Fatalf("expected 72-byte password to succeed: %v", err)
	}
	if !VerifyPassword(mgr.Current().AdminPasswordHash, exact72) {
		t.Fatalf("expected exact 72-byte password to verify")
	}
	// 防止 bcrypt 截断绕过：73 字节带相同前 72 字节必须拒绝
	if VerifyPassword(mgr.Current().AdminPasswordHash, over73) {
		t.Fatalf("VerifyPassword accepted >72 byte truncated input")
	}
}

func TestConcurrentUpgradeAndAtomicFailureSafety(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	orig := "version: 1\nlisten: \"127.0.0.1:8090\"\ndata_dir: \"./data\"\nadmin:\n  password: \"concurrent-init-pass\"\n"
	if err := os.WriteFile(cfgPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. 原子替换失败时原文件保持不变
	_, err := loadWithOptions(cfgPath, 2*time.Second, 10*time.Second, func(_, _ string) error {
		return errors.New("simulated rename failure")
	})
	if err == nil {
		t.Fatalf("expected failed rename to reject startup")
	}
	rawDisk, _ := os.ReadFile(cfgPath)
	if string(rawDisk) != orig {
		t.Fatalf("failed rename modified original config file")
	}

	// 2. 包含未知字段时拒绝且不改写原文件
	badPath := filepath.Join(dir, "unknown.yaml")
	badOrig := orig + "unknown_extra_field: true\n"
	if err := os.WriteFile(badPath, []byte(badOrig), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(badPath); err == nil {
		t.Fatalf("expected unknown field to be rejected")
	}
	badAfter, _ := os.ReadFile(badPath)
	if string(badAfter) != badOrig {
		t.Fatalf("unknown field check modified original file")
	}

	// 3. 并发首次加载只升级一次，所有调用读到同一份最终哈希
	const workers = 6
	hashes := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			m, lerr := Load(cfgPath)
			if lerr != nil {
				errs[idx] = lerr
				return
			}
			hashes[idx] = m.Current().AdminPasswordHash
		}(i)
	}
	wg.Wait()
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if hashes[i] == "" || hashes[i] != hashes[0] {
			t.Fatalf("worker %d saw different hash %q vs %q", i, hashes[i], hashes[0])
		}
	}
}

func TestExampleConfigIsRejectedUntilPasswordChanged(t *testing.T) {
	example, err := os.ReadFile(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, example, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "占位值") {
		t.Fatalf("示例配置未修改密码时应拒绝启动，得到 %v", err)
	}
	changed := strings.Replace(string(example), examplePassword, "my-own-password", 1)
	if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("修改密码后应可启动: %v", err)
	}
}
