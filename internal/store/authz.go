package store

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

const TagSensitive = "sensitive"

// EnvAuthContext 保存某个环境执行可见性求值与写保护所需的完整上下文。
type EnvAuthContext struct {
	Env               Environment
	Template          Template
	scopedSet         map[string]bool
	effectiveProjects map[string]bool
	referencedDeploys map[string]bool
	referencedHosts   map[string]bool
	includeSet        map[string]bool
	excludeSet        map[string]bool
	tmplIncludeTags   map[string]bool
	tmplExcludeTags   map[string]bool
	projectSpecs      map[string]json.RawMessage
}

type projectRelationMeta struct {
	Host      string `json:"host"`
	DeployRef string `json:"deploy_ref"`
	// Instances 登记同一项目在多台主机上的部署；存在时主机与部署包以各实例为准。
	Instances []struct {
		Host      string `json:"host"`
		DeployRef string `json:"deploy_ref"`
	} `json:"instances"`
	Relations []struct {
		To   string `json:"to"`
		Kind string `json:"kind"`
	} `json:"relations"`
}

func appendRef(list []string, raw string) []string {
	ref := strings.ToLower(strings.TrimSpace(raw))
	if ref == "" || slices.Contains(list, ref) {
		return list
	}
	return append(list, ref)
}

// hosts 返回项目及其全部实例引用的主机标识（去重，保持登记顺序）。
func (m projectRelationMeta) hosts() []string {
	out := appendRef(nil, m.Host)
	for _, inst := range m.Instances {
		out = appendRef(out, inst.Host)
	}
	return out
}

// deployRefs 返回项目及其全部实例引用的部署包标识（去重，保持登记顺序）。
func (m projectRelationMeta) deployRefs() []string {
	out := appendRef(nil, m.DeployRef)
	for _, inst := range m.Instances {
		out = appendRef(out, inst.DeployRef)
	}
	return out
}

func parseProjectRelationMeta(raw json.RawMessage) projectRelationMeta {
	var m projectRelationMeta
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &m)
	}
	return m
}

// scopeRefs 返回会参与可见范围推导的全部引用：主机、部署包与 deploys 关系的目标项目。
func (m projectRelationMeta) scopeRefs() []AssetRef {
	var out []AssetRef
	for _, h := range m.hosts() {
		out = append(out, AssetRef{Kind: string(KindHost), Slug: h})
	}
	for _, d := range m.deployRefs() {
		out = append(out, AssetRef{Kind: string(KindDeploy), Slug: d})
	}
	for _, rel := range m.Relations {
		target := strings.ToLower(strings.TrimSpace(rel.To))
		if target != "" && strings.EqualFold(strings.TrimSpace(rel.Kind), "deploys") {
			out = append(out, AssetRef{Kind: string(KindProject), Slug: target})
		}
	}
	return out
}

// addedScopeRefs 返回项目 spec 从 oldSpec 改为 newSpec 时新增的范围引用。
func addedScopeRefs(oldSpec, newSpec json.RawMessage) []AssetRef {
	old := parseProjectRelationMeta(oldSpec).scopeRefs()
	var out []AssetRef
	for _, ref := range parseProjectRelationMeta(newSpec).scopeRefs() {
		if !slices.Contains(old, ref) {
			out = append(out, ref)
		}
	}
	return out
}

// scopeExpansion 返回写入某个项目 spec 后，当前环境的推导范围会新纳入的引用。
func (c *EnvAuthContext) scopeExpansion(slug string, spec json.RawMessage) []AssetRef {
	if !c.Template.ProjectScoped {
		return nil
	}
	specs := maps.Clone(c.projectSpecs)
	if specs == nil {
		specs = make(map[string]json.RawMessage, 1)
	}
	specs[slug] = spec
	next := BuildEnvAuthContext(c.Env, c.Template, specs)
	var out []AssetRef
	diff := func(kind AssetKind, before, after map[string]bool) {
		for s := range after {
			if !before[s] {
				out = append(out, AssetRef{Kind: string(kind), Slug: s})
			}
		}
	}
	diff(KindProject, c.effectiveProjects, next.effectiveProjects)
	diff(KindHost, c.referencedHosts, next.referencedHosts)
	diff(KindDeploy, c.referencedDeploys, next.referencedDeploys)
	return out
}

