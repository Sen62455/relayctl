# 维护者版本发布指南

[简体中文](releasing.zh-CN.md) | [English](releasing.md)

本文说明如何首次发布仓库，以及在 `v1.0.0` 之后持续发布 RelayCtl。部署人员
请使用[生产部署指南](deployment.zh-CN.md)。

## 版本约定

RelayCtl 遵循语义化版本：

- `PATCH`（`1.0.0` 到 `1.0.1`）：向后兼容的缺陷和安全修复。
- `MINOR`（`1.0.0` 到 `1.1.0`）：向后兼容的新功能和新增 API。
- `MAJOR`（`1.x` 到 `2.0.0`）：API、SDK、Webhook、配置、部署方式或数据契约
  存在破坏性变化。
- `1.1.0-rc.1` 这类预发布版本不代表建议用于生产，GitHub 会将它标记为
  Prerelease。

从 `1.0.0` 开始，已发布的数据库迁移文件和 Git Tag 均不可修改。任何修正都
必须发布一个新版本。

自动发布流程要求以下内容完全一致：

- 根目录 `VERSION`，只写版本号，不带 `v`；
- `CHANGELOG.md` 中名为 `## [x.y.z]` 的条目；
- `docs/release-notes/vx.y.z.md` 中英文发布说明；
- 推送到 GitHub 的 `vx.y.z` Tag。

## 首次发布仓库

安装 Git 和 GitHub CLI，使用 `gh auth login` 登录。发布前确认提交集合不含
`.env`、`.relayctl`、`.playwright-cli`、日志、备份、浏览器状态、生成产物和
任何上游管理凭据。

```powershell
git branch -M main
git status --ignored --short
git add --all
git diff --cached --name-only
git diff --cached --stat
git commit -m "Release RelayCtl v1.0.0"

gh repo create Sen62455/relayctl `
  --public `
  --source . `
  --remote origin `
  --description "Unified control plane for NewAPI, CLIProxyAPI, CPA Manager Plus, and Sub2API"

git push -u origin main
```

Go SDK 是独立 Module，因此要先创建带目录前缀的 SDK Tag，再创建产品 Tag。
这个前缀是 Go Module 正确识别版本所必需的。

```powershell
git tag -a sdk/go/relayctl/v1.0.0 -m "RelayCtl Go SDK v1.0.0"
git push origin sdk/go/relayctl/v1.0.0

git tag -a v1.0.0 -m "RelayCtl v1.0.0"
git push origin v1.0.0
```

推送产品 Tag 后，`.github/workflows/release.yml` 会自动运行。不要再手工创建
同名 GitHub Release，否则会冲突。

## 准备后续版本

从最新 `main` 创建短期发布分支：

```powershell
git switch main
git pull --ff-only
git switch -c codex/release-v1.1.0
```

随后依次完成：

1. 把 `VERSION` 改为不带 `v` 的新版本号。
2. 将 `CHANGELOG.md` 中面向用户的 `Unreleased` 内容移入带日期的新版本条目，
   并保留一个空的 `Unreleased` 区域。
3. 新增中英文 `docs/release-notes/vx.y.z.md`，明确迁移、兼容性、已知限制、
   备份要求和回滚边界。
4. 功能或配置有变化时，同步更新文档和 `.env.example`。
5. 独立 Go SDK 有变化时，更新兼容性说明，并准备对应的
   `sdk/go/relayctl/vx.y.z` Tag。
6. 执行下方完整验证，创建 Pull Request，只有 CI 全部通过后才合并。

## 打 Tag 前验证

PostgreSQL 集成测试必须使用可丢弃的测试数据库：

```powershell
go test ./...
go vet ./...

$env:APIM_TEST_DATABASE_URL = 'postgres://relayctl@127.0.0.1:5432/relayctl_test?sslmode=disable'
go test ./internal/database -run TestMigratorIntegration -count=1
go test -p 1 ./... -count=1

Push-Location .\sdk\go\relayctl
go test ./...
go vet ./...
Pop-Location

Push-Location .\examples\webhook-connector
go test ./...
go vet ./...
Pop-Location

Push-Location .\web
npm ci
npm run typecheck
npm run lint
npm run build
npm run test:e2e
Pop-Location
```

此外还要验证生产 Compose，并重复首次发布章节中的敏感信息和暂存文件审计。
严禁让集成测试连接生产数据库。

## 打 Tag 并发布

发布 Pull Request 合并后，在 `main` 的同一个已测试提交上打 Tag：

```powershell
$version = (Get-Content .\VERSION -Raw).Trim()
git switch main
git pull --ff-only
git status --short

# 仅当这个版本修改了独立 SDK 时执行：
git tag -a "sdk/go/relayctl/v$version" -m "RelayCtl Go SDK v$version"
git push origin "sdk/go/relayctl/v$version"

git tag -a "v$version" -m "RelayCtl v$version"
git push origin "v$version"
```

查看 CI 和 Release 两个工作流：

```powershell
gh run list --repo Sen62455/relayctl --limit 10
gh run watch --repo Sen62455/relayctl <run-id>
gh release view "v$version" --repo Sen62455/relayctl
```

只有满足以下条件才算发布完成：所有 Job 通过；Release 中包含
`SHA256SUMS` 和全部预期压缩包；两个 GHCR 镜像都有 amd64/arm64 Manifest；
容器包已公开；重新下载的文件可以通过校验。

若工作流失败，应先用新提交修复。只有在尚无任何用户获取、且发布内容仍未
公开时，维护者才可以删除失败的未发布 Tag，审查后重试。一旦 Tag、镜像、
Module 或 Release 已公开，绝不能移动或覆盖，应递增版本号。

## 部署与公告

生产升级前完成一次可验证备份和隔离恢复演练。容器应固定镜像摘要，Windows
二进制应使用 `SHA256SUMS` 验证。只启动一套 Worker，检查 readiness、登录、
指标、迁移和一次只读采集，再发布包含版本说明和部署指南链接的公告。

只有数据库迁移版本没有前进时才可直接回滚二进制。若迁移已前进，必须先将
匹配的升级前备份恢复到隔离数据库，再进行经审批的切换。
