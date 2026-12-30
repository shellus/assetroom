# 服务端部署与在线备份恢复

## 1. 目录结构（外层部署目录 + `source/`）

```text
/data/compose/assetroom/
├── docker-compose.yml
├── config/
│   └── config.yaml          # 唯一运行配置（容器内挂载为 /etc/assetroom/config.yaml）
├── data/
│   ├── assetroom.db         # SQLite WAL 主数据库
│   └── blobs/               # SHA-256 内容寻址不可变文件块
├── backups/                 # 在线一致性 SQLite 快照输出目录
└── source/                  # 本代码仓库检出副本（提供示例配置；也可用于从源码构建）
```

## 2. 初始化与启动

1. 创建目录并准备配置：

   ```sh
   mkdir -p config data backups
   cp source/config.example.yaml config/config.yaml
   cp source/deploy/docker-compose.example.yml docker-compose.yml
   ```

2. 编辑 `config/config.yaml`：
   - 将 `listen` 设为 `"0.0.0.0:8090"`，`data_dir` 设为 `"/data"`；
   - 将 `trusted_proxies` 设为反向代理容器所在内网网段（如 `"172.16.0.0/12"`、`"127.0.0.1/32"`）；
   - 设置 `admin.password`（首次启动自动以 bcrypt cost 12 哈希并原子写回）。

3. 赋予容器非 root 用户（UID/GID `10001`）写权限并启动：

   ```sh
   chown -R 10001:10001 config data backups
   docker compose up -d
   ```

4. 配置反向代理终止 TLS 并转发至 `assetroom:8090`（调大 `client_max_body_size 60m;` 以容纳 50 MiB 多文件包上传）。

5. 升级时修改镜像标签后执行 `docker compose pull && docker compose up -d`。可用标签：
   - `v*`：正式版本，生产环境建议固定到具体版本；
   - `latest`：最新的正式版本；
   - 40 位提交号：`main` 分支上通过测试的每个提交。

## 3. 在线备份与灾难恢复

服务端运行在 SQLite `WAL` 模式下，备份前应先通过内置子命令生成一致性快照，避免直接复制活跃的 `.db` / `-wal` 文件：

```sh
docker compose exec -T assetroom assetroom backup \
  --config /etc/assetroom/config.yaml \
  --out /backups/assetroom-latest.db
```

完整状态由一致性快照 `backups/assetroom-latest.db` 与内容寻址目录 `data/blobs/` 共同组成。恢复备份所需的外部存储地址与密码必须在 `assetroom` 服务外部独立留存一份。