// BuildEnvAuthContext 根据环境、绑定的授权模板以及全量活跃项目关系图构造求值上下文。
// 对 project_scoped 模板，自动穿透双向 deploys 关系（如勾选 demo 时自动纳入 demo-dev 及其宿主机）。
func BuildEnvAuthContext(env Environment, tmpl Template, allProjectSpecs map[string]json.RawMessage) *EnvAuthContext {
	ctx := &EnvAuthContext{
		Env:               env,
		Template:          tmpl,
		scopedSet:         make(map[string]bool, len(env.ScopedProjects)),
		effectiveProjects: make(map[string]bool, len(env.ScopedProjects)*2),
		referencedDeploys: make(map[string]bool, len(env.ScopedProjects)*2),
		referencedHosts:   make(map[string]bool),
		includeSet:        make(map[string]bool, len(env.IncludeAssets)),
		excludeSet:        make(map[string]bool, len(env.ExcludeAssets)),
		tmplIncludeTags:   make(map[string]bool, len(tmpl.IncludeTags)),
		tmplExcludeTags:   make(map[string]bool, len(tmpl.ExcludeTags)),
		projectSpecs:      allProjectSpecs,
	}

	for _, p := range env.ScopedProjects {
		ps := strings.ToLower(strings.TrimSpace(p))
		if ps != "" {
			ctx.scopedSet[ps] = true
			ctx.effectiveProjects[ps] = true
		}
	}

	if len(ctx.scopedSet) > 0 && len(allProjectSpecs) > 0 {
		metas := make(map[string]projectRelationMeta, len(allProjectSpecs))
		for slug, raw := range allProjectSpecs {
			metas[strings.ToLower(strings.TrimSpace(slug))] = parseProjectRelationMeta(raw)
		}
		// 穿透双向 deploys 关系（例如 demo-dev --deploys--> demo）
		for slug, meta := range metas {
			for _, rel := range meta.Relations {
				if !strings.EqualFold(strings.TrimSpace(rel.Kind), "deploys") {
					continue
				}
				target := strings.ToLower(strings.TrimSpace(rel.To))
				if target == "" {
					continue
				}
				if ctx.scopedSet[slug] {
					ctx.effectiveProjects[target] = true
				}
				if ctx.scopedSet[target] {
					ctx.effectiveProjects[slug] = true
				}
			}
		}
		for effProj := range ctx.effectiveProjects {
			ctx.referencedDeploys[effProj] = true
			if meta, ok := metas[effProj]; ok {
				for _, h := range meta.hosts() {
					ctx.referencedHosts[h] = true
				}
				for _, dr := range meta.deployRefs() {
					ctx.referencedDeploys[dr] = true
				}
			}
		}
	} else {
		for effProj := range ctx.effectiveProjects {
			ctx.referencedDeploys[effProj] = true
		}
	}

	for _, ref := range env.IncludeAssets {
		ctx.includeSet[strings.ToLower(ref.Kind)+"/"+strings.ToLower(ref.Slug)] = true
	}
	for _, ref := range env.ExcludeAssets {
		ctx.excludeSet[strings.ToLower(ref.Kind)+"/"+strings.ToLower(ref.Slug)] = true
	}
	for _, t := range tmpl.IncludeTags {
		ctx.tmplIncludeTags[strings.ToLower(t)] = true
	}
	for _, t := range tmpl.ExcludeTags {
		ctx.tmplExcludeTags[strings.ToLower(t)] = true
	}
	return ctx
}

func (c *EnvAuthContext) EffectiveProjects() []string {
	out := make([]string, 0, len(c.effectiveProjects))
	for p := range c.effectiveProjects {
		out = append(out, p)
	}
	return out
}

