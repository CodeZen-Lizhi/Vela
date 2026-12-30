# 首个公开测试版交付记录

日期：2026-11-13。版本：`0.1.0-beta.1`。平台：macOS 14+、Apple Silicon（arm64）。

已完成发布准备的代码、文档及本地候选包，完成下述本机验证；尚未提交、push、创建 tag 或对外发布。未覆盖的系统和供应商组合仍待验证，不能宣称稳定版或全部首装场景通过。

## 实施范围

- 数据目录在打开凭据与数据库前取得系统文件锁，覆盖同目录及目录别名；普通重复启动复用 MyGo 聚焦能力。旧版不遵守新锁时仍须先退出，不能同时运行。
- HTTP/SSE 停止接入后先限时自然等待，超时取消连接，再等待已进入业务的 handler 收尾；Responses WebSocket / Realtime 等待取消后的业务收尾。账户刷新、验证及历史清理任务在共享数据库关闭前退出。
- 初始化失败先清理已打开资源，再显示包含原因及相关路径的原生弹窗；`vela.log` / `vela.previous.log` 保留本次、上次启动日志，文件权限 0600。
- 根 `package.json` 是唯一版本来源；生成 Go 版本、同步 workspace/锁文件，MyGo 与 Vite 读取同一版本。MIT 及 67 份第三方许可/声明全文随 App、DMG 和 ZIP 交付。
- `npm run release:prepare` 生成本地候选、源码状态指纹、构建信息、发布说明、manifest 和 SHA256SUMS。当前包记录未提交改动，不冒充已发布 tag 对应的干净提交。
- [README](../README.md) 和[版本说明](releases/0.1.0-beta.1.md) 覆盖安装、首次 Chat、协议路径、升级、应急文件、隐私和已知限制。既有需求增量已同步至桌面重构总方案 R55 / A37。

正文 7 天、明细/诊断 30 天及长期累计继续沿用原要求；配置导入导出、自动更新没有实现，完整备份/恢复和正文采集开关没有重新加入。

## 当前验证

运行环境为本机 macOS 27.2、arm64。测试上游为受控本机独立 HTTP/WS 服务；没有用付费远端服务替代或扩大本次验收。

| 范围 | 实际结果 | 证据与边界 |
| --- | --- | --- |
| Go 门禁 | 全量 651 项通过，`go vet ./...` 通过；后续 WS 收尾修正后网关定向普通/race 各 34 项、既有 WS/Realtime 定向 race 9 项通过 | 全量结果在 WS 最后修正前完成；修正后按影响范围补验，无新增依赖 |
| 前端与发布脚本 | Svelte 0 错误/0 警告；前端 Node 测试 10 项、发布脚本 5 项通过 | 包含真实 workspace dev 指定端口启动、版本注入、源码指纹和校验值；生产构建仍有既有大 chunk 提示 |
| 原生调试版 + IPC | 空库启动，通过真实 IPC 创建模型、供应商、Key 及关联，Chat/SSE 成功、401 拒绝、端口冲突保留原监听 | `.cache/public-beta/native-results.json` / `native-records.png`；初始端口用隔离 SQLite 预置，避免占用日常端口 |
| 同目录并发与 HTTP 退出 | 活跃长流期间第二个新实例不改原记录；SIGTERM 约 2.063 秒后退出，三条记录全部终态 | 同一调试版场景实测，非退出性能承诺；独立进程锁测试另覆盖目录别名、不同目录及进程退出后重新加锁 |
| WS 慢收尾 | Responses / Realtime × Close / Pause 四种组合，取消后收尾阻塞超过 2.2 秒仍等待；放行后真实 SQLite 记录终态且可恢复监听 | 原实现复现提前返回及 database is closed，修正后普通/race 通过；不把连接关闭当作落库完成 |
| 分发下载及包内容 | Ego 浏览器经本机 HTTP 下载 DMG，带 `com.apple.quarantine`，SHA256 与原包一致；只读挂载后复制到专用验收目录 | `.cache/public-beta/downloaded-vela.dmg`；App 内许可及元数据与外侧副本一致，签名完整性校验通过，未替换日常 `/Applications/Vela.app` |
| 候选包实际业务 | 从安装介质复制的生产 App 读取原配置，真实 Chat 返回 BETA_OK；记录落库、重启再调用通过 | `.cache/public-beta/candidate-results.json`；为真实生产二进制和本机上游，不是浏览器预览或 Mock RPC |
| 升级与原文件恢复 | 原 `0.1.0` App 使用隔离样例重启并调用；保全原文件后，候选包保留模型/供应商/Key/四条原记录及凭据文件哈希；恢复原文件副本后调用正常 | `upgrade-baseline.json` / `candidate-results.json`；只证明本次样例和版本组合，不承诺任意历史版本、跨机或整库兼容 |
| 最终原生 UI | 生产 App 显示 0.1.0-beta.1 和首次配置空态；通过实际控件手动创建模型并重读落库；Cmd+Q 正常退出 | `ui-results.json` / `candidate-empty.png` / `candidate-model-created.png` |
| 启动失败与隐私 | 隔离损坏 SQLite 显示原生原因、数据目录和日志路径；点击退出返回 1，损坏文件哈希不变；样例凭据未进入日志、日志权限 0600 | `ui-results.json` / `candidate-startup-error.png`；不宣称安全擦除历史副本 |
| 审查 | 启动/数据独占、HTTP/WS 生命周期和发布脚本已审查；发现的 WS P2 已修复并复核关闭，无遗留代码发现 | 复用本轮实际测试；审查不替代跨机 Gatekeeper 和真实远端兼容结果 |

验收脚本、截图和测试数据位于被忽略的 `.cache/public-beta/`，只留本机，不随 Release 上传。部分脚本用于一次性隔离演练，不能直接用于日常数据。

## 候选产物

发布命令：

```bash
npm run release:prepare -- --notes docs/releases/0.1.0-beta.1.md --allow-dirty
```

产物目录为 `build/release/0.1.0-beta.1/darwin-arm64/`，包含 App、DMG、App ZIP、LICENSE、THIRD_PARTY_NOTICES.txt、RELEASE_NOTES.md、release-metadata.json、release-manifest.json 和 SHA256SUMS。具体摘要在最终包确认后记录于同批 SHA256SUMS；当前没有对外下载资产直链。

