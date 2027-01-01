package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"github.com/nya-owo/cloudy/internal/music"
	"github.com/nya-owo/cloudy/internal/store"
	"github.com/nya-owo/cloudy/internal/store/legacy"
)

// 听歌账本: every song the listener plays in Cloudy, each time it is
// played, kept per account and per week in the user data directory; and
// what they play on their other devices, from NetEase's full play record,
// filled in as Cloudy runs. The weeks are those of NetEase's 听歌足迹:
// Sunday to Saturday by Beijing's clock, its days turning at Beijing's
// midnight.
//
// Weekly time comes from NetEase plus unreported local listening
// (listen_netease.go).

// listenEntry is one play of a song.
type listenEntry struct {
	Track legacy.Saved `json:"t"`
	// At is when it started, in Cloudy; for other devices, when NetEase
	// says they played it. Unix milliseconds.
	At int64 `json:"at"`
	// Secs is how long it was heard; for other devices, how long it is.
	Secs int `json:"s"`
	// Dev is the device NetEase names (android, iphone, pc, osx…), or ""
	// for Cloudy on this computer.
	Dev string `json:"d,omitempty"`
	// DevID is the device's in NetEase's full play record, for the plays
	// filled in from it; and only for them.
	DevID string `json:"di,omitempty"`
	// Platform is the OS corroborated by the recent-play endpoint. Dev and
	// DevID retain the detailed record's identity across refreshes.
	Platform string `json:"platform,omitempty"`
	// Detailed distinguishes a full record even when the service omits its device ID.
	Detailed bool `json:"detailed,omitempty"`
	// Src is where Cloudy played it from (listenSources), if known.
	Src string `json:"src,omitempty"`
	// Told says NetEase was told of this play of Cloudy's, in a way it
	// keeps.
	Told bool `json:"n,omitempty"`
}

func (e *listenEntry) at() time.Time { return time.UnixMilli(e.At) }

// listenState is the signed-in account's ledger, and NetEase's figures of
// all their listening.
type listenState struct {
	uid       int64
	loaded    bool
	plays     []listenEntry   // all of them, the earliest first
	pending   []listenEntry   // recent plays whose effective status is still unknown
	discarded map[playID]bool // removals which an older disk snapshot must not restore
	// since is when Cloudy began keeping the account's plays, Unix ms.
	// Earlier plays can still contribute, but coverage is uncertain.
	since int64
	gen   int // changes with every play kept, for what is worked out from them

	syncAt     time.Time // when NetEase's play record was last asked for
	syncing    bool
	fullSynced bool // reconcile the available history once each account session
	ticking    bool // a sync every listenSyncEvery is set up

	// src is where the queue playing came from, and srcGen the player's
	// queue it is of.
	src    string
	srcGen int

	// NetEase's own: the all-time ranking and the listening total.
	all        []music.Ranked
	allList    []music.Track // all's tracks, made once for all
	total      music.ListenTotal
	allAt      time.Time
	allLoading bool
	// allTried is when they were last asked for, and allFailed whether they
	// did not all come then.
	allTried  time.Time
	allFailed bool

	// NetEase's figures of the weeks, by week start (listen_netease.go).
	netWeeks   map[int64]netWeek
	netLoading bool
	netGen     int

	reports map[int64]*weekReport // worked out, by week start, for gen
	repGen  int
}

const (
	// listenAfter is how long a song is heard before it counts, as NetEase
	// counts it.
	listenAfter = 30 * time.Second
	// listenSyncEvery is how often other devices' plays are filled in while
	// Cloudy runs.
	listenSyncEvery = 20 * time.Minute
)

// weekStartOf is the Sunday, Beijing's midnight, of the week t is in: the
// week of NetEase's 听歌足迹.
func weekStartOf(t time.Time) time.Time {
	b := t.In(beijing)
	y, m, d := b.Date()
	return time.Date(y, m, d-int(b.Weekday()), 0, 0, 0, 0, beijing)
}

// dayStartOf is Beijing's midnight starting the day t is in.
func dayStartOf(t time.Time) time.Time {
	y, m, d := t.In(beijing).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, beijing)
}

// listenDir is where the accounts' ledgers are kept; tests replace it.
var listenDir = func() (string, error) {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "listening"), nil
}

// listenAccount is whose ledger the plays go in: the signed-in account's,
// or nobody's (0).
func (a *app) listenAccount() int64 {
	if a.profile == nil {
		return 0
	}
	return a.uid()
}

