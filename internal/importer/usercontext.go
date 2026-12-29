// Package importer 提供从传统 user-context 目录及本地目录包导入资产的能力。
package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"assetroom/internal/store"
	"gopkg.in/yaml.v3"
)

// UserContextOptions 配置一次性导入 user-context 索引的参数。
type UserContextOptions struct {
	Dir             string
	ProfileSlug     string
	DefaultScopeTag string
	CompanyHosts    []string
	CompanyPattern  string
}

// ImportResult 汇总导入统计。
type ImportResult struct {
	ProfilesImported int
	HostsImported    int
	ProjectsImported int
}

type rawHostsFile struct {
	Version int                       `yaml:"version"`
	Hosts   map[string]map[string]any `yaml:"hosts"`
}

type rawProjectsFile struct {
	Defaults struct {
		Host string `yaml:"host"`
	} `yaml:"projects_defaults"`
	Systems map[string]struct {
		Name        string   `yaml:"name"`
		Members     []string `yaml:"members"`
		Description string   `yaml:"description"`
	} `yaml:"systems"`
	Projects map[string]map[string]any `yaml:"projects"`
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes-1]) + "…"
}

func upsertAdminAsset(ctx context.Context, st *store.Store, in store.PutAssetInput) error {
	existing, err := st.AdminGetAsset(ctx, in.Kind, in.Slug)
	if err == nil {
		in.BaseRevision = existing.Revision
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	} else {
		in.BaseRevision = 0
	}
	_, _, err = st.AdminPutAsset(ctx, in)
	return err
}