实际签名为 ad-hoc，TeamIdentifier 未设置，未公证。`codesign --verify --deep --strict` 通过；`spctl --assess` 拒绝符合未公证状态，不能宣传 Apple 已验证开发者身份。

## 仍未覆盖

- 未曾信任 Vela 的另一台 macOS 14+ 电脑从公网下载、通过 Gatekeeper 提示完成首次打开。当前只有本机带下载隔离标记的介质及生产 App 直接启动证据，不能保证所有首次打开路径免确认。
- 最终生产包从空库经所有 UI 控件完成整套供应商/Key/权限配置；本轮新建模型为生产控件，完整配置用调试版真实 IPC，生产包读取并调用已验证。
- 普通重复启动聚焦的最终原生行为：MyGo 已接入，目录独占已实测；未为此再启动日常默认数据实例。
- 各远端供应商、所有媒体/文件/Realtime 组合、20 并发及 100 万历史规模，以及未定义的启动/内存/延迟性能门槛。

原生验收须由显式设置隔离目录的进程启动，绑定 UI 前核对实际 PID 与环境；UI 工具可能通过 LaunchServices 自动重开应用，不能假设它继承终端环境。涉及旧版升级时须先退出所有共享数据的旧进程。


## DMG 双击自安装（2026-11-14）

用户选择“从 DMG 双击 App 自行安装”，替代本轮先前新增的 PKG 方案。已移除 PKG 构建脚本及发布入口，沿用 MyGo 的 App/DMG 构建。只读 `/Volumes/` 或 Gatekeeper AppTranslocation 中的正式版在初始化用户数据和单实例检查前进入原生“安装并打开”确认；取消不访问业务数据，正常安装版和开发版不拦截。

安装先在目标父目录暂存新版并检查签名及应用身份，再仅向目标旧版可执行路径发送一次 SIGTERM，等待原生正常退出与业务收尾。最多30秒，拒绝退出时不替换、不强杀并显示错误。以同卷换名替换整包，失败时恢复旧包，无法恢复时保留备份位置；权限不足或旧包归其他用户所有时通过系统申请管理员授权。成功后由原桌面用户通过 `open -n` 打开已安装副本，避免激活还在DMG中的进程；显式隔离数据目录透传给新进程，安装不操作业务数据库或凭据。

原生验收使用最终DMG的真实Vela.app作为来源，共享实际安装确认/安装/启动入口，将目标固定在 `.cache/dmg-self-install/Applications/`。原生确认后，旧生产App进程5660正常返回0，新进程5834从安装目标启动；旧包独有文件被移除，新包签名通过，隔离凭据主密钥SHA256不变，SQLite integrity_check为ok，新进程确认使用同一隔离数据目录。未替换日常 `/Applications/Vela.app`。证据为 `.cache/dmg-self-install/checks.json`、`state.json`、`native.log`。CUA读取验收宿主时因其已退出而超时，未取得弹窗截图；安装成功依据独立进程、文件和重读结果，不宣称已取得截图。

Go验收覆盖真实签名App的复制与整包替换、其他目录同名进程保留、损坏安装源在退出旧版前失败、拒绝退出30秒后旧包保留和暂存清理，以及真实只读DMG来源识别；构建、测试与自检最终结果见本节后续记录。管理员授权分支及Gatekeeper首次来源提示未实测，不据此保证所有机器免系统确认。需求正文同步Aether总方案R55与A37。

最终检查：`go test ./cmd/vela ./internal/desktopinstall -count=1 -v`通过（含4项安装器测试，无跳过），`go vet`、Shell/Go静态自检及Diff空白检查通过；`npm run build`完成App签名及DMG生成，Svelte0错误/0警告，保留既有大chunk提示。当前DMG SHA256：`5ca9c2014b3991816390d3b4b3cc173007788d111b09cac34c575d2f5c0b018d`。验收进程已正常退出，日常应用保持运行。应用内下载更新仅答复可行性，未接入或发布更新源。


## 应用内更新接入（2026-11-14）

用户已授权“DMG首次安装＋应用内更新”。常规设置增加检查更新、版本及纯文本发行说明、共享Progress下载进度、下载完成后的二次重启确认。更新状态由宿主Manager持有，不因离开设置取消下载；检查与下载串行，重复点击不并发，失败保留原因和重试入口，只有签名验证完成才可重启。复用MyGo Updater正常退出后的替换和重启，无新增更新服务或静默下载。beta构建检查后续测试版及正式版，正式构建仅正式发布；不可写安装位置及开发版明确提示不可更新。

独立Ed25519签名公钥位于 `config/update-public-key.txt`；正式私钥保存在用户配置目录的 `Vela/update-signing/mygo-update.key`，权限0600，未加入源码、日志或包。MyGo构建额外输出签名tar.gz及平台清单，CHANGELOG提供对应版本说明；release:prepare校验清单存在、实际包大小及Ed25519签名，更新文件纳入候选SHA256SUMS和manifest。此签名用于更新包验证，与Apple Developer ID签名/公证不同。

实际验收：原生隔离App使用当前Manager/MyGo后端、真实本机HTTP更新清单和包，先拒绝错误签名，再下载有效签名包；ready时未提前重启，确认后旧进程返回0，1.1.0新版从原目标路径启动，替换后App签名通过。证据 `.cache/application-update/native/checks.json`、`native-http.log`；测试密钥与正式密钥隔离，原生验收不访问日常应用或用户数据库。前端用实际ApplicationUpdate及共享控件验证检查→下载25%→ready→稍后不重启→确认后仅一次重启，控制台错误0；820px页面clientWidth/scrollWidth均820，截图为 `.cache/application-update/downloading.png`、`ready-820.png`。该界面验收使用合成服务响应，不能当作原生IPC或远端发布通过。

检查：受影响app/updates/cmd三包测试通过，updates race通过；6项发布测试通过，含错误签名和包大小拒绝；go vet、Diff检查及最终npm run build通过，Svelte0错误/0警告，保留既有大chunk提示。最终签名产物另以源码公钥验证通过。

上线边界：只读查询确认 `CodeZen-Lizhi/Vela` 为PRIVATE，匿名GitHub Releases API返回404。已向用户说明需使用公开发布仓库或HTTPS更新地址；当前正式公开更新源尚待决定，不能宣传已上线。没有对外创建/上传Release、push/tag，未替换日常应用；新增能力须先通过DMG安装带内置公钥的版本，之前不含更新器的版本不能凭本次源码自动获得更新入口。权威需求同步总方案R55与A37。


