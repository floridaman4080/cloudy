package app

import (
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
	selected := !r.hubSelected
	if err := r.client.Send(map[string]any{"action": "hub-select", "sync": selected}); err != nil {
		r.status = err.Error()
		return
	}
	r.hubSelected = selected
	if selected {
		r.mode, r.status = "sync", "正在加入三端同步…"
		if r.snap.Connected() && r.snap.Command != nil {
			a.connectFollow(*r.snap.Command, true)
		}
	} else {
		r.mode, r.status = "", "本机已退出同步"
		r.loadGen++
		r.loadSong, r.loadQueue, r.syncTarget = "", nil, ""
		r.applying = true
		a.pl.SetPlaying(false)
		r.applying = false
		a.connectRememberLocal()
	}
}
