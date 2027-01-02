package connecthub

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nya-owo/cloudy/internal/connect"
	"golang.org/x/net/websocket"
)

type Controller interface {
	Send(any) error
	Close()
}
type Secrets interface {
	Get(string) ([]byte, error)
	Set(string, []byte) error
}
type StartController func(func(connect.Event)) (Controller, error)

const mainSecretKey = "cloudy/hub/main"
const primarySecretKey = "cloudy/hub/primary-key"

var numeric = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
var primaryKeyPattern = regexp.MustCompile(`^plugin:netease:[a-f0-9]{64}:cookies$`)

type peer struct {
	device   Device
	local    bool
	accepted bool
	sync     bool
	loginID  int
	out      chan wireEvent
	done     chan struct{}
	once     sync.Once
}

func (p *peer) close() { p.once.Do(func() { close(p.done) }) }

type operation struct {
	peer         *peer
	id, original int
	cmd          map[string]any
}

type ending struct {
	Room, Song string
	Seq        int64
	Started    time.Time
}

// Server is the only owner of the small-account sidecar. Every mutation and
// natural-end decision passes through one lock and a single outstanding RPC.
type Server struct {
	mu               sync.Mutex
	config           ServerConfig
	secrets          Secrets
	start            StartController
	controller       Controller
	gen, seq         int
	main, primaryKey string
	loginPending     bool
	identity, qr     *wireEvent
	lastIdentity     *wireEvent
	snap             connect.Snapshot
	fallback         *connect.Snapshot
	pending          *operation
	end              *ending
	peers            map[string]*peer
	closed           bool
	shutdown         chan struct{}
	shutdownOnce     sync.Once
	lastDiscovery    time.Time
	lastRecovery     time.Time
	restartAfter     time.Time
}

func NewServer(config ServerConfig, secrets Secrets, start StartController) (*Server, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	s := &Server{config: config, secrets: secrets, start: start, peers: make(map[string]*peer), shutdown: make(chan struct{})}
	if b, err := secrets.Get(mainSecretKey); err == nil && numeric.Match(b) {
		s.main = string(b)
	}
	if b, err := secrets.Get(primarySecretKey); err == nil && primaryKeyPattern.Match(b) {
		s.primaryKey = string(b)
	}
	return s, nil
}

func (s *Server) Restore() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.main != "" && s.controller == nil && !s.closed {
		s.startLogin(true)
	}
}

func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	s.gen++
	controller := s.controller
	s.controller = nil
	for _, p := range s.peers {
		p.close()
	}
	s.mu.Unlock()
	if controller != nil {
		controller.Close()
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() || s.authenticatedDevice(r).ID != "company" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		if flush, ok := w.(http.Flusher); ok {
			flush.Flush()
		}
		s.shutdownOnce.Do(func() { close(s.shutdown) })
	})
	mux.HandleFunc("/connect", func(w http.ResponseWriter, r *http.Request) {
		device := s.authenticatedDevice(r)
		if device.ID == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(host)
		server := websocket.Server{Handshake: func(_ *websocket.Config, r *http.Request) error {
			if r.Header.Get("Origin") != "http://cloudy.local/" {
				return errors.New("invalid origin")
			}
			return nil
		}, Handler: func(ws *websocket.Conn) { s.serve(ws, device, ip != nil && ip.IsLoopback()) }}
		server.ServeHTTP(w, r)
	})
	return mux
}

func (s *Server) authenticatedDevice(r *http.Request) Device {
	for _, d := range s.config.Devices {
		if d.ID == r.Header.Get("X-Cloudy-Device") && subtle.ConstantTimeCompare([]byte("Bearer "+d.Token), []byte(r.Header.Get("Authorization"))) == 1 {
			return d
		}
	}
	return Device{}
}

// ShutdownRequested is closed only by the authenticated local company client.
// It stops the process without ending the NetEase room.
func (s *Server) ShutdownRequested() <-chan struct{} { return s.shutdown }

