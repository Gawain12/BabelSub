package lang

import "testing"

func TestDetectLine(t *testing.T) {
	cases := map[string]string{
		"What are you doing here?":         "en",
		"Je ne sais pas ce que tu veux.":   "fr",
		"Ich habe das nicht gesagt.":       "de",
		"¿Qué estás haciendo aquí? No sé.": "es",
		"何をしているの？":                         "ja",
		"뭐 하는 거야?":                         "ko",
		"你在这里干什么？":                         "zh",
		"Что ты здесь делаешь?":            "ru",
		"[MUSIC PLAYING]":                  "",
		"John!":                            "",
	}
	for in, want := range cases {
		if got := DetectLine(in); got != want {
			t.Errorf("DetectLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestProfileBilingual(t *testing.T) {
	p := Profile([]string{"你好吗", "How are you?", "我很好", "I'm fine, and you?"})
	if p["zh"] != 0.5 || p["en"] != 0.5 {
		t.Fatalf("profile = %v", p)
	}
}
