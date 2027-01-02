package app

import (
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/nya-owo/cloudy/internal/connecthub"
	"rsc.io/qr"
)

var connectModes = [...]string{"local", "phone", "sync"}

func (a *app) connectDialog() {
	r := &a.connect
	a.dialog("cross-device", 0.2, &r.open, func(panel ui.Element) {
		onDark := a.nowPlaying
		a.dialogPane(panel, 26, onDark)
		ink := a.inkOn(onDark)
		panel.Style(s.Width(400), s.MaxWidth(s.Percent(94)), s.TextColor(ink.text))
		panel.Children(func() {
			dialogHeader(ink, "跨设备播放", now(func() string {
				if r.status != "" {
					return r.status
				}
				if a.profile == nil {
					return "登录网易云主账号后可连接手机"
				}
				return ""
			}), func() { r.open = false })
			ui.Column().Style(s.Padding(0, 28, 22, 28), s.Gap(12)).Children(func() {
				when(func() bool { return r.hub }, func() {
					ui.Text(now(func() string {
						if r.hubOnline {
							return "公司中枢 · 在线"
						}
						return "公司中枢 · 正在连接"
					})).Style(s.FontWeight(600), s.FontSize(13))
					each(func() []connecthub.DeviceStatus { return r.hubDevices }, func(_ int, d *connecthub.DeviceStatus) {
						connectDevice(ink, iconMonitor, d.Name, func() string {
							if !d.Online {
								return "离线"
							}
							if d.Sync {
								return "在线 · 同步"
							}
							return "在线 · 待机"
						}, func() bool { return d.Online && d.Sync })
					})
				}, func() {
					connectDevice(ink, iconMonitor, "本机 Cloudy", func() string {
						if r.mode == "phone" {
							return "待机"
						}
						if a.pl.Playing() {
							return "播放中"
						}
						return "可用"
					}, func() bool { return r.mode != "phone" })
				})
				connectDevice(ink, iconPhone, "手机网易云音乐", func() string {
					switch {
					case r.hub && !r.snap.HubPhoneConnected:
						if r.snap.HubPhoneRoom {
							return "恢复连接中"
						}
						return "未连接"
					case r.snap.Connected():
						if r.snap.Command == nil {
							return "等待手机播放"
						}
						return "已连接 · " + clock(time.Duration(connectProgress(*r.snap.Command))*time.Millisecond)
					case r.snap.RoomPresent || r.restoring && r.pending != "":
						return "连接中"
					default:
						return "未连接"
					}
				}, func() bool {
					return r.snap.Connected() && (!r.hub || r.snap.HubPhoneConnected) && (r.mode == "phone" || r.mode == "sync")
				})

				when(func() bool { return r.name == "" || r.restoring }, func() {
					a.connectLoginPanel(ink)
				}, func() {
					when(func() bool { return r.snap.RoomPresent }, func() {
						when(func() bool { return r.hub }, func() { a.connectHubPanel(ink) }, func() { a.connectModesPanel(ink) })
					}, func() {
						ui.Text("在手机主账号中发起一起听，Cloudy 即可查找房间。").Style(s.FontSize(12.5), s.TextColor(ink.muted), s.LineHeight(1.4))
						when(func() bool { return r.hub }, func() {
							primaryButton("从本机 Cloudy 同步", iconMonitor).Disabled(now(func() bool { return !a.connectCanDiscover() })).OnClick(func() { a.connectHubDiscover(true) })
							softPill(iconPhone, "从手机继续同步", ink.text).Disabled(now(func() bool { return !a.connectCanDiscover() })).OnClick(func() { a.connectHubDiscover(false) })
						}, func() {
							primaryButton("一键连接手机", iconLink).Disabled(now(func() bool {
								return !a.connectCanDiscover()
							})).OnClick(func() { a.connectDiscover(false) })
						})
						ui.Text("也可以粘贴邀请链接连接").Style(s.FontSize(12.5), s.TextColor(ink.muted))
						in := ui.TextInputBase(a.typed(func() *string { return &r.link })).Placeholder("粘贴一起听邀请链接")
						in.OnSubmit(a.connectJoin)
						in.Label("手机一起听邀请链接").Style(s.Height(36), s.PaddingX(12), s.Background(ink.hover), s.Radius(8))
						primaryButton("使用邀请链接连接", iconLink).Disabled(now(func() bool {
							return strings.TrimSpace(r.link) == "" || r.pending != ""
						})).OnClick(a.connectJoin)
					})
					when(func() bool { return !r.hub }, func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.Text("自动连接手机").Style(s.Grow(1), s.FontSize(13))
							settingSwitch(&a.settings.ConnectAuto, a.connectAutoChanged).Label("自动连接手机")
						})
					})
					ui.Row().Style(s.Gap(8)).Children(func() {
						when(func() bool { return r.snap.RoomPresent || r.mode == "sync" }, func() {
							label := now(func() string {
								if r.hub {
									return "结束三端房间"
								}
								return "结束设备连接"
							})
							softPill(iconX, label, ink.text).Label(label).
								Disabled(now(func() bool { return r.pending != "" })).OnClick(a.connectLeave)
						})
						when(func() bool { return !r.hub }, func() { softPill(nil, "解绑小号", ink.text).Label("解绑小号").OnClick(a.connectForget) })
					})
				})
			})
		})
	})
}

