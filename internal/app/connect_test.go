package app

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/nya-owo/cloudy/internal/connect"
	"github.com/nya-owo/cloudy/internal/music"
)

type testConnectClient struct {
	calls  []map[string]any
	closed chan struct{}
}

func (c *testConnectClient) Send(v any) error {
	c.calls = append(c.calls, v.(map[string]any))
	return nil
}

func (c *testConnectClient) Close() { close(c.closed) }

func connectTestRoom(a *app) *testConnectClient {
	c := &testConnectClient{closed: make(chan struct{})}
	a.connect = connectState{client: c, main: "1", name: "测试小号", snap: connect.Snapshot{
		RoomPresent: true, MainPresent: true, ControllerPresent: true, MemberCount: 2,
		Status: "CONNECTED", NIMConnected: true, Queue: []string{"1", "2", "3"}, Mode: music.RoomOrderLoop,
		Command: &connect.Playback{Song: "1", Playing: true, ServerSeq: 1, Actor: "phone-main"},
	}}
	return c
}

func connectTestEvent(t *testing.T, a *app, kind string, payload any) {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	a.connectEvent(connect.Event{Kind: kind, Data: data})
}

// Cloudy keeps playing on failure and pauses only after its own transfer confirms.
func TestConnectPhoneTransferConfirmation(t *testing.T) {
	a := newTestApp()
	a.pl.Cue([]music.Track{privateSong("1", "一"), privateSong("2", "二")})
	a.pl.Hold(time.Second)
	c := connectTestRoom(a)
	a.connectSwitch("phone")
	if !a.pl.Playing() || len(c.calls) != 1 || c.calls[0]["action"] != "transfer" {
		t.Fatalf("sent %v, local playing %v", c.calls, a.pl.Playing())
	}
	first := a.connect.request
	connectTestEvent(t, a, "ACTION_ERROR", map[string]any{"id": first, "message": "超时"})
	if !a.pl.Playing() || a.connect.pending != "" || a.connect.mode == "phone" {
		t.Fatalf("failed transfer changed playback or mode: %+v", a.connect)
	}
	a.connectSwitch("phone")
	connectTestEvent(t, a, "TRANSFERRED", map[string]any{"id": first})
	if !a.pl.Playing() || a.connect.pending != "phone" {
		t.Fatal("a stale transfer completed the new one")
	}
	connectTestEvent(t, a, "TRANSFERRED", map[string]any{"id": a.connect.request})
	if a.pl.Playing() || a.connect.mode != "phone" {
		t.Fatal("the current transfer did not hand off to the phone")
	}
}

// The phone is paused only once Cloudy can play its song at the confirmed progress.
func TestConnectLocalHandoffPreparesBeforePause(t *testing.T) {
	a, loads := togetherLoadingApp(t)
	for i := range loads.tracks {
		loads.tracks[i].Duration = 5041
	}
	a.together.in = false
	a.pl.Changed = a.connectNoteLocal
	c := connectTestRoom(a)
	a.connect.snap.Command.Song = "2"
	a.connect.pending, a.connect.choice = "local-load", a.pl.Choice()
	a.connectLoaded("2", a.connect.snap.Queue, loads.tracks, "local", nil)
	if len(c.calls) != 0 || !a.pl.Loading() {
		t.Fatal("phone was paused before the local song opened")
	}
	loads.settle(t, a, 1)
	if len(c.calls) != 1 || c.calls[0]["action"] != "pause" || c.calls[0]["song"] != "2" || a.pl.Playing() {
		t.Fatalf("did not prepare a paused local song and issue the phone pause: %v", c.calls)
	}
	connectTestEvent(t, a, "CONFIRMED", map[string]any{"id": a.connect.request, "type": "PAUSE", "song": "2", "progress": 4650})
	if !a.pl.Playing() || a.connect.mode != "local" || a.pl.Current().ID != "2" ||
		a.pl.Position() < 4650*time.Millisecond || a.pl.Position() > 5041*time.Millisecond {
		t.Fatalf("local handoff ended in %q with song %v at %v (playing %v)", a.connect.mode, a.pl.Current(), a.pl.Position(), a.pl.Playing())
	}
}

