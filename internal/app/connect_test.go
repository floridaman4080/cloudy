package app

import (
	"context"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/nya-owo/cloudy/internal/connect"
	"github.com/nya-owo/cloudy/internal/connecthub"
	"github.com/nya-owo/cloudy/internal/music"
	"github.com/nya-owo/cloudy/internal/together"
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
		ControllerVersion: 1,
		Command:           &connect.Playback{Song: "1", Playing: true, ServerSeq: 1, Actor: "phone-main"},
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

type nativeFMTestRoom struct {
	music.Together
	state music.RoomState
	snap  music.RoomSnapshot
	user  string
	sent  music.RoomList
}

func (f *nativeFMTestRoom) Status(context.Context) (music.RoomState, error) { return f.state, nil }
func (f *nativeFMTestRoom) Sync(context.Context, string) (music.RoomSnapshot, error) {
	return f.snap, nil
}
func (f *nativeFMTestRoom) ReplaceFM(_ context.Context, user, room string, list music.RoomList) error {
	f.user, f.sent = user, list
	return nil
}

// The main account owns native FM, preserves the other party's version,
// and keeps any songs that the room already recommended during fallback.
func TestConnectNativeFMMainAccountPublication(t *testing.T) {
	f := &nativeFMTestRoom{state: music.RoomState{Room: &music.Room{ID: "room", Users: []music.User{{ID: "1"}, {ID: "2"}}}}, snap: music.RoomSnapshot{List: &music.RoomList{Display: []string{"1", "2", "3"}, Versions: []music.RoomVersion{{User: "1", Version: 7}, {User: "2", Version: 5}}}}}
	list := music.RoomList{Display: []string{"1", "2", "4"}, Random: []string{"1", "2", "4"}, Mode: music.RoomOrderLoop}
	if err := publishNativeFM(t.Context(), f, f, "1", "room", list, true); err != nil {
		t.Fatal(err)
	}
	if f.user != "1" || !slices.Equal(f.sent.Display, []string{"1", "2", "3", "4"}) || !slices.Equal(f.sent.Versions, []music.RoomVersion{{User: "2", Version: 5}, {User: "1", Version: 8}}) {
		t.Fatalf("native publication used wrong owner, queue or version: %+v", f.sent)
	}
}

// When the native room provides an expanded list, Cloudy follows it with
// radio identity intact and without activating a second recommendation feed.
func TestConnectNativeFMAdoptsRoomQueue(t *testing.T) {
	a := newTestApp()
	tracks := []music.Track{privateSong("1", "一"), privateSong("2", "二"), privateSong("3", "三")}
	a.pl.Cue(tracks[:2])
	requests := 0
	a.pl.AttachRadio(fmRadio(music.FMExplore), func(func([]music.Track)) { requests++ })
	c := connectTestRoom(a)
	a.connect.mode = "sync"
	a.connect.snap.ListMode, a.connect.snap.FMOwner = "FM", "phone-main"
	a.connect.snap.Command.Playing = false
	a.connectUseRoomFM()
	a.connectApply(tracks, *a.connect.snap.Command, false)
	if !a.pl.RoomRadio() || a.pl.Radio() != fmRadio(music.FMExplore) || len(a.pl.Queue()) != 3 || requests != 1 {
		t.Fatalf("native FM was replaced or fetched again: %q %d %d", a.pl.Radio(), len(a.pl.Queue()), requests)
	}
	a.connectSyncRadioQueue()
	if len(c.calls) != 0 {
		t.Fatalf("room's own recommendation list was written back: %v", c.calls)
	}
	a.connectSendNativeFM("sync-transfer", a.connectTransfer())
	if len(c.calls) != 1 || c.calls[0]["nativeFM"] != true {
		t.Fatalf("playback would overwrite native mode: %v", c.calls)
	}
}

// A hub desktop without a locally supported native FM adapter still asks the
// company hub to publish FM, including when it starts again after an ordinary
// playlist. The room must not silently become a small-account normal list.
func TestConnectHubReentersNativeFMWithoutLocalAdapter(t *testing.T) {
	a := newTestApp()
	tracks := []music.Track{privateSong("1", "一"), privateSong("2", "二"), privateSong("3", "三")}
	a.pl.Cue(tracks)
	a.pl.AttachRadio(fmRadio(music.FMExplore), func(func([]music.Track)) {})
	c := connectTestRoom(a)
	a.connect.hub, a.connect.mode = true, "sync"
	a.connect.snap.RoomID = "room"
	if accountExtensions().NativeFMRoom != nil {
		t.Fatal("test requires an unavailable desktop native FM adapter")
	}
	if !a.connectSend("sync-transfer", a.connectTransfer()) || len(c.calls) != 1 {
		t.Fatalf("native FM transfer missing: %v", c.calls)
	}
	if c.calls[0]["hubNativeFM"] != true || c.calls[0]["nativeForceList"] != true || c.calls[0]["clearFM"] == true {
		t.Fatalf("FM was sent as an ordinary playlist: %v", c.calls[0])
	}
}

// The controller's progress acknowledgement after native FM initialization
// must not seek the local decoder while it adopts the room's expanded list.
func TestConnectNativeFMQueueAdoptionAvoidsUnnecessarySeek(t *testing.T) {
	a := newTestApp()
	tracks := []music.Track{privateSong("1", "一"), privateSong("2", "二"), privateSong("3", "三")}
	a.pl.Cue(tracks[:2])
	a.pl.Hold(10 * time.Second)
	connectTestRoom(a)
	a.connect.mode = "sync"
	a.connect.snap.ListMode, a.connect.snap.FMOwner = "FM", "phone-main"
	a.pl.UseRoomRadio(fmRadio(music.FMExplore), func(func([]music.Track)) {})
	ack := &connect.Playback{Song: "1", Type: music.RoomProgress, Actor: "controller", ServerSeq: 2, Progress: 9500}
	a.connect.snap.Command = ack
	a.connectLoaded("1", []string{"1", "2", "3"}, tracks, "sync", nil)
	if a.pl.Position() != 10*time.Second || len(a.pl.Queue()) != 3 {
		t.Fatalf("room queue changed a playing song's nearby position: %s, queue %v", a.pl.Position(), a.pl.Queue())
	}
	ack.ServerSeq++
	a.connectFollow(*ack, true)
	if a.pl.Position() != 10*time.Second {
		t.Fatalf("controller's own acknowledgement sought: %s", a.pl.Position())
	}
	phone := *ack
	phone.Actor, phone.ServerSeq, phone.Progress = "phone-main", 4, 9700
	a.connectFollow(phone, false)
	if a.pl.Position() != 9700*time.Millisecond {
		t.Fatalf("explicit phone seek was lost: %s", a.pl.Position())
	}
}

// Exiting FM explicitly must clear the room mode even before the next song.
func TestConnectNativeFMExplicitExitClearsRoom(t *testing.T) {
	a := newTestApp()
	a.pl.Cue([]music.Track{privateSong("1", "一"), privateSong("2", "二"), privateSong("3", "三")})
	c := connectTestRoom(a)
	a.connect.mode = "sync"
	a.connect.snap.ListMode, a.connect.snap.FMOwner = "FM", "phone-main"
	a.pl.UseRoomRadio(fmRadio(music.FMExplore), func(func([]music.Track)) {})
	a.exitRadio()
	if a.pl.Radio() != "" || len(c.calls) != 1 || c.calls[0]["clearFM"] != true || !a.connect.clearNativeFM {
		t.Fatalf("FM exit did not clear the room: %q %v", a.pl.Radio(), c.calls)
	}
}

// Opening the phone's player can report an older finite list. Moving through
// that list must keep Cloudy's radio feed and publish each new batch.
func TestConnectRadioKeepsRefillingOnPhoneCommands(t *testing.T) {
	a, loads := togetherLoadingApp(t)
	a.together.in = false
	client := connectTestRoom(a)
	a.connect.mode = "sync"
	a.connect.snap.Mode = music.RoomOrderLoop
	var feed func([]music.Track)
	asked := 0
	a.pl.AttachRadio(fmRadio(music.FMDefault), func(got func([]music.Track)) { feed = got; asked++ })
	a.pl.Changed = a.connectNoteLocal
	a.connectRememberLocal()
	gen := a.pl.RadioGeneration()
	// Phone opens on a shorter room snapshot, still playing the same song.
	snapshot := a.connect.snap
	snapshot.Queue = []string{"1", "2"}
	snapshot.Command = &connect.Playback{Song: "1", Actor: "phone-main", ServerSeq: 2, Type: "PROGRESS", Playing: true, Progress: 10000}
	connectTestEvent(t, a, "HTTP_OBSERVED", snapshot)
	if a.pl.RadioGeneration() != gen || a.pl.Radio() == "" || len(a.pl.Queue()) != 3 || len(client.calls) != 1 || client.calls[0]["action"] != "queue" {
		t.Fatalf("phone's list replaced the radio: mode %q, queue %d, calls %v", a.pl.Radio(), len(a.pl.Queue()), client.calls)
	}
	// The phone cuts to the second song while the list update is in flight.
	connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "2", "former": "1", "playing": "PLAY", "type": "GOTO", "actor": "phone-main", "serverSeq": 3})
	snapshot = a.connect.snap
	snapshot.Queue = []string{"1", "2", "3"}
	connectTestEvent(t, a, "HTTP_OBSERVED", snapshot)
	connectTestEvent(t, a, "QUEUE_SYNCED", map[string]any{"id": a.connect.request, "applied": true})
	loads.settle(t, a, 1)
	if a.pl.Current().ID != "2" || a.pl.RadioGeneration() != gen || asked != 1 || feed == nil || len(client.calls) != 1 {
		t.Fatalf("remote selection did not preserve the feed: song %v, radio %q, requests %d, calls %v", a.pl.Current(), a.pl.Radio(), asked, client.calls)
	}
	batch := func(first int) []music.Track {
		tracks := make([]music.Track, 3)
		for i := range tracks {
			tracks[i] = loads.tracks[0]
			tracks[i].ID = strconv.Itoa(first + i)
		}
		return tracks
	}
	feed(batch(4))
	if len(a.pl.Queue()) != 6 || len(client.calls) != 2 || client.calls[1]["action"] != "queue" || !slices.Equal(client.calls[1]["queue"].([]string), []string{"1", "2", "3", "4", "5", "6"}) {
		t.Fatalf("radio refill was not published independently of playback: %v", client.calls)
	}
	// A NIM event may precede the HTTP snapshot carrying the new three songs.
	connectTestEvent(t, a, "QUEUE_SYNCED", map[string]any{"id": a.connect.request, "applied": false})
	connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "5", "former": "2", "playing": "PLAY", "type": "GOTO", "actor": "phone-main", "serverSeq": 4})
	loads.settle(t, a, 1)
	if a.pl.Current().ID != "5" || asked != 2 || a.pl.RadioGeneration() != gen {
		t.Fatalf("the next batch stopped following: song %v, requests %d, radio %q", a.pl.Current(), asked, a.pl.Radio())
	}
	// Observe the room's six-track list, then deliver the next batch.
	snapshot = a.connect.snap
	snapshot.Queue = []string{"1", "2", "3", "4", "5", "6"}
	a.connect.radioRetryAt = time.Time{}
	connectTestEvent(t, a, "HTTP_OBSERVED", snapshot)
	feed(batch(7))
	if len(a.pl.Queue()) != 9 || len(client.calls) != 3 || client.calls[2]["action"] != "queue" || a.pl.RadioGeneration() != gen {
		t.Fatalf("second refill did not extend the queue: %d, %v", len(a.pl.Queue()), client.calls)
	}
}

