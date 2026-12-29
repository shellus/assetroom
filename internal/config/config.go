// Package config 管理 config.yaml 的严格 Schema 校验、管理员密码 bcrypt 自动升级与跨进程加锁原子写回。
package config

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
)

const (
	MaxConfigFileBytes     = 256 << 10 // 256 KiB
	DefaultMaxFileBytes    = 20 << 20  // 20 MiB
	DefaultMaxArchiveBytes = 50 << 20  // 50 MiB
	hardMaxArchiveBytes    = 500 << 20 // 500 MiB 安全上限
	BcryptMaxBytes         = 72
	BcryptCost             = 12
	examplePassword        = "CHANGE_ME_ADMIN_PASSWORD" // 与 config.example.yaml 一致
	defaultLockTimeout     = 5 * time.Second
	defaultLockStale       = 30 * time.Second
)

var (
	bcryptHashRE  = regexp.MustCompile(`^\$2[aby]\$(0[4-9]|[12][0-9]|3[01])\$[./A-Za-z0-9]{53}$`)
	dangerousKeys = map[string]bool{
		"__proto__":   true,
		"constructor": true,
		"prototype":   true,
	}
	ErrCurrentPasswordMismatch = errors.New("config: 当前管理员密码不正确")
	ErrInvalidNewPassword      = errors.New("config: 新密码长度必须为 8 至 72 UTF-8 字节")
)

// Config 是服务端运行时生效配置（只保存管理员密码 bcrypt hash，不保存明文）。
type Config struct {
	Listen            string
	DataDir           string
	MaxFileBytes      int64
	MaxArchiveBytes   int64
	TrustedProxies    []netip.Prefix
	AdminPasswordHash string
}

type rawConfig struct {
	Version         int            `yaml:"version"`
	Listen          string         `yaml:"listen"`
	DataDir         string         `yaml:"data_dir"`
	MaxFileBytes    *int64         `yaml:"max_file_bytes"`
	MaxArchiveBytes *int64         `yaml:"max_archive_bytes"`
	TrustedProxies  []string       `yaml:"trusted_proxies"`
	Admin           rawAdminConfig `yaml:"admin"`
}

type rawAdminConfig struct {
	Password string `yaml:"password"`
}

// Manager 是服务端配置的唯一读写边界。
type Manager struct {
	path        string
	baseDir     string
	lockTimeout time.Duration
	lockStale   time.Duration
	renameFn    func(oldpath, newpath string) error

	mu  sync.RWMutex
	cfg Config
}

// Load 读取并严格校验 config.yaml；若 admin.password 为明文则以 bcrypt cost 12 哈希并原子回写原文件。
func Load(path string) (*Manager, error) {
	return loadWithOptions(path, defaultLockTimeout, defaultLockStale, os.Rename)
}

func loadWithOptions(path string, lockTimeout, lockStale time.Duration, renameFn func(string, string) error) (*Manager, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("config: 解析路径失败: %w", err)
	}
	m := &Manager{
		path:        absPath,
		baseDir:     filepath.Dir(absPath),
		lockTimeout: lockTimeout,
		lockStale:   lockStale,
		renameFn:    renameFn,
	}

	_, _, cfg, needsUpgrade, err := m.readAndValidate()
	if err != nil {
		return nil, err
	}
	if !needsUpgrade {
		m.cfg = cfg
		return m, nil
	}

	// 需要明文升级时获取跨进程锁并在锁内重读，保证并发首次启动只产生一次升级与同一份最终哈希。
	unlock, err := m.acquireLock()
	if err != nil {
		return nil, err
	}
	defer unlock()

	raw, doc, cfg, needsUpgrade, err := m.readAndValidate()
	if err != nil {
		return nil, err
	}
	if !needsUpgrade {
		m.cfg = cfg
		return m, nil
	}

	hashBytes, err := bcrypt.GenerateFromPassword([]byte(raw.Admin.Password), BcryptCost)
	if err != nil {
		return nil, errors.New("config: 生成管理员密码哈希失败")
	}
	hashStr := string(hashBytes)

	if err := setMappingScalarPath(doc, []string{"admin", "password"}, hashStr, "!!str"); err != nil {
		return nil, fmt.Errorf("config: 更新配置节点失败: %w", err)
	}
	if err := m.writeDocAtomic(doc); err != nil {
		return nil, fmt.Errorf("config: 管理员密码升级写回失败: %w", err)
	}
	cfg.AdminPasswordHash = hashStr
	m.cfg = cfg
	return m, nil
}

