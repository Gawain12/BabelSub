package ass

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBilingualInputsAreSplit(t *testing.T) {
	dir := t.TempDir()
	prim := filepath.Join(dir, "fr.srt")
	sec := filepath.Join(dir, "zh.srt")
	out := filepath.Join(dir, "out.ass")
	// The Chinese source is itself a zh/fr bilingual file.
	os.WriteFile(prim, []byte("1\n00:00:01,000 --> 00:00:03,000\nVous prenez le RER E.\n\n2\n00:00:04,000 --> 00:00:06,000\n日本語のセリフです\n"), 0o644)
	os.WriteFile(sec, []byte("1\n00:00:01,000 --> 00:00:03,000\n你得先坐E号线\nVous prenez le RER E.\n\n2\n00:00:04,000 --> 00:00:06,000\n只有中文\n"), 0o644)
	if err := GenerateBilingualASS(prim, sec, out, nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	got := string(b)
	if !strings.Contains(got, "Vous prenez le RER E.\\N{") || !strings.Contains(got, "}你得先坐E号线\n") {
		t.Fatalf("bilingual secondary not reduced to Chinese:\n%s", got)
	}
	// Japanese (kana) primary lines are kept; single-language entries untouched.
	if !strings.Contains(got, "日本語のセリフです") || !strings.Contains(got, "只有中文") {
		t.Fatalf("single-language lines changed:\n%s", got)
	}
}

func TestCleanTextStripsBidi(t *testing.T) {
	if got := cleanText("\u202a快跑！\u202c"); got != "快跑！" {
		t.Fatalf("got %q", got)
	}
}

func TestFontForScript(t *testing.T) {
	mk := func(s string) []SubtitleEntry { return []SubtitleEntry{{Text: s}} }
	for in, want := range map[string]string{
		"Vous prenez le RER E.": "Arial",
		"日本語のセリフです":             "Hiragino Sans",
		"근데 인수하자마자":             "Apple SD Gothic Neo",
		"Привет, как дела?":     "Arial",
	} {
		if got := fontForScript(mk(in)); got != want {
			t.Errorf("fontForScript(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHalfOverlapNotDuplicated(t *testing.T) {
	dir := t.TempDir()
	prim := writeSRT(t, dir, "p.srt", "1\n00:00:01,000 --> 00:00:03,000\nJe veux un enfant.\n\n2\n00:00:02,500 --> 00:00:05,500\nPourquoi ?\n\n")
	sec := writeSRT(t, dir, "s.srt", "1\n00:00:01,100 --> 00:00:03,300\n我想要个孩子\n\n2\n00:00:03,400 --> 00:00:05,500\n为什么？\n\n")
	out := dir + "/o.ass"
	if _, err := GenerateBilingualASSStats(prim, sec, out, nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	if n := strings.Count(string(b), "我想要个孩子"); n != 1 {
		t.Fatalf("first line shown %d times:\n%s", n, b)
	}
}

func writeSRT(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := dir + "/" + name
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}
