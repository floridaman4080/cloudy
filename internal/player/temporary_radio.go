package player

import (
	"slices"

	"github.com/nya-owo/cloudy/internal/music"
)

type radioReturn struct {
	Session
	feed func(func([]music.Track))
}

// TemporaryRadioFrom keeps the decoder and playhead alive. Only explicitly
// exiting the radio returns to the old queue. A new playback choice discards it.
func (p *Player) TemporaryRadioFrom(name string, tracks []music.Track, feed func(func([]music.Track))) {
	previous, ok := p.Session()
	if !ok || len(tracks) == 0 {
		return
	}
	back := &radioReturn{previous, p.feed}
	p.dropUpcomingAudio()
	if p.repeat == RepeatOne {
		p.SetMode(ModeOrder)
	}
	p.RadioFrom(name, tracks, feed)
	p.beforeRadio = back
	p.sync()
}

// The preload and any pending transition point at the queue being left.
func (p *Player) dropUpcomingAudio() {
	p.disarm()
	p.again = 0
	p.startAt = 0
	if n := p.pre; n != nil {
		p.pre = nil
		n.discard()
	}
}

func (p *Player) resumeAfterRadio(back *radioReturn, awaiting bool) {
	p.dropUpcomingAudio()
	p.queue, p.order, p.at = back.Queue, back.Order, back.At
	p.shuffle, p.repeat = back.Shuffle, back.Repeat
	p.radio, p.feed = back.Radio, back.feed
	// If a recommendation is playing, finish it before the original next
	// song. Move an existing occurrence instead of adding a duplicate.
	if p.queue[p.order[p.at]].Ref() != p.track.Ref() {
		index := slices.IndexFunc(p.queue, func(t music.Track) bool { return t.Ref() == p.track.Ref() })
		if index == -1 {
			index = len(p.queue)
			p.queue = append(p.queue, *p.track)
		} else if pos := slices.Index(p.order, index); pos >= 0 {
			p.order = slices.Delete(p.order, pos, pos+1)
			if pos < p.at {
				p.at--
			}
		}
		p.at++
		p.order = slices.Insert(p.order, p.at, index)
	}
	if awaiting {
		p.playing = false
	}
	p.refill()
	p.sync()
}
