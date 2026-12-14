package downloader

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// SubHD (subhd.tv) hosts many Chinese subtitles but gates downloads behind a
// WeChat verification code, so it is search-only: results link to the
// subtitle page and the user downloads by hand.

const subhdBase = "https://subhd.tv"

var (
	subhdItem    = regexp.MustCompile(`(?s)class="link-dark align-middle" href='/a/([A-Za-z0-9]+)'[^>]*>(.*?)</a>(.*?)(?:class="link-dark align-middle"|$)`)
	subhdRelease = regexp.MustCompile(`(?s)class='link-dark'[^>]*>(.*?)</a>`)
	subhdLang    = regexp.MustCompile(`<span class="p-1 fw-bold">([^<]+)</span>`)
	subhdFormat  = regexp.MustCompile(`<span class="p-1 text-secondary">([^<]+)</span>`)
	subhdTags    = regexp.MustCompile(`<[^>]+>`)
)

// SearchSubHD returns one result per SubHD subtitle page.
func (p *Provider) SearchSubHD(title string) ([]SubtitleSource, error) {
	q := strings.TrimSpace(title)
	if q == "" {
		return nil, nil
	}
	req, err := http.NewRequest("GET", subhdBase+"/search/"+url.PathEscape(q), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130 Safari/537.36")
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("SubHD: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	return parseSubHD(string(body)), nil
}

func parseSubHD(page string) []SubtitleSource {
	var out []SubtitleSource
	rest := page
	for {
		m := subhdItem.FindStringSubmatchIndex(rest)
		if m == nil {
			break
		}
		id := rest[m[2]:m[3]]
		title := cleanHTML(rest[m[4]:m[5]])
		block := rest[m[6]:m[7]]
		rest = rest[m[7]:]

		name := title
		if r := subhdRelease.FindStringSubmatch(block); r != nil {
			if rel := cleanHTML(r[1]); rel != "" {
				name = rel
			}
		}
		var langs []string
		for _, l := range subhdLang.FindAllStringSubmatch(block, -1) {
			langs = append(langs, cleanHTML(l[1]))
		}
		info := []string{title}
		if len(langs) > 0 {
			info = append(info, strings.Join(langs, " "))
		}
		if f := subhdFormat.FindStringSubmatch(block); f != nil {
			info = append(info, cleanHTML(f[1]))
		}
		info = append(info, "需在网页手动下载")
		out = append(out, SubtitleSource{
			Provider:    SubHD,
			Language:    subhdLanguage(langs),
			DownloadURL: subhdBase + "/a/" + id,
			Filename:    name,
			Info:        strings.Join(info, " · "),
			Manual:      true,
		})
	}
	return out
}

func subhdLanguage(langs []string) string {
	joined := strings.Join(langs, "")
	if strings.Contains(joined, "简体") || strings.Contains(joined, "繁体") || strings.Contains(joined, "双语") {
		return "zh"
	}
	for _, l := range langs {
		if c, ok := subhdLangNames[l]; ok {
			return c
		}
	}
	return "zh"
}

var subhdLangNames = map[string]string{
	"英语": "en", "日语": "ja", "韩语": "ko", "法语": "fr", "德语": "de",
	"西班牙语": "es", "意大利语": "it", "俄语": "ru", "葡萄牙语": "pt", "泰语": "th",
}

func cleanHTML(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(subhdTags.ReplaceAllString(s, " "))), " ")
}