// ImportUserContext 从指定目录导入 rules/user-profile.md、hosts.yaml 与 projects.yaml。
func ImportUserContext(ctx context.Context, st *store.Store, opts UserContextOptions) (ImportResult, error) {
	var res ImportResult
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		return res, errors.New("importer: 缺少源目录路径")
	}
	defaultTag := strings.ToLower(strings.TrimSpace(opts.DefaultScopeTag))
	if defaultTag == "" {
		defaultTag = "personal"
	}
	profileSlug := strings.ToLower(strings.TrimSpace(opts.ProfileSlug))
	if profileSlug == "" {
		profileSlug = "user-profile"
	}

	companyHostSet := make(map[string]bool, len(opts.CompanyHosts))
	for _, h := range opts.CompanyHosts {
		if hs := strings.ToLower(strings.TrimSpace(h)); hs != "" {
			companyHostSet[hs] = true
		}
	}
	var companyRE *regexp.Regexp
	if pat := strings.TrimSpace(opts.CompanyPattern); pat != "" {
		re, err := regexp.Compile("(?i)" + pat)
		if err != nil {
			return res, fmt.Errorf("importer: 无效的 company-pattern 正则: %w", err)
		}
		companyRE = re
	}

	isCompany := func(hostSlug, slug string, entry map[string]any) bool {
		if companyHostSet[strings.ToLower(strings.TrimSpace(hostSlug))] {
			return true
		}
		if companyRE == nil {
			return false
		}
		if companyRE.MatchString(slug) || companyRE.MatchString(hostSlug) {
			return true
		}
		for _, field := range []string{"repository", "code_path", "name", "description"} {
			if v, ok := entry[field].(string); ok && companyRE.MatchString(v) {
				return true
			}
		}
		return false
	}

	// 1. 导入 rules/user-profile.md（可选）
	profilePath := filepath.Join(dir, "rules", "user-profile.md")
	if rawProfile, err := os.ReadFile(profilePath); err == nil {
		specBytes, _ := json.Marshal(map[string]any{
			"conventions_md": string(rawProfile),
		})
		sum := "个人身份、命名空间与跨项目开发运维习惯"
		err := upsertAdminAsset(ctx, st, store.PutAssetInput{
			Kind:       string(store.KindProfile),
			Slug:       profileSlug,
			Title:      "用户身份与通用规范",
			Summary:    &sum,
			Tags:       []string{"common"},
			Spec:       specBytes,
			ChangeNote: "从 user-context 一次性导入",
		})
		if err != nil {
			return res, fmt.Errorf("导入 profile 失败: %w", err)
		}
		res.ProfilesImported++
	}

	// 2. 导入 hosts.yaml
	hostsBytes, err := os.ReadFile(filepath.Join(dir, "hosts.yaml"))
	if err != nil {
		return res, fmt.Errorf("读取 hosts.yaml 失败: %w", err)
	}
	var hf rawHostsFile
	if err := yaml.Unmarshal(hostsBytes, &hf); err != nil {
		return res, fmt.Errorf("解析 hosts.yaml 失败: %w", err)
	}
	hostKeys := make([]string, 0, len(hf.Hosts))
	for k := range hf.Hosts {
		hostKeys = append(hostKeys, k)
	}
	sort.Strings(hostKeys)

	for _, rawSlug := range hostKeys {
		entry := hf.Hosts[rawSlug]
		slug, err := store.NormalizeSlug(rawSlug)
		if err != nil {
			return res, fmt.Errorf("主机标识 %q 非法: %w", rawSlug, err)
		}
		scopeTag := defaultTag
		if isCompany(slug, slug, entry) {
			scopeTag = "company"
		}
		title, _ := entry["name"].(string)
		if strings.TrimSpace(title) == "" {
			title = slug
		}
		desc, _ := entry["description"].(string)
		sum := truncateRunes(desc, 220)
		specBytes, err := json.Marshal(entry)
		if err != nil {
			return res, err
		}
		err = upsertAdminAsset(ctx, st, store.PutAssetInput{
			Kind:       string(store.KindHost),
			Slug:       slug,
			Title:      title,
			Summary:    &sum,
			Tags:       []string{scopeTag},
			Spec:       specBytes,
			ChangeNote: "从 hosts.yaml 导入",
		})
		if err != nil {
			return res, fmt.Errorf("导入主机 %s 失败: %w", slug, err)
		}
		res.HostsImported++
	}

	// 3. 导入 projects.yaml
	projBytes, err := os.ReadFile(filepath.Join(dir, "projects.yaml"))
	if err != nil {
		return res, fmt.Errorf("读取 projects.yaml 失败: %w", err)
	}
	var pf rawProjectsFile
	if err := yaml.Unmarshal(projBytes, &pf); err != nil {
		return res, fmt.Errorf("解析 projects.yaml 失败: %w", err)
	}

	memberSystem := make(map[string]string)
	for sysID, sysDef := range pf.Systems {
		for _, m := range sysDef.Members {
			memberSystem[strings.ToLower(strings.TrimSpace(m))] = sysID
		}
	}

	projKeys := make([]string, 0, len(pf.Projects))
	for k := range pf.Projects {
		projKeys = append(projKeys, k)
	}
	sort.Strings(projKeys)

	defaultHost := strings.ToLower(strings.TrimSpace(pf.Defaults.Host))
	for _, rawSlug := range projKeys {
		entry := pf.Projects[rawSlug]
		slug, err := store.NormalizeSlug(rawSlug)
		if err != nil {
			return res, fmt.Errorf("项目标识 %q 非法: %w", rawSlug, err)
		}
		portable, _ := entry["portable"].(bool)
		hostVal, _ := entry["host"].(string)
		hostVal = strings.ToLower(strings.TrimSpace(hostVal))
		// 多主机项目的主机登记在 instances 中，不套用默认主机
		_, hasInstances := entry["instances"]
		if !portable && !hasInstances && hostVal == "" && defaultHost != "" {
			hostVal = defaultHost
			entry["host"] = hostVal
		}
		if sysID, ok := memberSystem[slug]; ok && entry["system"] == nil {
			entry["system"] = sysID
		}

		scopeTag := defaultTag
		if isCompany(hostVal, slug, entry) {
			scopeTag = "company"
		}
		tags := []string{scopeTag}
		if sysID, ok := entry["system"].(string); ok && strings.TrimSpace(sysID) != "" {
			if stTag, terr := store.NormalizeTag("system:" + sysID); terr == nil {
				tags = append(tags, stTag)
			}
		}

		title, _ := entry["name"].(string)
		if strings.TrimSpace(title) == "" {
			title = slug
		}
		desc, _ := entry["description"].(string)
		sum := truncateRunes(desc, 220)
		specBytes, err := json.Marshal(entry)
		if err != nil {
			return res, err
		}
		err = upsertAdminAsset(ctx, st, store.PutAssetInput{
			Kind:       string(store.KindProject),
			Slug:       slug,
			Title:      title,
			Summary:    &sum,
			Tags:       tags,
			Spec:       specBytes,
			ChangeNote: "从 projects.yaml 导入",
		})
		if err != nil {
			return res, fmt.Errorf("导入项目 %s 失败: %w", slug, err)
		}
		res.ProjectsImported++
	}

	return res, nil
}