### 正式更新仓库公开（2026-11-14）

用户明确选择将现有 `CodeZen-Lizhi/Vela` 仓库改为公开，已执行可见性修改；无需另建发布仓库，内置更新源保持原地址。修改前镜像读取远端唯一main分支历史，51个可达提交；Gitleaks实际扫描48个非合并提交、约18.23MB。两条命中均为Key生命周期测试的同一固定假密钥，已核对连续数字字母尾部和memoryKeys替代，不是真实凭据；未发现密钥、数据库或.env类文件进入历史。扫描是已执行的凭据检查，不保证穷尽所有敏感信息。

修改后以不带认证的HTTP请求验证：仓库API返回visibility=public、private=false；Releases API返回200，列表为空。证据位于 `.cache/visibility-audit/assessment.json`、`public-repo.json`、`public-releases.json`；原始扫描结果已脱敏。当前仅仓库及已有历史公开，未push本地改动、创建tag或发布Release，在线更新资产仍需后续明确授权发布。总方案R55同步确认使用现有公开仓库。


## 首个测试版发布授权（2026-11-14）

用户明确要求创建Release并上传DMG、签名更新包及更新清单。本次将已验收的请求记录布局、DMG自安装和应用内更新改动纳入可追溯源码提交，从干净源码构建 `v0.1.0-beta.1`，通过草稿Release上传并校验后公开为prerelease。构建在本机macOS执行，不将正式更新私钥传给GitHub；源码、标签、更新清单及下载资产保持同版本。发布后的URL、摘要与匿名下载验证以实际结果补记；本段仅记录授权与发布流程，不提前宣称上传完成。


### v0.1.0-beta.1 已发布（2026-11-14 17:33，Asia/Shanghai）

Release：https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.1 。GitHub状态draft=false、prerelease=true；未将测试版标为正式latest。源码提交 `b4d61b7b38d2a0257cc331d72ec6d61afdfbe30f` 位于 `codex/release-0.1.0-beta.1`，对应不可混淆的发布标签 `v0.1.0-beta.1`。从该标签的干净源码在本机Mac构建，包内source.dirty=false、commit与标签一致。

已上传11项资产：DMG、签名tar.gz更新包、平台更新JSON、SHA256SUMS、App ZIP、许可/第三方声明、完整版本说明、构建及发布元数据、MyGo生成的安装脚本。草稿上传完成后逐项比对GitHub资产大小及SHA256摘要全部一致，再公开为测试版。通过不带认证的HTTPS实际下载DMG、更新包、JSON及SHA256SUMS，校验值一致；下载后的更新包重新使用源码公钥验证Ed25519签名通过。真实生产模式MyGo更新器使用正式GitHub源，以0.1.0-beta.0为当前版本成功识别0.1.0-beta.1（phase=available、error为空），证明beta源发现可用。证据：`.cache/application-update/published/`及`official-check.json`。

发布前全仓Go测试和6项发布测试通过，待发布源码Gitleaks扫描无命中；最终候选包签名与版本、完整资产SHA256验证通过，实际生产App隔离启动后正常退出0、SQLite完整性为ok。沿用此前DMG自安装、界面及真实HTTP签名更新/重启证据；本轮未调用付费供应商、未替换日常应用。Apple Developer ID签名/公证、其他机器首次Gatekeeper行为和既有未覆盖性能指标继续保持明示。

本次使用本机macOS打包和更新签名，GitHub负责分发；未配置GitHub Actions在线打包，正式更新私钥未上传GitHub。已安装不含更新入口的旧包需先用本版DMG安装，安装相同版本不会重复升级，未来更高版本可通过应用内更新获取。


## v0.1.0-beta.17 发布（2026-12-03）

用户授权打包并发布供应用内更新。Release：https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.17 ，draft=false、prerelease=true，macOS arm64；标签源码提交 `459a9845d0b793482a6fa07d012a534b281752b1`，候选从干净源码构建，内含 Fast 请求档位识别补充、诊断大正文档位采集及整行雾气主题调整。根版本与前端、锁文件、生成的 Go buildinfo、App 及更新清单一致。

发布前 `go test ./...` 共874项通过，发布脚本6项通过，版本/许可检查通过。正式候选构建成功，Svelte零错误零警告，保留既有大chunk提示；App代码签名、更新包Ed25519签名、包大小及源码元数据由release:prepare验证通过。11项资产上传后逐项与GitHub资产大小和SHA256比对一致，再公开为测试版。首次上传遇到TLS错误，保持草稿后补传并完成校验，没有公开不完整资产。

公开后不带认证下载更新JSON、tar.gz与SHA256SUMS，均与本地摘要一致；远端更新包重新用源码公钥验签通过。隔离生产模式MyGo更新器以beta.16检查正式GitHub源时返回403；响应头确认当前出口匿名API额度remaining=0，并非清单缺失。移除代理环境变量复查仍为同一限流结果。因此本轮未取得旧版自动发现beta.17的成功证据，不能宣称完整更新流程已实测通过；线上资产已齐备，网络额度恢复后可从设置检查更新。未替换或重启日常应用，未再次执行原生更新替换，也未做Apple公证。

证据位于 `.cache/release-beta17/`，候选位于 `build/release/0.1.0-beta.17/darwin-arm64/`。需求同步：无需更新，本轮沿用既有R55应用内更新发布契约；Fast识别需求已在本轮前同步RR-R02、RR-A01。

## v0.1.0-beta.18 发布（2026-12-06）

按用户“线上打包一版”的要求，沿用本机 macOS arm64 签名构建、GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.18 。发布时间为北京时间 2026-12-06 14:36:11，draft=false、prerelease=true。标签源码为 `768a5192e1883e43b5a4e2eb85d8c9c1f458d9d7`，包含 `dc7e9fe` 的 Fast 显示、priority/fast 计费别名和历史金额恢复修复；从干净源码构建，未使用 allow-dirty。

版本同步及许可检查、6 项发布脚本测试、`go test ./... -count=1` 均通过。正式构建成功，Svelte 0 错误、0 警告；App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。11 项资产先传至草稿，逐项比对 GitHub 返回的大小与 SHA256，通过后公开为测试版。不带认证从公开地址下载更新 JSON、tar.gz 和 SHA256SUMS，与本地摘要完全一致；下载后的更新包重新使用源码公钥验签通过。