// ledger is the signed-in account's plays, read from disk the first time.
func (a *app) ledger() *listenState {
	l := &a.listen
	uid := a.listenAccount()
	if l.loaded && l.uid == uid {
		return l
	}
	src, srcGen, ticking, was := l.src, l.srcGen, l.ticking, l.uid
	*l = listenState{uid: uid, loaded: true, src: src, srcGen: srcGen, ticking: ticking}
	plays, since := readLedger(uid)
	ledgerNote(uid, "load (account was %d): %s", was, weekSummary(plays, time.Now()))
	if since == 0 {
		// Keep the weeks already on disk. Their plays may predate full
		// coverage, so start coverage at repair time when the date is lost.
		// history.json is shared and cannot identify whose plays it kept.
		since = time.Now().UnixMilli()
		writeLedgerMeta(uid, since)
	}
	l.plays, l.since = plays, since
	l.pending = readPendingListens(uid)
	l.netWeeks = readNetWeeks(uid)
	l.gen++
	return l
}

// readLedger reads an account's plays, the earliest first, and when the
// ledger began, 0 if there is no valid metadata.
func readLedger(uid int64) ([]listenEntry, int64) {
	dir, err := listenDir()
	if err != nil {
		return nil, 0
	}
	dir = filepath.Join(dir, strconv.FormatInt(uid, 10))
	var meta struct {
		Since int64 `json:"since"`
	}
	metaPath := filepath.Join(dir, "meta.json")
	err = store.ReadJSON(store.Path(metaPath), &meta)
	if errors.Is(err, store.ErrCorrupt) {
		err = store.ReadJSON(metaPath, &meta) // the same, for an older Cloudy
	}
	if err != nil || meta.Since < 0 {
		meta.Since = 0
	}
	files, _ := filepath.Glob(filepath.Join(dir, "week-*.json"))
	// The rollback copy may have been removed by an older Cloudy.
	for _, name := range store.Weeks(dir) {
		if !slices.Contains(files, name) {
			files = append(files, name)
		}
	}
	var plays []listenEntry
	have := map[playID]int{}
	var old []string
	for _, f := range files {
		week := readWeek(f)
		// A file of the weeks before Sunday began them, or one an older
		// Cloudy on the same data wrote since: its plays go into the weeks
		// they are in now.
		if week != nil && !isWeekFile(filepath.Base(f)) && store.Path(f) == f {
			old = append(old, f)
		}
		for i := range week {
			id := idOf(&week[i])
			if j, ok := have[id]; ok {
				plays[j].Told = plays[j].Told || week[i].Told
				if plays[j].Platform == "" {
					plays[j].Platform = week[i].Platform
				}
				plays[j].Detailed = plays[j].Detailed || week[i].Detailed
				continue
			}
			have[id] = len(plays)
			plays = append(plays, week[i])
		}
	}
	sortPlays(plays)
	if len(old) > 0 {
		moveWeeks(uid, dir, plays, old)
	}
	return plays, meta.Since
}

// isWeekFile reports whether name is the file of a week as weeks are now:
// one starting on a Sunday.
func isWeekFile(name string) bool {
	day, err := time.ParseInLocation("2006-01-02", strings.TrimSuffix(strings.TrimPrefix(name, "week-"), ".json"), beijing)
	return err == nil && day.Weekday() == time.Sunday
}

// moveWeeks writes plays into the files of the weeks they are in, then
// takes away the old files, of weeks that began on another day. A week
// that fails to write keeps the old files, to try again the next time.
func moveWeeks(uid int64, dir string, plays []listenEntry, old []string) {
	byWeek := map[time.Time][]listenEntry{}
	for i := range plays {
		w := weekStartOf(plays[i].at())
		byWeek[w] = append(byWeek[w], plays[i])
	}
	for w, week := range byWeek {
		current, previous := weekRecords(week)
		err := store.Save(filepath.Join(dir, weekFile(w)), current, previous)
		if err != nil {
			log.Printf("listening: moving the weeks to Sunday: %v", err)
			return
		}
	}
	for _, f := range old {
		os.Remove(f)
	}
	ledgerNote(uid, "weeks now begin on Sunday: %d plays moved out of %d files", len(plays), len(old))
}

func sortPlays(plays []listenEntry) {
	slices.SortStableFunc(plays, func(x, y listenEntry) int {
		switch {
		case x.At < y.At:
			return -1
		case x.At > y.At:
			return 1
		}
		return 0
	})
}

