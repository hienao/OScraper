package music

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
)

type Candidate struct {
	Duration                                                  float64
	Version, AlbumArtist, Genre                               string
	TrackNumber, DiscNumber                                   int
	Key                                                       string `json:"key,omitempty"`
	Provider, ID, Title, Artist, Album, ArtworkURL, LyricsURL string
	Year                                                      int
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
	gates   map[string]chan struct{}
	health  map[string]Health
}{gates: make(map[string]chan struct{}), cache: make(map[searchKey]cachedSearch), pending: make(map[searchKey]*searchFlight), next: make(map[string]time.Time), health: make(map[string]Health)}

type HTTPProvider struct {
	ProviderName, Endpoint, UserAgent string
	Client                            *http.Client
	Token                             string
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
	if f.err == nil && p.Endpoint == neteaseEndpoint {
		p.enrichNetEase(ctx, f.results)
	}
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

type Health struct {
	Failures int        `json:"failures,omitempty"`
	Resume   *time.Time `json:"resume_at,omitempty"`
	Reason   string     `json:"reason,omitempty"`
}

func (p HTTPProvider) key() string { return p.ProviderName + "|" + p.Endpoint }
func (p HTTPProvider) Health() Health {
	searches.Lock()
	defer searches.Unlock()
	h := searches.health[p.key()]
	if h.Resume != nil && time.Now().After(*h.Resume) {
		h.Resume = nil
	}
	return h
}
func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
func retryTime(value string) time.Time {
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return time.Now().Add(time.Duration(seconds) * time.Second)
	}
	until, _ := http.ParseTime(value)
	return until
}

