package app

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nya-owo/cloudy/internal/connect"
	"github.com/nya-owo/cloudy/internal/connecthub"
	"github.com/nya-owo/cloudy/internal/music"
	"github.com/nya-owo/cloudy/internal/player"
	"github.com/nya-owo/cloudy/internal/plugin"
	"github.com/nya-owo/cloudy/internal/together"
	"rsc.io/qr"
)

type connectClient interface {
	Send(any) error
	Close()
}

type connectHandoff struct {
	song                   string
	choice                 int
	previous               player.Session
	hadSession, wasPlaying bool
}

type connectEndWait struct {
	song     music.Ref
	choice   int
	position time.Duration
	sequence int64
}

// Allow the phone a full polling interval to announce its next song.
const connectEndGrace = 4 * time.Second

type connectState struct {
	hub, hubOnline, hubSelected, hubForce   bool
	hubStartFromCloudy                      bool
	hubDevices                              []connecthub.DeviceStatus
	open                                    bool
	client                                  connectClient
	gen, request, loadGen                   int
	main, name, link, status, mode, pending string
	controller, lastRoom, skippedRoom       string
	discoverTimer                           *time.Timer
	code                                    *qr.Code
	snap                                    connect.Snapshot
	applying, holdingEnd                    bool
	syncLead, syncDirty                     bool
	syncRetryAt                             time.Time
	radioRetryAt                            time.Time
	lastApplied                             int64
	local                                   togetherTold
	loadSong                                string
	loadQueue                               []string
	syncTarget                              string
	syncChoice                              int
	handoff                                 *connectHandoff
	endWait                                 *connectEndWait
	choice                                  int
	transferFrom                            togetherTold
	clearNativeFM                           bool
	restoring                               bool
	restoreRoom                             *together.Room
}

var connectSecrets plugin.Secrets = pluginSecrets{systemSecrets{}}
var connectAvailable = func() bool {
	config, _ := connecthub.LocalConfig()
	return config != nil || connect.Available()
}
var startConnectClient = func(deliver func(connect.Event)) (connectClient, error) { return connect.Start(deliver) }

func (a *app) connectKey() string { return "cloudy/connect/controller/" + a.connect.main }

type connectPreference struct {
	Room string
	Mode string
}

func (a *app) connectPreferenceKey() string { return "cloudy/connect/playback/" + a.connect.main }

func (a *app) connectSaveMode() {
	r := &a.connect
	if r.hub || isolatedProfile || r.main == "" || r.snap.RoomID == "" {
		return
	}
	b, _ := json.Marshal(connectPreference{Room: r.snap.RoomID, Mode: r.mode})
	_ = connectSecrets.Set(a.connectPreferenceKey(), b)
}

func (a *app) connectRestoreMode(room string) string {
	var p connectPreference
	b, err := connectSecrets.Get(a.connectPreferenceKey())
	if errors.Is(err, plugin.ErrSecretNotFound) {
		// Earlier builds kept the binding but no playback preference.
		return "sync"
	}
	if err == nil && json.Unmarshal(b, &p) == nil && p.Room == room && slices.Contains(connectModes[:], p.Mode) {
		return p.Mode
	}
	return ""
}

// Ask the saved controller which room it belongs to before the ordinary
// Together session can start polling and writing as the main account.
func (a *app) connectRestore(room *together.Room) bool {
	if isolatedProfile || !connectAvailable() || a.profile == nil || accountSource() != music.NetEase {
		return false
	}
	r := &a.connect
	r.main = a.profile.ID
	session, err := connectSecrets.Get(a.connectKey())
	if err != nil || len(session) == 0 {
		return false
	}
	r.restoring, r.restoreRoom = true, room
	a.together.busy = "restore"
	a.connectStartWithSession(session, true)
	return true
}

func (a *app) connectStart() {
	a.connectStartWithSession(nil, false)
}

func (a *app) connectStartWithSession(session []byte, automatic bool) {
	r := &a.connect
	hubConfig, hubErr := connecthub.LocalConfig()
	if isolatedProfile {
		hubConfig, hubErr = nil, nil
	}
	if hubConfig != nil && hubErr != nil {
		r.hub, r.status = true, hubErr.Error()
		return
	}
	switch {
	case r.client != nil:
		return
	case !connectAvailable():
		r.status = "此版本缺少 Windows x64 跨设备运行组件"
	case a.profile == nil || accountSource() != music.NetEase:
		r.status = "请先登录网易云主账号"
	case a.inTogether():
		r.status = "请先退出普通一起听"
	case a.together.busy == "restore" && !r.restoring:
		r.status = "正在检查现有一起听房间…"
	default:
		r.main = a.profile.ID
		r.gen++
		gen := r.gen
		deliver := func(e connect.Event) {
			a.post(func() {
				if a.connect.gen == gen {
					a.connectEvent(e)
				}
			})
		}
		var c connectClient
		var err error
		if hubConfig != nil {
			r.hub, r.hubSelected, r.mode = true, true, "sync"
			c = connecthub.NewClient(*hubConfig, deliver)
		} else {
			c, err = startConnectClient(deliver)
		}
		if err != nil {
			r.status = "无法启动跨设备控制进程"
			return
		}
		r.client = c
		r.status = "正在连接小号…"
		if session == nil && !isolatedProfile && !r.hub {
			session, _ = connectSecrets.Get(a.connectKey())
		}
		input := map[string]any{"action": "login", "mainId": r.main, "session": string(session), "restoreOnly": automatic}
		if r.hub {
			input["hubSync"] = true
			if p := a.plugins.installed["netease"]; p != nil {
				input["primaryKey"] = p.SecretKey("cookies")
			}
		}
		if r.restoring {
			r.status = "正在恢复跨设备连接…"
			if r.restoreRoom != nil {
				input["expectedRoom"] = r.restoreRoom.ID
			}
		}
		if !a.connectSend("login", input) && r.restoring {
			a.connectRestoreFailed(r.status)
		}
	}
}

func (a *app) connectFinishRestore(found bool) {
	r := &a.connect
	room := r.restoreRoom
	r.restoring, r.restoreRoom = false, nil
	a.together.busy = ""
	if found || (room != nil && r.name != "" && connectWaiting(room.Creator, room.Members, r.main)) {
		// The ordinary session has only read the room. Discard that local
		// attachment without ending the room on NetEase's servers.
		a.together.s = newTogetherSession(r.main)
	} else if room != nil {
		a.togetherEnter(*room, true)
	}
}

