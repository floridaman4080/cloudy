package app

import (
	"cmp"
	"log"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nya-owo/cloudy/internal/music"
	"github.com/nya-owo/cloudy/internal/store"
)

const (
	// The recent list normally timestamps the beginning, and the detailed
	// record the end of a play. Short plays may have almost identical times.
	recentPlaySlack = 30 * time.Second
	// Cloudy's reported end time agreed to within one second in the account
	// audit. Allow a few seconds for rounding and delayed delivery.
	localEndSlack      = 5 * time.Second
	localReportedSlack = 30 * time.Second
)

func (e listenEntry) isDetailed() bool { return e.DevID != "" || e.Detailed }

// A recent play does not say whether it was effective. Keep these in a
// separate account file so older versions cannot count them as valid plays.
func pendingListensPath(uid int64) (string, error) {
	dir, err := listenDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, strconv.FormatInt(uid, 10), "recent-pending.json"), nil
}

func readPendingListens(uid int64) []listenEntry {
	var pending []listenEntry
	if path, err := pendingListensPath(uid); err == nil {
		if store.ReadJSON(path, &pending) != nil {
			return nil
		}
	}
	sortPlays(pending)
	return pending
}

func savePendingListens(uid int64, pending []listenEntry) {
	if path, err := pendingListensPath(uid); err == nil {
		if err := store.WriteJSON(path, pending); err != nil {
			log.Printf("listening: pending recent plays: %v", err)
		}
	}
}

type listenDeviceClass int

const (
	listenDeviceUnknown listenDeviceClass = iota
	listenDevicePhone
	listenDeviceComputer
)

func deviceClass(device string) listenDeviceClass {
	if isPhone(strings.ToLower(strings.TrimSpace(device))) {
		return listenDevicePhone
	}
	switch recentDeviceOf(device) {
	case recentIPhone, recentIPad, recentAndroid, recentHarmony:
		return listenDevicePhone
	case recentWindows, recentMac, recentLinux:
		return listenDeviceComputer
	}
	return listenDeviceUnknown
}

func playDeviceClass(e listenEntry) listenDeviceClass {
	if e.Dev == "" {
		return listenDeviceComputer
	}
	if known := deviceClass(e.Dev); known != listenDeviceUnknown {
		return known
	}
	return deviceClass(e.Platform)
}

type detailedPlay struct {
	entry     listenEntry
	effective bool
	// fetched is false for a confirmed record outside the newly fetched span.
	fetched bool
}

type playMatch struct {
	observation, detail int
	score               int64
}

// matchPlays uses each observation and detailed event at most once. Prefer
// the closest compatible times, then keep an unambiguous stable order.
func matchPlays(matches []playMatch, observations, details int) []int {
	slices.SortStableFunc(matches, func(a, b playMatch) int {
		return cmp.Compare(a.score, b.score)
	})
	result := make([]int, observations)
	for i := range result {
		result[i] = -1
	}
	used := make([]bool, details)
	for _, pair := range matches {
		if result[pair.observation] < 0 && !used[pair.detail] {
			result[pair.observation] = pair.detail
			used[pair.detail] = true
		}
	}
	return result
}