// Earlier builds could upload the right songs without advancing the
// controller's version. Repair that matching list exactly once.
func TestConnectRadioRepairsMissingRoomListVersion(t *testing.T) {
	a := newTestApp()
	a.pl.Cue([]music.Track{privateSong("1", "一"), privateSong("2", "二"), privateSong("3", "三")})
	a.pl.AttachRadio(fmRadio(music.FMDefault), func(func([]music.Track)) {})
	client := connectTestRoom(a)
	a.connect.mode = "sync"
	a.connect.snap.ControllerVersion = 0
	a.connect.snap.Command.Playing = false
	a.connectRememberLocal()
	a.connectSyncRadioQueue()
	if len(client.calls) != 1 || client.calls[0]["action"] != "queue" || client.calls[0]["repairVersion"] != true {
		t.Fatalf("did not repair the unversioned room list: %v", client.calls)
	}
	snapshot := a.connect.snap
	snapshot.ControllerVersion = 1
	connectTestEvent(t, a, "HTTP_OBSERVED", snapshot)
	connectTestEvent(t, a, "QUEUE_SYNCED", map[string]any{"id": a.connect.request, "applied": true})
	if len(client.calls) != 1 || a.connect.pending != "" || a.pl.Radio() == "" {
		t.Fatalf("repair repeatedly published or ended radio: %v", client.calls)
	}
	// Merely seeing the updated tracks is insufficient if the version is
	// still older than the one sent to the service.
	snapshot.ControllerVersionPending = true
	connectTestEvent(t, a, "HTTP_OBSERVED", snapshot)
	if len(client.calls) != 2 || client.calls[1]["repairVersion"] != true {
		t.Fatalf("unconfirmed version was not retried: %v", client.calls)
	}
}