// countsAsSong limits the legacy ledger and NetEase imports to songs and files.
func countsAsSong(t *music.Track) bool {
	return !t.IsEpisode() && (t.Source == music.NetEase && t.ID != "" || t.Source == music.Local && t.LocalPath != "")
}

// keptTrack is t as the ledger keeps it, without what changes or is long.
func keptTrack(t music.Track) legacy.Saved {
	return legacy.Saved{Track: legacy.Plain(t)}
}

func weekFile(start time.Time) string {
	return "week-" + start.Format("2006-01-02") + ".json"
}

// weeksOf is the weeks plays are in.
func weeksOf(plays []listenEntry) map[int64]bool {
	weeks := map[int64]bool{}
	for i := range plays {
		weeks[weekStartOf(plays[i].at()).Unix()] = true
	}
	return weeks
}

// writeLedgerWeeks writes the weeks of plays named, off the main thread.
func writeLedgerWeeks(uid int64, plays []listenEntry, weeks map[int64]bool) {
	dir, err := listenDir()
	if err != nil {
		return
	}
	dir = filepath.Join(dir, strconv.FormatInt(uid, 10))
	byWeek := map[int64][]listenEntry{}
	for i := range plays {
		w := weekStartOf(plays[i].at()).Unix()
		if weeks[w] {
			byWeek[w] = append(byWeek[w], plays[i])
		}
	}
	for w := range weeks {
		current, old := weekRecords(byWeek[w])
		path := filepath.Join(dir, weekFile(time.Unix(w, 0).In(beijing)))
		recordWrites.save(path, func() {
			if err := store.Save(path, current, old); err != nil {
				log.Printf("listening: %v", err)
			}
		})
	}
}

func writeLedgerMeta(uid int64, since int64) {
	dir, err := listenDir()
	if err != nil {
		return
	}
	meta := store.ListeningMeta{Since: since}
	if err := store.Save(filepath.Join(dir, strconv.FormatInt(uid, 10), "meta.json"), meta, meta); err != nil {
		log.Printf("listening: %v", err)
	}
}

// keepPlay adds a play to the ledger, and writes its week.
func (a *app) keepPlay(e listenEntry) {
	l := a.ledger()
	l.plays = append(l.plays, e)
	if n := len(l.plays); n > 1 && l.plays[n-2].At > e.At {
		sortPlays(l.plays)
	}
	l.gen++
	a.saveLedgerWeeks(map[int64]bool{weekStartOf(e.at()).Unix(): true}, nil)
}

// playID tells plays apart: the same song, started at the same moment, on
// the same device, is the one play.
type playID struct {
	song string
	at   int64
	dev  string
}

func idOf(e *listenEntry) playID {
	dev := e.Dev
	if e.DevID != "" {
		dev = "id:" + e.DevID
	}
	return playID{playKey(&e.Track.Track), e.At, dev}
}

// saveLedgerWeeks writes the weeks named of the signed-in account's ledger.
// What a week's file holds that the ledger has not, another copy of Cloudy
// on the same data wrote it: it comes into the ledger first, so that no
// write takes a play off the disk, but those of dropped, which the ledger
// let go of on purpose.
func (a *app) saveLedgerWeeks(weeks map[int64]bool, dropped map[playID]bool) {
	l := a.ledger()
	if l.discarded == nil && len(dropped) > 0 {
		l.discarded = make(map[playID]bool)
	}
	for id := range dropped {
		l.discarded[id] = true
	}
	for _, p := range l.plays {
		delete(l.discarded, idOf(&p))
	}
	if lost := missingFromWeeks(l.uid, l.plays, weeks, l.discarded); len(lost) > 0 {
		ledgerNote(l.uid, "week files held %d plays the ledger had not; kept", len(lost))
		l.plays = append(l.plays, lost...)
		sortPlays(l.plays)
		l.gen++
	}
	writeLedgerWeeks(l.uid, l.plays, weeks)
	for w := range weeks {
		ledgerNote(l.uid, "write: %s", weekSummary(l.plays, time.Unix(w, 0)))
	}
}

