package downloader

import (
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Gawain12/BabelSub/pkg/config"
)

const maxDownload = 32 << 20

// Provider names as reported in SubtitleSource.Provider.
const (
	SubtitleCat   = "subtitlecat"
	ASSRT         = "assrt"
	OpenSubtitles = "opensubtitles"
	SubHD         = "subhd"
)

type SubtitleSource struct {
	Provider    string `json:"provider"`
	Language    string `json:"language"`
	DownloadURL string `json:"download_url"`
	Filename    string `json:"filename"`
	Info        string `json:"info,omitempty"` // free-form details: release group, language mix, downloads…
	// Manual marks results that cannot be downloaded automatically
	// (DownloadURL is a web page the user opens in a browser).
	Manual bool `json:"manual,omitempty"`
	// Langs lists every language in the file when the source says so
	// (e.g. a Chinese-English bilingual file is Language "zh", Langs [zh en]).
	Langs []string `json:"langs,omitempty"`
}

type Provider struct {
	client *http.Client
	cfg    config.ProviderConfig
}

// NewProvider returns a provider with only SubtitleCat enabled (no keys needed).
func NewProvider() *Provider {
	return NewProviderWithConfig(config.ProviderConfig{EnableSubtitleCat: true})
}

func NewProviderWithConfig(cfg config.ProviderConfig) *Provider {
	return &Provider{
		client: &http.Client{Timeout: 30 * time.Second},
		cfg:    cfg,
	}
}

// Enabled lists the providers that will take part in Search, in the order
// their results are returned: human-made sources before SubtitleCat, whose
// non-English files are mostly machine translations.
func (p *Provider) Enabled() []string {
	var out []string
	if p.cfg.EnableASSRT && p.cfg.ASSRTToken != "" {
		out = append(out, ASSRT)
	}
	if p.cfg.EnableSubHD {
		out = append(out, SubHD)
	}
	if p.cfg.EnableOpenSubtitles && p.cfg.OpenSubtitlesKey != "" {
		out = append(out, OpenSubtitles)
	}
	if p.cfg.EnableSubtitleCat {
		out = append(out, SubtitleCat)
	}
	return out
}

// Search queries every enabled provider concurrently. lang is an optional
// language hint (providers that support server-side filtering use it); results
// are not filtered by it here. Errors are reported per provider so one failing
// source does not hide the others.
func (p *Provider) Search(title, lang string) ([]SubtitleSource, map[string]string) {
	return p.SearchMovie(title, lang, MovieIDs{})
}

// MovieIDs identifies a film in external databases. Providers that support
// it (OpenSubtitles) search by ID, which avoids unrelated title matches.
type MovieIDs struct {
	TMDB string
	IMDB string
	Year int // release year; results naming a different year are dropped

	// Titles of a library item. When the search text is one of these (i.e.
	// the user did not type a custom query), each site is searched with the
	// title it indexes best: Chinese sites with the Chinese name, SubtitleCat
	// with the English release title.
	LocalTitle    string // display name in the library (usually Chinese)
	OriginalTitle string
	ReleaseTitle  string // Latin title parsed from the video file name
}

// LibraryMovie builds MovieIDs for a library item.
func LibraryMovie(name, original, path string, year int, tmdb, imdb string) MovieIDs {
	return MovieIDs{TMDB: tmdb, IMDB: imdb, Year: year, LocalTitle: name, OriginalTitle: original, ReleaseTitle: ReleaseTitle(path)}
}

// queryFor picks the search text for one provider.
func (m MovieIDs) queryFor(provider, typed string) string {
	custom := typed != "" && typed != m.LocalTitle && typed != m.OriginalTitle && typed != m.ReleaseTitle
	if custom {
		return typed
	}
	first := func(c ...string) string {
		for _, x := range c {
			if x = strings.TrimSpace(x); x != "" {
				return x
			}
		}
		return typed
	}
	var q string
	switch provider {
	case ASSRT, SubHD:
		local := m.LocalTitle
		if !hasHan(local) {
			local = ""
		}
		q = first(local, m.OriginalTitle, m.ReleaseTitle)
	case SubtitleCat:
		q = first(m.ReleaseTitle, m.OriginalTitle, m.LocalTitle)
	default:
		q = first(typed, m.OriginalTitle, m.LocalTitle)
	}
	// Very short titles (e.g. 初吻) are rejected or too vague; add the year.
	if len([]rune(q)) < 3 && m.Year > 0 {
		q = fmt.Sprintf("%s %d", q, m.Year)
	}
	return q
}