// A long-running radio keeps all its local recommendations while sharing a
// room-compatible subset containing the current track.
func TestConnectRadioLongQueueUsesWindow(t *testing.T) {
	a, loads := togetherLoadingApp(t)
	a.together.in = false
	var tracks []music.Track
	for i := 1; i <= 501; i++ {
		tr := loads.tracks[0]
		tr.ID = strconv.Itoa(i)
		tracks = append(tracks, tr)
	}
	a.pl.Cue(tracks)
	if a.connectTransfer() != nil {
		t.Fatal("regular playlist exceeds the room limit")
	}
	a.pl.AttachRadio(fmRadio(music.FMDefault), func(func([]music.Track)) {})
	v := a.connectTransfer()
	if v == nil || len(v["queue"].([]string)) != 500 || !slices.Contains(v["queue"].([]string), a.pl.Current().ID) || len(a.pl.Queue()) != 501 {
		t.Fatalf("wrong shared radio window: %v", v)
	}
	a.pl.Go(500, 0, false)
	loads.settle(t, a, 1)
	v = a.connectTransfer()
	if v == nil || len(v["queue"].([]string)) != 500 || !slices.Contains(v["queue"].([]string), "501") || len(a.pl.Queue()) != 501 {
		t.Fatalf("radio cannot advance past the room limit: %v", v)
	}
}

