# 跨设备连接（开发中）

本分支 `feature/cross-device-connect` 在做 Cloudy 与手机网易云「一起听」房间之间的跨设备连接。
**功能未完成**，目前是可编译的半成品，没有进入任何发布包，也没有在真机上验证过。

最近一个可用的试用版是 tag `trial/1.5.6-test.2`（`f052f18`），它不包含下面描述的跨设备连接代码。

## 已完成的部分

- `internal/connect`：Go 侧客户端。从可执行文件同目录的 `connect-runtime/` 启动 `node.exe controller.mjs`，通过 stdin 发送 JSON 指令，从 stdout 读取 `PROBE <事件名> <JSON>` 行。
- `internal/connect/sidecar/controller.mjs`：Node 侧控制器。加载同目录的 `index.js`（网易云插件构建产物，可从 `internal/app/bundled/netease.zip` 解出），复用插件的 `cloudy.together` 接口：小号二维码登录、解析并加入一起听邀请房间、获取 NIM 凭据并通过 `nim-runtime/` 里的 `NeteaseRealtimeTransport` 连接实时通道，处理房间心跳、轮询与播放指令回报。
- `internal/connect/sidecar/nim-runtime/`：实时通道的 Node 侧代码（带 MIT `LICENSE`）。
- `internal/app/connect.go`、`internal/app/ui_connect.go`：播放栏的「跨设备播放」入口（仅当 `connect.Available()` 为真时显示；需要 exe 同目录存在 `connect-runtime/node.exe`，且仅限 Windows x64）与弹窗流程：扫码绑定网易云小号 → 粘贴手机上的「一起听」邀请链接 → 在「手机播放 / 本机 Cloudy / 两端同步播放」之间切换，控制手机端播放/暂停/下一首，结束连接或解绑小号。小号登录态保存在系统凭据存储（键为 `cloudy/connect/controller/<主账号 ID>`）。
- 接入点：`internal/app/app.go`（播放自然结束时标记、播放回调、退出时关闭控制器）、`internal/app/ui_account.go`（切换账号时停止连接）、`internal/app/ui_main.go`（注册弹窗）、`internal/app/ui_player.go`（工具栏按钮与宽度计算）。

## 验证情况

- `go build ./internal/connect/... ./internal/app` 通过。
- `go vet ./internal/connect/...` 通过，新增 Go 文件 `gofmt` 干净。
- 没有为 `internal/connect` 或 app 层连接状态机新增测试；没有运行完整测试套件；没有在真实账号/手机上验证；没有打过包含此功能的试用包。

## 未完成 / 接手需要做的

1. **打包运行时**：`connect-runtime/` 现在只存在于设想里。仓库中没有任何构建或打包步骤把 `internal/connect/sidecar/` 组装成 `connect-runtime/`，因此按当前状态编译出来的程序 `connect.Available()` 永远为 false，入口不会显示。需要把以下内容放进 exe 同目录的 `connect-runtime/`：
   - `node.exe`（Windows x64）
   - `controller.mjs` 和 `nim-runtime/`
   - `index.js`：网易云插件构建产物，可从 `internal/app/bundled/netease.zip` 解出（注意与主程序内置插件版本一致）
   - `node_modules/`：在 `sidecar/` 下执行 `npm ci` 安装（`package.json` 依赖 `node-nim@10.10.13`，包含原生模块，注意与 `node.exe` 的版本/架构匹配）

   同时需要确认真实安装包/试用包能带上整个 `connect-runtime/` 目录。相关依赖目录已在 `.gitignore` 中忽略，不要提交进仓库。
2. **跨平台**：`connect.RuntimeDir()` 目前只允许 Windows x64，其他平台直接视为不可用；macOS/Linux 若要支持，需要另行分发对应平台的 node、原生模块和运行时。
3. **测试**：为连接状态机、事件处理、队列/进度同步、失败回滚补测试；运行完整 `go vet ./internal/...` 和相关的 `go test`。
4. **真机联调**：界面流程、错误提示与重试、房间结束、账号切换、手机端控制等尚未在真实环境确认；README 的功能列表也还没加入这个功能。
5. **代码审查**：`connect.go` 的生命周期与并发（回调经 `a.post` 回主线程）、`controller.mjs` 的重连与错误处理、凭据传递边界都还需要再看。

## 相关文件与提交

- 文件：`internal/connect/client.go`、`internal/connect/hide_*.go`、`internal/connect/sidecar/**`、`internal/app/connect.go`、`internal/app/ui_connect.go`
- 提交历史（基于 `2568291`，未 rebase 到更新的上游 main）：
  - `f91ebcb` 非阻塞歌曲反馈 + 种子 FM（随插件）
  - `3d446b7` 不打断当前曲目的相似漫游 + 歌单反馈菜单（分支 `feature/track-feedback-similar-radio`）
  - `6e300c9` 账号最近播放与本地历史合并 + 设备筛选
  - `f052f18` 空列表下保留设备筛选控件（分支 `feature/cross-device-recent`，tag `trial/1.5.6-test.2`）
  - 本文件所在提交：跨设备连接半成品（WIP）

## 构建

```bash
go tool mygo dev     # 开发模式
go tool mygo build   # 打包到 build/
```

需要 Go 1.27.3+。跨设备连接的界面入口只有在 `connect-runtime/node.exe` 存在时才会出现。
