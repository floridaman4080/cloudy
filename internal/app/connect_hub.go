package app

import (
	"time"

	"github.com/nya-owo/cloudy/internal/connecthub"
)

func (a *app) connectHubDetach() {
	r := &a.connect
	if !r.hub || !r.hubSelected || r.client == nil {
		return
	}
	r.hubSelected = false
	_ = r.client.Send(map[string]any{"action": "hub-select", "sync": false})
}

func (a *app) connectHubReportsListen() bool {
	if !a.connect.hub || a.connect.mode != "sync" || !a.connect.snap.Connected() {
		return true
	}
	if a.connect.snap.HubPhoneConnected {
		return false
	}
	config, _ := connecthub.LocalConfig()
	if config != nil {
		for _, d := range a.connect.hubDevices {
			if d.Online && d.Sync {
				return d.ID == config.Device
			}
		}
	}
	return false
}

func (a *app) connectHubSelect() {
	r := &a.connect
	if !r.hub || r.client == nil || !r.hubOnline || r.pending != "" {
		return
	}
	if !r.hubSelected {
		a.connectHubJoin(true)
		return
	}
	if err := r.client.Send(map[string]any{"action": "hub-select", "sync": false}); err != nil {
		r.status = err.Error()
		return
	}
	r.hubSelected = false
	r.mode, r.status = "", "本机已退出同步"
	r.loadGen++
	r.loadSong, r.loadQueue, r.syncTarget = "", nil, ""
	r.applying = true
	a.pl.SetPlaying(false)
	r.applying = false
	a.connectRememberLocal()
}

// Joining intentionally from a desktop publishes that desktop's playback.
// The separate phone action follows the existing shared session instead.
func (a *app) connectHubJoin(fromCloudy bool) {
	r := &a.connect
	if !r.hub || r.hubSelected || r.client == nil || !r.hubOnline || r.pending != "" || !r.snap.Connected() || r.snap.Command == nil {
		return
	}
	if fromCloudy && a.pl.Current() != nil && (a.pl.Loading() || a.pl.WaitingForRadio() || a.connectTransfer() == nil) {
		r.status = "本机队列暂无法同步，请稍后重试或从手机接续"
		return
	}
	if !a.connectHubEnable() {
		return
	}
	if fromCloudy && a.pl.Current() != nil {
		a.connectHubPublishLocal()
		return
	}
	a.connectFollow(*r.snap.Command, true)
}

func (a *app) connectHubEnable() bool {
	r := &a.connect
	if r.hubSelected {
		return true
	}
	if r.client == nil {
		return false
	}
	if err := r.client.Send(map[string]any{"action": "hub-select", "sync": true}); err != nil {
		r.status = err.Error()
		return false
	}
	r.hubSelected, r.mode, r.status = true, "sync", "正在加入三端同步…"
	return true
}

func (a *app) connectHubPublishLocal() {
	r := &a.connect
	v := a.connectTransfer()
	if v == nil || a.pl.Loading() || a.pl.WaitingForRadio() {
		r.mode, r.status = "", "本机队列暂无法同步，请稍后重试或从手机接续"
		a.connectHubDetach()
		return
	}
	v["observedAt"], v["duration"] = time.Now().UnixMilli(), a.pl.Duration().Milliseconds()
	r.status = "正在同步本机播放队列…"
	a.connectRememberLocal()
	if !a.connectSend("hub-join-cloudy", v) {
		r.mode = ""
		a.connectHubDetach()
	}
}

func (a *app) connectHubDiscover(fromCloudy bool) {
	if !a.connectCanDiscover() {
		return
	}
	if !a.connectHubEnable() {
		return
	}
	a.connect.hubStartFromCloudy = fromCloudy && a.pl.Current() != nil
	a.connectDiscover(false)
}
