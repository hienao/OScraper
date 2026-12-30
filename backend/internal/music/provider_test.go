package music

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProviderCacheAndCoalescing(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 2 {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		time.Sleep(40 * time.Millisecond)
		fmt.Fprintf(w, `{"results":[{"Title":"%s"}]}`, r.URL.Query().Get("title"))
	}))
	defer server.Close()
	p := HTTPProvider{ProviderName: "test", Endpoint: server.URL, Enabled: true}
	ctx := context.Background()
	tags := Tags{Title: "first"}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			result, err := p.Search(ctx, tags)
			if err != nil || len(result) != 1 || result[0].Title != "first" {
				t.Errorf("search %v %v", result, err)
				return
			}
			result[0].Title = "modified"
		})
	}
	wg.Wait()
	result, err := p.Search(ctx, tags)
	if err != nil || len(result) != 1 || result[0].Title != "first" || hits.Load() != 1 {
		t.Fatal(result, err, hits.Load())
	}
	tags.Title = "next"
	start := time.Now()
	if _, err = p.Search(ctx, tags); err == nil {
		t.Fatal("expected 504")
	}
	result, err = p.Search(ctx, tags)
	if err != nil || len(result) != 1 || result[0].Title != "next" || hits.Load() != 3 || time.Since(start) < 290*time.Millisecond {
		t.Fatal(result, err, hits.Load())
	}
	p.ProviderName = "other"
	if _, err = p.Search(ctx, tags); err != nil || hits.Load() != 4 {
		t.Fatal("cross-provider collision")
	}
	k := searchKey{"other", server.URL, "", "", "next"}
	searches.Lock()
	searches.cache[k] = cachedSearch{expires: time.Now().Add(-time.Second)}
	for i := range cacheLimit - 3 {
		searches.cache[searchKey{title: fmt.Sprint(i)}] = cachedSearch{expires: time.Now().Add(time.Minute)}
	}
	searches.Unlock()
	if _, err = p.Search(ctx, tags); err != nil || hits.Load() != 5 {
		t.Fatal("expired cache")
	}
	searches.Lock()
	size := len(searches.cache)
	for key := range searches.cache {
		if key.name == "" {
			delete(searches.cache, key)
		}
	}
	searches.Unlock()
	if size > cacheLimit {
		t.Fatal(size)
	}
}

func TestProviderSharedCancellation(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
			fmt.Fprint(w, `{"recordings":[{"title":"test","artist-credit":[{"name":"artist"}],"releases":[{"id":"1","title":"album"}]}]}`)
		case <-r.Context().Done():
			t.Error("second waiter lost request")
		case <-time.After(3 * time.Second):
		}
	}))
	defer server.Close()
	p := HTTPProvider{ProviderName: "shared", Endpoint: server.URL, Enabled: true}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := p.Search(ctx, Tags{}); done <- err }()
	<-started
	result := make(chan []Candidate, 1)
	go func() { cs, _ := p.Search(context.Background(), Tags{}); result <- cs }()
	for deadline := time.Now().Add(time.Second); ; {
		searches.Lock()
		f := searches.pending[searchKey{name: "shared", endpoint: server.URL}]
		ready := f != nil && f.users == 2
		searches.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no coalescing")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if <-done != context.Canceled {
		t.Fatal("waiter not cancelled")
	}
	close(release)
	if cs := <-result; len(cs) != 1 || cs[0].Artist != "artist" || cs[0].ArtworkURL != "https://coverartarchive.org/release/1/front" {
		t.Fatal(cs)
	}
}

func TestMusicSourcesAndBackoff(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		q := r.URL.Query()
		if !strings.Contains(r.UserAgent(), "github.com/hienao/OScraper") {
			t.Error("missing contact")
		}
		switch r.URL.Path {
		case "/musicbrainz":
			if q.Get("query") != `recording:"歌曲" AND artist:"歌手"` {
				t.Error(q)
			}
			fmt.Fprint(w, `{"recordings":[{"id":"r","title":"歌曲","artist-credit":[{"name":"歌手"}],"releases":[{"title":"专辑"}]}]}`)
		case "/itunes":
			if q.Get("term") != "歌曲 歌手" || q.Get("entity") != "song" {
				t.Error(q)
			}
			fmt.Fprint(w, `{"results":[{"trackId":1,"trackName":"歌曲","artistName":"歌手","collectionName":"专辑","previewUrl":"ignored"}]}`)
		case "/netease", "/qqmusic":
			if q.Get("title") != "歌曲" {
				t.Error(q)
			}
			fmt.Fprint(w, `{"results":[{"id":"a","title":"歌曲","artist":"歌手","album":"专辑","Provider":"fake","LyricsURL":"ignored"}]}`)
		case "/503":
			w.Header().Set("X-RateLimit-Who", "search-shed")
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(503)
		case "/429":
			w.Header().Set("X-RateLimit-Who", "global")
			w.Header().Set("Retry-After", time.Now().Add(time.Minute).UTC().Format(http.TimeFormat))
			w.WriteHeader(429)
		case "/empty":
			fmt.Fprint(w, `{"results":[]}`)
		default:
			http.Redirect(w, r, "/netease", 302)
		}
	}))
	defer server.Close()
	p := func(name string) HTTPProvider {
		return HTTPProvider{ProviderName: name, Enabled: true, Endpoint: server.URL + "/" + name}
	}
	ctx := context.Background()
	tags := Tags{Title: "歌曲", Artist: "歌手"}
	for _, name := range []string{"musicbrainz", "itunes", "netease", "qqmusic"} {
		cs, e := Matcher{[]Provider{p(name)}}.Match(ctx, tags)
		if e != nil || len(cs) != 1 || cs[0].Album != "专辑" || cs[0].Explanation != "title,artist" || cs[0].Provider != name || cs[0].LyricsURL != "" {
			t.Fatal(name, cs, e)
		}
	}
	for code, who := range map[string]string{"503": "search-shed", "429": "global"} {
		src := p(code)
		before := hits.Load()
		cs, e := Matcher{[]Provider{src, p("netease")}}.Match(ctx, tags)
		if len(cs) != 1 || e == nil || !strings.Contains(e.Error(), who) {
			t.Fatal(cs, e)
		}
		if _, err := src.Search(ctx, Tags{Title: "other"}); err == nil || hits.Load() != before+1 {
			t.Fatal("cooldown or cache")
		}
		if src.Health().Resume == nil || (code == "429" && time.Until(*src.Health().Resume) < 50*time.Second) {
			t.Fatal("retry date")
		}
	}
	src := p("503")
	for i := 2; i <= 3; i++ {
		searches.Lock()
		h := searches.health[src.key()]
		h.Resume = nil
		delete(searches.next, src.key())
		searches.health[src.key()] = h
		searches.Unlock()
		_, _ = src.Search(ctx, tags)
		if src.Health().Failures != i || time.Until(*src.Health().Resume) < time.Duration(map[int]int{2: 1900, 3: 59900}[i])*time.Millisecond {
			t.Fatal(src.Health())
		}
	}
	_, e := Matcher{[]Provider{p("empty"), src}}.Match(ctx, tags)
	if _, ok := e.(PartialError); !ok {
		t.Fatal(e)
	}
	if err := p("redirect").Probe(ctx); err == nil {
		t.Fatal("followed redirect")
	}
}