候选目录：`build/release/0.1.0-beta.18/darwin-arm64/`；远端校验记录：`.cache/release-beta18/`。未替换或重启日常 Vela，未执行原生自动更新安装；未配置云端构建或 Apple 公证。需求同步：无需更新，本轮沿用既有应用内更新发布契约，Fast 规则已在前一实施轮同步权威 request-records.md 的 RR-R02、RR-A07。

## v0.1.0-beta.19 发布（2026-12-14）

按用户“线上打包一版”的要求，沿用本机 macOS arm64 签名构建与 GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.19 。发布时间为北京时间 2026-12-14 17:33:15，draft=false、prerelease=true。标签源码为 `44776ba8b8cc86be5dd3112af30ab540040d4bb5`，包含 84 个参考模型的指纹库更新、上游评分与题目语言同步，以及倍率模式价格明细修复；从干净源码构建，未使用 allow-dirty。

版本同步、许可检查、6 项发布脚本测试、`go test ./... -count=1` 883 项、Svelte 0 错误/0 警告及安装器测试均通过。正式构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。11 项资产先传至草稿，逐项比对 GitHub 返回的大小与 SHA256，通过后公开为测试版。

公开后不带认证下载更新 JSON、tarball、DMG 和 SHA256SUMS，均与本地摘要一致；下载后的更新包重新使用源码公钥验签通过。候选目录为 `build/release/0.1.0-beta.19/darwin-arm64/`，远端校验记录为 `.cache/release-beta19/release.json`。未替换或重启日常 Vela，未执行原生自动更新安装；未配置云端构建或 Apple 公证。需求同步：无需更新，本轮沿用既有应用内更新发布契约。

## v0.1.0-beta.20 发布（2026-12-14）

按用户“线上打包”的要求，沿用本机 macOS arm64 签名构建与 GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.20 。发布时间为北京时间 2026-12-14 18:24:52，draft=false、prerelease=true。标签源码为 `64681963f8d40d7975a0898254b43c8667d6787f`，包含模型页统一添加入口、在线目录一键添加、手动模型资料建议与价格完整性校验，以及手动模型关联在线目录。从干净标签源码构建，未使用 allow-dirty。

版本同步、许可检查、6 项发布脚本测试、`go test ./... -count=1` 885 项、Svelte 0 错误/0 警告及安装器测试均通过。正式构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。11 项资产先传至草稿，下载后逐项通过同批 SHA256SUMS，随后公开为测试版。

公开后不带认证下载更新 JSON、tarball、DMG 和 SHA256SUMS，均与本地摘要一致；下载后的更新包重新使用源码公钥验签通过。候选目录为 `build/release/0.1.0-beta.20/darwin-arm64/`，公开下载校验记录为 `.cache/release-beta20-public-20261214182503/`。匿名 GitHub API 复查受出口限流返回 403，但 Release 页面资产直链可正常下载并通过完整校验。未替换或重启日常 Vela，未执行原生自动更新安装；未配置云端构建或 Apple 公证。需求同步：模型管理需求已在实施轮更新，本轮沿用既有应用内更新发布契约。

## 更新检查限流修复（2026-12-14）

用户截图反馈设置页检查更新显示 `GET https://api.github.com/repos/CodeZen-Lizhi/Vela/releases?... 403 Forbidden`。只读请求复现并确认当前出口匿名 GitHub REST API 配额为 `0/60`，不是 Release 资产缺失或签名问题。模型指纹、更新包签名、发布源固定为官方仓库和用户手动确认重启规则保持不变，未新增令牌或云端服务。

实现利用 MyGo 0.8.3 的 `SetSource`：匿名读取该仓库固定的公开 `releases.atom` 动态，按语义版本选择符合条件的测试版或正式版，再读取该版本 Release 中原有的签名更新清单，下载与安装仍由 MyGo 使用内置公钥校验。正式构建忽略测试版，测试构建同时接受测试版与正式版；外部域名、其他仓库和非官方资产路径会被拒绝。已发布的 beta.20 仍运行旧更新检查；本次发布的 beta.21 包含此修复，需手动安装 beta.21 DMG 后才能从应用内检查后续更新。

验证：`go test -race ./internal/updates -count=1` 7 项通过，覆盖 API 返回 403 时仍通过 Atom 选择最高版本、正式版过滤测试版、无正式版本不请求测试包及拒绝外部资产地址；`go vet ./internal/updates ./internal/app`、`npm run check`（Svelte 0 错误/0 警告）及 `go test ./... -count=1` 889 项通过。使用当前修复源码构建隔离 App，在真实 MyGo 原生窗口点击“设置 → 常规 → 应用更新 → 检查更新”，实际显示“当前已是最新可用版本。”，未再出现 403。原生联调未替换日常 Vela，未执行更新下载或安装。

## v0.1.0-beta.21 发布（2026-12-14）

按用户继续线上打包的要求，沿用本机 macOS arm64 签名构建与 GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.21 。发布时间为北京时间 2026-12-14 18:34:06，draft=false、prerelease=true。标签源码为 `5deed63cb9118a8b31966c40adff09b16c01aa7d`，包含应用更新检查改用公开 Releases Atom 源、签名校验与频道过滤保持不变的修复；从干净标签源码构建，未使用 allow-dirty。

版本同步、许可检查、6 项发布脚本测试、`go test ./... -count=1` 889 项、Svelte 0 错误/0 警告及安装器测试均通过。正式构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。11 项资产先传至草稿，下载后逐项通过同批 SHA256SUMS，随后公开为测试版。

公开后不带认证下载更新 JSON、tarball、DMG 和 SHA256SUMS，均与本地摘要一致；下载后的更新包重新使用源码公钥验签通过。候选目录为 `build/release/0.1.0-beta.21/darwin-arm64/`，公开下载校验记录为 `.cache/release-beta21-public-20261214183411/`。使用该正式候选启动隔离 App，在真实 MyGo 窗口点击“设置 → 常规 → 应用更新 → 检查更新”，显示“当前已是最新可用版本。”，未出现 403。beta.20 的旧检查逻辑仍可能显示 403，需本版 DMG 手动安装后进入新的更新链路。未替换或重启日常 Vela，未执行原生自动更新安装；未配置云端构建或 Apple 公证。

## v0.1.0-beta.23 发布（2026-12-17）