func (a *app) connectCancelLogin() {
	if a.connect.restoring {
		a.connectFinishRestore(false)
	}
	a.connectStop()
}

func (a *app) connectRestoreFailed(message string) {
	r := &a.connect
	c := r.client
	r.gen++
	r.client, r.code, r.name, r.pending = nil, nil, "", ""
	r.status = message
	if c != nil {
		go c.Close()
	}
}

func (a *app) connectStop() {
	if c := a.connectDetachClient(); c != nil {
		go c.Close()
	}
}

func (a *app) connectDetachClient() connectClient {
	r := &a.connect
	c := r.client
	a.connectStopDiscovery()
	a.connectRollback()
	*r = connectState{gen: r.gen + 1, open: r.open}
	if a.pl.Playing() {
		a.pl.ResumeRadioFeed()
	}
	return c
}

func (a *app) connectForget() {
	if a.connect.main != "" && !isolatedProfile {
		if err := connectSecrets.Delete(a.connectKey()); err != nil && !errors.Is(err, plugin.ErrSecretNotFound) {
			a.connect.status = "无法删除本机保存的小号凭据"
			return
		}
		_ = connectSecrets.Delete(a.connectPreferenceKey())
	}
	a.connectCancelLogin()
	a.connect.status = "已解除小号绑定"
}

func (a *app) connectSend(purpose string, v map[string]any) bool {
	if action, _ := v["action"].(string); action == "transfer" || action == "queue" {
		if a.connectWantsNativeFM() {
			if a.connect.hub {
				queue, _ := v["queue"].([]string)
				order, _ := v["random"].([]string)
				song, _ := v["song"].(string)
				if len(order) == len(queue) && slices.Contains(order, song) {
					queue = order
				}
				v["queue"], v["random"], v["mode"], v["hubNativeFM"] = queue, queue, music.RoomOrderLoop, true
				if !a.pl.RoomRadio() {
					v["nativeForceList"] = true
				}
				v["observedAt"], v["duration"] = time.Now().UnixMilli(), a.pl.Duration().Milliseconds()
				return a.connectSendRaw(purpose, v)
			}
			return a.connectSendNativeFM(purpose, v)
		}
		if !isPersonalFM(a.pl.Radio()) && a.connect.snap.ListMode == "FM" {
			v["clearFM"] = true
		}
	}
	return a.connectSendRaw(purpose, v)
}

func (a *app) connectSendRaw(purpose string, v map[string]any) bool {
	r := &a.connect
	r.request++
	r.pending = purpose
	v["id"] = r.request
	if r.hub && r.snap.Command != nil {
		v["hubRoom"], v["hubSong"], v["hubSeq"] = r.snap.RoomID, r.snap.Command.Song, r.snap.Command.ServerSeq
	}
	if r.client == nil {
		a.connectFail("控制进程未连接")
		return false
	}
	if err := r.client.Send(v); err != nil {
		a.connectFail(err.Error())
		return false
	}
	return true
}

func (a *app) connectRollback() {
	r := &a.connect
	h := r.handoff
	r.handoff = nil
	if h == nil || a.pl.Choice() != h.choice {
		return
	}
	r.applying = true
	if h.hadSession {
		if a.pl.Restore(h.previous) {
			if h.previous.Radio != "" {
				a.pl.AttachRadio(h.previous.Radio, a.radioFeed(h.previous.Radio))
			}
			if h.wasPlaying {
				a.pl.SetPlaying(true)
			}
		}
	} else {
		a.pl.Clear()
	}
	r.applying = false
}

func (a *app) connectFail(message string) {
	r := &a.connect
	a.connectRollback()
	r.pending = ""
	r.loadGen++
	r.loadSong, r.loadQueue = "", nil
	r.syncTarget = ""
	r.status = message
	a.connectRememberLocal()
}

