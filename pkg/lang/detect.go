package lang

import (
	"strings"
	"unicode"
)

// stopwords holds frequent short words of Latin-script languages. Subtitle
// lines are short, so a line is attributed by the words it contains; the file
// profile then shows the dominant language.
var stopwords = map[string][]string{
	"en": {"the", "you", "and", "is", "to", "it", "what", "that", "this", "i'm", "don't", "are", "was", "of", "have", "we", "he", "she", "with", "for", "not", "your", "just", "know"},
	"fr": {"le", "la", "les", "et", "est", "je", "vous", "pas", "que", "une", "tu", "c'est", "ce", "qui", "il", "elle", "des", "du", "au", "aux", "mais", "nous", "j'ai", "suis", "ça", "oui", "très"},
	"de": {"der", "die", "das", "und", "ist", "ich", "nicht", "sie", "du", "es", "ein", "wir", "was", "mit", "auf", "mir", "ja", "habe", "ihr", "auch", "zu", "den", "noch", "bin"},
	"es": {"el", "la", "que", "no", "es", "y", "en", "lo", "por", "qué", "un", "una", "te", "se", "me", "los", "las", "del", "pero", "está", "sí", "muy", "eso", "para", "yo"},
	"it": {"il", "che", "non", "di", "è", "la", "le", "un", "per", "sono", "mi", "ti", "ma", "cosa", "questo", "io", "lo", "una", "sei", "del", "della", "delle", "dei", "degli", "nel", "nella", "anche", "bene", "perché", "ho", "gli"},
	"pt": {"o", "que", "não", "de", "é", "um", "uma", "eu", "você", "se", "do", "da", "isso", "está", "com", "para", "os", "mas", "por", "muito", "ele", "ela", "sim", "aqui"},
	"nl": {"de", "het", "een", "en", "is", "niet", "ik", "je", "dat", "wat", "van", "het", "zijn", "we", "hij", "maar", "met", "voor", "er", "heb", "ook", "nog", "wel", "naar"},
	"sv": {"och", "det", "är", "inte", "jag", "du", "att", "en", "som", "har", "vi", "på", "med", "för", "den", "vad", "han", "hon", "kan", "så", "ska", "mig", "här", "nej"},
	"da": {"og", "det", "er", "ikke", "jeg", "du", "at", "en", "har", "på", "vi", "med", "for", "den", "hvad", "han", "hun", "kan", "så", "skal", "mig", "her", "nej", "til"},
	"pl": {"nie", "to", "się", "jest", "że", "na", "co", "jak", "ja", "tak", "mnie", "ale", "czy", "ty", "mi", "już", "jestem", "tu", "go", "tylko", "wiem", "dobrze", "być", "pan"},
	"tr": {"bir", "ve", "bu", "ne", "değil", "için", "çok", "mi", "ben", "sen", "da", "de", "var", "o", "ama", "ki", "şey", "evet", "hayır", "seni", "beni", "nasıl", "neden", "daha"},
}

var stopIndex = func() map[string][]string {
	idx := map[string][]string{}
	for l, ws := range stopwords {
		for _, w := range ws {
			idx[w] = append(idx[w], l)
		}
	}
	return idx
}()

// DetectLine guesses the language of one subtitle line: by script for
// non-Latin writing systems, by frequent words for Latin ones. It returns ""
// when the line gives no clue (names, numbers, sound cues).
func DetectLine(s string) string {
	var han, kana, hangul, thai, cyr, arabic, hebrew, greek, deva, latin int
	for _, r := range s {
		switch {
		case r >= 0x3040 && r <= 0x30FF:
			kana++
		case r >= 0x4E00 && r <= 0x9FFF, r >= 0x3400 && r <= 0x4DBF:
			han++
		case r >= 0xAC00 && r <= 0xD7AF, r >= 0x1100 && r <= 0x11FF:
			hangul++
		case r >= 0x0E00 && r <= 0x0E7F:
			thai++
		case r >= 0x0400 && r <= 0x04FF:
			cyr++
		case r >= 0x0600 && r <= 0x06FF:
			arabic++
		case r >= 0x0590 && r <= 0x05FF:
			hebrew++
		case r >= 0x0370 && r <= 0x03FF:
			greek++
		case r >= 0x0900 && r <= 0x097F:
			deva++
		case unicode.IsLetter(r) && r < 0x0250:
			latin++
		}
	}
	switch {
	case kana > 0:
		return "ja"
	case hangul > 0:
		return "ko"
	case han > 0 && han*2 >= latin:
		return "zh"
	case thai > 0:
		return "th"
	case cyr > 0:
		return "ru"
	case arabic > 0:
		return "ar"
	case hebrew > 0:
		return "he"
	case greek > 0:
		return "el"
	case deva > 0:
		return "hi"
	case latin == 0:
		return ""
	}
	score := map[string]int{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && r != '\'' && r != '’'
	}) {
		w = strings.ReplaceAll(w, "’", "'")
		for _, l := range stopIndex[w] {
			score[l]++
		}
	}
	best, bestN, tie := "", 0, false
	for l, n := range score {
		switch {
		case n > bestN:
			best, bestN, tie = l, n, false
		case n == bestN:
			tie = true
		}
	}
	if bestN == 0 || tie {
		return ""
	}
	return best
}

// Profile returns the share of lines attributed to each language, counted
// over the lines whose language could be guessed.
func Profile(lines []string) map[string]float64 {
	counts := map[string]int{}
	total := 0
	for _, l := range lines {
		if c := DetectLine(l); c != "" {
			counts[c]++
			total++
		}
	}
	out := map[string]float64{}
	for c, n := range counts {
		out[c] = float64(n) / float64(total)
	}
	return out
}

// Share is the profile's share for code, treating related codes as equal
// (no/da are hard to tell apart and share most stopwords).
func Share(profile map[string]float64, code string) float64 {
	code = Normalize(code)
	v := profile[code]
	if code == "no" || code == "nb" {
		v += profile["da"]
	}
	if code == "uk" || code == "be" || code == "bg" || code == "sr" {
		v += profile["ru"]
	}
	return v
}