// missingFromWeeks is the plays the files of weeks hold that plays has not,
// leaving out those of dropped.
func missingFromWeeks(uid int64, plays []listenEntry, weeks map[int64]bool, dropped map[playID]bool) []listenEntry {
	dir, err := listenDir()
	if err != nil {
		return nil
	}
	dir = filepath.Join(dir, strconv.FormatInt(uid, 10))
	have := map[playID]bool{}
	for id := range dropped {
		have[id] = true
	}
	for i := range plays {
		have[idOf(&plays[i])] = true
	}
	var out []listenEntry
	for w := range weeks {
		week := readWeek(filepath.Join(dir, weekFile(time.Unix(w, 0).In(beijing))))
		for i := range week {
			if id := idOf(&week[i]); !have[id] {
				have[id] = true
				out = append(out, week[i])
			}
		}
	}
	return out
}

// weekSummary says how many plays the ledger has, and how many and how
// long in the week at is in, for ledger.log.
func weekSummary(plays []listenEntry, at time.Time) string {
	start := weekStartOf(at)
	week := weekPlays(plays, start, start.AddDate(0, 0, 7))
	secs := 0
	for i := range week {
		secs += week[i].Secs
	}
	return fmt.Sprintf("%d plays; week %s: %d plays, %d s", len(plays), start.Format("01-02"), len(week), secs)
}

// ledgerLogMax is how long ledger.log grows before it starts again.
const ledgerLogMax = 256 << 10

// ledgerNote adds a line to the account's ledger.log: when the ledger was
// read and written, and how much this week held each time, so that a week
// that shrinks shows how.
func ledgerNote(uid int64, format string, args ...any) {
	dir, err := listenDir()
	if err != nil || uid == 0 {
		return
	}
	path := filepath.Join(dir, strconv.FormatInt(uid, 10), "ledger.log")
	line := time.Now().Format("2006-01-02 15:04:05 ") + fmt.Sprintf(format, args...) + "\n"
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if fi, err := os.Stat(path); err == nil && fi.Size() > ledgerLogMax {
		flags |= os.O_TRUNC
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return
	}
	f.WriteString(line)
	f.Close()
}

// keepListened keeps a song played in Cloudy, once heard long enough.
func (a *app) keepListened(t music.Track, played time.Duration, ended, told bool, now time.Time) {
	if t.IsEpisode() || !ended && played < listenAfter {
		return
	}
	secs := int(played.Seconds())
	if ended && t.Duration > 0 {
		secs = int(t.Duration / 1000)
	}
	start := now.Add(-time.Duration(secs) * time.Second)
	if !countsAsSong(&t) {
		if t.Source == music.Local || t.ID == "" || t.Source == "" {
			return
		}
		dir, err := listenDir()
		path := filepath.Join(dir, strconv.FormatInt(a.listenAccount(), 10), weekFile(weekStartOf(start)))
		if err != nil || store.Path(path) == path {
			return
		}
	}
	a.keepPlay(listenEntry{Track: keptTrack(t), At: start.UnixMilli(), Secs: secs, Src: a.listen.src, Told: told})
}

// Where the queue playing came from, as the ledger keeps it, and what the
// report calls it.
var listenSources = map[string]string{
	"fm":       "私人 FM",
	"heart":    "心动模式",
	"style":    "风格推荐",
	"daily":    "每日推荐",
	"playlist": "歌单",
	"liked":    "我喜欢",
	"album":    "专辑",
	"artist":   "歌手页",
	"search":   "搜索",
	"local":    "本地与云盘",
	"recent":   "最近播放",
	"week":     "听歌周报",
	"home":     "首页",
	"other":    "其他",
}

// noteQueueSource notes where a queue that just took the place of
// another came from: the radio it is, or the page it was played on.
func (a *app) noteQueueSource() {
	if a.pl == nil {
		return
	}
	gen := a.pl.RadioGeneration()
	l := &a.listen
	if gen == l.srcGen && l.src != "" {
		return
	}
	l.srcGen = gen
	l.src = a.queueSource()
}

func (a *app) queueSource() string {
	switch r := a.pl.Radio(); {
	case strings.HasPrefix(r, "fm:"):
		return "fm"
	case r == heartRadio:
		return "heart"
	case isRoam(r):
		return "style"
	case r != "":
		return "other"
	}
	if len(a.daily) > 0 && a.queueIs(a.daily) {
		return "daily"
	}
	switch a.route.page {
	case pageDaily, pageHistoryDaily:
		return "daily"
	case pagePlaylist:
		if pl := a.playlists[a.route.ref]; pl != nil && pl.Fixed {
			return "liked"
		}
		return "playlist"
	case pageAlbum:
		return "album"
	case pageArtist:
		return "artist"
	case pageSearch:
		return "search"
	case pageDownloads, pageLocal, pageCloud:
		return "local"
	case pageRecent:
		return "recent"
	case pageWeek:
		return "week"
	case pageStyle:
		return "style"
	case pageHome:
		return "home"
	}
	return "other"
}