// If the phone has reached its short final playlist, Cloudy waits for the
// next radio batch and advances instead of waiting for the phone to loop.
func TestConnectRadioContinuesAtSharedListEnd(t *testing.T) {
	a, loads := togetherLoadingApp(t)
	a.together.in = false
	a.pl.Cue(loads.tracks[:1])
	a.pl.Hold(time.Second)
	client := connectTestRoom(a)
	a.connect.mode = "sync"
	a.connect.snap.Queue = []string{"1"}
	var feed func([]music.Track)
	a.pl.AttachRadio(fmRadio(music.FMDefault), func(got func([]music.Track)) { feed = got })
	a.pl.Changed = a.connectNoteLocal
	a.connectRememberLocal()
	if a.connectHoldAfterSong() || !a.connect.syncLead || feed == nil {
		t.Fatal("radio incorrectly waits for the phone's finite playlist")
	}
	a.pl.Next()
	a.connectPublishLocal()
	if len(client.calls) != 0 {
		t.Fatalf("published the ended song while awaiting the radio feed: %v", client.calls)
	}
	feed(loads.tracks[1:])
	loads.settle(t, a, 1)
	if a.pl.Current().ID != "2" || a.pl.Radio() == "" || len(client.calls) != 1 || client.calls[0]["action"] != "transfer" || client.calls[0]["song"] != "2" {
		t.Fatalf("the next batch did not continue synchronized playback: %v, %q, %v", a.pl.Current(), a.pl.Radio(), client.calls)
	}
}

// A Next command from a truncated phone list may point back to its first
// song, but the radio should advance to its real next song instead.
func TestConnectRadioPhoneNextDoesNotWrap(t *testing.T) {
	a, loads := togetherLoadingApp(t)
	a.together.in = false
	client := connectTestRoom(a)
	a.connect.mode = "sync"
	a.connect.snap.Queue = []string{"1"}
	a.pl.AttachRadio(fmRadio(music.FMDefault), func(func([]music.Track)) {})
	a.pl.Changed = a.connectNoteLocal
	a.connectRememberLocal()
	connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "1", "former": "1", "playing": "PLAY", "type": "NEXT", "actor": "phone-main", "serverSeq": 2})
	loads.settle(t, a, 1)
	if a.pl.Current().ID != "2" || a.pl.Radio() == "" || len(client.calls) != 1 || client.calls[0]["song"] != "2" {
		t.Fatalf("phone wrapped the radio playlist: %v, %v", a.pl.Current(), client.calls)
	}
}