func hasHan(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

var (
	releaseYear  = regexp.MustCompile(`^(?:19|20)\d{2}$`)
	releaseSplit = regexp.MustCompile(`[.\s_]+`)
	releaseTag   = regexp.MustCompile(`^\[[^\]]*\]\.?|^【[^】]*】`)
)

// ReleaseTitle extracts the Latin title from a scene-style file name, e.g.
// "[邪恶不存在].Evil.Does.Not.Exist.2023.ITA.BluRay.mkv" → "Evil Does Not Exist".
// It returns "" when the name has no year or no Latin title before it.
func ReleaseTitle(path string) string {
	base := path
	if i := strings.LastIndexAny(base, "/\\"); i >= 0 {
		base = base[i+1:]
	}
	base = strings.TrimSuffix(base, filepath.Ext(base))
	base = releaseTag.ReplaceAllString(base, "")
	var words []string
	for _, w := range releaseSplit.Split(base, -1) {
		if releaseYear.MatchString(strings.Trim(w, "()")) {
			break
		}
		if hasHan(w) {
			if len(words) == 0 {
				continue // leading Chinese name, e.g. 昨日青春.Happyend.2024
			}
			return ""
		}
		words = append(words, w)
	}
	t := strings.TrimSpace(strings.Join(words, " "))
	if len(words) == len(releaseSplit.Split(base, -1)) || t == "" {
		return "" // no year found: not a release name
	}
	for _, r := range t {
		if r > 0x24F { // non-Latin script
			return ""
		}
	}
	return t
}

// SearchMovie is Search with optional database IDs.
func (p *Provider) SearchMovie(title, lang string, ids MovieIDs) ([]SubtitleSource, map[string]string) {
	names := p.Enabled()
	results := make([][]SubtitleSource, len(names))
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			q := ids.queryFor(name, title)
			switch name {
			case SubtitleCat:
				results[i], errs[i] = p.FetchSubtitleCat(q)
			case ASSRT:
				results[i], errs[i] = p.SearchASSRT(q)
			case SubHD:
				results[i], errs[i] = p.SearchSubHD(q)
			case OpenSubtitles:
				results[i], errs[i] = p.searchOpenSubtitles(q, lang, ids)
			}
		}(i, name)
	}
	wg.Wait()

	var all []SubtitleSource
	failed := map[string]string{}
	for i, name := range names {
		if errs[i] != nil {
			failed[name] = errs[i].Error()
		}
		for _, r := range results[i] {
			if ids.Year == 0 || yearFits(r.Filename+" "+r.Info, ids.Year) {
				all = append(all, r)
			}
		}
	}
	return all, failed
}

