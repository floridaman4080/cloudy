package app

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nya-owo/cloudy/internal/music"
)

// The account's recent-play endpoint names the OS, not an individual
// device. Keep Cloudy's own history as a separate choice.
type recentDevice string

const (
	recentAll     recentDevice = ""
	recentLocal   recentDevice = "本机 Cloudy"
	recentIPhone  recentDevice = "iPhone"
	recentIPad    recentDevice = "iPad"
	recentAndroid recentDevice = "Android"
	recentHarmony recentDevice = "HarmonyOS"
	recentWindows recentDevice = "Windows"
	recentMac     recentDevice = "macOS"
	recentLinux   recentDevice = "Linux"
	recentWeb     recentDevice = "网页端"
	recentOther   recentDevice = "其他设备"
)

func (d recentDevice) label() string {
	if d == recentAll {
		return "全部设备"
	}
	return string(d)
}

func recentDeviceOf(os string) recentDevice {
	switch strings.ToLower(strings.TrimSpace(os)) {
	case "iphone", "ios":
		return recentIPhone
	case "ipad", "ipados":
		return recentIPad
	case "android":
		return recentAndroid
	case "harmony", "harmonyos":
		return recentHarmony
	case "pc", "windows":
		return recentWindows
	case "osx", "mac", "macos":
		return recentMac
	case "linux":
		return recentLinux
	case "web":
		return recentWeb
	default:
		return recentOther
	}
}

func (r *recentState) devices() []recentDevice {
	devices := []recentDevice{recentAll, recentLocal}
	present := map[recentDevice]bool{r.device: true}
	for _, p := range r.remote {
		present[recentDeviceOf(p.Device)] = true
	}
	for _, device := range []recentDevice{recentIPhone, recentIPad, recentAndroid, recentHarmony, recentWindows, recentMac, recentLinux, recentWeb, recentOther} {
		if present[device] {
			devices = append(devices, device)
		}
	}
	return devices
}

type recentStamp struct {
	device  recentDevice
	at      int64 // Unix milliseconds
	current bool
}

func (s recentStamp) label() string { return string(s.device) }

func (s recentStamp) date() string {
	if s.device == recentAll {
		return ""
	}
	if s.current {
		return "当前歌曲"
	}
	if s.at <= 0 {
		return "时间未知"
	}
	return time.UnixMilli(s.at).Local().Format("2006-01-02 15:04")
}

// Filter first, then sort and keep each song's latest play. The same song
// can still be found when either of the devices it was played on is chosen.
func recentHistory(local []playedSong, remote []music.Play, device recentDevice) ([]music.Track, map[music.TrackKey]recentStamp) {
	type entry struct {
		track music.Track
		stamp recentStamp
	}
	var entries []entry
	if device == recentAll || device == recentLocal {
		for _, p := range local {
			entries = append(entries, entry{p.Track.Track, recentStamp{device: recentLocal, at: p.At}})
		}
	}
	for _, p := range remote {
		d := recentDeviceOf(p.Device)
		if (device == recentAll || device == d) && !p.Track.Ref().IsZero() {
			entries = append(entries, entry{p.Track, recentStamp{device: d, at: p.At}})
		}
	}
	// Local entries win ties, and old files without times keep their order.
	slices.SortStableFunc(entries, func(x, y entry) int { return cmp.Compare(y.stamp.at, x.stamp.at) })
	tracks := make([]music.Track, 0, len(entries))
	stamps := make(map[music.TrackKey]recentStamp, len(entries))
	for _, e := range entries {
		key := e.track.Key()
		if _, seen := stamps[key]; seen {
			continue
		}
		tracks = append(tracks, e.track)
		stamps[key] = e.stamp
	}
	return tracks, stamps
}

func (a *app) filterRecent(device recentDevice) {
	if a.recent.device == device {
		return
	}
	a.recent.device = device
	a.recent.invalidate()
	if a.batch.songs && a.batch.at == a.route {
		a.batch = batchSelection{}
	}
}

func (a *app) recentRowStamp(key music.TrackKey) recentStamp {
	a.recentSongs()
	if cur := a.pl.Current(); cur != nil && cur.Key() == key && (a.recent.device == recentAll || a.recent.device == recentLocal) {
		return recentStamp{device: recentLocal, current: true}
	}
	return a.recent.stamps[key]
}

func (r *recentState) resetAccount() {
	r.remote, r.device = nil, recentAll
	r.asked, r.synced, r.fetching, r.err = time.Time{}, time.Time{}, false, ""
	r.invalidate()
}

var fetchRecentPlays = accountPlays

// Refresh when the page is entered, or explicitly requested. A failed
// refresh leaves the last successful result and local history available.
func (a *app) refreshRecent(force bool) {
	r := &a.recent
	if a.profile == nil || r.fetching || (!force && time.Since(r.asked) < 30*time.Second) {
		return
	}
	r.fetching, r.err, r.asked = true, "", time.Now()
	gen := a.accountGen
	go func() {
		plays, err := fetchRecentPlays(100)
		a.post(func() { a.recentAnswered(gen, plays, err) })
	}()
}

func (a *app) recentAnswered(gen int, plays []music.Play, err error) {
	if gen != a.accountGen || a.profile == nil {
		return
	}
	r := &a.recent
	r.fetching = false
	if err != nil {
		if errors.Is(err, music.ErrUnsupported) {
			r.err = "该音源暂不支持同步播放记录"
		} else {
			r.err = "同步失败，请重试"
		}
		return
	}
	r.remote, r.err, r.synced = plays, "", time.Now()
	r.invalidate()
	// Use the fresh account snapshot for the report as well. The normal
	// listening sync fetches the detailed events and checks their validity.
	a.syncListeningWithRecent(true, plays)
}
