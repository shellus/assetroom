# assetroom Agent 接入指南

本服务是按环境授权的资产资料库，提供当前环境获授权的主机清单（`host`）、项目条目与开工说明（`project`）、外层部署包（`deploy`）、凭据（`credential`）、Skill（`skill`）、小文件（`file`、`≤ 20 MiB`）、外部大资产指针（`pointer`）与通用规范（`profile`）。

> 安全提醒：在容器镜像构建或会被跨会话缓存的云端 setup 阶段，不要把环境授权码或拉取下来的敏感凭据固化进镜像层；请在会话运行时通过环境变量或临时目录实时拉取。

## 1. 环境变量约定

```sh
export ASSETROOM_URL="{{BASE_URL}}"
export ASSETROOM_TOKEN="ar_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
```

## 2. 推荐方式：单文件无依赖 Python 工具 `ar.py`

只要环境具备 Python 3.8+（无需 `pip install` 任何第三方包），下载 `ar.py` 即可完成全部读写与环境装配操作：

```sh
curl -fsSL "$ASSETROOM_URL/ar.py" -o ar.py

# 1) 查看当前环境权限与全局可见资产目录（建立全局视野，默认单行精简；加 --full 展开完整长摘要）
python3 ar.py overview

# 2) 聚焦目标项目：一步聚合项目详情、宿主机、外层部署包、备份指针、凭据就绪态与完整开工说明（runbook_md）
python3 ar.py workon demo-service

# 3) 按需一键装配私有 Git 仓库 HTTPS 拉取凭据（若当前环境已获授权对应 Git 凭据）
#    自动将 git@github.com: 等 SSH 地址重写走 HTTPS 443，兼容封禁 22 端口的云端沙箱
python3 ar.py setup-git --cred github-pat

# 4) 按需一键装配受管 SSH 私钥与主机别名配置（若当前环境已获授权 SSH 凭据）
python3 ar.py setup-ssh --cred personal-ssh

# 5) 按需安装当前任务用得上的 Skill（支持 claude / codex / agy 或自定义目录）
python3 ar.py skill install project-docs --target claude
python3 ar.py skill install find-docs --target claude

# 6) 按需拉取、对比并推送多文件外层部署包（自动记录并校验 base_revision 乐观锁）
python3 ar.py pull deploy/demo-service -o ./deploy-demo
python3 ar.py diff ./deploy-demo
python3 ar.py push ./deploy-demo -m "更新容器健康检查配置"

# 7) 使用业务凭据：优先通过 exec 注入子进程（减少明文进入对话记录），也支持直接 get 读取明文
python3 ar.py exec --cred demo-api-key -- python3 scripts/verify.py
python3 ar.py get credential/demo-api-key

# 8) 更新结构化资产（如补充项目 runbook_md 或登记外部备份指针）
python3 ar.py set project/demo-service --spec-file ./project-spec.json -m "补充构建与测试步骤"

# 项目停用后归档：保留资料，默认清单与同步不再包含它
python3 ar.py archive demo-service --reason "已由新服务取代" --location "源码与数据位置" --restore "恢复要点"
python3 ar.py list --archived
python3 ar.py unarchive demo-service

# 9) 长期使用的环境：同步全部可见资产到离线缓存（含凭据明文），并安装全局 Skill 与指令；断网时读取命令自动改用缓存
python3 ar.py sync
python3 ar.py sync --if-stale 1h   # 会话启动时调用，未过期立即返回
python3 ar.py logout               # 清除本机授权码、缓存与受管内容

# 10) 任务收尾扫描当前工作区下所有已拉取资产目录是否存在未写回的本地修改
python3 ar.py status
```

## 3. 工作流规范：开工按需装配与收尾资产同步

### 3.1 开工按需最小装配（禁止全量落盘）

本节适用于一次性云端会话。长期使用的环境先执行 `ar.py login` 与 `ar.py sync`，再用系统定时任务每小时执行 `ar.py sync --if-stale 50m`。

- **全局看目录，动手只按需**：`ar.py overview` 提供全局架构与上下游视野；实际落盘操作必须通过 `ar.py workon <project-slug>` 聚焦到用户指定的目标项目。
- **三不原则**：
  1. **不批量克隆无关代码仓库**：只拉取当前任务目标项目（及必要的直连联动项目）的 Git 仓库；
  2. **不批量拉取无关 `deploy/*` 包**：只拉取当前正在核查或修改的目标服务部署包；
  3. **不全量安装所有 `skill/*`**：先读 `profile/*` 与通用工程规范类 Skill，其余专项 Skill（如前端设计、文档检索、图表绘制等）仅在当前任务涉及对应领域时按需安装。

