package app

import (
	"slices"
	"strings"

	"github.com/nya-owo/cloudy/internal/music"
)

const similarPrefix = "similar:"

func isSimilarRadio(name string) bool { return strings.HasPrefix(name, similarPrefix) }

var iconNotInterested = strokeIcon(`<circle cx="12" cy="12" r="9"/><path d="M8 12h8"/>`)

// trackDiscovery is shared by the list, queue, player bar and Now Playing.
// A song in a playlist can also be in today's picks. Only the daily view
// and playback of that list may request a replacement.
func (a *app) trackDiscovery(song music.Track, pid music.Ref, row bool) []menuAction {
	if a.profile == nil || accountSource() != music.NetEase || song.Source != music.NetEase ||
		song.IsEpisode() || neteaseNum(song.ID) <= 0 {
		return nil
	}
	cur := a.pl.Current()
	current := cur != nil && cur.Key() == song.Key() && cur.LocalPath == song.LocalPath
	var actions []menuAction
	ext := accountExtensions().SongActions
	gen := a.accountGen
	if current && !a.together.in {
		switch {
		case isSimilarRadio(a.radioStarting):
			actions = append(actions, menuAction{label: "取消开启相似歌曲漫游", icon: iconX, do: a.cancelRadioStart})
		case isSimilarRadio(a.pl.Radio()):
			actions = append(actions, menuAction{label: "退出相似歌曲漫游", icon: iconRadio, do: a.exitRadio})
		case ext != nil:
			actions = append(actions, menuAction{label: "开启相似歌曲漫游", icon: iconRadio, do: func() {
				if gen == a.accountGen {
					a.startSimilar(song)
				}
			}})
		}
	}
	fromDaily := pid.IsZero() && row && (a.route.page == pageDaily || a.route.page == pageHome)
	if !row && pid.IsZero() && a.pl.Radio() == "" && a.route.page != pagePlaylist && a.resume.from.IsZero() {
		fromDaily = slices.EqualFunc(a.pl.Queue(), a.daily, func(x, y music.Track) bool { return x.Ref() == y.Ref() })
	}
	fromFM := current && strings.HasPrefix(a.pl.Radio(), "fm:") && pid.IsZero() && (!row || a.route.page == pageFM)
	if fromFM || fromDaily {
		if label, do := a.dislikeKind(&song); do != nil {
			return append(actions, menuAction{label: label, icon: iconTrash, do: do})
		}
	}
	if ext != nil {
		item := menuAction{label: "不感兴趣", icon: iconNotInterested, do: func() {
			if gen == a.accountGen {
				a.sendSongFeedback(song)
			}
		}}
		if a.feedbackPending[song.Ref()] {
			item.locked = "正在提交反馈"
		}
		actions = append(actions, item)
	}
	return actions
}

// Avoid sending a second write while NetEase is still processing this one.
func (a *app) sendSongFeedback(song music.Track) {
	ref := song.Ref()
	ext := accountExtensions().SongActions
	if a.profile == nil || ext == nil || a.feedbackPending[ref] {
		return
	}
	if a.feedbackPending == nil {
		a.feedbackPending = make(map[music.Ref]bool)
	}
	a.feedbackPending[ref] = true
	gen, user := a.accountGen, a.profile.ID
	go func() {
		ctx, cancel := sourceContext()
		defer cancel()
		err := ext.NotInterested(ctx, user, song.ID)
		a.post(func() {
			if a.accountGen != gen {
				return
			}
			delete(a.feedbackPending, ref)
			if err != nil {
				a.toast = "未能提交反馈：" + err.Error()
				return
			}
			a.toast = "已向网易云反馈对《" + song.Name + "》不感兴趣"
		})
	}()
}

func (a *app) startSimilar(song music.Track) {
	cur := a.pl.Current()
	if cur == nil || cur.Key() != song.Key() || a.together.in || a.profile == nil {
		return
	}
	name := similarPrefix + song.ID
	req := a.requestRadio(name)
	feed := a.radioFeed(name)
	feed(func(tracks []music.Track) { a.acceptSimilar(req, song, tracks) })
}

func (a *app) acceptSimilar(req playRequest, song music.Track, tracks []music.Track) {
	if !a.acceptRadio(req) || a.together.in {
		return
	}
	cur := a.pl.Current()
	if cur == nil || cur.Key() != song.Key() || cur.LocalPath != song.LocalPath {
		return
	}
	if len(tracks) == 0 {
		a.toast = "暂时没有可播放的相似歌曲"
		return
	}
	name := similarPrefix + song.ID
	a.pl.TemporaryRadioFrom(name, tracks, a.radioFeed(name))
	a.toast = "已开启相似歌曲漫游，当前歌曲播完后继续"
}

// Capture queue state on the UI thread. Each refill keeps the original
// seed, and reports only songs ahead of the listener in this radio.
func (a *app) similarBatch(name string) func() ([]music.Track, error) {
	seed := strings.TrimPrefix(name, similarPrefix)
	ext := accountExtensions().SongActions
	if a.profile == nil || ext == nil || neteaseNum(seed) <= 0 {
		return nil
	}
	user := a.profile.ID
	seen := map[string]bool{seed: true}
	var pending []string
	if a.pl.Radio() == name {
		order, at := a.pl.PlayOrder()
		q := a.pl.Queue()
		for i, index := range order {
			if id := accountTrackID(q[index]); id != "" {
				seen[id] = true
				if i > at {
					pending = append(pending, id)
				}
			}
		}
	}
	return func() ([]music.Track, error) {
		ctx, cancel := sourceContext()
		defer cancel()
		batch, err := ext.SimilarFM(ctx, user, seed, pending)
		var fresh []music.Track
		for _, t := range batch {
			if t.Source == music.NetEase && t.ID != "" && !t.Unavailable && !seen[t.ID] {
				fresh = append(fresh, t)
				seen[t.ID] = true
			}
		}
		return fresh, err
	}
}
