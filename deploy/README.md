# AIM 部署说明

`deploy/` 将 Docker Compose、环境变量、部署配置、初始化脚本与部署自动化从根目录拆开，避免本地开发、生产、安全配置、观测与工具混在同一个 Compose 文件中。AIM 容器不再内置反向代理 / TLS 终止，由宿主或集群侧（nginx / Caddy / 云 LB / k8s ingress）负责。

## 目录

```text
deploy/
├── deploy.sh           # 生产部署自动化（preflight / init / migrate / up / down / rollback 等）
├── compose/
│   ├── base.yaml          # 核心服务 + 必需基础设施，不发布宿主机端口
│   ├── dev.yaml           # 本地开发端口映射，全部绑定 127.0.0.1
│   ├── prod.yaml          # 生产覆盖钩子（默认空，宿主或集群侧反代负责 80/443）
│   ├── observability.yaml # Prometheus / Loki / Promtail / Grafana
│   ├── bench.yaml         # 压测覆盖层：只替换 auth/logic 两个配置文件
│   └── tools.yaml         # RocketMQ Dashboard 等调试工具
├── config/
│   ├── local/             # 本地 Docker Compose 配置
│   ├── prod.example/      # 生产配置模板，真实生产文件不要提交
│   └── bench/             # 压测调参（仅 auth/logic，其余沿用 local/）
├── env/
│   ├── local.env
│   └── prod.example.env
├── scripts/
│   ├── migrate-postgres.sh
│   ├── init-rocketmq-topics.sh
│   └── init-seaweed-bucket.sh
├── grafana/  loki/  prometheus/  promtail/  tempo/   # 可观测性组件配置
```


## 本地开发

启动核心服务与基础设施：

```bash
docker compose --env-file deploy/env/local.env \
  -f deploy/compose/base.yaml \
  -f deploy/compose/dev.yaml \
  up -d --build
```

启动可观测组件：

```bash
docker compose --env-file deploy/env/local.env \
  -f deploy/compose/base.yaml \
  -f deploy/compose/dev.yaml \
  -f deploy/compose/observability.yaml \
  up -d
```

压测环境与本地开发是同一套服务定义，只多挂 `deploy/config/bench/{auth,logic}.yaml`
（token TTL 30m、临时会话消息不限制），因此不能与本地开发栈同时启动：

```bash
docker compose --env-file deploy/env/local.env \
  -f deploy/compose/base.yaml \
  -f deploy/compose/dev.yaml \
  -f deploy/compose/bench.yaml \
  up -d --build
```

压测脚本在 `dev-tool/bench/`（`benchmark.py`），端到端用例在 `dev-tool/e2e/`。

启动 RocketMQ Dashboard 等调试工具：

```bash
docker compose --env-file deploy/env/local.env \
  -f deploy/compose/base.yaml \
  -f deploy/compose/dev.yaml \
  -f deploy/compose/tools.yaml \
  --profile tools \
  up -d
```

本地发布端口均绑定 `127.0.0.1`，避免在远程开发机上误暴露数据库、Redis、RocketMQ、etcd 或管理 UI。

> 注意：`AIM_CONFIG_DIR` / `AIM_ENV_FILE` 如果使用相对路径，会按 Compose 文件所在目录解析。本仓库的 `deploy/env/local.env` 已使用 `../config/local` 与 `../env/local.env`，建议直接通过 `--env-file deploy/env/local.env` 使用；生产环境建议使用绝对路径。

## 生产部署

AIM 容器只暴露内部端口（`expose:`），不直接对外。生产环境的 TLS 终止、域名分发、限流与静态缓存由宿主或集群侧的反向代理（nginx / Caddy / 云 LB / k8s ingress 等）负责。

### 1. 准备服务器目录结构

```bash
sudo mkdir -p /etc/aim/config
sudo cp -r deploy/config/prod.example/* /etc/aim/config/
sudo cp deploy/env/prod.example.env /etc/aim/aim.env
# 编辑 /etc/aim/config/*.yaml、/etc/aim/config/seaweed-s3.json、/etc/aim/aim.env
# 替换所有 CHANGE_ME / example.com，配置真实域名、强随机密钥与生产密码。
```