func (a *app) connectEvent(e connect.Event) {
	r := &a.connect
	switch e.Kind {
	case "HUB_ONLINE":
		r.hubOnline, r.pending, r.status = true, "login", "正在连接公司中枢…"
	case "HUB_OFFLINE", "HUB_CONTROLLER_OFFLINE":
		r.hubOnline = e.Kind != "HUB_OFFLINE"
		r.hubStartFromCloudy = false
		r.status = "中枢连接暂时中断，正在自动重连"
		r.pending, r.name, r.code = "login", "", nil
		r.snap, r.lastApplied = connect.Snapshot{}, 0
		r.loadGen++
		r.loadSong, r.loadQueue, r.syncTarget = "", nil, ""
		a.connectResetLead()
		a.connectStopDiscovery()
	case "HUB_STATUS":
		_ = json.Unmarshal(e.Data, &r.hubDevices)
	case "HUB_REBASE":
		r.snap, r.lastApplied = connect.Snapshot{}, 0
		r.loadGen++
		r.loadSong, r.loadQueue, r.syncTarget = "", nil, ""
		r.hubForce = true
	case "QR":
		var v struct{ URL string }
		if json.Unmarshal(e.Data, &v) == nil && r.pending == "login" && v.URL != "" {
			r.code, _ = qr.Encode(v.URL, qr.Q)
			r.status = "使用独立网易云小号扫码登录"
		}
	case "SCANNED":
		if r.pending == "login" {
			r.status = "请在小号上确认登录"
		}
	case "CONTROLLER_SIGNED_IN":
		var v struct{ Name, Session, Controller string }
		if json.Unmarshal(e.Data, &v) != nil || r.pending != "login" {
			return
		}
		r.code = nil
		r.name, r.pending = v.Name, ""
		r.controller = v.Controller
		if r.name == "" {
			r.name = "控制账号"
		}
		r.status = "小号已绑定"
		if r.hub {
			r.status = "公司中枢已连接"
			if r.hubSelected {
				r.mode = "sync"
			}
		}
		if r.restoring {
			r.pending, r.status = "restore", "正在查找已有手机房间…"
		}
		if v.Session != "" && !isolatedProfile {
			if err := connectSecrets.Set(a.connectKey(), []byte(v.Session)); err != nil {
				r.status = "小号已登录，下次需重新扫码"
			}
		}
	case "ROOM_NOT_FOUND":
		if r.restoring {
			r.pending, r.status = "", "小号已绑定，等待手机房间"
			a.connectFinishRestore(false)
		}
		a.connectScheduleDiscovery()
	case "NIM_CONNECTING":
		if r.pending == "" || r.pending == "join" {
			r.status = "正在连接实时消息…"
		}
	case "NIM_STATUS":
		var v struct{ Connected bool }
		if json.Unmarshal(e.Data, &v) == nil && !v.Connected {
			a.connectInterrupted()
		}
	case "HTTP_OBSERVED", "JOIN_RESULT":
		var v connect.Snapshot
		if json.Unmarshal(e.Data, &v) != nil || !v.RoomPresent {
			return
		}
		if r.restoring {
			if !v.MainPresent || !v.ControllerPresent || v.RoomID == "" ||
				(r.restoreRoom != nil && r.restoreRoom.ID != v.RoomID) {
				a.connectCancelLogin()
				return
			}
			r.mode = a.connectRestoreMode(v.RoomID)
			r.pending, r.status = "", "正在恢复实时连接…"
			a.connectFinishRestore(true)
		}
		if r.pending == "discover" {
			r.pending = ""
			r.request++
		}
		r.lastRoom = v.RoomID
		a.connectStopDiscovery()
		wasConnected := r.snap.Connected()
		wasMainPresent := r.snap.MainPresent
		wasNativeFM := r.snap.NativeFM()
		if old := r.snap.Command; old != nil && (v.Command == nil || v.Command.ServerSeq < old.ServerSeq || !r.hub && v.Command.ServerSeq == old.ServerSeq) {
			v.Command = old
		}
		r.snap = v
		if v.ListMode == "" && r.pending == "" && r.mode == "sync" && a.pl.RoomRadio() &&
			(wasNativeFM || v.Command != nil && v.Command.Actor == "phone-main") {
			// The phone explicitly left its native roaming list. Keep the
			// ordinary room queue rather than silently re-enabling FM.
			a.pl.EndRoomRadio()
		}
		if e.Kind == "JOIN_RESULT" {
			a.connectSaveMode()
		}
		if r.clearNativeFM && r.mode == "sync" {
			if v.ListMode == "FM" {
				a.connectExitNativeFM()
				return
			}
			if r.pending == "" {
				r.clearNativeFM = false
			}
		}
		if !v.Connected() {
			if e.Kind == "JOIN_RESULT" && r.pending == "join" && v.MainPresent && v.ControllerPresent {
				r.pending, r.status = "", "正在连接实时消息…"
			}
			if wasConnected {
				a.connectConnectionLost()
			}
			if r.mode == "sync" && r.syncLead {
				a.connectPublishLocal()
			}
			return
		}
		if r.pending == "join" || (!wasConnected && r.pending == "") {
			r.pending = ""
			r.status = "手机已连接"
		}
		if r.hub && r.hubStartFromCloudy && r.mode == "sync" && r.pending == "" && v.Command != nil {
			r.hubStartFromCloudy = false
			if a.pl.Current() != nil {
				a.connectHubPublishLocal()
				return
			}
		}
		if r.mode == "sync" && r.syncLead {
			if !wasConnected || !wasMainPresent {
				r.syncDirty = true
				r.syncRetryAt = time.Time{}
			}
			a.connectLeadObserve(v.Command)
		} else if r.mode == "sync" && r.pending == "" && v.Command != nil && (r.hub || !wasConnected || v.Command.Actor == "phone-main" ||
			v.NativeFM() && !a.pl.Loading() && (a.pl.RoomRadio() || a.pl.Current() != nil && a.pl.Current().ID == v.Command.Song)) {
			fresh := !wasConnected || r.hubForce
			r.hubForce = false
			a.connectFollow(*v.Command, fresh)
		} else if !wasConnected && r.mode == "phone" {
			a.connectNoteLocal()
		}
		a.connectSyncRadioQueue()
	case "NIM_EVENT":
		var v struct {
			Song, Former, Playing, Type, Actor         string
			Progress, ClientSeq, ServerSeq, ReceivedAt int64
		}
		if json.Unmarshal(e.Data, &v) != nil || v.Song == "" || !r.snap.RoomPresent || v.Actor == "unknown" {
			return
		}
		p := connect.Playback{Song: v.Song, Former: v.Former, Playing: v.Playing == "PLAY", Type: v.Type, Actor: v.Actor, Progress: v.Progress, ClientSeq: v.ClientSeq, ServerSeq: v.ServerSeq, ObservedAt: v.ReceivedAt}
		if old := r.snap.Command; old != nil && p.ServerSeq <= old.ServerSeq {
			return
		}
		r.snap.Command = &p
		if r.mode == "sync" && r.pending == "" && r.snap.Connected() && (r.hub || p.Actor == "phone-main") {
			if r.syncLead {
				a.connectLeadObserve(&p)
			} else {
				a.connectFollow(p, false)
			}
		}
	case "CONFIRMED":
		var v struct {
			ID int
			connect.Playback
		}
		if json.Unmarshal(e.Data, &v) != nil || v.ID != r.request {
			return
		}
		if r.pending == "local-pause" && r.handoff != nil && v.Type == "PAUSE" && v.Song == r.handoff.song {
			if a.pl.Choice() != r.handoff.choice {
				a.connectFail("本机曲目已变化，请重试切换")
				return
			}
			r.handoff = nil
			r.pending, r.mode, r.status = "", "local", "已切换到本机"
			a.connectSaveMode()
			a.connectResetLead()
			r.applying = true
			a.pl.SetPlayingAt(time.Duration(max(0, v.Progress))*time.Millisecond, true)
			r.applying = false
			a.connectRememberLocal()
		} else if r.pending == "command" || r.pending == "takeover" {
			if r.pending == "takeover" {
				r.mode = "local"
				a.connectSaveMode()
				a.connectResetLead()
			}
			r.pending, r.status = "", "实时指令已确认"
			if r.mode == "sync" && r.syncLead && v.Song != "" {
				a.connectResetLead()
				if r.snap.Command == nil || v.ServerSeq >= r.snap.Command.ServerSeq {
					r.snap.Command = &v.Playback
					a.connectFollow(v.Playback, true)
				}
			}
			a.connectNoteLocal()
		}
	case "TRANSFERRED":
		var v struct {
			ID int
			connect.Playback
		}
		if json.Unmarshal(e.Data, &v) != nil || v.ID != r.request {
			return
		}
		switch r.pending {
		case "phone":
			local := a.togetherLocal()
			if a.pl.Choice() != r.choice || localKey(local) != r.transferFrom.list ||
				local.Playing != r.transferFrom.playing {
				a.connectFail("本机曲目已变化，请重新选择播放设备")
				return
			}
			r.pending, r.mode, r.status = "", "phone", "手机播放指令已确认"
			a.connectSaveMode()
			a.connectResetLead()
			r.applying = true
			a.pl.SetPlaying(false)
			r.applying = false
		case "sync-transfer":
			r.pending, r.status = "", "同步指令已确认"
			if v.Song != "" && (r.snap.Command == nil || v.ServerSeq >= r.snap.Command.ServerSeq) {
				r.snap.Command = &v.Playback
			}
			if r.hub {
				// The acknowledgement precedes the hub's authoritative queue
				// snapshot. Do not publish or seek against the previous list.
				a.connectRememberLocal()
				return
			}
			a.connectNoteLocal()
			if r.pending == "" && r.snap.NativeFM() && r.snap.Command != nil {
				a.connectFollow(*r.snap.Command, true)
			}
		case "hub-join-cloudy":
			r.pending, r.status = "", "本机播放已同步到三端"
			if v.Song != "" && (r.snap.Command == nil || v.ServerSeq >= r.snap.Command.ServerSeq) {
				r.snap.Command = &v.Playback
			}
			r.hubForce = true
		case "sync-publish":
			r.pending, r.status = "", "同步播放 · 本机主控"
			if v.Song != "" && (r.snap.Command == nil || v.ServerSeq >= r.snap.Command.ServerSeq) {
				r.snap.Command = &v.Playback
			}
			r.lastApplied = max(r.lastApplied, v.ServerSeq)
			a.connectNoteLocal()
			a.connectLeadObserve(r.snap.Command)
		}
	case "QUEUE_SYNCED":
		var v struct {
			ID      int
			Applied bool
		}
		if json.Unmarshal(e.Data, &v) != nil || v.ID != r.request || r.pending != "sync-radio-queue" {
			return
		}
		r.pending, r.status = "", "同步播放"
		if v.Applied {
			r.radioRetryAt = time.Time{}
		}
		local := a.togetherLocal()
		if r.mode == "sync" && r.snap.Command != nil && r.snap.Command.Actor == "phone-main" && r.snap.Command.ServerSeq > r.lastApplied &&
			local.Song == r.local.song && local.Playing == r.local.playing && abs64((local.Position-r.local.posAt(time.Now())).Milliseconds()) <= 2000 {
			a.connectFollow(*r.snap.Command, false)
		} else {
			a.connectNoteLocal()
		}
		a.connectSyncRadioQueue()
	case "ROOM_ENDED":
		var v struct{ Recovering bool }
		_ = json.Unmarshal(e.Data, &v)
		if r.hub {
			r.snap, r.lastApplied = connect.Snapshot{}, 0
			r.hubStartFromCloudy = false
			a.connectFail("手机房间暂不可用，中枢等待恢复")
			a.connectResetLead()
			a.connectScheduleDiscovery()
			return
		}
		if r.restoring {
			a.connectRestoreFailed("手机房间暂不可用，请重新连接小号")
			return
		}
		if !v.Recovering && r.main != "" && !isolatedProfile {
			_ = connectSecrets.Delete(a.connectPreferenceKey())
		}
		r.snap, r.lastApplied = connect.Snapshot{}, 0
		if r.mode == "sync" && a.pl.Playing() {
			a.pl.ResumeRadioFeed()
		}
		if v.Recovering && r.mode == "sync" {
			a.connectFail("手机房间暂不可用，本机继续播放并等待恢复")
			a.connectTakeLead()
		} else {
			a.connectFail("手机房间已结束，请重新连接")
			r.mode = ""
			a.connectResetLead()
			if v.Recovering && r.client != nil {
				_ = r.client.Send(map[string]any{"action": "cancel-recovery"})
			}
		}
		a.connectScheduleDiscovery()
	case "ACTION_ERROR", "PROBE_ERROR":
		var v struct {
			ID      int
			Message string
		}
		if json.Unmarshal(e.Data, &v) == nil && (e.Kind == "PROBE_ERROR" || (v.ID == r.request && r.pending != "") || r.hub && r.pending == "login") {
			if r.restoring {
				a.connectRestoreFailed(v.Message)
				return
			}
			publishing := r.pending == "sync-publish"
			radioQueue := r.pending == "sync-radio-queue"
			hubJoin := r.hub && r.pending == "hub-join-cloudy"
			if r.hub && r.pending == "join" {
				r.hubStartFromCloudy = false
			}
			a.connectFail(v.Message)
			if hubJoin {
				r.mode = ""
				a.connectHubDetach()
			}
			if r.hub {
				r.hubForce = true
			}
			r.code = nil
			if publishing && r.syncLead {
				r.syncDirty = true
				r.syncRetryAt = time.Now().Add(5 * time.Second)
				r.status = "本机继续播放，等待手机同步"
			}
			if radioQueue {
				r.radioRetryAt = time.Now().Add(5 * time.Second)
			}
		}
	case "POLL_ERROR":
		a.connectInterrupted()
	case "EXIT":
		if r.restoring {
			a.connectRestoreFailed("控制进程已退出，请重新连接小号")
			return
		}
		a.connectFail("控制进程已退出，可重新连接")
		r.client, r.snap, r.mode, r.lastApplied, r.code = nil, connect.Snapshot{}, "", 0, nil
		if a.pl.Playing() {
			a.pl.ResumeRadioFeed()
		}
		r.name = ""
		r.controller = ""
		a.connectStopDiscovery()
		a.connectResetLead()
	}
}

