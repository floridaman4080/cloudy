# Cloudy 跨设备播放 · 交接文档

> **当前状态（2026-12-30）：test.3、test.4、test.5 已在 Windows x64 完整编译打包；用户实测 test.5 后反馈无问题，并批准合并到自己的 Fork 的 `main` 分支。**
>
> - 仓库：[floridaman4080/cloudy](https://github.com/floridaman4080/cloudy)（fork 自 `nya-owo/cloudy`）
> - 功能分支：[feature/cross-device-connect](https://github.com/floridaman4080/cloudy/tree/feature/cross-device-connect)，集成目标为 Fork 的 [main](https://github.com/floridaman4080/cloudy/tree/main)
> - 最新功能提交：`2f3744d`（test.5，同步模式自动接管与恢复），包含 `5c71465`（test.4，自动切歌修复）、`d33a8ba`（test.3），以及此前 test.1 / test.2 的功能
> - 当前试用包：**Cloudy-1.5.6-test.5-windows-x64.zip**（本地已构建，完整运行时，见第 3.4 节）
> - GitHub 已推送 test.4 和 test.5 的源码，暂未创建 PR，也未上传试用 ZIP

## 一分钟看懂

**目标**：做一个类似 Spotify Connect 的「跨设备播放」——Cloudy（本机）和手机网易云音乐（主账号）之间可以续播、互相控制、同步播放。

**前期协议验证的实机结论**（早于本轮 Cloudy 集成开发）：

- 同账号双设备在同一个「一起听」房间里无法稳定同步 → 不能直接用主账号当控制器
- 换用独立的网易云**小号**加入房间，只走 HTTP 接口时手机能看到小号，但手机不执行播放指令 → HTTP 不够
- 在小号基础上接入 **NIM 实时消息通道**（`node-nim` SDK）之后，手机实际执行了小号发出的 **播放、暂停、切歌、播放中调整进度** → 路线打通
- 手机 → 小号方向的播放/暂停/进度实时事件也能收到
- **暂停状态下**调整进度未生效；用户表示第一版不要求

**当前代码状态**：播放栏的设备面板已接入，提供本机、手机和同步三种模式。双向续播在确认目标端就绪后才暂停源端，使用请求 ID 对应指令确认，并处理失败恢复、重连和迟到事件。test.5 在手机不继续切歌时保持同步模式，由 Cloudy 接管自然切歌，将最新队列、歌曲和进度交给房间，手机恢复后自动对齐。Windows x64 的安装包、更新归档和便携试用包使用同一套运行时准备脚本。

**下一步**：Fork 的 `main` 合并结果已通过本地 Windows 全量 Go 测试，后续关注 GitHub Actions CI，并保留第 4 节的手机联调清单用于迭代。此前云端遇到的 SDK 下载 403 已在本地 Windows 构建环境解决。三个试用包均已成功解压并验证运行时加载。若服务端已经结束原「一起听」房间，仍需重新提供邀请链接。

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

### 1.4 第一版已实现的功能（test.3，持续更新至 test.5）

- [x] 小号一次扫码绑定（凭据保存到系统凭据存储，之后自动复用）
- [x] 手机主账号创建「一起听」房间后，在 Cloudy 粘贴邀请链接连接（第一版保留手动步骤；自动连接手机以后再做）
- [x] 手机 ↔ Cloudy 双向切换续播
- [x] 两端同步播放模式
- [x] 断线检测、恢复连接和播放状态校对
- [x] 手机不推进队列时自动接管切歌，继续保持同步模式并在原房间恢复后自动同步（test.5，用户整体实测反馈正常）
- [x] 保留此前 1.5.6-test.2 的最近播放、1.5.6-test.1 的相似歌曲漫游与不感兴趣功能

勾选表示代码已实现。自动化验证和实机验收分别见第 3.4 节与第 4 节。

### 1.5 交互设计

Windows x64 检测到完整运行时后，底部播放栏显示「跨设备播放」。设备面板列出「本机 Cloudy」和「手机网易云音乐」，提供「本机 / 手机 / 同步」三种播放方式。面板也负责小号扫码绑定、粘贴邀请、手机播放/暂停/下一首、结束连接和解绑，并在连接、重连和失败时显示状态。

切换设备时，目标端准备好歌曲、队列和进度后才暂停源端。切换失败时保持源端播放，必要时恢复 Cloudy 此前的队列。

### 1.6 各播放模式的语义

- **在本机播放（local / 手机 → Cloudy）**：在 Cloudy 加载手机队列和当前曲目。若手机正在播放，收到手机暂停确认后，Cloudy 从确认的进度继续播放。手机原本暂停时，Cloudy 接续到暂停状态。
- **在手机播放（phone / Cloudy → 手机）**：将 Cloudy 的队列和播放状态交给手机，收到本次转移的确认后才暂停 Cloudy。
- **同步播放（sync）**：两端同时播放同一首歌，实时同步播放/暂停/切歌/进度
  - 正常情况下由**手机端为主**推进曲目（test.3 的原始策略），避免双端重复自动切歌。Cloudy 用户手动切歌/换队列会将新队列同步给手机。
  - test.4 增加自然结束后的约 4 秒等待上限。手机断开或迟迟不切歌时，代码设计为切回本机模式继续播放。
  - test.5 将接管行为改为保留 sync 模式。连接已断时立即接管，房间仍显示连接时先等待约 4 秒。Cloudy 接管后按现有播放模式推进后续曲目，并在控制端可通信时发布房间队列和播放状态。手机追上当前状态或从当前曲目切歌后，恢复双向跟随。
  - 原房间暂不可用时本机继续播放，侧车等待同一房间恢复。若网易云服务端已彻底结束房间，则需要新邀请，重新加入后仍可从本机当前状态继续同步。
  - 播放时间出现明显偏差时再校准进度（当前阈值见 3.3）
- **已知限制**：暂停状态下的精确 seek 不生效，第一版不要求；切换后若希望精确续播，要处理这个限制或接受偏差

### 1.7 后续路线（原文规划）

| 阶段 | 内容 | 状态 |
| --- | --- | --- |
| 第一阶段 | 接着听其他设备上的歌曲（最近播放 API） | ✅ 已完成：`6e300c9`、`f052f18`，试用版 1.5.6-test.2 |
| 第二阶段 | 精确进度同步、播放控制 | test.3–test.5 完整试用包已完成，用户整体实测 test.5 反馈正常并批准合并到 Fork 的 main；逐项联调记录可在后续回归时补充 |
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
- `d33a8ba` 更新交接文档，Windows 本地完整 test.3 试用包使用该干净提交
- `5c71465` test.4：手机未自动切歌时，Cloudy 等待约 4 秒后回到本机连续播放
- `2f3744d` test.5：保持同步模式、自动接管本地队列并恢复手机同步，包含 Go / Node 回归测试
- `aed2184` 记录 test.4、test.5 交接信息与校验结果

### 3.2 文件与职责

| 文件 | 作用 |
| --- | --- |
| `internal/connect/client.go` | 启动 `<exe 目录>/connect-runtime/node.exe controller.mjs`；stdin 发 JSON 指令，stdout 解析 `PROBE <事件名> <JSON>`；`RuntimeDir()` 仅 Windows amd64；`Available()` 检查可执行文件旁的运行时是否齐全，包括 Node、控制器脚本和原生 NIM 模块；`Close()` 最多等 4 秒后杀进程 |
| `internal/connect/hide_windows.go` / `hide_other.go` | Windows 隐藏窗口；其他平台空实现 |
| `internal/connect/sidecar/controller.mjs` | Node 侧控制器：扫码登录小号、邀请解析/加入、NIM token 获取与实时连接、HTTP 轮询、心跳、指令回报、队列快照、同一房间自动恢复和当前播放状态发布 |
| `internal/connect/sidecar/nim-runtime/` | NIM 实时传输代码（`realtimeTransport.js`、`nimTicketBootstrap.js`、`types.js`、MIT `LICENSE`） |
| `internal/connect/sidecar/package.json` + `package-lock.json` | 依赖 `node-nim@10.10.13` |
| `internal/app/connect.go` | app 侧状态机：连接生命周期、事件处理、绑定凭据、队列加载、模式切换、失败回滚、同步与本地变更上报、手机失去自动切歌能力时的本机主控和恢复 |
| `internal/app/ui_connect.go` | 跨设备播放弹窗（二维码、邀请链接、模式按钮、手机控制、结束/解绑） |
| `internal/app/app.go` / `internal/player/player.go` / `internal/player/together.go` | 自然播完时调用 `connectHoldAfterSong()`，恢复自然切歌通过 `ContinueAfterHold()`；播放回调触发 `connectNoteLocal()`、保留续播定位、退出时关闭控制器 |
| `scripts/connect-runtime.sh` / `scripts/connect-trial.sh` | 准备 MyGo 的 Windows x64 运行时资源，构建并校验便携试用 ZIP |
| `internal/app/ui_account.go` | `signedIn` 时 `connectStop()` |
| `internal/app/ui_main.go` | 注册 `a.connectDialog()` |
| `internal/app/ui_player.go` | 播放栏「跨设备播放」图标按钮与宽度计算（`connect.Available()` 时才显示） |

### 3.3 当前实现要点（接手前建议先读代码确认）

- **事件**（controller → app）：`QR`、`SCANNED`、`CONTROLLER_SIGNED_IN`、`NIM_CONNECTING`、`NIM_STATUS`、`NIM_TOKEN_RESPONSE`、`HTTP_OBSERVED`、`JOIN_RESULT`、`NIM_EVENT`、`CONFIRMED`、`TRANSFERRED`、`ROOM_ENDED`、`ACTION_ERROR`、`PROBE_ERROR`、`POLL_ERROR` 等；Go 侧只处理其中一部分（调试用事件不处理）
- **指令**（app → controller）：`login`（mainId + session）、`join`（link）、`connect`、`transfer`（queue/random/mode/song/progress/playing，本机主控时还附带 `observedAt` 和 `duration`）、`leave`、`cancel-recovery`、`snapshot`、`play`、`pause`、`seek`、`goto`、`stop`
- **请求和事件**：状态机用请求 ID 对应确认，忽略旧确认；重连后根据房间快照校对状态，丢弃较旧的播放指令。
- **凭据**：小号 cookies 通过 `systemSecrets` 存在键 `cloudy/connect/controller/<主账号 ID>` 下；controller 启动后先尝试用保存的 session 登录，失败再走扫码
- **扫码**：controller 发出 `QR` 的 URL，Cloudy 用 `rsc.io/qr` 自己渲染，不再需要之前测试用的 `qr.exe`
- **切到本机**：先以暂停状态加载手机的队列和当前曲目。播放器就绪后才发送 `pause`，并在收到对应确认后从确认进度播放。准备失败时保留手机播放，必要时恢复本机此前的会话。
- **切到手机**：使用 `a.pl.Session()`，要求队列包含 1–500 首可分享且 ID 不重复的网易云曲目。Cloudy 在对应的 `TRANSFERRED` 确认前保持播放，超时或失败时保持在本机。
- **同步模式**：
  - 跟随手机指令（`phone-main`）时，歌曲和队列一致就沿用本机队列，按定位指令、恢复播放或超过 1400 ms 的漂移调整进度。歌曲或队列变更时重新加载队列并调用 `Share`
  - 正常手机主控时，本地自然播完会暂停等待手机推进。test.4 增加 `connectHoldAfterSong()`、`connectEndTimeout()` 和 `ContinueAfterHold()`，避免手机退出后台后永久停在歌曲末尾。继续播放复用播放器的自然结束逻辑，保留顺序、列表循环、单曲循环和随机播放语义及听歌记录去重。
  - 本地手动切歌/换队列：把新队列 transfer 给手机（pending `sync-transfer`）
  - 本地播放/暂停改变：通知手机 play/pause
  - 本地播放中 seek 偏差 > 2000ms：发 seek 给手机
  - test.5 以 `syncLead` / `syncDirty` / `syncRetryAt` 保存本机接管及待发布状态。接管发生时约 4 秒等待结束，或已知手机断连时立即发生。`mode` 仍为 `sync`，本机自然结束时直接按原队列推进；`connectPublishLocal()` 使用现有 `transfer` 指令发布最新歌曲、队列、播放状态和进度，待处理请求为 `sync-publish`。
  - 控制端仍处于原房间且 NIM 可用时，即使 `MainPresent=false` 也会尝试发布。发布失败后保留待更新状态，约 5 秒后随下一次轮询重试。手机重新出现或房间恢复时重新发布最新本机状态，同时保留新发生的本机变更。
  - `connectLeadObserve()` 使用 `serverSeq`、曲目与约 2500 ms 位置容差识别手机追上本机的状态。手机从本机当前曲目发出 `GOTO/NEXT`（`former` 与本机当前曲目一致且目标在房间队列中）也可恢复正常双向跟随。手机返回先前的旧曲目或明显落后的进度时，继续发布本机当前状态，避免回退。
  - 侧车 `sendReport()` 确认后更新本地命令快照，`TRANSFERRED` 附带确认后的完整播放状态。`NIM_EVENT` 和 HTTP 快照带上 `former` 字段；发布进度时使用本机 `observedAt` 和曲目时长校准发送延迟。
  - 原房间暂时不可见时，侧车 `ROOM_ENDED` 带 `recovering:true`，记录原房间 ID 并轮询该小号的状态。只有原房间再次可见且包含主账号时才自动重新进入实时通道；用户主动结束连接会清理恢复意图。服务端彻底结束房间时需要用户重新邀请，新的邀请在仍保留 sync 意图时也会发布本机状态。
- **模式 phone 下本机开始播放**：`connectNoteLocal` 发起手机暂停；收到对应确认后才将模式切回本机。
- **退出/切换账号**：`connectStop()` 复位状态并向 controller 发 `stop`（`end:false`，不结束手机侧的一起听房间）；`connectForget()` 删除保存的小号凭据并断开
- **定时**：controller 每 2.5 秒轮询房间状态及原房间恢复；NIM 未连接时每 15 秒尝试重连；心跳间隔按服务端返回值 3–15 秒；Go 侧手机主控自然切歌等待约 4 秒，本机主控发布失败重试间隔至少 5 秒
- **安全**：controller 对小号 cookies/token 做错误信息脱敏（`safeError`），限制 fetch 目标到允许的网易云域名/路径；Go 侧丢弃 node stderr；邀请链接严格校验；小号不得与主账号相同

### 3.4 已做的验证

#### 云端初次集成验证（test.3 之前及 test.3 源码阶段）

| 检查 | 云端结果 |
| --- | --- |
| `go vet ./internal/...`、Go 跨设备专项和播放器回归 | 通过，覆盖 IPC、运行时完整性、续播、失败和重连等 |
| `TestConnectDevicePanelInput`（`-count=5`） | 通过，验证播放栏入口、下一首和断线时禁用控制；另检查了浅色、深色窄窗、未登录及正在播放页重连的模拟画面 |
| `node --test internal/connect/sidecar/controller.test.mjs` | 通过；另以真正的内置插件验证了侧车离线启动、IPC 和退出 |
| `go test ./...` | Linux 云端有 6 项 app 测试失败。使用可写的隔离 XDG 目录复跑后，这 6 项均在基线 `aff752b` 上单独复现 |
| MyGo 平台资源 | 用测试资源验证了 Windows x64 产物及 `.mygo-files` 收录 `connect-runtime`，Linux 产物跳过相同目录 |
| `1.5.6-test.3` Windows x64 主程序 | 从干净的 `4c81057` 成功交叉编译，`go version -m` 确认 `windows/amd64`、对应提交和 `vcs.modified=false`。当时完整运行时及 ZIP 尚未构建，后续已在本地 Windows 完成 |

全量测试的 6 项基线失败为 `TestUploadQueue`、`TestUploadQueueRemove`、`TestLegacyKeyedFiles`、`TestPaintLineSung`、`TestLinuxNowPlayingCaptionControls` 和 `TestTrackVisibleEntranceGroupsAndOff`。

#### 2026-12-30 本地 Windows x64 试用包

官方 SDK 目录及 Windows x64 CDN 下载地址实测可访问。本机使用 Go 1.27.3、Node 24.12.0 和 `node-nim@10.10.13`，成功构建以下三个便携 ZIP。每个包均包含完整 `connect-runtime`、试用说明和构建信息，解压后核对全部 1129 个文件的 SHA-256。ZIP 本地保存，未上传 GitHub。

| 版本 / 源码提交 | 变化 | 本地验证结果 |
| --- | --- | --- |
| test.3 / `d33a8ba` | 完成正式 Windows x64 运行时打包 | Go 跨设备、播放器及最近播放专项测试通过；`TestConnectDevicePanelInput -count=5`、Node 侧车测试和 `go vet ./internal/...` 通过。正常试用包隔离启动及退出码 0，独立 Inspector 构建实际点击打开跨设备面板；随包 Node 与原生 NIM 模块加载成功，IPC 返回对应请求错误事件及 `STOPPED` |
| test.4 / `5c71465` | 手机不推进时自动切回本机连续播放 | `go test ./internal/app -run '^TestConnect' -count=3`、播放器专项（包含顺序模式最后一首与远端等待）、`go vet ./internal/...` 通过。复用 test.3 官方运行时，解压后的主程序启动退出和 NIM 原生模块加载通过 |
| test.5 / `2f3744d` | 保留同步模式、本机主控、同一房间恢复与旧状态防回退 | `go test ./internal/app -run '^TestConnect' -count=5`、`go test ./internal/connect ./internal/player -run 'TestConnect\|TestShare\|Test.*End'`、Node 侧车恢复测试和 `go vet ./internal/...` 通过。使用官方 SDK 重新打包，解压后的主程序启动退出、NIM 原生模块（51 个导出）与 JS 包加载、侧车 IPC 通过；控制器文件与源码 hash 一致 |

| 本地试用 ZIP 文件名 | 大小（字节） | SHA-256 |
| --- | ---: | --- |
| `Cloudy-1.5.6-test.3-windows-x64.zip` | 84358559 | `980FF42576A4A27670515C86CE9C6651CB8C8EB38C66AE83618A023487ACF453` |
| `Cloudy-1.5.6-test.4-windows-x64.zip` | 84360560 | `1E6C2B62287539DD2F22095DD0FD97A767036B6268F52DA44CA0034270489341` |
| `Cloudy-1.5.6-test.5-windows-x64.zip` | 84366291 | `8317ECA09ACAC35F2A5FBDDB77A9AAC30456E0E5C69CA23B004F151DF3D1408B` |

test.5 的新增回归覆盖：手机未推进时继续播放并上传下一首；本机主控连续推进后续曲目；手机正常下一首或明确暂停时尊重手机指令；房间暂时消失时保持 sync，恢复时推送本机最新歌曲及进度；手机不在场时控制端仍可尝试发布；发布失败后的重试；旧曲目回传被拒绝；手机追上当前进度或从当前曲目主动下一首后恢复正常跟随。Node 模拟侧车验证同一房间失去后自动恢复、最终指令确认和显式结束后的状态清理。

以上 Windows 启动检查均使用未登录、静音的隔离配置，真实账号、实际声音和手机状态的结果由用户实机确认。test.5 首次打包时只运行了专项测试，合并后的独立验证见第 3.5 节。

#### 用户的实际手机联调反馈

- test.3 同步模式：手机网易云保持运行时，两端会正常播放列表下一首；强制退出手机网易云后台后，Cloudy 停在当前歌曲末尾。只读诊断当时显示队列 28 首、当前第 19 首、列表循环、播放位置约 212.740 / 212.741 秒、无加载错误。根因是 test.3 对手机自动切歌的无限等待。
- test.4 针对该问题增加等待上限及本机续播。用户随后明确提出希望保持同步模式，手机重开后自动恢复，无需手动切换模式，因此实现 test.5。
- test.4 的实际手机强退后的续播结果未单独报告；test.5 交付后，用户反馈「测下来没问题」并明确确认合并到自己的 Fork 的 `main`。用户未提供逐项测试日志或精确进度偏差，保留第 4 节作为后续版本的回归清单。

### 3.5 Fork main 合并验证（2026-12-30）

- 合并基点：Fork `main` 为 `074668c`，跨设备功能分支为 `aed2184`（功能代码 `2f3744d`）。两边在 `2568291` 后分别有 45 和 12 个提交。Git 自动合并成功，保留两侧历史和 `main` 已有更新。
- 合并后的内置网易云插件 `index.js` SHA-256 为 `8914bc43f6415ca6d845e69935044f0144a53a7e77878d2c58aceffbee2dd6b2`，符合插件适配层识别条件。MyGo 采用 `main` 已更新的固定版本 `3afb8f89deca`。
- 合并后的 `go vet ./internal/... ./scripts/...`、Node 侧车恢复测试、Windows 全量 `go test ./... -count=1` 均通过，其中 `internal/app` 用时 138.194 秒。试用包仍对应用户验收的 test.5 功能提交，此次合并不单独生成新的试用包。
- 用户已批准在自己的 Fork 合并。原作者的仓库及其 `main` 不受影响，后续向上游贡献仍需单独整理并提交 PR。

---

## 4. 接手清单（按优先级）

### P0 · 手机强退及自动恢复的回归清单

test.5 已获用户整体实测认可，以下项目供后续版本或出现回归时逐项复测。

1. 完整解压 `Cloudy-1.5.6-test.5-windows-x64.zip`，先完全退出先前的 Cloudy。登录主账号，在跨设备面板确认独立小号及手机主账号的「一起听」房间已连接，选择「同步」模式。
2. 手机保持运行，播放至少两首，验证自然结束仍由手机推进，两端曲目、播放顺序及进度一致。
3. 在手机强制退出网易云后台后，让电脑至少连续播完两首。确认同步模式持续选中、没有停在上一首末尾、第一首结束约 4 秒内接管（已知断开时立即接管），后续按队列连续播放，且不会重复跳歌或重置播放列表。
4. 在 Cloudy 已播放下一首一段时间时重新打开手机网易云，保留原房间，核对手机是否自动追上 Cloudy 的当前曲目、队列和进度。确认无需切换模式，Cloudy 也没有被手机旧曲目回退。
5. 恢复后分别测试手机和电脑播放/暂停、下一首、上一首及播放中 seek，确保手机重新获得正常双向控制，并继续自然切歌。记录恢复所需时间、进度偏差及设备面板状态。
6. 分别测试短暂断网、手机长期离线、NIM 断开重连及服务端房间确实结束的情形。原房间恢复时应重发本机最新播放状态；服务端确实结束房间时提示新的邀请，Cloudy 本机继续播放。用户主动结束连接后不得自动恢复该房间。

### P1 · 双向续播与队列边界验收

- 往返切换本机和手机续播，确认目标端准备好后源端才暂停，核对曲目、顺序和进度，观察两端是否出现中断或同时错误播放。
- 测试列表循环、顺序末尾、随机播放、单曲循环、手动换队列及连续相似漫游。检查手机掉线接管过程中仍尊重当前播放模式。
- 检查队列不可同步、歌曲不可用、超时等失败时的本机连续播放及状态提示；检查退出重开、取消连接及解绑。手机暂停状态下的精确定位暂不列入第一版验收。

### P2 · 稳定性与发布前检查

- 基于实机结果修复问题，补充对应的 Go / Node 回归测试；保留 `test.3` 对自动切歌问题的复现记录。
- Fork 的 `main` 合并结果已通过本地 Windows 全量 Go 测试，继续关注 GitHub Actions CI，结合已知 Linux 云端基线失败区分回归问题。对照上游 `main` 整理各独立功能的差异及合并计划，用户确认后再创建 PR。
- 已完成原生 SDK 获取和 test.3 / test.4 / test.5 打包及 Windows 启动验证。后续修改侧车时同步重新运行资源和 ZIP 校验，确保发布包内控制器与对应源码一致。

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
bash scripts/connect-trial.sh ../trial-build-test.5

# 只准备 MyGo 资源，适用于已有的安装包或更新归档构建流程
bash scripts/connect-runtime.sh
```

运行时先放入 `resources/windows-amd64/connect-runtime`，MyGo 将它复制到 `Cloudy.exe` 同目录。目录包含 `node.exe`、`controller.mjs`、`package.json`、`nim-runtime/`、`node_modules/` 和 `index.js`。发布工作流见 [RELEASING.md](RELEASING.md#windows-x64-cross-device-playback)。若需要并行执行 Windows 构建和 Go 测试，用独立工作树隔离 MyGo 生成的临时 `.syso` 文件。

2026-12-30 本地 Windows 试用包实际使用 Git Bash 运行 `scripts/connect-runtime.sh`，随后执行 `go tool mygo build -platform windows/amd64 -skip-installer -version 1.5.6-test.5 -o ../build`，并用 PowerShell/.NET ZIP 工具完成便携归档、完整解压及逐文件 SHA-256 校验。test.4 沿用了已验证的 test.3 原生运行时；test.5 重新准备了官方 SDK 和当前侧车。确保构建时的 Git 工作树干净，并用 `go version -m Cloudy.exe` 核对提交、Windows amd64 架构及 `vcs.modified=false`。

```bash
go vet ./internal/...
go test ./internal/connect ./internal/player -run 'TestConnect|TestShare|Test.*End'
go test ./internal/app -run '^TestConnect' -count=5
go test ./internal/app -run 'TestRecentDeviceFilterUI'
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