按用户要求发布供应用内更新，沿用本机签名构建与 GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.23 。发布时间为北京时间 2026-12-17 19:10:15，draft=false、prerelease=true。标签源码为 `10276b04b3fa99e62b61845acc68d352ffb1c580`，包含隐私保护设置在设置页内拆分保护规则、自定义规则和脱敏测试三个页签，脱敏统计独立为侧栏一级菜单，以及「API Key」显示为「API Key / Secret」。从干净标签源码构建，未使用 allow-dirty。

版本同步、许可校验、6 项发布脚本测试、`go test ./... -count=1` 924 项、Svelte 0 错误/0 警告及安装器隔离测试均通过。macOS arm64 与 Windows amd64 正式候选构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。17 项资产上传至草稿后逐项比对 GitHub 返回的状态、大小和 SHA256 摘要，全部一致后公开为测试版。公开后不带认证下载全部 17 项文件并通过 SHA256SUMS 校验，下载后的两个平台更新包重新使用源码公钥验签通过。

候选目录：`build/release/0.1.0-beta.23/darwin-arm64/`、`build/release/0.1.0-beta.23/windows-amd64/`；公开下载校验记录：`.cache/release-beta23-public-20261217191000/`。未替换或重启日常 Vela，未执行原生自动更新安装；未做 Apple 公证，未在 Windows 实机验收。


## v0.1.0-beta.24 发布（2026-12-17）

按用户要求发布供应用内更新，沿用本机签名构建与 GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.24 。发布时间为北京时间 2026-12-17 21:57:17，draft=false、prerelease=true。标签源码为 `839c9082e269d18934868b8c7a85a7672027a14c`，包含 macOS 应用内更新确认重启后未自动打开问题的修复、独立「脱敏记录」页及消息脱敏前后对照；从干净标签源码构建，未使用 allow-dirty。

版本同步、许可校验、6 项发布脚本测试、`go test ./... -count=1`、Svelte 0 错误/0 警告均通过。macOS arm64 与 Windows amd64 正式候选构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。17 项资产上传至草稿后逐项比对 GitHub 返回的状态、大小和 SHA256 摘要，全部一致后公开为测试版。公开后不带认证下载全部 17 项文件并通过 SHA256SUMS 校验，下载后的两个平台更新包重新使用源码公钥验签通过。

候选目录：`build/release/0.1.0-beta.24/darwin-arm64/`、`build/release/0.1.0-beta.24/windows-amd64/`；公开下载校验记录：`.cache/release-beta24-public-20261217215730/`。未替换或重启日常 Vela，未执行原生自动更新安装；macOS 使用临时签名且未做 Apple 公证，Windows 可执行文件和安装器未签名且未在 Windows 实机验收。

## v0.1.0-beta.25 发布（2026-12-17）

按用户要求发布供应用内更新，沿用本机签名构建与 GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.25 。发布时间为北京时间 2026-12-17 23:06:41，draft=false、prerelease=true。标签源码为 `139f0218cf9cec5aebabdfcb642321c0a9e2c794`，包含脱敏记录页重构：列表支持按敏感信息分类和处理结果组合筛选，详情可按识别类型与具体命中项定位消息，返回列表时保留筛选、页码与滚动位置；原值继续默认遮蔽并仅在当前详情中逐项显示。从干净标签源码构建，未使用 allow-dirty。

版本同步、许可校验、6 项发布脚本测试、`go test ./... -count=1` 931 项、Svelte 0 错误/0 警告及安装器隔离测试均通过。macOS arm64 与 Windows amd64 正式候选构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。17 项资产上传至草稿后逐项比对 GitHub 返回的状态、大小和 SHA256 摘要，全部一致后公开为测试版。公开后不带认证下载全部 17 项文件，与本地文件及 SHA256SUMS 一致；下载后的两个平台更新包重新使用源码公钥验签通过。

候选目录：`.cache/release-beta25/source-20261217/build/release/0.1.0-beta.25/darwin-arm64/`、`.cache/release-beta25/source-20261217/build/release/0.1.0-beta.25/windows-amd64/`；公开下载校验记录：`.cache/release-beta25-public-20261217230647/`。未替换或重启日常 Vela，未执行原生自动更新安装；macOS 使用临时签名且未做 Apple 公证，Windows 可执行文件和安装器未签名且未在 Windows 实机验收。

## v0.1.0-beta.26 发布（2026-12-17）

按用户要求继续发布供应用内更新，沿用本机签名构建与 GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.26 。发布时间为北京时间 2026-12-17 23:29:28，draft=false、prerelease=true。标签源码为 `46a7b4a92eccb4bdd9c95fdb770b03d243abd099`，包含请求记录与正文归档的事务合并写入、正文写锁外序列化、相同保护状态去重，以及正文写入失败时回滚孤立活动记录；同时补充网关 1、5、20 并发开销基准测试。从干净标签源码构建，未使用 allow-dirty。

版本同步、许可校验、6 项发布脚本测试、`go test ./... -count=1` 932 项、记录与网关包 race 测试 164 项、Svelte 0 错误/0 警告及安装器隔离测试均通过。macOS arm64 与 Windows amd64 正式候选构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。17 项资产上传至草稿后逐项比对 GitHub 返回的状态、大小和 SHA256 摘要，全部一致后公开为测试版。公开后不带认证下载全部 17 项文件，与本地文件及 SHA256SUMS 一致；下载后的两个平台更新包重新使用源码公钥验签通过。

候选目录：`.cache/release-beta26/source-20261217/build/release/0.1.0-beta.26/darwin-arm64/`、`.cache/release-beta26/source-20261217/build/release/0.1.0-beta.26/windows-amd64/`；公开下载校验记录：`.cache/release-beta26-public-20261217232932/`。未替换或重启日常 Vela，未执行原生自动更新安装；macOS 使用临时签名且未做 Apple 公证，Windows 可执行文件和安装器未签名且未在 Windows 实机验收。

## v0.1.0-beta.27 发布（2026-12-18）

按用户要求继续发布供应用内更新，沿用本机签名构建与 GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.27 。发布时间为北京时间 2026-12-18 12:56:22，draft=false、prerelease=true。标签源码为 `6dfe671e33972925936093e7cff553c0b862d85f`，包含按信息类型配置工具参数还原与旧配置迁移、凭据和环境信息识别优化、脱敏记录对照联动与复制，以及同时预览 AI 内容和本地工具内容的脱敏测试。从干净标签源码构建，未使用 allow-dirty。