// A failed local load leaves the phone alone, even if only part of its queue resolved.
func TestConnectLocalHandoffRejectsIncompleteQueue(t *testing.T) {
	a := newTestApp()
	a.pl.Cue([]music.Track{privateSong("3", "原曲")})
	c := connectTestRoom(a)
	a.connect.pending, a.connect.choice = "local-load", a.pl.Choice()
	a.connectLoaded("1", a.connect.snap.Queue, []music.Track{privateSong("1", "手机当前曲")}, "local", nil)
	if a.pl.Current().ID != "3" || a.connect.pending != "" || len(c.calls) != 0 {
		t.Fatal("a partial queue changed playback or sent a phone command")
	}
}

// A recovery snapshot reconciles sync playback without replaying older phone events.
func TestConnectSyncReconcilesAfterReconnect(t *testing.T) {
	a := newTestApp()
	a.pl.Cue([]music.Track{privateSong("1", "一"), privateSong("2", "二"), privateSong("3", "三")})
	a.pl.Share(a.pl.Queue(), nil, playerMode(music.RoomOrderLoop), 0, 0, false)
	a.pl.Changed = a.connectNoteLocal
	c := connectTestRoom(a)
	a.connect.mode = "sync"
	connectTestEvent(t, a, "POLL_ERROR", nil)
	connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "1", "playing": "PLAY", "type": "PROGRESS", "actor": "phone-main", "serverSeq": 20, "progress": 18000})
	if a.pl.Position() != 0 {
		t.Fatal("updated the player while disconnected")
	}
	snapshot := a.connect.snap
	snapshot.NIMConnected = true
	snapshot.Command = &connect.Playback{Song: "1", Playing: false, ServerSeq: 19, Progress: 5000, Actor: "phone-main"}
	connectTestEvent(t, a, "HTTP_OBSERVED", snapshot)
	connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "1", "type": "PAUSE", "actor": "phone-main", "serverSeq": 19, "progress": 5000})
	if a.connect.lastApplied != 20 || !a.pl.Playing() || len(c.calls) != 0 {
		t.Fatalf("recovery applied sequence %d, playing %v, sent %v", a.connect.lastApplied, a.pl.Playing(), c.calls)
	}
}

// If the phone app was closed with its room still connected, the local queue
// continues after the grace period rather than waiting forever at the end.
func TestConnectSyncContinuesWhenPhoneDoesNotAdvance(t *testing.T) {
	a, loads := togetherLoadingApp(t)
	a.together.in = false
	a.pl.Changed = a.connectNoteLocal
	c := connectTestRoom(a)
	a.connect.mode = "sync"
	if !a.connectHoldAfterSong() {
		t.Fatal("did not wait for the phone to advance")
	}
	wait := a.connect.endWait
	a.pl.SetPlaying(false)
	a.connectEndTimeout(wait)
	loads.settle(t, a, 1)
	if a.connect.mode != "sync" || !a.connect.syncLead || a.pl.Current().ID != "2" || !a.pl.Playing() ||
		len(c.calls) != 1 || c.calls[0]["action"] != "transfer" || c.calls[0]["song"] != "2" {
		t.Fatalf("local continuation failed: mode %q, song %v, playing %v, calls %v", a.connect.mode, a.pl.Current(), a.pl.Playing(), c.calls)
	}
	connectTestEvent(t, a, "TRANSFERRED", map[string]any{"id": a.connect.request, "song": "2", "playing": true, "actor": "controller", "serverSeq": 5})
	if a.connectHoldAfterSong() {
		t.Fatal("the local leader still waits for the phone to advance")
	}
	a.pl.Next()
	loads.settle(t, a, 1)
	if a.connect.mode != "sync" || len(c.calls) != 2 || c.calls[1]["song"] != "3" || !a.pl.Playing() {
		t.Fatalf("local leadership did not advance and publish the following song: %v", c.calls)
	}
}

