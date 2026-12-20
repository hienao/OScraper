package music

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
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

var providerCache = struct {
	sync.Mutex
	values map[string]struct{ expires time.Time }
}{values: map[string]struct{ expires time.Time }{}}
var providerLast = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

type HTTPProvider struct {
	ProviderName, Endpoint, UserAgent string
	Client                            *http.Client
	Enabled                           bool
}

func (p HTTPProvider) Name() string { return p.ProviderName }
func (p HTTPProvider) Search(ctx context.Context, t Tags) ([]Candidate, error) {
	key := p.ProviderName + "|" + t.Artist + "|" + t.Album + "|" + t.Title
	providerCache.Lock()
	if v, ok := providerCache.values[key]; ok && time.Now().Before(v.expires) {
		providerCache.Unlock()
		return nil, nil
	}
	providerCache.Unlock()
	providerLast.Lock()
	if last := providerLast.at[p.ProviderName]; time.Since(last) < 300*time.Millisecond {
		providerLast.Unlock()
		return nil, fmt.Errorf("%s rate limited locally", p.ProviderName)
	}
	providerLast.at[p.ProviderName] = time.Now()
	providerLast.Unlock()
	if !p.Enabled {
		return nil, nil
	}
	if p.Endpoint == "" {
		return nil, fmt.Errorf("%s endpoint is not configured", p.ProviderName)
	}
	c := p.Client
	if c == nil {
		c = &http.Client{Timeout: 5 * time.Second}
	}
	q := url.Values{"artist": {t.Artist}, "album": {t.Album}, "title": {t.Title}}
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
	if r.StatusCode/100 != 2 {
		return nil, fmt.Errorf("%s returned HTTP %d", p.ProviderName, r.StatusCode)
	}
	var v struct {
		Results []Candidate `json:"results"`
	}
	if e = json.NewDecoder(r.Body).Decode(&v); e != nil {
		return nil, e
	}
	providerCache.Lock()
	providerCache.values[key] = struct{ expires time.Time }{time.Now().Add(10 * time.Minute)}
	providerCache.Unlock()
	return v.Results, nil
}

type Matcher struct{ Providers []Provider }

func (m Matcher) Match(ctx context.Context, t Tags) ([]Candidate, error) {
	var out []Candidate
	for _, p := range m.Providers {
		cs, e := p.Search(ctx, t)
		if e != nil {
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
	return out, nil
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
func DefaultProviders() []Provider {
	return []Provider{HTTPProvider{ProviderName: "musicbrainz", Endpoint: "https://musicbrainz.org/ws/2/recording", Enabled: true}, HTTPProvider{ProviderName: "cover-art-archive", Endpoint: "https://coverartarchive.org/release", Enabled: true}, HTTPProvider{ProviderName: "netease", Enabled: false}, HTTPProvider{ProviderName: "qqmusic", Enabled: false}}
}