// NewMemory 创建纯内存配置管理器（用于单元测试）。
func NewMemory(cfg Config) *Manager {
	if cfg.MaxFileBytes <= 0 {
		cfg.MaxFileBytes = DefaultMaxFileBytes
	}
	if cfg.MaxArchiveBytes <= 0 {
		cfg.MaxArchiveBytes = DefaultMaxArchiveBytes
	}
	return &Manager{cfg: cfg}
}

// Current 返回当前配置的只读副本。
func (m *Manager) Current() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cp := m.cfg
	if len(m.cfg.TrustedProxies) > 0 {
		cp.TrustedProxies = append([]netip.Prefix(nil), m.cfg.TrustedProxies...)
	}
	return cp
}

// UpdateAdminPassword 校验当前密码并以 bcrypt cost 12 原子更新管理员密码。
func (m *Manager) UpdateAdminPassword(currentPassword, newPassword string) error {
	newLen := len([]byte(newPassword))
	if newLen < 8 || newLen > BcryptMaxBytes {
		return ErrInvalidNewPassword
	}
	if strings.HasPrefix(newPassword, "$2") {
		return errors.New("config: 新密码不能以 $2 开头")
	}

	if m.path == "" {
		m.mu.Lock()
		defer m.mu.Unlock()
		if !VerifyPassword(m.cfg.AdminPasswordHash, currentPassword) {
			return ErrCurrentPasswordMismatch
		}
		hashBytes, err := bcrypt.GenerateFromPassword([]byte(newPassword), BcryptCost)
		if err != nil {
			return errors.New("config: 生成管理员密码哈希失败")
		}
		m.cfg.AdminPasswordHash = string(hashBytes)
		return nil
	}

	unlock, err := m.acquireLock()
	if err != nil {
		return err
	}
	defer unlock()

	_, doc, cfg, needsUpgrade, err := m.readAndValidate()
	if err != nil {
		return err
	}
	if needsUpgrade {
		return errors.New("config: 管理员密码尚未完成升级，拒绝更新")
	}
	if !VerifyPassword(cfg.AdminPasswordHash, currentPassword) {
		return ErrCurrentPasswordMismatch
	}
	hashBytes, err := bcrypt.GenerateFromPassword([]byte(newPassword), BcryptCost)
	if err != nil {
		return errors.New("config: 生成管理员密码哈希失败")
	}
	hashStr := string(hashBytes)
	if err := setMappingScalarPath(doc, []string{"admin", "password"}, hashStr, "!!str"); err != nil {
		return fmt.Errorf("config: 更新配置节点失败: %w", err)
	}
	if err := m.writeDocAtomic(doc); err != nil {
		return fmt.Errorf("config: 写回配置失败: %w", err)
	}
	cfg.AdminPasswordHash = hashStr
	m.mu.Lock()
	m.cfg = cfg
	m.mu.Unlock()
	return nil
}

