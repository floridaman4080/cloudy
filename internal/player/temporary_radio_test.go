package player

import (
	"slices"
	"testing"
	"time"

	"github.com/nya-owo/cloudy/internal/music"
)

// When a recommended song already occurs in the original queue, leaving
// the radio keeps its playhead, returns the old order and drops late refills.
func TestTemporaryRadioExitDuringRecommendation(t *testing.T) {
	p := queued(1, 1, 2, 3, 4)
	var late func([]music.Track)
	p.TemporaryRadioFrom("similar:2", []music.Track{p.queue[3]}, func(got func([]music.Track)) { late = got })
	if late == nil || !slices.Equal(playOrder(p), []int64{2, 4}) {
		t.Fatal(playOrder(p))
	}
	p.at = 1
	p.track = &p.queue[1]
	p.Hold(18 * time.Second)
	p.EndRadio()
	late([]music.Track{{Source: music.NetEase, ID: "99"}})
	if !slices.Equal(playOrder(p), []int64{1, 2, 4, 3}) || p.Current().ID != "4" || p.Position() != 18*time.Second || p.at != 2 || !p.Playing() {
		t.Fatal(playOrder(p), p.at, p.Position())
	}
}

// Starting and ending the station on a paused song never starts playback.
func TestTemporaryRadioPaused(t *testing.T) {
	p := queued(1, 1, 2, 3)
	p.pending = 31 * time.Second
	p.TemporaryRadioFrom("similar:2", []music.Track{p.queue[1], p.queue[0], p.queue[2]}, func(func([]music.Track)) {})
	if p.Playing() || p.Position() != 31*time.Second || !slices.Equal(playOrder(p), []int64{2, 1, 3}) {
		t.Fatal("paused song changed")
	}
	p.EndRadio()
	if p.Playing() || p.Position() != 31*time.Second || !slices.Equal(playOrder(p), []int64{1, 2, 3}) {
		t.Fatal("original queue lost")
	}
}
