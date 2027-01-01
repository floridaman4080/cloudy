package app

import (
	"testing"

	"github.com/nya-owo/cloudy/internal/music"
	"github.com/nya-owo/cloudy/internal/together"
)

// Discovery only joins a waiting room of the main account or a room already
// shared with its controller, and remembers an explicitly disconnected room.
func TestConnectDiscoveredRoom(t *testing.T) {
	for _, tc := range []struct {
		name, creator, status, room, skip string
		members                           []string
		auto, enabled, join               bool
	}{
		{name: "manual", creator: "1", status: "NOT_CONNECTED", room: "waiting", members: []string{"1"}, join: true},
		{name: "automatic", creator: "1", status: "NOT_CONNECTED", room: "waiting", members: []string{"1"}, auto: true, enabled: true, join: true},
		{name: "disabled", creator: "1", status: "NOT_CONNECTED", room: "waiting", members: []string{"1"}, auto: true},
		{name: "other creator", creator: "3", status: "NOT_CONNECTED", room: "other", members: []string{"1"}},
		{name: "other partner", creator: "1", status: "CONNECTED", room: "occupied", members: []string{"1", "3"}, auto: true, enabled: true},
		{name: "existing controller", creator: "1", status: "CONNECTED", room: "same", members: []string{"2", "1"}, join: true},
		{name: "explicit disconnect", creator: "1", status: "NOT_CONNECTED", room: "old", skip: "old", members: []string{"1"}, auto: true, enabled: true},
		{name: "next room", creator: "1", status: "NOT_CONNECTED", room: "new", skip: "old", members: []string{"1"}, auto: true, enabled: true, join: true},
		{name: "manual rejoin", creator: "1", status: "NOT_CONNECTED", room: "old", skip: "old", members: []string{"1"}, join: true},
		{name: "no room"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp()
			a.profile = &music.Account{ID: "1"}
			c := &testConnectClient{closed: make(chan struct{})}
			a.connect = connectState{client: c, main: "1", name: "controller", controller: "2", skippedRoom: tc.skip, pending: "discover"}
			a.settings.ConnectAuto = tc.enabled
			state := music.RoomState{Status: tc.status}
			if tc.room != "" {
				state.Room = &music.Room{ID: tc.room, Creator: tc.creator}
				for _, id := range tc.members {
					state.Room.Users = append(state.Room.Users, music.User{ID: id})
				}
			}
			a.connectDiscovered(state, nil, tc.auto)
			if !tc.join {
				if len(c.calls) != 0 || a.connect.pending != "" {
					t.Fatalf("unexpected join: %v", c.calls)
				}
				return
			}
			if len(c.calls) != 1 || c.calls[0]["action"] != "join-room" ||
				c.calls[0]["room"] != tc.room || c.calls[0]["inviter"] != "1" || a.connect.pending != "join" {
				t.Fatalf("wrong direct join: %v", c.calls)
			}
		})
	}
}

// On restart a bound controller keeps the phone's solo room available for
// discovery instead of starting a competing ordinary Together session.
func TestConnectRestartWaitingRoom(t *testing.T) {
	a := newTestApp()
	a.profile = &music.Account{ID: "1"}
	c := &testConnectClient{closed: make(chan struct{})}
	room := &together.Room{ID: "waiting", Creator: "1", Members: []music.User{{ID: "1"}}}
	a.connect = connectState{client: c, main: "1", name: "controller", controller: "2", restoring: true, restoreRoom: room, pending: "restore"}
	a.together.busy = "restore"
	connectTestEvent(t, a, "ROOM_NOT_FOUND", nil)
	if a.inTogether() || a.connect.client != c || a.connect.restoring || a.together.busy != "" {
		t.Fatalf("waiting phone room became ordinary Together: %+v", a.connect)
	}
	a.connect.link = "https://st.music.163.com/listen-together/share/?roomId=waiting"
	a.connectJoin()
	if len(c.calls) != 1 || c.calls[0]["action"] != "join" || c.calls[0]["link"] != a.connect.link {
		t.Fatalf("manual link path no longer works: %v", c.calls)
	}
}

// A restored binding starts checking only when automatic connection is
// enabled, and ending or stopping a connection controls the timer.
func TestConnectAutoDiscoveryLifecycle(t *testing.T) {
	a := newTestApp()
	oldSecrets := connectSecrets
	connectSecrets = &memorySecrets{}
	t.Cleanup(func() { connectSecrets = oldSecrets })
	a.profile = &music.Account{ID: "1"}
	c := &testConnectClient{closed: make(chan struct{})}
	a.connect = connectState{client: c, main: "1", name: "controller", controller: "2"}
	t.Cleanup(a.connectStopDiscovery)
	connectTestEvent(t, a, "ROOM_NOT_FOUND", nil)
	if a.connect.discoverTimer != nil {
		t.Fatal("automatic discovery started without opting in")
	}
	a.settings.ConnectAuto = true
	connectTestEvent(t, a, "ROOM_NOT_FOUND", nil)
	first := a.connect.discoverTimer
	if first == nil {
		t.Fatal("automatic discovery was not scheduled")
	}
	connectTestEvent(t, a, "JOIN_RESULT", map[string]any{
		"roomId": "room", "roomPresent": true, "mainPresent": true,
		"controllerPresent": true, "status": "CONNECTED",
	})
	if a.connect.discoverTimer != nil {
		t.Fatal("discovery continued while attached")
	}
	a.connectLeave()
	if a.connect.skippedRoom != "room" {
		t.Fatal("explicitly disconnected room was not remembered")
	}
	connectTestEvent(t, a, "ROOM_ENDED", nil)
	if a.connect.discoverTimer == nil || a.connect.discoverTimer == first {
		t.Fatal("automatic discovery did not resume for a new room")
	}
	a.connectStop()
	if a.connect.discoverTimer != nil || a.connect.client != nil {
		t.Fatal("stopping the controller did not cancel discovery")
	}
}
