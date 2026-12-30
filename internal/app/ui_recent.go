package app

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/nya-owo/cloudy/internal/music"
)

// recentState keeps this computer's history and the signed-in account's
// recent plays. Only the former is kept in history.json.
type recentState struct {
	played   []playedSong
	loaded   bool // whether history.json was read
	remote   []music.Play
	device   recentDevice
	asked    time.Time
	synced   time.Time
	fetching bool
	err      string
	stamps   map[music.TrackKey]recentStamp
	shown    []music.Track
	shownCur music.TrackKey
	tracks   []music.Track
	// sure is the 清空 button asked again, its next click clearing.
	sure bool
}

// recentPage keeps the controls visible even if the selected device has
// no plays yet, or the account history is still loading.
func (a *app) recentPage() {
	when(func() bool { return len(a.recentSongs()) == 0 }, func() {
		a.shownTracks = nil
		a.scrollPage(func() {
			a.recentHeader()
			a.emptySaying(now(func() string {
				switch {
				case a.profile == nil:
					return "还没有播放记录：在 Cloudy 里听过的歌会出现在这里"
				case a.recent.fetching:
					return "正在同步播放记录…"
				case a.recent.device != recentAll:
					return "该设备暂无播放记录"
				}
				return "还没有播放记录"
			}))
		})
	}, func() { a.toolRows(a.recentSongs, true, a.recentHeader) })
}

func (a *app) recentHeader() {
	r := &a.recent
	a.heading(just("最近播放"), func() string {
		if a.profile != nil {
			return fmt.Sprintf("%s · %d 首", r.device.label(), len(a.recentSongs()))
		}
		if n := len(a.recentSongs()); n > 0 {
			return fmt.Sprintf("在这台电脑上用 Cloudy 听过的 %d 首", n)
		}
		return "在这台电脑上用 Cloudy 听过的歌曲"
	})
	ui.Row().Style(s.Gap(10), s.Margin(0, 0, 18, 0)).Children(func() {
		pillButton(iconPlay, "播放全部", pal.accent, pal.onAccent).Disabled(now(func() bool { return len(a.recentSongs()) == 0 })).OnClick(func() { a.playList(a.recentSongs(), false) })
		softPill(iconShuffle, "随机播放", pal.text).Disabled(now(func() bool { return len(a.recentSongs()) == 0 })).OnClick(func() { a.playList(a.recentSongs(), true) })
		when(func() bool { return len(r.played) > 0 }, func() {
			clear := softPill(iconTrash, now(func() string {
				if r.sure {
					return "再点一次清空"
				}
				if a.profile != nil {
					return "清空本地记录"
				}
				return "清空记录"
			}), pal.text).Tooltip("清空这台电脑上的 Cloudy 播放记录")
			clear.OnClick(func() {
				if r.sure {
					a.clearHistory()
				}
				r.sure = !r.sure
			}).OnHover(func(in bool) {
				if !in {
					// Moved away from, it asks again from the start.
					r.sure = false
				}
			})
		})
	})
	when(func() bool { return a.profile != nil }, func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Margin(0, 0, 12, 0)).Children(func() {
			filter := softPill(iconDown, now(func() string { return r.device.label() }), pal.text).Label("筛选设备")
			filter.OnClick(func() {
				var actions []menuAction
				for _, device := range r.devices() {
					actions = append(actions, menuAction{label: device.label(), checked: r.device == device, do: func() {
						a.filterRecent(device)
					}})
				}
				a.menuBelow(filter, false, [][]menuAction{actions}, nil)
			})
			softPill(iconRefresh, now(func() string {
				if r.fetching {
					return "同步中…"
				}
				return "刷新"
			}), pal.text).Label("刷新播放记录").Disabled(now(func() bool { return r.fetching })).OnClick(func() { a.refreshRecent(true) })
			ui.Text(now(func() string {
				if r.err != "" {
					return r.err
				}
				if !r.synced.IsZero() {
					return "最近同步 " + r.synced.Format("15:04")
				}
				return ""
			})).Style(s.FontSize(12.5), s.TextColor(pal.muted), s.Grow(1), s.Shrink(1), s.MinWidth(0), s.SingleLine(true))
		})
	})
}

// At narrow widths the device sits next to the artist instead of having
// its own column with the play time.
func (a *app) recentDeviceCell(tr func() *music.Track) {
	stamp := func() recentStamp { return a.recentRowStamp(tr().Key()) }
	ui.Column().Style(s.Grow(2), s.Basis(0), s.MinWidth(0), s.Gap(3)).Children(func() {
		ui.Text(now(func() string { return stamp().label() })).Style(s.FontSize(12.5), s.TextColor(pal.muted), s.SingleLine(true))
		ui.Text(now(func() string { return stamp().date() })).Style(s.FontSize(11.5), s.TextColor(pal.muted), s.SingleLine(true))
	})
}
