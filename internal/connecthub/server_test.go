package connecthub

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nya-owo/cloudy/internal/connect"
)

type testSecrets map[string][]byte

func (s testSecrets) Get(key string) ([]byte, error) {
	if v, ok := s[key]; ok {
		return v, nil
	}
	return nil, errors.New("missing")
}
func (s testSecrets) Set(key string, v []byte) error { s[key] = append([]byte(nil), v...); return nil }

type fakeController struct {
	commands chan map[string]any
	deliver  func(connect.Event)
	mu       sync.Mutex
	closed   bool
}

func (f *fakeController) Send(value any) error {
	b, _ := json.Marshal(value)
	var cmd map[string]any
	_ = json.Unmarshal(b, &cmd)
	f.commands <- cmd
	return nil
}
func (f *fakeController) Close() { f.mu.Lock(); f.closed = true; f.mu.Unlock() }
func (f *fakeController) emit(kind string, value any) {
	b, _ := json.Marshal(value)
	f.deliver(connect.Event{Kind: kind, Data: b})
}

func receive(t *testing.T, events <-chan connect.Event, kind string, check func(connect.Event) bool) connect.Event {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case e := <-events:
			if e.Kind == kind && (check == nil || check(e)) {
				return e
			}
		case <-timer.C:
			t.Fatalf("event %s not received", kind)
		}
	}
}
func command(t *testing.T, f *fakeController, action string) map[string]any {
	t.Helper()
	select {
	case c := <-f.commands:
		if c["action"] != action {
			t.Fatalf("expected %s: %v", action, c)
		}
		return c
	case <-time.After(5 * time.Second):
		t.Fatalf("command %s not received", action)
		return nil
	}
}

func snapshotAt(song string, seq int64) connect.Snapshot {
	return connect.Snapshot{RoomID: "room", RoomPresent: true, MemberCount: 2, MainPresent: true, ControllerPresent: true, NIMConnected: true, Status: "CONNECTED", Queue: []string{"10", "20", "30"}, Mode: "ORDER_LOOP", Command: &connect.Playback{Song: song, ServerSeq: seq, Playing: true, Actor: "phone-main", ObservedAt: time.Now().UnixMilli()}}
}

