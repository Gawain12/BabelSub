package auto

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReleaseTokens(t *testing.T) {
	got := releaseTokens("No.Other.Choice.2025.1080p.iT.WEB-DL.AAC2.0.H.264-NTb.mkv")
	if !reflect.DeepEqual(got, []string{"web-dl", "-ntb"}) {
		t.Fatalf("got %v", got)
	}
	if n := releaseMatch(got, "no.other.choice.2025.1080p.web-dl.h264-ntb.srt"); n != 3 {
		t.Fatalf("match = %d", n)
	}
}

func TestGuessTitleLang(t *testing.T) {
	for in, want := range map[string]string{"简体中文 (SRT)": "zh", "Japanese (SUBRIP)": "ja", "Chinese Simplified": "zh", "Signs": ""} {
		if got := guessTitleLang(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestValidateRejectsBrokenFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, line func(i int) string, start func(i int) string) string {
		var b strings.Builder
		for i := 0; i < 60; i++ {
			fmt.Fprintf(&b, "%d\n%s --> 00:%02d:%02d,900\n%s\n\n", i+1, start(i), i/60, i%60, line(i))
		}
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(b.String()), 0644)
		return p
	}
	ok := func(i int) string { return fmt.Sprintf("00:%02d:%02d,%03d", i/60, i%60, 100+i) }
	c := &candidate{}
	if r := validate(write("tc.srt", func(i int) string { return fmt.Sprintf("40 00:01:24:20 the man is here %d", i) }, ok), "en", "zh", c, 0); !strings.Contains(r, "时间码") {
		t.Errorf("timecode junk not rejected: %q", r)
	}
	whole := func(i int) string { return fmt.Sprintf("00:%02d:%02d,000", i/60, i%60) }
	if r := validate(write("whole.srt", func(i int) string { return "the man is here and it is fine" }, whole), "en", "zh", c, 0); !strings.Contains(r, "取整") {
		t.Errorf("rounded starts not rejected: %q", r)
	}
	if r := validate(write("good.srt", func(i int) string { return "the man is here and it is fine" }, ok), "en", "zh", c, 0); r != "" {
		t.Errorf("good file rejected: %q", r)
	}
}