func (s *Server) serve(ws *websocket.Conn, device Device, local bool) {
	ws.MaxPayloadBytes = frameLimit
	p := &peer{device: device, local: local, out: make(chan wireEvent, 64), done: make(chan struct{})}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if old := s.peers[device.ID]; old != nil {
		old.close()
	}
	s.peers[device.ID] = p
	s.mu.Unlock()
	defer func() {
		p.close()
		_ = ws.Close()
		s.mu.Lock()
		if s.peers[device.ID] == p {
			delete(s.peers, device.ID)
			s.status()
		}
		s.mu.Unlock()
	}()
	go func() {
		defer ws.Close()
		for {
			select {
			case <-p.done:
				return
			case e := <-p.out:
				_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if websocket.JSON.Send(ws, e) != nil {
					return
				}
			}
		}
	}()
	for {
		_ = ws.SetReadDeadline(time.Now().Add(25 * time.Second))
		var cmd map[string]any
		if websocket.JSON.Receive(ws, &cmd) != nil {
			return
		}
		s.mu.Lock()
		if s.peers[device.ID] != p || s.closed {
			s.mu.Unlock()
			return
		}
		s.handle(p, cmd)
		s.mu.Unlock()
	}
}

func (s *Server) send(p *peer, e wireEvent) {
	if p == nil {
		return
	}
	select {
	case <-p.done:
		return
	default:
	}
	select {
	case p.out <- e:
	default:
		p.close()
	}
}
func (s *Server) broadcast(e wireEvent) {
	for _, p := range s.peers {
		if p.accepted {
			s.send(p, e)
		}
	}
}
func (s *Server) status() {
	devices := make([]DeviceStatus, 0, len(s.config.Devices))
	for _, d := range s.config.Devices {
		p := s.peers[d.ID]
		devices = append(devices, DeviceStatus{ID: d.ID, Name: d.Name, Online: p != nil && p.accepted, Sync: p != nil && p.accepted && p.sync})
	}
	s.broadcast(event("HUB_STATUS", devices))
}
func (s *Server) sendSnapshot(p *peer) {
	if p == nil || !p.accepted {
		return
	}
	if current := s.sharedSnapshot(); current.RoomPresent {
		s.send(p, event("HTTP_OBSERVED", current))
	}
}
func (s *Server) broadcastSnapshot() {
	if current := s.sharedSnapshot(); current.RoomPresent {
		s.broadcast(event("HTTP_OBSERVED", current))
	}
}
func str(cmd map[string]any, k string) string     { v, _ := cmd[k].(string); return v }
func integer(cmd map[string]any, k string) int64  { v, _ := cmd[k].(float64); return int64(v) }
func boolValue(cmd map[string]any, k string) bool { v, _ := cmd[k].(bool); return v }

func (s *Server) failure(p *peer, id int, message string) {
	s.send(p, event("ACTION_ERROR", map[string]any{"id": id, "message": message}))
	s.sendSnapshot(p)
}