// Apply backoff across searches and probes. Never sleep through an outage
// while a lower-priority provider could serve the same track.
func (p HTTPProvider) request(ctx context.Context, t Tags) ([]Candidate, error) {
	if p.Endpoint == "" {
		return nil, errors.New("not configured")
	}
	interval := 300 * time.Millisecond
	switch p.ProviderName {
	case "netease", "qqmusic":
		if p.Builtin() {
			interval = time.Second
		}
	case "musicbrainz":
		interval = time.Second
	case "itunes":
		interval = 3100 * time.Millisecond
	}
	key := p.key()
	searches.Lock()
	gate := searches.gates[key]
	if gate == nil {
		gate = make(chan struct{}, 1)
		searches.gates[key] = gate
	}
	searches.Unlock()
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	for {
		searches.Lock()
		h := searches.health[key]
		if h.Resume != nil && time.Now().Before(*h.Resume) {
			searches.Unlock()
			return nil, fmt.Errorf("%s · retry %s", h.Reason, h.Resume.UTC().Format(time.RFC3339))
		}
		wait := time.Until(searches.next[key])
		if wait <= 0 {
			searches.next[key] = time.Now().Add(interval)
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
	var until time.Time
	cs, err := p.lookup(ctx, t, &until)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	searches.Lock()
	defer searches.Unlock()
	if err == nil {
		delete(searches.health, key)
		return cs, nil
	}
	h := searches.health[key]
	h.Failures++
	h.Reason = err.Error()
	delay := time.Second << min(5, h.Failures-1)
	if h.Failures >= 3 {
		delay = time.Minute
	}
	// Back off ordinary transport failures too. A new request during a
	// short transport backoff can queue, while explicit throttles fail fast.
	next := time.Now().Add(delay + time.Duration(rand.IntN(250))*time.Millisecond)
	searches.next[key] = maxTime(searches.next[key], next)
	if h.Failures >= 3 || !until.IsZero() || strings.HasPrefix(h.Reason, "HTTP 429") || strings.HasPrefix(h.Reason, "HTTP 503") {
		if until.After(next) {
			next = until
		}
		if h.Resume != nil && h.Resume.After(next) {
			next = *h.Resume
		}
		h.Resume = &next
		err = fmt.Errorf("%s · retry %s", h.Reason, next.UTC().Format(time.RFC3339))
	}
	searches.health[key] = h
	return nil, err
}
func (p HTTPProvider) lookup(ctx context.Context, t Tags, until *time.Time) ([]Candidate, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client := http.Client{}
	if p.Client != nil {
		client = *p.Client
	}
	if p.Builtin() {
		client.Jar = nil
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	q := url.Values{"artist": {t.Artist}, "album": {t.Album}, "title": {t.Title}}
	switch p.Endpoint {
	case neteaseEndpoint, qqEndpoint:
		term := strings.TrimSpace(t.Title + " " + t.Artist + " " + t.Album)
		if term == "" {
			return nil, errors.New("missing search metadata")
		}
		if p.Endpoint == neteaseEndpoint {
			q = url.Values{"s": {term}, "type": {"1"}, "offset": {"0"}, "limit": {"5"}}
		} else {
			q = url.Values{"w": {term}, "format": {"json"}, "p": {"1"}, "n": {"5"}}
		}
	case detailEndpoint:
		q = url.Values{"ids": {t.Title}}
	}
	if p.ProviderName == "itunes" {
		q = url.Values{"term": {strings.TrimSpace(t.Title + " " + t.Artist + " " + t.Album)}, "media": {"music"}, "entity": {"song"}, "country": {"CN"}, "limit": {"5"}}
	}
	if p.ProviderName == "musicbrainz" {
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
		return nil, errors.New("invalid endpoint")
	}
	req.Header.Set("User-Agent", p.UserAgent)
	if p.UserAgent == "" {
		req.Header.Set("User-Agent", "OScraper/1.0 ( https://github.com/hienao/OScraper )")
	}
	if p.Token != "" && !p.Builtin() && !builtinHost(req.URL.Hostname()) {
		req.Header.Set("Authorization", "Bearer "+p.Token)
	}
	r, e := client.Do(req)
	if e != nil {
		return nil, errors.New("connection failed")
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		*until = retryTime(r.Header.Get("Retry-After"))
		reason := fmt.Sprintf("HTTP %d", r.StatusCode)
		switch who := strings.ToLower(r.Header.Get("X-RateLimit-Who")); who {
		case "global", "global/search-shed", "search-shed", "ip", "user-agent", "application", "client":
			reason += " " + who
		}
		return nil, errors.New(reason)
	}
	data, e := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if e != nil || len(data) > 1<<20 {
		return nil, errors.New("invalid response")
	}
	switch p.Endpoint {
	case neteaseEndpoint, detailEndpoint:
		return decodeNetEase(data, p.Endpoint == detailEndpoint)
	case qqEndpoint:
		return decodeQQ(data)
	}
	if p.ProviderName == "itunes" {
		var v struct {
			Results []struct {
				TrackTimeMillis, TrackID                                          int64
				CollectionArtistName, PrimaryGenreName                            string
				TrackNumber, DiscNumber                                           int
				TrackName, ArtistName, CollectionName, ReleaseDate, ArtworkUrl100 string
			}
		}
		if json.Unmarshal(data, &v) != nil || v.Results == nil {
			return nil, errors.New("invalid iTunes response")
		}
		var out []Candidate
		for _, a := range v.Results {
			if a.TrackID > 0 && a.TrackName != "" {
				out = append(out, Candidate{Duration: float64(a.TrackTimeMillis) / 1000, AlbumArtist: a.CollectionArtistName, Genre: a.PrimaryGenreName, TrackNumber: a.TrackNumber, DiscNumber: a.DiscNumber, ID: strconv.FormatInt(a.TrackID, 10), Title: a.TrackName, Artist: a.ArtistName, Album: a.CollectionName, Year: dateYear(a.ReleaseDate), ArtworkURL: a.ArtworkUrl100})
			}
		}
		if len(out) == 0 && len(v.Results) > 0 {
			return nil, errors.New("invalid iTunes tracks")
		}
		return out[:min(5, len(out))], nil
	}
	var v struct {
		Results []struct {
			ID, Title, Artist, Album, ArtworkURL string
			Year                                 int
		} `json:"results"`
		Recordings []struct {
			Length         int64
			Disambiguation string
			ID, Title      string
			Artists        []struct {
				Name string
				Join string `json:"joinphrase"`
			} `json:"artist-credit"`
			FirstRelease string `json:"first-release-date"`
			Releases     []struct{ ID, Title, Date string }
		}
	}
	if json.Unmarshal(data, &v) != nil || (p.ProviderName == "musicbrainz" && v.Recordings == nil) || ((p.ProviderName == "netease" || p.ProviderName == "qqmusic") && v.Results == nil) {
		return nil, errors.New("invalid metadata response")
	}
	if v.Results == nil && v.Recordings == nil {
		return nil, errors.New("invalid candidate response")
	}
	// Preserve the original gateway contract. Unspecified units and
	// additional gateway fields are never inferred as writable metadata.
	var results []Candidate
	for _, r := range v.Results {
		results = append(results, Candidate{ID: r.ID, Title: r.Title, Artist: r.Artist, Album: r.Album, Year: r.Year, ArtworkURL: r.ArtworkURL})
	}
	for _, rec := range v.Recordings {
		cand := Candidate{Version: rec.Disambiguation, ID: rec.ID, Title: rec.Title, Year: dateYear(rec.FirstRelease)}
		// Only the built-in source supplies trusted units, and a recording
		// with multiple releases does not identify a unique album.
		if p.Endpoint == recordingEndpoint && len(rec.Releases) <= 1 {
			cand.Duration = float64(rec.Length) / 1000
		}
		for _, a := range rec.Artists {
			cand.Artist += a.Name + a.Join
		}
		if len(rec.Releases) > 0 {
			rel := rec.Releases[0]
			cand.Album = rel.Title
			if year := dateYear(rel.Date); year != 0 {
				cand.Year = year
			}
			if rel.ID != "" {
				cand.ArtworkURL = "https://coverartarchive.org/release/" + url.PathEscape(rel.ID) + "/front"
			}
		}
		results = append(results, cand)
	}
	return slices.Clone(results[:min(20, len(results))]), nil
}

type PartialError struct{ error }

type Matcher struct{ Providers []Provider }

func (m Matcher) Match(ctx context.Context, t Tags) ([]Candidate, error) {
	return m.MatchWithSource(ctx, t, nil)
}
func (m Matcher) MatchWithSource(ctx context.Context, t Tags, source func(string)) ([]Candidate, error) {
	var out []Candidate
	var problems []error
	empty := false
	for _, p := range m.Providers {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if source != nil {
			source(p.Name())
		}
		cs, e := p.Search(ctx, t)
		if e != nil {
			problems = append(problems, fmt.Errorf("%s: %w", p.Name(), e))
			continue
		}
		seen := map[string]bool{}
		for _, raw := range cs {
			c := Candidate{Provider: p.Name(), ID: clean(raw.ID), Title: clean(raw.Title), Artist: clean(raw.Artist), Album: clean(raw.Album), Key: uuid.NewString()}
			if c.Title == "" || seen[c.ID] {
				continue
			}
			if c.ID != "" {
				seen[c.ID] = true
			}
			c.Year = validYear(raw.Year)
			c.AlbumArtist = clean(raw.AlbumArtist)
			c.Genre = clean(raw.Genre)
			if raw.TrackNumber > 0 && raw.TrackNumber <= 65535 {
				c.TrackNumber = raw.TrackNumber
			}
			if raw.DiscNumber > 0 && raw.DiscNumber <= 65535 {
				c.DiscNumber = raw.DiscNumber
			}
			c.Version = clean(raw.Version)
			if raw.Duration > 0 && raw.Duration < 86400 && (raw.Version == "" || c.Version != "") {
				c.Duration = raw.Duration
			}
			c.ArtworkURL = safeCover(p.Name(), raw.ArtworkURL)
			var fields []string
			for _, f := range []struct {
				name, a, b string
				weight     float64
			}{{"title", t.Title, c.Title, .5}, {"artist", t.Artist, c.Artist, .3}, {"album", t.Album, c.Album, .2}} {
				if f.b != "" && strings.EqualFold(strings.TrimSpace(f.a), f.b) {
					fields = append(fields, f.name)
					c.Confidence += f.weight
				}
			}
			c.Explanation = strings.Join(fields, ",")
			if c.Explanation == "" {
				c.Explanation = "search"
			}
			out = append(out, c)
		}
		if len(out) > 0 {
			break
		}
		if len(cs) == 0 {
			empty = true
		} else {
			problems = append(problems, fmt.Errorf("%s: invalid tracks", p.Name()))
		}
	}
	if empty && len(problems) > 0 && len(out) == 0 {
		return out, PartialError{errors.Join(problems...)}
	}
	return out, errors.Join(problems...)
}
func clean(s string) string {
	if len(s) > 500 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return ""
	}
	return strings.TrimSpace(s)
}

const recordingEndpoint = "https://musicbrainz.org/ws/2/recording"

func DefaultProviders() []Provider {
	var out []Provider
	for _, name := range []string{"netease", "qqmusic"} {
		prefix := "MUSIC_" + strings.ToUpper(name)
		p := HTTPProvider{ProviderName: name, Enabled: true, Endpoint: neteaseEndpoint}
		if name == "qqmusic" {
			p.Endpoint = qqEndpoint
		}
		if raw := strings.TrimSpace(os.Getenv(prefix + "_URL")); raw != "" {
			// Fail closed on invalid overrides. Do not silently send gateway searches elsewhere.
			p.Endpoint = ""
			u, err := url.Parse(raw)
			if err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && !builtinHost(u.Hostname()) {
				p.Endpoint = u.String()
				p.Token = os.Getenv(prefix + "_TOKEN")
			}
		}
		out = append(out, p)
	}
	return append(out, HTTPProvider{ProviderName: "itunes", Endpoint: itunesEndpoint, Enabled: true}, HTTPProvider{ProviderName: "musicbrainz", Endpoint: recordingEndpoint, Enabled: true})
}

// Probe bypasses the result cache but observes shared throttling.
func (p HTTPProvider) Probe(ctx context.Context) error {
	cs, err := p.request(ctx, Tags{Title: "Fur Elise", Artist: "Beethoven"})
	if err == nil && len(cs) > 0 && !slices.ContainsFunc(cs, func(c Candidate) bool { return clean(c.Title) != "" }) {
		return errors.New("invalid tracks")
	}
	return err
}