func (a *app) connectInterrupted() {
	a.connect.snap.NIMConnected = false
	a.connectConnectionLost()
}

func (a *app) connectConnectionLost() {
	r := &a.connect
	if r.hub {
		r.status = "手机连接暂时中断，中枢正在恢复"
		return
	}
	if r.pending == "local-load" {
		a.connectFail("实时连接中断，切换已取消")
		return
	}
	if r.pending == "" || r.pending == "join" {
		r.status = "连接暂时中断，正在重试"
	}
	if r.syncLead {
		r.syncDirty = true
	}
	if r.mode == "sync" && a.pl.Playing() {
		a.pl.ResumeRadioFeed()
	}
}

func (a *app) connectJoin() {
	r := &a.connect
	link := strings.TrimSpace(r.link)
	if r.client == nil || r.name == "" || r.pending != "" || a.connectPhoneRoom() || link == "" || a.inTogether() || a.together.busy != "" {
		return
	}
	r.status = "正在加入手机房间…"
	if r.hub {
		if !a.connectHubEnable() {
			return
		}
		r.hubStartFromCloudy = a.pl.Current() != nil
	}
	if !a.connectSend("join", map[string]any{"action": "join", "link": link}) {
		r.hubStartFromCloudy = false
	}
}

func (a *app) connectLeave() {
	if (a.connect.snap.RoomPresent || a.connect.mode == "sync") && a.connect.pending == "" {
		a.connect.skippedRoom = a.connect.lastRoom
		a.connect.status = "正在结束设备连接…"
		a.connectSend("leave", map[string]any{"action": "leave"})
	}
}