func (s *Server) handle(p *peer, cmd map[string]any) {
	action, id := str(cmd, "action"), int(integer(cmd, "id"))
	if action == "hub-ping" {
		s.send(p, event("HUB_PONG", nil))
		return
	}
	if action == "login" {
		s.login(p, cmd, id)
		return
	}
	if !p.accepted {
		s.failure(p, id, "请先登录中枢")
		return
	}
	if action == "hub-select" {
		p.sync = boolValue(cmd, "sync")
		s.status()
		s.sendSnapshot(p)
		return
	}
	if action == "ended" {
		if p.sync {
			s.ended(cmd)
		}
		return
	}
	if !p.sync {
		s.failure(p, id, "本机未加入同步播放")
		return
	}
	switch action {
	case "join", "join-room", "leave", "play", "pause", "seek", "goto", "transfer", "queue":
	default:
		s.failure(p, id, "中枢不支持此操作")
		return
	}
	if s.fallback != nil && action != "join" && action != "join-room" && action != "leave" {
		if s.playbackBusy() || !s.matches(cmd) {
			s.failure(p, id, "共享播放状态已变化，请重试")
			return
		}
		s.end = nil
		s.applyFallback(p, id, cmd)
		return
	}
	if s.identity == nil || s.controller == nil {
		s.failure(p, id, "中枢正在连接控制账号")
		return
	}
	if s.pending != nil {
		s.failure(p, id, "另一设备正在同步操作，请稍后再试")
		return
	}
	delete(cmd, "primarySession")
	if action != "join" && action != "join-room" && action != "leave" {
		if !s.matches(cmd) || !s.snap.Connected() {
			s.failure(p, id, "播放状态已变化或手机暂未连接，请重试")
			return
		}
		cmd["expectedRoom"], cmd["expectedSeq"] = s.snap.RoomID, s.snap.Command.ServerSeq
		if age, ok := cmd["hubAge"].(float64); ok {
			cmd["observedAt"] = time.Now().UnixMilli() - int64(max(0, min(age, 30000)))
		}
		// A desktop requests native FM; the sidecar uses only the company's
		// main-account session, fetched locally from its credential manager.
		if boolValue(cmd, "hubNativeFM") {
			if !s.snap.NativeFM() || boolValue(cmd, "nativeForceList") || !slices.Contains(s.snap.Queue, str(cmd, "song")) {
				mainSession, err := s.secrets.Get(s.primaryKey)
				if err != nil || len(mainSession) == 0 {
					s.failure(p, id, "请先在公司电脑登录网易云主账号并连接中枢")
					return
				}
				cmd["primarySession"] = string(mainSession)
				cmd["nativeInit"] = action == "transfer"
			}
			cmd["nativeFM"] = true
		}
	}
	delete(cmd, "session")
	s.end = nil
	s.issue(p, id, cmd)
}

func (s *Server) matches(cmd map[string]any) bool {
	cur := s.sharedSnapshot()
	return cur.Command != nil && cur.RoomID == str(cmd, "hubRoom") && cur.Command.ServerSeq == integer(cmd, "hubSeq") && cur.Command.Song == str(cmd, "hubSong")
}

func (s *Server) login(p *peer, cmd map[string]any, id int) {
	main := str(cmd, "mainId")
	if !numeric.MatchString(main) || (s.main != "" && s.main != main) {
		s.failure(p, id, "中枢绑定了不同的网易云主账号")
		return
	}
	if s.main == "" {
		if err := s.secrets.Set(mainSecretKey, []byte(main)); err != nil {
			s.failure(p, id, "中枢无法保存主账号绑定")
			return
		}
		s.main = main
	}
	if key := str(cmd, "primaryKey"); p.local && primaryKeyPattern.MatchString(key) {
		if s.secrets.Set(primarySecretKey, []byte(key)) == nil {
			s.primaryKey = key
		}
	}
	p.accepted, p.sync, p.loginID = true, true, id
	if selected, ok := cmd["hubSync"].(bool); ok {
		p.sync = selected
	}
	s.status()
	if s.identity != nil {
		s.send(p, *s.identity)
		if current := s.sharedSnapshot(); current.RoomPresent {
			s.send(p, event("JOIN_RESULT", current))
		} else {
			s.send(p, event("ROOM_NOT_FOUND", nil))
		}
		return
	}
	if s.fallback != nil && s.lastIdentity != nil {
		s.send(p, *s.lastIdentity)
		s.send(p, event("JOIN_RESULT", s.sharedSnapshot()))
		if s.controller == nil {
			s.startLogin(true)
		}
		return
	}
	if s.loginPending {
		if s.qr != nil {
			s.send(p, *s.qr)
		}
		return
	}
	s.startLogin(boolValue(cmd, "restoreOnly"))
}

func (s *Server) loginFailure(message string) {
	s.loginPending = false
	s.qr = nil
	for _, p := range s.peers {
		if p.accepted {
			s.failure(p, p.loginID, message)
		}
	}
}

