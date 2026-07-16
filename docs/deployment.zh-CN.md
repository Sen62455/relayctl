# 生产部署

[简体中文](deployment.zh-CN.md) | [English](deployment.md)

本文说明 RelayCtl 支持的 Docker Compose 和原生 Windows Service 部署、
PostgreSQL 备份与恢复演练、可观测性出口，以及受控升级流程。

## 生产环境不变量

- 必须使用 PostgreSQL；内存模式和演示数据仅用于开发。
- `APIM_MASTER_KEY` 必须长期保持不变，并保留一份离线副本。密钥丢失后，
  已保存的上游凭据将无法解密。
- 浏览器只应访问一个带认证的同源 Web 入口，不要把 API 直接暴露到不可信网络。
- 任何非回环地址的浏览器部署都必须使用 TLS，并保持
  `APIM_SESSION_SECURE=true`。
- `APIM_ALLOWED_ORIGINS` 必须填写包含协议和端口的精确 Origin，不支持通配符。
- `APIM_TRUSTED_PROXY_CIDRS` 只列出 RelayCtl 确实信任的反向代理网络；
  列表外的直连客户端不能伪造客户端地址。
- 一个生产数据库默认只运行一套 Scheduler/Worker。只有完成租约行为验证后，
  才能部署多个 Worker 副本。
- Bootstrap 用户名和密码是一次性凭据。首个管理员能够登录后应立即删除。
- 数据库、备份归档、Manifest、恢复演练报告和 `APIM_MASTER_KEY` 应放在不同
  故障域。

## 发布产物与校验