func connectProgress(p connect.Playback) int64 {
	progress := max(0, p.Progress)
	if !p.Playing || p.ObservedAt <= 0 {
		return progress
	}
	return progress + max(int64(0), time.Now().UnixMilli()-p.ObservedAt)
}

func (a *app) connectFollow(p connect.Playback, fresh bool) {
	r := &a.connect
	radioIndex := a.connectRadioIndex(p.Song)
	if r.snap.NativeFM() {
		if r.clearNativeFM {
			return
		}
		if !slices.Contains(r.snap.Queue, p.Song) {
			return
		}
		if a.pl.WaitingForRadio() && !a.pl.RoomRadio() && a.pl.Current() != nil && a.pl.Current().ID == p.Song {
			// Allow an in-flight local fallback to complete rather than
			// canceling it while the phone still reports the ended song.
			return
		}
		a.connectUseRoomFM()
		// The room owns its expanding list. Load its new queue when it
		// differs, even if the song is already known to the local radio.
		radioIndex = -1
	}
	if radioIndex < 0 && !slices.Contains(r.snap.Queue, p.Song) {
		return
	}
	if radioIndex >= 0 {
		defer a.connectSyncRadioQueue()
		cur := a.pl.Current()
		if p.Type == music.RoomNext && p.Playing && p.ServerSeq > r.lastApplied && cur != nil && p.Former == cur.ID && a.pl.NextIndex() != radioIndex {
			// A phone with an older radio list can wrap to its first song.
			// A Next command still means the next local recommendation.
			r.lastApplied = p.ServerSeq
			a.connectTakeLead()
			a.pl.Next()
			return
		}
	}
	room := together.Local{Queue: r.snap.Queue, Mode: r.snap.Mode}
	if room.Mode == "" {
		room.Mode = music.RoomOrderLoop
	}
	if room.Mode == music.RoomRandom {
		room.Shuffled = r.snap.Random
	}
	matches := localKey(a.togetherLocal()) == localKey(room)
	if cur := a.pl.Current(); cur != nil && cur.Ref() == (music.Ref{Source: music.NetEase, ID: p.Song}) && (matches || radioIndex >= 0) {
		pos := connectProgress(p)
		drift := abs64(a.pl.Position().Milliseconds()-pos) > 1400
		if !fresh && p.ServerSeq <= r.lastApplied {
			// A repeated heartbeat can correct drift, but cannot replay an
			// old command after the local player reached the song's end.
			if p.Playing && a.pl.Playing() && !a.pl.Loading() && drift {
				r.applying = true
				a.pl.Seek(time.Duration(pos) * time.Millisecond)
				r.applying = false
				a.connectRememberLocal()
			}
			return
		}
		r.loadGen++
		r.loadSong, r.loadQueue = "", nil
		r.lastApplied = p.ServerSeq
		r.applying = true
		// The controller also reports progress to confirm Cloudy's own
		// transfers. A native FM acknowledgement is not a remote seek.
		explicitSeek := p.Type == "PROGRESS" && (!r.snap.NativeFM() || p.Actor == "phone-main")
		if explicitSeek || drift || p.Playing && !a.pl.Playing() {
			a.pl.SetPlayingAt(time.Duration(pos)*time.Millisecond, p.Playing)
		} else {
			a.pl.SetPlaying(p.Playing)
		}
		r.applying = false
		r.status = "同步播放"
		a.connectRememberLocal()
		return
	}
	if radioIndex >= 0 {
		// A shared room reports a finite playlist. Moving to another song
		// that Cloudy already queued for the radio must keep its live feed.
		if !fresh && p.ServerSeq <= r.lastApplied {
			return
		}
		r.loadGen++
		r.loadSong, r.loadQueue = "", nil
		r.lastApplied = p.ServerSeq
		r.applying, r.syncTarget = true, p.Song
		a.pl.Go(radioIndex, time.Duration(connectProgress(p))*time.Millisecond, p.Playing)
		r.applying = false
		r.syncChoice = a.pl.Choice()
		if !a.pl.Loading() {
			r.syncTarget = ""
		}
		r.status = "同步播放"
		a.connectRememberLocal()
		return
	}
	if r.loadSong != p.Song || !slices.Equal(r.loadQueue, r.snap.Queue) {
		a.connectLoad(p, "sync")
	}
}

