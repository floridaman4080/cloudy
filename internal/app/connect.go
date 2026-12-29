package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/nya-owo/cloudy/internal/connect"
	"github.com/nya-owo/cloudy/internal/music"
	"rsc.io/qr"
)

type connectState struct {
	open                                    bool
	client                                  *connect.Client
	gen                                     int
	main, name, link, status, mode, pending string
	code                                    *qr.Code
	snap                                    connect.Snapshot
	applying, natural                       bool
	loadGen                                 int
	lastApplied                             int64
	local                                   togetherTold
	prepared                                []music.Track
	resume                                  bool
	choice                                  int
}

func (a *app) connectKey() string { return "cloudy/connect/controller/" + a.connect.main }

func (a *app) connectStart() {
	r := &a.connect
	if r.client != nil {
		return
	}
	if !connect.Available() {
		r.status = "此版本缺少 Windows x64 跨设备运行组件"
		return
	}
	if a.profile == nil || accountSource() != music.NetEase {
		r.status = "请先登录网易云主账号"
		return
	}
	if a.inTogether() {
		r.status = "请先退出普通一起听"
		return
	}
	r.main = a.profile.ID
	r.gen++
	gen := r.gen
	c, err := connect.Start(func(e connect.Event) {
		a.post(func() {
			if a.connect.gen == gen {
				a.connectEvent(e)
			}
		})
	})
	if err != nil {
		r.status = "无法启动跨设备控制进程"
		return
	}
	r.client = c
	r.status = "正在连接小号…"
	r.pending = "login"
	session, _ := (systemSecrets{}).Get(a.connectKey())
	if err = c.Send(map[string]any{"action": "login", "mainId": r.main, "session": string(session)}); err != nil {
		a.connectFail("无法启动小号登录")
	}
}

func (a *app) connectStop() {
	r := &a.connect
	c := r.client
	gen := r.gen + 1
	open := r.open
	*r = connectState{gen: gen, open: open}
	if c != nil {
		go c.Close()
	}
}

func (a *app) connectForget() {
	if a.connect.main != "" {
		_ = (systemSecrets{}).Delete(a.connectKey())
	}
	a.connectStop()
}

func (a *app) connectSend(v map[string]any) bool {
	if a.connect.client == nil {
		a.connectFail("控制进程未连接")
		return false
	}
	if err := a.connect.client.Send(v); err != nil {
		a.connectFail(err.Error())
		return false
	}
	return true
}

func (a *app) connectFail(message string) {
	r := &a.connect
	rollback := r.pending == "phone" && r.resume && a.pl.Choice() == r.choice
	r.pending = ""
	r.prepared = nil
	r.status = message
	r.resume = false
	if rollback {
		r.applying = true
		a.pl.SetPlaying(true)
		r.applying = false
	}
}

func (a *app) connectEvent(e connect.Event) {
	r := &a.connect
	switch e.Kind {
	case "QR":
		var v struct{ URL string }
		_ = json.Unmarshal(e.Data, &v)
		if v.URL != "" {
			r.code, _ = qr.Encode(v.URL, qr.Q)
			r.status = "使用独立网易云小号扫码登录"
		}
	case "SCANNED":
		r.status = "请在小号上确认登录"
	case "CONTROLLER_SIGNED_IN":
		var v struct{ Name, Session string }
		if json.Unmarshal(e.Data, &v) != nil {
			return
		}
		r.code = nil
		r.name = v.Name
		if r.name == "" {
			r.name = "控制账号"
		}
		r.pending = ""
		r.status = "小号已绑定，请粘贴手机一起听邀请"
		if v.Session != "" {
			if err := (systemSecrets{}).Set(a.connectKey(), []byte(v.Session)); err != nil {
				r.status = "小号已登录，本机凭据存储不可用，下次需重新扫码"
			}
		}
	case "NIM_CONNECTING":
		r.status = "正在连接实时消息…"
	case "NIM_STATUS":
		var v struct{ Connected bool }
		_ = json.Unmarshal(e.Data, &v)
		r.snap.NIMConnected = v.Connected
		if v.Connected {
			r.pending = ""
			r.status = "实时连接已建立"
		} else {
			r.status = "实时连接中断，正在重试"
		}
	case "HTTP_OBSERVED", "JOIN_RESULT":
		var v connect.Snapshot
		if json.Unmarshal(e.Data, &v) != nil {
			return
		}
		if v.Command != nil && r.snap.Command != nil && v.Command.ServerSeq < r.snap.Command.ServerSeq {
			v.Command = r.snap.Command
		}
		r.snap = v
		if v.Connected() && r.pending == "join" {
			r.pending = ""
			r.status = "手机已连接"
		}
		if r.mode == "sync" && v.Command != nil && v.Command.Actor == "phone-main" && v.Command.ServerSeq > r.lastApplied {
			a.connectFollow(*v.Command)
		}
	case "NIM_EVENT":
		var v struct {
			Song, Playing, Type, Actor                 string
			Progress, ClientSeq, ServerSeq, ReceivedAt int64
		}
		if json.Unmarshal(e.Data, &v) != nil {
			return
		}
		p := connect.Playback{Song: v.Song, Playing: v.Playing == "PLAY", Type: v.Type, Actor: v.Actor, Progress: v.Progress, ClientSeq: v.ClientSeq, ServerSeq: v.ServerSeq, ObservedAt: v.ReceivedAt}
		if r.snap.Command != nil && p.ServerSeq < r.snap.Command.ServerSeq {
			return
		}
		r.snap.Command = &p
		if r.mode == "sync" && p.Actor == "phone-main" {
			a.connectFollow(p)
		}
	case "CONFIRMED":
		var p connect.Playback
		_ = json.Unmarshal(e.Data, &p)
		if r.pending == "local" && p.Type == "PAUSE" && len(r.prepared) > 0 {
			p.Playing = r.resume
			r.mode = "local"
			r.pending = ""
			a.connectApply(r.prepared, p)
			r.prepared = nil
			r.status = "已切换到本机"
		} else if r.pending == "command" {
			r.pending = ""
			r.status = "实时指令已确认"
		}
	case "TRANSFERRED":
		if r.pending == "phone" {
			r.mode = "phone"
			r.status = "手机播放指令已同步"
		} else {
			r.status = "同步指令已确认"
		}
		r.pending = ""
		r.resume = false
	case "ROOM_ENDED":
		r.snap = connect.Snapshot{}
		r.mode = ""
		r.pending = ""
		r.status = "手机房间已结束，请重新连接"
	case "ACTION_ERROR", "PROBE_ERROR", "POLL_ERROR":
		var v struct{ Message string }
		_ = json.Unmarshal(e.Data, &v)
		if e.Kind == "POLL_ERROR" {
			r.snap.NIMConnected = false
			r.status = "连接暂时中断，正在重试"
		} else {
			a.connectFail(v.Message)
		}
	case "EXIT":
		a.connectFail("控制进程已退出，可重新连接")
		r.client = nil
		r.snap = connect.Snapshot{}
		r.mode = ""
		r.code = nil
	}
}