正式版本位于
[github.com/Sen62455/relayctl/releases](https://github.com/Sen62455/relayctl/releases)。
每个版本包含 Linux amd64/arm64 API、Windows amd64 API、独立 Web 静态资源和
`SHA256SUMS`，同时向 GitHub Container Registry（GHCR）发布 amd64/arm64
API 与 Web 镜像。

使用 GitHub CLI 和 PowerShell 下载并校验：

```powershell
$version = '1.0.0'
$releaseDirectory = Join-Path $PWD "dist\release-$version"
New-Item -ItemType Directory -Force $releaseDirectory | Out-Null
gh release download "v$version" --repo Sen62455/relayctl --dir $releaseDirectory

Push-Location $releaseDirectory
try {
  Get-Content .\SHA256SUMS | ForEach-Object {
    if ($_ -notmatch '^([a-f0-9]{64})  (.+)$') { throw "校验和格式错误：$_" }
    $expected = $Matches[1]
    $file = $Matches[2].TrimStart('*')
    $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $file).Hash.ToLowerInvariant()
    if ($actual -ne $expected) { throw "SHA-256 不匹配：$file" }
  }
}
finally { Pop-Location }
```

不应安装未列入 `SHA256SUMS` 或校验失败的文件。源码和 Release 压缩包不会
包含部署密钥、`APIM_MASTER_KEY`、数据库备份或已配置的上游凭据。

## Docker Compose

生产栈使用两个多阶段镜像：

- `deploy/Dockerfile` 构建静态 Go API，并包含维护 Worker 所需的
  PostgreSQL 17 客户端。
- `deploy/web/Dockerfile` 构建 React 应用，再由非特权 nginx 提供服务。
  `/api/*` 通过私有 Docker 网络转发到 API，因此浏览器请求保持同源。

API 只发布到 `127.0.0.1:18080`，用于本机健康检查和 Prometheus。Web 默认
监听 `127.0.0.1:8088`；需要远程访问时，在它前面部署现有 TLS 反向代理。

### 准备密钥

创建 `deploy/.env.production`，并限制为部署账号可读。请生成三个互不相同的
长密码。`RELAYCTL_DB_PASSWORD` 和 `RELAYCTL_MAINTENANCE_PASSWORD` 会写入
PostgreSQL URI，因此必须是 URI 安全字符，推荐 Base64URL。

```dotenv
POSTGRES_ADMIN_PASSWORD=replace-with-a-distinct-long-random-value
RELAYCTL_DB_PASSWORD=replace-with-a-long-base64url-value
RELAYCTL_MAINTENANCE_PASSWORD=replace-with-another-long-base64url-value
APIM_MASTER_KEY=replace-with-base64-of-exactly-32-random-bytes
RELAYCTL_ORIGIN=https://relayctl.example.com
APIM_BOOTSTRAP_ADMIN_USERNAME=admin
APIM_BOOTSTRAP_ADMIN_PASSWORD=replace-with-a-one-time-long-password
APIM_RELEASE_REPOSITORY=Sen62455/relayctl

# 审查 Release Tag 后使用；生产环境最好进一步固定到镜像摘要。
RELAYCTL_API_IMAGE=ghcr.io/sen62455/relayctl-api:1.0.0
RELAYCTL_WEB_IMAGE=ghcr.io/sen62455/relayctl-web:1.0.0

RELAYCTL_BIND_ADDRESS=127.0.0.1
RELAYCTL_HTTP_PORT=8088
RELAYCTL_API_PORT=18080
RELAYCTL_POSTGRES_PORT=5433
RELAYCTL_BACKEND_SUBNET=172.30.77.0/24
RELAYCTL_BACKEND_GATEWAY=172.30.77.1
RELAYCTL_WEB_PROXY_IP=172.30.77.3
APIM_TRUSTED_PROXY_CIDRS=172.30.77.3/32,172.30.77.1/32
RELAYCTL_VERSION=1.0.0
RELAYCTL_COMMIT=<full-git-commit>
RELAYCTL_BUILD_DATE=2026-07-16T00:00:00Z
APIM_SESSION_SECURE=true
TZ=Asia/Hong_Kong
```

在 Windows 上生成稳定 Master Key：

```powershell
$bytes = New-Object byte[] 32
$rng = [Security.Cryptography.RandomNumberGenerator]::Create()
try { $rng.GetBytes($bytes) } finally { $rng.Dispose() }
[Convert]::ToBase64String($bytes)
```

保护环境文件：

```powershell
icacls.exe .\deploy\.env.production /inheritance:r /grant:r "$env:USERNAME`:(F)" "SYSTEM:(F)" "Administrators:(F)"
```

全新 PostgreSQL Volume 第一次启动时，初始化脚本保留 `postgres` 作为 Bootstrap
管理员，并创建两个运行时角色：

- `relayctl` 拥有应用数据库，但没有 Superuser、`CREATEDB` 或
  `CREATEROLE` 权限；
- `relayctl_maintenance` 拥有 `CREATEDB`，是 `relayctl` 的成员，只用于
  备份和隔离恢复演练。

API 的常规存储和恢复验证使用应用连接；维护连接只用于备份命令、创建和删除
临时演练数据库。维护角色不是 Superuser。

`/docker-entrypoint-initdb.d` 只会在空数据目录执行。旧 Compose 创建的
`relayctl-postgres` Volume 不会自动转换角色。应先完成备份和校验，再由 DBA
创建上述角色、把数据库与对象所有权转移给 `relayctl`、向
`relayctl_maintenance` 授予 `relayctl` 成员关系，并去掉应用角色的
Superuser。绝不能用 `docker compose down -v` 充当角色迁移。

### 校验并启动

每次部署前执行配置校验。渲染后的配置含密钥，不要重定向到日志或工单。

```powershell
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml config --quiet
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml pull api web postgres
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml up -d
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml ps
```

首次启动后检查角色：

```powershell
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml exec -T postgres `
  psql --no-psqlrc -U postgres -d relayctl -c "SELECT rolname, rolsuper, rolcreatedb, rolcreaterole, CASE WHEN rolname='relayctl_maintenance' THEN pg_has_role('relayctl_maintenance','relayctl','MEMBER') END AS relayctl_member FROM pg_roles WHERE rolname IN ('relayctl','relayctl_maintenance') ORDER BY rolname;"
```

`relayctl` 的三个能力列都必须为 false；`relayctl_maintenance` 只能让
`rolcreatedb` 为 true，并且 `relayctl_member` 为 true。

检查 API 三个入口：

```powershell
Invoke-RestMethod http://127.0.0.1:18080/api/v1/system/healthz
Invoke-RestMethod http://127.0.0.1:18080/api/v1/system/readyz
Invoke-WebRequest http://127.0.0.1:18080/metrics -UseBasicParsing
```

通过 `RELAYCTL_ORIGIN` 登录，创建第二个管理员并确认其可登录。随后清空
`deploy/.env.production` 中两个 Bootstrap 值，只重建 API 容器：

```powershell
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml up -d --force-recreate api
```

互联网或局域网部署禁止设置 `APIM_SESSION_SECURE=false`；它只适用于临时
回环 HTTP 测试。

### TLS 反向代理

外层反向代理必须：

- 终止 TLS，把原始 `Host` 转发到 `127.0.0.1:8088`；
- 保持与 `RELAYCTL_ORIGIN` 完全一致的公开 Origin；
- 允许正常 Cookie 和 `/api/` 下所有方法；
- 除非端点确实需要，否则请求体上限不得大于内层 nginx 上限；
- 覆盖客户端传来的 `X-Forwarded-For`，或把真实 TCP Peer 追加到可信链路，
  不能原样透传客户端伪造的链；
- 不得把 `127.0.0.1:18080` 或 PostgreSQL `5433` 暴露到网络。

Compose 为内层 nginx 固定 `172.30.77.3`，网关固定 `172.30.77.1`，因此
默认可信代理列表是确定的。若网段冲突，要同时修改子网、网关和 Web Proxy IP。
若外层 TLS Proxy 也出现在 `X-Forwarded-For` 中，将其精确地址或最小受控 CIDR
加入 `APIM_TRUSTED_PROXY_CIDRS`。

只有直连 TCP Peer 命中可信代理 CIDR，RelayCtl 才接受 `X-Forwarded-For` 或
`X-Real-IP`。它从右向左遍历代理链，以首个不可信地址作为客户端。格式错误、
整条链都可信或直连 Peer 不可信时，会退回直连地址。空条目、无前缀长度的裸
地址、映射 IPv4 的 IPv6 CIDR 和 `/0` 都会被拒绝；生产配置无效会阻止 API
启动。这里只应填写代理基础设施，不能填写客户端网段。

登录失败在五分钟窗口内受两级限制：同一 IP 和规范化用户名最多 10 次；同一
IP 的所有用户名合计最多 50 次。用户名键不区分大小写，以去空白后的哈希存储，
不会出现在认证指标中。登录成功只清除该 IP 与用户名组合，不会清除该 IP 的
整体撞库历史。

内层 nginx 设置安全 Header，且不代理 `/metrics`。API 默认也拒绝非回环 Peer
访问指标。Compose 内置 Prometheus 是明确例外：它通过私有 Backend 网络访问
`api:8080`，因此 Compose 设置 `APIM_METRICS_ALLOW_REMOTE=true`。不得把该
容器端口发布到非回环 Host。

### 容器备份归属

Compose 默认启用 RelayCtl 维护备份 Worker，输出保存到
`relayctl-backups` Volume。应把完整备份复制到独立存储，并监控最近成功时间。

```powershell
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml cp api:/var/lib/relayctl/backups/. D:\RelayCtlBackups\docker-export
```

只传输完整的 `.dump` 与对应 `.manifest.json`；排除 `.partial-*` 目录。
离机前再次校验 SHA-256。

若 Windows Docker Host 使用下方 Host 脚本执行带 Manifest 的定时备份和恢复
演练，请将连接指向 `127.0.0.1:5433`，并设置
`APIM_BACKUP_ENABLED=false`。同一备份计划只能有一个 Owner。

### 数据保留与降采样

`APIM_MAINTENANCE_ENABLED=true` 启用数据库维护循环。运维页中的保留策略会
先生成长周期聚合，再删除过期的高基数请求观测、采集执行、配置快照、审计和
集成事件。缩短保留期前应查看预计 Cutoff、完成可验证备份，并检查下一条
`maintenance_runs` 中的 `retention` 结果。

请求交接按完整 UTC 小时进行。一个 `DELETE ... RETURNING` 语句决定实际进入
聚合的行，因此并发迟到数据要么被纳入本次聚合，要么保留到下次执行。重跑会
合并计数数组和延迟直方图，而不是拼接 P50/P95/P99。历史可靠性只读取完全位于
查询区间内的 Rollup 小时，边界小时会省略而不是高估。

保留策略是永久删除，不是归档。SLO 和计费分析应保留足够窗口；法律或事故留存
使用不可变离机备份。同一生产数据库只能有一个维护 Owner。

大量删除会产生 Dead Tuple。重点监控 `pg_stat_user_tables` 的 `n_dead_tup`、
`last_autovacuum` 和 `last_autoanalyze`，尤其是大幅缩短策略后的
`request_observations`。若死元组持续增加或统计信息过旧，应调优 Autovacuum。
时间序列表接近约一亿行时，应通过评审后的数据库迁移引入按时间分区和 Drop
Partition 保留，不能假设单表策略无限扩展。

## 原生 PostgreSQL 备份

`scripts/backup-postgres.ps1` 在临时目录生成 PostgreSQL Custom Archive，
用 `pg_restore` 检查可读性，计算 SHA-256，写入带版本的 Manifest，再原子发布
两个文件。保留清理永不删除最新的 `MinimumBackups`，且只删除有效 RelayCtl
Manifest 指向的文件。

每次运行会在 `maintenance_runs` 中依次写入 `running` 和 `succeeded` 或
`failed`，运维页可查看安全的文件名、大小、SHA-256、结果和固定错误码。
PostgreSQL 自身不可用时，历史写入是尽力而为。本地 JSONL 和数据库都不会保存
连接 URI 或密码。

优先使用受保护的 `pgpass.conf`。写在连接 URI 中的密码可能在 PostgreSQL
工具运行期间被本机进程检查看到。

手工备份：

```powershell
.\scripts\backup-postgres.ps1 `
  -DatabaseUrl 'postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable' `
  -RestoreRole relayctl `
  -Destination 'D:\RelayCtlBackups' `
  -RetentionDays 30 `
  -MinimumBackups 7 `
  -PostgresBin 'C:\Program Files\PostgreSQL\17\bin'
```

用 `SYSTEM` 安装每日备份和每周恢复演练任务：

```powershell
.\scripts\install-backup-task.ps1 `
  -DatabaseUrl 'postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable' `
  -AdminDatabaseUrl 'postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable' `
  -RestoreRole relayctl `
  -Destination 'D:\RelayCtlBackups' `
  -PostgresBin 'C:\Program Files\PostgreSQL\17\bin' `
  -DailyAt '02:00' `
  -RestoreDrillDay Sunday `
  -RestoreDrillAt '04:00'
```

安装器把脚本和受保护配置复制到 `%ProgramData%\RelayCtl\backup`。
`DatabaseUrl` 是普通应用或最小权限备份连接；`AdminDatabaseUrl` 是维护连接，
需要 `CREATEDB`、切换到 `RestoreRole` 的权限和临时演练数据库的所有权，但
不需要 Superuser。恢复时以 `RestoreRole` 创建数据库和对象，再用替换了目标
库名的应用连接完成验证。任务配置中的 URI 只允许 `SYSTEM` 和本机
Administrators 读取。

任务目标应使用本机存储，完整归档再单独复制到不可变或离机存储。检查计划任务
退出码、`backup-history.jsonl` 和 `restore-drills` 下的 JSON 报告。超过
36 小时没有成功备份或超过八天没有成功恢复演练时应告警。

## 恢复与演练

恢复脚本不会覆盖已有数据库。目标名必须是新的 `relayctl_restore_*`；脚本会
检查目标不存在、Manifest、文件大小、SHA-256、Archive 可读性和迁移历史。

```powershell
$target = 'relayctl_restore_manual_20260716'
.\scripts\restore-postgres.ps1 `
  -BackupPath 'D:\RelayCtlBackups\relayctl-20260716T020000000Z.dump' `
  -AdminDatabaseUrl 'postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable' `
  -ApplicationDatabaseUrl 'postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable' `
  -RestoreRole relayctl `
  -TargetDatabase $target `
  -ConfirmationText "RESTORE:$target" `
  -PostgresBin 'C:\Program Files\PostgreSQL\17\bin'
```

一次性演练使用 `test-restore.ps1`。它自动生成隔离数据库名、验证公共表和迁移、
记录报告，并且只删除本次生成的精确数据库：

```powershell
.\scripts\test-restore.ps1 `
  -BackupPath 'D:\RelayCtlBackups\relayctl-20260716T020000000Z.dump' `
  -AdminDatabaseUrl 'postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable' `
  -ApplicationDatabaseUrl 'postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable' `
  -RestoreRole relayctl `
  -PostgresBin 'C:\Program Files\PostgreSQL\17\bin'
```

恢复演练同样写入 `maintenance_runs`，类型为 `restore_drill`。成功行引用来源
Archive 和报告摘要；失败行只保存固定 `restore_drill_failed` 错误码与安全的
清理状态。详细本地报告与数据库历史分开保留。

生产恢复是 DBA 控制的切换，不是原地覆盖：

1. 停止所有使用故障数据库的 RelayCtl API、Scheduler 和 Worker。
2. 保留故障数据库和 PostgreSQL 日志。
3. 使用已验证脚本恢复到新的 `relayctl_restore_*` 数据库。
4. 使用原 `APIM_MASTER_KEY` 启动一个隔离 API，并禁用所有 Worker。
5. 验证 `readyz`、登录、凭据解密、近期资源、告警和治理历史。
6. 重命名数据库或修改生产连接 URI 前取得明确审批。
7. 只启动一套 Worker，再监控采集失败和队列深度。

## 使用 WinSW 的 Windows Service

`relayctl.exe` 是控制台程序，不能直接注册到 Service Control Manager。支持的
部署使用 [WinSW](https://github.com/winsw/winsw) 包装。应通过自己的制品流程
获取固定版本 WinSW x64 和 SHA-256；安装器拒绝未经校验的 Wrapper。

使用已校验的 `relayctl_1.0.0_windows_amd64.zip`，或从已审查 Tag 构建等价
二进制：

```powershell
$version = '1.0.0'
$revision = (git rev-parse HEAD).Trim()
$buildTime = [DateTime]::UtcNow.ToString('o')
go build -trimpath -ldflags "-s -w -X main.version=$version -X main.revision=$revision -X main.buildTime=$buildTime" -o .\dist\relayctl.exe .\cmd\server

$winswHash = '<sha256-published-by-your-approved-artifact-source>'
$bootstrapPassword = Read-Host 'One-time bootstrap administrator password' -AsSecureString
$masterKey = Read-Host 'Stable Base64 RelayCtl master key' -AsSecureString

.\deploy\windows\install-service.ps1 `
  -ServerBinary .\dist\relayctl.exe `
  -WinSWBinary .\dist\WinSW-x64.exe `
  -WinSWBinarySha256 $winswHash `
  -DatabaseUrl 'postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable' `
  -BootstrapAdminUsername admin `
  -BootstrapAdminPassword $bootstrapPassword `
  -MasterKey $masterKey `
  -AllowedOrigins 'https://relayctl.example.com' `
  -TrustedProxyCidrs '127.0.0.1/32,::1/128' `
  -ReleaseRepository 'Sen62455/relayctl' `
  -AllowRemote `
  -SessionSecure
```

若由 Windows Service 管理自动备份和恢复演练，还需传入
`-EnableInProcessBackup`、`-PgDumpPath`、具有 `CREATEDB` 的非 Superuser
维护连接 `-BackupDatabaseUrl`、普通应用验证连接
`-BackupVerifyDatabaseUrl` 和 `-BackupRestoreRole relayctl`。不能与同库的
计划任务备份同时启用。

服务以 `NT AUTHORITY\LocalService` 运行。生成的 XML 含数据库和 Bootstrap
密钥，只允许 `SYSTEM`、Administrators 和只读 `LocalService` 访问，不能提交
或复制到诊断包。二进制位于 `%ProgramFiles%\RelayCtl`；滚动日志和进程内备份
位于 `%ProgramData%\RelayCtl`。

WinSW 允许 120 秒停止服务。RelayCtl 会先停止 HTTP，再依次等待 Worker 和
Telemetry Flush，全部启用时可能需要 90 秒。Wrapper 超时应至少 120 秒，避免
升级或停止时强杀备份和 Telemetry；生产 Compose 也使用两分钟 Grace Period。

服务默认绑定回环。TLS 反代需要携带公开 Host 和精确 Origin 时，必须同时使用
`-AllowRemote -SessionSecure`；安装器拒绝非安全 Cookie 的远程模式。静态
`web/dist` 可由 IIS、nginx 或其他服务器提供，并把 `/api/*` 转发到
`http://127.0.0.1:8080`。Proxy 必须保留公开 Host/Origin，并从真实 TCP Peer
设置 `X-Forwarded-For`。若 API 面前的 Proxy 不在本机，将默认 Loopback
`TrustedProxyCidrs` 改为最小精确 CIDR。未验证 TLS、会话、防火墙和隔离管理网
前，不要把 API 监听改为非回环。

指标访问独立于 `-AllowRemote`，仍默认只允许回环。只有 Prometheus 来自受控
非回环管理 Peer 时才传 `-MetricsAllowRemote`，并配套防火墙与专用管理监听。
指标授权使用直连 TCP Peer，故意忽略 Forwarded Header。

首登并创建长期管理员后清除 Bootstrap：

```powershell
.\deploy\windows\clear-bootstrap.ps1
```

卸载会保留日志和备份：

```powershell
.\deploy\windows\uninstall-service.ps1
```

## Prometheus 与 OpenTelemetry

`APIM_METRICS_ENABLED=true` 时，Prometheus 指标位于 `/metrics`。默认只允许
直连回环 Peer；`APIM_METRICS_ALLOW_REMOTE=true` 是面向受保护抓取网络的独立
显式开关。健康与就绪端点分别为 `/api/v1/system/healthz` 和
`/api/v1/system/readyz`；编排使用 readiness，进程存活使用 health。

Compose 抓取示例：

```yaml
scrape_configs:
  - job_name: relayctl
    static_configs:
      - targets: ['api:8080']
```

生产 Compose 因 Prometheus 位于私有 Backend 网络而设置远程指标开关，同时
API Host 端口仍只发布到回环。在其他拓扑中，除非监听和防火墙只允许专用管理
网，否则保持 false；指标 Label 可能泄露业务实例名。

OTLP Trace 配置：

```dotenv
APIM_METRICS_ENABLED=true
APIM_METRICS_ALLOW_REMOTE=false
APIM_OTEL_EXPORTER_OTLP_ENDPOINT=https://otel-collector.example.com:4318/v1/traces
APIM_OTEL_EXPORTER_OTLP_HEADERS={"Authorization":"Bearer replace-with-collector-token"}
APIM_OTEL_EXPORTER_OTLP_INSECURE=false
APIM_OTEL_TRACE_SAMPLE_RATIO=0.1
APIM_SERVICE_NAME=relayctl
```

`APIM_OTEL_EXPORTER_OTLP_HEADERS` 是最多 32 个 Header 的 JSON Object，不是
逗号分隔的 `key=value`。Collector 凭据放入受保护环境文件，或使用 Windows
安装器的 `OtlpHeaders` SecureString。名称和值都不能包含换行。
`APIM_OTEL_TRACE_SAMPLE_RATIO=0` 会关闭所有 Span 采样，包括已采样的远程父
Span，但不会关闭 Prometheus 和 HTTP。

可通过部署资源导入 Grafana Dashboard。Dashboard 是运维视图，不是备份或
审计记录。生产 Compose 使用显式 Profile 启动预配置 Prometheus 与 Grafana：

```powershell
New-Item -ItemType Directory .\deploy\secrets -Force | Out-Null
icacls.exe .\deploy\secrets /inheritance:r /grant:r "$env:USERNAME`:(OI)(CI)(F)" "SYSTEM:(OI)(CI)(F)" "Administrators:(OI)(CI)(F)"
[IO.File]::WriteAllText( `
  (Join-Path (Resolve-Path .\deploy\secrets).Path 'grafana_admin_password'), `
  '<long-random-password>', `
  (New-Object Text.UTF8Encoding($false)) `
)
icacls.exe .\deploy\secrets\grafana_admin_password /inheritance:r /grant:r "$env:USERNAME`:(F)" "SYSTEM:(F)" "Administrators:(F)"

docker compose --profile observability --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml up -d
```

Grafana 默认监听 `127.0.0.1:3000`，Prometheus 监听 `127.0.0.1:9090`。
Prometheus 抓取 `api:8080`，Datasource UID 为 `relayctl-prometheus`。远程
Grafana 也应放在同一个受保护管理代理之后。

## 升级检查与受控发布

无人值守生产升级不得使用未固定的 `latest` 镜像或没有签名/Hash 的 Windows
二进制。先阅读迁移说明、完成可验证备份和恢复演练，并记录当前镜像摘要或
二进制 SHA-256。

内置 Upgrade Worker 只读取 GitHub Release 元数据，绝不下载或安装版本。
构建必须注入语义化 `VERSION`，且 `APIM_RELEASE_REPOSITORY` 应为
`Sen62455/relayctl`；开发构建会显示 `development`，不轮询版本。

受控 Registry 部署应在 `deploy/.env.production` 中把 `RELAYCTL_API_IMAGE`、
`RELAYCTL_WEB_IMAGE`、`RELAYCTL_POSTGRES_IMAGE`、
`RELAYCTL_PROMETHEUS_IMAGE` 和 `RELAYCTL_GRAFANA_IMAGE` 固定到已批准的
不可变摘要。带摘要时不要执行 `docker compose build`。

从已审查源码构建：

```powershell
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml build --pull api web
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml up -d --no-deps api web
```

使用固定摘要的 Registry 镜像：

```powershell
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml pull api web postgres
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml images
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml up -d --no-deps api web
```

重新启用为升级而关闭的 Worker 前，验证 readiness、登录、指标、迁移和一次
只读采集。只有数据库迁移版本未前进时才能直接回滚镜像；否则先把匹配的升级前
备份恢复到隔离数据库。

Windows 元数据检查：

```powershell
.\deploy\windows\check-upgrade.ps1 `
  -CurrentVersion '1.0.0' `
  -ReleasesApiUrl 'https://api.github.com/repos/Sen62455/relayctl/releases/latest'
```

使用发布方 SHA-256 应用已审查的二进制：

```powershell
.\deploy\windows\upgrade-service.ps1 `
  -CandidateBinary .\dist\relayctl-new.exe `
  -CandidateSha256 '<publisher-sha256>' `
  -PostgresBin 'C:\Program Files\PostgreSQL\17\bin'
```

脚本保留 `relayctl.previous.exe` 并检查 readiness。若迁移版本未变化，会自动
恢复旧二进制；若 Schema 已前进，则故意让服务保持停止，必须先恢复对应的升级
前数据库才能回滚二进制。

维护者发布新版本请遵循[版本发布指南](releasing.zh-CN.md)，其中定义了语义化
版本、`VERSION`、变更日志、双语 Release Notes、SDK Module Tag 和 Tag 驱动
的 GitHub Actions。不能重打或替换已有版本；产物需要修正时发布新的 Patch。

## 验收清单

- `readyz` 返回 HTTP 200，数据库已应用完整迁移集合。
- 登录、退出、会话过期以及每个生产角色至少一个用户已经验证。
- 当前环境或 WinSW XML 中不存在 Bootstrap 密码。
- API 和 PostgreSQL 端口只能从回环或管理网访问。
- Prometheus 抓取成功，并监控 OTLP Export 失败。
- 最新备份有有效 Manifest 和离机副本。
- 最近一次恢复演练的 `succeeded` 与 `isolatedDatabaseRemoved` 均为 true。
- 授权运维人员能够恢复 `APIM_MASTER_KEY` 离线副本。
- 当前只运行一套 Scheduler/Worker。
- 已记录当前镜像摘要或二进制 Hash 及回滚决策。