func (a *app) connectRadioIndex(song string) int {
	if a.pl.Radio() == "" {
		return -1
	}
	return slices.IndexFunc(a.pl.Queue(), func(t music.Track) bool {
		return t.Ref() == (music.Ref{Source: music.NetEase, ID: song})
	})
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

func (a *app) connectLoad(p connect.Playback, purpose string) {
	r := &a.connect
	r.loadGen++
	gen, load := r.gen, r.loadGen
	ids := slices.Clone(r.snap.Queue)
	if len(ids) == 0 {
		ids = []string{p.Song}
	}
	r.loadSong, r.loadQueue = p.Song, ids
	go func() {
		tracks, err := sourceDetails(music.NetEase, ids)
		a.post(func() {
			if a.connect.gen == gen && a.connect.loadGen == load {
				a.connectLoaded(p.Song, ids, tracks, purpose, err)
			}
		})
	}()
}

func (a *app) connectLoaded(song string, ids []string, tracks []music.Track, purpose string, err error) {
	r := &a.connect
	r.loadSong, r.loadQueue = "", nil
	if r.snap.Command == nil || r.snap.Command.Song != song || !r.snap.Connected() ||
		(len(r.snap.Queue) != 0 && !slices.Equal(ids, r.snap.Queue)) {
		if purpose == "local" {
			a.connectFail("手机播放状态已变化，请重试切换")
		}
		return
	}
	if err != nil {
		a.connectFail("无法加载手机播放队列")
		return
	}
	byID := make(map[string]music.Track, len(tracks))
	for _, t := range tracks {
		byID[t.ID] = t
	}
	ordered := make([]music.Track, 0, len(ids))
	for _, id := range ids {
		t, ok := byID[id]
		if !ok {
			a.connectFail("手机队列中的歌曲在本机不可用")
			return
		}
		ordered = append(ordered, t)
	}
	p := *r.snap.Command
	if purpose == "local" && r.pending == "local-load" {
		if a.pl.Choice() != r.choice {
			a.connectFail("本机曲目已变化，请重试切换")
			return
		}
		prev, hadSession := a.pl.Session()
		r.handoff = &connectHandoff{song: song, previous: prev, hadSession: hadSession, wasPlaying: a.pl.Playing()}
		p.Playing = false
		a.connectApply(ordered, p, true)
		r.handoff.choice = a.pl.Choice()
		a.connectLocalReady()
	} else if purpose == "sync" && r.mode == "sync" && r.pending == "" {
		// Native FM may prepend a whole batch after a controller command.
		// Keep the playing decoder and position unless the phone actually
		// sought, or the playback is far enough apart to need correction.
		exact := !r.snap.NativeFM() || (p.Type == "PROGRESS" && p.Actor == "phone-main" && p.ServerSeq > r.lastApplied)
		r.lastApplied = p.ServerSeq
		r.syncTarget = p.Song
		a.connectApply(ordered, p, exact)
		r.syncChoice = a.pl.Choice()
		if !a.pl.Loading() {
			r.syncTarget = ""
		}
		r.status = "同步播放"
	}
}

func (a *app) connectLocalReady() {
	r := &a.connect
	h := r.handoff
	if h == nil || r.pending != "local-load" || a.pl.Loading() {
		return
	}
	cur := a.pl.Current()
	if a.pl.Choice() != h.choice {
		a.connectFail("本机曲目已变化，请重试切换")
		return
	}
	if cur == nil || cur.Ref() != (music.Ref{Source: music.NetEase, ID: h.song}) || a.pl.Err() != "" {
		a.connectFail("本机无法准备这首歌，手机保持当前播放状态")
		return
	}
	if !r.snap.Connected() || r.snap.Command == nil || r.snap.Command.Song != h.song {
		a.connectFail("手机播放状态已变化，请重试切换")
		return
	}
	if !r.snap.Command.Playing {
		r.handoff = nil
		r.pending, r.mode, r.status = "", "local", "已接续到本机（暂停）"
		a.connectSaveMode()
		a.connectResetLead()
		return
	}
	a.connectSend("local-pause", map[string]any{"action": "pause", "song": h.song})
}

func (a *app) connectApply(tracks []music.Track, p connect.Playback, exact bool) {
	r := &a.connect
	start := slices.IndexFunc(tracks, func(t music.Track) bool { return t.ID == p.Song })
	if start < 0 {
		return
	}
	// The protocol identifies the song, not which copy it is. Keep the
	// current occurrence when it is still in that slot in the shared queue.
	playOrder, at := a.pl.PlayOrder()
	if at >= 0 && at < len(playOrder) {
		i := playOrder[at]
		if i >= 0 && i < len(tracks) && tracks[i].ID == p.Song {
			start = i
		}
	}
	var order []int
	if r.snap.Mode == music.RoomRandom {
		indices := make(map[string][]int)
		for i, t := range tracks {
			indices[t.ID] = append(indices[t.ID], i)
		}
		for _, id := range r.snap.Random {
			if positions := indices[id]; len(positions) > 0 {
				order = append(order, positions[0])
				indices[id] = positions[1:]
			}
		}
	}
	pos := time.Duration(connectProgress(p)) * time.Millisecond
	cur := a.pl.Current()
	same := cur != nil && cur.Ref() == tracks[start].Ref()
	r.applying = true
	if r.snap.NativeFM() {
		a.connectUseRoomFM()
		a.pl.ShareRoomRadio(tracks, order, playerMode(r.snap.Mode), start, pos, p.Playing)
	} else if radioIndex := a.connectRadioIndex(p.Song); radioIndex >= 0 {
		if !same {
			a.pl.Go(radioIndex, pos, p.Playing)
		}
	} else {
		a.pl.Share(tracks, order, playerMode(r.snap.Mode), start, pos, p.Playing)
	}
	if same {
		drift := abs64(a.pl.Position().Milliseconds()-pos.Milliseconds()) > 1400
		if exact || drift || p.Playing && !a.pl.Playing() {
			a.pl.SetPlayingAt(pos, p.Playing)
		} else {
			a.pl.SetPlaying(p.Playing)
		}
	}
	r.applying = false
	a.connectRememberLocal()
}

func (a *app) connectTransfer() map[string]any {
	s, ok := a.pl.Session()
	if !ok || len(s.Queue) == 0 {
		return nil
	}
	if len(s.Queue) > 500 {
		if s.Radio == "" {
			return nil
		}
		// The room accepts at most 500 tracks; keep the full radio history
		// locally and share a moving window around the current song.
		start := min(max(0, s.At-100), len(s.Order)-500)
		window := make([]music.Track, 0, 500)
		for _, i := range s.Order[start : start+500] {
			window = append(window, s.Queue[i])
		}
		s.Queue, s.Order = window, make([]int, len(window))
		for i := range s.Order {
			s.Order[i] = i
		}
	}
	q := make([]string, 0, len(s.Queue))
	seen := make(map[string]bool, len(s.Queue))
	for _, t := range s.Queue {
		if !shareable(&t) || seen[t.ID] {
			return nil
		}
		seen[t.ID] = true
		q = append(q, t.ID)
	}
	order := make([]string, 0, len(q))
	for _, i := range s.Order {
		if i >= 0 && i < len(q) {
			order = append(order, q[i])
		}
	}
	return map[string]any{"action": "transfer", "queue": q, "random": order, "mode": togetherMode(a.pl.Mode()), "song": a.pl.Current().ID, "progress": s.Position, "playing": a.pl.Playing()}
}

// Extend the room's finite list when the local radio refills, independently
// of playback commands. A phone that selected another song is reconciled
// first rather than having its playback overwritten by the list update.
func (a *app) connectSyncRadioQueue() {
	r := &a.connect
	if r.snap.NativeFM() && a.pl.RoomRadio() {
		return
	}
	if r.mode != "sync" || r.syncLead || !a.connectReady() || a.pl.Loading() || a.pl.WaitingForRadio() || a.pl.Radio() == "" ||
		time.Now().Before(r.radioRetryAt) || a.pl.Current() == nil || r.snap.Command.Song != a.pl.Current().ID {
		return
	}
	v := a.connectTransfer()
	if v == nil {
		return
	}
	mode := v["mode"].(string)
	matches := slices.Equal(v["queue"].([]string), r.snap.Queue) && mode == r.snap.Mode &&
		(mode != music.RoomRandom || slices.Equal(v["random"].([]string), r.snap.Random))
	if matches && r.snap.ControllerVersion > 0 && !r.snap.ControllerVersionPending && !a.connectWantsNativeFM() {
		return
	}
	v["action"] = "queue"
	v["repairVersion"] = matches
	// The server may announce the updated queue only on a later poll.
	r.radioRetryAt = time.Now().Add(3 * time.Second)
	a.connectSend("sync-radio-queue", v)
}

func (a *app) connectReady() bool {
	r := &a.connect
	return r.snap.Connected() && r.pending == "" && r.snap.Command != nil && !a.inTogether()
}

func (a *app) connectSwitch(mode string) {
	r := &a.connect
	if r.hub {
		return
	}
	if !a.connectReady() || mode == r.mode {
		return
	}
	r.endWait = nil
	r.loadGen++
	r.loadSong, r.loadQueue = "", nil
	r.syncTarget = ""
	switch mode {
	case "local":
		r.pending, r.status = "local-load", "正在准备本机播放…"
		r.choice = a.pl.Choice()
		a.connectLoad(*r.snap.Command, "local")
	case "phone":
		v := a.connectTransfer()
		if v == nil {
			a.connectFail("请使用无重复歌曲的网易云队列（1–500 首）")
			return
		}
		r.status, r.choice = "正在切换到手机…", a.pl.Choice()
		local := a.togetherLocal()
		r.transferFrom = togetherTold{list: localKey(local), playing: local.Playing}
		a.connectSend("phone", v)
	case "sync":
		localFM := r.mode != "phone" && isPersonalFM(a.pl.Radio()) && a.pl.Playing()
		a.connectResetLead()
		r.mode, r.status = "sync", "正在同步手机播放队列…"
		a.connectSaveMode()
		if localFM && a.connectWantsNativeFM() {
			if v := a.connectTransfer(); v != nil {
				a.connectRememberLocal()
				a.connectSend("sync-transfer", v)
				return
			}
		}
		a.connectFollow(*r.snap.Command, true)
	}
}

func (a *app) connectPhoneAction(action string) {
	r := &a.connect
	if !a.connectReady() {
		return
	}
	v := map[string]any{"action": action}
	if action == "next" {
		q := r.snap.Queue
		if r.snap.Mode == music.RoomRandom && len(r.snap.Random) > 0 {
			q = r.snap.Random
		}
		i := slices.Index(q, r.snap.Command.Song)
		if i < 0 {
			return
		}
		v["action"], v["song"] = "goto", q[(i+1)%len(q)]
	}
	a.connectSend("command", v)
}

func (a *app) connectRememberLocal() {
	l := a.togetherLocal()
	a.connect.local = togetherTold{song: l.Song, playing: l.Playing, pos: l.Position, at: time.Now(), list: localKey(l)}
}

func (a *app) connectResetLead() {
	r := &a.connect
	r.syncLead, r.syncDirty = false, false
	r.syncRetryAt = time.Time{}
}

func (a *app) connectTakeLead() {
	r := &a.connect
	if r.hub {
		return
	}
	if !r.syncLead {
		r.loadGen++
		r.loadSong, r.loadQueue, r.syncTarget = "", nil, ""
	}
	r.syncLead, r.syncDirty = true, true
	r.status = "同步播放 · 本机主控，等待手机同步"
}

// Publishing needs the controller and its room, even when the phone is not
// currently present. The latest local state survives a failed publication.
func (a *app) connectPublishLocal() {
	r := &a.connect
	if r.mode != "sync" || !r.syncLead || !r.syncDirty || r.pending != "" ||
		!r.snap.RoomPresent || !r.snap.ControllerPresent || !r.snap.NIMConnected ||
		a.inTogether() || a.pl.Loading() || a.pl.WaitingForRadio() || time.Now().Before(r.syncRetryAt) {
		return
	}
	v := a.connectTransfer()
	if v == nil {
		r.status = "本机队列暂时无法同步，继续本机播放"
		r.syncRetryAt = time.Now().Add(5 * time.Second)
		return
	}
	v["observedAt"] = time.Now().UnixMilli()
	v["duration"] = a.pl.Duration().Milliseconds()
	r.syncDirty = false
	a.connectRememberLocal()
	if !a.connectSend("sync-publish", v) {
		r.syncDirty = true
		r.syncRetryAt = time.Now().Add(5 * time.Second)
	}
}

// Do not rewind to an old phone track when its app reopens. Once the phone
// reports the current local song and position, normal two-way following resumes.
func (a *app) connectLeadObserve(p *connect.Playback) {
	r := &a.connect
	if !r.syncLead || r.pending != "" {
		return
	}
	if r.syncDirty {
		a.connectPublishLocal()
		return
	}
	if p == nil || p.Actor != "phone-main" || p.ServerSeq <= r.lastApplied || a.pl.Loading() {
		return
	}
	l := a.togetherLocal()
	matched := l.Song == p.Song && abs64(l.Position.Milliseconds()-connectProgress(*p)) <= 2500
	advancedFromCurrent := (p.Type == music.RoomGoto || p.Type == music.RoomNext) && p.Former == l.Song && (slices.Contains(r.snap.Queue, p.Song) || a.connectRadioIndex(p.Song) >= 0)
	if l.Song != "" && (matched || advancedFromCurrent) {
		a.connectResetLead()
		a.connectFollow(*p, true)
		return
	}
	r.syncDirty = true
	a.connectPublishLocal()
}

func connectLocalChanged(l together.Local, old togetherTold) bool {
	return l.Song != old.song || localKey(l) != old.list || l.Playing != old.playing ||
		abs64((l.Position-old.posAt(time.Now())).Milliseconds()) > 2000
}

// A synchronised player normally waits for the phone to advance. When the
// phone app is closed it can leave the room connected without doing so.
func (a *app) connectHoldAfterSong() bool {
	r := &a.connect
	if r.hub && r.mode == "sync" {
		if !r.snap.RoomPresent {
			return false
		}
		if cur := a.pl.Current(); r.client != nil && r.snap.Command != nil && cur != nil && cur.ID == r.snap.Command.Song {
			_ = r.client.Send(map[string]any{"action": "ended", "hubRoom": r.snap.RoomID, "hubSong": cur.ID, "hubSeq": r.snap.Command.ServerSeq})
		}
		r.holdingEnd = true
		return true
	}
	if r.mode != "sync" || r.syncLead {
		return false
	}
	if !r.snap.Connected() || r.snap.Command == nil || a.pl.Current() == nil {
		a.connectTakeLead()
		return false
	}
	if a.pl.Radio() != "" {
		next := a.pl.NextIndex()
		if next < 0 || !slices.Contains(r.snap.Queue, a.pl.Queue()[next].ID) {
			// The phone's finite list would wrap here. Let the radio obtain
			// its next recommendation and send that when it is ready.
			a.connectTakeLead()
			return false
		}
	}
	wait := &connectEndWait{
		song: a.pl.Current().Ref(), choice: a.pl.Choice(),
		position: a.pl.Position(), sequence: r.snap.Command.ServerSeq,
	}
	r.holdingEnd, r.endWait = true, wait
	time.AfterFunc(connectEndGrace, func() { a.post(func() { a.connectEndTimeout(wait) }) })
	return true
}

func (a *app) connectEndTimeout(wait *connectEndWait) {
	r := &a.connect
	if r.endWait != wait {
		return
	}
	r.endWait = nil
	cur := a.pl.Current()
	if cur == nil || cur.Ref() != wait.song || a.pl.Choice() != wait.choice ||
		a.pl.Playing() || a.pl.Loading() || abs64((a.pl.Position()-wait.position).Milliseconds()) > 250 {
		return
	}
	if r.mode != "sync" && r.mode != "" {
		return
	}
	if p := r.snap.Command; r.snap.Connected() && p != nil &&
		(p.Song != wait.song.ID || (p.ServerSeq > wait.sequence && !p.Playing)) {
		// The phone advanced or explicitly paused while we were waiting.
		return
	}
	if r.mode == "sync" {
		a.connectTakeLead()
	}
	a.pl.ContinueAfterHold()
}

func (a *app) connectNoteLocal() {
	r := &a.connect
	if r.applying {
		return
	}
	if r.holdingEnd {
		r.holdingEnd = false
		a.connectRememberLocal()
		return
	}
	if r.pending == "local-load" {
		a.connectLocalReady()
		return
	}
	if r.hub && (r.mode != "sync" || !r.snap.Connected() || r.snap.Command == nil) {
		return
	}
	if r.mode == "sync" && !a.pl.Loading() && r.syncTarget == "" {
		l := a.togetherLocal()
		changed := l.Song != "" && connectLocalChanged(l, r.local)
		if !r.syncLead && !r.snap.Connected() && r.local.song != "" && changed {
			a.connectTakeLead()
		}
		if r.syncLead {
			if changed {
				r.syncDirty = true
				a.connectRememberLocal()
			}
			a.connectPublishLocal()
			return
		}
	}
	if !a.connectReady() || a.pl.Loading() {
		return
	}
	if r.syncTarget != "" {
		target := r.syncTarget
		r.syncTarget = ""
		if a.pl.Choice() == r.syncChoice {
			cur := a.pl.Current()
			if cur == nil || cur.ID != target || a.pl.Err() != "" {
				r.mode, r.status = "local", "本机无法播放手机曲目，已停止同步"
				a.connectHubDetach()
				a.connectSaveMode()
			}
			a.connectRememberLocal()
			a.connectSyncRadioQueue()
			return
		}
	}
	if r.mode == "phone" && a.pl.Playing() {
		r.status = "正在接回本机…"
		a.connectSend("takeover", map[string]any{"action": "pause"})
		return
	}
	if r.mode != "sync" {
		return
	}
	l := a.togetherLocal()
	if l.Song == "" {
		return
	}
	old := r.local
	a.connectRememberLocal()
	if a.pl.Radio() != "" && l.Song == old.song && localKey(l) != old.list && l.Playing == old.playing &&
		abs64((l.Position-old.posAt(time.Now())).Milliseconds()) <= 2000 && l.Song == r.snap.Command.Song {
		if a.pl.RoomRadio() && r.snap.NativeFM() && a.connectWantsNativeFM() {
			if v := a.connectTransfer(); v != nil {
				v["action"], v["nativeForceList"] = "queue", true
				a.connectSend("sync-radio-queue", v)
			}
			return
		}
		a.connectSyncRadioQueue()
		return
	}
	if l.Song != old.song || localKey(l) != old.list {
		if v := a.connectTransfer(); v != nil {
			a.connectSend("sync-transfer", v)
		} else {
			r.mode, r.status = "local", "当前队列无法同步，已回到本机播放"
			a.connectHubDetach()
			a.connectSaveMode()
		}
		return
	}
	if l.Playing != old.playing {
		action := "pause"
		if l.Playing {
			action = "play"
		}
		a.connectPhoneAction(action)
		return
	}
	if l.Playing && old.song != "" && abs64((l.Position-old.posAt(time.Now())).Milliseconds()) > 2000 {
		a.connectSend("command", map[string]any{"action": "seek", "ms": l.Position.Milliseconds()})
	}
}