// HashPassword 为测试或初始化生成 bcrypt cost 12 哈希。
func HashPassword(password string) (string, error) {
	if password == "" || len([]byte(password)) > BcryptMaxBytes {
		return "", errors.New("密码为空或超过 72 UTF-8 字节")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(password), BcryptCost)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// VerifyPassword 校验管理员明文密码；拒绝空密码及超过 72 UTF-8 字节的输入以防 bcrypt 截断。
func VerifyPassword(hash, password string) bool {
	if hash == "" || password == "" {
		return false
	}
	if len([]byte(password)) > BcryptMaxBytes {
		return false
	}
	norm, ok := normalizeBcryptHash(hash)
	if !ok {
		return false
	}
	return bcrypt.CompareHashAndPassword(norm, []byte(password)) == nil
}

func normalizeBcryptHash(hash string) ([]byte, bool) {
	if !bcryptHashRE.MatchString(hash) {
		return nil, false
	}
	if strings.HasPrefix(hash, "$2y$") {
		hash = "$2b$" + hash[4:]
	}
	b := []byte(hash)
	if _, err := bcrypt.Cost(b); err != nil {
		return nil, false
	}
	return b, true
}

func (m *Manager) readAndValidate() (*rawConfig, *yaml.Node, Config, bool, error) {
	info, err := os.Stat(m.path)
	if err != nil {
		return nil, nil, Config{}, false, fmt.Errorf("config: 读取文件信息失败: %w", err)
	}
	if info.Size() > MaxConfigFileBytes {
		return nil, nil, Config{}, false, fmt.Errorf("config: 文件超过最大限制 %d 字节", MaxConfigFileBytes)
	}
	data, err := os.ReadFile(m.path)
	if err != nil {
		return nil, nil, Config{}, false, fmt.Errorf("config: 读取文件失败: %w", err)
	}
	if len(data) > MaxConfigFileBytes {
		return nil, nil, Config{}, false, fmt.Errorf("config: 文件超过最大限制 %d 字节", MaxConfigFileBytes)
	}
	if !utf8.Valid(data) {
		return nil, nil, Config{}, false, errors.New("config: 必须为有效的 UTF-8 编码")
	}

	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&doc); err != nil {
		return nil, nil, Config{}, false, errors.New("config: YAML 语法无效")
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, nil, Config{}, false, errors.New("config: 只允许单个 YAML 文档")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil, Config{}, false, errors.New("config: 顶层必须为映射对象")
	}
	if err := validateYAMLNode(doc.Content[0]); err != nil {
		return nil, nil, Config{}, false, err
	}

	var raw rawConfig
	strictDec := yaml.NewDecoder(bytes.NewReader(data))
	strictDec.KnownFields(true)
	if err := strictDec.Decode(&raw); err != nil {
		return nil, nil, Config{}, false, errors.New("config: 包含未知字段或类型不匹配")
	}

	cfg, needsUpgrade, err := m.validateRaw(&raw)
	if err != nil {
		return nil, nil, Config{}, false, err
	}
	return &raw, &doc, cfg, needsUpgrade, nil
}