// An explicit remote selection outside the radio's songs remains a normal
// playlist transition, which really ends the local radio.
func TestConnectRadioAllowsDifferentPhonePlaylist(t *testing.T) {
	a, loads := togetherLoadingApp(t)
	a.together.in = false
	connectTestRoom(a)
	a.connect.mode = "sync"
	a.pl.AttachRadio(fmRadio(music.FMDefault), func(func([]music.Track)) {})
	newTrack := loads.tracks[0]
	newTrack.ID = "4"
	a.connect.snap.Queue = []string{"4"}
	a.connect.snap.Command = &connect.Playback{Song: "4", Actor: "phone-main", ServerSeq: 3, Playing: true}
	a.connectLoaded("4", []string{"4"}, []music.Track{newTrack}, "sync", nil)
	loads.settle(t, a, 1)
	if a.pl.Radio() != "" || a.pl.Current().ID != "4" || len(a.pl.Queue()) != 1 {
		t.Fatalf("explicit different playlist stayed on the FM: %q, %v", a.pl.Radio(), a.pl.Queue())
	}
}

// Restarting Cloudy must recognise the same room as a cross-device room,
// without starting the main account's ordinary Together polling loop.
func TestConnectRestartRestoresBoundRoom(t *testing.T) {
	for _, mode := range []string{"legacy", "sync", "phone", "local", ""} {
		t.Run(mode, func(t *testing.T) {
			a := newTestApp()
			a.profile = &music.Account{ID: "1"}
			a.pl.Cue([]music.Track{privateSong("1", "一"), privateSong("2", "二")})
			a.pl.Share(a.pl.Queue(), nil, playerMode(music.RoomOrderLoop), 0, 0, false)
			a.pl.Changed = a.connectNoteLocal
			secrets := &memorySecrets{}
			client := &testConnectClient{closed: make(chan struct{})}
			oldSecrets, oldAvailable, oldStart := connectSecrets, connectAvailable, startConnectClient
			connectSecrets, connectAvailable = secrets, func() bool { return true }
			startConnectClient = func(func(connect.Event)) (connectClient, error) { return client, nil }
			t.Cleanup(func() { connectSecrets, connectAvailable, startConnectClient = oldSecrets, oldAvailable, oldStart })
			a.connect.main = "1"
			_ = secrets.Set(a.connectKey(), []byte("synthetic"))
			if mode != "legacy" {
				b, _ := json.Marshal(connectPreference{Room: "same", Mode: mode})
				_ = secrets.Set(a.connectPreferenceKey(), b)
			}
			room := together.Room{ID: "same", Members: []music.User{{ID: "1"}, {ID: "2"}}, Connected: true}
			if !a.connectRestore(&room) || a.inTogether() || len(client.calls) != 1 || client.calls[0]["restoreOnly"] != true || client.calls[0]["expectedRoom"] != "same" {
				t.Fatalf("startup did not restore the saved binding: %+v, calls %v", a.connect, client.calls)
			}
			connectTestEvent(t, a, "CONTROLLER_SIGNED_IN", map[string]any{"name": "controller", "session": "synthetic"})
			snap := connect.Snapshot{RoomID: "same", Status: "CONNECTED", RoomPresent: true, MainPresent: true, ControllerPresent: true, Queue: []string{"1", "2"}, Mode: music.RoomOrderLoop, Command: &connect.Playback{Song: "1", Actor: "phone-main", Progress: 10000, ServerSeq: 2}}
			connectTestEvent(t, a, "JOIN_RESULT", snap)
			snap.NIMConnected = true
			connectTestEvent(t, a, "HTTP_OBSERVED", snap)
			want := mode
			if mode == "legacy" {
				want = "sync"
			}
			if a.inTogether() || a.together.stop != nil || !a.connectReady() || a.connect.mode != want || a.connect.restoring || len(client.calls) != 1 {
				t.Fatalf("wrong mode or room after restart: %+v, calls %v", a.connect, client.calls)
			}
			if want == "sync" {
				connectTestEvent(t, a, "NIM_EVENT", map[string]any{"song": "1", "type": "PROGRESS", "playing": "PAUSE", "actor": "phone-main", "serverSeq": 3, "progress": 23000})
				if a.connect.lastApplied != 3 || a.pl.Position() != 23*time.Second || len(client.calls) != 1 {
					t.Fatalf("phone seek did not reach the restored local player: %v, calls %v", a.pl.Position(), client.calls)
				}
				a.pl.Hold(30 * time.Second)
				a.connectNoteLocal()
				if len(client.calls) != 2 || client.calls[1]["action"] != "play" {
					t.Fatalf("local play did not reach the controller: %v", client.calls)
				}
				connectTestEvent(t, a, "CONFIRMED", map[string]any{"id": a.connect.request})
				a.pl.Hold(38 * time.Second)
				a.connectNoteLocal()
				if len(client.calls) != 3 || client.calls[2]["action"] != "seek" {
					t.Fatalf("local seek did not reach the controller: %v", client.calls)
				}
			}
		})
	}
}

