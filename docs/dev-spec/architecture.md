# 架构、数据模型与权限设计

## 1. 总体组成

```text
Agent 运行环境（Claude Cloud / Codex Cloud / 容器 / 本地）
  ├── 纯 curl + tar ───────────────────────────┐
  └── 单文件 ar.py（Python 标准库，零第三方依赖）─┼─ HTTPS ─> assetroom server（Go 单二进制）
                                               │             ├── 公开静态引导：/guide、/ar.py
站点管理员浏览器                                │             ├── 环境 API：/api/v1/*（Bearer 环境授权码）
  └── Web 管理后台（内嵌 React + Mantine）──────┘             ├── 管理 API：/api/v1/admin/*（管理员会话 Cookie）
                                                             ├── SQLite（元数据、版本、模板、环境、审计）
                                                             └── data/blobs/（SHA-256 内容寻址文件块，单文件 ≤ 20 MiB）
```

Go 单程序提供以下子命令：

| 子命令 | 作用 |
| --- | --- |
| `assetroom server --config config.yaml` | 启动 HTTP 服务端（内嵌 Web 管理后台、`/guide` 与 `/ar.py`） |
| `assetroom backup --config config.yaml --out <path>` | 在线执行 SQLite `VACUUM INTO` 一致性快照并校验完整性 |
| `assetroom import-user-context --config config.yaml --dir <path>` | 一次性导入既有 `hosts.yaml`、`projects.yaml` 与 `rules/user-profile.md`，自动预打归属与通用标签 |
| `assetroom import-dir --config config.yaml --kind skill\|deploy --dir <path>` | 将本地目录打包导入或幂等更新为 `skill` 或 `deploy` 多文件资产 |
| `assetroom put-asset --config config.yaml --from-json <file\|->` | 宿主机侧直接创建或幂等更新单条资产（支持内联 `inline_files`） |
| `assetroom batch-put --config config.yaml --from-json <file\|->` | 宿主机侧单事务批量创建或幂等更新多条资产 |
| `assetroom env-list --config config.yaml` | 宿主机侧列出全部已签发环境的模板、范围项目与显式增减资产 |
| `assetroom env-create --config config.yaml --name <名称> --template <模板> [--read-only] [--projects ...] [--expires-days N]` | 宿主机侧签发环境授权码，标准输出只含授权码 |
| `assetroom env-rotate --config config.yaml --env <id-or-name>` | 宿主机侧轮换授权码，旧授权码立即失效，标准输出只含新授权码 |
| `assetroom env-grant --config config.yaml --env <id-or-name> [--add-include ...]` | 宿主机侧增删指定环境的 `include_assets` 显式放行列表 |
| `assetroom env-revoke --config config.yaml --env <id-or-name>` | 宿主机侧撤销环境授权码，立即失效；环境记录与审计保留 |
| `assetroom template-update --config config.yaml --template <id-or-slug> [--include-tags a,b] [--exclude-tags a,b] [--description 说明]` | 宿主机侧修改授权模板，未指定的字段保持不变，对使用该模板的全部环境立即生效 |
| `assetroom version` | 输出二进制编译期注入的 JSON `{ "commit": "...", "built_at": "..." }` |

## 2. 统一资产与版本模型

为遵循 DRY 并避免 8 类资产各自维护一套增删改查、历史版本和权限校验，所有资产共用“**统一资产头 + 类型化 JSON 载荷 + 零至多个内容寻址文件引用**”的二层结构：

### 2.1 资产标识与头部字段

- 唯一键：`(kind, slug)`
  - `kind`：枚举值 `profile`、`host`、`project`、`credential`、`deploy`、`skill`、`file`、`pointer`。
  - `slug`：`^[a-z0-9][a-z0-9._-]{0,63}$`（不区分大小写归一为小写，如 `demo-service`、`prod-node-1`、`serper-api-key`）。