func (s *Server) startLogin(restore bool) {
	if s.closed || s.main == "" || s.controller != nil {
		return
	}
	if delay := time.Until(s.restartAfter); delay > 0 {
		gen := s.gen
		time.AfterFunc(delay, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.gen == gen && !s.closed {
				s.startLogin(restore)
			}
		})
		return
	}
	session, _ := s.secrets.Get("cloudy/connect/controller/" + s.main)
	if restore && len(session) == 0 {
		s.loginFailure("公司中枢尚未绑定小号，请点连接小号")
		return
	}
	s.gen++
	gen := s.gen
	c, err := s.start(func(e connect.Event) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.closed && s.gen == gen {
			s.onEvent(e)
		}
	})
	if err != nil {
		s.loginFailure("中枢无法启动跨设备运行组件")
		return
	}
	s.controller, s.loginPending = c, true
	s.seq++
	if c.Send(map[string]any{"action": "login", "id": s.seq, "mainId": s.main, "session": string(session), "restoreOnly": restore}) != nil {
		s.resetController()
		s.loginFailure("中枢无法登录控制账号")
	}
	time.AfterFunc(3*time.Minute, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.gen == gen && s.loginPending && !s.closed {
			s.resetController()
			s.loginFailure("小号扫码登录超时，请重新连接")
		}
	})
}

func (s *Server) resetController() {
	old := s.controller
	s.gen++
	s.controller, s.identity, s.qr, s.pending = nil, nil, nil, nil
	s.loginPending = false
	s.snap = connect.Snapshot{}
	if s.fallback == nil {
		s.end = nil
	}
	if old != nil {
		s.restartAfter = time.Now().Add(5 * time.Second)
		go old.Close()
	}
}

func (s *Server) issue(p *peer, original int, cmd map[string]any) {
	if s.controller == nil {
		return
	}
	s.seq++
	cmd["id"] = s.seq
	if err := s.controller.Send(cmd); err != nil {
		s.failure(p, original, "中枢控制进程暂不可用")
		return
	}
	// Never retain locally fetched account cookies in the operation record.
	delete(cmd, "primarySession")
	s.pending = &operation{peer: p, id: s.seq, original: original, cmd: cmd}
	op := s.pending
	time.AfterFunc(45*time.Second, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.pending != op {
			return
		}
		s.failure(op.peer, op.original, "中枢控制请求超时，正在重连")
		s.keepFallback()
		s.resetController()
		if s.fallback != nil {
			s.broadcastSnapshot()
		} else {
			s.broadcast(event("HUB_CONTROLLER_OFFLINE", nil))
		}
		s.retryController()
	})
}

func (s *Server) retryController() {
	gen := s.gen
	time.AfterFunc(6*time.Second, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.gen == gen && !s.closed {
			s.startLogin(true)
		}
	})
}