版本同步、许可校验、6 项发布脚本测试、`go test ./... -count=1` 941 项、隐私与应用包 race 测试 196 项、Svelte 0 错误/0 警告及安装器隔离测试均通过。macOS arm64 与 Windows amd64 正式候选构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。17 项资产上传至草稿后逐项比对 GitHub 返回的状态、大小和 SHA256 摘要，全部一致后公开为测试版。公开后不带认证下载全部 17 项文件，与本地文件及 SHA256SUMS 一致；下载后的两个平台更新包重新使用源码公钥验签通过。

候选目录：`.cache/release-beta27/source-20261218/build/release/0.1.0-beta.27/darwin-arm64/`、`.cache/release-beta27/source-20261218/build/release/0.1.0-beta.27/windows-amd64/`；公开下载校验记录：`.cache/release-beta27-public-20261218125625/`。未替换或重启日常 Vela，未执行原生自动更新安装；工具参数还原可能让命令或联网工具接触原值，权限边界随版本说明保留。macOS 使用临时签名且未做 Apple 公证，Windows 可执行文件和安装器未签名且未在 Windows 实机验收。

## 应用更新自动发现（2026-12-18）

用户反馈现有实现只能在进入“设置 → 常规 → 应用更新”后手动检查，要求应用自动发现可用版本。现调整为应用启动约 5 秒后检查一次，并每小时在后台复查；后台只更新可用版本状态，不下载、安装或重启。网络失败不把后台状态改成可见错误，已经发现的版本也不会被后续定时检查覆盖。手动检查继续保留；若后台检查正在执行，手动操作等待并复用同一次结果，不并发请求更新源。

应用外壳持续同步宿主更新状态，并在侧栏“设置”入口显示“新版”，下载中和已校验待重启分别显示“下载中”和“待重启”；折叠侧栏保留蓝点，按钮的可访问名称包含版本号。设置页改为说明启动后和运行期间自动检查，下载与重启仍由用户确认。权威需求同步 Aether 总方案 R55。

验证：`go test -race ./internal/updates -count=1` 11 项通过，覆盖后台周期发现、下载或重启边界、失败静默和手动检查复用后台结果；受影响桌面入口与应用测试通过，最终全仓 `go test ./... -count=1` 945 项、`go vet ./...`、6 项发布脚本测试、许可检查与 Svelte 0 错误/0 警告通过。`npm run build:web` 成功，保留既有大 chunk 提示。实际 Vela 页面以隔离更新状态验证 1200 与 820 宽度、设置页文案、展开和折叠侧栏提示；820px 下文档宽度等于视口，无横向溢出。证据位于 `output/playwright/auto-update-sidebar.png`、`auto-update-settings.png`、`auto-update-collapsed.png`、`auto-update-820.png`。本次实现未替换日常应用，随 `0.1.0-beta.28` 发布的结果另记。

## v0.1.0-beta.28 发布（2026-12-18）

按用户要求发布供应用内更新，沿用本机签名构建与 GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.28 。发布时间为北京时间 2026-12-18 18:17:17，draft=false、prerelease=true。标签源码为 `96570672cadc232e673a9a7ea01ebd20818d2d38`，包含应用启动后及每小时自动发现更新、侧栏“设置”入口“新版/下载中/待重启”提示、折叠侧栏蓝点、后台失败静默与手动检查复用；自动检查不下载、安装或重启。从干净标签源码构建，未使用 allow-dirty。

版本同步、许可校验、6 项发布脚本测试、`go test ./... -count=1` 945 项、更新管理器 race 测试 11 项、Svelte 0 错误/0 警告及安装器隔离测试均通过。macOS arm64 与 Windows amd64 正式候选构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。17 项资产上传至草稿后逐项比对 GitHub 返回的状态、大小和 SHA256 摘要，全部一致后公开为测试版。公开后不带认证下载全部 17 项文件，与本地文件及 SHA256SUMS 一致；下载后的两个平台更新包重新使用源码公钥验签通过。

候选目录：`.cache/release-beta28/source-20261218/build/release/0.1.0-beta.28/darwin-arm64/`、`.cache/release-beta28/source-20261218/build/release/0.1.0-beta.28/windows-amd64/`；公开下载校验记录：`.cache/release-beta28-public-20261218181722/`。未替换或重启日常 Vela，未执行原生自动更新安装；macOS 使用临时签名且未做 Apple 公证，Windows 可执行文件和安装器未签名且未在 Windows 实机验收。

## v0.1.0-beta.29 发布（2026-12-19）

按用户要求发布供应用内更新，沿用本机签名构建与 GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.29 。发布时间为北京时间 2026-12-19 21:37:53，draft=false、prerelease=true。标签源码为 `db17bace07dec92bfbca7ebf14378c02673674c7`，包含上传与首次响应超时分离、上传无进展及总期限提示、HTTP 网络阶段耗时与请求体大小记录展示；旧记录和未采集传输不补造阶段数据。从干净标签源码构建，未使用 allow-dirty。

版本同步、许可校验、6 项发布脚本测试、`go test ./... -count=1` 950 项、调度与请求记录及应用包 race 测试 440 项、前端展示测试 4 项、Svelte 0 错误/0 警告及安装器隔离测试均通过。macOS arm64 与 Windows amd64 正式候选构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。17 项资产上传至草稿后逐项比对 GitHub 返回的状态、大小和 SHA256 摘要，全部一致后公开为测试版。公开后不带认证下载全部 17 项文件，与本地文件及 SHA256SUMS 一致；下载后的两个平台更新包重新使用源码公钥验签通过。

候选目录：`.cache/release-beta29/source-20261219/build/release/0.1.0-beta.29/darwin-arm64/`、`.cache/release-beta29/source-20261219/build/release/0.1.0-beta.29/windows-amd64/`；公开下载校验记录：`.cache/release-beta29-public-20261219213758/`。未替换或重启日常 Vela，未执行原生自动更新安装；macOS 使用临时签名且未做 Apple 公证，Windows 可执行文件和安装器未签名且未在 Windows 实机验收。

## v0.1.0-beta.30 发布（2026-12-19）

按用户要求发布供应用内更新，沿用本机签名构建与 GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.30 。发布时间为北京时间 2026-12-19 22:11:54，draft=false、prerelease=true。标签源码为 `f6b492fad3d9bcd9268db20b52f2e44eecedf299`，包含应用更新改为启动后及每 15 分钟检查并展示上次成功检查时间、HTTP/2 连接探活、Responses 流式预读提交边界优化、上传重发进度监测与网络故障归因细化。从干净标签源码构建，未使用 allow-dirty。