- 公共字段：
  - `title`：展示标题（1～128 字符）。
  - `summary`：单行摘要（最长 256 字符），用于在 `/api/v1/overview` 中低 token 消耗地向 Agent 展示全局目录。
  - `tags`：字符串集合（每项 `^[a-z0-9][a-z0-9:._-]{0,63}$`），用于授权模板匹配与后台筛选。
  - `revision`：当前版本号，从 `1` 起单调递增；每次修改元数据、标签、JSON 载荷或文件清单均生成新版本 `revision + 1`。
  - `deleted_at`：软删除时间戳（UTC 毫秒，未删除为 `null`）；软删除同样产生一条新记录以便管理员审计与恢复。

- 项目归档：`spec.archive` 存在即为已归档，随版本历史保存与回滚。列表查询（`AssetFilter.Archived`）默认排除归档项目，因此总览、索引导出、离线同步和环境预览都不包含它；归档项目仍参与授权范围求值，按标识可直接读取。

### 2.2 各资产类型的载荷规范（`spec_json` 与 `files`）

| `kind` | `spec_json` 结构 | `files` 文件清单 |
| --- | --- | --- |
| `profile` | `{ "namespace": "...", "email": "...", "conventions_md": "...", "conventions_extra": { "agy": "..." } }` | 空 |
| `host` | 兼容 `hosts.yaml` 条目字段：`name`、`description`、`kind`、`role`、`status`、`platform`、`hardware`、`traffic`、`price`、`ip`、`access_url`、`firewall_profile`，外加 `runbook_md`（Markdown 维护说明）及可选 `credential_refs`；运行自建代码平台的主机用 `code_platform: {type, name, domains}` 登记平台类型与域名（见 2.4 节）；虚拟机的宿主机或云主机所属的平台用 `parent_host` 登记；Cloudflare、在线文档、网盘等第三方平台也登记为主机，`kind` 填 `platform` | 空 |
| `project` | 兼容 `projects.yaml` 条目字段：`name`、`level`、`description`、`repository`、`upstream`、`code_path`、`runtime`、`deploy`、`access_url`、`host`、`portable`、`system`、`relations`，外加 `purpose`（用途）、`language`（主要语言，取值见 2.4 节）、`runbook_md`（开工说明：依赖、构建测试与部署步骤）、`deploy_ref`、`credential_refs`；部署在多台主机的项目只登记一条，用 `instances: [{host, runtime, deploy, deploy_ref, code_path, access_url, note}]` 逐台列出，此时顶层不再填写 `host`、`deploy`、`deploy_ref`；一组只需登记地址的源码仓库用 `repositories: [{name, repository, code_path, description}]` 合并为一条。个人与公司归属不同的实例必须分开登记，避免共用标签导致越权可见 | 空 |
| `credential` | `{ "credential_type": "env" \| "token" \| "ssh" \| "files", "env": {"KEY": "VAL"}, "token": "...", "ssh_host": "...", "ssh_user": "...", "ssh_port": 22, "usage_md": "...", "host": "...", "target_host": "..." }`；`host` 是凭据实际存放的主机，多处存放改用 `instances: [{host, path, note}]`，`target_host` 是它用于访问的平台或主机，这三项不属于保密内容 | `ssh` 或 `files` 类型可附带私钥/证书文件（如 `id_ed25519`，记录权限位 `0600`） |
| `deploy` | `{ "project_slug": "...", "target_host": "...", "deploy_path": "...", "notes_md": "..." }` | 多文件树（相对路径、`sha256`、`size`、`mode`），拒绝包含 `.git/` 或 `source/` 目录以防误传源码库 |
| `skill` | `{ "description": "...", "entry": "SKILL.md" }` | 多文件树（含顶层 `SKILL.md` 及 `rules/`、`scripts/`、`references/` 等） |
| `file` | `{ "filename": "...", "mime_type": "...", "notes_md": "..." }` | 单个文件条目（`size <= max_file_bytes`） |
| `pointer` | `{ "uri": "...", "storage_type": "restic" \| "rclone" \| "s3" \| "https" \| "ssh", "credential_refs": ["..."], "restore_md": "...", "host": "...", "relations": [...] }`；`host` 是数据所在的平台或主机，多份副本改用 `instances: [{host, path, note}]` | 空 |

