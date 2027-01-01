package app

import (
	"log"
	"maps"
	"path/filepath"
	"strconv"
	"time"

	"github.com/nya-owo/cloudy/internal/music"
	"github.com/nya-owo/cloudy/internal/store"
)

// A week's duration uses NetEase's account-wide listening figures, plus
// Cloudy's own actual time for plays not counted by NetEase. The remote
// record exposes song lengths, not the seconds actually listened to.

// weekMinutes asks the account's source for a week's figures; tests
// replace it.
var weekMinutes = func(start time.Time, current bool) ([7]int, bool, error) {
	l := accountExtensions().Listening
	if l == nil {
		return [7]int{}, false, music.ErrUnsupported
	}
	ctx, cancel := sourceContext()
	defer cancel()
	return l.WeekMinutes(ctx, start, current)
}

// netWeek is NetEase's figures of a week.
type netWeek struct {
	Days [7]int    `json:"days"` // minutes, Sunday first
	OK   bool      `json:"ok"`
	at   time.Time // when last asked for, in this run
}

const (
	// netWeekEvery is how often the running week's figures are asked for
	// again, and netPastEvery a finished week's.
	netWeekEvery = 5 * time.Minute
	netPastEvery = 6 * time.Hour
)

// weekHeard is how long r's week was listened to, in seconds, all told and
// each day, using NetEase's figures plus local unreported playback when
// available. The ledger is the estimated fallback while offline.
func (a *app) weekHeard(r *weekReport) (secs int, days [7]int, fromNetEase bool) {
	if a.profile == nil {
		return r.secs, r.days, false
	}
	a.loadNetWeek(r.start)
	w := a.ledger().netWeeks[r.start.Unix()]
	if !w.OK {
		return r.secs, r.days, false
	}
	secs, days = netWeekHeard(r, w)
	return secs, days, true
}

func netWeekHeard(r *weekReport, w netWeek) (secs int, days [7]int) {
	for i, m := range w.Days {
		days[i] = m * 60
		secs += days[i]
	}
	for _, p := range r.plays {
		if p.Dev != "" || p.Told {
			continue
		}
		day := int(dayStartOf(p.at()).Sub(r.start) / (24 * time.Hour))
		if day >= 0 && day < len(days) {
			days[day] += p.Secs
			secs += p.Secs
		}
	}
	return secs, days
}

// allListeningDays uses the same figures as the weekly views wherever a
// weekly account report is available. The calendar only shows days that
// have positive listening time.
func (a *app) allListeningDays(now time.Time) map[int64]int {
	l := a.ledger()
	days := listenDays(l.plays)
	for _, start := range l.weeks(now) {
		if w := l.netWeeks[start.Unix()]; w.OK {
			_, week := netWeekHeard(a.report(start), w)
			for i, n := range week {
				key := start.AddDate(0, 0, i).Unix()
				if n > 0 {
					days[key] = n
				} else {
					delete(days, key)
				}
			}
		}
	}
	return days
}

func (a *app) refreshWeekListening(start time.Time) {
	a.syncListening(true)
	l := a.ledger()
	if w, ok := l.netWeeks[start.Unix()]; ok {
		w.at = time.Time{}
		l.netWeeks[start.Unix()] = w
	}
	a.loadNetWeek(start)
}

// loadNetWeek asks NetEase for the week from start, unless asked a while
// ago; one week at a time, the rest when the page is drawn again.
func (a *app) loadNetWeek(start time.Time) {
	l := a.ledger()
	current := start.Equal(weekStartOf(time.Now()))
	every := netPastEvery
	if current {
		every = netWeekEvery
	}
	if l.netLoading || time.Since(l.netWeeks[start.Unix()].at) < every {
		return
	}
	l.netLoading = true
	uid, gen := l.uid, a.accountGen
	go func() {
		days, ok, err := weekMinutes(start, current)
		a.post(func() {
			if gen == a.accountGen && a.listen.uid == uid {
				a.gotNetWeek(start, days, ok, err)
			}
		})
	}()
}

// gotNetWeek keeps what NetEase answered of the week from start. A failure,
// or a report without figures, leaves the ones had before.
func (a *app) gotNetWeek(start time.Time, days [7]int, ok bool, err error) {
	l := a.ledger()
	l.netLoading = false
	w := l.netWeeks[start.Unix()]
	w.at = time.Now()
	if err != nil {
		log.Printf("listening: week figures: %v", err)
	} else if ok {
		if !w.OK || w.Days != days {
			l.netGen++
		}
		w.Days, w.OK = days, true
	}
	if l.netWeeks == nil {
		l.netWeeks = map[int64]netWeek{}
	}
	l.netWeeks[start.Unix()] = w
	if err == nil && ok {
		writeNetWeeks(l.uid, l.netWeeks)
	}
}

func netWeeksFile(uid int64) (string, error) {
	dir, err := listenDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, strconv.FormatInt(uid, 10), "netease.json"), nil
}

// readNetWeeks is the figures kept from before, so a page opens with them.
func readNetWeeks(uid int64) map[int64]netWeek {
	weeks := map[int64]netWeek{}
	if path, err := netWeeksFile(uid); err == nil {
		if store.ReadJSON(store.Path(path), &weeks) != nil || weeks == nil {
			weeks = map[int64]netWeek{}
		}
	}
	return weeks
}

func writeNetWeeks(uid int64, weeks map[int64]netWeek) {
	path, err := netWeeksFile(uid)
	if err != nil {
		return
	}
	weeks = maps.Clone(weeks)
	recordWrites.save(path, func() {
		if err := store.Save(path, weeks, weeks); err != nil {
			log.Printf("listening: %v", err)
		}
	})
}

// untold takes back that NetEase was told of Cloudy's latest play of the
// song, when telling it failed.
func (a *app) untold(song music.Ref) {
	l := a.ledger()
	for i := len(l.plays) - 1; i >= 0; i-- {
		if p := &l.plays[i]; p.Dev == "" && p.Track.Ref() == song {
			if p.Told {
				p.Told = false
				l.gen++
				a.saveLedgerWeeks(map[int64]bool{weekStartOf(p.at()).Unix(): true}, nil)
			}
			return
		}
	}
}
