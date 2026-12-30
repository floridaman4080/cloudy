package app

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/nya-owo/cloudy/internal/music"
	"github.com/nya-owo/cloudy/internal/player"
)

type fakeSongActions struct {
	feedback chan string
	seed     string
	pending  []string
}

func (s *fakeSongActions) NotInterested(_ context.Context, user, id string) error {
	s.feedback <- user + "/" + id
	return nil
}
func (s *fakeSongActions) SimilarFM(_ context.Context, user, id string, pending []string) ([]music.Track, error) {
	s.seed, s.pending = id, pending
	return []music.Track{fixtureSong(1), fixtureSong(3), fixtureSong(3), fixtureTrack(4, music.Track{Unavailable: true}), fixtureSong(5)}, nil
}

func discoveryApp(t *testing.T) (*app, *fakeSongActions) {
	t.Helper()
	s := &fakeSongActions{feedback: make(chan string, 2)}
	src := newDemoSource(music.NetEase)
	src.ext.SongActions = s
	withSources(t, src)
	a := editTestApp()
	a.pl.Cue(a.playlists[neteaseRef(10)].Tracks)
	return a, s
}

// A track also in today's recommendations still uses ordinary feedback in a
// playlist. It stays in both lists; pressing twice sends just one request.
func TestPlaylistSongFeedback(t *testing.T) {
	a, s := discoveryApp(t)
	song := a.pl.Queue()[1]
	a.daily = []music.Track{song}
	actions := a.trackDiscovery(song, neteaseRef(10), true)
	if len(actions) != 1 || actions[0].label != "不感兴趣" {
		t.Fatal(actions)
	}
	actions[0].do()
	actions[0].do()
	select {
	case v := <-s.feedback:
		if v != "1/2" {
			t.Fatal(v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no feedback")
	}
	if len(a.daily) != 1 || len(a.pl.Queue()) != 2 || a.pl.Current().ID != "1" || !a.feedbackPending[song.Ref()] {
		t.Fatal("queue, daily or pending state")
	}
	if len(a.trackDiscovery(music.Track{Source: music.Local, ID: "1"}, music.Ref{}, true)) != 0 {
		t.Fatal("local song")
	}
	a.profile = nil
	if len(a.trackDiscovery(song, neteaseRef(10), true)) != 0 {
		t.Fatal("guest")
	}
}

// Switching to similar FM never reloads the song. Keep its position even in
// repeat-one and retain the original queue for an explicit exit.
func TestSimilarRadioFromCurrent(t *testing.T) {
	a, s := discoveryApp(t)
	a.pl.Hold(37 * time.Second)
	a.pl.SetMode(player.ModeOne)
	cur := a.pl.Current()
	name := similarPrefix + cur.ID
	req := a.requestRadio(name)
	tracks, err := a.similarBatch(name)()
	if err != nil || len(tracks) != 2 || tracks[0].ID != "3" || tracks[1].ID != "5" || len(s.pending) != 0 {
		t.Fatal(tracks, err)
	}
	a.acceptSimilar(req, *cur, tracks)
	if a.pl.Current() != cur || !a.pl.Playing() || a.pl.Position() != 37*time.Second || a.pl.Radio() != name || len(a.pl.Queue()) != 3 || a.pl.Mode() == player.ModeOne {
		t.Fatal("interrupted or repeated")
	}
	more, err := a.similarBatch(name)()
	if err != nil || len(more) > 0 || s.seed != cur.ID || !slices.Equal(s.pending, []string{"3", "5"}) {
		t.Fatal(more, err, s)
	}
	a.exitRadio()
	if a.pl.Radio() != "" || a.pl.Mode() != player.ModeOne || a.pl.Current() != cur || a.pl.Position() != 37*time.Second || len(a.pl.Queue()) != 2 || a.pl.Queue()[a.pl.NextIndex()].ID != "2" {
		t.Fatal("exit lost original queue")
	}
}

// Empty, cancelled and stale responses must not switch the queue.
func TestSimilarRadioStale(t *testing.T) {
	a, _ := discoveryApp(t)
	cur := *a.pl.Current()
	name := similarPrefix + cur.ID
	batch := []music.Track{fixtureSong(3), fixtureSong(4)}
	a.acceptSimilar(a.requestRadio(name), cur, nil)
	req := a.requestRadio(name)
	a.cancelRadioStart()
	a.acceptSimilar(req, cur, batch)
	req = a.requestRadio(name)
	a.pl.Cue([]music.Track{fixtureSong(7)})
	a.acceptSimilar(req, cur, batch)
	if a.pl.Radio() != "" || a.pl.Playing() || a.pl.Current().ID != "7" {
		t.Fatal("obsolete radio started")
	}
}

// Open the real player menu in both themes without a network or audio device.
func TestSongDiscoveryMenu(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, nowPlaying := range []bool{false, true} {
			a, _ := discoveryApp(t)
			a.nowPlaying = nowPlaying
			tt := ui.NewTester(a.view, 1140, 780)
			tt.SetDark(dark)
			tt.SetPreferences(ui.Preferences{ReduceMotion: true})
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			menu := "歌曲详情"
			if nowPlaying {
				menu = "更多"
			}
			if err := tt.Click(menu); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			if !tt.HasText("开启相似歌曲漫游") || !tt.HasText("不感兴趣") {
				t.Fatal(tt.Texts())
			}
			if dir := os.Getenv("CLOUDY_SONG_FRAMES"); dir != "" {
				name := "day.png"
				if dark {
					name = "night.png"
				}
				if nowPlaying {
					name = "playing-" + name
				}
				f, err := os.Create(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				err = png.Encode(f, tt.Image())
				f.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
