# OpenList 部署到 EdgeOne Makers 中国站

这个分支把官方 OpenList Go 后端改造成 EdgeOne Makers 云函数，并把用户、
存储配置、设置、元数据和任务等状态持久化到项目的 EdgeOne Blob。网盘文件
本身仍保存在各个存储提供商中，云函数的 `/tmp/openlist` 仅作临时目录。

这是实验性移植，不是 OpenList Team 官方支持的部署目标。当前构建只注册了
`189CloudPC`、`AList V3`、`Alias`、`Onedrive` 和 `OnedriveAPP` 驱动以及压缩包
支持；需要其他驱动时，要在 `cloud-functions/index.go` 中加入相应驱动导入后
重新构建。离线下载服务没有包含，因为 EdgeOne 无法长期运行 aria2、qBittorrent、
Transmission 或迅雷服务。

## 架构与限制

- Node 云函数 `/__openlist_blob/*` 使用官方 `@edgeone/pages-blob` SDK，只允许
  访问 `database/` 前缀，并由每次首次构建生成的随机密钥保护。
- Go 云函数通过同一项目的稳定生产域名访问 Blob 网关；部署包不包含 EdgeOne
  账号 API Token。
- 数据库存放在 Blob 的 `database/openlist.gob`，写入通过分布式候选锁串行化。
- 数据库状态上限为 5 MiB，适合个人或轻量多用户使用，不适合高并发写入。
- WebDAV 大文件上传、长时间代理传输和离线下载不适合云函数。应优先使用
  OpenList 的直链下载和存储提供商直传。

## 1. 准备环境

需要 Go 1.25+、Node.js 20+、PowerShell 7、Git，以及已经开通的 EdgeOne
Makers 中国站账号。在控制台创建一个“直接上传”项目，记录项目名称、项目 ID
和系统分配的生产域名。

在仓库根目录安装本地 CLI，然后登录时选择 `China`：

```powershell
npm install --prefix .edgeone-cli edgeone@1.6.28
$env:EDGEONE_CLI_ROOT = (Resolve-Path .edgeone-cli).Path
$edgeone = Join-Path $env:EDGEONE_CLI_ROOT "node_modules/.bin/edgeone.cmd"
& $edgeone login
& $edgeone whoami

$env:EDGEONE_PROJECT_NAME = "my-openlist-edgeone"
$env:EDGEONE_PROJECT_ID = "makers-your-project-id"
```

项目 ID 不是密码，但不要把自己的项目值写死到代码中。账号 API Token、Blob
Token、后文生成的网关密钥都不得提交到 Git。

## 2. 首次部署 Blob 网关

生成网关源码和随机密钥。密钥只写入已忽略的 `dist/`：

```powershell
node scripts/prepare-edgeone-gateway.mjs
& $edgeone makers deploy dist/edgeone-gateway-source `
  -n $env:EDGEONE_PROJECT_NAME -e production
```

首次生产部署完成后，从控制台复制项目的稳定域名，例如
`https://your-project.edgeone.cool`。然后在生成目录启动一次开发服务，让 CLI
生成 Node 云函数 bundle；看到
`.edgeone/cloud-functions/api-node/index.mjs` 后即可按 `Ctrl+C` 停止：

```powershell
Push-Location dist/edgeone-gateway-source
& $edgeone makers dev
Pop-Location
```

首次网关部署是引导步骤。已有生产应用的项目不要在无维护窗口时执行这一操作。

## 3. 构建 OpenList 部署包

```powershell
$env:EDGEONE_GATEWAY_URL = "https://your-project.edgeone.cool"
.\scripts\build-edgeone.ps1
node scripts/package-edgeone.mjs dist/edgeone dist/openlist-edgeone.zip
```

`EDGEONE_GATEWAY_URL` 必须是刚才同一个项目的稳定生产域名。构建脚本会把域名和
随机网关密钥嵌入 Go 二进制，但不会嵌入 EdgeOne 账号令牌。

## 4. 先预览、再发布生产

```powershell
& $edgeone makers deploy dist/openlist-edgeone.zip `
  -n $env:EDGEONE_PROJECT_NAME -e preview
```

在预览环境验证首页、登录、存储列表和常用读操作。确认无误后部署同一 ZIP：

```powershell
& $edgeone makers deploy dist/openlist-edgeone.zip `
  -n $env:EDGEONE_PROJECT_NAME -e production
```

后续升级不需要再次单独部署网关，只需保留 `dist/edgeone-gateway-secret`，重新
构建并部署完整 ZIP。若丢失这个密钥，需要重新执行网关引导流程。

## 5. 迁移已有 SQLite 数据库（可选）

先在本机保存现有 OpenList/AList SQLite 数据库快照。不要把数据库文件放进
仓库。设置 EdgeOne Makers 控制台生成的本地维护 Token：

```powershell
$env:EDGEONE_BLOB_TOKEN = "your-api-token"
$env:EDGEONE_PROJECT_ID = "makers-your-project-id"
$env:EDGEONE_BLOB_STORE = "openlist"

go run ./cmd/edgeone-migrate `
  -sqlite X:\path\to\data.db `
  -dry-run

go run ./cmd/edgeone-migrate `
  -sqlite X:\path\to\data.db
```

迁移器会保留用户密码哈希、存储凭据、设置、元数据、任务、SSH 密钥和分享。
默认不迁移可能很大的搜索索引；需要时添加 `-include-search`。目标 Blob 已有数据
时迁移器默认拒绝覆盖，只有明确确认后才能加 `-overwrite`。

重置管理员用户名并生成随机密码：

```powershell
go run ./cmd/edgeone-admin-reset -username your-admin-name
```

命令只在终端打印一次随机密码，请立即保存并在首次登录后更换。

## 6. Clash TUN 下直连 Wi-Fi 上传（可选）

如果 EdgeOne ZIP 上传被 Clash TUN/Fake-IP 绕路，可以只让这一次上传绑定真实
网卡，不关闭 Clash、不修改路由表，也不经过 VPS：

```powershell
.\scripts\upload-edgeone-direct.ps1 `
  -ZipPath dist/openlist-edgeone.zip
```

脚本输出 `targetPath` 后，可用部署 API 辅助脚本创建预览部署：

```powershell
node scripts/edgeone-deploy-api.mjs create "输出的-targetPath"
```

确认预览无误后才使用 `create-production`。普通网络环境直接使用官方
`edgeone makers deploy` 即可。

## 7. 持久化说明

函数销毁、冷启动或重新部署不会删除 Blob 中的 `database/openlist.gob`。
但是 Blob 配额、5 MiB 状态上限和整库快照写入方式仍然存在风险，建议定期备份
数据库快照。实际网盘文件不在 Blob 中，它们继续由各驱动对应的网盘或对象存储
负责持久化。

EdgeOne CLI 的最新用法以官方文档为准：
[EdgeOne CLI](https://edgeone.cloud.tencent.com/pages/document/162936923278893056)。