版本同步、许可校验、6 项发布脚本测试、`go test ./... -count=1` 955 项、调度与应用更新相关 race 测试 324 项、Svelte 0 错误/0 警告及安装器隔离测试均通过。macOS arm64 与 Windows amd64 正式候选构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。17 项资产上传至草稿后逐项比对 GitHub 返回的状态、大小和 SHA256 摘要，全部一致后公开为测试版。公开后不带认证下载全部 17 项文件，与本地文件及 SHA256SUMS 一致；下载后的两个平台更新包重新使用源码公钥验签通过。

候选目录：`.cache/release-beta30/source-20261219/build/release/0.1.0-beta.30/darwin-arm64/`、`.cache/release-beta30/source-20261219/build/release/0.1.0-beta.30/windows-amd64/`；公开下载校验记录：`.cache/release-beta30-public-20261219221200/`。未替换或重启日常 Vela，未执行原生自动更新安装；macOS 使用临时签名且未做 Apple 公证，Windows 可执行文件和安装器未签名且未在 Windows 实机验收。

## v0.1.0-beta.31 发布（2026-12-19）

按用户要求继续发布供应用内更新，沿用本机签名构建与 GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.31 。发布时间为北京时间 2026-12-19 22:47:20，draft=false、prerelease=true。标签源码为 `af886a7ae77b94985f6559f6bdf2e6a7e3d09af1`，包含明确额度错误直接切换可用 Key、按有效 `Retry-After` 冷却限流请求、并发或 RPM 满载时仅短暂等待并返回准确的 429 或 503 与建议等待时间，以及供应商页本地仪表快照与事件局部更新、请求记录页轻量分页和活跃请求按身份更新。从干净标签源码构建，未使用 allow-dirty。

版本同步、许可校验、6 项发布脚本测试、`go test ./... -count=1` 978 项、调度/供应商/请求记录/应用包 race 测试 610 项、前端展示测试 5 项、Svelte 0 错误/0 警告及安装器隔离测试均通过。macOS arm64 与 Windows amd64 正式候选构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。17 项资产上传至草稿后逐项比对 GitHub 返回的状态、大小和 SHA256 摘要，全部一致后公开为测试版。公开后不带认证下载全部 17 项文件，与本地文件及 SHA256SUMS 一致；下载后的两个平台更新包重新使用源码公钥验签通过，两个平台发布元数据均为 `0.1.0-beta.31`、同一发布提交且源码状态干净。

候选目录：`.cache/release-beta31/source-20261219/build/release/0.1.0-beta.31/darwin-arm64/`、`.cache/release-beta31/source-20261219/build/release/0.1.0-beta.31/windows-amd64/`；合并资产目录：`.cache/release-beta31-staging-20261219224412/`；公开下载校验记录：`.cache/release-beta31-public-20261219144726Z/`。未替换或重启日常 Vela，未执行原生自动更新安装；macOS 使用临时签名且未做 Apple 公证，Windows 可执行文件和安装器未签名且未在 Windows 实机验收。

## v0.1.0-beta.32 发布（2026-12-23）

按用户要求继续发布供应用内更新，沿用本机签名构建与 GitHub Releases 分发流程，发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.32 。发布时间为北京时间 2026-12-23 22:13:37，draft=false、prerelease=true。标签源码为 `df6e893c956378e8fcc44756f594342e1d7d5045`，包含总览关注事项逐条系统通知与点击回访、模型目录与价格自动更新改为 1～8760 小时可配置并兼容旧分钟设置，以及 README、使用指南和项目需求与验收文档整理。从干净标签源码构建，未使用 allow-dirty。

版本同步、许可校验、6 项发布脚本测试、`go test ./... -count=1` 979 项通过、应用/模型/设置/桌面入口 race 测试 257 项通过、通知逻辑测试 2 项、Svelte 0 错误/0 警告、安装器隔离测试及 `go vet ./...` 均通过。macOS arm64 与 Windows amd64 正式候选构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。17 项资产上传至草稿后逐项比对 GitHub 返回的状态、大小和 SHA256 摘要，全部一致后公开为测试版。公开后不带认证下载全部 17 项文件，与本地文件及 SHA256SUMS 一致；下载后的两个平台更新包重新使用源码公钥验签通过，两个平台发布元数据均为 `0.1.0-beta.32`、同一发布提交且源码状态干净。

候选目录：`.cache/release-beta32/source-20261223220928/build/release/0.1.0-beta.32/darwin-arm64/`、`.cache/release-beta32/source-20261223220928/build/release/0.1.0-beta.32/windows-amd64/`；合并资产目录：`.cache/release-beta32-staging-20261223221044/`；公开下载校验记录：`.cache/release-beta32-public-20261223141341Z/`。未替换或重启日常 Vela，未执行原生自动更新安装；macOS 使用临时签名且未做 Apple 公证，Windows 可执行文件和安装器未签名且未在 Windows 实机验收。

## v0.1.0-beta.33 发布（2026-12-29）

按用户要求发布供应用内更新，沿用本机签名构建与 GitHub Releases 分发流程，Release：https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.33 。公开时间约为北京时间 2026-12-29 13:26:37，draft=false、prerelease=true。标签源码为 `b456a926cb8bff62e2e2eef62c450608365d9a6e`，包含供应商账户与 Key 来源同步重构、模型映射下拉候选修复，以及本轮网关稳定性修复（代理链路 TLS 异常不再误扣 Key 健康分、200 前奏断流不再清空或重复累加成功结算、Anthropic 空块后过载可转移、Gemini 无 finishReason 断流判失败、隐私流式半截代号跨冲刷保留及本地记录写库有限超时保护）。从干净标签源码克隆构建，未使用 allow-dirty（源码元数据 `dirty=false`）。

版本同步、许可校验、6 项发布脚本测试、安装器隔离测试均通过。macOS arm64 与 Windows amd64 正式候选构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 release:prepare 校验。17 项资产上传至草稿后逐项比对 GitHub 返回的状态、大小和 SHA256 摘要，全部一致后公开为测试版。公开后不带认证下载全部 17 项文件，与本地文件及 SHA256SUMS 一致；下载后的两个平台更新包重新使用源码公钥验签通过，两个平台发布元数据均为 `0.1.0-beta.33`、同一发布提交且源码状态干净。

