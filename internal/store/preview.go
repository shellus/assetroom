package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// EnvironmentPreview 返回管理后台在签发或编辑环境时的实时可见资产预览与开工完备度体检结果。
type EnvironmentPreview struct {
	TemplateSlug           string         `json:"template_slug"`
	TemplateName           string         `json:"template_name"`
	EffectiveProjects      []string       `json:"effective_projects"`
	TotalVisible           int            `json:"total_visible"`
	CountsByKind           map[string]int `json:"counts_by_kind"`
	VisibleAssets          []AssetSummary `json:"visible_assets"`
	RelatedSensitiveAssets []AssetSummary `json:"related_sensitive_assets"`
	ReadinessWarnings      []string       `json:"readiness_warnings"`
}

type projectDiagSpec struct {
	Repository     string   `json:"repository"`
	RunbookMD      string   `json:"runbook_md"`
	CredentialRefs []string `json:"credential_refs"`
}

// PreviewEnvironment 在内存中对给定环境配置执行完整的可见性求值与项目完备度体检。
func (s *Store) PreviewEnvironment(ctx context.Context, in EnvironmentInput) (EnvironmentPreview, error) {
	tmpl, err := s.GetTemplateByIDOrSlug(ctx, in.TemplateID)
	if err != nil {
		return EnvironmentPreview{}, err
	}
	scoped, err := normalizeProjectSlugs(in.ScopedProjects)
	if err != nil {
		return EnvironmentPreview{}, err
	}
	incRefs, err := NormalizeAssetRefs(in.IncludeAssets)
	if err != nil {
		return EnvironmentPreview{}, err
	}
	excRefs, err := NormalizeAssetRefs(in.ExcludeAssets)
	if err != nil {
		return EnvironmentPreview{}, err
	}
	perm := strings.TrimSpace(in.Permission)
	if perm == "" {
		perm = PermReadWrite
	}

	allAssets, err := s.queryAssetsRaw(ctx, AssetFilter{Archived: ArchiveInclude})
	if err != nil {
		return EnvironmentPreview{}, err
	}

	projSpecs := make(map[string]json.RawMessage)
	assetsByKey := make(map[string]Asset, len(allAssets))
	for _, a := range allAssets {
		assetsByKey[a.Kind+"/"+a.Slug] = a
		if a.Kind == string(KindProject) {
			projSpecs[a.Slug] = a.Spec
		}
	}

	// 归档项目仍参与范围求值，但与环境端清单一致，不计入可见资产
	allAssets = slices.DeleteFunc(allAssets, func(a Asset) bool { return a.archivedAt() != nil })

	virtualEnv := Environment{
		Name:           strings.TrimSpace(in.Name),
		TemplateID:     tmpl.ID,
		TemplateSlug:   tmpl.Slug,
		TemplateName:   tmpl.Name,
		Permission:     perm,
		ScopedProjects: scoped,
		IncludeAssets:  incRefs,
		ExcludeAssets:  excRefs,
	}
	authCtx := BuildEnvAuthContext(virtualEnv, tmpl, projSpecs)

	effProjects := authCtx.EffectiveProjects()
	sort.Strings(effProjects)

	visible := make([]AssetSummary, 0, 32)
	visibleKeySet := make(map[string]bool)
	countsByKind := make(map[string]int)
	referencedCredSlugs := make(map[string]bool)
	hasVisibleGitOrSSHCred := false
	needsPersonalInfra := false
	needsCompanyInfra := false

	for _, a := range allAssets {
		if authCtx.IsVisible(a.Kind, a.Slug, a.Tags) {
			sum := toSummary(a)
			visible = append(visible, sum)
			visibleKeySet[a.Kind+"/"+a.Slug] = true
			countsByKind[a.Kind]++

			if a.Kind == string(KindProject) {
				var ps projectDiagSpec
				_ = json.Unmarshal(a.Spec, &ps)
				for _, cr := range ps.CredentialRefs {
					if cs := strings.ToLower(strings.TrimSpace(cr)); cs != "" {
						referencedCredSlugs[cs] = true
					}
				}
				if hasTag(a.Tags, "company") {
					needsCompanyInfra = true
				} else {
					needsPersonalInfra = true
				}
			}
			if a.Kind == string(KindCredential) {
				sl := a.Slug
				if strings.Contains(sl, "git") || strings.Contains(sl, "cnb") || strings.Contains(sl, "ssh") {
					hasVisibleGitOrSSHCred = true
				}
			}
		}
	}

	// 收集关联但因 sensitive 等排除标签默认未放行的候选资产，供管理员一键勾选放行
	relatedSensitive := make([]AssetSummary, 0, 8)
	seenSensitive := make(map[string]bool)
	addCandidate := func(a Asset) {
		key := a.Kind + "/" + a.Slug
		if visibleKeySet[key] || seenSensitive[key] || authCtx.excludeSet[key] {
			return
		}
		seenSensitive[key] = true
		relatedSensitive = append(relatedSensitive, toSummary(a))
	}

	for _, a := range allAssets {
		if visibleKeySet[a.Kind+"/"+a.Slug] {
			continue
		}
		if authCtx.MatchesScopeIgnoringExcludeTags(a.Kind, a.Slug, a.Tags) {
			addCandidate(a)
			continue
		}
		if a.Kind == string(KindCredential) {
			if referencedCredSlugs[a.Slug] {
				addCandidate(a)
				continue
			}
			// 基础设施级 Git / SSH / 云平台钥匙，按当前环境涉及的是个人还是公司项目智能推荐为可一键放行项
			isInfraKey := strings.Contains(a.Slug, "github") || strings.Contains(a.Slug, "git") ||
				strings.Contains(a.Slug, "cnb") || strings.Contains(a.Slug, "ssh") || strings.Contains(a.Slug, "cloudflare")
			if isInfraKey {
				if needsPersonalInfra && hasTag(a.Tags, "personal") {
					addCandidate(a)
				} else if needsCompanyInfra && hasTag(a.Tags, "company") {
					addCandidate(a)
				}
			}
		}
	}

	// 开工完备度体检
	warnings := make([]string, 0, 6)
	if tmpl.ProjectScoped && len(scoped) == 0 {
		warnings = append(warnings, "当前选择了“单项目”模板，但尚未勾选任何目标项目 (scoped_projects)。")
	}

	if tmpl.ProjectScoped && len(effProjects) > 0 {
		// 检查有效项目集合内是否至少有一个条目带有 repository
		groupHasRepo := false
		for _, p := range effProjects {
			if pa, ok := assetsByKey["project/"+p]; ok {
				var ps projectDiagSpec
				_ = json.Unmarshal(pa.Spec, &ps)
				if strings.TrimSpace(ps.Repository) != "" {
					groupHasRepo = true
				}
			}
		}
		if !groupHasRepo {
			warnings = append(warnings, fmt.Sprintf("所选项目 (%s) 未记录源码仓库地址 (repository)，Agent 将无法拉取代码。", strings.Join(effProjects, ", ")))
		}

		for _, p := range scoped {
			pa, ok := assetsByKey["project/"+p]
			if !ok {
				warnings = append(warnings, fmt.Sprintf("未找到项目条目 project/%s。", p))
				continue
			}
			var ps projectDiagSpec
			_ = json.Unmarshal(pa.Spec, &ps)

			if strings.TrimSpace(ps.RunbookMD) == "" {
				warnings = append(warnings, fmt.Sprintf("project/%s 尚未填写开工说明 (runbook_md)。", p))
			}

			repo := strings.ToLower(strings.TrimSpace(ps.Repository))
			isPrivateOrSSHRepo := repo != "" && (strings.HasPrefix(repo, "git@") || strings.HasPrefix(repo, "ssh://") || hasTag(pa.Tags, "company"))
			if isPrivateOrSSHRepo && !hasVisibleGitOrSSHCred {
				warnings = append(warnings, fmt.Sprintf("project/%s 使用私有或 SSH 代码仓库，但当前环境未放行任何 Git/SSH 凭据（如需拉代码可在下方一键放行）。", p))
			}

			deploySlugs := parseProjectRelationMeta(pa.Spec).deployRefs()
			if len(deploySlugs) == 0 {
				deploySlugs = []string{p}
			}
			for _, deploySlug := range deploySlugs {
				if _, hasDeployInDB := assetsByKey["deploy/"+deploySlug]; hasDeployInDB && !visibleKeySet["deploy/"+deploySlug] {
					warnings = append(warnings, fmt.Sprintf("外层部署包 deploy/%s 含有敏感运行配置，默认未放行（如需查看或修改部署配置可在下方一键放行）。", deploySlug))
				}
			}

			for _, cr := range ps.CredentialRefs {
				cs := strings.ToLower(strings.TrimSpace(cr))
				if cs != "" && !visibleKeySet["credential/"+cs] {
					if _, exists := assetsByKey["credential/"+cs]; exists {
						warnings = append(warnings, fmt.Sprintf("项目声明的关联凭据 credential/%s 当前未放行（如需线上查询或运维可在下方一键放行）。", cs))
					}
				}
			}
		}
	} else if authCtx.tmplExcludeTags[TagSensitive] && !tmpl.MatchAll && !hasVisibleGitOrSSHCred && (needsPersonalInfra || needsCompanyInfra) {
		warnings = append(warnings, "当前环境默认排除了 sensitive 凭据（不含 Git 私有库令牌与服务器 SSH 私钥）；如该环境需要克隆私有仓库或直连主机，可在下方一键单独放行。")
	}

	return EnvironmentPreview{
		TemplateSlug:           tmpl.Slug,
		TemplateName:           tmpl.Name,
		EffectiveProjects:      effProjects,
		TotalVisible:           len(visible),
		CountsByKind:           countsByKind,
		VisibleAssets:          visible,
		RelatedSensitiveAssets: relatedSensitive,
		ReadinessWarnings:      warnings,
	}, nil
}