// DirectoryImportOptions 配置从本地目录导入 skill 或 deploy 资产。
type DirectoryImportOptions struct {
	Kind    string
	Slug    string
	Title   string
	Summary string
	Tags    []string
	Dir     string
	Spec    json.RawMessage
}

// ImportDirectoryAsset 将本地目录打包写入指定多文件资产（如 skill 或 deploy）。
// 更新已有资产时，未提供的标题、摘要、标签与 spec 保持原值；新建 skill 未指定标签时默认 common，
// 新建 deploy 不自动打标签，避免部署配置对所有环境可见。
func ImportDirectoryAsset(ctx context.Context, st *store.Store, opts DirectoryImportOptions) (store.Asset, error) {
	k := strings.ToLower(strings.TrimSpace(opts.Kind))
	if !store.ValidKind(k) {
		return store.Asset{}, store.WrapBadRequest("无效的资产类型")
	}
	root, err := filepath.Abs(strings.TrimSpace(opts.Dir))
	if err != nil {
		return store.Asset{}, err
	}
	slug := strings.TrimSpace(opts.Slug)
	if slug == "" {
		slug = filepath.Base(root)
	}
	slug, err = store.NormalizeSlug(slug)
	if err != nil {
		return store.Asset{}, err
	}

	var entries []store.FileEntry
	var total int64
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			base := d.Name()
			if base == ".git" || base == "__pycache__" || base == "node_modules" || (k == string(store.KindDeploy) && base == "source") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if filepath.Base(relSlash) == ".assetroom-state.json" {
			return nil
		}
		cleanRel, err := store.CleanRelativeFilePath(store.AssetKind(k), relSlash)
		if err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		shaHex, written, err := st.Blobs().PutStream(f, st.MaxFileBytes())
		if err != nil {
			return err
		}
		total += written
		if total > st.MaxArchiveBytes() {
			return fmt.Errorf("%w: 目录总大小超过归档上限", store.ErrPayloadTooLarge)
		}
		mode := uint32(0o644)
		if info.Mode()&0o111 != 0 {
			mode = 0o755
		}
		entries = append(entries, store.FileEntry{
			Path:   cleanRel,
			SHA256: shaHex,
			Size:   written,
			Mode:   mode,
		})
		return nil
	})
	if err != nil {
		return store.Asset{}, err
	}
	if len(entries) == 0 {
		return store.Asset{}, store.WrapBadRequest("源目录内未找到可导入的文件")
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})

	var baseRev int64
	existing, err := st.AdminGetAsset(ctx, k, slug)
	exists := err == nil
	if exists {
		baseRev = existing.Revision
	} else if !errors.Is(err, store.ErrNotFound) {
		return store.Asset{}, err
	}

	var summary *string
	if v := strings.TrimSpace(opts.Summary); v != "" {
		summary = &v
	}
	tags, spec := opts.Tags, opts.Spec
	if !exists && k == string(store.KindSkill) {
		if len(tags) == 0 {
			tags = []string{"common"}
		}
		if len(spec) == 0 {
			spec, _ = json.Marshal(map[string]any{"entry": "SKILL.md", "description": strings.TrimSpace(opts.Summary)})
		}
	}

	asset, _, err := st.AdminPutAsset(ctx, store.PutAssetInput{
		Kind:         k,
		Slug:         slug,
		BaseRevision: baseRev,
		Title:        strings.TrimSpace(opts.Title),
		Summary:      summary,
		Tags:         tags,
		Spec:         spec,
		Files:        entries,
		ReplaceFiles: true,
		ChangeNote:   "从本地目录导入",

		KeepTagsIfEmpty: true,
		KeepSpecIfEmpty: true,
	})
	return asset, err
}
