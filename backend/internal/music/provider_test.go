package music

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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