// recentPlaysFor is the account's recent plays at its source, asked for in
// a sync when its full play record cannot be had; tests replace it.
var recentPlaysFor = func() ([]music.Play, error) { return accountPlays(1000) }

// accountPlays are the listener's latest limit plays, on any device, at the
// account's source.
func accountPlays(limit int) ([]music.Play, error) {
	social := accountExtensions().Social
	if social == nil {
		return nil, music.ErrUnsupported
	}
	ctx, cancel := sourceContext()
	defer cancel()
	return social.Plays(ctx, limit)
}

// listensFor is a page of the account's full play record at its source;
// tests replace it.
var listensFor = func(cursor string, size int) ([]music.Listen, string, error) {
	l := accountExtensions().Listening
	if l == nil {
		return nil, "", music.ErrUnsupported
	}
	ctx, cancel := sourceContext()
	defer cancel()
	return l.Listens(ctx, cursor, size)
}

const (
	// listensPage is how many plays a page of NetEase's play record asks
	// for, and listensPages how many pages a sync goes back at most: the
	// record keeps about three months, some two thousand plays.
	listensPage  = 100
	listensPages = 60
	// listensOverlap is how far back of the latest play already filled in
	// a sync reads again, for the plays NetEase shows late.
	listensOverlap = 24 * time.Hour
)

// fetchListens reads NetEase's play record back from the latest play to
// the first older than since (all of it for 0).
func fetchListens(since time.Time) ([]music.Listen, error) {
	var out []music.Listen
	cursor := ""
	for range listensPages {
		page, next, err := listensFor(cursor, listensPage)
		if err != nil {
			return nil, err
		}
		out = append(out, page...)
		if next == "" || next == cursor || len(page) == 0 || time.UnixMilli(page[len(page)-1].At).Before(since) {
			break
		}
		cursor = next
	}
	return out, nil
}

// syncListening refreshes the two account views together. The recent list
// supplies OS information and candidates; only the detailed record can
// establish whether a remote play was effective.
func (a *app) syncListening(force bool) {
	a.syncListeningWithRecent(force, nil)
}

func (a *app) syncListeningWithRecent(force bool, recent []music.Play) {
	if a.profile == nil {
		return
	}
	l := a.ledger()
	if l.syncing || (!force && time.Since(l.syncAt) < listenSyncEvery) {
		return
	}
	if !l.ticking && a.win != nil {
		l.ticking = true
		var tick func()
		tick = func() {
			time.AfterFunc(listenSyncEvery, func() {
				a.post(func() { a.syncListening(false) })
				tick()
			})
		}
		tick()
	}
	l.syncing, l.syncAt = true, time.Now()
	uid, gen := l.uid, a.accountGen
	since := time.Time{}
	// The first sync also repairs records previously suppressed by the
	// broad same-song window. Later syncs overlap the whole recent list.
	if l.fullSynced {
		if at := latestListen(l.plays); at > 0 {
			since = time.UnixMilli(at).Add(-listensOverlap)
		}
	}
	go func() {
		if recent == nil {
			var err error
			recent, err = recentPlaysFor()
			if err != nil {
				log.Printf("listening: recent plays: %v", err)
				recent = nil
			}
		}
		if !since.IsZero() {
			for _, p := range recent {
				if p.At > 0 {
					if at := time.UnixMilli(p.At).Add(-listensOverlap); at.Before(since) {
						since = at
					}
				}
			}
		}
		listens, err := fetchListens(since)
		a.post(func() {
			l := &a.listen
			if gen != a.accountGen || l.uid != uid {
				return
			}
			l.syncing = false
			if err != nil {
				log.Printf("listening: play record: %v", err)
				listens = nil
			} else {
				l.fullSynced = true
			}
			a.mergeListening(listens, recent)
		})
	}()
}

// latestListen gives the most recent confirmed remote play in the ledger.
func latestListen(plays []listenEntry) int64 {
	for i := len(plays) - 1; i >= 0; i-- {
		if plays[i].isDetailed() {
			return plays[i].At
		}
	}
	return 0
}

