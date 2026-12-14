// Package lang normalizes language codes coming from different media servers
// (Emby uses ISO 639-2 like "jpn", Plex uses "ja" or "jpn", ffprobe uses "jpn").
package lang

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
)

type Info struct {
	Code      string   // canonical ISO 639-1 code, e.g. "ja"
	Name      string   // display name
	Aliases   []string // codes / names seen in the wild
	Countries []string // production countries strongly associated with the language
}

var table = []Info{
	{"ja", "日语", []string{"ja", "jpn", "japanese", "日本語"}, []string{"japan", "日本"}},
	{"en", "英语", []string{"en", "eng", "english"}, []string{"united states", "united kingdom", "australia", "canada", "new zealand", "ireland", "美国", "英国"}},
	{"zh", "中文", []string{"zh", "chi", "zho", "chs", "cht", "chinese", "cmn", "yue", "zh-cn", "zh-tw", "zh-hans", "zh-hant", "cn", "tw"}, []string{"china", "taiwan", "hong kong", "中国", "台湾", "香港"}},
	{"ko", "韩语", []string{"ko", "kor", "korean"}, []string{"south korea", "korea", "韩国"}},
	{"fr", "法语", []string{"fr", "fre", "fra", "french"}, []string{"france", "法国"}},
	{"de", "德语", []string{"de", "ger", "deu", "german"}, []string{"germany", "austria", "德国"}},
	{"es", "西班牙语", []string{"es", "spa", "spanish", "419", "es-419"}, []string{"spain", "mexico", "argentina", "西班牙"}},
	{"it", "意大利语", []string{"it", "ita", "italian"}, []string{"italy", "意大利"}},
	{"ru", "俄语", []string{"ru", "rus", "russian"}, []string{"russia", "soviet union", "俄罗斯", "苏联"}},
	{"pt", "葡萄牙语", []string{"pt", "por", "portuguese", "br", "pt-br"}, []string{"portugal", "brazil", "葡萄牙", "巴西"}},
	{"th", "泰语", []string{"th", "tha", "thai"}, []string{"thailand", "泰国"}},
}

// Lookup returns the language info for any known alias. Unknown codes yield an
// Info whose only alias is the code itself.
func Lookup(code string) Info {
	c := strings.ToLower(strings.TrimSpace(code))
	if c == "" {
		return Info{}
	}
	for _, l := range table {
		for _, a := range l.Aliases {
			if a == c {
				return l
			}
		}
	}
	return Info{Code: c, Name: c, Aliases: []string{c}}
}

// Normalize maps an arbitrary code to its canonical 2-letter form.
func Normalize(code string) string { return Lookup(code).Code }

// Matches reports whether two language codes refer to the same language.
func Matches(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return Normalize(a) == Normalize(b)
}

// IsBilingualName reports whether a subtitle title or path looks like a bilingual
// file produced for this language pair (e.g. "movie.zh-ja.ass", "中日双语").
func IsBilingualName(s, native, target string) bool {
	s = strings.ToLower(s)
	if s == "" {
		return false
	}
	if strings.Contains(s, "双语") || strings.Contains(s, "bilingual") {
		return true
	}
	n, t := Normalize(native), Normalize(target)
	if n == "" {
		n = "zh"
	}
	if t != "" && (strings.Contains(s, n+"-"+t) || strings.Contains(s, t+"-"+n)) {
		return true
	}
	// Any other "<native>-<lang>" pair also counts: a multilingual film may be
	// listed under one language while its bilingual file pairs another
	// (e.g. zh-fr for a Japanese/French film). Regional variants such as
	// zh-cn / zh-tw are plain Chinese, not bilingual.
	for _, m := range pairRe.FindAllStringSubmatch(s, -1) {
		a, b := Normalize(m[1]), Normalize(m[2])
		if a != b && (a == n || b == n) && known(a) && known(b) {
			return true
		}
	}
	return false
}

var pairRe = regexp.MustCompile(`(?:^|[^a-z])([a-z]{2,3})-([a-z]{2,3})(?:[^a-z]|$)`)

func known(code string) bool {
	for _, l := range table {
		if l.Code == code {
			return true
		}
	}
	return false
}

// Infer guesses the original language of a title that carries no audio
// stream information (typically .strm items the server never probed).
// Signals are tried from most to least specific and the first hit wins:
//
//  1. the original title's script (kana → ja, hangul → ko, thai → th,
//     cyrillic → ru). Metadata providers write the original title in the
//     original language, so this follows "original language first" even for
//     multilingual films. Han-only titles are ambiguous (zh/ja) and skipped.
//  2. a scene-style language tag in the file name after the year
//     (e.g. "Movie.2026.FRENCH.1080p"), so title words are never mistaken
//     for tags.
//  3. a Han-only original title outside Japan → Chinese.
//  4. frequent words of a Latin-script original title ("The …", "Le … de la …").
//  5. the primary production country.
//
// It returns the canonical code and which signal produced it
// ("title" | "filename" | "country"), or empty strings when nothing applies.
func Infer(originalTitle, path string, countries []string) (code, by string) {
	if c := scriptLang(originalTitle); c != "" {
		return c, "title"
	}
	if c := filenameLang(path); c != "" {
		return c, "filename"
	}
	// A Han-only original title outside Japan is a Chinese-language film
	// (e.g. a Chinese documentary financed by a French producer).
	if hanOnly(originalTitle) && (len(countries) == 0 || !strings.Contains(strings.ToLower(countries[0]), "japan")) {
		return "zh", "title"
	}
	// Latin-script titles with telling words ("The Substance", "Le Silence
	// de la mer") name the language better than a co-producing country.
	if c := DetectLine(originalTitle); stopwords[c] != nil {
		return c, "title"
	}
	if len(countries) > 0 {
		l := strings.ToLower(countries[0])
		for _, info := range table {
			for _, c := range info.Countries {
				if strings.Contains(l, c) {
					return info.Code, "country"
				}
			}
		}
	}
	return "", ""
}