// Reopening desktop FM after following the phone must leave the desktop in
// charge of FM's next song, even while the previous publish is unanswered.
func TestConnectSyncReenteredFMAdvancesLocally(t *testing.T) {
	a, loads := togetherLoadingApp(t)
	a.together.in = false
	a.pl.Changed = a.connectNoteLocal
	a.pl.SetVolume(0)
	for i := range loads.tracks {
		loads.tracks[i].Duration = 5041
	}
	c := connectTestRoom(a)
	name := fmRadio(music.FMDefault)
	feed := func(got func([]music.Track)) { got(nil) }
	a.pl.Share(loads.tracks, nil, playerMode(music.RoomOrderLoop), 0, 0, false)
	session, ok := a.pl.Session()
	if !ok || !a.pl.Restore(session) {
		t.Fatal("the saved queue did not restore")
	}
	a.pl.AttachRadio(name, feed)
	loads.settle(t, a, 1)
	a.connect.snap.Command.Progress = 1200
	a.connectSwitch("sync")
	if !a.pl.Playing() || a.pl.Position() < 1200*time.Millisecond || a.pl.Radio() != name {
		t.Fatal("the desktop did not resume the phone's song and preserve the restored FM")
	}
	a.exitRadio()
	station := []music.Track{loads.tracks[1], loads.tracks[2]}
	station[0].ID, station[1].ID = "4", "5"
	a.pl.PlayRadio(name, station, feed)
	loads.settle(t, a, 1)
	if len(c.calls) != 1 || c.calls[0]["song"] != "4" || c.calls[0]["action"] != "transfer" {
		t.Fatalf("the desktop did not publish the new FM queue: %v", c.calls)
	}
	first := a.connect.request
	connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "2", "former": "1", "playing": "PLAY", "type": "GOTO", "actor": "phone-main", "serverSeq": 2})
	a.pl.HoldAfterSong = func() bool {
		held := a.connectHoldAfterSong()
		if held {
			t.Fatal("the desktop waited for the phone while playing its own FM queue")
		}
		return held
	}
	a.pl.Seek(a.pl.Duration() - 100*time.Millisecond)
	deadline := time.After(5 * time.Second)
	for a.pl.Current().ID == "4" {
		select {
		case fn := <-loads.posted:
			fn()
		case <-deadline:
			t.Fatal("FM playback did not advance from the end of the song")
		}
	}
	loads.settle(t, a, 1)
	if a.pl.Current().ID != "5" || !a.pl.Playing() || a.pl.Radio() != name {
		t.Fatal("the next FM song did not start locally")
	}
	connectTestEvent(t, a, "TRANSFERRED", map[string]any{"id": first, "song": "4", "playing": true, "actor": "controller", "serverSeq": 3})
	if len(c.calls) != 2 || c.calls[1]["song"] != "5" || a.connect.mode != "sync" {
		t.Fatalf("the delayed acknowledgement did not publish the latest FM song: %v", c.calls)
	}
	connectTestEvent(t, a, "TRANSFERRED", map[string]any{"id": a.connect.request, "song": "5", "playing": true, "actor": "controller", "serverSeq": 4})
	connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "5", "playing": "PLAY", "type": "PROGRESS", "actor": "phone-main", "serverSeq": 5})
	if !a.connect.syncLead || a.pl.Radio() != name {
		t.Fatal("the phone catching up took over the desktop FM feed")
	}
	connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "4", "former": "5", "playing": "PLAY", "type": "GOTO", "actor": "phone-main", "serverSeq": 6})
	loads.settle(t, a, 1)
	if a.pl.Current().ID != "4" || a.pl.Radio() != name || !a.pl.Playing() {
		t.Fatal("a phone skip within the FM queue did not keep the desktop station playing")
	}
}

