package downloader

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ASSRT (assrt.net, 射手网(伪)) has the largest collection of fansub Chinese
// subtitles. The API needs a free per-user token and allows 20 requests/min.
// Download links expire, so results carry assrt://<id> and are resolved via
// sub/detail at download time.

var assrtBase = "https://api.assrt.net/v1"

type assrtSub struct {
	ID          int    `json:"id"`
	NativeName  string `json:"native_name"`
	VideoName   string `json:"videoname"`
	Subtype     string `json:"subtype"`
	ReleaseSite string `json:"release_site"`
	UploadTime  string `json:"upload_time"`
	Lang        struct {
		Desc     string          `json:"desc"`
		LangList map[string]bool `json:"langlist"`
	} `json:"lang"`
	// detail only
	Filename string               `json:"filename"`
	URL      string               `json:"url"`
	FileList looseList[assrtFile] `json:"filelist"`
}

type assrtFile struct {
	URL  string `json:"url"`
	Name string `json:"f"`
	Size string `json:"s"`
}

// looseList decodes a JSON array but tolerates the empty object ASSRT sends
// in place of an empty list ("subs": {}, "filelist": {}).
type looseList[T any] []T

func (l *looseList[T]) UnmarshalJSON(b []byte) error {
	if raw := bytes.TrimSpace(b); len(raw) == 0 || raw[0] != '[' {
		*l = nil
		return nil
	}
	var v []T
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*l = v
	return nil
}

type assrtResp struct {
	Status int    `json:"status"`
	ErrMsg string `json:"errmsg"`
	Sub    struct {
		Subs looseList[assrtSub] `json:"subs"`
	} `json:"sub"`
}

// ASSRT allows only a few API calls per minute per token; calls are spaced
// out and a "request limits" answer is retried after a pause.
var (
	assrtMu   sync.Mutex
	assrtLast time.Time
)

const (
	assrtGap        = 3 * time.Second
	assrtLimitCode  = 30900
	assrtLimitPause = 30 * time.Second
)

func (p *Provider) assrtCall(endpoint string, args url.Values) ([]assrtSub, error) {
	if p.cfg.ASSRTToken == "" {
		return nil, fmt.Errorf("未配置 ASSRT token")
	}
	for attempt := 0; ; attempt++ {
		subs, status, err := p.assrtOnce(endpoint, args)
		if status == assrtLimitCode && attempt < 3 {
			time.Sleep(assrtLimitPause)
			continue
		}
		return subs, err
	}
}

func (p *Provider) assrtOnce(endpoint string, args url.Values) ([]assrtSub, int, error) {
	assrtMu.Lock()
	if wait := assrtGap - time.Since(assrtLast); wait > 0 {
		time.Sleep(wait)
	}
	assrtLast = time.Now()
	assrtMu.Unlock()

	req, err := http.NewRequest("GET", assrtBase+endpoint+"?"+args.Encode(), nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+p.cfg.ASSRTToken)
	req.Header.Set("User-Agent", "BabelSub")
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	var r assrtResp
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, 0, fmt.Errorf("ASSRT: HTTP %d: %w", resp.StatusCode, err)
	}
	if r.Status != 0 {
		return nil, r.Status, fmt.Errorf("ASSRT: %s (%d)", r.ErrMsg, r.Status)
	}
	return r.Sub.Subs, 0, nil
}

// SearchASSRT returns one result per ASSRT subtitle package.
func (p *Provider) SearchASSRT(title string) ([]SubtitleSource, error) {
	q := strings.TrimSpace(title)
	if len([]rune(q)) < 3 {
		return nil, fmt.Errorf("ASSRT: 搜索词至少 3 个字符")
	}
	subs, err := p.assrtCall("/sub/search", url.Values{"q": {q}, "cnt": {"15"}})
	if err != nil {
		return nil, err
	}
	var out []SubtitleSource
	for _, s := range subs {
		// id 0 entries are collection placeholders that cannot be downloaded;
		// ASSRT's search is fuzzy, so also drop hits not naming the title.
		if s.ID == 0 || !assrtRelevant(q, s.NativeName+" "+s.VideoName) {
			continue
		}
		name := s.VideoName
		if name == "" {
			name = s.NativeName
		}
		info := []string{}
		for _, x := range []string{s.Lang.Desc, s.Subtype, s.ReleaseSite} {
			if x = strings.TrimSpace(x); x != "" {
				info = append(info, x)
			}
		}
		if s.NativeName != "" && s.NativeName != name {
			info = append(info, s.NativeName)
		}
		out = append(out, SubtitleSource{
			Provider:    ASSRT,
			Language:    assrtLanguage(s.Lang.LangList),
			Langs:       assrtLangs(s.Lang.LangList),
			DownloadURL: fmt.Sprintf("assrt://%d", s.ID),
			Filename:    name,
			Info:        strings.Join(info, " · "),
		})
	}
	return out, nil
}

