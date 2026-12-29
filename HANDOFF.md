# Cloudy 跨设备播放 · 交接文档

> **状态：未完成（WIP）**。这是 `feature/cross-device-connect` 分支的交接说明，供下一位开发者或 AI 直接接手。
>
> - 来源：2026-12-29 的一次开发对话及其实机验证整理。对话在实现中途因用量上限中断，没有最终总结和试用包。
> - 仓库：<https://github.com/floridaman4080/cloudy>（fork 自 `nya-owo/cloudy`）
> - 分支：`feature/cross-device-connect`（WIP 提交 `5b40b7a`），基于 `2568291`，未 rebase 到上游更新的 `main`（`074668c`）
> - 上一个可用的试用版：tag `trial/1.5.6-test.2`（`f052f18`），**不含**本功能
> - 用户的验收要求：改完编译一个独立的 **Cloudy 1.5.6-test.3** 试用版给他试

## 一分钟看懂

**目标**：做一个类似 Spotify Connect 的「跨设备播放」——Cloudy（本机）和手机网易云音乐（主账号）之间可以续播、互相控制、同步播放。

**已实机验证的技术结论**（都用用户账号实测过）：

- 同账号双设备在同一个「一起听」房间里无法稳定同步 → 不能直接用主账号当控制器
- 换用独立的网易云**小号**加入房间，只走 HTTP 接口时手机能看到小号，但手机不执行播放指令 → HTTP 不够
- 在小号基础上接入 **NIM 实时消息通道**（`node-nim` SDK）之后，手机实际执行了小号发出的 **播放、暂停、切歌、播放中调整进度** → 路线打通
- 手机 → 小号方向的播放/暂停/进度实时事件也能收到
- **暂停状态下**调整进度未生效；用户表示第一版不要求

**当前代码状态**：Cloudy 侧的初版已经写完并能编译——Go 客户端（`internal/connect`）+ Node 控制器（`internal/connect/sidecar`）+ app 状态机（`internal/app/connect.go`）+ 弹窗 UI（`ui_connect.go`），并接入了播放栏入口、账号切换和退出逻辑。

**现在最大的缺口**：

1. **没有打包 `connect-runtime/`**：`connect.Available()` 只检查 exe 同目录是否存在 `connect-runtime/node.exe`，不存在就隐藏入口。所以现在编出来的程序**看不到「跨设备播放」按钮**。这是第一优先级。
2. 没有测试（`internal/connect` 无测试文件；`TestConnect` 并不存在）
3. 没有真机联调整合后的 Cloudy，也没有打 1.5.6-test.3 包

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

### 1.4 第一版需求（计划中的 1.5.6-test.3）

- [x] 小号一次扫码绑定（凭据保存到系统凭据存储，之后自动复用）
- [x] 手机主账号创建「一起听」房间后，在 Cloudy 粘贴邀请链接连接（第一版保留手动步骤；自动连接手机以后再做）
- [x] 手机 ↔ Cloudy 双向切换续播
- [x] 两端同步播放模式
- [x] 断线检测与恢复连接（代码中已有部分，需联调/审查）
- [x] 保留此前 1.5.6-test.2 的最近播放、1.5.6-test.1 的相似歌曲漫游与不感兴趣功能

（上面勾选表示代码已有初版，**不代表已验证或已完成**。）

### 1.5 交互设计（原规划，当前 UI 还不是这样）

在底部播放栏增加设备按钮，点开设备面板：

```text
播放设备
● 本机 Cloudy
○ iPhone          已连接

播放方式
  在本机播放
  在手机播放
  两台设备同步播放
```

切换设备的原则（规划）：目标设备先准备好歌曲、队列和进度，**准备完成后再暂停原设备**；切换失败时保留原播放状态。

> 现状：`internal/app/ui_connect.go` 目前是「扫码绑定小号 → 粘贴手机一起听邀请链接 → 在手机播放 / 本机 Cloudy / 两端同步播放之间切换，控制手机播放/暂停/下一首，结束连接/解绑小号」的弹窗初版，还没有完整设备列表。继续打磨时请遵守 `docs/ui.md` 和 AGENTS.md 的界面流程。

### 1.6 各播放模式的语义