func (a *app) connectJoin() {
	r := &a.connect
	if r.client == nil || r.name == "" || r.pending != "" {
		return
	}
	r.pending = "join"
	r.status = "正在加入手机房间…"
	a.connectSend(map[string]any{"action": "join", "link": r.link})
}

func connectProgress(p connect.Playback) int64 {
	if !p.Playing || p.ObservedAt <= 0 {
		return p.Progress
	}
	return p.Progress + max(int64(0), time.Now().UnixMilli()-p.ObservedAt)
}

func (a *app) connectFollow(p connect.Playback) {
	r := &a.connect
	if p.ServerSeq <= r.lastApplied || p.Song == "" {
		return
	}
	// A new song may arrive before the HTTP playlist snapshot; wait until
	// its queue is known rather than treating the song as the whole queue.
	if !slices.Contains(r.snap.Queue, p.Song) {
		return
	}
	r.lastApplied = p.ServerSeq
	if cur := a.pl.Current(); cur != nil && cur.ID == p.Song && a.connectQueueMatches() {
		r.applying = true
		if p.Type == "PROGRESS" || abs64(a.pl.Position().Milliseconds()-connectProgress(p)) > 1400 {
			a.pl.Seek(time.Duration(connectProgress(p)) * time.Millisecond)
		}
		a.pl.SetPlaying(p.Playing)
		r.applying = false
		a.connectRememberLocal()
		return
	}
	a.connectLoad(p, "sync")
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

func (a *app) connectQueueMatches() bool {
	q := a.pl.Queue()
	ids := a.connect.snap.Queue
	if len(q) != len(ids) {
		return false
	}
	for i, t := range q {
		if t.ID != ids[i] || t.Source != music.NetEase {
			return false
		}
	}
	return true
}

func (a *app) connectLoad(p connect.Playback, purpose string) {
	r := &a.connect
	r.loadGen++
	gen, load := r.gen, r.loadGen
	ids := slices.Clone(r.snap.Queue)
	if len(ids) == 0 {
		ids = []string{p.Song}
	}
	go func() {
		tracks, err := sourceDetails(music.NetEase, ids)
		a.post(func() {
			r := &a.connect
			if r.gen != gen || r.loadGen != load {
				return
			}
			if err != nil {
				a.connectFail("无法加载手机播放队列")
				return
			}
			byID := map[string]music.Track{}
			for _, t := range tracks {
				byID[t.ID] = t
			}
			ordered := make([]music.Track, 0, len(ids))
			for _, id := range ids {
				if t, ok := byID[id]; ok {
					ordered = append(ordered, t)
				}
			}
			if _, ok := byID[p.Song]; !ok {
				a.connectFail("当前手机歌曲在本机不可用")
				return
			}
			if purpose == "local" {
				if r.snap.Command == nil || r.snap.Command.Song != p.Song {
					a.connectFail("手机曲目已变化，请重试切换")
					return
				}
				r.prepared = ordered
				r.resume = r.snap.Command.Playing
				if !r.resume {
					r.mode = "local"
					r.pending = ""
					a.connectApply(ordered, *r.snap.Command)
					r.prepared = nil
					r.status = "已接续到本机（暂停）"
					return
				}
				a.connectSend(map[string]any{"action": "pause"})
				return
			}
			if r.mode == "sync" {
				if r.snap.Command != nil && r.snap.Command.Song == p.Song {
					p = *r.snap.Command
				}
				a.connectApply(ordered, p)
				r.status = "同步播放"
			}
		})
	}()
}

func (a *app) connectApply(tracks []music.Track, p connect.Playback) {
	r := &a.connect
	start := slices.IndexFunc(tracks, func(t music.Track) bool { return t.ID == p.Song })
	if start < 0 {
		a.connectFail("无法恢复手机当前曲目")
		return
	}
	order := []int{}
	for _, id := range r.snap.Random {
		if i := slices.IndexFunc(tracks, func(t music.Track) bool { return t.ID == id }); i >= 0 && !slices.Contains(order, i) {
			order = append(order, i)
		}
	}
	pos := time.Duration(connectProgress(p)) * time.Millisecond
	same := a.pl.Current() != nil && a.pl.Current().ID == p.Song
	r.applying = true
	a.pl.Share(tracks, order, playerMode(r.snap.Mode), start, pos, p.Playing)
	if same {
		a.pl.Seek(pos)
		a.pl.SetPlaying(p.Playing)
	}
	r.applying = false
	a.connectRememberLocal()
}

func (a *app) connectTransfer() map[string]any {
	s, ok := a.pl.Session()
	if !ok {
		return nil
	}
	q := []string{}
	for _, t := range s.Queue {
		if !shareable(&t) || slices.Contains(q, t.ID) {
			return nil
		}
		q = append(q, t.ID)
	}
	if len(q) > 500 || len(q) == 0 {
		return nil
	}
	order := []string{}
	for _, i := range s.Order {
		if i >= 0 && i < len(q) {
			order = append(order, q[i])
		}
	}
	return map[string]any{"action": "transfer", "queue": q, "random": order, "mode": togetherMode(a.pl.Mode()), "song": a.pl.Current().ID, "progress": s.Position, "playing": a.pl.Playing()}
}

func (a *app) connectSwitch(mode string) {
	r := &a.connect
	if !r.snap.Connected() || r.pending != "" || r.snap.Command == nil || a.inTogether() {
		return
	}
	switch mode {
	case "local":
		r.pending = "local"
		r.status = "正在准备手机播放队列…"
		a.connectLoad(*r.snap.Command, "local")
	case "phone":
		v := a.connectTransfer()
		if v == nil {
			a.connectFail("当前播放队列无法同步到手机")
			return
		}
		r.pending = "phone"
		r.status = "正在切换到手机…"
		r.resume = a.pl.Playing()
		r.choice = a.pl.Choice()
		r.applying = true
		a.pl.SetPlaying(false)
		r.applying = false
		a.connectSend(v)
	case "sync":
		r.mode = "sync"
		r.lastApplied = 0
		r.natural = false
		r.status = "正在同步手机播放队列…"
		a.connectFollow(*r.snap.Command)
	}
}

func (a *app) connectPhoneAction(action string) {
	if !a.connect.snap.Connected() || a.connect.pending != "" || a.connect.snap.Command == nil {
		return
	}
	v := map[string]any{"action": action}
	if action == "next" {
		q := a.connect.snap.Queue
		if a.connect.snap.Mode == "RANDOM" && len(a.connect.snap.Random) > 0 {
			q = a.connect.snap.Random
		}
		i := slices.Index(q, a.connect.snap.Command.Song)
		if len(q) == 0 || i < 0 {
			return
		}
		v["action"] = "goto"
		v["song"] = q[(i+1)%len(q)]
	}
	a.connect.pending = "command"
	a.connectSend(v)
}

func (a *app) connectRememberLocal() {
	l := a.togetherLocal()
	a.connect.local = togetherTold{song: l.Song, playing: l.Playing, pos: l.Position, at: time.Now(), list: localKey(l)}
}

func (a *app) connectNoteLocal() {
	r := &a.connect
	if r.applying || r.pending != "" || !r.snap.Connected() || a.pl.Loading() {
		return
	}
	if r.mode == "phone" && a.pl.Playing() {
		r.mode = "local"
		a.connectPhoneAction("pause")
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
	if r.natural && l.Song != old.song {
		r.natural = false
		r.applying = true
		a.pl.SetPlaying(false)
		r.applying = false
		return
	}
	r.natural = false
	if l.Song != old.song || localKey(l) != old.list {
		if v := a.connectTransfer(); v != nil {
			r.pending = "sync-transfer"
			a.connectSend(v)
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
		r.pending = "command"
		a.connectSend(map[string]any{"action": "seek", "ms": l.Position.Milliseconds()})
	}
}

func (a *app) connectTitle() string {
	r := &a.connect
	if r.snap.Command == nil {
		return "手机未连接"
	}
	return fmt.Sprintf("iPhone · %d 首 · %s", len(r.snap.Queue), fmt.Sprintf("%d:%02d", r.snap.Command.Progress/60000, r.snap.Command.Progress/1000%60))
}
