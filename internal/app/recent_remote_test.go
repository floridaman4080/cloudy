package app

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/nya-owo/cloudy/internal/music"
	"github.com/nya-owo/cloudy/internal/player"
)

// The newest play wins across devices, but a filtered device keeps the
// songs heard on it even when they were heard somewhere else later.
func TestRecentHistoryMergesAndFilters(t *testing.T) {
	x, y, z, w := song(1, "One"), song(2, "Two"), song(3, "Three"), song(4, "Four")
	other := x
	other.Source = "other"
	local := []playedSong{{Track: saved(x), At: 250}, {Track: saved(y), At: 200}, {Track: saved(z)}}
	remote := []music.Play{
		{Track: w, At: 300, Device: "pc"},
		{Track: x, At: 150, Device: "osx"},
		{Track: y, At: 200, Device: "iphone"},
		{Track: x, At: 400, Device: "iphone"},
		{Track: w, At: 250, Device: "windows"},
		{Track: other, At: 350, Device: "android"},
		{Track: z, At: 100, Device: ""},
		{At: 500, Device: "iphone"}, // an invalid song
	}
	keys := func(tracks []music.Track) []music.TrackKey {
		var out []music.TrackKey
		for _, tr := range tracks {
			out = append(out, tr.Key())
		}
		return out
	}
	for _, test := range []struct {
		device recentDevice
		want   []music.TrackKey
	}{
		{recentAll, []music.TrackKey{x.Key(), other.Key(), w.Key(), y.Key(), z.Key()}},
		{recentLocal, []music.TrackKey{x.Key(), y.Key(), z.Key()}},
		{recentIPhone, []music.TrackKey{x.Key(), y.Key()}},
		{recentMac, []music.TrackKey{x.Key()}},
		{recentWindows, []music.TrackKey{w.Key()}},
		{recentAndroid, []music.TrackKey{other.Key()}},
		{recentOther, []music.TrackKey{z.Key()}},
		{recentIPad, nil},
	} {
		got, stamps := recentHistory(local, remote, test.device)
		if !slices.Equal(keys(got), test.want) {
			t.Fatalf("%s history: %v", test.device.label(), keys(got))
		}
		if test.device == recentAll && (stamps[x.Key()].device != recentIPhone || stamps[x.Key()].at != 400 || stamps[y.Key()].device != recentLocal) {
			t.Fatalf("merged play metadata: %+v", stamps)
		}
	}
}

// Refresh failures keep the existing records, a different login cannot
// receive an old reply, and only remote state is discarded on account change.
func TestRecentAccountRefreshAndReset(t *testing.T) {
	a := newTestApp()
	a.profile = &music.Account{ID: "1"}
	x, y := song(1, "Local"), song(2, "Remote")
	a.recent.played = []playedSong{{Track: saved(x), At: 100}}
	a.recentAnswered(a.accountGen, []music.Play{{Track: y, At: 200, Device: "iphone"}}, nil)
	if got := a.recentSongs(); len(got) != 2 || got[0].Key() != y.Key() {
		t.Fatalf("combined history: %v", got)
	}
	a.filterRecent(recentIPhone)
	a.recent.fetching = true
	a.recentAnswered(a.accountGen, nil, errors.New("offline"))
	if got := a.recentSongs(); len(got) != 1 || got[0].Key() != y.Key() || a.recent.err == "" || a.recent.fetching {
		t.Fatalf("failed refresh: %v, %+v", got, a.recent)
	}
	oldGen := a.accountGen
	a.accountGen++
	a.recent.resetAccount()
	a.profile = &music.Account{ID: "2"}
	a.recentAnswered(oldGen, []music.Play{{Track: y, At: 300, Device: "iphone"}}, nil)
	if got := a.recentSongs(); len(got) != 1 || got[0].Key() != x.Key() || a.recent.device != recentAll || a.recent.err != "" {
		t.Fatalf("account changed: %v, %+v", got, a.recent)
	}
	a.recentAnswered(a.accountGen, nil, nil)
	if got := a.recentSongs(); len(got) != 1 || got[0].Key() != x.Key() {
		t.Fatalf("empty server history: %v", got)
	}
}

