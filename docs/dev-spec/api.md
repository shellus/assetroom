# HTTP API 规范

本文档定义 `assetroom` 服务端的公开引导端点、环境端 API 与 Web 管理后台 API。

## 通用约定

- API 基础路径：`/api/v1`；除流式归档与文本导出端点外，请求与响应均为 `application/json; charset=utf-8`。
- 时间戳统一使用 **UTC 毫秒**（`int64`）。
- 资产路径参数：`{kind}` 取值为 `profile`、`host`、`project`、`credential`、`deploy`、`skill`、`file`、`pointer`；`{slug}` 满足 `^[a-z0-9][a-z0-9._-]{0,63}$`。
- **云端受限代理兼容**：所有修改与删除操作除标准 `PUT` / `PATCH` / `DELETE` 外，均提供等价 `POST` 路由，确保仅放行 `GET` 与 `POST` 的云端网络白名单代理可正常写回。

### 统一错误响应

所有 4xx / 5xx JSON 错误响应格式一致：

```json
{
  "code": "revision_conflict",
  "message": "资产版本冲突：提交基于版本 3，服务端当前版本为 4",
  "current_revision": 4
}
```

核心错误码：

| HTTP 状态码 | `code` | 含义 |
| --- | --- | --- |
| 400 | `bad_request` | 参数格式非法、缺少必填字段、路径包含非法 `..` 或 `deploy` 包内含 `.git`/`source` 目录 |
| 400 | `visibility_lost` | 写入后的标签集合会导致当前环境自身失去对该资产的可见性 |
| 401 | `unauthorized` | 缺少鉴权凭据、授权码无效、授权码已撤销或已过期、管理员会话失效 |
| 403 | `read_only_environment` | 当前环境为 `read_only`，禁止执行写入或删除 |
| 403 | `forbidden` | 目标资产不在当前环境可见范围内，或禁止越权覆盖 |
| 403 | `scope_ref_forbidden` | 非全量环境为项目新增了指向不可见或不存在资产的 `host`、`deploy_ref`、`instances` 或 `deploys` 关系 |
| 403 | `shared_asset_read_only` | 单项目环境尝试改写技能、全局指令或通用资产，且未经 `include_assets` 放行 |
| 403 | `sensitive_tag_restricted` | 授权模板排除 `sensitive` 的环境尝试添加或移除该标签 |
| 403 | `invalid_origin` | 管理员 Cookie 写操作缺少 `Origin` 头或 `Origin` 与当前站点不匹配 |
| 404 | `not_found` | 资产或目标文件不存在（未授权资产在读取接口同样返回 `404` 以防枚举） |
| 409 | `revision_conflict` | `base_revision` 与服务端当前 `revision` 不一致（响应附 `current_revision`） |
| 409 | `already_exists` | 以 `base_revision: 0` 创建资产但同名 `(kind, slug)` 已存在，或环境/模板重名 |
| 413 | `payload_too_large` | 单文件超过 `max_file_bytes`（默认 20 MiB）或归档超过 `max_archive_bytes`（默认 50 MiB） |
| 429 | `rate_limited` | 鉴权失败次数触发频率限制（附 `Retry-After` 响应头） |

---

## 1. 公开引导与健康检查（免鉴权）

| 方法与路径 | 响应类型 | 说明 |
| --- | --- | --- |
| `GET /api/v1/health` | `application/json` | 返回 `{ "status": "ok", "commit": "a1b2c3d...", "built_at": "...", "server_time": 1798249200000 }`（供部署流水线与云端 Agent 校验线上实际生效的代码提交号） |
| `GET /guide`（别名 `GET /README.md`） | `text/markdown; charset=utf-8` | 返回面向 Agent 的纯文本接入说明（环境变量约定、`ar.py` 命令速查、纯 `curl` 示例；不含任何私有资产数据） |
| `GET /ar.py` | `text/x-python; charset=utf-8` | 下载内嵌的单文件无依赖 Python 3.8+ 环境端工具脚本 |

---

## 2. 环境端接口（`Authorization: Bearer <环境授权码>`）

所有环境端接口均严格执行当前环境的可见性求值与审计日志记录。

### 2.1 当前环境与资产总览

#### `GET /api/v1/whoami`

返回当前环境自身的授权信息（不含其他环境信息）：

```json
{
  "environment": {
    "id": "env_01j...",
    "name": "cloud-dev-demo",
    "permission": "read_write",
    "template_slug": "single-project",
    "template_name": "单项目",
    "scoped_projects": ["demo-service"],
    "expires_at": 1798335600000
  },
  "limits": {
    "max_file_bytes": 20971520,
    "max_archive_bytes": 52428800
  }
}
```

#### `GET /api/v1/overview`

查询参数：`format=json`（默认）或 `format=md`，以及可选 `full=1`（仅 `format=md` 生效）。