// An unapplied remote advance must not leave the desktop at a finished song
// when a pending sidecar request blocks the phone's update.
func TestConnectSyncContinuesWhenPhoneAdvanceIsPending(t *testing.T) {
	a, loads := togetherLoadingApp(t)
	a.together.in = false
	a.pl.Changed = a.connectNoteLocal
	c := connectTestRoom(a)
	a.connect.mode, a.connect.pending = "sync", "command"
	if !a.connectHoldAfterSong() {
		t.Fatal("the desktop did not start the end-of-song grace period")
	}
	wait := a.connect.endWait
	a.pl.SetPlaying(false)
	connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "3", "former": "1", "playing": "PLAY", "type": "GOTO", "actor": "phone-main", "serverSeq": 2})
	a.connectEndTimeout(wait)
	if a.pl.Current().ID != "2" {
		t.Fatal("the unapplied phone event prevented local playback from advancing")
	}
	loads.settle(t, a, 1)
	if !a.pl.Playing() || !a.connect.syncLead || len(c.calls) != 0 {
		t.Fatal("local playback did not continue in sync mode while the phone command was pending")
	}
	connectTestEvent(t, a, "CONFIRMED", map[string]any{"id": a.connect.request, "song": "3", "type": "PAUSE", "actor": "controller", "serverSeq": 3})
	if len(c.calls) != 1 || c.calls[0]["song"] != "2" || !a.pl.Playing() {
		t.Fatalf("a delayed confirmation overrode the next local song: %v", c.calls)
	}
}

// An explicit phone pause during the grace period keeps the desktop paused.
func TestConnectSyncEndKeepsPhonePause(t *testing.T) {
	a := newTestApp()
	a.pl.Cue([]music.Track{privateSong("1", "一"), privateSong("2", "二"), privateSong("3", "三")})
	a.pl.Share(a.pl.Queue(), nil, playerMode(music.RoomOrderLoop), 0, 0, false)
	a.pl.Hold(time.Second)
	connectTestRoom(a)
	a.connect.mode = "sync"
	a.connectHoldAfterSong()
	wait := a.connect.endWait
	a.pl.SetPlaying(false)
	connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "1", "progress": 1000, "type": "PAUSE", "actor": "phone-main", "serverSeq": 2})
	a.connectEndTimeout(wait)
	if a.connect.mode != "sync" || a.connect.syncLead || a.pl.Current().ID != "1" || a.pl.Playing() {
		t.Fatal("the desktop overrode an explicit phone pause")
	}
}

// Losing the room before a natural ending needs no wait for a phone command.
func TestConnectSyncEndWhileDisconnected(t *testing.T) {
	a := newTestApp()
	a.pl.Cue([]music.Track{privateSong("1", "一"), privateSong("2", "二")})
	a.pl.Hold(time.Second)
	connectTestRoom(a)
	a.connect.mode = "sync"
	a.connect.snap.NIMConnected = false
	if a.connectHoldAfterSong() || a.connect.mode != "sync" || !a.connect.syncLead || a.connect.endWait != nil {
		t.Fatal("disconnected sync blocked normal local advancement")
	}
}

