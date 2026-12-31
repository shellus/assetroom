package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"assetroom/internal/config"
	"assetroom/internal/importer"
	"assetroom/internal/server"
	"assetroom/internal/store"
)

var (
	buildCommit = "dev"
	buildTime   = ""
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	var err error
	switch cmd {
	case "server":
		err = runServer(os.Args[2:])
	case "backup":
		err = runBackup(os.Args[2:])
	case "import-user-context":
		err = runImportUserContext(os.Args[2:])
	case "import-dir":
		err = runImportDir(os.Args[2:])
	case "put-asset":
		err = runPutAsset(os.Args[2:])
	case "batch-put":
		err = runBatchPut(os.Args[2:])
	case "batch-delete":
		err = runBatchDelete(os.Args[2:])
	case "export-index":
		err = runExportIndex(os.Args[2:])
	case "env-list":
		err = runEnvList(os.Args[2:])
	case "env-create":
		err = runEnvCreate(os.Args[2:])
	case "env-rotate":
		err = runEnvRotate(os.Args[2:])
	case "env-grant":
		err = runEnvGrant(os.Args[2:])
	case "env-revoke":
		err = runEnvRevoke(os.Args[2:])
	case "template-update":
		err = runTemplateUpdate(os.Args[2:])
	case "version", "--version", "-v":
		out, _ := json.Marshal(map[string]string{
			"commit":   buildCommit,
			"built_at": buildTime,
		})
		fmt.Println(string(out))
		return
	case "-h", "--help", "help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "未知子命令: %s\n\n", cmd)
		printUsage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `用法:
  assetroom server --config config.yaml
  assetroom backup --config config.yaml --out /path/to/backup.db
  assetroom import-user-context --config config.yaml --dir /path/to/user-context [--company-hosts a,b] [--company-pattern regex]
  assetroom import-dir --config config.yaml --kind skill|deploy --dir /path/to/dir [--slug name] [--title title] [--summary text] [--tags a,b]
  assetroom put-asset --config config.yaml --from-json <file|->
  assetroom batch-put --config config.yaml --from-json <file|->
  assetroom batch-delete --config config.yaml --refs kind/slug,... [--note 说明]
  assetroom export-index --config config.yaml --kind host|project
  assetroom env-list --config config.yaml
  assetroom env-create --config config.yaml --name <名称> --template <模板> [--read-only] [--projects a,b] [--expires-days N] [--description 说明]
  assetroom env-rotate --config config.yaml --env <id-or-name>
  assetroom env-grant --config config.yaml --env <id-or-name> [--add-include kind/slug,...] [--remove-include kind/slug,...]
  assetroom env-revoke --config config.yaml --env <id-or-name>
  assetroom template-update --config config.yaml --template <id-or-slug> [--include-tags a,b] [--exclude-tags a,b] [--description 说明]
  assetroom version`)
}

func openConfiguredStore(cfgPath string) (*config.Manager, *store.Store, error) {
	if strings.TrimSpace(cfgPath) == "" {
		return nil, nil, errors.New("必须指定 --config 配置文件路径")
	}
	cfgMgr, err := config.Load(cfgPath)
	if err != nil {
		return nil, nil, err
	}
	cur := cfgMgr.Current()
	st, err := store.Open(store.Options{
		DataDir:         cur.DataDir,
		MaxFileBytes:    cur.MaxFileBytes,
		MaxArchiveBytes: cur.MaxArchiveBytes,
	})
	if err != nil {
		return nil, nil, err
	}
	return cfgMgr, st, nil
}

