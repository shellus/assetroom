# assetroom

**别再把资产放在一台特定的电脑上。** 主机清单、项目资料、部署配置、凭据和 Agent 技能，放进 assetroom 集中管理。新电脑、公司电脑、临时容器，或手机里的云端 Agent，任何环境只需要一个 URL 和一个 Key，就能取回该看的部分并开工。

![资产按项目归档在 assetroom；原来的电脑连不上时，新电脑、公司电脑和手机里的云端 Agent 各用一把 Key，按授权模板取回各自可见的部分](docs/images/hero.svg)

像一个随身储物空间，走到哪里都能打开。assetroom 部署在自己的服务器上，资产由自己保管。

## 不是一大坨备份

**按项目归档。** 每个项目关联自己的主机、仓库地址、部署包、凭据和开工说明。执行 `ar.py workon demo-service`，拿到的就是这个项目的开工资料，不用在一堆文件里翻找。

**按模板开放。** 每个环境有自己的 Key，套用一个授权模板，只能看到该看的部分：

| 授权模板 | 能看到 | 适合 |
| --- | --- | --- |
| 个人全量 | 全部资产 | 自己的主力电脑 |
| 个人开发 | 全部个人与通用资产，含敏感凭据 | 自己信任的个人服务器与开发环境 |
| 公司开发 | 全部公司与通用资产，含敏感凭据 | 自己信任的公司电脑 |
| 单项目 | 指定项目及其主机、部署包，加上通用资产，不含敏感凭据 | 临时的云端 Agent |

模板可以修改，也可以为某个环境单独放行或排除某项资产。

## 新电脑，三条命令

```sh
export ASSETROOM_URL="https://assetroom.example.com"
export ASSETROOM_TOKEN="ar_xxxxxxxxxxxxxxxxxxxxxxxxxx"

curl -fsSL "$ASSETROOM_URL/ar.py" -o ar.py
python3 ar.py --url "$ASSETROOM_URL" --token "$ASSETROOM_TOKEN" login
python3 ar.py sync
```

`sync` 把授权范围内的资产同步到本机，并为已安装的 Claude Code、Codex 等 Agent 装好技能与全局指令。之后断网也能读取。`ar.py` 是单个文件，只需要 Python 3.8+，不用安装其他依赖。

## 只有手机，一句话开工

在手机上打开一个全新的云端 Agent，把下面这句话发给它：

```text
阅读 https://assetroom.example.com/guide ，使用环境变量 ASSETROOM_URL=https://assetroom.example.com 与 ASSETROOM_TOKEN=<环境授权码> 查看当前可用资产并开始目标项目的开发。
```

Agent 会自行查到项目在哪台主机、仓库地址是什么、怎么构建和部署、需要哪些凭据，不必每次重新交代。

## 部署服务端

一个容器加一个数据目录，需要一台有域名和 HTTPS 的服务器。镜像为 `ghcr.io/shellus/assetroom`，也可从 [Releases](https://github.com/shellus/assetroom/releases) 下载单文件程序直接运行。步骤见[部署与恢复](deploy/README.md)。

凭据在服务端以明文存储，服务器的访问权限与备份需要自行保护。

## 存什么，不存什么

| 内容 | 存放位置 |
| --- | --- |
| 全局指令、主机、项目说明、凭据、部署包、技能、小文件 | assetroom |
| 源代码 | Git，assetroom 记录仓库地址 |
| 数据库备份、大型安装包 | 备份仓库或网盘，assetroom 记录位置与恢复方法 |

没有推送的代码、没有备份的数据，以及没有写回 assetroom 的修改，仍只留在原来的电脑上。assetroom 自身也需要备份，备份密码应在服务之外另存一份，见[部署与恢复](deploy/README.md)。

## 为什么放心交给 Agent

- **Key 可控**：每个环境的 Key 可设为只读、设置过期时间或随时撤销，互不影响。
- **改动不会互相覆盖**：每次写回都校验版本号，冲突时拒绝写入；历史版本保留，可以回滚。
- **访问有记录**：哪个环境读过哪些凭据都可查。电脑丢失或被盗时，撤销它的 Key，再按清单轮换凭据；撤销不能收回已同步到该电脑的内容。
- **临时环境改不了公共内容**：单项目环境对技能、全局指令和通用资产只读，不会影响其他环境。
- **只管资产**：不代理 SSH 连接，不远程执行命令。

## 常用命令

```sh
python3 ar.py overview                                # 查看当前环境可见的全部资产
python3 ar.py workon demo-service                     # 汇总一个项目的开工资料
python3 ar.py setup-git --cred github-token           # 配置 Git 访问凭据
python3 ar.py setup-ssh --cred prod-ssh               # 配置 SSH 私钥与主机别名
python3 ar.py pull deploy/demo-service -o ./deploy-demo
python3 ar.py diff ./deploy-demo
python3 ar.py push deploy/demo-service ./deploy-demo -m "更新容器健康检查间隔"
python3 ar.py exec --cred search-api -- python3 search.py "query"  # 使用凭据但不显示明文
python3 ar.py archive demo-service --reason "已停用"    # 归档停用的项目，保留资料但不再出现在清单里
python3 ar.py status                                  # 检查尚未写回的本地修改
```

没有 Python 时可以只用 `curl`，用法见[接入指南](internal/bootstrap/guide.md)与 [HTTP API 规范](docs/dev-spec/api.md)。

## 技术栈与结构

- **服务端**：Go 单二进制 + SQLite（纯 Go `modernc.org/sqlite`，免 CGO）+ 内容寻址文件块存储（`SHA-256`）。
- **管理后台**：React + TypeScript + Vite + Mantine，构建后通过 Go `embed` 内嵌于同一二进制。
- **环境端脚本**：Python 3.8+ 标准库单文件 `ar.py`，内嵌于服务端 `/ar.py` 端点。

常用开发与验证命令：

```sh
cd web && npm ci && npm run build && npm test && cd ..
go vet ./... && go test ./...
```

## 文档索引

- [服务端部署与备份恢复](deploy/README.md)
- [Agent 接入指南](internal/bootstrap/guide.md)
- [领域术语表](GLOSSARY.md)
- [项目开发与安全规则](AGENTS.md)
- [需求与已定决策](docs/requirements.md)
- [架构、数据模型与权限设计](docs/dev-spec/architecture.md)
- [HTTP API 规范](docs/dev-spec/api.md)

## 许可证

[MIT](LICENSE)