// Keep the local queue while the phone is absent, republish on reconnection,
// and reject a newer command that reopens the phone on an old song.
func TestConnectSyncLeadRestoresCurrentPlayback(t *testing.T) {
	a := newTestApp()
	a.pl.Cue([]music.Track{privateSong("1", "一"), privateSong("2", "二"), privateSong("3", "三")})
	a.pl.Share(a.pl.Queue(), nil, playerMode(music.RoomOrderLoop), 0, 0, false)
	a.pl.Hold(15 * time.Second)
	c := connectTestRoom(a)
	a.connect.mode = "sync"
	a.connectTakeLead()
	snapshot := a.connect.snap
	connectTestEvent(t, a, "ROOM_ENDED", map[string]any{"recovering": true})
	if a.connect.mode != "sync" || !a.connect.syncLead || !a.pl.Playing() || len(c.calls) != 0 {
		t.Fatal("a temporary room loss ended sync or changed local playback")
	}
	snapshot.Command = &connect.Playback{Song: "2", Playing: true, Actor: "phone-main", ServerSeq: 8}
	connectTestEvent(t, a, "HTTP_OBSERVED", snapshot)
	if len(c.calls) != 1 || c.calls[0]["song"] != "1" || c.calls[0]["progress"] != int64(15000) {
		t.Fatalf("reconnection did not publish the current song and progress: %v", c.calls)
	}
	connectTestEvent(t, a, "TRANSFERRED", map[string]any{"id": a.connect.request, "song": "1", "playing": true, "progress": 15000, "actor": "controller", "serverSeq": 9})
	connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "2", "former": "3", "type": "GOTO", "playing": "PLAY", "actor": "phone-main", "serverSeq": 10, "progress": 1000})
	if len(c.calls) != 2 || c.calls[1]["song"] != "1" || a.pl.Current().ID != "1" || a.connect.mode != "sync" {
		t.Fatalf("stale phone playback overrode the local leader: %v", c.calls)
	}
	connectTestEvent(t, a, "TRANSFERRED", map[string]any{"id": a.connect.request, "song": "1", "playing": true, "progress": 15000, "actor": "controller", "serverSeq": 11})
	connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "1", "playing": "PLAY", "actor": "phone-main", "serverSeq": 12, "progress": 15000})
	if a.connect.syncLead || a.connect.mode != "sync" || len(c.calls) != 2 {
		t.Fatal("the caught-up phone did not automatically recover normal sync")
	}
}

// A newly reopened phone can also control the queue directly by advancing
// from the song that Cloudy just published, rather than reporting a play echo.
func TestConnectSyncLeadAcceptsPhoneNextFromCurrentSong(t *testing.T) {
	a := newTestApp()
	a.pl.Cue([]music.Track{privateSong("1", "一"), privateSong("2", "二"), privateSong("3", "三")})
	a.pl.Hold(time.Second)
	c := connectTestRoom(a)
	a.connect.mode, a.connect.syncLead = "sync", true
	a.connect.lastApplied = 1
	connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "2", "former": "1", "type": "GOTO", "playing": "PLAY", "actor": "phone-main", "serverSeq": 2})
	if a.connect.mode != "sync" || a.connect.syncLead || a.connect.loadSong != "2" || len(c.calls) != 0 {
		t.Fatal("an advance from the synchronised song was treated as stale playback")
	}
}

// The room can be updated through the small account while the main account's
// mobile app is temporarily missing, and a failed publish stays queued.
func TestConnectSyncLeadPublishesWhilePhoneAbsent(t *testing.T) {
	a := newTestApp()
	a.pl.Cue([]music.Track{privateSong("1", "一"), privateSong("2", "二")})
	a.pl.Hold(time.Second)
	c := connectTestRoom(a)
	a.connect.mode = "sync"
	a.connectTakeLead()
	snapshot := a.connect.snap
	snapshot.MainPresent = false
	connectTestEvent(t, a, "HTTP_OBSERVED", snapshot)
	if len(c.calls) != 1 || a.connect.pending != "sync-publish" || !a.connect.snap.NIMConnected {
		t.Fatalf("controller could not publish without phone presence: %v", c.calls)
	}
	connectTestEvent(t, a, "ACTION_ERROR", map[string]any{"id": a.connect.request, "message": "房间暂不可用"})
	if a.connect.mode != "sync" || !a.connect.syncDirty || !a.pl.Playing() {
		t.Fatal("a publish failure interrupted the local leader")
	}
	snapshot.MainPresent = true
	connectTestEvent(t, a, "HTTP_OBSERVED", snapshot)
	if len(c.calls) != 2 || c.calls[1]["song"] != "1" {
		t.Fatalf("phone recovery did not retry the latest local state: %v", c.calls)
	}
}