- `format=json` 返回环境信息及当前可见的全部资产轻量摘要（`kind`、`slug`、`title`、`summary`、`tags`、`revision`、`updated_at`，不含大体积 `spec` 正文与二进制内容）。
- `format=md` 直接返回按资产类型分组排版的紧凑 Markdown 全局目录（完整列出全部可见项，默认将单行 `summary` 精简至约 60 字以控制上下文开销；传入 `full=1` 可展开完整长摘要）。

### 2.2 资产查询与索引兼容导出

#### `GET /api/v1/assets`

筛选当前环境可见的资产列表。支持查询参数：

- `kind`：按资产类型过滤（可选，支持逗号分隔多个类型）
- `tag`：按标签过滤（可选，重复传入表示同时包含）
- `q`：按 `slug`、`title`、`summary` 关键词不区分大小写匹配（可选）
- `archived=1`：只返回已归档项目，条目带 `archived_at`；默认不返回归档项目。`overview` 与 `export/*.yaml` 始终不含归档项目，`format=md` 的总览只注明归档数量

#### `GET /api/v1/export/hosts.yaml` 与 `GET /api/v1/export/projects.yaml`

将当前环境可见的 `host` 或 `project` 资产动态渲染为与传统 `user-context` 结构兼容的 YAML 文本（`text/yaml; charset=utf-8`），未获授权的主机与项目条目不会出现在导出结果中。

### 2.3 单个资产详情与历史版本

#### `GET /api/v1/assets/{kind}/{slug}`

返回单个可见资产的完整元数据、`spec` 与 `files` 清单（含每个文件的相对路径、`sha256`、`size`、`mode`）：

```json
{
  "kind": "project",
  "slug": "demo-service",
  "title": "示例服务",
  "summary": "Go 单二进制示例服务",
  "tags": ["personal", "project:demo-service"],
  "revision": 3,
  "updated_at": 1798249200000,
  "spec": {
    "name": "示例服务",
    "level": 60,
    "description": "Go 单二进制示例服务",
    "repository": "git@example.com:owner/demo-service.git",
    "runtime": "compose",
    "deploy": "/data/compose/demo-service",
    "host": "prod-node-1",
    "runbook_md": "## 开发与测试\n\n运行 `go test ./...`。",
    "deploy_ref": "demo-service",
    "credential_refs": ["demo-api-key"]
  },
  "files": []
}
```

归档项目仍可按标识直接读取与更新。项目的 `spec.archive` 存在即为已归档，移除该字段即恢复为在用：

```json
"archive": {
  "archived_at": 1798249200000,
  "reason": "已由新服务取代",
  "location": "git@example.com:owner/demo-service.git",
  "restore": "重新部署后从备份恢复数据库"
}
```

`archived_at`（UTC 毫秒）与 `reason` 必填，缺失时返回 `400 bad_request`；其他资产类型没有归档状态。

#### `GET /api/v1/assets/{kind}/{slug}/revisions` 与 `GET /api/v1/assets/{kind}/{slug}/revisions/{rev}`

查询可见资产的历史版本列表或指定历史版本快照。

#### `GET /api/v1/assets/{kind}/{slug}/raw/{filepath...}`

直接下载资产内某个具体文件（如 `skill` 内的 `SKILL.md`、`file` 的原始二进制或 `deploy` 内的 `docker-compose.yml`）。支持 `?rev=<N>` 读取指定历史版本。

#### `GET /api/v1/assets/{kind}/{slug}/archive.tar.gz`

将该资产的 `files` 文件树实时打包为标准 `gzip` 压缩 `tar` 流（保留文件相对路径与可执行位 `0755`/`0644`/`0600`），并在响应头附带 `X-Assetroom-Revision: <revision>`。

### 2.4 资产创建、更新与删除（需 `read_write` 权限）

#### `PUT /api/v1/assets/{kind}/{slug}`（等价 `POST /api/v1/assets/{kind}/{slug}`）

创建或更新资产元数据与 `spec`（适用于 `profile`、`host`、`project`、`credential`、`pointer`，也可在不改文件的前提下更新 `deploy`/`skill`/`file` 的标题、标签与说明；若需同时提交小文本文件，可在 `inline_files` 中以 Base64 或 UTF-8 文本内联提交）。

请求体：

```json
{
  "base_revision": 3,
  "title": "示例服务",
  "summary": "Go 单二进制示例服务",
  "tags": ["personal", "project:demo-service"],
  "spec": {
    "name": "示例服务",
    "repository": "git@example.com:owner/demo-service.git",
    "runtime": "compose",
    "host": "prod-node-1",
    "runbook_md": "## 开发与测试\n\n运行 `go test ./...`。"
  },
  "change_note": "补充测试命令说明"
}
```

- 新建资产时传 `"base_revision": 0`；更新已有资产时传当前已知的 `revision`。
- 响应 `200`（新建为 `201`），返回更新后的完整资产对象（含新 `revision`）。

#### `POST /api/v1/assets/{kind}/{slug}/archive.tar.gz`

