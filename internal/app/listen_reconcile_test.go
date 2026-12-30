package app

import (
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/nya-owo/cloudy/internal/music"
)

// Local reports match the detailed computer end time once. A nearby mobile
// play of the same song and two simultaneous remote devices stay distinct.
func TestListenReconcilesCrossDeviceEvents(t *testing.T) {
	start := time.Date(2026, 12, 27, 10, 0, 0, 0, beijing)
	x := fixtureTrack(7, music.Track{Name: "repeat", Duration: 180000})
	y := fixtureTrack(8, music.Track{Name: "mobile", Duration: 200000})
	z := fixtureTrack(9, music.Track{Name: "remote", Duration: 150000})
	mine := playAt(x, start, 180, "")
	mine.Told = true
	end := func(s int) int64 { return start.Add(time.Duration(s) * time.Second).UnixMilli() }
	full := []music.Listen{
		{Track: x, At: end(180) - 600, DeviceID: "local-pc", Kind: "pc", Effective: true},
		{Track: x, At: end(330), DeviceID: "mobile-alias", Effective: true},
		{Track: y, At: end(560), DeviceID: "mobile-alias", Effective: true},
		{Track: y, At: end(800), DeviceID: "mobile-alias", Effective: true},
		{Track: z, At: end(1000), DeviceID: "other-pc", Kind: "pc", Effective: true},
		{Track: z, At: end(1000), DeviceID: "third-pc", Kind: "pc", Effective: true},
	}
	recent := []music.Play{
		{Track: x, At: end(150), Device: "iphone"},
		{Track: y, At: end(600), Device: "iphone"},
	}
	plays, pending := reconcileListening([]listenEntry{mine}, nil, full, recent)
	if len(plays) != 6 || len(pending) != 0 {
		t.Fatalf("plays %v, pending %v", plays, pending)
	}
	r := buildReport(plays, weekStartOf(start), 1)
	if r.phone != 3 || r.computer != 3 || r.other != 0 || r.count != 6 {
		t.Fatalf("report phone=%d computer=%d other=%d count=%d", r.phone, r.computer, r.other, r.count)
	}
	for _, p := range plays {
		if p.DevID == "mobile-alias" && p.Platform != "iphone" {
			t.Fatalf("uncorroborated mobile platform: %+v", p)
		}
	}
	if again, waiting := reconcileListening(plays, pending, full, recent); !reflect.DeepEqual(again, plays) || len(waiting) != 0 {
		t.Fatalf("second sync changed the account: %+v, %+v", again, waiting)
	}
}

// The current and previous week show the same confirmed counts, pending
// observations and actual account time as the ledger; cumulative time uses
// the very same official figures.
func TestListenWeeklyUI(t *testing.T) {
	for _, mode := range []struct {
		name  string
		dark  bool
		width float32
	}{{"light", false, 1440}, {"dark", true, 1440}, {"narrow", false, 900}} {
		t.Run(mode.name, func(t *testing.T) {
			a := newTestApp()
			a.profile = &music.Account{ID: "42", Name: "听众"}
			a.route = route{page: pageWeek}
			now := time.Now()
			start := weekStartOf(now)
			last := start.AddDate(0, 0, -7)
			x := fixtureTrack(1, music.Track{Name: "轨迹", Duration: 180000})
			y := fixtureTrack(2, music.Track{Name: "海边", Duration: 210000})
			here := playAt(x, start.Add(time.Hour), 148, "")
			phone := playAt(y, start.Add(2*time.Hour), 210, "other")
			phone.DevID, phone.Platform = "mobile", "iphone"
			unknown := playAt(x, start.Add(3*time.Hour), 180, "other")
			unknown.DevID = "unknown"
			previous := playAt(x, last.Add(time.Hour), 180, "pc")
			previous.DevID = "old-pc"
			withPlays(a, here, phone, unknown, previous)
			a.listen.pending = []listenEntry{playAt(y, start.Add(4*time.Hour), 210, "iphone")}
			a.listen.netWeeks = map[int64]netWeek{
				start.Unix(): {OK: true, at: now, Days: [7]int{521}},
				last.Unix():  {OK: true, at: now, Days: [7]int{120}},
			}
			a.listen.allAt = now
			a.listen.total.Songs = 100
			tt := ui.NewTester(a.view, mode.width, 1100)
			tt.SetDark(mode.dark)
			settle(tt)
			if _, ok := tt.Find("刷新听歌记录"); !ok {
				t.Fatal("weekly refresh control is missing")
			}
			if !tt.HasText("8 小时 43 分") || !tt.HasText("电脑 33%") || !tt.HasText("手机 33% · 未知 34%") || !tt.HasText("还有 1 条跨设备最近播放待确认有效性，确认后会计入歌曲统计。") {
				t.Fatalf("weekly figures: %v", tt.Texts())
			}
			if os.Getenv("NM_FIX_FRAMES") != "" {
				saveFixFrame(t, tt, "weekly-"+mode.name+".png")
			}
			if err := tt.Click("往期"); err != nil {
				t.Fatal(err)
			}
			settle(tt)
			if !tt.HasText("2 小时") {
				t.Fatal("previous week lost the official duration")
			}
			if os.Getenv("NM_FIX_FRAMES") != "" {
				saveFixFrame(t, tt, "weekly-past-"+mode.name+".png")
			}
			if err := tt.Click("全部"); err != nil {
				t.Fatal(err)
			}
			settle(tt)
			if !tt.HasText("10 小时 43 分") {
				t.Fatalf("cumulative duration: %v", tt.Texts())
			}
			if os.Getenv("NM_FIX_FRAMES") != "" {
				saveFixFrame(t, tt, "weekly-all-"+mode.name+".png")
			}
		})
	}
}

