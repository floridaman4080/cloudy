package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nya-owo/cloudy/internal/music"
)

const roomFMRadio = "fm:ROOM"

func isPersonalFM(name string) bool { return strings.HasPrefix(name, "fm:") }

// The primary account is the only account whose native FM replacement can
// establish the correct recommendation owner. The small account continues
// to handle confirmed playback commands through the realtime controller.
func publishNativeFM(ctx context.Context, api music.Together, native music.NativeFMRoom, main, room string, list music.RoomList, preserve bool) error {
	state, err := api.Status(ctx)
	if err != nil {
		return err
	}
	if state.Room == nil || state.Room.ID != room || !slices.ContainsFunc(state.Room.Users, func(u music.User) bool { return u.ID == main }) {
		return errors.New("主账号已不在当前跨设备房间")
	}
	current, err := api.Sync(ctx, room)
	if err != nil {
		return err
	}
	if current.List != nil {
		if preserve && len(current.List.Display) <= 500 {
			merged := slices.Clone(current.List.Display)
			for _, id := range list.Display {
				if !slices.Contains(merged, id) {
					merged = append(merged, id)
				}
			}
			if len(merged) <= 500 {
				list.Display, list.Random = merged, merged
			}
		}
		own := int64(0)
		for _, v := range current.List.Versions {
			if v.User == main {
				own = max(own, v.Version)
			} else {
				list.Versions = append(list.Versions, v)
			}
		}
		list.Versions = append(list.Versions, music.RoomVersion{User: main, Version: own + 1})
	} else {
		list.Versions = append(list.Versions, music.RoomVersion{User: main, Version: 1})
	}
	return native.ReplaceFM(ctx, main, room, list)
}

func (a *app) connectWantsNativeFM() bool {
	if !isPersonalFM(a.pl.Radio()) || a.connect.snap.RoomID == "" {
		return false
	}
	// The hub publishes FM through its own bundled, verified NetEase adapter.
	// A desktop plugin update must not silently turn this into an ordinary list.
	if a.connect.hub {
		return true
	}
	extensions := accountExtensions()
	return extensions.NativeFMRoom != nil && extensions.Together != nil
}

func (a *app) connectUseRoomFM() {
	name := a.pl.Radio()
	if !isPersonalFM(name) {
		name = roomFMRadio
	}
	a.pl.UseRoomRadio(name, a.radioFeed(name))
}

// An explicit exit from FM is a source change even if the current song and
// list have not yet changed. Clear the native room mode through the normal
// list path and do not restore FM from a preceding status response.
func (a *app) connectExitNativeFM() {
	r := &a.connect
	if r.mode != "sync" {
		return
	}
	r.clearNativeFM = true
	if r.pending != "" || !a.connectReady() || time.Now().Before(r.radioRetryAt) {
		return
	}
	if r.snap.ListMode != "FM" {
		r.clearNativeFM = false
		return
	}
	if v := a.connectTransfer(); v != nil {
		v["action"], v["clearFM"] = "queue", true
		r.radioRetryAt = time.Now().Add(3 * time.Second)
		a.connectRememberLocal()
		a.connectSendRaw("sync-radio-queue", v)
	}
}

func (a *app) connectSendNativeFM(purpose string, v map[string]any) bool {
	r := &a.connect
	song, _ := v["song"].(string)
	queue, _ := v["queue"].([]string)
	order, _ := v["random"].([]string)
	if len(order) == len(queue) && slices.Contains(order, song) {
		queue = order
	}
	v["queue"], v["random"], v["mode"] = queue, queue, music.RoomOrderLoop
	forceList, _ := v["nativeForceList"].(bool)
	if r.snap.NativeFM() && a.pl.RoomRadio() && slices.Contains(r.snap.Queue, song) && !forceList {
		v["nativeFM"] = true
		return a.connectSendRaw(purpose, v)
	}
	if r.client == nil || len(queue) == 0 || !slices.Contains(queue, song) {
		a.connectFail("当前私人漫游队列无法同步")
		return false
	}
	// Keep the file/playlist selection and the asynchronous account write
	// under the same generation checks as the rest of the controller.
	r.request++
	r.loadGen++
	r.loadSong, r.loadQueue = "", nil
	gen, req, choice := r.gen, r.request, a.pl.Choice()
	room, main, radioGen := r.snap.RoomID, r.main, a.pl.RadioGeneration()
	list := music.RoomList{Display: slices.Clone(queue), Random: slices.Clone(queue), Mode: music.RoomOrderLoop}
	api, native := accountExtensions().Together, accountExtensions().NativeFMRoom
	preserve := r.snap.NativeFM() && slices.Contains(r.snap.Queue, song) && !forceList
	r.pending, r.status = "native-fm", "正在同步原生私人漫游…"
	go func() {
		ctx, cancel := sourceContext()
		defer cancel()
		err := publishNativeFM(ctx, api, native, main, room, list, preserve)
		a.post(func() {
			if a.connect.gen != gen || r.request != req || r.pending != "native-fm" {
				return
			}
			r.pending = ""
			if a.pl.Choice() != choice || a.pl.RadioGeneration() != radioGen || a.pl.Current() == nil || a.pl.Current().ID != song {
				a.connectNoteLocal()
				return
			}
			if err != nil {
				// Preserve local playback and retry the native list, instead of
				// silently switching the phone back to an ordinary playlist.
				r.status = "原生私人漫游连接失败，正在等待重试"
				r.radioRetryAt = time.Now().Add(5 * time.Second)
				if purpose == "sync-publish" {
					r.syncDirty = true
					r.syncRetryAt = r.radioRetryAt
				}
				return
			}
			a.connectUseRoomFM()
			v["nativeFM"] = true
			if purpose != "phone" {
				v["progress"], v["playing"] = a.pl.Position().Milliseconds(), a.pl.Playing()
				// Room initialization can prepend a fresh server-recommended
				// batch after accepting the first local song. Keep the
				// transfer pending until the controller has reconciled it.
				if v["action"] == "transfer" {
					v["nativeInit"] = true
					v["observedAt"], v["duration"] = time.Now().UnixMilli(), a.pl.Duration().Milliseconds()
				}
			}
			a.connectSendRaw(purpose, v)
		})
	}()
	return true
}