func (s *Server) onEvent(e connect.Event) {
	var values map[string]any
	_ = json.Unmarshal(e.Data, &values)
	switch e.Kind {
	case "QR", "SCANNED":
		if s.loginPending {
			msg := event(e.Kind, values)
			if e.Kind == "QR" {
				s.qr = &msg
			}
			s.broadcast(msg)
		}
	case "CONTROLLER_SIGNED_IN":
		var v struct{ Name, Controller, Session string }
		if json.Unmarshal(e.Data, &v) != nil || v.Controller == "" {
			return
		}
		if len(v.Session) > 0 {
			_ = s.secrets.Set("cloudy/connect/controller/"+s.main, []byte(v.Session))
		}
		msg := event(e.Kind, map[string]string{"name": v.Name, "controller": v.Controller})
		s.identity, s.lastIdentity, s.qr, s.loginPending = &msg, &msg, nil, false
		s.broadcast(msg)
	case "ROOM_NOT_FOUND":
		s.broadcast(event(e.Kind, nil))
		s.discover()
	case "HTTP_OBSERVED", "JOIN_RESULT":
		var snap connect.Snapshot
		if json.Unmarshal(e.Data, &snap) != nil || !snap.RoomPresent {
			return
		}
		if !snap.Connected() {
			s.keepFallback()
		}
		if s.snap.RoomID == snap.RoomID && s.snap.Command != nil && (snap.Command == nil || snap.Command.ServerSeq < s.snap.Command.ServerSeq) {
			snap.Command = s.snap.Command
		}
		s.snap = snap
		if e.Kind == "JOIN_RESULT" && s.pending != nil && strings.HasPrefix(str(s.pending.cmd, "action"), "join") {
			s.pending = nil
		}
		if s.pending == nil {
			s.recoverPhone()
			if s.pending == nil {
				s.broadcast(event(e.Kind, s.sharedSnapshot()))
			}
		}
	case "NIM_EVENT":
		var v struct {
			Song, Former, Playing, Type, Actor         string
			Progress, ClientSeq, ServerSeq, ReceivedAt int64
		}
		if json.Unmarshal(e.Data, &v) != nil || !s.snap.RoomPresent || v.Song == "" || (v.Actor != "phone-main" && v.Actor != "controller") || (v.Playing != "PLAY" && v.Playing != "PAUSE") || v.ServerSeq <= 0 {
			return
		}
		if s.snap.Command != nil && v.ServerSeq <= s.snap.Command.ServerSeq {
			return
		}
		s.snap.Command = &connect.Playback{Song: v.Song, Former: v.Former, Playing: v.Playing == "PLAY", Type: v.Type, Actor: v.Actor, Progress: v.Progress, ClientSeq: v.ClientSeq, ServerSeq: v.ServerSeq, ObservedAt: v.ReceivedAt}
		if s.pending == nil && s.fallback == nil {
			s.broadcast(event(e.Kind, values))
			s.broadcastSnapshot()
		}
	case "CONFIRMED", "TRANSFERRED", "QUEUE_SYNCED", "HUB_DISCOVERED", "ACTION_ERROR":
		if s.loginPending && e.Kind == "ACTION_ERROR" {
			s.resetController()
			s.loginFailure("小号登录失败，请重新绑定")
			return
		}
		op := s.pending
		if op == nil || int(integer(values, "id")) != op.id {
			return
		}
		s.pending = nil
		if e.Kind != "ACTION_ERROR" {
			var p connect.Playback
			if json.Unmarshal(e.Data, &p) == nil && p.Song != "" && (s.snap.Command == nil || p.ServerSeq >= s.snap.Command.ServerSeq) {
				s.snap.Command = &p
			}
			if e.Kind == "TRANSFERRED" && !boolValue(op.cmd, "nativeFM") {
				// The controller skips identical list writes in an active native
				// room. Such a playback transfer does not clear the FM mode.
				keepFM := s.snap.ListMode == "FM" && !boolValue(op.cmd, "clearFM") && slices.Equal(s.snap.Queue, stringList(op.cmd["queue"]))
				s.snap.Queue = stringList(op.cmd["queue"])
				s.snap.Random = stringList(op.cmd["random"])
				s.snap.Mode = str(op.cmd, "mode")
				if !keepFM {
					s.snap.ListMode = ""
					s.snap.FMOwner = ""
				}
			}
		}
		if boolValue(op.cmd, "hubRecover") && e.Kind == "TRANSFERRED" {
			s.fallback = nil
			s.broadcast(event("HUB_REBASE", nil))
		}
		values["id"] = op.original
		if op.peer != nil {
			s.send(op.peer, event(e.Kind, values))
		}
		s.recoverPhone()
		s.broadcastSnapshot()
	case "NIM_STATUS", "POLL_ERROR":
		if e.Kind == "POLL_ERROR" || !boolValue(values, "connected") {
			s.keepFallback()
			s.snap.NIMConnected = false
			if s.fallback == nil {
				s.broadcast(event("NIM_STATUS", map[string]bool{"connected": false}))
			} else {
				s.broadcastSnapshot()
			}
		}
	case "ROOM_ENDED":
		explicit := s.pending != nil && str(s.pending.cmd, "action") == "leave"
		if explicit {
			s.fallback = nil
		} else {
			s.keepFallback()
		}
		if s.pending != nil && !explicit {
			s.failure(s.pending.peer, s.pending.original, "手机房间暂不可用")
		}
		s.snap = connect.Snapshot{}
		s.pending = nil
		s.end = nil
		if s.fallback == nil {
			s.broadcast(event(e.Kind, map[string]bool{"recovering": boolValue(values, "recovering")}))
		} else {
			s.broadcastSnapshot()
		}
	case "EXIT", "PROBE_ERROR":
		s.keepFallback()
		s.resetController()
		if s.fallback == nil {
			s.broadcast(event("HUB_CONTROLLER_OFFLINE", nil))
		} else {
			s.broadcastSnapshot()
		}
		s.retryController()
	}
}