候选目录：`.cache/release-beta33/source-20261229132317/build/release/0.1.0-beta.33/darwin-arm64/`、`.cache/release-beta33/source-20261229132317/build/release/0.1.0-beta.33/windows-amd64/`；合并资产目录：`.cache/release-beta33-staging-20261229132456/`；公开下载校验记录：`.cache/release-beta33-public-20261229052559Z/`。未替换或重启日常 Vela，未执行原生自动更新安装；macOS 使用临时签名且未做 Apple 公证，Windows 可执行文件和安装器未签名且未在 Windows 实机验收。

## v0.1.0-beta.34 发布（2026-12-29）

按用户“提交现有的代码，push，然后线上打包一版”的要求，先提交并推送现有代码（`3152e23a495bdf4572dc271f48ed01bfae5c5f3e`），再沿用本机签名构建与 GitHub Releases 分发流程发布 `0.1.0-beta.34`。Release：https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.34 。公开时间为北京时间 2026-12-29 16:06:58，`draft=false`、`prerelease=true`。标签源码为 `cf95e81460f54bed33a8a941f9a1319cf195c9cc`，包含流式有效交付与首字归属修复、网关 401/400/400/404 前置拒绝记入未发上游及本地响应展示修正、429 冷却保留上游错误、Key 权限显式全部/指定模式与模型搜索筛选、设置离开草稿确认，以及纯图标按钮悬停名称、供应商详情抽屉与模型列表等界面交互优化。从干净标签克隆源码构建，未使用 allow-dirty（源码元数据 `dirty=false`）。

版本同步、许可校验、6 项发布脚本测试、安装器隔离测试、Svelte 0 错误/0 警告及干净克隆中的全仓 `go test ./... -count=1` 均通过（提交前另通过 `go vet ./...` 与 56 项前端/脚本测试）。macOS arm64 与 Windows amd64 正式候选构建成功，App 代码签名、更新包 Ed25519 签名、包大小、版本和源码元数据由 `release:prepare` 校验。17 项资产先传至草稿（其中大文件首次上传遇到本机代理连接重置，断点续传重试后全部成功），逐项比对 GitHub 返回的状态、大小和 SHA256 摘要全部一致后公开为测试版。公开后不带认证下载全部 17 项文件，与本地文件及 `SHA256SUMS` 一致；下载后的两个平台更新包重新使用源码公钥验签通过；`releases.atom` 已包含 `v0.1.0-beta.34`，可供应用内更新发现；两个平台发布元数据均为 `0.1.0-beta.34`、同一发布提交且源码状态干净。

候选目录：`/Users/zhenglizhi/GolandProjects/Vela/.cache/release-beta34/source-20261229160145/build/release/0.1.0-beta.34/darwin-arm64/`、`/Users/zhenglizhi/GolandProjects/Vela/.cache/release-beta34/source-20261229160145/build/release/0.1.0-beta.34/windows-amd64/`；合并资产目录：`/Users/zhenglizhi/GolandProjects/Vela/.cache/release-beta34-staging-20261229080456`；公开下载校验记录：`/Users/zhenglizhi/GolandProjects/Vela/.cache/release-beta34-public-20261229T080658Z`。未替换或重启日常 Vela，未执行原生自动更新安装；macOS 使用临时签名且未做 Apple 公证，Windows 可执行文件和安装器未签名且未在 Windows 实机验收。

## v0.1.0-beta.35 发布（2026-12-30）

按用户要求“提交 push，然后线上打包”，先提交并推送跨版本更新修复（`7dde6d2`），再提交并推送版本发布提交 `4988cb0` 与轻量标签 `v0.1.0-beta.35`。沿用本机签名构建与 GitHub Releases 分发流程发布 https://github.com/CodeZen-Lizhi/Vela/releases/tag/v0.1.0-beta.35。公开时间为北京时间 2026-12-30 12:55:21（UTC `2026-12-30T04:55:21Z`），`draft=false`、`prerelease=true`。标签源码为 `4988cb04a4e64d18c7431dbedac1b4b2c5ad2de0`，包含跨版本直接发现并一次更新到最高版本、available/ready 状态持续复查与窗口恢复节流复查、公开 Releases HTML 分页选最高版本且不静默降级、跨版本发行说明聚合展示。

版本同步、许可校验、6 项发布脚本测试、安装器隔离测试、Svelte 0 错误/0 警告、`go vet ./...` 及 `internal/updates` race 测试均通过；全量 `go test ./...` 中 `internal/scheduling` 的 `TestCancelLargeStream` 在并行跑安装器测试高负载下超时一次，单独重跑 3 次及该包整包测试均通过，其余包全部通过。macOS arm64 与 Windows amd64 正式候选从干净标签克隆源码构建，未使用 `allow-dirty`（两个平台发布元数据均为 `0.1.0-beta.35`、同一发布提交、`dirty=false`）。

17 项资产先传至草稿，逐项核对 GitHub 返回的 `state`、`size` 和 `sha256` 摘要全部一致后公开为测试版。公开后不带认证回下全部 17 项文件，与本地文件及 `SHA256SUMS` 一致；下载后的两个平台更新包重新使用源码公钥通过 Ed25519 验签。使用新发布源码直连线上公开源只读检查，beta 渠道选中 `0.1.0-beta.35`，公开 Releases HTML 已包含 `v0.1.0-beta.35`；模拟从 `0.1.0-beta.33` 升级时更新说明同时包含 `0.1.0-beta.35` 与 `0.1.0-beta.34` 且不混入当前版本。未替换或重启日常 Vela，未在 Windows 实机执行安装验收；macOS 为临时签名、未经 Apple 公证。存量旧版客户端内置旧检查逻辑，需先通过旧入口升级一次（如被卡在中间版，可手动点“检查更新”或重启后再查）以获得本次修复后的跨版本直升能力。

候选目录：`/Users/zhenglizhi/GolandProjects/Vela/.cache/release-beta35/source-20261230124448/build/release/0.1.0-beta.35/darwin-arm64/`、`/Users/zhenglizhi/GolandProjects/Vela/.cache/release-beta35/source-20261230124448/build/release/0.1.0-beta.35/windows-amd64/`；合并资产目录：`/Users/zhenglizhi/GolandProjects/Vela/.cache/release-beta35-staging-20261230044613`；公开下载校验记录：`/Users/zhenglizhi/GolandProjects/Vela/.cache/release-beta35-public-20261230T045521Z`。