仓库自带 `deploy.sh` 会按这套约定校验目录与文件：

```bash
deploy/deploy.sh preflight   # 仅校验，不修改任何东西
deploy/deploy.sh init        # 第一次部署时使用：不会覆盖已有 /etc/aim 内容
```

### 2. 附件文件域名对齐

`/etc/aim/config/attachment.yaml` 中的 `Seaweed.PublicEndpoint` 决定客户端拿到附件上传/下载 URL 时访问的域名。该值必须与客户端实际可访问的域名一致，否则会拿到错误 host 签名的预签名 URL。

```yaml
Seaweed:
  PublicEndpoint: https://files.your-domain.com   # 与外部反代里给 seaweed-s3:8333 暴露的域名一致
```

如果使用外部对象存储 / CDN，请把 `Seaweed.Endpoint` 也切到对应端点，并保证：

- 内部 `expose: 8333` 仍可被 aim-attachment 访问（如果继续走内置 SeaweedFS）。
- 凭据 / 桶名 / region 与外部存储匹配，且 `Seaweed.SecretKey` 强度满足生产要求。
- attachment 服务的 gRPC 端口 `8091` 不被反代或 ingress 暴露在公网。

### 3. LiveKit 控制面与媒体网络

- `aim-rtc`（`rtc.rpc`）只通过内部 gRPC `8086` 暴露给 gateway；控制面业务状态在独立 PostgreSQL `aim_rtc`，迁移由 `rtc-migrate` 按 `app/rtc/rpc/model/migrations/NNN_*.sql` 幂等执行。
- `livekit` 复用 Redis 做分布式协调，使用 `deploy/config/<env>/livekit.yaml`；`room.auto_create` 必须保持 `false`，由 `aim-rtc` 显式建房，避免旧 Token 重建已结束房间。
- 本地开发 `dev.yaml` 映射 `127.0.0.1:7880` 信令、`7881/tcp` ICE/TCP、`7882/udp` 单 UDP mux；`livekit.yaml` 不固定 `node_ip`（由 LiveKit 自动使用容器网卡 IP），避免浏览器过滤 `127.0.0.1` 回环 ICE candidate 导致媒体连接超时。
- 生产 `deploy/config/prod.example/rtc.yaml` 的 `LiveKit.InternalURL` 指向 `http://livekit:7880`，`PublicWSURL` 指向 `wss://<livekit-domain>`；`livekit.yaml` 开启 `use_external_ip: true`。`prod.yaml` 预留 `127.0.0.1:7880` 供宿主反代、`7881/tcp` 与 `50000-60000/udp` 供 WebRTC 媒体；这些端口不是 AIM REST 入口，需在防火墙/安全组放行。
- 生产反向代理需为 LiveKit 信令域名透传 WebSocket Upgrade 与查询参数（`/rtc`、`/twirp/*` 等），使用可信 CA 证书；不要把 LiveKit Twirp API 直接暴露给公网客户端，`rtc.rpc` 与 `aim_rtc` 不发布宿主机端口。
- LiveKit Webhook 使用 `deploy/config/<env>/livekit.yaml` 中的 `webhook.api_key` 签名并投递到内部 `http://aim-gateway:8888/api/rtc/webhooks/livekit`；网关只保留原始请求体、限制 1 MiB，并由 `rtc.rpc` 校验 JWT 与 SHA256 摘要。生产不要把该回调路径作为普通用户接口开放。
- TURN/TLS 为生产预留：启用 `livekit.yaml` 的 `turn.enabled` 并配置独立 `turn.domain`、证书 `cert_file/key_file`、`tls_port`（无 L4 LB 时用 443）及 `udp_port`，在防火墙放行对应端口和 TURN relay range。`deploy/config/prod.example/livekit.yaml` 默认关闭，待证书与域名就绪后启用。
- 被移出群的用户无法再获取新 Token；已在线参与者的即时踢除不在本期范围，后续通过群成员变更事件联动 `RemoveParticipant`。