func stringList(value any) []string {
	if items, ok := value.([]string); ok {
		return slices.Clone(items)
	}
	items, _ := value.([]any)
	result := make([]string, 0, len(items))
	for _, item := range items {
		if id, ok := item.(string); ok {
			result = append(result, id)
		}
	}
	return result
}

func (s *Server) ended(cmd map[string]any) {
	cur := s.sharedSnapshot()
	if !s.matches(cmd) || !cur.Command.Playing || s.end != nil {
		return
	}
	e := &ending{Room: cur.RoomID, Song: cur.Command.Song, Seq: cur.Command.ServerSeq, Started: time.Now()}
	s.end = e
	time.AfterFunc(4*time.Second, func() { s.finishEnd(e) })
}

func (s *Server) playbackBusy() bool {
	return s.pending != nil && str(s.pending.cmd, "action") != "hub-discover"
}

func nextSong(s connect.Snapshot) string {
	if s.Command == nil || !s.Command.Playing {
		return ""
	}
	q := s.Queue
	if s.Mode == "RANDOM" && len(s.Random) > 0 {
		q = s.Random
	}
	i := slices.Index(q, s.Command.Song)
	if i < 0 {
		return ""
	}
	if s.Mode == "SINGLE_LOOP" {
		return s.Command.Song
	}
	if s.NativeFM() && i == len(q)-1 {
		return ""
	}
	return q[(i+1)%len(q)]
}

func (s *Server) finishEnd(e *ending) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.end != e {
		return
	}
	cur := s.sharedSnapshot()
	p := cur.Command
	if cur.RoomID != e.Room || p == nil || p.Song != e.Song || !p.Playing || (p.ServerSeq != e.Seq && p.Progress < 2000) {
		s.end = nil
		return
	}
	next := nextSong(cur)
	if s.playbackBusy() && time.Since(e.Started) < 20*time.Second {
		time.AfterFunc(time.Second, func() { s.finishEnd(e) })
		return
	}
	if s.playbackBusy() {
		s.end = nil
		return
	}
	if (next == "" || !cur.Connected()) && time.Since(e.Started) < 20*time.Second {
		time.AfterFunc(time.Second, func() { s.finishEnd(e) })
		return
	}
	s.end = nil
	if next != "" && s.fallback != nil {
		s.applyFallback(nil, 0, map[string]any{"action": "goto", "song": next})
		return
	}
	if next != "" && s.snap.Connected() {
		s.issue(nil, 0, map[string]any{"action": "goto", "song": next, "expectedRoom": s.snap.RoomID, "expectedSeq": p.ServerSeq})
	}
}

func (s *Server) discover() {
	if s.closed || s.identity == nil || s.snap.RoomPresent || s.pending != nil || s.primaryKey == "" || time.Since(s.lastDiscovery) < 5*time.Second {
		return
	}
	s.lastDiscovery = time.Now()
	if session, err := s.secrets.Get(s.primaryKey); err == nil && len(session) > 0 {
		s.issue(nil, 0, map[string]any{"action": "hub-discover", "primarySession": string(session)})
	}
}

// Tick keeps discovering phone-created rooms even when the two desktop
// player windows have been closed. Native FM is then advanced by NetEase.
func (s *Server) Tick() { s.mu.Lock(); defer s.mu.Unlock(); s.recoverPhone(); s.discover() }