func runServer(args []string) error {
	fs := flag.NewFlagSet("server", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfgMgr, st, err := openConfiguredStore(*cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	srvHandler, err := server.New(server.Options{
		Config:      cfgMgr,
		Store:       st,
		BuildCommit: buildCommit,
		BuildTime:   buildTime,
	})
	if err != nil {
		return err
	}

	listenAddr := cfgMgr.Current().Listen
	httpSrv := &http.Server{
		Addr:              listenAddr,
		Handler:           srvHandler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		log.Printf("assetroom server listening on %s (data_dir=%s, commit=%s)", listenAddr, cfgMgr.Current().DataDir, buildCommit)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Printf("shutting down assetroom server...")
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return httpSrv.Shutdown(shutCtx)
	}
}

func runBackup(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	outPath := fs.String("out", "", "快照数据库输出文件路径")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*outPath) == "" && fs.NArg() == 1 {
		*outPath = fs.Arg(0)
	}
	if strings.TrimSpace(*outPath) == "" {
		return errors.New("必须指定 --out 备份输出路径")
	}
	cfgMgr, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	dbPath := cfgMgr.Current().DataDir + string(os.PathSeparator) + "assetroom.db"
	if err := store.BackupDatabase(context.Background(), dbPath, *outPath); err != nil {
		return err
	}
	fmt.Printf("SQLite 在线快照已校验并写入: %s\n", *outPath)
	return nil
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func runImportUserContext(args []string) error {
	fs := flag.NewFlagSet("import-user-context", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	dir := fs.String("dir", "", "user-context 目录路径")
	profileSlug := fs.String("profile-slug", "user-profile", "导入的个人信息资产 slug")
	defaultTag := fs.String("default-tag", "personal", "默认归属标签")
	companyHosts := fs.String("company-hosts", "", "逗号分隔的公司主机标识列表")
	companyPattern := fs.String("company-pattern", "", "归类为公司资产的不区分大小写正则")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_, st, err := openConfiguredStore(*cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	res, err := importer.ImportUserContext(context.Background(), st, importer.UserContextOptions{
		Dir:             *dir,
		ProfileSlug:     *profileSlug,
		DefaultScopeTag: *defaultTag,
		CompanyHosts:    splitCSV(*companyHosts),
		CompanyPattern:  *companyPattern,
	})
	if err != nil {
		return err
	}
	fmt.Printf("导入完成: profile=%d, host=%d, project=%d\n", res.ProfilesImported, res.HostsImported, res.ProjectsImported)
	return nil
}

func runImportDir(args []string) error {
	fs := flag.NewFlagSet("import-dir", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	kind := fs.String("kind", "skill", "资产类型（skill 或 deploy）")
	dir := fs.String("dir", "", "源目录路径")
	slug := fs.String("slug", "", "资产 slug（默认取目录名）")
	title := fs.String("title", "", "资产标题")
	summary := fs.String("summary", "", "资产摘要")
	tags := fs.String("tags", "", "逗号分隔的标签；留空时已有资产保持原标签，新建 skill 默认 common")
	specJSON := fs.String("spec-json", "", "可选 spec JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_, st, err := openConfiguredStore(*cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	var specRaw json.RawMessage
	if strings.TrimSpace(*specJSON) != "" {
		specRaw = json.RawMessage(*specJSON)
	}
	asset, err := importer.ImportDirectoryAsset(context.Background(), st, importer.DirectoryImportOptions{
		Kind:    *kind,
		Slug:    *slug,
		Title:   *title,
		Summary: *summary,
		Tags:    splitCSV(*tags),
		Dir:     *dir,
		Spec:    specRaw,
	})
	if err != nil {
		return err
	}
	fmt.Printf("已导入 %s/%s -> revision %d (%d 个文件)\n", asset.Kind, asset.Slug, asset.Revision, len(asset.Files))
	return nil
}

func readJSONSource(src string) ([]byte, error) {
	src = strings.TrimSpace(src)
	if src == "" {
		return nil, errors.New("必须指定 --from-json 文件路径或 -（stdin）")
	}
	if src == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(src)
}

func upsertOneAsset(ctx context.Context, st *store.Store, in store.PutAssetInput) (store.Asset, error) {
	if existing, err := st.AdminGetAsset(ctx, in.Kind, in.Slug); err == nil {
		in.BaseRevision = existing.Revision
		if len(in.Tags) == 0 {
			in.KeepTagsIfEmpty = true
		}
		if len(in.Spec) == 0 {
			in.KeepSpecIfEmpty = true
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return store.Asset{}, err
	} else {
		in.BaseRevision = 0
	}
	a, _, err := st.AdminPutAsset(ctx, in)
	return a, err
}

func runPutAsset(args []string) error {
	fs := flag.NewFlagSet("put-asset", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	fromJSON := fs.String("from-json", "-", "PutAssetInput JSON 文件路径或 -")
	if err := fs.Parse(args); err != nil {
		return err
	}
	raw, err := readJSONSource(*fromJSON)
	if err != nil {
		return err
	}
	var in store.PutAssetInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("解析 JSON 失败: %w", err)
	}
	_, st, err := openConfiguredStore(*cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	a, err := upsertOneAsset(context.Background(), st, in)
	if err != nil {
		return err
	}
	fmt.Printf("已写入 %s/%s -> revision %d\n", a.Kind, a.Slug, a.Revision)
	return nil
}

func runBatchPut(args []string) error {
	fs := flag.NewFlagSet("batch-put", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	fromJSON := fs.String("from-json", "-", "PutAssetInput 数组 JSON 文件路径或 -")
	if err := fs.Parse(args); err != nil {
		return err
	}
	raw, err := readJSONSource(*fromJSON)
	if err != nil {
		return err
	}
	var list []store.PutAssetInput
	if err := json.Unmarshal(raw, &list); err != nil {
		return fmt.Errorf("解析 JSON 数组失败: %w", err)
	}
	_, st, err := openConfiguredStore(*cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx := context.Background()
	for i, item := range list {
		if _, err := upsertOneAsset(ctx, st, item); err != nil {
			return fmt.Errorf("第 %d 项 (%s/%s) 写入失败: %w", i+1, item.Kind, item.Slug, err)
		}
	}
	fmt.Printf("批量写入完成: 共 %d 项资产\n", len(list))
	return nil
}

// runBatchDelete 软删除一组资产；先确认全部存在再执行，避免标识写错时只删除一部分。
func runBatchDelete(args []string) error {
	fs := flag.NewFlagSet("batch-delete", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	refsCSV := fs.String("refs", "", "要软删除的 kind/slug（逗号分隔）")
	note := fs.String("note", "", "写入历史版本的删除说明")
	if err := fs.Parse(args); err != nil {
		return err
	}
	parsed, err := parseCLIRefs(*refsCSV)
	if err != nil {
		return err
	}
	refs, err := store.NormalizeAssetRefs(parsed)
	if err != nil {
		return err
	}
	if len(refs) == 0 {
		return errors.New("必须指定 --refs kind/slug,...")
	}
	_, st, err := openConfiguredStore(*cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx := context.Background()
	revisions := make([]int64, len(refs))
	for i, ref := range refs {
		a, err := st.AdminGetAsset(ctx, ref.Kind, ref.Slug)
		if err == nil && a.DeletedAt != nil {
			err = store.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("%s: %w（未删除任何资产）", ref.Key(), err)
		}
		revisions[i] = a.Revision
	}
	for i, ref := range refs {
		if _, err := st.AdminDeleteAsset(ctx, ref.Kind, ref.Slug, revisions[i], *note); err != nil {
			return fmt.Errorf("第 %d 项 (%s) 删除失败: %w", i+1, ref.Key(), err)
		}
		fmt.Printf("已软删除 %s（可回滚至版本 %d）\n", ref.Key(), revisions[i])
	}
	return nil
}

func runExportIndex(args []string) error {
	fs := flag.NewFlagSet("export-index", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	kind := fs.String("kind", "project", "host 或 project")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_, st, err := openConfiguredStore(*cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()
	data, err := st.AdminExportIndexYAML(context.Background(), store.AssetKind(*kind))
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(data)
	return err
}

func runEnvList(args []string) error {
	fs := flag.NewFlagSet("env-list", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_, st, err := openConfiguredStore(*cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	envs, err := st.ListEnvironments(context.Background())
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(envs)
}

func parseCLIRefs(csv string) ([]store.AssetRef, error) {
	var out []store.AssetRef
	for _, raw := range splitCSV(csv) {
		parts := strings.SplitN(raw, "/", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("资产引用 %q 格式应为 kind/slug", raw)
		}
		out = append(out, store.AssetRef{Kind: parts[0], Slug: parts[1]})
	}
	return out, nil
}

// runEnvCreate 签发环境授权码；标准输出只有授权码，便于直接交给目标环境而不经过日志。
func runEnvCreate(args []string) error {
	fs := flag.NewFlagSet("env-create", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	name := fs.String("name", "", "环境名称")
	desc := fs.String("description", "", "用途说明")
	tmpl := fs.String("template", "", "授权模板，如 personal-full、personal-dev、company-dev、single-project")
	readOnly := fs.Bool("read-only", false, "只读")
	projects := fs.String("projects", "", "单项目模板的项目标识（逗号分隔）")
	days := fs.Int("expires-days", 0, "有效天数，0 表示不过期")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*name) == "" || strings.TrimSpace(*tmpl) == "" {
		return errors.New("必须指定 --name 与 --template")
	}
	in := store.EnvironmentInput{Name: *name, Description: *desc, TemplateID: *tmpl, Permission: store.PermReadWrite}
	if *readOnly {
		in.Permission = store.PermReadOnly
	}
	for _, p := range strings.Split(*projects, ",") {
		if p = strings.TrimSpace(p); p != "" {
			in.ScopedProjects = append(in.ScopedProjects, p)
		}
	}
	if *days > 0 {
		at := time.Now().AddDate(0, 0, *days).UnixMilli()
		in.ExpiresAt = &at
	}
	_, st, err := openConfiguredStore(*cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()
	env, token, err := st.CreateEnvironment(context.Background(), in)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "已创建环境 %s (%s)，模板 %s，权限 %s\n", env.Name, env.ID, env.TemplateSlug, env.Permission)
	fmt.Println(token)
	return nil
}

func findEnvironment(ctx context.Context, st *store.Store, target string) (*store.Environment, error) {
	envs, err := st.ListEnvironments(ctx)
	if err != nil {
		return nil, err
	}
	for i := range envs {
		if envs[i].ID == target || strings.EqualFold(envs[i].Name, target) {
			return &envs[i], nil
		}
	}
	return nil, fmt.Errorf("未找到环境 %q", target)
}

// runEnvRotate 轮换环境授权码，旧授权码立即失效；标准输出只有新授权码。
func runEnvRotate(args []string) error {
	fs := flag.NewFlagSet("env-rotate", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	target := fs.String("env", "", "环境 ID 或名称")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*target) == "" {
		return errors.New("必须指定 --env <环境 ID 或名称>")
	}
	_, st, err := openConfiguredStore(*cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	found, err := findEnvironment(ctx, st, *target)
	if err != nil {
		return err
	}
	env, token, err := st.RotateEnvironmentToken(ctx, found.ID)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "已轮换环境 %s (%s) 的授权码，旧授权码已失效\n", env.Name, env.ID)
	fmt.Println(token)
	return nil
}

func runEnvGrant(args []string) error {
	fs := flag.NewFlagSet("env-grant", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	target := fs.String("env", "", "环境 ID 或名称")
	addInc := fs.String("add-include", "", "要加入 include_assets 的 kind/slug（逗号分隔）")
	remInc := fs.String("remove-include", "", "要从 include_assets 移除的 kind/slug（逗号分隔）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*target) == "" {
		return errors.New("必须指定 --env <环境 ID 或名称>")
	}
	addRefs, err := parseCLIRefs(*addInc)
	if err != nil {
		return err
	}
	remRefs, err := parseCLIRefs(*remInc)
	if err != nil {
		return err
	}

	_, st, err := openConfiguredStore(*cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx := context.Background()
	found, err := findEnvironment(ctx, st, *target)
	if err != nil {
		return err
	}

	remSet := make(map[string]bool)
	for _, r := range remRefs {
		remSet[strings.ToLower(r.Kind)+"/"+strings.ToLower(r.Slug)] = true
	}
	merged := make([]store.AssetRef, 0, len(found.IncludeAssets)+len(addRefs))
	for _, r := range found.IncludeAssets {
		if !remSet[r.Key()] {
			merged = append(merged, r)
		}
	}
	for _, r := range addRefs {
		k := strings.ToLower(r.Kind) + "/" + strings.ToLower(r.Slug)
		if !remSet[k] {
			merged = append(merged, store.AssetRef{Kind: strings.ToLower(r.Kind), Slug: strings.ToLower(r.Slug)})
		}
	}

	updated, err := st.UpdateEnvironment(ctx, found.ID, store.EnvironmentInput{
		Name:           found.Name,
		Description:    found.Description,
		TemplateID:     found.TemplateID,
		Permission:     found.Permission,
		ScopedProjects: found.ScopedProjects,
		IncludeAssets:  merged,
		ExcludeAssets:  found.ExcludeAssets,
		ExpiresAt:      found.ExpiresAt,
	})
	if err != nil {
		return err
	}
	fmt.Printf("已更新环境 %s (%s) include_assets: %v\n", updated.Name, updated.ID, updated.IncludeAssets)
	return nil
}

// runEnvRevoke 撤销环境授权码并立即失效；环境记录与审计日志保留。
func runEnvRevoke(args []string) error {
	fs := flag.NewFlagSet("env-revoke", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	target := fs.String("env", "", "环境 ID 或名称")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*target) == "" {
		return errors.New("必须指定 --env <环境 ID 或名称>")
	}
	_, st, err := openConfiguredStore(*cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	found, err := findEnvironment(ctx, st, *target)
	if err != nil {
		return err
	}
	env, err := st.RevokeEnvironment(ctx, found.ID)
	if err != nil {
		return err
	}
	fmt.Printf("已撤销环境 %s (%s) 的授权码\n", env.Name, env.ID)
	return nil
}

// runTemplateUpdate 修改授权模板；只覆盖命令行显式给出的字段，标签传空字符串表示清空。
func runTemplateUpdate(args []string) error {
	fs := flag.NewFlagSet("template-update", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	target := fs.String("template", "", "模板 ID 或标识")
	include := fs.String("include-tags", "", "包含标签（逗号分隔）")
	exclude := fs.String("exclude-tags", "", "排除标签（逗号分隔）")
	desc := fs.String("description", "", "模板说明")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*target) == "" {
		return errors.New("必须指定 --template <模板 ID 或标识>")
	}
	_, st, err := openConfiguredStore(*cfgPath)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	cur, err := st.GetTemplateByIDOrSlug(ctx, *target)
	if err != nil {
		return err
	}
	in := store.TemplateInput{
		Slug: cur.Slug, Name: cur.Name, Description: cur.Description,
		MatchAll: cur.MatchAll, ProjectScoped: cur.ProjectScoped,
		IncludeTags: cur.IncludeTags, ExcludeTags: cur.ExcludeTags,
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "include-tags":
			in.IncludeTags = splitCSV(*include)
		case "exclude-tags":
			in.ExcludeTags = splitCSV(*exclude)
		case "description":
			in.Description = *desc
		}
	})
	updated, err := st.UpdateTemplate(ctx, cur.ID, in)
	if err != nil {
		return err
	}
	fmt.Printf("已更新模板 %s：包含 %v，排除 %v\n", updated.Slug, updated.IncludeTags, updated.ExcludeTags)
	return nil
}
