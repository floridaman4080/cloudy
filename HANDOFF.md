# Cloudy 跨设备播放 · 交接文档

> **当前状态：功能代码和打包流程已推送，完整试用包和实机验收待完成。**
>
> - 仓库：[floridaman4080/cloudy](https://github.com/floridaman4080/cloudy)（fork 自 `nya-owo/cloudy`）
> - 分支：[feature/cross-device-connect](https://github.com/floridaman4080/cloudy/tree/feature/cross-device-connect)
> - 已验证的功能提交：`1c2f035`（运行时打包）、`4c81057`（设备面板、续播状态机和测试）
> - 上一个可用的试用版：`trial/1.5.6-test.2`（`f052f18`），包含跨设备最近播放
> - 本轮交付目标：独立的 **Cloudy 1.5.6-test.3 Windows x64 试用 ZIP**，供用户做 Windows 和手机联调

## 一分钟看懂

**目标**：做一个类似 Spotify Connect 的「跨设备播放」——Cloudy（本机）和手机网易云音乐（主账号）之间可以续播、互相控制、同步播放。

**前期协议验证的实机结论**（早于本轮 Cloudy 集成开发）：

- 同账号双设备在同一个「一起听」房间里无法稳定同步 → 不能直接用主账号当控制器
- 换用独立的网易云**小号**加入房间，只走 HTTP 接口时手机能看到小号，但手机不执行播放指令 → HTTP 不够
- 在小号基础上接入 **NIM 实时消息通道**（`node-nim` SDK）之后，手机实际执行了小号发出的 **播放、暂停、切歌、播放中调整进度** → 路线打通
- 手机 → 小号方向的播放/暂停/进度实时事件也能收到
- **暂停状态下**调整进度未生效；用户表示第一版不要求

**当前代码状态**：播放栏的设备面板已接入，提供本机、手机和同步三种模式。双向续播在确认目标端就绪后才暂停源端，使用请求 ID 对应指令确认，并处理失败恢复、重连和迟到事件。Windows x64 的安装包、更新归档和便携试用包使用同一套运行时准备脚本。

**下一步**：取得官方 Windows x64 NIM 原生 SDK，运行第 5 节的打包脚本，生成完整 ZIP。云端上次访问 SDK 下载目录 `admin.netease.im` 时收到代理 403。主程序已从干净的 `4c81057` 提交交叉编译，完整 ZIP 和集成后的手机联调仍待完成。

---

## 1. 产品规划（来自原文对话）

### 1.1 最终想要的使用体验

- 在手机上听到一半，切到电脑继续播放，保留歌曲、队列和进度
- 电脑正在播放时，可以切到手机继续听
- 在一个设备上控制另一个设备的播放、暂停、切歌和进度
- 可选让两台设备同步播放

### 1.2 三条技术路线（当时评估）

| 方案 | 做法 | 当时结论 |
| --- | --- | --- |
| A · 网易云原生跨端续播 | 官方接口 `/openapi/music/multi/reconnect/play/report` 与 `/openapi/music/multi/reconnect/play/info/get`，传递播放列表、当前歌曲、进度、模式、来源设备 | 需要申请「资源分享能力」；此前最小请求返回 `1405 非法appId参数`，未成功写入，手机未出现电脑续播提示。只有拿到官方授权后才值得再走 |
| B · 一起听 + 独立小号 + NIM | 复用 Cloudy 已有的「一起听」协议；小号作为后台控制者进房间，接 NIM 实时消息 | **已选**，实测成功（见 1.3） |
| C · 自建 Cloudy 同步服务 | 自建 WebSocket 服务，连接多台 Cloudy / 手机控制端，同步状态、歌曲 ID、队列和指令 | 能力最完整，但手机端需要独立播放器或集成 A/B；留作后期 |

参考/开源实现：

- NCM Resonance：<https://github.com/yanceydaisy/ncm-resonance>（`src/netease/realtimeTransport.ts`、`togetherWorker.ts`），`nim-runtime/` 即取自该思路，附 MIT `LICENSE`
- NetEase Music MCP Safe：<https://glama.ai/mcp/servers/laugh29c-cmd/netease-music-mcp-safe>
- 官方文档：<https://developer.music.163.com/api/openplatform/developer/apidoc/get?docId=fafd86fa47ed4fe38538686b7ca2a90d>

### 1.3 方案 B 的实机验证结果（2026-12-29，用户手机配合确认）

| 测试项 | 结果 |
| --- | --- |
| 同账号双设备加入一起听房间 | ❌ 不一致：加入后播放不同步；反向由 Cloudy 加入手机房间时只读到初始状态，手机暂停不生效，Cloudy 房间自行结束 |
| 主账号 + 小号加入房间 | ✅ 手机显示双方头像，服务端确认已一起听 |
| 小号仅走 HTTP 发指令 | ❌ 服务器接受，但手机不执行（播放、暂停、进度、切歌都试过；时间戳序列号、匹配心跳、关闭 iPad 网易云均无效） |
| NIM 实时连接 | ✅ 成功 |
| 小号 → 手机：播放 / 暂停 | ✅ 手机实际响应 |
| 小号 → 手机：切换到不同歌曲 | ✅ 成功（切到《Breathe In Breathe Out》） |
| 小号 → 手机：**播放中**调整进度 | ✅ 成功跳转 |
| 小号 → 手机：**暂停中**调整进度 | ❌ 未生效（用户：先不管） |
| 手机 → 小号：播放 / 暂停 / 进度事件 | ✅ 实时收到 |

结论：**方案 B 具备实现 Cloudy 跨设备同步播放的技术基础**；必须使用独立小号 + NIM 实时通道；同账号不可靠。

### 1.4 第一版已实现的功能（1.5.6-test.3）

- [x] 小号一次扫码绑定（凭据保存到系统凭据存储，之后自动复用）
- [x] 手机主账号创建「一起听」房间后，在 Cloudy 粘贴邀请链接连接（第一版保留手动步骤；自动连接手机以后再做）
- [x] 手机 ↔ Cloudy 双向切换续播
- [x] 两端同步播放模式
- [x] 断线检测、恢复连接和播放状态校对
- [x] 保留此前 1.5.6-test.2 的最近播放、1.5.6-test.1 的相似歌曲漫游与不感兴趣功能

勾选表示代码已实现。自动化验证和实机验收分别见第 3.4 节与第 4 节。

### 1.5 交互设计

Windows x64 检测到完整运行时后，底部播放栏显示「跨设备播放」。设备面板列出「本机 Cloudy」和「手机网易云音乐」，提供「本机 / 手机 / 同步」三种播放方式。面板也负责小号扫码绑定、粘贴邀请、手机播放/暂停/下一首、结束连接和解绑，并在连接、重连和失败时显示状态。

切换设备时，目标端准备好歌曲、队列和进度后才暂停源端。切换失败时保持源端播放，必要时恢复 Cloudy 此前的队列。

### 1.6 各播放模式的语义

- **在本机播放（local / 手机 → Cloudy）**：在 Cloudy 加载手机队列和当前曲目。若手机正在播放，收到手机暂停确认后，Cloudy 从确认的进度继续播放。手机原本暂停时，Cloudy 接续到暂停状态。
- **在手机播放（phone / Cloudy → 手机）**：将 Cloudy 的队列和播放状态交给手机，收到本次转移的确认后才暂停 Cloudy。
- **同步播放（sync）**：两端同时播放同一首歌，实时同步播放/暂停/切歌/进度
  - 选一个设备负责歌曲结束后的自动切歌，避免双端重复触发切歌。当前实现以**手机端为主**：Cloudy 自然播完一首时会先暂停本机，等手机推进队列；Cloudy 用户手动切歌/换队列则把新队列同步给手机
  - 播放时间出现明显偏差时再校准进度（当前阈值见 3.3）
- **已知限制**：暂停状态下的精确 seek 不生效，第一版不要求；切换后若希望精确续播，要处理这个限制或接受偏差

### 1.7 后续路线（原文规划）

| 阶段 | 内容 | 状态 |
| --- | --- | --- |
| 第一阶段 | 接着听其他设备上的歌曲（最近播放 API） | ✅ 已完成：`6e300c9`、`f052f18`，试用版 1.5.6-test.2 |
| 第二阶段 | 精确进度同步、播放控制 | 代码和自动化验证已完成，等待完整试用包和手机联调 |
| 第三阶段 | 自动发现与管理多个设备 | 计划：扩展当前的本机和手机面板 |
| 第四阶段 | 跨网络控制、多设备同步 | 计划：WebSocket 同步服务 |

第一版稳定后可以研究：**自动连接手机**，减少手动创建「一起听」房间；以及扩展到更多设备/多端。

---

## 2. 已确认的技术事实与接口

### 2.1 跨设备最近播放（已完成，不用重做）

- `/api/play-record/song/list`：账号最近播放，返回歌曲、播放时间、设备 OS 类型。实测 300 条：iPhone 167、Windows 126、macOS 6、iPad 1。
- `/api/realtime/song/play/record/history/list`：详细听歌足迹，含设备名称、设备 ID、有效播放、分页。实测两页 248 条，其中 125 条来自一台华为手机，未识别出明确 iPhone 记录；界面未使用它。
- 两个接口当时均已在 `cloudy-netease/src/activity.ts` 实现；Cloudy 复用 `accountPlays()` 完成合并、按时间排序、按歌曲 ID 去重、设备筛选。
- 历史背景：Cloudy 1.2.0 曾显示各设备最近播放，1.2.2 改为仅本机；跨设备数据仍每 20 分钟同步用于听歌报告（`internal/app/listen_log.go`）。

### 2.2 一起听 & NIM

- Cloudy 现有「一起听」主要靠 HTTP 接口轮询，相关接口见 `controller.mjs` 的 allowlist：
  `/eapi/listen/together/status/get`、`room/check`、`play/invitation/accept`、`sync/playlist/get`、`heartbeat`、`play/command/report`、`end/v2`、`sync/list/command/report`，以及登录用的 `/eapi/login/qrcode/unikey`、`/eapi/login/qrcode/client/login`、`/api/nuser/account/get`、`/eapi/v3/song/detail`
- NIM 凭据：`GET https://interface3.music.163.com/api/middle/im/token/get?bizName=music_listenTogether`（带小号 cookies），返回 `accId`、`token`、`addr`
- NIM 库：`node-nim@10.10.13`（原生模块）
- NIM AppKey：`3a6a3e48f6854dfa4e4464f3bdaec3b4`（写死在 `nim-runtime/realtimeTransport.js`，来自参考实现）
- 房间 chatRoomId 来自一起听 status / invitation accept 的响应（controller 通过拦截 fetch 抓取）
- 指令协议要点（已在 controller 中实现）：
  - 小号发指令时 `seq` 用毫秒时间戳并递增；发送后立刻用相同状态发 heartbeat
  - 通过 NIM 回显确认指令（`echoes` map + 8 秒超时）
  - 用 `serverSeq`/`serverOffset` 做服务端时间校准和去重
  - 小号与主账号身份隔离：controller 拒绝绑定与主账号相同的小号（`account.id === mainId` 报错）
- 邀请链接：支持 `163cn.tv` 短链（最多 4 次跳转）和 `st.music.163.com/listen-together/share/` 正式链接；要求 `inviterId === mainId`

---

## 3. 代码地图与实现状态

### 3.1 提交历史

- `f91ebcb` 非阻塞歌曲反馈 + 种子 FM（随内置网易云插件）
- `3d446b7` 不打断当前曲目的相似漫游 + 歌单反馈菜单（分支 `feature/track-feedback-similar-radio`）
- `6e300c9` 账号最近播放与本地历史合并 + 设备筛选
- `f052f18` 空列表下保留设备筛选控件（分支 `feature/cross-device-recent`，tag `trial/1.5.6-test.2`）
- `5b40b7a` 跨设备播放初版
- `aff752b` 初版交接文档，也是云端回归对比的基线
- `1c2f035` Windows x64 运行时打包流程和试用说明
- `4c81057` 设备面板、续播与重连状态机、Go 和 Node 回归测试

### 3.2 文件与职责

| 文件 | 作用 |
| --- | --- |
| `internal/connect/client.go` | 启动 `<exe 目录>/connect-runtime/node.exe controller.mjs`；stdin 发 JSON 指令，stdout 解析 `PROBE <事件名> <JSON>`；`RuntimeDir()` 仅 Windows amd64；`Available()` 检查可执行文件旁的运行时是否齐全，包括 Node、控制器脚本和原生 NIM 模块；`Close()` 最多等 4 秒后杀进程 |
| `internal/connect/hide_windows.go` / `hide_other.go` | Windows 隐藏窗口；其他平台空实现 |
| `internal/connect/sidecar/controller.mjs` | Node 侧控制器：扫码登录小号、邀请解析/加入、NIM token 获取与实时连接、HTTP 轮询、心跳、指令回报、队列快照 |
| `internal/connect/sidecar/nim-runtime/` | NIM 实时传输代码（`realtimeTransport.js`、`nimTicketBootstrap.js`、`types.js`、MIT `LICENSE`） |
| `internal/connect/sidecar/package.json` + `package-lock.json` | 依赖 `node-nim@10.10.13` |
| `internal/app/connect.go` | app 侧状态机：连接生命周期、事件处理、绑定凭据、队列加载、模式切换、失败回滚、同步与本地变更上报 |
| `internal/app/ui_connect.go` | 跨设备播放弹窗（二维码、邀请链接、模式按钮、手机控制、结束/解绑） |
| `internal/app/app.go` / `internal/player/together.go` | 自然播完时等待手机推进、播放回调触发 `connectNoteLocal()`、保留续播定位、退出时关闭控制器 |
| `scripts/connect-runtime.sh` / `scripts/connect-trial.sh` | 准备 MyGo 的 Windows x64 运行时资源，构建并校验便携试用 ZIP |
| `internal/app/ui_account.go` | `signedIn` 时 `connectStop()` |
| `internal/app/ui_main.go` | 注册 `a.connectDialog()` |
| `internal/app/ui_player.go` | 播放栏「跨设备播放」图标按钮与宽度计算（`connect.Available()` 时才显示） |

### 3.3 当前实现要点（接手前建议先读代码确认）

- **事件**（controller → app）：`QR`、`SCANNED`、`CONTROLLER_SIGNED_IN`、`NIM_CONNECTING`、`NIM_STATUS`、`NIM_TOKEN_RESPONSE`、`HTTP_OBSERVED`、`JOIN_RESULT`、`NIM_EVENT`、`CONFIRMED`、`TRANSFERRED`、`ROOM_ENDED`、`ACTION_ERROR`、`PROBE_ERROR`、`POLL_ERROR` 等；Go 侧只处理其中一部分（调试用事件不处理）
- **指令**（app → controller）：`login`（mainId + session）、`join`（link）、`connect`、`transfer`（queue/random/mode/song/progress/playing）、`leave`、`snapshot`、`play`、`pause`、`seek`、`goto`、`stop`
- **请求和事件**：状态机用请求 ID 对应确认，忽略旧确认；重连后根据房间快照校对状态，丢弃较旧的播放指令。
- **凭据**：小号 cookies 通过 `systemSecrets` 存在键 `cloudy/connect/controller/<主账号 ID>` 下；controller 启动后先尝试用保存的 session 登录，失败再走扫码
- **扫码**：controller 发出 `QR` 的 URL，Cloudy 用 `rsc.io/qr` 自己渲染，不再需要之前测试用的 `qr.exe`
- **切到本机**：先以暂停状态加载手机的队列和当前曲目。播放器就绪后才发送 `pause`，并在收到对应确认后从确认进度播放。准备失败时保留手机播放，必要时恢复本机此前的会话。
- **切到手机**：使用 `a.pl.Session()`，要求队列包含 1–500 首可分享且 ID 不重复的网易云曲目。Cloudy 在对应的 `TRANSFERRED` 确认前保持播放，超时或失败时保持在本机。
- **同步模式**：
  - 跟随手机指令（`phone-main`）时，歌曲和队列一致就沿用本机队列，按定位指令、恢复播放或超过 1400 ms 的漂移调整进度。歌曲或队列变更时重新加载队列并调用 `Share`
  - 本地自然播完：暂停本机，不自己切歌（避免和手机重复切歌）
  - 本地手动切歌/换队列：把新队列 transfer 给手机（pending `sync-transfer`）
  - 本地播放/暂停改变：通知手机 play/pause
  - 本地播放中 seek 偏差 > 2000ms：发 seek 给手机
- **模式 phone 下本机开始播放**：`connectNoteLocal` 发起手机暂停；收到对应确认后才将模式切回本机。
- **退出/切换账号**：`connectStop()` 复位状态并向 controller 发 `stop`（`end:false`，不结束手机侧的一起听房间）；`connectForget()` 删除保存的小号凭据并断开
- **定时**：controller 每 2.5 秒轮询房间状态；NIM 未连接时每 15 秒尝试重连；心跳间隔按服务端返回值 3–15 秒
- **安全**：controller 对小号 cookies/token 做错误信息脱敏（`safeError`），限制 fetch 目标到允许的网易云域名/路径；Go 侧丢弃 node stderr；邀请链接严格校验；小号不得与主账号相同

### 3.4 已做的验证

| 检查 | 云端结果 |
| --- | --- |
| `go vet ./internal/...`、Go 跨设备专项和播放器回归 | 通过，覆盖 IPC、运行时完整性、续播、失败和重连等 |
| `TestConnectDevicePanelInput`（`-count=5`） | 通过，验证播放栏入口、下一首和断线时禁用控制；另检查了浅色、深色窄窗、未登录及正在播放页重连的模拟画面 |
| `node --test internal/connect/sidecar/controller.test.mjs` | 通过；另以真正的内置插件验证了侧车离线启动、IPC 和退出 |
| `go test ./...` | Linux 云端有 6 项 app 测试失败。使用可写的隔离 XDG 目录复跑后，这 6 项均在基线 `aff752b` 上单独复现 |
| MyGo 平台资源 | 用测试资源验证了 Windows x64 产物及 `.mygo-files` 收录 `connect-runtime`，Linux 产物跳过相同目录 |
| `1.5.6-test.3` Windows x64 主程序 | 从干净的 `4c81057` 成功交叉编译，`go version -m` 确认 `windows/amd64`、对应提交和 `vcs.modified=false`。完整运行时和 ZIP 待构建 |

全量测试的 6 项基线失败为 `TestUploadQueue`、`TestUploadQueueRemove`、`TestLegacyKeyedFiles`、`TestPaintLineSung`、`TestLinuxNowPlayingCaptionControls` 和 `TestTrackVisibleEntranceGroupsAndOff`。

---

## 4. 接手清单（按优先级）

### P0 / P3 · 原生 SDK 与试用包

1. 在可以访问 `node-nim@10.10.13` 官方下载服务的构建环境中，取得 Windows x64 原生 SDK。上次云端访问 `admin.netease.im` 返回 403，放行申请发出后尚未确认生效。
2. 运行第 5 节的试用包脚本，生成 `Cloudy-1.5.6-test.3-windows-x64.zip`。脚本会校验原生模块架构、内置插件一致性、MyGo 文件清单和 ZIP。
3. 在 Windows x64 完整解压，确认侧车和原生模块可以加载，播放栏出现「跨设备播放」。验证包内有 [试用说明](scripts/connect-trial/试用说明.txt) 和构建信息。

### P1 / P2 · Windows 和手机联调

1. 在 Cloudy 登录网易云主账号并扫码绑定独立小号。在手机主账号发起「一起听」，把邀请粘贴到 Cloudy 并确认连接成功。
2. 往返测试本机和手机续播，核对曲目、队列和进度，确认目标端准备好后源端才暂停。检查同步模式的播放、暂停、切歌和播放中定位，确认自然播完由手机推进。
3. 检查断线重连、启动后重进、失败时源端播放和提示、结束连接及解绑。用户已将手机暂停状态下的精确定位留到以后。

第 1.3 节是前期协议实测。上述 Windows 运行时和集成后的手机操作目前仍待实机验收。

### P4 · 后续（来自原规划，不是第一版必须）

- 自动连接手机（减少手动创建「一起听」房间）
- 设备列表、一键切换输出设备（Cloudy Connect 设备管理）
- 跨网络控制、多设备同步（WebSocket 同步服务）
- 若官方「资源分享能力」可用，再评估方案 A 的原生跨端续播

---

## 5. 构建、测试与打包命令

在仓库根目录运行。试用包脚本使用 Bash、Go 1.27.3、Node 24、npm、curl、unzip 和 zip。脚本校验并提取锁定的 Windows x64 Node v24.12.0，从 `internal/app/bundled/netease.zip` 提取与主程序一致的网易云插件，以及通过 `npm ci` 获取依赖。

```bash
# 完整便携试用包，包含运行时、试用说明和构建信息
bash scripts/connect-trial.sh ../trial-build-test.3

# 只准备 MyGo 资源，适用于已有的安装包或更新归档构建流程
bash scripts/connect-runtime.sh
```

运行时先放入 `resources/windows-amd64/connect-runtime`，MyGo 将它复制到 `Cloudy.exe` 同目录。目录包含 `node.exe`、`controller.mjs`、`package.json`、`nim-runtime/`、`node_modules/` 和 `index.js`。发布工作流见 [RELEASING.md](RELEASING.md#windows-x64-cross-device-playback)。若需要并行执行 Windows 构建和 Go 测试，用独立工作树隔离 MyGo 生成的临时 `.syso` 文件。

```bash
go vet ./internal/...
go test ./internal/connect ./internal/player -run 'TestConnect|TestShare'
go test ./internal/app -run 'TestConnect|TestRecentDeviceFilterUI'
go test ./internal/app -run '^TestConnectDevicePanelInput$' -count=5
node --test internal/connect/sidecar/controller.test.mjs
go test ./...
```

Linux 云端的配置目录若为只读，可在工作区准备可写的 `XDG_CONFIG_HOME` 和 `XDG_CACHE_HOME` 再跑全量测试。试用版与正式版共用本机账号、设置和队列，运行试用版前请从托盘完整退出正式版。

---

## 6. 安全与边界

- **不要读取或导出 Windows 凭据管理器 / 网易云 cookies**；只用用户可见的扫码登录或 Cloudy 自己的 `systemSecrets` 流程
- 凭据、token、验证码、音频直链都不要写入日志、提交、文档或截图。controller 的 `safeError` 已做脱敏，继续遵守
- 小号必须与主账号不同；controller 已校验，不要绕过
- 真实成功与否必须看手机端实际表现，不能把服务器返回 200 或回包当作成功（HTTP-only 阶段就吃过这个亏）
- 不要提交 `node_modules/`、`connect-runtime/` 二进制或本地 profile；不要推送构建产物/试用 zip
- 涉及账号的操作（登录、加入/结束房间、写入播放记录）要先想清楚并将影响控制在测试房间内；用户偏好「先实测验证，再改代码」

---

## 7. 参考与出处

- 仓库文档：`AGENTS.md`（开发流程/审查等级/提交规范）、`docs/ui.md`（界面）、`README.md`（构建）
- 相关代码：`internal/together/`、`internal/player/together.go`（`Player.Share`）、`internal/player/player.go`、`internal/app/ui_together.go`、`internal/app/together.go`
- 网易云插件源码：<https://github.com/nya-owo/cloudy-netease>（`src/activity.ts`、一起听协议）