// Both desktops use one backend, get each other's confirmed changes, and
// cannot accidentally repeat the same natural song ending.
func TestThreeDeviceHub(t *testing.T) {
	company := Device{ID: "company", Name: "公司电脑", Token: strings.Repeat("a", 48)}
	home := Device{ID: "home", Name: "家里电脑", Token: strings.Repeat("b", 48)}
	store := testSecrets{"cloudy/connect/controller/1": []byte("fake-private-session")}
	backend := &fakeController{commands: make(chan map[string]any, 32)}
	starts := 0
	s, err := NewServer(ServerConfig{Listen: []string{"127.0.0.1:0"}, Devices: []Device{company, home}}, store, func(deliver func(connect.Event)) (Controller, error) {
		starts++
		backend.deliver = deliver
		return backend, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	httpServer := httptest.NewServer(s.Handler())
	defer httpServer.Close()
	url := strings.Replace(httpServer.URL, "http:", "ws:", 1) + "/connect"
	companyEvents, homeEvents := make(chan connect.Event, 64), make(chan connect.Event, 64)
	a := NewClient(ClientConfig{URL: url, Device: company.ID, Token: company.Token}, func(e connect.Event) { companyEvents <- e })
	b := NewClient(ClientConfig{URL: url, Device: home.ID, Token: home.Token}, func(e connect.Event) { homeEvents <- e })
	defer a.Close()
	defer b.Close()
	login := map[string]any{"action": "login", "id": 1, "mainId": "1", "restoreOnly": true, "session": "should-not-travel"}
	_ = a.Send(login)
	first := command(t, backend, "login")
	if first["session"] != "fake-private-session" {
		t.Fatal("controller did not read company credential")
	}
	backend.emit("CONTROLLER_SIGNED_IN", map[string]string{"name": "small", "controller": "2", "session": "private-cookie"})
	identity := receive(t, companyEvents, "CONTROLLER_SIGNED_IN", nil)
	if strings.Contains(string(identity.Data), "private-cookie") {
		t.Fatal("private cookie escaped the hub")
	}
	backend.emit("JOIN_RESULT", snapshotAt("10", 100))
	receive(t, companyEvents, "JOIN_RESULT", nil)
	_ = b.Send(login)
	receive(t, homeEvents, "CONTROLLER_SIGNED_IN", nil)
	receive(t, homeEvents, "JOIN_RESULT", nil)
	if starts != 1 {
		t.Fatal("second controller started")
	}
	// A desktop command is acknowledged exclusively to its origin, but the
	// resulting controller playback becomes the common state on both PCs.
	_ = a.Send(map[string]any{"action": "goto", "id": 2, "song": "20", "hubRoom": "room", "hubSong": "10", "hubSeq": 100})
	change := command(t, backend, "goto")
	if integer(change, "expectedSeq") != 100 {
		t.Fatal("missing expected room playback revision")
	}
	result := map[string]any{"id": change["id"], "song": "20", "playing": true, "serverSeq": 101, "observedAt": time.Now().UnixMilli(), "actor": "controller"}
	backend.emit("CONFIRMED", result)
	receive(t, companyEvents, "CONFIRMED", func(e connect.Event) bool { return strings.Contains(string(e.Data), `"id":2`) })
	receive(t, homeEvents, "HTTP_OBSERVED", func(e connect.Event) bool { return strings.Contains(string(e.Data), `"song":"20"`) })
	// A delayed request from the old song cannot override the new state.
	_ = b.Send(map[string]any{"action": "pause", "id": 3, "hubRoom": "room", "hubSong": "10", "hubSeq": 100})
	receive(t, homeEvents, "ACTION_ERROR", nil)
	// End from both desktop decoders: advance exactly once, after giving the
	// phone its grace interval. Invoke the deadline explicitly in this test.
	s.mu.Lock()
	ended := map[string]any{"hubRoom": "room", "hubSong": "20", "hubSeq": float64(101)}
	s.ended(ended)
	e := s.end
	s.ended(ended)
	if e == nil || s.end != e {
		s.mu.Unlock()
		t.Fatal("duplicate ending was scheduled")
	}
	s.mu.Unlock()
	s.finishEnd(e)
	next := command(t, backend, "goto")
	if next["song"] != "30" {
		t.Fatalf("next song: %v", next)
	}
	s.finishEnd(e)
	select {
	case extra := <-backend.commands:
		t.Fatalf("duplicate command: %v", extra)
	default:
	}
	backend.emit("CONFIRMED", map[string]any{"id": next["id"], "song": "30", "playing": true, "serverSeq": 102, "observedAt": time.Now().UnixMilli(), "actor": "controller"})
	receive(t, companyEvents, "HTTP_OBSERVED", func(e connect.Event) bool { return strings.Contains(string(e.Data), `"song":"30"`) })
	// A phone-originated pause reaches both desktops, even with no desktop RPC.
	backend.emit("NIM_EVENT", map[string]any{"song": "30", "playing": "PAUSE", "progress": 5000, "serverSeq": 103, "receivedAt": time.Now().UnixMilli(), "actor": "phone-main", "type": "PAUSE"})
	receive(t, companyEvents, "NIM_EVENT", nil)
	receive(t, homeEvents, "NIM_EVENT", nil)
	// On room loss both desktops retain one shared playback authority. A
	// desktop seek is applied locally at the hub without writing to the phone.
	backend.emit("NIM_STATUS", map[string]bool{"connected": false})
	offline := receive(t, homeEvents, "HTTP_OBSERVED", func(e connect.Event) bool {
		var s connect.Snapshot
		return json.Unmarshal(e.Data, &s) == nil && s.HubShared && !s.HubPhoneConnected
	})
	var cached connect.Snapshot
	_ = json.Unmarshal(offline.Data, &cached)
	_ = b.Send(map[string]any{"action": "seek", "id": 4, "ms": 12345, "hubRoom": "room", "hubSong": "30", "hubSeq": cached.Command.ServerSeq})
	receive(t, homeEvents, "CONFIRMED", func(e connect.Event) bool { return strings.Contains(string(e.Data), `"id":4`) })
	receive(t, companyEvents, "HTTP_OBSERVED", func(e connect.Event) bool { return strings.Contains(string(e.Data), `"progress":12345`) })
	select {
	case extra := <-backend.commands:
		t.Fatalf("offline control reached the phone: %v", extra)
	default:
	}
	// The surviving room reports old phone playback when it comes back. The
	// hub republishes the latest shared position before the desktops follow it.
	backend.emit("HTTP_OBSERVED", snapshotAt("10", 104))
	recovery := command(t, backend, "transfer")
	if recovery["song"] != "30" || integer(recovery, "progress") != 12345 || boolValue(recovery, "playing") {
		t.Fatalf("stale phone replaced desktop state: %v", recovery)
	}
	backend.emit("TRANSFERRED", map[string]any{"id": recovery["id"], "song": "30", "playing": false, "progress": 12345, "serverSeq": 105, "observedAt": time.Now().UnixMilli(), "actor": "controller"})
	receive(t, companyEvents, "HUB_REBASE", nil)
	receive(t, homeEvents, "HUB_REBASE", nil)
	receive(t, homeEvents, "HTTP_OBSERVED", func(e connect.Event) bool {
		var s connect.Snapshot
		return json.Unmarshal(e.Data, &s) == nil && s.HubPhoneConnected && s.Command.Song == "30"
	})
}

// A home desktop starting FM again requests publication through the hub's
// main account; it must not send a normal small-account queue replacement.
func TestHubNativeFMReentryUsesCompanyCredential(t *testing.T) {
	const primaryKey = "plugin:netease:fixture:cookies"
	backend := &fakeController{commands: make(chan map[string]any, 8)}
	identity := event("CONTROLLER_SIGNED_IN", map[string]string{"controller": "2"})
	p := &peer{accepted: true, sync: true, out: make(chan wireEvent, 8), done: make(chan struct{})}
	s := &Server{secrets: testSecrets{primaryKey: []byte("company-primary-fixture")}, primaryKey: primaryKey,
		controller: backend, identity: &identity, snap: snapshotAt("10", 100), peers: map[string]*peer{"home": p}}
	defer s.Close()
	s.handle(p, map[string]any{"action": "transfer", "id": float64(9), "hubRoom": "room", "hubSong": "10", "hubSeq": float64(100),
		"song": "20", "queue": []any{"20", "30"}, "hubNativeFM": true, "nativeForceList": true})
	cmd := command(t, backend, "transfer")
	if cmd["nativeFM"] != true || cmd["nativeInit"] != true || cmd["primarySession"] != "company-primary-fixture" {
		t.Fatalf("native FM publication was not routed through the company session")
	}
	if s.pending == nil || s.pending.cmd["primarySession"] != nil {
		t.Fatal("hub kept the primary credential in pending playback state")
	}
	snap := snapshotAt("20", 101)
	snap.ListMode, snap.FMOwner = "FM", "phone-main"
	data, _ := json.Marshal(snap)
	s.onEvent(connect.Event{Kind: "HTTP_OBSERVED", Data: data})
	ack, _ := json.Marshal(map[string]any{"id": cmd["id"], "song": "20", "serverSeq": 101, "playing": true})
	s.onEvent(connect.Event{Kind: "TRANSFERRED", Data: ack})
	if !s.sharedSnapshot().NativeFM() {
		t.Fatal("confirmed native FM state was overwritten by the hub")
	}
	s.handle(p, map[string]any{"action": "transfer", "id": float64(10), "hubRoom": "room", "hubSong": "20", "hubSeq": float64(101),
		"song": "20", "queue": []any{"10", "20", "30"}, "mode": "ORDER_LOOP"})
	playbackOnly := command(t, backend, "transfer")
	ack, _ = json.Marshal(map[string]any{"id": playbackOnly["id"], "song": "20", "serverSeq": 102, "playing": true})
	s.onEvent(connect.Event{Kind: "TRANSFERRED", Data: ack})
	if !s.sharedSnapshot().NativeFM() {
		t.Fatal("playback-only transfer fabricated an ordinary room mode")
	}
}

// A native FM room waits for the service's next recommendation instead of
// wrapping the queue, while ordinary list and single loops remain defined.
func TestNextSongModes(t *testing.T) {
	s := snapshotAt("30", 1)
	if nextSong(s) != "10" {
		t.Fatal("list did not loop")
	}
	s.Mode = "SINGLE_LOOP"
	if nextSong(s) != "30" {
		t.Fatal("single loop failed")
	}
	s.Mode = "ORDER_LOOP"
	s.ListMode, s.FMOwner = "FM", "phone-main"
	if nextSong(s) != "" {
		t.Fatal("native room wrapped before refill")
	}
	s.Queue = append(s.Queue, "40")
	if nextSong(s) != "40" {
		t.Fatal("native refill did not advance")
	}
}

// A company/house clock difference must not become a seek by that amount.
func TestRebasePlaybackClock(t *testing.T) {
	s := snapshotAt("10", 1)
	s.Command.ObservedAt = 2000
	e := event("HTTP_OBSERVED", s)
	e.At = 2500
	var got connect.Snapshot
	if json.Unmarshal(rebase(e, 10000).Data, &got) != nil || got.Command.ObservedAt != 9500 {
		t.Fatalf("rebased snapshot: %+v", got.Command)
	}
}

// The updater may close only its own locally authenticated company hub, not
// remotely interrupt another device's playback.
func TestShutdownOnlyLocalCompany(t *testing.T) {
	company := Device{ID: "company", Name: "公司", Token: strings.Repeat("a", 48)}
	home := Device{ID: "home", Name: "家里", Token: strings.Repeat("b", 48)}
	s, err := NewServer(ServerConfig{Listen: []string{"127.0.0.1:8765"}, Devices: []Device{company, home}}, testSecrets{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, tc := range []struct {
		method, addr string
		device       Device
		code         int
	}{
		{http.MethodGet, "127.0.0.1:1234", company, http.StatusMethodNotAllowed},
		{http.MethodPost, "100.100.100.100:1234", company, http.StatusUnauthorized},
		{http.MethodPost, "127.0.0.1:1234", home, http.StatusUnauthorized},
		{http.MethodPost, "127.0.0.1:1234", Device{ID: "company", Token: "invalid"}, http.StatusUnauthorized},
		{http.MethodPost, "127.0.0.1:1234", company, http.StatusAccepted},
	} {
		req := httptest.NewRequest(tc.method, "http://127.0.0.1:8765/shutdown", nil)
		req.RemoteAddr = tc.addr
		req.Header.Set("Authorization", "Bearer "+tc.device.Token)
		req.Header.Set("X-Cloudy-Device", tc.device.ID)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Fatalf("shutdown status %d, want %d", w.Code, tc.code)
		}
		select {
		case <-s.ShutdownRequested():
			if tc.code != http.StatusAccepted {
				t.Fatal("unauthorized shutdown")
			}
		default:
			if tc.code == http.StatusAccepted {
				t.Fatal("authorized shutdown not delivered")
			}
		}
	}
}