// Opening the recent page fetches account history only when signed in;
// refresh can be forced, but cannot duplicate a request already in flight.
func TestRecentPageRequestsAccountPlays(t *testing.T) {
	old := fetchRecentPlays
	defer func() { fetchRecentPlays = old }()
	asked := make(chan int, 2)
	fetchRecentPlays = func(limit int) ([]music.Play, error) {
		asked <- limit
		return nil, nil
	}
	a := newTestApp()
	a.route = route{page: pageRecent}
	a.load(a.route)
	if a.recent.fetching {
		t.Fatal("signed-out recent history started an account request")
	}
	a.profile = &music.Account{ID: "1"}
	a.load(a.route)
	a.refreshRecent(true)
	select {
	case limit := <-asked:
		if limit != 100 {
			t.Fatalf("recent plays limit %d", limit)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("opening the page did not request account plays")
	}
	a.recentAnswered(a.accountGen, nil, nil)
	a.load(a.route)
	if a.recent.fetching {
		t.Fatal("reopening immediately started another request")
	}
	a.refreshRecent(true)
	select {
	case <-asked:
	case <-time.After(2 * time.Second):
		t.Fatal("manual refresh did not request account plays")
	}
}

// Clearing local history leaves the account's plays available.
func TestRecentClearOnlyLocal(t *testing.T) {
	tempHistory(t)
	a := recentDeviceFixture()
	a.clearHistory()
	if len(a.recent.played) != 0 || len(a.recent.remote) != 4 || len(a.recentSongs()) != 4 {
		t.Fatalf("cleared history: %+v", a.recent)
	}
}

// The current song belongs to Cloudy even before it counts as a play.
func TestRecentCurrentSongOnlyOnLocalDevice(t *testing.T) {
	a := newTestApp()
	x, y := song(1, "Current"), song(2, "Phone")
	a.pl.Restore(player.Session{Queue: []music.Track{x}, Order: []int{0}, At: 0})
	a.recent.remote = []music.Play{{Track: y, At: 100, Device: "iphone"}}
	if got := a.recentSongs(); len(got) != 2 || got[0].Key() != x.Key() || !a.recentRowStamp(x.Key()).current {
		t.Fatalf("current song missing: %v", got)
	}
	a.filterRecent(recentIPhone)
	if got := a.recentSongs(); len(got) != 1 || got[0].Key() != y.Key() {
		t.Fatalf("current song in phone history: %v", got)
	}
}

func recentDeviceFixture() *app {
	a := newTestApp()
	a.settings = defaultSettings()
	a.profile = &music.Account{ID: "1", Name: "Listener"}
	a.route = route{page: pageRecent}
	stamp := time.Date(2026, 12, 29, 12, 0, 0, 0, time.Local).UnixMilli()
	track := func(id int64, name, artist string) music.Track {
		return fixtureTrack(id, music.Track{Name: name, Artists: []music.Artist{{Name: artist}}, Album: music.Album{Name: "某张专辑"}, Duration: 196000})
	}
	a.recent.played = []playedSong{
		{Track: saved(track(1, "本地播放的歌曲", "本地歌手")), At: stamp},
		{Track: saved(track(2, "两台设备听过的歌曲", "歌手 B")), At: stamp - 120000},
	}
	a.recent.remote = []music.Play{
		{Track: track(3, "手机刚刚听过的歌曲", "歌手 C"), At: stamp + 120000, Device: "iphone"},
		{Track: track(2, "两台设备听过的歌曲", "歌手 B"), At: stamp + 60000, Device: "iphone"},
		{Track: track(4, "电脑听过的歌曲", "歌手 D"), At: stamp - 30000, Device: "pc"},
		{Track: track(5, "平板听过的歌曲", "歌手 E"), At: stamp - 180000, Device: "ipad"},
	}
	a.recent.synced = time.UnixMilli(stamp)
	return a
}

// The filter switches the same list that playback and batch operations use.
func TestRecentDeviceFilterUI(t *testing.T) {
	a := recentDeviceFixture()
	tt := ui.NewTester(a.view, 1280, 820)
	tt.Frame()
	if err := chooseItem(tt, "筛选设备", "iPhone"); err != nil {
		t.Fatal(err)
	}
	if got := a.recentSongs(); a.recent.device != recentIPhone || len(got) != 2 || got[0].ID != "3" || got[1].ID != "2" {
		t.Fatalf("phone filter: %v, %v", a.recent.device, got)
	}
	if err := chooseItem(tt, "筛选设备", "本机 Cloudy"); err != nil {
		t.Fatal(err)
	}
	if got := a.recentSongs(); a.recent.device != recentLocal || len(got) != 2 || got[0].ID != "1" || got[1].ID != "2" {
		t.Fatalf("local filter: %v, %v", a.recent.device, got)
	}
	if err := chooseItem(tt, "筛选设备", "全部设备"); err != nil {
		t.Fatal(err)
	}
	if got := a.recentSongs(); a.recent.device != recentAll || len(got) != 5 || got[0].ID != "3" {
		t.Fatalf("all devices: %v, %v", a.recent.device, got)
	}
}

// An empty page, or an empty device after filtering, still has a way to
// refresh and return to a device with records.
func TestRecentEmptyStillShowsControls(t *testing.T) {
	a := newTestApp()
	a.settings = defaultSettings()
	a.route = route{page: pageRecent}
	tt := ui.NewTester(a.view, 1280, 820)
	settle(tt)
	if !tt.HasText("还没有播放记录：在 Cloudy 里听过的歌会出现在这里") {
		t.Fatalf("empty signed-out page: %v", tt.Texts())
	}
	a.profile = &music.Account{ID: "1"}
	a.recent.device = recentIPhone
	a.recent.invalidate()
	a.redraw()
	settle(tt)
	if !tt.HasText("该设备暂无播放记录") {
		t.Fatalf("empty device page: %v", tt.Texts())
	}
	if _, ok := tt.Find("筛选设备"); !ok {
		t.Fatal("empty device lost its filter")
	}
}

// Save optional frames of the combined list and the device filter for review.
func TestRecentDeviceFrames(t *testing.T) {
	if os.Getenv("NM_FIX_FRAMES") == "" {
		t.Skip("set NM_FIX_FRAMES to save frames")
	}
	for _, mode := range []struct {
		name  string
		dark  bool
		width float32
	}{{"light", false, 1280}, {"dark", true, 1280}, {"narrow", false, 840}} {
		a := recentDeviceFixture()
		tt := ui.NewTester(a.view, mode.width, 820)
		tt.SetDark(mode.dark)
		settle(tt)
		saveFixFrame(t, tt, "recent-"+mode.name+".png")
		if err := tt.Click("筛选设备"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		saveFixFrame(t, tt, "recent-filter-"+mode.name+".png")
	}
}