通过流式上传 `.tar.gz` 归档一次性创建或更新多文件资产（`deploy`、`skill`）或单文件资产（`file`）。

查询参数（或对应请求头）：

- `base_revision`（必填，整数，新建传 `0`）
- `title`（新建时必填，更新时可选保留原值）
- `summary`（可选）
- `tags`（逗号分隔，新建时必填，更新时可选保留原值）
- `note`（变更说明，可选）

服务端流式解包校验：拒绝绝对路径、`..` 路径穿越、符号链接、`deploy` 类型下的 `.git/` 或 `source/` 目录、单文件超过 `max_file_bytes` 或总解压体积超过 `max_archive_bytes` 的归档。

#### `DELETE /api/v1/assets/{kind}/{slug}?base_revision={N}`（等价 `POST /api/v1/assets/{kind}/{slug}/delete`）

软删除可见资产，校验 `base_revision`，保留历史版本记录。

---

## 3. Web 管理后台接口（管理员会话 Cookie `assetroom_admin`）

所有写操作必须携带与当前站点匹配的 `Origin` 头。

| 方法与路径 | 说明 |
| --- | --- |
| `POST /api/v1/admin/session` | 提交 `{ "password": "..." }` 登录并下发 `assetroom_admin` Cookie |
| `GET /api/v1/admin/session` | 查询当前管理员登录状态 |
| `DELETE /api/v1/admin/session` | 退出登录并清除会话 |
| `PUT /api/v1/admin/password` | 提交 `{ "current_password": "...", "new_password": "..." }` 修改管理员密码（bcrypt cost 12 原子写回 `config.yaml` 并吊销其余会话） |
| `GET /api/v1/admin/assets` | 查询全量资产（支持 `kind`、`tag`、`untagged=true`、`include_deleted=true`、`archived=1`（只看归档项目）、`q`、分页参数） |
| `POST /api/v1/admin/assets/batch-tags` | 批量为多条资产添加或移除标签（便于百余个项目快速归类） |
| `PUT /api/v1/admin/assets/{kind}/{slug}` | 管理员创建或编辑任意资产（含 `sensitive` 标签与未打标签资产） |
| `POST /api/v1/admin/assets/{kind}/{slug}/archive.tar.gz` | 管理员上传或更新文件/目录归档 |
| `POST /api/v1/admin/assets/{kind}/{slug}/undelete` | 撤销删除：按删除时的内容原样还原并生成新版本，须带当前 `base_revision`；资产未删除时返回 `400 bad_request` |
| `POST /api/v1/admin/assets/{kind}/{slug}/rollback` | 将资产回滚到指定历史 `target_revision`（生成新版本 `current_revision + 1`） |
| `GET /api/v1/admin/templates` | 列出全部授权模板 |
| `POST /api/v1/admin/templates` / `PUT /api/v1/admin/templates/{id}` / `DELETE /api/v1/admin/templates/{id}` | 新建、修改、删除授权模板（正被环境引用的模板禁止删除，返回 `409`） |
| `GET /api/v1/admin/environments` | 列出全部环境（含模板、权限、状态、最后访问时间与已读取凭据计数） |
| `POST /api/v1/admin/environments/preview` | 在不落库的前提下实时预览某套环境配置的生效项目集（`effective_projects`）、可见资产清单、默认未放行的关联 `sensitive` 候选资产（`related_sensitive_assets`）与项目开工完备度告警（`readiness_warnings`） |
| `POST /api/v1/admin/environments` | 创建环境并一次性返回新生成的环境授权码明文与一键复制的 Agent 开工引导提示词 |
| `PUT /api/v1/admin/environments/{id}` | 修改环境名称、模板、读写权限、`scoped_projects`、`include_assets`/`exclude_assets`、有效期 |
| `POST /api/v1/admin/environments/{id}/rotate-token` | 轮换该环境的授权码（旧码立即失效，一次性返回新码明文） |
| `POST /api/v1/admin/environments/{id}/revoke` | 立即撤销该环境授权码 |
| `GET /api/v1/admin/environments/{id}/exposed-credentials` | 汇总该环境自创建以来读取过的全部 `credential` 资产清单与最后读取时间，用于退役或泄露后盘点密钥轮换范围 |
| `GET /api/v1/admin/map` | 返回绘制资产地图所需的主机、项目、数据指针与凭据（只含绘图字段，不含 `runbook_md` 等长文本；凭据不含任何保密字段）及已保存的节点位置 |
| `PUT /api/v1/admin/map/positions` | 保存节点位置 `{positions: {"host/<slug>": {x, y}}}`，只更新传入的节点 |
| `DELETE /api/v1/admin/map/positions` | 清除全部已保存位置，恢复自动布局 |
| `GET /api/v1/admin/audit` | 分页查询审计日志（支持按 `env_id`、`asset_kind`、`asset_slug`、`action`、时间范围筛选） |
