package plugin

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Exercise the bridge in the same JS engine as playback. A blocking option
// or a different song with the same label must never be submitted.
func TestNetEaseSongActions(t *testing.T) {
	const service = `
	function id(s) { return String(s); }
	function fail(code,msg) { return new Error(msg); }
	function withCall(args, f) { return f({assertCurrent() {}}, "9"); }
	function details(ids) { return ids.map(id => ({id,name:"test"})); }
	let writes = 0;
	export function countWrites() { return writes; }
	async function eapi(path, p) {
	  if (path === "/api/common/resource/dislike/reason") {
	    if (p.targetScene !== "songOperation") throw Error("bad scene");
	    return {data:{reasonOptions:[{childOptions:[
	      {type:"dislike:song", reason:"不感兴趣", id:p.targetId},
	      {type:"disinterest:song", reason:"总是推这首歌", id:p.targetId},
	      {type:"disinterest:song", reason:"不感兴趣", id:"1"}
	    ]}]}};
	  }
	  if (path === "/api/v1/radio/get") {
	    if (p.mode !== "SIMILAR" || p.sourceType !== "song" || p.sourceIds !== "[1]" ||
	        p.limit !== 3 || p.unplaySongIds !== "[2]") throw Error("bad radio");
	    return {data:[{id:"1"},{id:"3"}]};
	  }
	  writes++;
	  if (path !== "/api/common/feed/resource/dislike" || p.dislikeReasonType !== "disinterest:song" ||
	      p.dislikeReason !== "不感兴趣" || p.targetId !== "1" || p.dislikeReasonId !== "1" ||
	      p.dislikeScene !== "songOperation") throw Error("wrong feedback");
	  return {code:200};
	}
	`
	p := loadTest(t, `{"id":"test-songs"}`, service+netEaseActions)
	s := netEaseSongs{p}
	ctx := t.Context()
	if err := s.NotInterested(ctx, "9", "1"); err != nil {
		t.Fatal(err)
	}
	if err := s.NotInterested(ctx, "9", "2"); err == nil {
		t.Fatal("missing reason accepted")
	}
	if err := s.NotInterested(ctx, "8", "1"); err == nil {
		t.Fatal("wrong account accepted")
	}
	var n int
	if err := p.callContext(ctx, "countWrites", args{}, &n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	got, err := s.SimilarFM(ctx, "9", "1", []string{"2"})
	if err != nil || len(got) != 1 || got[0].ID != "3" || got[0].Source != "test-songs" {
		t.Fatal(got, err)
	}
}

type songTransport func(*http.Request) (*http.Response, error)

func (f songTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// Load the real bundled VM, substituting only its network and login. No
// feedback, listening history or playback request can reach a live account.
func TestTrialSongRequests(t *testing.T) {
	bundle := func(file string) []byte {
		b, err := os.ReadFile(filepath.Join("..", "app", "bundled", file))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	dir := t.TempDir()
	b := Bundled{Repo: "nya-owo/cloudy-netease", Zip: bundle("netease.zip"), Sig: bundle("netease.sig")}
	if err := b.Settle(dir, true); err != nil {
		t.Fatal(err)
	}
	p, err := Load(filepath.Join(dir, "netease"), t.TempDir(), Host{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.storage = map[string]json.RawMessage{"account": json.RawMessage(`{"id":"7"}`), "cookies": json.RawMessage(`{"MUSIC_U":"fixture"}`)}
	var calls []string
	orig := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = orig })
	http.DefaultTransport = songTransport(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.Path)
		var body string
		switch r.URL.Path {
		case "/eapi/common/resource/dislike/reason":
			body = `{"code":200,"data":{"reasonOptions":[{"childOptions":[{"id":42,"type":"dislike:song","reason":"屏蔽歌曲"},{"id":42,"type":"disinterest:song","reason":"不感兴趣"}]}]}}`
		case "/eapi/common/feed/resource/dislike":
			body = `{"code":200,"data":{"dislikeScene":"songOperation"}}`
		case "/eapi/v1/radio/get":
			body = `{"code":200,"data":[{"id":42},{"id":83}]}`
		case "/eapi/v3/song/detail":
			body = `{"code":200,"songs":[{"id":83,"name":"第三首","dt":180000,"ar":[],"al":{"id":12,"name":"album"}}]}`
		default:
			t.Errorf("unexpected route %q", r.URL.Path)
			body = `{"code":400}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	s := p.Ext().SongActions
	if s == nil {
		t.Fatal("adapter not loaded")
	}
	if err := s.NotInterested(t.Context(), "7", "42"); err != nil {
		t.Fatal(err)
	}
	songs, err := s.SimilarFM(t.Context(), "7", "42", nil)
	if err != nil || len(songs) != 1 || songs[0].ID != "83" || songs[0].Source != "netease" {
		t.Fatal(songs, err)
	}
	if !slices.Equal(calls, []string{"/eapi/common/resource/dislike/reason", "/eapi/common/feed/resource/dislike", "/eapi/v1/radio/get", "/eapi/v3/song/detail"}) {
		t.Fatal(calls)
	}
}
