package lang

import "testing"

func TestInfer(t *testing.T) {
	cases := []struct {
		title, path string
		countries   []string
		code, by    string
	}{
		// original title wins over file tag and countries (multilingual film)
		{"急に具合が悪くなる", "/m/Soudain.2026.FRENCH.1080p.WEB.H264-SUPPLY.strm", []string{"Japan", "France"}, "ja", "title"},
		{"기생충", "/m/Parasite.2019.1080p.strm", []string{"South Korea"}, "ko", "title"},
		// Latin original title: fall back to the release tag
		{"Soudain", "/m/Soudain.2026.FRENCH.1080p.WEB.strm", []string{"Japan"}, "fr", "filename"},
		// title words before the year are not tags
		{"The French Connection", "/m/The.French.Connection.1971.1080p.BluRay.strm", []string{"United States"}, "en", "title"},
		// Han-only titles are ambiguous: country decides
		{"羅生門", "/m/Rashomon.1950.1080p.strm", []string{"Japan"}, "ja", "country"},
		// Han-only title produced outside Japan: Chinese
		{"青春（苦）", "/m/Youth.Hard.Times.2024.1080p.WEB-DL.strm", []string{"France", "Luxembourg"}, "zh", "title"},
		{"", "", nil, "", ""},
	}
	for _, c := range cases {
		code, by := Infer(c.title, c.path, c.countries)
		if code != c.code || by != c.by {
			t.Errorf("Infer(%q, %q, %v) = %s/%s, want %s/%s", c.title, c.path, c.countries, code, by, c.code, c.by)
		}
	}
}

func TestIsBilingualName(t *testing.T) {
	cases := []struct {
		name, target string
		want         bool
	}{
		{"Movie.2020.zh-ja.ass", "ja", true},
		{"Movie.2020.ja-zh.ass", "ja", true},
		{"Soudain.2026.zh-fr.ass", "ja", true}, // multilingual film filed under ja
		{"Movie.2020.zh-cn.srt", "ja", false},  // regional Chinese, not bilingual
		{"Movie.2020.zh-tw.ass", "", false},
		{"Movie.2020.en.srt", "ja", false},
		{"中日双语", "ja", true},
	}
	for _, c := range cases {
		if got := IsBilingualName(c.name, "zh", c.target); got != c.want {
			t.Errorf("IsBilingualName(%q, zh, %q) = %v, want %v", c.name, c.target, got, c.want)
		}
	}
}

func TestInferLatinTitle(t *testing.T) {
	cases := []struct {
		title, country, want string
	}{
		{"The Substance", "France", "en"},
		{"Le Silence de la mer", "France", "fr"},
		{"Amélie", "France", "fr"}, // no telling words: country decides
		{"Der Himmel über Berlin", "France", "de"},
	}
	for _, c := range cases {
		if got, _ := Infer(c.title, "", []string{c.country}); got != c.want {
			t.Errorf("%s: got %s want %s", c.title, got, c.want)
		}
	}
}

func TestInferAmbiguousTitle(t *testing.T) {
	// "le" is both French and Italian: the country decides.
	if got, by := Infer("Le notti bianche", "", []string{"Italy"}); got != "it" {
		t.Errorf("Le notti bianche: %s by %s", got, by)
	}
	if got, _ := Infer("Le Samouraï", "", []string{"Italy"}); got != "it" && got != "fr" {
		t.Errorf("Le Samouraï: %s", got)
	}
}

func TestReconcile(t *testing.T) {
	cases := []struct {
		known     []string
		guess     string
		title     string
		countries []string
		want      string
	}{
		{[]string{"en"}, "fr", "Lost Highway", []string{"France", "United States of America"}, "en"},
		{[]string{"sv", "en", "fr"}, "", "Turist", []string{"Sweden", "France"}, "sv"},
		{[]string{"en", "mk", "sq"}, "ru", "Пред дождот", nil, "mk"},
		{[]string{"en", "mk", "sq"}, "ru", "Пред дождот", []string{"United Kingdom", "Macedonia"}, "mk"},
		{[]string{"en", "it"}, "it", "Il bidone", []string{"Italy"}, "it"},
		{[]string{"en", "fr"}, "", "Before Sunrise", []string{"Austria"}, "en"},
		{nil, "fr", "Le Fils", []string{"Belgium"}, "fr"},
	}
	for _, c := range cases {
		if got, _ := Reconcile(c.known, c.guess, c.title, c.countries); got != c.want {
			t.Errorf("%s: got %s want %s", c.title, got, c.want)
		}
	}
}