func validateYAMLNode(n *yaml.Node) error {
	if n == nil {
		return nil
	}
	if n.Anchor != "" {
		return errors.New("config: 不允许使用 YAML anchor")
	}
	if n.Kind == yaml.AliasNode {
		return errors.New("config: 不允许使用 YAML alias")
	}
	if n.Tag == "!!merge" {
		return errors.New("config: 不允许使用 YAML merge key")
	}
	switch n.Kind {
	case yaml.MappingNode:
		seen := make(map[string]bool, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			v := n.Content[i+1]
			if k.Kind != yaml.ScalarNode {
				return errors.New("config: 映射键必须为标量")
			}
			if k.Tag == "!!merge" || k.Value == "<<" {
				return errors.New("config: 不允许使用 YAML merge key")
			}
			if dangerousKeys[k.Value] {
				return errors.New("config: 包含禁止的键名")
			}
			if seen[k.Value] {
				return fmt.Errorf("config: 存在重复键 %q", k.Value)
			}
			seen[k.Value] = true
			if err := validateYAMLNode(k); err != nil {
				return err
			}
			if err := validateYAMLNode(v); err != nil {
				return err
			}
		}
	case yaml.SequenceNode, yaml.DocumentNode:
		for _, c := range n.Content {
			if err := validateYAMLNode(c); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Manager) validateRaw(raw *rawConfig) (Config, bool, error) {
	if raw.Version != 1 {
		return Config{}, false, errors.New("config: version 必须为 1")
	}
	listen := strings.TrimSpace(raw.Listen)
	if listen == "" {
		return Config{}, false, errors.New("config: listen 不能为空")
	}
	dataDir := strings.TrimSpace(raw.DataDir)
	if dataDir == "" {
		return Config{}, false, errors.New("config: data_dir 不能为空")
	}
	if !filepath.IsAbs(dataDir) {
		dataDir = filepath.Join(m.baseDir, dataDir)
	}

	maxFile := int64(DefaultMaxFileBytes)
	if raw.MaxFileBytes != nil {
		maxFile = *raw.MaxFileBytes
	}
	if maxFile <= 0 || maxFile > hardMaxArchiveBytes {
		return Config{}, false, errors.New("config: max_file_bytes 必须在 1 到 524288000 之间")
	}

	maxArchive := int64(DefaultMaxArchiveBytes)
	if raw.MaxArchiveBytes != nil {
		maxArchive = *raw.MaxArchiveBytes
	}
	if maxArchive < maxFile || maxArchive > hardMaxArchiveBytes {
		return Config{}, false, errors.New("config: max_archive_bytes 必须不小于 max_file_bytes 且不超过 524288000")
	}

	proxies := make([]netip.Prefix, 0, len(raw.TrustedProxies))
	for _, entry := range raw.TrustedProxies {
		s := strings.TrimSpace(entry)
		if p, err := netip.ParsePrefix(s); err == nil {
			proxies = append(proxies, p)
			continue
		}
		if a, err := netip.ParseAddr(s); err == nil {
			a = a.Unmap()
			proxies = append(proxies, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		return Config{}, false, errors.New("config: trusted_proxies 包含无效的 IP 或 CIDR")
	}

	pw := raw.Admin.Password
	if pw == "" {
		return Config{}, false, errors.New("config: admin.password 不能为空")
	}
	if pw == examplePassword {
		return Config{}, false, errors.New("config: admin.password 仍为示例占位值，请先设置自己的管理员密码")
	}
	var passwordHash string
	var needsUpgrade bool
	if strings.HasPrefix(pw, "$2") {
		if _, ok := normalizeBcryptHash(pw); !ok {
			return Config{}, false, errors.New("config: admin.password 是无效的 bcrypt 哈希（仅支持合法的 $2a$/$2b$/$2y$）")
		}
		passwordHash = pw
	} else {
		if len([]byte(pw)) > BcryptMaxBytes {
			return Config{}, false, errors.New("config: admin.password 明文超过 72 UTF-8 字节上限")
		}
		needsUpgrade = true
	}

	return Config{
		Listen:            listen,
		DataDir:           dataDir,
		MaxFileBytes:      maxFile,
		MaxArchiveBytes:   maxArchive,
		TrustedProxies:    proxies,
		AdminPasswordHash: passwordHash,
	}, needsUpgrade, nil
}

func setMappingScalarPath(doc *yaml.Node, path []string, value, tag string) error {
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return errors.New("无效的 YAML 文档节点")
	}
	cur := doc.Content[0]
	for idx, key := range path {
		if cur.Kind != yaml.MappingNode {
			return errors.New("路径节点不是映射")
		}
		found := -1
		for i := 0; i+1 < len(cur.Content); i += 2 {
			if cur.Content[i].Value == key {
				found = i + 1
				break
			}
		}
		isLast := idx == len(path)-1
		if isLast {
			if found >= 0 {
				node := cur.Content[found]
				node.Kind = yaml.ScalarNode
				node.Tag = tag
				node.Value = value
				if tag == "!!str" {
					node.Style = yaml.DoubleQuotedStyle
				} else {
					node.Style = 0
				}
				return nil
			}
			kNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
			vNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value}
			if tag == "!!str" {
				vNode.Style = yaml.DoubleQuotedStyle
			}
			cur.Content = append(cur.Content, kNode, vNode)
			return nil
		}
		if found < 0 {
			kNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
			mNode := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			cur.Content = append(cur.Content, kNode, mNode)
			cur = mNode
		} else {
			cur = cur.Content[found]
		}
	}
	return nil
}

func (m *Manager) writeDocAtomic(doc *yaml.Node) error {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	dir := filepath.Dir(m.path)
	rnd := make([]byte, 8)
	if _, err := rand.Read(rnd); err != nil {
		return err
	}
	tmpPath := filepath.Join(dir, ".config-"+hex.EncodeToString(rnd)+".tmp")
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	rename := m.renameFn
	if rename == nil {
		rename = os.Rename
	}
	if err := rename(tmpPath, m.path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (m *Manager) acquireLock() (func(), error) {
	lockPath := m.path + ".lock"
	deadline := time.Now().Add(m.lockTimeout)
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d %d\n", os.Getpid(), time.Now().UnixMilli())
			_ = f.Close()
			return func() {
				_ = os.Remove(lockPath)
			}, nil
		}
		pendingDelete := runtime.GOOS == "windows" && errors.Is(err, os.ErrPermission)
		if !errors.Is(err, os.ErrExist) && (!pendingDelete || time.Now().After(deadline)) {
			return nil, fmt.Errorf("config: 无法获取配置锁: %w", err)
		}
		if info, serr := os.Stat(lockPath); serr == nil {
			if time.Since(info.ModTime()) > m.lockStale {
				_ = os.Remove(lockPath)
				continue
			}
		}
		if time.Now().After(deadline) {
			return nil, errors.New("config: 等待配置锁超时")
		}
		time.Sleep(25 * time.Millisecond)
	}
}