func (a *app) connectHubPanel(ink paneInk) {
	r := &a.connect
	when(func() bool { return !r.snap.HubPhoneRoom }, func() {
		ui.Text("手机离线，两台电脑继续共享播放。在手机发起一起听后可重新连接。").Style(s.FontSize(12.5), s.TextColor(ink.muted), s.LineHeight(1.4))
		primaryButton("重新连接手机", iconLink).Disabled(now(func() bool { return !a.connectCanDiscover() })).OnClick(func() { a.connectDiscover(false) })
	})
	primaryButton(now(func() string {
		if r.hubSelected {
			return "退出本机同步"
		}
		return "加入三端同步"
	}), iconLink).
		Disabled(now(func() bool { return !r.hubOnline || r.pending != "" || !r.hubSelected && !r.snap.Connected() })).OnClick(a.connectHubSelect)
	when(func() bool { return !r.hubSelected }, func() {
		ui.Text("加入时以本机的队列和进度为准。").Style(s.FontSize(12.5), s.TextColor(ink.muted))
		softPill(iconPhone, "从手机继续同步", ink.text).Disabled(now(func() bool { return !r.hubOnline || r.pending != "" || !r.snap.Connected() })).OnClick(func() { a.connectHubJoin(false) })
	})
	ui.Row().Style(s.Gap(8)).Children(func() {
		disabled := now(func() bool { return !a.connectReady() || !r.hubSelected })
		softPill(iconPlay, "同步播放", ink.text).Disabled(disabled).OnClick(func() { a.connectPhoneAction("play") })
		softPill(iconPause, "同步暂停", ink.text).Disabled(disabled).OnClick(func() { a.connectPhoneAction("pause") })
		softPill(iconNext, "下一首", ink.text).Disabled(disabled).OnClick(func() { a.connectPhoneAction("next") })
	})
}

func connectDevice(ink paneInk, icon *ui.SVG, name string, status func() string, selected func() bool) {
	ui.Row().Style(s.Padding(10, 12), s.Gap(8), s.Align(s.Center), s.Background(ink.hover), s.Radius(14)).Children(func() {
		ui.Icon(icon).Style(square(16), s.TextColor(ink.text))
		ui.Text(name).Style(s.Grow(1), s.FontSize(13), s.FontWeight(600), s.SingleLine(true))
		ui.Text(now(status)).Style(s.TextColor(ink.muted), s.FontSize(12), s.SingleLine(true))
		ui.Box().Style(square(16)).Children(func() {
			when(selected, func() { ui.Icon(iconCheck).Style(square(16), s.TextColor(ink.text)) })
		})
	})
}

func (a *app) connectLoginPanel(ink paneInk) {
	r := &a.connect
	when(func() bool { return r.pending == "login" || r.pending == "restore" }, func() {
		by(func() *qr.Code { return r.code }, func(code *qr.Code) {
			if code != nil {
				ui.Box().Style(square(180), s.Background(white), s.Radius(14), s.AlignSelf(s.Center)).
					Draw(func(p *ui.Painter, box ui.Rect) { drawQR(p, box, code, 12) })
			}
		})
		label := now(func() string {
			if r.restoring {
				return "取消恢复"
			}
			return "取消登录"
		})
		softPill(iconX, label, ink.text).Label(label).OnClick(a.connectCancelLogin)
	}, func() {
		ui.Text(now(func() string {
			if r.restoring {
				return "重新连接小号后会自动查找已有房间。"
			}
			return "绑定一个独立的网易云小号，用它连接手机主账号的一起听房间。"
		})).Style(s.FontSize(12.5), s.TextColor(ink.muted), s.LineHeight(1.4))
		primaryButton(now(func() string {
			if r.restoring {
				return "重新连接小号"
			}
			return "连接小号"
		}), iconPhone).OnClick(func() {
			if r.client != nil {
				a.connectStop()
			}
			a.connectStart()
		})
		when(func() bool { return r.restoring }, func() {
			softPill(iconX, "取消恢复", ink.text).Label("取消恢复").OnClick(a.connectCancelLogin)
		})
	})
}

func (a *app) connectModesPanel(ink paneInk) {
	r := &a.connect
	ui.Text("播放方式").Style(s.FontSize(12.5), s.FontWeight(600), s.TextColor(ink.muted))
	a.segmentedOf(func() int { return max(0, slices.Index(connectModes[:], r.mode)) },
		func(i int) { a.connectSwitch(connectModes[i]) },
		[]segment{
			{label: "本机", tip: "接续手机的播放队列"},
			{label: "手机", tip: "把本机的播放队列交给手机"},
			{label: "同步", tip: "两台设备同步播放"},
		}, func() bool { return r.mode != "" }).
		Style(s.AlignSelf(s.Start)).Label("播放方式").Disabled(now(func() bool { return !a.connectReady() }))
	ui.Row().Style(s.Gap(8)).Children(func() {
		disabled := now(func() bool { return !a.connectReady() })
		softPill(iconPlay, "手机播放", ink.text).Label("手机播放").Disabled(disabled).OnClick(func() { a.connectPhoneAction("play") })
		softPill(iconPause, "暂停", ink.text).Label("暂停手机").Disabled(disabled).OnClick(func() { a.connectPhoneAction("pause") })
		softPill(iconNext, "下一首", ink.text).Label("手机下一首").Disabled(disabled).OnClick(func() { a.connectPhoneAction("next") })
	})
}