- **在本机播放（local / 手机 → Cloudy）**：读取手机当前歌曲、进度、队列 → 在 Cloudy 准备播放器和队列 → 暂停手机 → Cloudy 从手机进度继续
- **在手机播放（phone / Cloudy → 手机）**：保存 Cloudy 当前进度 → 暂停 Cloudy → 把队列同步给房间 → 手机切歌、播放并跳转进度
- **同步播放（sync）**：两端同时播放同一首歌，实时同步播放/暂停/切歌/进度
  - 选一个设备负责歌曲结束后的自动切歌，避免双端重复触发切歌。当前实现以**手机端为主**：Cloudy 自然播完一首时会先暂停本机，等手机推进队列；Cloudy 用户手动切歌/换队列则把新队列同步给手机
  - 播放时间出现明显偏差时再校准进度（当前阈值见 3.3）
- **已知限制**：暂停状态下的精确 seek 不生效，第一版不要求；切换后若希望精确续播，要处理这个限制或接受偏差

### 1.7 后续路线（原文规划）

| 阶段 | 内容 | 状态 |
| --- | --- | --- |
| 第一阶段 | 接着听其他设备上的歌曲（最近播放 API） | ✅ 已完成：`6e300c9`、`f052f18`，试用版 1.5.6-test.2 |
| 第二阶段 | 精确进度同步、播放控制 | 🚧 当前：一起听 + 小号 + NIM，核心已验证、代码 WIP |
| 第三阶段 | 设备列表、一键切换输出设备 | 计划：Cloudy Connect 设备管理 |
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
- `5b40b7a` **WIP**：跨设备播放初版（当前分支；含 `WIP.md` 和 `.gitignore` 补充）

### 3.2 文件与职责

| 文件 | 作用 |
| --- | --- |
| `internal/connect/client.go` | 启动 `<exe 目录>/connect-runtime/node.exe controller.mjs`；stdin 发 JSON 指令，stdout 解析 `PROBE <事件名> <JSON>`；`RuntimeDir()` 仅 Windows amd64；`Available()` 用 `sync.OnceValue` 检查 `node.exe` 是否存在；`Close()` 最多等 4 秒后杀进程 |
| `internal/connect/hide_windows.go` / `hide_other.go` | Windows 隐藏窗口；其他平台空实现 |
| `internal/connect/sidecar/controller.mjs` | Node 侧完整控制器（300 行）：扫码登录小号、邀请解析/加入、NIM token 获取与实时连接、HTTP 轮询、心跳、指令回报、队列快照 |
| `internal/connect/sidecar/nim-runtime/` | NIM 实时传输代码（`realtimeTransport.js`、`nimTicketBootstrap.js`、`types.js`、MIT `LICENSE`） |
| `internal/connect/sidecar/package.json` + `package-lock.json` | 依赖 `node-nim@10.10.13` |
| `internal/app/connect.go` | app 侧状态机：连接生命周期、事件处理、绑定凭据、队列加载、模式切换、失败回滚、同步与本地变更上报 |
| `internal/app/ui_connect.go` | 跨设备播放弹窗（二维码、邀请链接、模式按钮、手机控制、结束/解绑） |
| `internal/app/app.go` | 自然结束标记、播放回调触发 `connectNoteLocal()`、退出时关闭控制器 |
| `internal/app/ui_account.go` | `signedIn` 时 `connectStop()` |
| `internal/app/ui_main.go` | 注册 `a.connectDialog()` |
| `internal/app/ui_player.go` | 播放栏「跨设备播放」图标按钮与宽度计算（`connect.Available()` 时才显示） |

### 3.3 当前实现要点（接手前建议先读代码确认）

- **事件**（controller → app）：`QR`、`SCANNED`、`CONTROLLER_SIGNED_IN`、`NIM_CONNECTING`、`NIM_STATUS`、`NIM_TOKEN_RESPONSE`、`HTTP_OBSERVED`、`JOIN_RESULT`、`NIM_EVENT`、`CONFIRMED`、`TRANSFERRED`、`ROOM_ENDED`、`ACTION_ERROR`、`PROBE_ERROR`、`POLL_ERROR` 等；Go 侧只处理其中一部分（调试用事件不处理）
- **指令**（app → controller）：`login`（mainId + session）、`join`（link）、`connect`、`transfer`（queue/random/mode/song/progress/playing）、`leave`、`snapshot`、`play`、`pause`、`seek`、`goto`、`stop`
- **凭据**：小号 cookies 通过 `systemSecrets` 存在键 `cloudy/connect/controller/<主账号 ID>` 下；controller 启动后先尝试用保存的 session 登录，失败再走扫码
- **扫码**：controller 发出 `QR` 的 URL，Cloudy 用 `rsc.io/qr` 自己渲染，不再需要之前测试用的 `qr.exe`
- **切到本机**：加载手机队列 → 若手机正在播放先发 `pause` → 收到 `CONFIRMED` 暂停后再调用 `a.pl.Share(...)` 接管队列和进度
- **切到手机**：需要 `a.pl.Session()`；要求队列中所有曲目可分享且 ID 不重复、长度 1–500；失败会回滚（`connectFail` 中处理 `pending == "phone"` 的恢复播放）
- **同步模式**：
  - 跟随手机指令（`phone-main`）时，若当前歌曲/队列一致：进度偏差 > 1400ms 才 seek；否则重新加载队列并 `Share`
  - 本地自然播完：暂停本机，不自己切歌（避免和手机重复切歌）
  - 本地手动切歌/换队列：把新队列 transfer 给手机（pending `sync-transfer`）
  - 本地播放/暂停改变：通知手机 play/pause
  - 本地播放中 seek 偏差 > 2000ms：发 seek 给手机
