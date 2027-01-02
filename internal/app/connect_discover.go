package app

import (
	"time"

	"github.com/nya-owo/cloudy/internal/music"
)

const connectDiscoverEvery = 5 * time.Second

// Waiting rooms owned by the main account can be joined by its bound controller.
func connectWaiting(creator string, members []music.User, main string) bool {
	return main != "" && creator == main && len(members) == 1 && members[0].ID == main
}

func (a *app) connectPhoneRoom() bool {
	if a.connect.hub {
		return a.connect.snap.HubPhoneRoom
	}
	return a.connect.snap.RoomPresent
}

func (a *app) connectCanDiscover() bool {
	r := &a.connect
	return r.client != nil && r.name != "" && !r.restoring && !a.connectPhoneRoom() &&
		r.pending == "" && a.profile != nil && a.profile.ID == r.main &&
		accountSource() == music.NetEase && !a.inTogether() && a.together.busy == "" && !a.quitting
}

func (a *app) connectDiscover(automatic bool) {
	r := &a.connect
	if !a.connectCanDiscover() || (automatic && !a.settings.ConnectAuto) {
		return
	}
	api := accountExtensions().Together
	if api == nil {
		if !automatic {
			r.status = "当前账号暂不支持发现一起听房间"
		}
		return
	}
	r.request++
	gen, request := r.gen, r.request
	r.pending = "discover"
	if !automatic {
		r.status = "正在查找手机房间…"
	}
	go func() {
		ctx, cancel := sourceContext()
		defer cancel()
		state, err := api.Status(ctx)
		a.post(func() {
			if a.connect.gen != gen || a.connect.request != request || a.connect.pending != "discover" {
				return
			}
			a.connectDiscovered(state, err, automatic)
		})
	}()
}

func (a *app) connectDiscovered(state music.RoomState, err error, automatic bool) {
	r := &a.connect
	joined := false
	defer func() {
		if !joined {
			r.hubStartFromCloudy = false
		}
	}()
	r.pending = ""
	if !a.connectCanDiscover() || (automatic && !a.settings.ConnectAuto) {
		return
	}
	if err != nil {
		r.status = "暂时无法查找手机房间，请稍后重试"
		return
	}
	room := state.Room
	if room == nil || room.ID == "" {
		r.status = "请在手机发起一起听"
		return
	}
	if automatic && room.ID == r.skippedRoom {
		r.status = "已结束设备连接，等待新的手机房间"
		return
	}
	waiting := state.Status == "NOT_CONNECTED" && connectWaiting(room.Creator, room.Users, r.main)
	alreadyJoined := state.Status == "CONNECTED" && r.controller != "" && len(room.Users) == 2 &&
		room.Creator == r.main && ((room.Users[0].ID == r.main && room.Users[1].ID == r.controller) ||
		(room.Users[1].ID == r.main && room.Users[0].ID == r.controller))
	if !waiting && !alreadyJoined {
		r.status = "当前一起听房间无法连接，请从手机主账号发起双人房间"
		return
	}
	r.status = "正在加入手机房间…"
	joined = a.connectSend("join", map[string]any{"action": "join-room", "room": room.ID, "inviter": r.main})
}

func (a *app) connectScheduleDiscovery() {
	r := &a.connect
	if r.hub {
		return
	}
	if !a.settings.ConnectAuto || r.client == nil || r.name == "" || r.restoring ||
		a.connectPhoneRoom() || a.quitting || r.discoverTimer != nil {
		return
	}
	gen := r.gen
	var timer *time.Timer
	timer = time.AfterFunc(connectDiscoverEvery, func() {
		a.post(func() {
			r := &a.connect
			if r.gen != gen || r.discoverTimer != timer {
				return
			}
			r.discoverTimer = nil
			a.connectDiscover(true)
			a.connectScheduleDiscovery()
		})
	})
	r.discoverTimer = timer
}

func (a *app) connectStopDiscovery() {
	if timer := a.connect.discoverTimer; timer != nil {
		timer.Stop()
		a.connect.discoverTimer = nil
	}
}

func (a *app) connectAutoChanged() {
	a.settings.save()
	if a.settings.ConnectAuto {
		a.connectDiscover(true)
		a.connectScheduleDiscovery()
	} else {
		a.connectStopDiscovery()
	}
	a.redraw()
}