// A room with a different partner must continue through ordinary Together.
func TestConnectRestartKeepsOrdinaryRoom(t *testing.T) {
	a := newTestApp()
	a.profile = &music.Account{ID: "1"}
	client := &testConnectClient{closed: make(chan struct{})}
	a.together.s = together.New(nil, "1", time.Now)
	room := together.Room{ID: "ordinary", Members: []music.User{{ID: "1"}, {ID: "3"}}, Connected: true}
	a.connect = connectState{client: client, main: "1", restoring: true, restoreRoom: &room, pending: "restore"}
	a.together.busy = "restore"
	connectTestEvent(t, a, "ROOM_NOT_FOUND", nil)
	defer a.togetherStop()
	if !a.inTogether() || a.together.room.ID != "ordinary" || a.connect.client != nil || a.together.busy != "" {
		t.Fatalf("ordinary room did not resume: %+v, %+v", a.together, a.connect)
	}
}

// A failed saved login retains the room so retrying does not ask for a link.
func TestConnectRestartRetryKeepsRoom(t *testing.T) {
	a := newTestApp()
	a.profile = &music.Account{ID: "1"}
	client := &testConnectClient{closed: make(chan struct{})}
	oldSecrets, oldAvailable, oldStart := connectSecrets, connectAvailable, startConnectClient
	connectSecrets, connectAvailable = &memorySecrets{}, func() bool { return true }
	startConnectClient = func(func(connect.Event)) (connectClient, error) { return client, nil }
	t.Cleanup(func() { connectSecrets, connectAvailable, startConnectClient = oldSecrets, oldAvailable, oldStart })
	room := together.Room{ID: "persisted"}
	a.connect = connectState{client: &testConnectClient{closed: make(chan struct{})}, main: "1", restoring: true, restoreRoom: &room, pending: "login", request: 1}
	a.together.busy = "restore"
	connectTestEvent(t, a, "ACTION_ERROR", map[string]any{"id": 1, "message": "expired"})
	if a.connect.client != nil || !a.connect.restoring || a.connect.restoreRoom != &room || a.inTogether() {
		t.Fatalf("failed login lost the existing room: %+v", a.connect)
	}
	a.connectStart()
	if len(client.calls) != 1 || client.calls[0]["expectedRoom"] != room.ID || client.calls[0]["restoreOnly"] != false {
		t.Fatalf("manual retry lost the room or prevented a new scan: %v", client.calls)
	}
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

// A phone that advanced, or explicitly paused, during the grace period keeps
// the authority it had before the local song ended.
func TestConnectSyncEndKeepsPhoneCommand(t *testing.T) {
	for _, command := range []connect.Playback{
		{Song: "2", Playing: true, ServerSeq: 2},
		{Song: "1", Playing: false, ServerSeq: 2},
	} {
		a := newTestApp()
		a.pl.Cue([]music.Track{privateSong("1", "一"), privateSong("2", "二")})
		a.pl.Hold(time.Second)
		connectTestRoom(a)
		a.connect.mode = "sync"
		a.connectHoldAfterSong()
		wait := a.connect.endWait
		a.pl.SetPlaying(false)
		a.connect.snap.Command = &command
		a.connectEndTimeout(wait)
		if a.connect.mode != "sync" || a.pl.Current().ID != "1" || a.pl.Playing() {
			t.Fatalf("overrode phone command %+v", command)
		}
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

// A controller command from the other computer follows on this desktop too;
// ending a song reports to the hub instead of advancing a second decoder.
func TestConnectHubFollowsDesktop(t *testing.T) {
	a := newTestApp()
	tracks := []music.Track{privateSong("1", "一"), privateSong("2", "二"), privateSong("3", "三")}
	a.pl.Share(tracks, nil, playerMode(music.RoomOrderLoop), 0, 0, false)
	c := connectTestRoom(a)
	a.connect.hub, a.connect.hubSelected, a.connect.hubOnline = true, true, true
	a.connect.mode = "sync"
	a.connect.snap.RoomID = "room"
	snapshot := a.connect.snap
	snapshot.HubShared, snapshot.HubPhoneConnected, snapshot.HubPhoneRoom = true, true, true
	snapshot.Command = &connect.Playback{Song: "1", Progress: 8000, Playing: false, Type: "PROGRESS", Actor: "controller", ServerSeq: 2}
	connectTestEvent(t, a, "HTTP_OBSERVED", snapshot)
	if a.pl.Position() != 8*time.Second || a.pl.Playing() {
		t.Fatalf("desktop control not followed: %s", a.pl.Position())
	}
	if !a.connectHoldAfterSong() || len(c.calls) != 1 || c.calls[0]["action"] != "ended" || c.calls[0]["hubSeq"] != int64(2) {
		t.Fatalf("local decoder attempted independent end: %v", c.calls)
	}
}

// An explicit desktop rejoin uploads that desktop's playlist and position;
// an incoming phone snapshot while the upload is pending cannot replace it.
func TestConnectHubManualJoinUsesLocalPlayback(t *testing.T) {
	a := newTestApp()
	a.pl.Cue([]music.Track{privateSong("10", "本机一"), privateSong("20", "本机二")})
	a.pl.Hold(7 * time.Second)
	c := connectTestRoom(a)
	a.connect.hub, a.connect.hubOnline = true, true
	a.connect.snap.RoomID = "room"
	a.connect.mode = ""
	a.connectHubSelect()
	if len(c.calls) != 2 || c.calls[0]["action"] != "hub-select" || c.calls[1]["action"] != "transfer" || c.calls[1]["song"] != "10" || c.calls[1]["progress"] != int64(7000) {
		t.Fatalf("manual join did not use local source: %v", c.calls)
	}
	connectTestEvent(t, a, "HTTP_OBSERVED", a.connect.snap)
	if a.pl.Current().ID != "10" || a.connect.pending != "hub-join-cloudy" || len(c.calls) != 2 {
		t.Fatal("phone snapshot replaced pending local choice")
	}
}

// A phone-created room continues from its playback state without uploading a
// desktop's stored session; choosing the phone explicitly is the same path.
func TestConnectHubPhoneRoomUsesPhonePlayback(t *testing.T) {
	for _, manual := range []bool{false, true} {
		a := newTestApp()
		a.pl.Share([]music.Track{privateSong("1", "一"), privateSong("2", "二"), privateSong("3", "三")}, nil, playerMode(music.RoomOrderLoop), 0, 0, false)
		c := connectTestRoom(a)
		a.connect.hub, a.connect.hubOnline, a.connect.hubSelected = true, true, !manual
		a.connect.snap.RoomID = "room"
		a.connect.snap.Command = &connect.Playback{Song: "1", Playing: false, Progress: 5000, Actor: "phone-main", ServerSeq: 2}
		if manual {
			a.connectHubJoin(false)
		} else {
			a.connect.mode = "sync"
			connectTestEvent(t, a, "HTTP_OBSERVED", a.connect.snap)
		}
		if a.pl.Position() != 5*time.Second || a.pl.Playing() {
			t.Fatal("phone's position was not adopted")
		}
		if len(c.calls) > 1 || len(c.calls) == 1 && c.calls[0]["action"] != "hub-select" {
			t.Fatalf("phone source emitted a desktop transfer: %v", c.calls)
		}
	}
}

// A transfer acknowledgement arrives before the corresponding hub snapshot;
// observing the previous queue at that instant must not echo a second seek.
func TestConnectHubNativeAcknowledgementWaitsForSnapshot(t *testing.T) {
	a := newTestApp()
	a.pl.Cue([]music.Track{privateSong("10", "一"), privateSong("20", "二")})
	a.pl.AttachRadio(fmRadio(music.FMExplore), func(func([]music.Track)) {})
	a.pl.Hold(6 * time.Second)
	c := connectTestRoom(a)
	a.connect.hub, a.connect.mode, a.connect.pending, a.connect.request = true, "sync", "sync-transfer", 3
	a.connect.snap.RoomID = "room"
	connectTestEvent(t, a, "TRANSFERRED", map[string]any{"id": 3, "song": "10", "playing": true, "progress": 0, "actor": "controller", "serverSeq": 2})
	if len(c.calls) != 0 || a.pl.Position() != 6*time.Second {
		t.Fatalf("acknowledgement rewound or republished playback: %s, %v", a.pl.Position(), c.calls)
	}
}

// Exiting the shared group only pauses this PC and informs the hub.
func TestConnectHubDevicePanel(t *testing.T) {
	a := newTestApp()
	c := connectTestRoom(a)
	a.connect.hub, a.connect.hubOnline, a.connect.hubSelected = true, true, true
	a.connect.mode = "sync"
	a.connect.hubDevices = []connecthub.DeviceStatus{{ID: "company", Name: "公司电脑", Online: true, Sync: true}, {ID: "home", Name: "家里电脑", Online: true, Sync: true}}
	a.connect.snap.HubShared, a.connect.snap.HubPhoneConnected, a.connect.snap.HubPhoneRoom = true, true, true
	available := connectAvailable
	connectAvailable = func() bool { return true }
	defer func() { connectAvailable = available }()
	a.motion = motionOff
	tt := ui.NewTester(a.view, 1100, 620)
	tt.Frame()
	if err := tt.Click("跨设备播放"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if err := tt.Click("退出本机同步"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.connect.hubSelected || a.connect.mode != "" || len(c.calls) != 1 || c.calls[0]["action"] != "hub-select" || c.calls[0]["sync"] != false {
		t.Fatalf("wrong device action: %+v", c.calls)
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
		waiting                              bool
		restoring, restoreFailed             bool
		hub, hubOffline, hubDetached         bool
		width                                int
	}{
		{name: "light", room: true, width: 1280},
		{name: "waiting-auto", waiting: true, width: 900},
		{name: "dark-narrow", dark: true, room: true, width: 900},
		{name: "now-playing-reconnect", dark: true, nowPlaying: true, room: true, disconnected: true, width: 1100},
		{name: "signed-out", width: 900},
		{name: "restart-restoring", restoring: true, width: 900},
		{name: "restart-retry-dark", dark: true, restoring: true, restoreFailed: true, width: 900},
		{name: "hub-light", room: true, hub: true, width: 1100},
		{name: "hub-dark-offline", room: true, hub: true, hubOffline: true, dark: true, width: 900},
		{name: "hub-now-playing", room: true, hub: true, dark: true, nowPlaying: true, width: 1100},
		{name: "hub-detached-light", room: true, hub: true, hubDetached: true, width: 1100},
		{name: "hub-detached-dark", room: true, hub: true, hubDetached: true, dark: true, width: 900},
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
			if scene.room || scene.waiting {
				connectTestRoom(a)
				a.connect.mode = "sync"
				a.connect.snap.Command.Progress = 38000
				a.profile = &music.Account{ID: "1", Name: "测试账号"}
				if scene.waiting {
					a.connect.mode = ""
					a.connect.snap = connect.Snapshot{}
					a.settings.ConnectAuto = true
				}
				if scene.disconnected {
					a.connect.snap.NIMConnected = false
					a.connect.status = "连接暂时中断，正在重试"
				}
			}
			if scene.restoring {
				a.profile = &music.Account{ID: "1", Name: "测试账号"}
				a.connect.restoring = true
				a.connect.pending, a.connect.status = "login", "正在恢复跨设备连接…"
				if scene.restoreFailed {
					a.connect.pending, a.connect.status = "", "小号登录已失效，请重新连接小号"
				}
			}
			if scene.hub {
				a.connect.hub, a.connect.hubOnline, a.connect.hubSelected = true, true, true
				a.connect.hubDevices = []connecthub.DeviceStatus{{ID: "company", Name: "公司电脑", Online: true, Sync: true}, {ID: "home", Name: "家里电脑", Online: true, Sync: true}}
				a.connect.snap.HubShared = true
				a.connect.snap.HubPhoneConnected, a.connect.snap.HubPhoneRoom = !scene.hubOffline, !scene.hubOffline
				if scene.hubDetached {
					a.connect.hubSelected = false
					a.connect.mode = ""
					a.connect.hubDevices[1].Sync = false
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