- **模式 phone 下本机开始播放**：`connectNoteLocal` 会把模式切回 local 并通知手机暂停（这是当前行为，联调时确认是否符合预期）
- **退出/切换账号**：`connectStop()` 复位状态并向 controller 发 `stop`（`end:false`，不结束手机侧的一起听房间）；`connectForget()` 删除保存的小号凭据并断开
- **定时**：controller 每 2.5 秒轮询房间状态；NIM 未连接时每 15 秒尝试重连；心跳间隔按服务端返回值 3–15 秒
- **安全**：controller 对小号 cookies/token 做错误信息脱敏（`safeError`），限制 fetch 目标到允许的网易云域名/路径；Go 侧丢弃 node stderr；邀请链接严格校验；小号不得与主账号相同

### 3.4 已做的验证（截至交接）

- 本次交接前重新验证：`go build ./internal/connect/... ./internal/app` 通过；`go vet ./internal/connect/...` 通过；新增 Go 文件 `gofmt` 干净
- Codex 中断前最后一条命令是运行 `go test ./internal/connect ./internal/app -run 'TestRecentDeviceFilterUI|TestConnect' -count=1`（结果没产出）；仓库中**没有** `TestConnect`，`internal/connect` 也没有测试文件
- 未运行完整测试套件；未在真实账号/手机上验证整合后的 Cloudy；未打包含此功能的试用包

---

## 4. 接手清单（按优先级）

### P0 · 打包运行时（不做这个，入口永远不出现）

`connect.Available()` 只检查 `<exe 目录>/connect-runtime/node.exe`。需要把运行时组装出来并随安装包发布：

1. 在 `internal/connect/sidecar/` 执行 `npm ci`，得到 `node_modules/`（含 `node-nim@10.10.13` 原生模块；与 node.exe 的版本/架构必须匹配）
2. 准备一个 `connect-runtime/` 目录放在 exe 同目录，内容：
   - `node.exe`（Windows x64）
   - `controller.mjs`
   - `package.json`（`"type":"module"`，否则 nim-runtime 的 `.js` 无法按 ESM 解析）
   - `nim-runtime/`（含 `nimTicketBootstrap.js`；它会 fork 子进程并 `import("node-nim")`）
   - `node_modules/`
   - `index.js`：内置网易云插件构建产物，可从 `internal/app/bundled/netease.zip` 解出（确认与主程序内置插件版本一致）
3. 把 `connect-runtime/` 接入构建/安装流程，使试用包/安装包能带上整个目录。当前 mygo 打包只产出 exe、图标和 `.mygo-files`，仓库里还没有携带额外目录的配置，需要确认 mygo 的机制并实现
4. 验证：编译后的 exe 同目录有 `connect-runtime/node.exe` 时，播放栏出现「跨设备播放」按钮，`connect.Available()` 为 true

> 注意：`node_modules/` 已加入 `.gitignore`（`internal/connect/sidecar/node_modules/`），不要把依赖或运行时二进制提交进仓库。

### P1 · 联调与测试

1. **真实手机联调**：扫码绑定小号 → 手机主账号发起「一起听」→ 粘贴邀请 → 连接成功 → 在本机/手机/同步三种模式间切换 → 手机播放/暂停/下一首 → 断线重连/退出重进。重点确认状态提示、失败回滚、进度表现
2. **补测试**：
   - `internal/connect` 可测部分（IPC 解析、`RuntimeDir`/`Available`、协议事件解码）
   - app 层状态机（`connectEvent`、切本机/切手机/失败回滚、同步模式、账号切换、`connectForget`）
   - 测试中通过现有可替换函数/接口模拟网络与播放器，避免依赖真实账号