var yearRe = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)\d{2})(?:[^0-9p]|$)`)

// yearFits is false only when the text names years and none is within one
// year of want (e.g. the 1930 version showing up for a 2022 remake).
func yearFits(text string, want int) bool {
	m := yearRe.FindAllStringSubmatch(text, -1)
	if len(m) == 0 {
		return true
	}
	for _, x := range m {
		y, _ := strconv.Atoi(x[1])
		if y >= want-1 && y <= want+1 {
			return true
		}
	}
	return false
}

var (
	scDetailRegex = regexp.MustCompile(`href=["']/?(subs/\d+/[^"'\s]+\.html)["']`)
	scSrtRegex    = regexp.MustCompile(`href=["']/?(subs/\d+/([^"'\s]+-([a-zA-Z0-9-]+)\.srt))["']`)
	scQueryClean  = regexp.MustCompile(`[^\p{L}\p{N}]+`)
)

// scMaxPages caps how many release pages are opened per search; each release
// page only lists the languages translated for that one release.
const scMaxPages = 4

// FetchSubtitleCat searches SubtitleCat and collects .srt files from the best
// matching release pages.
func (p *Provider) FetchSubtitleCat(title string) ([]SubtitleSource, error) {
	query := strings.TrimSpace(scQueryClean.ReplaceAllString(title, " "))
	if query == "" {
		return nil, fmt.Errorf("搜索词为空")
	}
	body, err := p.getPage("https://www.subtitlecat.com/index.php?search=" + url.QueryEscape(query))
	if err != nil {
		return nil, err
	}

	// Rank release pages: pages whose slug contains every query word first,
	// keeping the site's own order otherwise.
	words := strings.Fields(strings.ToLower(query))
	var exact, rest []string
	seenPage := map[string]bool{}
	for _, m := range scDetailRegex.FindAllStringSubmatch(body, -1) {
		pg := strings.TrimPrefix(m[1], "/")
		if seenPage[pg] {
			continue
		}
		seenPage[pg] = true
		slug := strings.ToLower(pg)
		all := true
		for _, w := range words {
			if !strings.Contains(slug, w) {
				all = false
				break
			}
		}
		if all {
			exact = append(exact, pg)
		} else {
			rest = append(rest, pg)
		}
	}
	pages := append(exact, rest...)
	if len(pages) == 0 {
		return nil, nil
	}
	if len(pages) > scMaxPages {
		pages = pages[:scMaxPages]
	}

	results := make([][]SubtitleSource, len(pages))
	var wg sync.WaitGroup
	for i, pg := range pages {
		wg.Add(1)
		go func(i int, pg string) {
			defer wg.Done()
			detail, err := p.getPage("https://www.subtitlecat.com/" + pg)
			if err != nil {
				return
			}
			// The uploaded original lives in the release page's own folder;
			// every other language was machine-translated later.
			folder := pg[:strings.LastIndex(pg, "/")+1]
			for _, m := range scSrtRegex.FindAllStringSubmatch(detail, -1) {
				path := strings.TrimPrefix(m[1], "/")
				info := "机器翻译"
				if strings.HasPrefix(path, folder) {
					info = "原始上传"
				}
				results[i] = append(results[i], SubtitleSource{
					Provider:    SubtitleCat,
					DownloadURL: "https://www.subtitlecat.com/" + path,
					Filename:    m[2],
					Language:    strings.ToLower(m[3]),
					Info:        info,
				})
			}
		}(i, pg)
	}
	wg.Wait()

	var sources []SubtitleSource
	seen := map[string]bool{}
	for _, list := range results {
		for _, s := range list {
			if !seen[s.DownloadURL] {
				seen[s.DownloadURL] = true
				sources = append(sources, s)
			}
		}
	}
	return sources, nil
}

func (p *Provider) getPage(u string) (string, error) {
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)")
	resp, err := p.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("subtitlecat returned status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return string(b), err
}

// Fetch materializes a search result as a local subtitle file. dstBase is the
// target path without extension; the returned path carries the real extension
// (.srt / .ass / …). Provider-specific URLs (assrt://, opensubtitles://) are
// resolved to temporary download links first, and archives are unpacked to the
// most suitable subtitle inside.
func (p *Provider) Fetch(rawURL, dstBase string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(rawURL, subhdBase+"/") {
		return "", fmt.Errorf("SubHD 不支持自动下载，请在浏览器打开 %s 下载后再使用", rawURL)
	}
	switch u.Scheme {
	case ASSRT:
		return p.fetchASSRT(u, dstBase)
	case OpenSubtitles:
		return p.fetchOpenSubtitles(u, dstBase)
	case "http", "https":
		return p.download(rawURL, dstBase)
	}
	return "", fmt.Errorf("unsupported subtitle URL: %s", rawURL)
}

// download saves url to dstBase+ext and unpacks archives.
func (p *Provider) download(rawURL, dstBase string) (string, error) {
	return p.downloadLang(rawURL, dstBase, "")
}

// downloadLang is download that picks the file for lang out of archives.
func (p *Provider) downloadLang(rawURL, dstBase, lang string) (string, error) {
	req, err := http.NewRequest("GET", escapeURL(rawURL), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := p.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download failed with status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxDownload {
		return "", fmt.Errorf("download exceeds %d MB", maxDownload>>20)
	}

	name := ""
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil {
		name = params["filename"]
	}
	if name == "" {
		name = path.Base(resp.Request.URL.Path)
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch {
	case isZip(data):
		return extractZip(data, dstBase, lang)
	case isRar(data):
		return extractWithTool(data, ".rar", dstBase, lang)
	case is7z(data):
		return extractWithTool(data, ".7z", dstBase, lang)
	case !isSubtitleExt(ext):
		ext = ".srt"
	}
	out := dstBase + ext
	if err := os.WriteFile(out, data, 0644); err != nil {
		return "", err
	}
	return out, nil
}

// escapeURL re-encodes URLs that arrive with raw spaces or non-ASCII paths
// (ASSRT returns them like that).
func escapeURL(raw string) string {
	u, err := url.Parse(strings.ReplaceAll(raw, " ", "%20"))
	if err != nil {
		return raw
	}
	u.RawPath = ""
	return u.String()
}