// MatchesScopeIgnoringExcludeTags 判断资产是否属于当前环境的业务范围（忽略模板 exclude_tags 如 sensitive），
// 用于在管理后台向管理员提示“关联但因敏感标签默认未放行”的候选资产。
func (c *EnvAuthContext) MatchesScopeIgnoringExcludeTags(kind, slug string, tags []string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	s := strings.ToLower(strings.TrimSpace(slug))
	if c.Template.MatchAll {
		return true
	}
	if c.Template.ProjectScoped {
		if k == string(KindProject) && c.effectiveProjects[s] {
			return true
		}
		if k == string(KindDeploy) && c.referencedDeploys[s] {
			return true
		}
		if k == string(KindHost) && c.referencedHosts[s] {
			return true
		}
		for _, t := range tags {
			tl := strings.ToLower(t)
			if strings.HasPrefix(tl, "project:") && c.effectiveProjects[strings.TrimPrefix(tl, "project:")] {
				return true
			}
			if c.tmplIncludeTags[tl] {
				return true
			}
		}
		return false
	}
	for _, t := range tags {
		if c.tmplIncludeTags[strings.ToLower(t)] {
			return true
		}
	}
	return false
}

// IsVisible 按 architecture.md 3.2 的固定优先级判定资产是否对该环境可见：
// exclude_assets > include_assets > 模板 exclude_tags > match_all / project_scoped / include_tags。
func (c *EnvAuthContext) IsVisible(kind, slug string, tags []string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	s := strings.ToLower(strings.TrimSpace(slug))
	key := k + "/" + s

	if c.excludeSet[key] {
		return false
	}
	if c.includeSet[key] {
		return true
	}
	for _, t := range tags {
		if c.tmplExcludeTags[strings.ToLower(t)] {
			return false
		}
	}
	return c.MatchesScopeIgnoringExcludeTags(k, s, tags)
}

func hasTag(tags []string, target string) bool {
	for _, t := range tags {
		if strings.EqualFold(t, target) {
			return true
		}
	}
	return false
}

// writesShared 判断单项目环境的写入是否会影响其他环境：技能与全局指令会被各环境自动安装，
// 带模板通用标签的资产对其他环境同样可见。此类资产须由管理员经 include_assets 逐项放行后才可写。
func (c *EnvAuthContext) writesShared(kind, slug string, tagSets ...[]string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	if !c.Template.ProjectScoped || c.Template.MatchAll || c.includeSet[k+"/"+strings.ToLower(strings.TrimSpace(slug))] {
		return false
	}
	if k == string(KindSkill) || k == string(KindProfile) {
		return true
	}
	for _, tags := range tagSets {
		for _, t := range tags {
			if c.tmplIncludeTags[strings.ToLower(t)] {
				return true
			}
		}
	}
	return false
}

// ValidateWrite 校验环境端创建或更新资产的写权限、防盲写、sensitive 标签保护与自身可见性保留。
func (c *EnvAuthContext) ValidateWrite(kind, slug string, existing *Asset, proposedTags []string) error {
	if c.Env.Permission != PermReadWrite {
		return ErrReadOnly
	}
	if existing != nil {
		if !c.IsVisible(existing.Kind, existing.Slug, existing.Tags) {
			return ErrForbidden
		}
	}
	var existingTags []string
	if existing != nil {
		existingTags = existing.Tags
	}
	if c.writesShared(kind, slug, existingTags, proposedTags) {
		return ErrSharedReadOnly
	}
	if c.tmplExcludeTags[TagSensitive] {
		hadSensitive := existing != nil && hasTag(existing.Tags, TagSensitive)
		wantsSensitive := hasTag(proposedTags, TagSensitive)
		if hadSensitive != wantsSensitive {
			return ErrSensitiveTagRestricted
		}
	}
	if !c.IsVisible(kind, slug, proposedTags) {
		return ErrVisibilityLost
	}
	return nil
}

// ValidateDelete 校验环境端软删除资产的权限。
func (c *EnvAuthContext) ValidateDelete(existing *Asset) error {
	if c.Env.Permission != PermReadWrite {
		return ErrReadOnly
	}
	if existing == nil || existing.DeletedAt != nil {
		return ErrNotFound
	}
	if !c.IsVisible(existing.Kind, existing.Slug, existing.Tags) {
		return ErrForbidden
	}
	if c.writesShared(existing.Kind, existing.Slug, existing.Tags) {
		return ErrSharedReadOnly
	}
	return nil
}