// listenDev keeps the detailed endpoint's device category as its identity.
func listenDev(r music.Listen) string {
	if r.Kind == "" {
		// The detailed endpoint occasionally supplies an OS as its name
		// even without a recognized icon. Accept an explicit OS only.
		if deviceClass(r.Device) != listenDeviceUnknown {
			return strings.ToLower(strings.TrimSpace(r.Device))
		}
		return "other"
	}
	return r.Kind
}

// These ask the account's source for its figures of all the listener's
// listening; tests replace them.
var (
	allRanking = func(uid int64) ([]music.Ranked, error) {
		var out []music.Ranked
		err := accountSocial(func(ctx context.Context, s music.Social) (err error) {
			out, err = s.Ranking(ctx, accountUser(uid))
			return err
		})
		return out, err
	}
	listenTotals = func(uid int64) (music.ListenTotal, error) {
		var out music.ListenTotal
		err := accountSocial(func(ctx context.Context, s music.Social) error {
			t, err := s.ListenTotal(ctx, accountUser(uid))
			if t != nil {
				out = *t
			}
			return err
		})
		return out, err
	}
)

// accountSocial gives f the Social of the account's source, and a while.
func accountSocial(f func(context.Context, music.Social) error) error {
	social := accountExtensions().Social
	if social == nil {
		return music.ErrUnsupported
	}
	ctx, cancel := sourceContext()
	defer cancel()
	return f(ctx, social)
}

// loadAllListening asks NetEase for the all-time ranking and the listening
// total, unless asked a little while ago: a minute, where they did not come,
// as the page asks each time it looks at the state, which a failure changes.
func (a *app) loadAllListening() {
	l := a.ledger()
	if a.profile == nil || l.allLoading || time.Since(l.allAt) < 10*time.Minute || time.Since(l.allTried) < time.Minute {
		return
	}
	l.allLoading, l.allTried = true, time.Now()
	uid, gen := a.uid(), a.accountGen
	go func() {
		all, err := allRanking(uid)
		total, totalErr := listenTotals(uid)
		a.post(func() {
			if gen == a.accountGen && a.listen.uid == uid {
				a.listen.allAnswered(all, err, total, totalErr)
			}
		})
	}()
}

// allAnswered keeps what came of the all-time ranking and the listening total.
func (l *listenState) allAnswered(all []music.Ranked, err error, total music.ListenTotal, totalErr error) {
	l.allLoading = false
	l.allFailed = err != nil || totalErr != nil
	if err == nil {
		l.all, l.allList = all, nil
	}
	if totalErr == nil {
		l.total = total
	}
	if !l.allFailed {
		l.allAt = time.Now()
	}
}

// allTracks are the tracks of NetEase's all-time ranking, made again only
// when it changes.
func (a *app) allTracks() []music.Track {
	l := &a.listen
	if len(l.allList) != len(l.all) || len(l.all) > 0 && l.allList[0].Key() != l.all[0].Track.Key() {
		l.allList = make([]music.Track, len(l.all))
		for i := range l.all {
			l.allList[i] = l.all[i].Track
		}
		l.allList = withPrivileges(l.allList, a.privKnown)
	}
	return l.allList
}

func weekRecords(week []listenEntry) ([]store.ListenEntry, []listenEntry) {
	var current []store.ListenEntry
	var old []listenEntry
	for _, e := range week {
		current = append(current, store.ListenEntry{Track: store.StoredTrack(e.Track), At: e.At, Secs: e.Secs, Dev: e.Dev, DevID: e.DevID, Platform: e.Platform, Detailed: e.Detailed, Src: e.Src, Told: e.Told})
		if legacy.Storable(e.Track.Track) {
			old = append(old, e)
		}
	}
	return current, old
}

func readWeek(path string) []listenEntry {
	var week []listenEntry
	if dest := store.Path(path); dest != path {
		var current []store.ListenEntry
		err := store.ReadJSON(dest, &current)
		if !errors.Is(err, store.ErrCorrupt) {
			for _, e := range current {
				week = append(week, listenEntry{Track: legacy.Saved(e.Track), At: e.At, Secs: e.Secs, Dev: e.Dev, DevID: e.DevID, Platform: e.Platform, Detailed: e.Detailed, Src: e.Src, Told: e.Told})
			}
			return week
		}
		// The copy for an older Cloudy has the plays of NetEase still.
	}
	if store.ReadJSON(path, &week) != nil {
		return nil
	}
	return week
}