3. **回归**：`go vet ./internal/...`、相关 `go test`（AGENTS.md 要求新 UI 测试 `-count=5`；`internal/app` 全量可用 `go run ./scripts/testshard`）
4. **代码审查点**（Codex 中断前正在处理/尚未收尾）：
   - `connectStop()` 行为与断开/重连对账（reconciliation）
   - 同步模式重复曲目、进度漂移校准
   - phone 模式下的接管逻辑（见 3.3）
   - `controller.mjs` 的重连、错误恢复、事件时序

### P2 · 界面与体验

- 按 1.5 的规划把弹窗完善为设备面板（本机 Cloudy / iPhone 状态、三种播放方式）或至少保持与规划一致
- 遵循 `docs/ui.md`（主题、毛玻璃/液态玻璃、动效 off/lite/full、窄窗等）；B/C 级界面改动按 AGENTS.md 需要隔离环境截图或试用包验证
- 错误/加载/空状态文案与交互（登录中、扫码中、房间结束、重连中、无网络等）

### P3 · 编译 1.5.6-test.3 试用包

按之前试用版的方式构建并打包（见第 5 节），写一份新的 `试用说明.txt`，包含：

- 跨设备播放的用法（先绑定小号，再让手机发起一起听并粘贴邀请链接）
- 已知限制：仅 Windows x64；需要手机保持有效「一起听」房间；暂停状态无法定位；需要 `connect-runtime` 组件
- 保留 test.2 的最近播放说明和 test.1 功能说明
- 注明分支、提交和验证情况（真实账号完整交互交由用户确认）

### P4 · 后续（来自原规划，不是第一版必须）

- 自动连接手机（减少手动创建「一起听」房间）
- 设备列表、一键切换输出设备（Cloudy Connect 设备管理）
- 跨网络控制、多设备同步（WebSocket 同步服务）
- 若官方「资源分享能力」可用，再评估方案 A 的原生跨端续播

---

## 5. 本机构建、测试与打包命令

工具链（沿用原开发机的本地工具目录，均**不在仓库内**）：

- Go 1.27.3+：`<root>/tools/go/bin/go.exe`（Windows）
- 模块缓存：`GOPATH=<root>/tools/gopath`、`GOCACHE=<root>/tools/cache`（离线时 `GOPROXY=off` 可用）
- Node：v24.12.0（`node.exe` 可用于 sidecar 运行时）

常用验证（在 `cloudy/` 下）：

```powershell
go build ./internal/connect/... ./internal/app
go vet ./internal/connect/...
node --check internal/connect/sidecar/controller.mjs
go test ./...            # 耗时较长；internal/app 可用 go run ./scripts/testshard
```

之前构建 1.5.6-test.2 试用版的命令（把版本/输出目录改成 test.3 即可）：

```powershell
$root = '<原工作区根目录>'   # 例如 D:\WorkSpace\Cloudy-API-Check，需按你的位置替换
$env:Path = "$root\tools\go\bin;$env:Path"
$env:GOPATH = "$root\tools\gopath"
$env:GOCACHE = "$root\tools\cache"
$env:GOTOOLCHAIN = 'local'
$env:CGO_ENABLED = '0'
go tool mygo build -platform windows/amd64 -skip-installer -version 1.5.6-test.3 -o ../trial-build-test.3
```

打包步骤（参考 test.2）：把 `trial-build-test.3/windows-amd64` 复制为 `Cloudy-1.5.6-test.3-windows-x64`，加入 `LICENSE` 和 `试用说明.txt`，压缩为 `Cloudy-1.5.6-test.3-windows-x64.zip`。用 `go version -m Cloudy.exe` 核对 build info（vcs revision / modified）。**别忘了把 `connect-runtime/` 放进 exe 同目录**。

其他说明：

- 此前试用包（test.1/test.2）都在工作区顶层，不在 git 仓库里
- `.mygo-files` 记录打包进安装包的顶层文件（Cloudy.exe、图标）；额外资源目录需要确认打包机制
- 试用版与正式版共用本机账号/设置/队列；试用说明里要提示用户先从托盘完全退出原 Cloudy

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

交接完毕。请在动手前先读一遍上面的「已确认的技术事实」和当前 WIP 代码，避免重复已经失败的路线。
