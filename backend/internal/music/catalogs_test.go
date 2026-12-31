package music

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAnonymousCatalogs(t *testing.T) {
	for _, prefix := range []string{"MUSIC_NETEASE", "MUSIC_QQMUSIC"} {
		t.Setenv(prefix+"_URL", "")
		t.Setenv(prefix+"_TOKEN", "secret")
	}
	const net = `{"code":200,"result":{"songs":[{"id":42,"name":"曲","duration":180250,"artists":[{"name":"甲"},{"name":"乙"}]},{"id":42,"name":"曲"}]}}`
	const detail = `{"code":200,"songs":[{"id":42,"album":{"name":"专辑","publishTime":1738684800000,"picUrl":"http://p2.music.126.net/a/12.jpg"}}]}`
	const qq = `{"code":0,"subcode":0,"data":{"song":{"list":[{"songid":3,"interval":181,"songname":"歌","singer":[{"name":"歌手"}],"albumname":"专辑","albummid":"Aa1","pubtime":1191168000}]}}}`
	const apple = `{"results":[{"trackId":1,"trackTimeMillis":182100,"trackName":"Song","releaseDate":"2006-02-01"}]}`
	const mb = `{"recordings":[{"id":"abc","length":183500,"title":"Song","first-release-date":"2004"}]}`
	for i, tc := range []struct {
		name    string
		replies []string
		want    string
		year    int
		warning bool
	}{
		{"hit", []string{net, detail}, "netease", 2025, false},
		{"detail failure", []string{net, `{"code":500}`}, "netease", 0, false},
		{"empty", []string{`{"code":200,"result":{"songCount":0}}`, qq}, "qqmusic", 2007, false},
		{"denied", []string{`{"code":403}`, `{"code":-1,"message":"禁止跨域"}`, apple}, "itunes", 2006, true},
		{"timeout", []string{"timeout", `{"code":0,"data":{}}`, `{"results":[]}`, mb}, "musicbrainz", 2004, true},
		{"throttle", []string{`{"code":429}`, qq}, "qqmusic", 2007, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ps := DefaultProviders()
			var calls []string
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Error("credential leak")
				}
				if r.URL.Path == "/api/song/detail" && r.URL.Query().Get("ids") != "[42]" {
					t.Error(r.URL)
				}
				if r.URL.Path == "/api/search/get/web" && r.URL.Query().Get("s") == "" {
					t.Error(r.URL)
				}
				if r.URL.Host == "c.y.qq.com" && r.URL.Query().Get("w") == "" {
					t.Error(r.URL)
				}
				if r.URL.Host == "itunes.apple.com" && r.URL.Query().Get("country") != "CN" {
					t.Error(r.URL)
				}
				calls = append(calls, r.URL.Path)
				if len(calls) > len(tc.replies) {
					t.Error("extra lookup")
					return nil, context.Canceled
				}
				body := tc.replies[len(calls)-1]
				if body == "timeout" {
					return nil, context.DeadlineExceeded
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			for j, name := range []string{"netease", "qqmusic", "itunes", "musicbrainz"} {
				p := ps[j].(HTTPProvider)
				if !p.Enabled || !p.Builtin() || p.Name() != name || p.Token != "" {
					t.Fatal(p)
				}
				p.Client = client
				ps[j] = p
			}
			searches.Lock()
			clear(searches.next)
			clear(searches.health)
			clear(searches.cache)
			searches.Unlock()
			for range 2 {
				cs, err := (Matcher{ps}).Match(context.Background(), Tags{Title: fmt.Sprint(i)})
				if (err != nil) != tc.warning || len(cs) != 1 || cs[0].Provider != tc.want || cs[0].Year != tc.year {
					t.Fatal(cs, err, calls)
				}
				if cs[0].Duration != map[string]float64{"netease": 180.25, "qqmusic": 181, "itunes": 182.1, "musicbrainz": 183.5}[tc.want] {
					t.Fatal(cs)
				}
				if tc.name == "hit" && (cs[0].Artist != "甲 / 乙" || cs[0].Album != "专辑" || cs[0].ArtworkURL != "https://p2.music.126.net/a/12.jpg") {
					t.Fatal(cs)
				}
				if tc.warning {
					break
				}
			}
			if len(calls) != len(tc.replies) {
				t.Fatal(calls)
			}
		})
	}
}
func TestGatewayIsolation(t *testing.T) {
	t.Setenv("MUSIC_NETEASE_URL", "https://example.org/custom")
	t.Setenv("MUSIC_NETEASE_TOKEN", "private")
	t.Setenv("MUSIC_QQMUSIC_URL", "https://C.Y.QQ.COM./search")
	t.Setenv("MUSIC_QQMUSIC_TOKEN", "leak")
	ps := DefaultProviders()
	p := ps[0].(HTTPProvider)
	if p.Builtin() || p.Token != "private" || p.Endpoint != "https://example.org/custom" {
		t.Fatal(p)
	}
	// Gateways can also return the legacy MusicBrainz shape. Neither
	// response shape provides trusted timing for automatic selection.
	p.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		const body = `{"results":[{"id":"1","title":"Song","duration":180}],"recordings":[{"id":"2","title":"Song","length":180000}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	cs, err := p.lookup(context.Background(), Tags{Title: "Song"}, new(time.Time))
	if err != nil || len(cs) != 2 || cs[0].Duration != 0 || cs[1].Duration != 0 {
		t.Fatal(cs, err)
	}
	for _, v := range ps[1:] {
		src := v.(HTTPProvider)
		if src.Token != "" || src.Name() == "qqmusic" && src.Endpoint != "" {
			t.Fatal(src)
		}
	}
	for _, raw := range []string{"http://localhost/1.jpg", "https://p1.music.126.net@evil.test/a/1.jpg", "https://p2.music.126.net/a/1.jpg?token=leak", "javascript:alert(1)"} {
		if safeCover("netease", raw) != "" {
			t.Error(raw)
		}
	}
}
func TestQQBusinessErrors(t *testing.T) {
	for _, raw := range []string{`{"code":0,"subcode":1,"data":{"song":{"list":[]}}}`, `{"data":{"song":{"list":[]}}}`, `{"code":0,"data":{"song":{"list":[{}]}}}`, `{"code":0,"message":"禁止跨域","data":{"song":{"list":[]}}}`} {
		if _, err := decodeQQ([]byte(raw)); err == nil {
			t.Error(raw)
		}
	}
}