`relations` 为 `[{to, kind, note}]`，`to` 可写完整的 `<类型>/<标识>`，只写标识时指项目；`kind` 取值为 `depends`、`calls`、`exposes`、`backs-up`、`deploys`、`similar-to`。关系由 Agent 写入，后台详情页只读列出，并标明指向不存在资产的关系。

### 2.3 内容寻址 Blob 存储

- 所有附件文件在写入时流式计算 `SHA-256` 并限制字节数，校验通过后以原子 `rename` 存入 `<data_dir>/blobs/<sha256前2位>/<sha256>`。
- 相同内容跨资产、跨历史版本只落盘一份；修改 `deploy` 或 `skill` 中的单个文件时，其余未改动文件直接复用既有 `sha256`，显著节省磁盘与备份体积。
- Blob 文件不可原地修改；未被引用的孤儿 Blob 仅在管理员显式执行清理命令且超过保留窗口后回收。

### 2.4 资产地图

后台“地图”页把主机、代码平台以及主机内的项目、数据指针和凭据画在一张画布上，全部内容由资产推导，不另存一份关系；只有手动拖动过的节点位置存入 `map_positions`，未拖动的节点使用自动布局。已归档与已删除的资产不显示；没有登记所在主机的数据指针与凭据也不显示。凭据只向地图接口返回 `host`、`instances` 与 `target_host`，不返回任何保密字段。

| 图中表现 | 来源字段 | 可识别的取值 |
| --- | --- | --- |
| 主机外框 | `host.kind` | `workstation`、`nas`、`server`、`vm`、`phone`、`platform`（第三方托管平台，排在画布顶部且不显示系统），其余按 `server` |
| 主机颜色 | `host.platform` | `windows`、`macos`、`linux`、`android`、`ios`（其他非空值按 Linux），留空显示“系统未填” |
| 项目图形 | `project.purpose` | `proxy`、`ingress`、`storage`、`account`、`ai`、`devops`、`monitor`、`messaging`、`docs`、`media`、`business` |
| 项目颜色 | `project.language` | `typescript`、`javascript`、`python`、`go`、`rust`、`java`、`php`、`shell`、`html`；现成软件留空 |
| 项目底色 | 实例的 `runtime` | `compose`、`systemd`、`cron`、`binary`、`external` |
| 项目大小 | `project.level` | 90 及以上为大，60 以下为小，其余与未填为中 |
| 虚线与 `</>` 角标 | 实例的 `deploy`、`code_path` | 只有源码为虚线空心，部署并含源码带角标 |
| 数据指针与凭据 | 两类资产的 `host` 或 `instances` | 各用一种固定外形与颜色，在每个存放位置各画一个 |
| 主机内的虚拟机 | `host.kind` 为 `vm` 且 `parent_host` 指向实体主机 | 自身没有登记内容时画在宿主机框内；有内容的虚拟机与云主机仍是独立节点 |
| 关联连线 | `relations`、`credential_refs`、`target_host`、`parent_host` | 选中资产后显示；凭据存放主机到所访问平台的连线常显 |
| 代码平台 | 仓库地址的域名、`host.code_platform` | 内置识别 GitHub、GitLab 与 CNB 公共站点；自建平台的 `type` 可填 `gitlab`、`gitea`，`domains` 中的多个域名合并为一个节点；未登记的域名直接显示域名 |

`purpose`、`language` 不做写入校验，未识别的取值按未填显示。取值定义在 `web/src/map/vocab.ts`，增加取值时同步更新图形、颜色与本表。

## 3. 标签、授权模板与读写安全边界

### 3.1 约定标签语义

标签允许自由扩展，系统预置以下核心语义标签：

- 归属范围：`personal`（个人资产）、`company`（公司资产）、`common`（跨环境通用资产，如个人身份习惯与通用 Skill）。
- 敏感标记：`sensitive`（高风险生产凭据、主备份密码、根密钥等；预置模板中只有“单项目”排除）。
- 项目关联：`project:<slug>`（将该凭据、指针或小文件关联至指定项目，供“单项目”模板自动收敛匹配）。

