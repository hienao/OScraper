package music

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Candidate struct {
	Provider, ID, Title, Artist, Album, ArtworkURL, LyricsURL string
	Confidence                                                float64
	Explanation                                               string
}
type Provider interface {
	Name() string
	Search(context.Context, Tags) ([]Candidate, error)
}

type searchKey struct{ name, endpoint, artist, album, title string }
type cachedSearch struct {
	results []Candidate
	expires time.Time
}
type searchFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	users   int
	results []Candidate
	err     error
}

const cacheLimit = 512

var searches = struct {
	sync.Mutex
	cache   map[searchKey]cachedSearch
	pending map[searchKey]*searchFlight
	next    map[string]time.Time
	slots   chan struct{}
}{cache: make(map[searchKey]cachedSearch), pending: make(map[searchKey]*searchFlight), next: make(map[string]time.Time), slots: make(chan struct{}, 4)}

type HTTPProvider struct {
	ProviderName, Endpoint, UserAgent string
	Client                            *http.Client
	Enabled                           bool
}

func (p HTTPProvider) Name() string { return p.ProviderName }
func (p HTTPProvider) Search(ctx context.Context, t Tags) ([]Candidate, error) {
	if !p.Enabled {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	k := searchKey{p.ProviderName, p.Endpoint, t.Artist, t.Album, t.Title}
	searches.Lock()
	if c, ok := searches.cache[k]; ok && time.Now().Before(c.expires) {
		searches.Unlock()
		return slices.Clone(c.results), nil
	}
	f := searches.pending[k]
	if f == nil {
		shared, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		f = &searchFlight{done: make(chan struct{}), cancel: cancel}
		searches.pending[k] = f
		go p.fetch(shared, k, t, f)
	}
	f.users++
	searches.Unlock()
	select {
	case <-ctx.Done():
		searches.Lock()
		f.users--
		if f.users == 0 && searches.pending[k] == f {
			delete(searches.pending, k)
			f.cancel()
		}
		searches.Unlock()
		return nil, ctx.Err()
	case <-f.done:
		return slices.Clone(f.results), f.err
	}
}

// Only the last departing waiter cancels a shared request.
func (p HTTPProvider) fetch(ctx context.Context, k searchKey, t Tags, f *searchFlight) {
	defer f.cancel()
	f.results, f.err = p.request(ctx, t)
	searches.Lock()
	defer searches.Unlock()
	defer close(f.done)
	if searches.pending[k] != f {
		return
	}
	delete(searches.pending, k)
	if f.err != nil || ctx.Err() != nil {
		return
	}
	now := time.Now()
	var oldest searchKey
	var first time.Time
	for key, c := range searches.cache {
		if now.After(c.expires) {
			delete(searches.cache, key)
			continue
		}
		if first.IsZero() || c.expires.Before(first) {
			oldest, first = key, c.expires
		}
	}
	if len(searches.cache) >= cacheLimit {
		delete(searches.cache, oldest)
	}
	searches.cache[k] = cachedSearch{f.results, now.Add(10 * time.Minute)}
}

func (p HTTPProvider) request(ctx context.Context, t Tags) ([]Candidate, error) {
	select {
	case searches.slots <- struct{}{}:
		defer func() { <-searches.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	interval := 300 * time.Millisecond
	if p.ProviderName == "musicbrainz" {
		interval = time.Second
	}
	for {
		searches.Lock()
		wait := time.Until(searches.next[p.ProviderName])
		if wait <= 0 {
			searches.next[p.ProviderName] = time.Now().Add(interval)
			searches.Unlock()
			break
		}
		searches.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if p.Endpoint == "" {
		return nil, fmt.Errorf("%s endpoint is not configured", p.ProviderName)
	}
	c := p.Client
	if c == nil {
		c = &http.Client{Timeout: 5 * time.Second}
	}
	q := url.Values{"artist": {t.Artist}, "album": {t.Album}, "title": {t.Title}}
	if p.Endpoint == recordingEndpoint {
		terms := []string{}
		for _, field := range []struct{ name, value string }{{"recording", t.Title}, {"artist", t.Artist}, {"release", t.Album}} {
			if field.value != "" {
				terms = append(terms, fmt.Sprintf("%s:%q", field.name, field.value))
			}
		}
		if len(terms) == 0 {
			return nil, errors.New("missing search metadata")
		}
		q = url.Values{"query": {strings.Join(terms, " AND ")}, "fmt": {"json"}, "limit": {"5"}}
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, p.Endpoint+"?"+q.Encode(), nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("User-Agent", p.UserAgent)
	if p.UserAgent == "" {
		req.Header.Set("User-Agent", "OScraper/0.1 music-metadata")
	}
	r, e := c.Do(req)
	if e != nil {
		return nil, e
	}
	defer r.Body.Close()
	if r.StatusCode == http.StatusTooManyRequests || r.StatusCode == http.StatusServiceUnavailable {
		value := r.Header.Get("Retry-After")
		until, _ := http.ParseTime(value)
		if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
			until = time.Now().Add(time.Duration(seconds) * time.Second)
		}
		searches.Lock()
		if until.After(searches.next[p.ProviderName]) {
			searches.next[p.ProviderName] = until
		}
		searches.Unlock()
	}
	if r.StatusCode/100 != 2 {
		return nil, fmt.Errorf("%s returned HTTP %d", p.ProviderName, r.StatusCode)
	}
	var v struct {
		Results    []Candidate `json:"results"`
		Recordings []struct {
			ID, Title string
			Artists   []struct {
				Name string
				Join string `json:"joinphrase"`
			} `json:"artist-credit"`
			Releases []struct{ ID, Title string }
		}
	}
	data, e := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if e != nil {
		return nil, e
	}
	if e = json.Unmarshal(data, &v); e != nil {
		return nil, e
	}
	if v.Results == nil && v.Recordings == nil {
		return nil, errors.New("invalid candidate response")
	}
	for _, rec := range v.Recordings {
		cand := Candidate{ID: rec.ID, Title: rec.Title}
		for _, a := range rec.Artists {
			cand.Artist += a.Name + a.Join
		}
		if len(rec.Releases) > 0 {
			rel := rec.Releases[0]
			cand.Album = rel.Title
			if rel.ID != "" {
				cand.ArtworkURL = "https://coverartarchive.org/release/" + url.PathEscape(rel.ID) + "/front"
			}
		}
		v.Results = append(v.Results, cand)
	}
	return slices.Clone(v.Results[:min(20, len(v.Results))]), nil
}

type Matcher struct{ Providers []Provider }

func (m Matcher) Match(ctx context.Context, t Tags) ([]Candidate, error) {
	var out []Candidate
	var problems []error
	for _, p := range m.Providers {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		cs, e := p.Search(ctx, t)
		if e != nil {
			problems = append(problems, fmt.Errorf("%s: %w", p.Name(), e))
			continue
		}
		for i := range cs {
			cs[i].Provider = p.Name()
			cs[i].Confidence = score(t, cs[i])
			if cs[i].Explanation == "" {
				cs[i].Explanation = "normalized metadata comparison"
			}
			out = append(out, cs[i])
		}
	}
	return out, errors.Join(problems...)
}
func score(t Tags, c Candidate) float64 {
	v := 0.
	if strings.EqualFold(strings.TrimSpace(t.Title), strings.TrimSpace(c.Title)) {
		v += .5
	}
	if strings.EqualFold(strings.TrimSpace(t.Artist), strings.TrimSpace(c.Artist)) {
		v += .3
	}
	if strings.EqualFold(strings.TrimSpace(t.Album), strings.TrimSpace(c.Album)) {
		v += .2
	}
	return v
}

const recordingEndpoint = "https://musicbrainz.org/ws/2/recording"

// Cover Art Archive is keyed by release ID, not free-text metadata.
func DefaultProviders() []Provider {
	return []Provider{HTTPProvider{ProviderName: "musicbrainz", Endpoint: recordingEndpoint, Enabled: true}, HTTPProvider{ProviderName: "netease", Enabled: false}, HTTPProvider{ProviderName: "qqmusic", Enabled: false}}
}