func scriptLang(s string) string {
	var kana, hangul, thai, cyrillic bool
	for _, r := range s {
		switch {
		case r >= 0x3040 && r <= 0x30FF:
			kana = true
		case (r >= 0xAC00 && r <= 0xD7AF) || (r >= 0x1100 && r <= 0x11FF):
			hangul = true
		case r >= 0x0E00 && r <= 0x0E7F:
			thai = true
		case r >= 0x0400 && r <= 0x04FF:
			cyrillic = true
		}
	}
	switch {
	case kana:
		return "ja"
	case hangul:
		return "ko"
	case thai:
		return "th"
	case cyrillic:
		return "ru"
	}
	return ""
}

// filenameTags maps release-name language tags to language codes.
var filenameTags = map[string]string{
	"french": "fr", "truefrench": "fr", "vff": "fr", "vfq": "fr", "vf2": "fr",
	"german": "de", "italian": "it", "spanish": "es", "castellano": "es", "latino": "es",
	"japanese": "ja", "korean": "ko", "russian": "ru", "portuguese": "pt",
	"thai": "th", "chinese": "zh", "mandarin": "zh", "cantonese": "zh",
}

func filenameLang(path string) string {
	base := path
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	tokens := strings.FieldsFunc(strings.ToLower(base), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
	afterYear := false
	for _, t := range tokens {
		if len(t) == 4 && (strings.HasPrefix(t, "19") || strings.HasPrefix(t, "20")) && isDigits(t) {
			afterYear = true
			continue
		}
		if afterYear {
			if c, ok := filenameTags[t]; ok {
				return c
			}
		}
	}
	return ""
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func hanOnly(s string) bool {
	han := false
	for _, r := range s {
		switch {
		case r >= 0x4E00 && r <= 0x9FFF, r >= 0x3400 && r <= 0x4DBF:
			han = true
		case r >= 0x3040 && r <= 0x30FF, r >= 0xAC00 && r <= 0xD7AF,
			r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			return false
		}
	}
	return han
}

// Reconcile combines a guess from Infer with the original languages a
// database (Wikidata) lists for the film. A guess among them is kept
// (agree=true). Of several listed languages the one spoken in a production
// country or matching the original title wins: multilingual films list
// every language heard, in no particular order.
func Reconcile(known []string, guess, originalTitle string, countries []string) (code string, agree bool) {
	if len(known) == 0 {
		return guess, false
	}
	for _, k := range known {
		if Matches(k, guess) {
			return guess, true
		}
	}
	if len(known) == 1 {
		return known[0], false
	}
	has := func(c string) bool {
		for _, k := range known {
			if Matches(k, c) {
				return true
			}
		}
		return false
	}
	// A title in a non-Latin script is unlikely to belong to a film that is
	// mainly in English, even when English is heard in it or a British or
	// American company co-produced it.
	nonLatin := !latinOnly(originalTitle)
	for _, country := range countries {
		l := strings.ToLower(country)
		for _, info := range table {
			for _, c := range info.Countries {
				if strings.Contains(l, c) && has(info.Code) && !(nonLatin && info.Code == "en") {
					return info.Code, false
				}
			}
		}
		for _, cl := range countryLangs {
			if strings.Contains(l, cl[0]) && has(cl[1]) {
				return cl[1], false
			}
		}
	}
	if c := scriptLang(originalTitle); c != "" && has(c) {
		return c, false
	}
	if c := DetectLine(originalTitle); c != "" && has(c) {
		return c, false
	}
	list := append([]string(nil), known...)
	sort.Strings(list)
	if nonLatin {
		for _, k := range list {
			if k != "en" {
				return k, false
			}
		}
	}
	return list[0], false
}

func latinOnly(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) && !unicode.In(r, unicode.Latin) {
			return false
		}
	}
	return true
}

// countryLangs maps more production countries to their main languages; it
// only picks among the languages a database already lists for a film.
var countryLangs = [][2]string{
	{"sweden", "sv"}, {"denmark", "da"}, {"norway", "no"}, {"norway", "nb"}, {"finland", "fi"},
	{"iceland", "is"}, {"netherlands", "nl"}, {"belgium", "fr"}, {"belgium", "nl"},
	{"switzerland", "de"}, {"switzerland", "fr"}, {"poland", "pl"}, {"czech", "cs"},
	{"slovakia", "sk"}, {"hungary", "hu"}, {"romania", "ro"}, {"bulgaria", "bg"},
	{"serbia", "sr"}, {"yugoslavia", "sr"}, {"croatia", "hr"}, {"slovenia", "sl"},
	{"macedonia", "mk"}, {"albania", "sq"}, {"greece", "el"}, {"turkey", "tr"},
	{"ukraine", "uk"}, {"georgia", "ka"}, {"armenia", "hy"}, {"iran", "fa"},
	{"israel", "he"}, {"egypt", "ar"}, {"lebanon", "ar"}, {"india", "hi"},
	{"pakistan", "ur"}, {"bangladesh", "bn"}, {"indonesia", "id"}, {"vietnam", "vi"},
	{"philippines", "tl"}, {"senegal", "fr"}, {"mali", "fr"}, {"chile", "es"},
	{"colombia", "es"}, {"cuba", "es"}, {"peru", "es"}, {"quebec", "fr"},
}