### 4. 启动 / 停止 / 回滚

```bash
deploy/deploy.sh migrate     # 显式跑一次 auth / logic / attachment / search / rtc 的 PostgreSQL 迁移 + RocketMQ topic + SeaweedFS bucket
# 历史回填搜索索引（独立一次性命令；先启动 search 与消费者）
docker compose --env-file deploy/env/local.env -f deploy/compose/base.yaml -f deploy/compose/dev.yaml --profile backfill run --rm search-backfill
deploy/deploy.sh up          # docker compose up -d --build（自动包含 migrate）
deploy/deploy.sh status      # 容器与 healthcheck 状态
deploy/deploy.sh logs aim-gateway --tail 200
deploy/deploy.sh down
deploy/deploy.sh rollback    # 回滚到上一次 deploy 前的 /etc/aim 快照（详见脚本说明）
```

`up` / `down` / `rollback` 都会先在 `/var/backups/aim/YYYYmmdd-HHMMSS/` 留一份当前 `/etc/aim` 快照，`rollback [id]` 可按时间戳回退到任一历史快照。生产默认只暴露宿主或集群侧反代的 80/443；PostgreSQL、Redis、RocketMQ、etcd、gateway gRPC 等只在 Docker 内部网络访问。

### 4. 自接反向代理
### 5. 自接反向代理
外部反代至少需要把以下流量转到 `aim-gateway:8888`、`seaweed-s3:8333` 与 `livekit:7880`（容器端口以 Compose 为准）：

- 客户端 REST + WebSocket：建议路径 `/`（带 `Upgrade` / `Connection: upgrade` 头透传，长连接 idle 超时建议 ≥ 60s）。
- 附件上传 / 下载：宿主机或 ingress 监听 `https://files.your-domain.com` 转 `seaweed-s3:8333`，保留 `Host` 头或显式改写为内部 S3 端点。
- LiveKit 信令：宿主机或 ingress 监听 `https://<livekit-domain>`（`wss://`）转发到 `livekit:7880`，透传 `Upgrade` / `Connection: upgrade`；媒体端口按上一节单独放行。

> 注意：`AIM_CONFIG_DIR` / `AIM_ENV_FILE` 如果使用相对路径，会按 Compose 文件所在目录解析。本仓库的 `deploy/env/local.env` 已使用 `../config/local` 与 `../env/local.env`，建议直接通过 `--env-file deploy/env/local.env` 使用；生产环境请使用绝对路径（例如 `/etc/aim/aim.env`）。

## 初始化与迁移

- auth / logic / attachment / search / rtc 的 PostgreSQL 迁移由 `deploy/scripts/migrate-postgres.sh` 执行，按 `NNN_*.sql` 字典序自动执行目录内所有 SQL，避免在 Compose command 中硬编码迁移文件列表。
- RocketMQ topic 与消费/生产 group 由 `deploy/scripts/init-rocketmq-topics.sh` 创建（`rocketmq-init` 容器在 broker healthy 后执行），`updateTopic`/`updateSubGroup` 可重复执行；broker 关闭 auto-create，topic 必须预创建才能发送。
- SeaweedFS bucket 由 `deploy/scripts/init-seaweed-bucket.sh` 创建。

`app/*/etc/*.yaml` 仍保留为本地 `go run` / 单服务调试默认配置；Docker Compose 部署统一挂载 `deploy/config/<env>/*.yaml`。

## 兼容入口

根目录 `docker-compose.yaml` 现在只是本地开发兼容入口，include：

- `deploy/compose/base.yaml`
- `deploy/compose/dev.yaml`
- `deploy/compose/observability.yaml`
- `deploy/compose/tools.yaml`

旧命令如 `docker compose up -d postgres redis rocketmq-namesrv rocketmq-broker rocketmq-proxy etcd tempo grafana` 仍可作为兼容入口启动部分本地依赖；完整服务、迁移与新增部署请直接使用上面的分层 Compose 命令。
