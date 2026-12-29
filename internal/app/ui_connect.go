package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"rsc.io/qr"
)

func (a *app) connectDialog() {
	r := &a.connect
	a.dialog("cross-device", 0.2, &r.open, func(panel ui.Element) {
		a.dialogPane(panel, 26, false)
		ink := a.inkOn(false)
		panel.Style(s.Width(420), s.TextColor(ink.text))
		panel.Children(func() {
			dialogHeader(ink, "跨设备播放", now(func() string { return r.status }), func() { r.open = false })
			ui.Column().Style(s.Padding(0, 28, 24, 28), s.Gap(10)).Children(func() {
				when(func() bool { return r.name == "" }, func() {
					ui.Text("使用独立网易云小号连接手机主账号的一起听房间。主账号继续用于本机播放。").Style(s.FontSize(12.5), s.TextColor(ink.muted), s.LineHeight(1.4))
					by(func() *qr.Code { return r.code }, func(code *qr.Code) {
						if code != nil {
							ui.Box().Style(square(210), s.Background(s.RGB(255, 255, 255)), s.Radius(14), s.AlignSelf(s.Center)).Draw(func(p *ui.Painter, box ui.Rect) { drawQR(p, box, code, 12) })
						}
					})
					primaryButton(now(func() string {
						if r.client == nil {
							return "绑定 / 连接小号"
						}
						return "重新连接小号"
					}), iconPhone).OnClick(func() {
						if r.pending != "login" {
							if r.client != nil {
								a.connectStop()
							}
							a.connectStart()
						}
					})
					when(func() bool { return r.client != nil }, func() { softPill(iconX, "取消登录", pal.text).OnClick(a.connectStop) })
				}, func() {
					ui.Text(now(func() string { return "控制小号 · " + r.name })).Style(s.FontSize(13), s.FontWeight(600))
					when(func() bool { return !r.snap.RoomPresent }, func() {
						ui.Text("在 iPhone 主账号中发起一起听，将分享链接粘贴到这里。首次连接时保持手机房间打开。").Style(s.FontSize(12.5), s.TextColor(ink.muted), s.LineHeight(1.4))
						in := ui.TextInputBase(a.typed(func() *string { return &r.link })).Placeholder("粘贴一起听邀请链接")
						in.OnSubmit(a.connectJoin)
						in.Label("手机一起听邀请链接").Style(s.Height(36), s.PaddingX(12), s.Background(pal.hover), s.Radius(8))
						primaryButton("连接手机", iconLink).OnClick(a.connectJoin)
					}, func() {
						ui.Text(now(a.connectTitle)).Style(s.FontSize(12.5), s.TextColor(ink.muted))
						ui.Text(now(func() string {
							switch r.mode {
							case "phone":
								return "在手机播放"
							case "sync":
								return "两端同步播放"
							default:
								return "本机 Cloudy"
							}
						})).Style(s.FontSize(14), s.FontWeight(600))
						ready := now(func() bool { return !r.snap.Connected() || r.pending != "" || r.snap.Command == nil })
						primaryButton("接到本机播放", iconPlay).Disabled(ready).OnClick(func() { a.connectSwitch("local") })
						softPill(iconPhone, "切换到手机播放", pal.text).Disabled(ready).OnClick(func() { a.connectSwitch("phone") })
						softPill(iconLink, "两台设备同步播放", pal.text).Disabled(ready).OnClick(func() { a.connectSwitch("sync") })
						ui.Row().Style(s.Gap(8)).Children(func() {
							softPill(iconPlay, "手机播放", pal.text).Disabled(ready).OnClick(func() { a.connectPhoneAction("play") })
							softPill(iconPause, "暂停", pal.text).Disabled(ready).OnClick(func() { a.connectPhoneAction("pause") })
							softPill(iconNext, "下一首", pal.text).Disabled(ready).OnClick(func() { a.connectPhoneAction("next") })
						})
						softPill(iconX, "结束设备连接", pal.text).OnClick(func() { r.mode = ""; r.pending = ""; a.connectSend(map[string]any{"action": "leave"}) })
					})
					softPill(iconX, "解绑小号", pal.text).OnClick(a.connectForget)
				})
			})
		})
	})
}