### 3.2 可见性求值算法

对环境 $E$（绑定授权模板 $T$，可选关联项目列表 $P = E.\text{scoped\_projects}$）与未删除资产 $A$，按以下固定顺序判定可见性：

1. **环境显式屏蔽**：若 $(A.\text{kind}, A.\text{slug}) \in E.\text{exclude\_assets}$，返回**不可见**。
2. **环境显式放行**：若 $(A.\text{kind}, A.\text{slug}) \in E.\text{include\_assets}$，返回**可见**（允许管理员为某环境单独豁免某项 `sensitive` 凭据，而无需放大整个模板）。
3. **模板排除标签**：若 $A.\text{tags} \cap T.\text{exclude\_tags} \neq \emptyset$，返回**不可见**。
4. **全量模板**：若 $T.\text{match\_all} = \text{true}$，返回**可见**（包含未打任何标签的资产）。
5. **项目收敛模板**（当 $T.\text{project\_scoped} = \text{true}$）：先在全量活跃项目的 `relations` 中沿 `kind: "deploys"` 双向扩展范围项目集合得到生效项目集 $P_{\text{eff}}$（当开发仓条目与线上部署条目拆分登记时，勾选任一方均自动纳入另一方），随后若满足以下任一条件，返回**可见**：
   - $A.\text{kind} = \text{"project"}$ 且 $A.\text{slug} \in P_{\text{eff}}$；
   - $A.\text{kind} = \text{"deploy"}$ 且 $A.\text{slug} \in P_{\text{eff}}$ 或被 $P_{\text{eff}}$ 中任一项目的 `spec_json.deploy_ref` 或 `spec_json.instances[].deploy_ref` 引用；
   - $A.\text{kind} = \text{"host"}$ 且 $A.\text{slug}$ 被 $P_{\text{eff}}$ 中任一项目的 `spec_json.host` 或 `spec_json.instances[].host` 引用；
   - $\exists p \in P_{\text{eff}}$ 使 `"project:" + p \in A.\text{tags}$；
   - $A.\text{tags} \cap T.\text{include\_tags} \neq \emptyset$（例如 `common`）。
6. **普通标签模板**：若 $A.\text{tags} \cap T.\text{include\_tags} \neq \emptyset$，返回**可见**。
7. 其余情况（含未打标签资产）一律返回**不可见**。

管理后台在新建或编辑环境时，可调用环境可见性预览求值（`PreviewEnvironment`），实时计算生效项目集 $P_{\text{eff}}$、可见资产清单、属于当前业务范围但因 `sensitive` 等排除标签默认未放行的候选资产（支持管理员按需一键加入 `include_assets`），并针对项目缺失源码仓库地址、`runbook_md`、关联凭据或外层部署包输出开工完备度告警。

四个预置模板的参数配置：

| 模板标识 | `match_all` | `project_scoped` | `include_tags` | `exclude_tags` |
| --- | --- | --- | --- | --- |
| `personal-full` | `true` | `false` | `[]` | `[]` |
| `personal-dev` | `false` | `false` | `["personal", "common"]` | `["company"]` |
| `company-dev` | `false` | `false` | `["company", "common"]` | `["personal"]` |
| `single-project` | `false` | `true` | `["common"]` | `["sensitive"]` |

`personal-dev` 与 `company-dev` 按范围批量授权，用于自己信任的环境，因此包含敏感资产；不完全信任的环境使用 `single-project`，敏感资产逐项放行。预置模板只在首次启动时写入，已有实例升级后保留原规则，需在后台或用 `template-update` 调整。

### 3.3 读写权限与防越权规则

- **只读环境（`read_only`）**：仅允许 `GET` / 只读查询请求；任何写入、上传或删除接口返回 `403 read_only_environment`。
- **读写环境（`read_write`）**：
  - **禁止盲写未授权资产**：更新或删除已存在资产前，先对该资产当前版本执行可见性求值；若当前版本对该环境不可见，返回 `403 forbidden`（不返回当前版本号或内容），防止通过猜测 `slug` 覆盖公司或敏感资产。
  - **禁止借项目引用扩大范围**：非 `match_all` 环境为项目新增 `host`、`deploy_ref`、`instances` 或 `kind: "deploys"` 关系时，目标必须是该环境已可见的资产；单项目环境还会按写入后的关系图复核，防止带入其他项目的既有引用。违反时返回 `403 scope_ref_forbidden`，不区分目标不存在与不可见。
  - **单项目环境不能改写共享资产**：技能与全局指令会被其他环境自动安装，带模板通用标签（默认 `common`）的资产对其他环境同样可见。`project_scoped` 模板的环境对这些资产只读，也不能新建技能、全局指令，或为资产添加通用标签；违反时返回 `403 shared_asset_read_only`。确有需要时由管理员通过 `include_assets` 逐项放行。`个人开发`、`公司开发` 等标签模板不受此限制，应只签发给与技能使用方同等信任的环境，否则改为 `read_only`。
  - **禁止标签提权/脱管**：授权模板排除 `sensitive` 的环境不得为资产新增或移除该标签（返回 `403 sensitive_tag_restricted`）；写入后的新资产版本若对该环境自身变为不可见（例如漏打范围标签），服务端自动拒绝并返回 `400 visibility_lost`，提示补充匹配当前环境模板的标签。
  - **乐观锁防并发覆盖**：更新已有资产必须提交 `base_revision`；若 `base_revision != current_revision`，返回 `409 revision_conflict` 及最新 `current_revision`，由环境端拉取合并后重试。
  - **管理面物理隔离**：环境授权码在任何情况下都不能访问 `/api/v1/admin/*`（管理环境、模板、全量资产与审计日志只接受站点管理员会话 Cookie）。

## 4. SQLite 数据库表结构

SQLite 启用 `WAL` 日志模式、`busy_timeout = 5000`、`foreign_keys = ON`。所有时间字段均为 UTC 毫秒（`INTEGER`）。

| 表名 | 关键字段 | 说明 |
| --- | --- | --- |
| `templates` | `id`、`slug`（唯一）、`name`、`description`、`match_all`、`project_scoped`、`include_tags_json`、`exclude_tags_json`、`is_builtin`、`created_at`、`updated_at` | 授权模板定义，启动时幂等初始化 4 个内置模板 |
| `environments` | `id`、`name`（唯一）、`description`、`template_id`、`permission`（`read_write`/`read_only`）、`scoped_projects_json`、`include_assets_json`、`exclude_assets_json`、`token_hash`（唯一 SHA-256）、`token_prefix`、`expires_at`、`revoked_at`、`last_used_at`、`created_at`、`updated_at` | 环境与授权码摘要；轮换或撤销立即生效 |
| `assets` | `id`、`kind`、`slug`、`title`、`summary`、`tags_json`、`spec_json`、`files_json`、`revision`、`deleted_at`、`created_at`、`updated_at`、`updated_by_env_id`、`updated_by_actor`；唯一索引 `(kind, slug)` | 资产当前最新状态快照，支持高速列表与标签过滤 |
| `asset_tags` | `asset_id`、`tag`；主键 `(asset_id, tag)`，索引 `(tag, asset_id)` | 规范化标签倒排索引，与 `assets.tags_json` 在同一事务中更新 |
| `asset_revisions` | `id`、`asset_id`、`revision`、`title`、`summary`、`tags_json`、`spec_json`、`files_json`、`deleted`、`change_note`、`actor`、`env_id`、`created_at`；唯一索引 `(asset_id, revision)` | 资产完整历史版本链，支持任意版本对比与一键回滚 |
| `blobs` | `sha256`（主键）、`size`、`created_at` | 已落盘的内容寻址文件块登记表 |
| `admin_sessions` | `token_hash`（主键）、`created_at`、`expires_at`、`last_seen_at` | Web 后台管理员登录会话，修改管理员密码后全部清理 |
| `audit_logs` | `id`、`ts`、`actor_type`（`admin`/`env`/`anon`）、`env_id`、`env_name`、`action`、`asset_kind`、`asset_slug`、`revision`、`status`、`remote_ip`、`detail`；索引 `(env_id, asset_kind, ts)`、`(ts DESC)` | 全量访问与变更审计；按 `env_id + asset_kind='credential'` 可即时列出某环境读取过的全部凭据 |
| `map_positions` | `node`（主键，`host/<slug>` 或 `forge/<域名>`）、`x`、`y`、`updated_at` | 资产地图中手动拖动过的节点位置 |

## 5. 环境端 `ar.py` 设计

`ar.py` 仅使用 Python 3.8+ 标准库（`argparse`、`urllib.request`、`json`、`tarfile`、`io`、`hashlib`、`difflib`、`os`、`stat`、`subprocess`、`tempfile`），内嵌于服务端二进制并通过 `GET /ar.py` 下发。

核心子命令：

- `overview [--full] [--json]`：展示当前环境名称、读写权限及全部可见资产目录；默认将每条资产摘要单行精简至约 60 字以控制大授权环境下的上下文体积，加 `--full` 展开完整长摘要。
- `workon <project-slug> [--json]`：聚焦单个目标项目（自动关联双向 `deploys` 条目），一步聚合展示项目详情、关联宿主机（主机有 `runbook_md` 时提示查看命令）、外层部署包文件清单、外部备份指针、所需凭据的就绪/未放行状态以及完整 `runbook_md`，引导 Agent 按需最小装配而不拉取无关项目。
- `list [--kind KIND] [--tag TAG] [--q KEYWORD] [--json]`：筛选资产列表。
- `get <kind>/<slug> [--raw | --json]`：读取单个资产的元数据与内容；对 `credential` 直接显示键值或令牌（加 `--env-export` 输出 `export KEY='...'` 片段）。
- `set <kind>/<slug> [--spec-json JSON | --spec-file <file|->] [--title ...] [--tags a,b] [--base-rev N] [-m NOTE]`：新建或更新结构化资产。
- `pull <kind>/<slug> [-o TARGET]`：
  - 对 `deploy` / `skill`：下载并解包目录树，恢复文件可执行权限，并在目标目录写入 `.assetroom-state.json`（记录 `kind`、`slug`、`base_revision` 与各文件原始 `sha256`，自动排除自身不参与上传）。
  - 对 `file`：下载原始文件并在旁侧记录 `.assetroom-state.json` 状态。
- `diff <dir> [--remote]`：对比本地目录相对 `.assetroom-state.json` 的新增、修改、删除文件，加 `--remote` 时同时拉取服务端当前最新版本对比文本差异。
- `status [dir] [--offline] [--json]`：任务收尾时递归扫描工作区下所有含 `.assetroom-state.json` 的已拉取资产目录，汇总本地未推送变更与服务端版本落后状态。
- `push [<kind>/<slug>] <path> [--tags a,b] [--base-rev N] [-m NOTE]`：读取本地目录的 `.assetroom-state.json`（新建时 `--base-rev 0`），自动拒绝包含 `.git` 或 `source` 子目录的 `deploy` 包及超过 20 MiB 的单文件，打包推送成功后刷新本地 `base_revision`。
- `skill install <slug> [--target claude|codex|agy|<custom-dir>] [--global]`：将 `skill/<slug>` 解包安装到对应 Agent 的项目级或全局技能目录。
  - 目标目录已存在且不是由 `ar.py` 安装，或有未推送的本地修改时拒绝覆盖，`--force` 才放弃本地内容。
- `sync [--target claude,codex,agy|none] [--if-stale 1h] [--adopt] [--home <dir>]`：把当前环境可见的全部资产写入离线缓存，并安装全局技能与指令。
  - 以 `overview` 的版本号判断变化，只对变化的资产调用单资产读取接口，因此可见性求值与审计沿用现有路径；缓存过的凭据全部计入该环境的已接触凭据清单。
  - 技能逐文件更新，保留 `node_modules`、`__pycache__` 等运行时产物；全局指令取自可见 `profile` 的 `spec.conventions_md`，并追加 `spec.conventions_extra.<agent>`（键为 `claude`、`codex`、`agy`）。
  - 其他工具管理的目录与指令文件默认不改动，`--adopt` 才接管；有本地修改的内容始终保留并提示。
  - 资产被删除或不再可见时移除未修改的受管副本；请求失败、授权失效或可见资产清零时不移除任何内容。
  - `--if-stale` 供会话启动时调用，缓存未过期立即返回，同步失败只提示并返回 0。
  - 技能带 `package-lock.json` 时执行 `npm ci --ignore-scripts`，不运行依赖的安装脚本，失败只提示；`ar.py` 自身更新到 `~/.local/bin/ar.py`。
- `push` 推送技能前校验 `SKILL.md` 及其 `name`、`description` 元数据，把文本统一为 LF；带 `vendor` 标签的第三方技能拒绝推送，生成脚本用 `--vendor` 发布。
- `logout [--force]`：清除本机授权码、离线缓存、受管技能与指令；不撤销服务端授权码。

离线缓存位于 `~/.cache/assetroom/`（可用 `XDG_CACHE_HOME` 或 `ASSETROOM_CACHE_DIR` 调整，不得位于 Git 工作区内），按“服务地址 + 授权码”分目录保存，`index.json` 原子替换，文件按 `SHA-256` 存放。缓存包含可见凭据的明文，仅当前用户可读。连接失败或网关返回 `502`/`503`/`504`/`52x` 时，所有读取命令自动改读缓存并在标准错误输出缓存时间；写入与历史版本读取直接报错。授权码无效或被撤销时不使用缓存。
- `setup-git --cred <slug> [--cred <slug2>] [--no-https-rewrite]`：将获授权的 Git 令牌凭据写入当前工作空间用户的 `~/.git-credentials`（权限 `0600`），并默认配置 `url.https://<host>/.insteadOf git@<host>:`，使封禁出站 22 端口的云端沙箱也能经由 HTTPS 443 直接拉取登记为 SSH 地址的私有仓库。
- `setup-ssh --cred <slug> [--cred <slug2>]`：将获授权的 SSH 凭据私钥与主机别名配置写入 `~/.ssh/assetroom_<slug>_key`（权限 `0600`）与 `~/.ssh/assetroom_<slug>.conf`，并在 `~/.ssh/config` 幂等注入 `Include ~/.ssh/assetroom_*.conf`。
- `exec --cred <slug> [--cred <slug2>] -- <cmd> [args...]`（推荐方式）：拉取指定 `credential` 资产；若为 `env`/`token` 类型则注入子进程环境变量，若为 `ssh`/`files` 类型则写入仅当前用户可读写的临时目录（`0600`）并通过环境变量路径传给子进程，命令结束后在 `finally` 中擦除临时文件，全程不向终端打印密钥明文。

## 6. 安全、限流与备份恢复

- **管理员认证**：遵循单一 `config.yaml` 与 `admin.password` 规范；首次明文启动自动转为 bcrypt cost 12 原子回写；Web 会话使用 `HttpOnly`、`SameSite=Lax`、`Secure`（HTTPS 下）Cookie，所有 Cookie 写请求强制校验 `Origin`。
- **鉴权失败限流**：仅对**鉴权失败**（无效管理员密码、无效/已撤销/已过期的环境授权码）按来源 IP 限制 `15 次/分钟`；**合法授权码的正常请求不受失败计数器拖累**（即使部署在共享源 IP 的 SNI 透传反向代理后，外部恶意刷错密码也不会锁死持有合法授权码的 Agent 环境）。
- **响应防护**：`/api/` 响应一律 `no-store`；资产原始文件由环境端上传且与管理后台同源，以 CSP `sandbox` 返回，其中的脚本不会借管理员会话执行；超出限流后的失败鉴权不再写入审计表。
- **备份与自身恢复**：
  - `assetroom backup` 使用 SQLite `VACUUM INTO` 生成一致性数据库副本并校验 `PRAGMA quick_check`，与不可变 `blobs/` 目录共同构成完整状态。
  - 恢复所需的备份仓库地址与密码必须在服务外部（如管理员本机密码库或私有离线配置）独立保存，不得仅存于 `assetroom` 内部。