// Disconnecting keeps the controller's binding so the user can sign in again.
func TestConnectStopAndForget(t *testing.T) {
	a := newTestApp()
	c := connectTestRoom(a)
	secrets := &memorySecrets{}
	old := connectSecrets
	connectSecrets = secrets
	t.Cleanup(func() { connectSecrets = old })
	key := a.connectKey()
	if err := secrets.Set(key, []byte("synthetic")); err != nil {
		t.Fatal(err)
	}
	a.connectStop()
	select {
	case <-c.closed:
	case <-time.After(time.Second):
		t.Fatal("sidecar was not closed")
	}
	if _, err := secrets.Get(key); err != nil || a.connect.gen != 1 || a.connect.snap.RoomPresent {
		t.Fatalf("disconnect did not reset the room or preserve the binding: %v", err)
	}
	connectTestRoom(a)
	a.connectForget()
	if _, err := secrets.Get(key); err == nil || a.connect.client != nil {
		t.Fatal("unlinking did not remove the independently stored credential")
	}
}

// A tap on the device panel controls the phone only while the link can send commands.
func TestConnectDevicePanelInput(t *testing.T) {
	a := newTestApp()
	c := connectTestRoom(a)
	available := connectAvailable
	connectAvailable = func() bool { return true }
	t.Cleanup(func() { connectAvailable = available })
	accentHome(a)
	a.motion = motionOff
	tt := ui.NewTester(a.view, 1100, 620)
	tt.Frame()
	if err := tt.Click("跨设备播放"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !a.connect.open {
		t.Fatal("the player bar did not open the device panel")
	}
	if err := tt.Click("手机下一首"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(c.calls) != 1 || c.calls[0]["action"] != "goto" || c.calls[0]["song"] != "2" {
		t.Fatalf("next sent %v", c.calls)
	}
	a.connect.pending = ""
	a.connect.snap.NIMConnected = false
	a.redraw()
	tt.Frame()
	_ = tt.Click("手机下一首")
	if len(c.calls) != 1 {
		t.Fatalf("disconnected control sent %v", c.calls)
	}
}

// The device panel is captured in its main visual states for review.
func TestConnectDevicePanelFrames(t *testing.T) {
	dir := os.Getenv("NM_FRAMES")
	if dir == "" {
		t.Skip("set NM_FRAMES to a directory to save frames")
	}
	for _, scene := range []struct {
		name                                 string
		dark, nowPlaying, room, disconnected bool
		width                                int
	}{
		{name: "light", room: true, width: 1280},
		{name: "dark-narrow", dark: true, room: true, width: 900},
		{name: "now-playing-reconnect", dark: true, nowPlaying: true, room: true, disconnected: true, width: 1100},
		{name: "signed-out", width: 900},
	} {
		t.Run(scene.name, func(t *testing.T) {
			a := newTestApp()
			a.nowPlaying = scene.nowPlaying
			a.settings = defaultSettings()
			a.settings.GlassPanels = !scene.disconnected
			a.motion = motionLite
			if scene.nowPlaying {
				a.pl.Cue([]music.Track{{Source: music.NetEase, ID: "1", Name: "播放中的歌曲", Duration: 180000}})
			}
			if scene.room {
				connectTestRoom(a)
				a.connect.mode = "sync"
				a.connect.snap.Command.Progress = 38000
				a.profile = &music.Account{ID: "1", Name: "测试账号"}
				if scene.disconnected {
					a.connect.snap.NIMConnected = false
					a.connect.status = "连接暂时中断，正在重试"
				}
			}
			a.connect.open = true
			tt := ui.NewTester(a.view, float32(scene.width), 580)
			tt.SetDark(scene.dark)
			settle(tt)
			f, err := os.Create(filepath.Join(dir, "connect-"+scene.name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		})
	}
}
