# Vela 开发与构建

[返回首页](../README.md) · [业务需求与验收](README.md) · [架构概览](architecture-overview.md)

## 本地开发

使用 Go 1.27.3+、Node.js 22.12+。技术栈为 MyGo 0.8.3、Svelte 5、TypeScript、Vite 8、Tailwind CSS 4、shadcn-svelte 和 SQLite（modernc.org/sqlite）。

```bash
npm install
npm run dev
```

`npm run dev:web` 仅预览界面，不含桌面服务。使用 `VELA_DATA_DIR=/tmp/vela-dev npm run dev` 可隔离开发数据；隔离目录使用独立凭据，不读取日常钥匙串。版本修改后运行 `npm run version:sync`，更新依赖后运行 `npm run licenses:generate`。检查入口为 `go test ./...`、`npm run check`、`npm run test:release`；`npm run build` 构建 App 和支持双击自安装的 DMG 到 `build/`；`npm run test:installer` 隔离验证复制校验、退出、超时与替换。本地候选发布命令为 `npm run release:prepare -- --notes docs/releases/0.1.0-beta.1.md`；未提交改动用于本地验收时可显式加 `--allow-dirty`，源码状态会记入包内元数据。构建成功不能替代安装包验收；首版交付状态见[公开测试版交付记录](public-beta-delivery.md)。

## 双平台构建

同一份源码可运行 `npm run build:mac` 生成 Apple Silicon DMG，或运行 `npm run build:win` 生成 Windows x64 安装器。在 macOS 上安装 NSIS（`brew install makensis`）后，可运行 `npm run build:all`，产物分别位于 `build/darwin-arm64` 和 `build/windows-amd64`。Windows 使用 WebView2，安装器会在运行时缺失时联网安装微软官方 Evergreen Runtime，无法下载或安装时中止并提示官方安装地址；桌面交互需在 Windows 环境验证。GitHub Actions 在各自的系统执行 Go 测试并上传安装器供验收。

发布候选使用 `npm run release:prepare -- --platform <目标> --notes <发布说明>`。两个平台从同一源码提交和版本准备候选，各自校验更新签名并输出校验和。Windows 可通过 `VELA_WINDOWS_SIGN_COMMAND` 配置 Authenticode 签名，命令中的 `%1` 由 MyGo 替换为待签名文件。更新签名使用项目已有的 `VELA_UPDATE_PRIVATE_KEY_FILE` 配置。

## 更新签名与发布

应用更新发布复用 MyGo：`mygo.config.ts` 固定 GitHub 仓库及 `config/update-public-key.txt` 公钥。私钥默认读取本机用户配置目录下 `Vela/update-signing/mygo-update.key`（macOS 为 `~/Library/Application Support/Vela/update-signing/mygo-update.key`），权限0600，不进入源码；CI 可通过 `MYGO_UPDATER_PRIVATE_KEY` 或 `VELA_UPDATE_PRIVATE_KEY_FILE` 注入。请妥善保管并备份私钥，已安装应用只接受相应公钥验证通过的更新，丢失私钥会影响后续更新。

构建会额外输出 `update-darwin-arm64.json` 和带签名的 `.tar.gz` 更新包；`CHANGELOG.md` 须包含根版本对应章节。候选发布入口验证大小和签名，将更新文件纳入清单。取得发布授权后，发布到对应 `v版本` 的 GitHub Release：上传 DMG、更新包、更新清单和校验文件，beta版本标为 prerelease，不用 draft 作为更新源。只有上传 DMG 无法供应用内更新；本地构建不自动发布；对外发布需明确授权。
