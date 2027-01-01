package connecthub

import (
	"slices"
	"time"

	"github.com/nya-owo/cloudy/internal/connect"
)

// The room is the playback authority while connected. During a temporary
// room/controller loss, the hub retains one shared desktop state and restores
// it once the same phone room can again receive confirmed commands.
func (s *Server) sharedSnapshot() connect.Snapshot {
	current := s.snap
	if s.fallback != nil {
		current = *s.fallback
	}
	current.HubShared = s.fallback != nil || s.snap.Connected()
	current.HubPhoneRoom = s.snap.RoomPresent
	current.HubPhoneConnected = s.fallback == nil && s.snap.Connected()
	return current
}

func (s *Server) keepFallback() {
	if s.fallback != nil || !s.snap.Connected() || s.snap.Command == nil || !slices.Contains(s.snap.Queue, s.snap.Command.Song) {
		return
	}
	snapshot := s.snap
	command := *snapshot.Command
	snapshot.Command = &command
	s.fallback = &snapshot
}

func positionAt(p connect.Playback, now int64) int64 {
	pos := max(int64(0), p.Progress)
	if p.Playing && p.ObservedAt > 0 {
		pos += max(int64(0), now-p.ObservedAt)
	}
	return pos
}

func validQueue(queue []string, song string) bool {
	if len(queue) == 0 || len(queue) > 500 || !slices.Contains(queue, song) {
		return false
	}
	seen := make(map[string]bool, len(queue))
	for _, id := range queue {
		if !numeric.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (s *Server) applyFallback(peer *peer, id int, cmd map[string]any) {
	if s.fallback == nil || s.fallback.Command == nil {
		return
	}
	snapshot := *s.fallback
	p := *snapshot.Command
	now := time.Now().UnixMilli()
	p.Progress, p.ObservedAt = positionAt(p, now), now
	p.Actor = "controller"
	p.ServerSeq = max(p.ServerSeq+1, now)
	kind := "CONFIRMED"
	switch action := str(cmd, "action"); action {
	case "play", "pause":
		p.Playing = action == "play"
		if p.Playing {
			p.Type = "PLAY"
		} else {
			p.Type = "PAUSE"
		}
	case "seek":
		p.Progress, p.Type = max(int64(0), integer(cmd, "ms")), "PROGRESS"
	case "goto":
		target := str(cmd, "song")
		if !slices.Contains(snapshot.Queue, target) {
			s.failure(peer, id, "共享队列中没有这首歌")
			return
		}
		p.Song, p.Former, p.Progress, p.Playing, p.Type = target, p.Song, 0, true, "GOTO"
	case "transfer", "queue":
		queue := stringList(cmd["queue"])
		target := str(cmd, "song")
		if action == "queue" {
			target = p.Song
		}
		if !validQueue(queue, target) {
			s.failure(peer, id, "共享队列需要 1–500 首不重复的网易云歌曲")
			return
		}
		snapshot.Queue = queue
		snapshot.Random = stringList(cmd["random"])
		snapshot.Mode = str(cmd, "mode")
		if !slices.Contains([]string{"ORDER_LOOP", "SINGLE_LOOP", "RANDOM"}, snapshot.Mode) {
			snapshot.Mode = "ORDER_LOOP"
		}
		if snapshot.Mode == "RANDOM" && (!validQueue(snapshot.Random, target) || len(snapshot.Random) != len(queue) || !slices.Equal(sorted(queue), sorted(snapshot.Random))) {
			snapshot.Random = slices.Clone(queue)
		}
		if boolValue(cmd, "hubNativeFM") {
			snapshot.ListMode, snapshot.FMOwner = "FM", "phone-main"
		} else if boolValue(cmd, "clearFM") || action == "transfer" {
			snapshot.ListMode, snapshot.FMOwner = "", ""
		}
		kind = "QUEUE_SYNCED"
		if action == "transfer" {
			kind = "TRANSFERRED"
			p.Song, p.Former, p.Playing, p.Type = target, p.Song, boolValue(cmd, "playing"), "GOTO"
			p.Progress = max(int64(0), integer(cmd, "progress"))
			if p.Playing {
				p.Progress += max(int64(0), min(integer(cmd, "hubAge"), 30000))
			}
		}
	default:
		s.failure(peer, id, "手机离线时无法执行此操作")
		return
	}
	snapshot.Command = &p
	s.fallback = &snapshot
	if kind == "QUEUE_SYNCED" {
		s.send(peer, event(kind, map[string]any{"id": id, "applied": true}))
	} else {
		s.send(peer, event(kind, struct {
			ID int `json:"id"`
			connect.Playback
		}{id, p}))
	}
	s.broadcastSnapshot()
}

func sorted(ids []string) []string { ids = slices.Clone(ids); slices.Sort(ids); return ids }

func (s *Server) recoverPhone() {
	if s.fallback == nil || s.pending != nil || !s.snap.Connected() || s.snap.Command == nil || s.controller == nil {
		return
	}
	// A newly created phone room is an explicit new session. Only restore
	// the old desktop playback into the same surviving room.
	if s.snap.RoomID != s.fallback.RoomID {
		s.fallback = nil
		s.end = nil
		s.broadcast(event("HUB_REBASE", nil))
		s.broadcastSnapshot()
		return
	}
	if time.Since(s.lastRecovery) < 3*time.Second {
		return
	}
	local := *s.fallback
	p := *local.Command
	now := time.Now().UnixMilli()
	cmd := map[string]any{"action": "transfer", "hubRecover": true, "song": p.Song, "playing": p.Playing, "progress": positionAt(p, now), "observedAt": now, "queue": local.Queue, "random": local.Random, "mode": local.Mode, "expectedRoom": s.snap.RoomID, "expectedSeq": s.snap.Command.ServerSeq}
	if local.NativeFM() {
		cmd["nativeFM"] = true
		if !s.snap.NativeFM() || !slices.Contains(s.snap.Queue, p.Song) {
			if session, err := s.secrets.Get(s.primaryKey); err == nil && len(session) > 0 {
				cmd["primarySession"], cmd["nativeInit"] = string(session), true
			} else {
				return
			}
		}
	}
	s.lastRecovery = time.Now()
	s.issue(nil, 0, cmd)
}