// assrtLanguage maps ASSRT's langlist flags (langchs, langcht, langdou=双语,
// langeng, langjap, langkor…) to one code. Anything with Chinese counts as zh,
// since that is what this site is used for.
var assrtCodes = map[string]string{"eng": "en", "jap": "ja", "jpn": "ja", "kor": "ko", "fre": "fr", "fra": "fr", "ger": "de", "deu": "de", "rus": "ru", "spa": "es", "ita": "it", "por": "pt", "tha": "th"}

func assrtLanguage(list map[string]bool) string {
	for _, k := range []string{"langchs", "langcht", "langdou"} {
		if list[k] {
			return "zh"
		}
	}
	keys := make([]string, 0, len(list))
	for k, ok := range list {
		if ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		c := strings.TrimPrefix(k, "lang")
		if v, found := assrtCodes[c]; found {
			return v
		}
		return c
	}
	return "zh"
}

// assrtLangs lists every language flagged on an ASSRT entry.
func assrtLangs(list map[string]bool) []string {
	var out []string
	seen := map[string]bool{}
	for k, ok := range list {
		if !ok {
			continue
		}
		c := strings.TrimPrefix(k, "lang")
		switch c {
		case "chs", "cht":
			c = "zh"
		case "dou":
			continue
		default:
			if v, found := assrtCodes[c]; found {
				c = v
			}
		}
		if c != "" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}

// fetchASSRT resolves assrt://<id>[?file=<name in archive>] and downloads the
// best subtitle. The per-file "onthefly" links let us skip rar/7z archives.
func (p *Provider) fetchASSRT(u *url.URL, dstBase string) (string, error) {
	id, err := strconv.Atoi(u.Host)
	if err != nil {
		return "", fmt.Errorf("invalid ASSRT id: %s", u.Host)
	}
	subs, err := p.assrtCall("/sub/detail", url.Values{"id": {strconv.Itoa(id)}})
	if err != nil {
		return "", err
	}
	if len(subs) == 0 {
		return "", fmt.Errorf("ASSRT: 字幕 %d 不存在", id)
	}
	s := subs[0]
	lang := u.Query().Get("lang")
	if want := u.Query().Get("file"); want != "" {
		for _, f := range s.FileList {
			if f.Name == want {
				return p.download(f.URL, dstBase)
			}
		}
		return "", fmt.Errorf("ASSRT: 字幕包内没有 %s", want)
	}
	names := make([]string, len(s.FileList))
	for i, f := range s.FileList {
		names[i] = f.Name
	}
	if i := bestSubtitleFor(names, lang); i >= 0 {
		out, err := p.download(s.FileList[i].URL, dstBase)
		if err == nil || s.URL == "" {
			return out, err
		}
		// Single files are cut out of the archive on the fly, which costs
		// points the account may not have (HTTP 402); the whole archive is free.
	} else if len(names) > 0 && lang != "" && lang != "zh" {
		return "", fmt.Errorf("ASSRT: 字幕包内没有该语言的文件")
	}
	if s.URL == "" {
		return "", fmt.Errorf("ASSRT: 字幕 %d 没有可下载的 srt / ass 文件", id)
	}
	return p.downloadLang(s.URL, dstBase, lang)
}

var (
	assrtYear  = regexp.MustCompile(`\b(?:19|20)\d{2}\b`)
	assrtPunct = regexp.MustCompile(`[^\p{L}\p{N}]+`)
)

// assrtRelevant reports whether a result's names contain the searched title
// (ignoring the year, case, spaces and punctuation).
func assrtRelevant(query, names string) bool {
	norm := func(s string) string { return assrtPunct.ReplaceAllString(strings.ToLower(s), "") }
	q := norm(assrtYear.ReplaceAllString(query, ""))
	return q == "" || strings.Contains(norm(names), q)
}