func absMillis(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func recentPlayWindow(p, d listenEntry) bool {
	delta := d.At - p.At
	duration := max(p.Track.Duration, d.Track.Duration)
	slack := recentPlaySlack.Milliseconds()
	return delta >= -slack && delta <= duration+slack
}

// reconcileRecent applies the duration-dependent match to both effective
// and ineffective records. An ineffective match resolves the candidate too.
func reconcileRecent(observations []listenEntry, details []detailedPlay) ([]listenEntry, map[string]string) {
	bySong := make(map[music.Ref][]int)
	for i, d := range details {
		bySong[d.entry.Track.Ref()] = append(bySong[d.entry.Track.Ref()], i)
	}
	var matches []playMatch
	for i, p := range observations {
		for _, j := range bySong[p.Track.Ref()] {
			d := details[j]
			delta := d.entry.At - p.At
			duration := max(p.Track.Duration, d.entry.Track.Duration)
			slack := recentPlaySlack.Milliseconds()
			if !recentPlayWindow(p, d.entry) {
				continue
			}
			// End times tend towards the song length when effective, and
			// towards the start when the song was quickly skipped.
			expected := int64(0)
			if d.effective {
				expected = duration
			}
			score := absMillis(delta - expected)
			if delta < 0 || delta > duration {
				score += slack
			}
			if pc, dc := deviceClass(p.Dev), playDeviceClass(d.entry); pc != listenDeviceUnknown && dc != listenDeviceUnknown && pc != dc {
				score += duration + slack
			}
			matches = append(matches, playMatch{i, j, score})
		}
	}
	// Conflicting OS reports can still be the same event, but must never
	// overwrite an explicit category from the detailed endpoint.
	pairs := matchPlays(matches, len(observations), len(details))
	byObservation := make(map[int][]playMatch)
	for _, m := range matches {
		byObservation[m.observation] = append(byObservation[m.observation], m)
	}
	evidence := make(map[string]map[string]int)
	var pending []listenEntry
	for i, p := range observations {
		j := pairs[i]
		if j < 0 {
			pending = append(pending, p)
			continue
		}
		d := &details[j].entry
		var score int64
		for _, m := range byObservation[i] {
			if m.detail == j {
				score = m.score
				break
			}
		}
		ambiguous := false
		for _, m := range byObservation[i] {
			if m.detail != j && absMillis(m.score-score) <= (10*time.Second).Milliseconds() {
				other := details[m.detail]
				if other.effective != details[j].effective || other.entry.DevID != d.DevID || other.entry.Dev != d.Dev {
					ambiguous = true
					break
				}
			}
		}
		if ambiguous {
			pending = append(pending, p)
			continue
		}
		platform := strings.ToLower(strings.TrimSpace(p.Dev))
		pc, dc := deviceClass(platform), deviceClass(d.Dev)
		if pc == listenDeviceUnknown || (dc != listenDeviceUnknown && pc != dc) {
			continue
		}
		d.Platform = platform
		if d.DevID != "" {
			if evidence[d.DevID] == nil {
				evidence[d.DevID] = make(map[string]int)
			}
			evidence[d.DevID][platform]++
		}
	}
	// A device's OS is only inherited by other records when multiple
	// observations agree overwhelmingly. A few conflicting labels occur
	// even on the same physical device in the account's two endpoints.
	platforms := make(map[string]string)
	for id, votes := range evidence {
		best, bestCount, total := "", 0, 0
		for platform, n := range votes {
			total += n
			if n > bestCount {
				best, bestCount = platform, n
			}
		}
		if bestCount >= 2 && bestCount*10 >= total*9 {
			platforms[id] = best
		}
	}
	return pending, platforms
}

func inheritPlatform(p *listenEntry, platforms map[string]string) {
	if platform := platforms[p.DevID]; platform != "" {
		if p.Platform == "" || (deviceClass(p.Dev) == listenDeviceUnknown && deviceClass(p.Platform) != deviceClass(platform)) {
			p.Platform = platform
		}
	}
}

// matchLocal uses the actual Cloudy end time, the known computer category,
// and one-to-one matching. A mobile play close to a local play is independent.
func matchLocal(plays []listenEntry, details []detailedPlay) map[int]bool {
	bySong := make(map[music.Ref][]int)
	for i, d := range details {
		if d.fetched && d.effective && playDeviceClass(d.entry) == listenDeviceComputer {
			bySong[d.entry.Track.Ref()] = append(bySong[d.entry.Track.Ref()], i)
		}
	}
	var matches []playMatch
	for i, p := range plays {
		if p.Dev != "" {
			continue
		}
		for _, j := range bySong[p.Track.Ref()] {
			d := details[j]
			delta := absMillis(d.entry.At - (p.At + int64(p.Secs)*1000))
			if delta <= localEndSlack.Milliseconds() || (p.Told && delta <= localReportedSlack.Milliseconds()) {
				matches = append(matches, playMatch{i, j, delta})
			}
		}
	}
	matched := make(map[int]bool)
	for i, j := range matchPlays(matches, len(plays), len(details)) {
		if j >= 0 {
			// Even an upload which appeared to fail locally may have reached
			// the server. An exact effective record confirms it was counted.
			plays[i].Told = true
			matched[j] = true
		}
	}
	return matched
}

// reconcileListening uses the full record for event identity and validity;
// the recent list is only evidence of platform and possible missing events.
// The old ledger is never discarded outside the covered time interval.
func reconcileListening(old, pending []listenEntry, listens []music.Listen, recent []music.Play) ([]listenEntry, []listenEntry) {
	var details []detailedPlay
	var from, to int64
	oldDetails := make(map[playID]listenEntry)
	for _, p := range old {
		if p.isDetailed() {
			oldDetails[idOf(&p)] = p
		}
	}
	seenDetails := make(map[playID]bool)
	for _, r := range listens {
		if r.At <= 0 {
			continue
		}
		if from == 0 || r.At < from {
			from = r.At
		}
		to = max(to, r.At)
		if !countsAsSong(&r.Track) || r.Track.Source == music.Local {
			continue
		}
		e := listenEntry{Track: keptTrack(r.Track), At: r.At, Secs: int(r.Track.Duration / 1000), Dev: listenDev(r), DevID: r.DeviceID, Detailed: r.DeviceID == ""}
		key := idOf(&e)
		if seenDetails[key] {
			continue
		}
		seenDetails[key] = true
		e.Platform = oldDetails[key].Platform
		details = append(details, detailedPlay{e, r.Effective, true})
	}
	covered := func(at int64) bool { return from != 0 && at >= from && at <= to }
	// A legacy recent timestamp can sit just before the oldest detailed
	// timestamp (or just after the newest) even though it is the same event.
	legacyCandidate := func(p listenEntry) bool {
		if p.Dev == "" || p.isDetailed() || len(listens) == 0 {
			return false
		}
		for _, d := range details {
			if d.fetched && p.Track.Ref() == d.entry.Track.Ref() && recentPlayWindow(p, d.entry) {
				return true
			}
		}
		return false
	}
	var confirmed, observations []listenEntry
	for _, p := range old {
		if p.Dev == "" || (!covered(p.At) && !legacyCandidate(p)) {
			confirmed = append(confirmed, p)
			if p.isDetailed() && !seenDetails[idOf(&p)] {
				details = append(details, detailedPlay{p, true, false})
			}
			continue
		}
		if !p.isDetailed() {
			// Old releases treated the recent list as valid on API failure.
			// Recheck those entries when their detailed time span is available.
			observations = append(observations, p)
		}
	}
	observations = append(observations, pending...)
	for _, r := range recent {
		if r.At <= 0 || !countsAsSong(&r.Track) || r.Track.Source == music.Local {
			continue
		}
		dev := strings.ToLower(strings.TrimSpace(r.Device))
		if dev == "" {
			dev = "other"
		}
		observations = append(observations, listenEntry{Track: keptTrack(r.Track), At: r.At, Secs: int(r.Track.Duration / 1000), Dev: dev})
	}
	// A repeated API refresh must not create additional pending events.
	unique := make(map[playID]bool)
	observations = slices.DeleteFunc(observations, func(e listenEntry) bool {
		id := idOf(&e)
		if unique[id] {
			return true
		}
		unique[id] = true
		return false
	})
	sortPlays(observations)
	pending, platforms := reconcileRecent(observations, details)
	for i := range details {
		inheritPlatform(&details[i].entry, platforms)
	}
	matched := matchLocal(confirmed, details)
	labels := make(map[playID]string)
	for i, d := range details {
		if d.fetched && d.effective && !matched[i] {
			confirmed = append(confirmed, d.entry)
		}
		if d.entry.Platform != "" {
			labels[idOf(&d.entry)] = d.entry.Platform
		}
	}
	// Inherit corroborated OS labels even for older plays of the same
	// device that were retained because they are outside this fetch.
	for i := range confirmed {
		p := &confirmed[i]
		if platform := labels[idOf(p)]; platform != "" {
			p.Platform = platform
		}
		inheritPlatform(p, platforms)
	}
	sortPlays(confirmed)
	sortPlays(pending)
	return confirmed, pending
}

func (a *app) mergeListening(listens []music.Listen, recent []music.Play) {
	l := a.ledger()
	plays, pending := reconcileListening(l.plays, l.pending, listens, recent)
	if !reflect.DeepEqual(l.pending, pending) {
		l.pending = pending
		l.gen++
		savePendingListens(l.uid, pending)
	}
	if reflect.DeepEqual(l.plays, plays) {
		return
	}
	before := make(map[playID]listenEntry)
	for _, p := range l.plays {
		before[idOf(&p)] = p
	}
	weeks := make(map[int64]bool)
	for _, p := range plays {
		id := idOf(&p)
		if old, ok := before[id]; !ok || !reflect.DeepEqual(old, p) {
			weeks[weekStartOf(p.at()).Unix()] = true
		}
		delete(before, id)
	}
	dropped := make(map[playID]bool)
	for id, p := range before {
		dropped[id] = true
		weeks[weekStartOf(p.at()).Unix()] = true
	}
	l.plays = plays
	l.gen++
	a.saveLedgerWeeks(weeks, dropped)
}
