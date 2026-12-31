package plugin

import (
	"crypto/aes"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nya-owo/cloudy/internal/music"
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
		case "/eapi/listen/together/sync/list/command/report":
			checkNativeFMRequest(t, r)
			body = `{"code":200,"data":{"success":true}}`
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
	native := p.Ext().NativeFMRoom
	if native == nil {
		t.Fatal("native FM adapter not loaded")
	}
	if err := native.ReplaceFM(t.Context(), "7", "room", music.RoomList{Display: []string{"42", "83"}, Mode: music.RoomOrderLoop, Versions: []music.RoomVersion{{User: "7", Version: 2}}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{"/eapi/common/resource/dislike/reason", "/eapi/common/feed/resource/dislike", "/eapi/v1/radio/get", "/eapi/v3/song/detail", "/eapi/listen/together/sync/list/command/report"}) {
		t.Fatal(calls)
	}
}

// Check the wire payload using the fixture only. No real credential is loaded.
func checkNativeFMRequest(t *testing.T, r *http.Request) {
	t.Helper()
	data, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	form, err := url.ParseQuery(string(data))
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := hex.DecodeString(form.Get("params"))
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := aes.NewCipher([]byte("e82ckenh8dichen8"))
	if err != nil || len(ciphertext)%aes.BlockSize != 0 {
		t.Fatal("invalid encrypted request", err)
	}
	for i := 0; i < len(ciphertext); i += aes.BlockSize {
		cipher.Decrypt(ciphertext[i:i+aes.BlockSize], ciphertext[i:i+aes.BlockSize])
	}
	parts := strings.Split(string(ciphertext), "-36cd479b6b5-")
	if len(parts) != 3 {
		t.Fatal("invalid room request")
	}
	var outer struct {
		RoomID   string `json:"roomId"`
		Playlist string `json:"playlistParam"`
	}
	var list struct {
		ListMode      string
		ListModeParam string
		Version       []struct {
			UserID  int64
			Version int64
		}
	}
	var mode struct {
		FMRcmdUID int64 `json:"fmRcmdUid"`
		Init      bool
		ListMode  string
	}
	if json.Unmarshal([]byte(parts[1]), &outer) != nil || json.Unmarshal([]byte(outer.Playlist), &list) != nil || json.Unmarshal([]byte(list.ListModeParam), &mode) != nil ||
		outer.RoomID != "room" || list.ListMode != "FM" || mode.FMRcmdUID != 7 || !mode.Init || mode.ListMode != "FM" || len(list.Version) != 1 || list.Version[0].UserID != 7 || list.Version[0].Version != 2 {
		t.Fatalf("native FM parameters were not encoded correctly: %+v, %+v", list, mode)
	}
}

// The installed official plugin may be newer than the bundle. When provided,
// load its signed code with an isolated profile and a synthetic account.
func TestInstalledNativeFMRoom(t *testing.T) {
	dir := os.Getenv("CLOUDY_NATIVE_FM_TEST_PLUGIN")
	if dir == "" {
		t.Skip("set CLOUDY_NATIVE_FM_TEST_PLUGIN to an installed signed NetEase bundle")
	}
	p, err := Load(dir, t.TempDir(), Host{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.storage = map[string]json.RawMessage{"account": json.RawMessage(`{"id":"7"}`), "cookies": json.RawMessage(`{"MUSIC_U":"fixture"}`)}
	orig := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = orig })
	called := 0
	http.DefaultTransport = songTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/eapi/listen/together/sync/list/command/report" {
			t.Fatalf("unexpected route %q", r.URL.Path)
		}
		checkNativeFMRequest(t, r)
		called++
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"code":200,"data":{"success":true}}`)), Request: r}, nil
	})
	native := p.Ext().NativeFMRoom
	if native == nil {
		t.Fatal("installed official plugin did not load native FM adapter")
	}
	if err = native.ReplaceFM(t.Context(), "7", "room", music.RoomList{Display: []string{"42", "83"}, Mode: music.RoomOrderLoop, Versions: []music.RoomVersion{{User: "7", Version: 2}}}); err != nil {
		t.Fatal(err)
	}
	if called != 1 {
		t.Fatalf("expected one native FM request, received %d", called)
	}
}