// Recent-only observations survive a failed or empty detail request, and
// disappear when the full record identifies them as valid or invalid.
func TestListenPendingResolvesAndPersists(t *testing.T) {
	dir := t.TempDir()
	old := listenDir
	listenDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { listenDir = old })
	t.Cleanup(ledgerWrites.pending.Wait)
	a := newTestApp()
	a.profile = &music.Account{ID: "42"}
	start := time.Date(2026, 12, 27, 10, 0, 0, 0, beijing)
	x := fixtureTrack(1, music.Track{Duration: 180000})
	y := fixtureTrack(2, music.Track{Duration: 200000})
	recent := []music.Play{{Track: x, At: start.UnixMilli(), Device: "iphone"}, {Track: y, At: start.Add(time.Hour).UnixMilli(), Device: "android"}}
	a.mergeListening(nil, recent)
	if l := a.ledger(); len(l.plays) != 0 || len(l.pending) != 2 {
		t.Fatalf("ledger %+v", l)
	}
	if r := a.report(weekStartOf(start)); r.count != 0 || r.pending != 2 || r.secs != 0 {
		t.Fatalf("pending counted in report: %+v", r)
	}
	a.listen.loaded = false
	if l := a.ledger(); len(l.pending) != 2 {
		t.Fatalf("pending did not survive reload: %+v", l.pending)
	}
	full := []music.Listen{
		{Track: x, At: start.Add(179 * time.Second).UnixMilli(), DeviceID: "p", Effective: true},
		{Track: y, At: start.Add(time.Hour + 2*time.Second).UnixMilli(), DeviceID: "q", Effective: false},
	}
	a.mergeListening(full, nil)
	r := a.report(weekStartOf(start))
	if r.count != 1 || r.phone != 1 || r.pending != 0 || r.secs != 180 {
		t.Fatalf("resolved report %+v", r)
	}
	ledgerWrites.pending.Wait()
	if got, _ := readLedger(42); len(got) != 1 || got[0].Platform != "iphone" || !got[0].isDetailed() {
		t.Fatalf("saved ledger %+v", got)
	}
	if pending := readPendingListens(42); len(pending) != 0 {
		t.Fatalf("resolved pending survived: %+v", pending)
	}
}

// An actual effective computer event can confirm an apparently failed local
// upload, while an independent mobile event or unknown OS stays separate.
func TestListenLocalConfirmationAndUnknownDevice(t *testing.T) {
	start := time.Date(2026, 12, 27, 10, 0, 0, 0, beijing)
	x := fixtureTrack(1, music.Track{Duration: 180000})
	y := fixtureTrack(2, music.Track{Duration: 200000})
	local := playAt(x, start, 148, "")
	untold := playAt(y, start.Add(time.Hour), 75, "")
	full := []music.Listen{
		{Track: x, At: start.Add(148*time.Second).UnixMilli() - 700, DeviceID: "pc", Kind: "pc", Effective: true},
		{Track: x, At: start.Add(148 * time.Second).UnixMilli(), DeviceID: "phone", Kind: "phone", Effective: true},
		{Track: y, At: start.Add(time.Hour + 75*time.Second).UnixMilli(), DeviceID: "unknown", Effective: true},
	}
	plays, _ := reconcileListening([]listenEntry{local, untold}, nil, full, nil)
	if len(plays) != 4 || !plays[0].Told || plays[2].Told {
		t.Fatalf("local confirmation %+v", plays)
	}
	r := buildReport(plays, weekStartOf(start), 1)
	if r.phone != 1 || r.computer != 2 || r.other != 1 {
		t.Fatalf("devices %+v", r)
	}
	secs, days := netWeekHeard(r, netWeek{OK: true, Days: [7]int{521}})
	if secs != 521*60+75 || days[0] != secs {
		t.Fatalf("official duration %d, daily %v", secs, days)
	}
}