### 3.2 任务收尾资产同步规则（以 `git push` / 线上验证为检查点）

每次任务完成准备交付前（纯代码/文档任务在 **`git push` 完成后**，含运维发布任务在 **`git push` 且线上部署健康检查通过后**），必须执行 `python3 ar.py status` 并核对本次任务是否触及以下 **5 类外部资产变更**：

1. **外层部署与运行配置变更**（`docker-compose.yml`、`systemd` 服务单元、`config.yaml`、`backup.sh`、备份 `rules.yaml`、反向代理配置）→ **必须在线上部署生效并验证通过后**执行 `ar.py push deploy/<slug>` 写回（严禁在未上线或上线未验证前提前写回，确保 `deploy/*` 永远代表线上真实运行态）；
2. **项目拓扑与开工契约变更**（新项目立项、迁移宿主机、变更域名/端口、变更构建测试命令、新增上下游 `relations` 或新凭据引用）→ 执行 `ar.py set project/<slug>` 更新元数据与 `runbook_md`；
3. **凭据新增或轮换**（新增机器令牌、轮换 API Key）→ 在当前环境权限允许时更新 `credential/<slug>`，或提醒管理员更新；
4. **通用规范、Skill 或外部备份指针变更** → 更新对应的 `skill/*`、`profile/*`、`file/*` 或 `pointer/*`；
5. **主机配置或生命周期变更**（IP、规格、防火墙策略、退役状态）→ 更新 `host/<slug>`。

> **免刷版约束**：若本次任务仅涉及仓库内部业务代码、UI 细节或单元测试改动，未触及上述 5 类外部契约与运行配置，**不要**无故重复写入 `assetroom`，避免产生无效版本噪音与多环境并发冲突。

## 4. 纯 `curl` 访问方式（无 Python 环境）

所有接口均通过 `Authorization: Bearer $ASSETROOM_TOKEN` 鉴权。为兼容受限云端出站代理，所有更新与删除接口均支持 `POST`。

```sh
# 获取当前环境身份与限制
curl -fsSL -H "Authorization: Bearer $ASSETROOM_TOKEN" "$ASSETROOM_URL/api/v1/whoami"

# 获取单行精简的可见资产总览 Markdown（加 &full=1 可展开完整长摘要）
curl -fsSL -H "Authorization: Bearer $ASSETROOM_TOKEN" "$ASSETROOM_URL/api/v1/overview?format=md"

# 获取单个资产完整 JSON（含 revision、tags、spec、files）
curl -fsSL -H "Authorization: Bearer $ASSETROOM_TOKEN" "$ASSETROOM_URL/api/v1/assets/project/demo-service"

# 流式下载并解包 deploy 或 skill 多文件资产
mkdir -p deploy-demo
curl -fsSL -H "Authorization: Bearer $ASSETROOM_TOKEN" \
  "$ASSETROOM_URL/api/v1/assets/deploy/demo-service/archive.tar.gz" | tar -xz -C deploy-demo

# 流式打包并推送 deploy 或 skill 更新（需传入当前已知的 base_revision；新建传 0）
tar -czf - -C deploy-demo . | curl -fsSL -X POST \
  -H "Authorization: Bearer $ASSETROOM_TOKEN" \
  -H "Content-Type: application/gzip" \
  --data-binary @- \
  "$ASSETROOM_URL/api/v1/assets/deploy/demo-service/archive.tar.gz?base_revision=1&note=update"
```

## 5. 常见提示与权限说明

- 若 `ar.py workon <project>` 显示某项 `credential/*` 或 `deploy/*` 为 `[未放行]`，说明该资产带有 `sensitive` 标签默认隔离；若当前任务确实需要克隆该私有库或查线上数据，请明确告知用户在 `assetroom` 管理后台的该环境详情页一键放行对应资产。
- `403 shared_asset_read_only`：单项目环境不能修改技能、全局指令或通用资产；确有需要时请用户在管理后台为该环境单独放行。
- `409 revision_conflict`：提交的 `base_revision` 落后于服务端最新版本；请先重新 `get` / `pull` 合并后再推送。
- `413 payload_too_large`：单文件超过上限（默认 `20 MiB`）；大型备份或安装包请登记为 `pointer` 类型资产。
