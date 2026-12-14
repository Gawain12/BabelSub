package lang

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Wikidata records a film's original language (P364) and links it to TMDB
// (P4947) and IMDb (P345). It needs no API key, so it is the tie-breaker when
// a video carries no audio language tag and the title / country guess is weak
// (an American film produced by a French company, an Italian one with a
// French-looking title).

const wikidataEndpoint = "https://query.wikidata.org/sparql"

var (
	wdMu    sync.Mutex
	imdbRe  = regexp.MustCompile(`^tt\d+$`)
	tmdbRe  = regexp.MustCompile(`^\d+$`)
	wdCache map[string][]string
)

// OriginalLanguages returns the ISO 639-1 codes Wikidata lists as the
// film's original language(s), looked up by TMDB or IMDb ID. Answers
// (including "none") are cached on disk.
func OriginalLanguages(ctx context.Context, tmdb, imdb string) ([]string, error) {
	var key, clause string
	switch {
	case tmdbRe.MatchString(tmdb):
		key, clause = "tmdb:"+tmdb, fmt.Sprintf(`?f wdt:P4947 "%s".`, tmdb)
	case imdbRe.MatchString(strings.ToLower(imdb)):
		imdb = strings.ToLower(imdb)
		key, clause = "imdb:"+imdb, fmt.Sprintf(`?f wdt:P345 "%s".`, imdb)
	default:
		return nil, nil
	}
	wdMu.Lock()
	if wdCache == nil {
		wdCache = loadWDCache()
	}
	if v, ok := wdCache[key]; ok {
		wdMu.Unlock()
		return v, nil
	}
	wdMu.Unlock()

	q := `SELECT ?code WHERE { ` + clause + ` ?f wdt:P364 ?l. ?l wdt:P218 ?code }`
	var codes []string
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		if codes, err = wdQuery(ctx, q); err == nil {
			break
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		time.Sleep(2 * time.Second)
	}
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range codes {
		if n := Normalize(c); n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	wdMu.Lock()
	wdCache[key] = out
	saveWDCache(wdCache)
	wdMu.Unlock()
	return out, nil
}

func wdQuery(ctx context.Context, q string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", wikidataEndpoint+"?query="+url.QueryEscape(q), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/sparql-results+json")
	req.Header.Set("User-Agent", "BabelSub/0.2 (https://github.com/Gawain12/BabelSub)")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Wikidata: HTTP %d", resp.StatusCode)
	}
	var r struct {
		Results struct {
			Bindings []struct {
				Code struct {
					Value string `json:"value"`
				} `json:"code"`
			} `json:"bindings"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("Wikidata: %w", err)
	}
	var out []string
	for _, b := range r.Results.Bindings {
		out = append(out, b.Code.Value)
	}
	return out, nil
}

func wdCachePath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "babelsub", "original_language.json")
}

func loadWDCache() map[string][]string {
	m := map[string][]string{}
	if p := wdCachePath(); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			json.Unmarshal(b, &m)
		}
	}
	return m
}

func saveWDCache(m map[string][]string) {
	p := wdCachePath()
	if p == "" {
		return
	}
	os.MkdirAll(filepath.Dir(p), 0755)
	if b, err := json.Marshal(m); err == nil {
		os.WriteFile(p, b, 0644)
	}
}

// FilmID identifies a film for a batch lookup.
type FilmID struct{ TMDB, IMDB string }

func filmKey(tmdb, imdb string) string {
	switch {
	case tmdbRe.MatchString(tmdb):
		return "tmdb:" + tmdb
	case imdbRe.MatchString(strings.ToLower(imdb)):
		return "imdb:" + strings.ToLower(imdb)
	}
	return ""
}

// CachedOriginal returns what is already known about a film's original
// language without touching the network.
func CachedOriginal(tmdb, imdb string) []string {
	k := filmKey(tmdb, imdb)
	if k == "" {
		return nil
	}
	wdMu.Lock()
	defer wdMu.Unlock()
	if wdCache == nil {
		wdCache = loadWDCache()
	}
	return wdCache[k]
}

// PrefetchOriginal looks up, in batches, the original languages of films
// not yet cached. Failures are ignored (callers fall back to guessing).
func PrefetchOriginal(ctx context.Context, films []FilmID) {
	wdMu.Lock()
	if wdCache == nil {
		wdCache = loadWDCache()
	}
	var tmdbs, imdbs []string
	seen := map[string]bool{}
	for _, f := range films {
		k := filmKey(f.TMDB, f.IMDB)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		if _, ok := wdCache[k]; ok {
			continue
		}
		if strings.HasPrefix(k, "tmdb:") {
			tmdbs = append(tmdbs, k[5:])
		} else {
			imdbs = append(imdbs, k[5:])
		}
	}
	wdMu.Unlock()

	run := func(ids []string, prop, prefix string) {
		for len(ids) > 0 && ctx.Err() == nil {
			n := min(len(ids), 300)
			chunk := ids[:n]
			ids = ids[n:]
			vals := make([]string, len(chunk))
			for i, id := range chunk {
				vals[i] = `"` + id + `"`
			}
			q := `SELECT ?id ?code WHERE { VALUES ?id { ` + strings.Join(vals, " ") + ` } ?f wdt:` + prop + ` ?id. OPTIONAL { ?f wdt:P364 ?l. ?l wdt:P218 ?code } }`
			rows, err := wdQueryPairs(ctx, q)
			if err != nil {
				return
			}
			got := map[string][]string{}
			found := map[string]bool{}
			for _, r := range rows {
				found[r[0]] = true
				if c := Normalize(r[1]); c != "" && !contains(got[r[0]], c) {
					got[r[0]] = append(got[r[0]], c)
				}
			}
			wdMu.Lock()
			for _, id := range chunk {
				// Films Wikidata does not know are not cached, so a later
				// single lookup may still find them once added.
				if found[id] {
					wdCache[prefix+id] = got[id]
				}
			}
			saveWDCache(wdCache)
			wdMu.Unlock()
		}
	}
	run(tmdbs, "P4947", "tmdb:")
	run(imdbs, "P345", "imdb:")
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func wdQueryPairs(ctx context.Context, q string) ([][2]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	form := url.Values{"query": {q}}
	req, err := http.NewRequestWithContext(ctx, "POST", wikidataEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/sparql-results+json")
	req.Header.Set("User-Agent", "BabelSub/0.2 (https://github.com/Gawain12/BabelSub)")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Wikidata: HTTP %d", resp.StatusCode)
	}
	var r struct {
		Results struct {
			Bindings []map[string]struct {
				Value string `json:"value"`
			} `json:"bindings"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}
	var out [][2]string
	for _, b := range r.Results.Bindings {
		out = append(out, [2]string{b["id"].Value, b["code"].Value})
	}
	return out, nil
}
