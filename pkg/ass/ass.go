package ass

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Gawain12/BabelSub/pkg/config"
)

type SubtitleEntry struct {
	Index int
	Start time.Duration
	End   time.Duration
	Text  string
	Lines []string // the cleaned lines Text was joined from
}

func ParseSRT(filePath string) ([]SubtitleEntry, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	var entries []SubtitleEntry

	var curEntry *SubtitleEntry
	var lines []string

	first := true
	for scanner.Scan() {
		raw := scanner.Text()
		if first {
			raw = strings.TrimPrefix(raw, "\uFEFF")
			first = false
		}
		line := strings.TrimSpace(raw)
		if line == "" {
			if curEntry != nil && len(lines) > 0 {
				curEntry.Text = strings.Join(lines, " ")
				curEntry.Lines = lines
				entries = append(entries, *curEntry)
				curEntry = nil
				lines = nil
			}
			continue
		}

		if curEntry == nil {
			matches := timeRegex.FindStringSubmatch(line)
			if len(matches) == 9 {
				start := parseTime(matches[1], matches[2], matches[3], matches[4])
				end := parseTime(matches[5], matches[6], matches[7], matches[8])
				curEntry = &SubtitleEntry{Start: start, End: end}
				continue
			}
			if _, err := strconv.Atoi(line); err == nil {
				continue
			}
		} else {
			for _, part := range assNewline.Split(line, -1) {
				if clean := cleanText(part); clean != "" {
					lines = append(lines, clean)
				}
			}
		}
	}

	if curEntry != nil && len(lines) > 0 {
		curEntry.Text = strings.Join(lines, " ")
		curEntry.Lines = lines
		entries = append(entries, *curEntry)
	}

	return entries, nil
}

var (
	timeRegex     = regexp.MustCompile(`(\d{1,2}):(\d{2}):(\d{2})[,.](\d{1,3})\s*-->\s*(\d{1,2}):(\d{2}):(\d{2})[,.](\d{1,3})`)
	htmlTagRegex  = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
	assBlockRegex = regexp.MustCompile(`\{[^}]*\}`)
	assNewline    = regexp.MustCompile(`\\[Nn]`)
	// Invisible direction marks (common in Netflix subtitles) that some
	// renderers draw as boxes.
	bidiControls = strings.NewReplacer("\u200e", "", "\u200f", "", "\u202a", "", "\u202b", "",
		"\u202c", "", "\u202d", "", "\u202e", "", "\u2066", "", "\u2067", "", "\u2068", "", "\u2069", "", "\ufeff", "")
)

// cleanText strips HTML-ish tags and inline ASS override blocks so styles from
// the source files do not leak into the bilingual layout.
func cleanText(s string) string {
	s = htmlTagRegex.ReplaceAllString(s, "")
	s = assBlockRegex.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\\N", " ")
	s = strings.ReplaceAll(s, "\\n", " ")
	s = bidiControls.Replace(s)
	return strings.TrimSpace(s)
}

func parseTime(h, m, s, ms string) time.Duration {
	hours, _ := strconv.Atoi(h)
	mins, _ := strconv.Atoi(m)
	secs, _ := strconv.Atoi(s)
	for len(ms) < 3 {
		ms += "0"
	}
	milli, _ := strconv.Atoi(ms)
	return time.Duration(hours)*time.Hour +
		time.Duration(mins)*time.Minute +
		time.Duration(secs)*time.Second +
		time.Duration(milli)*time.Millisecond
}

func formatASSTime(d time.Duration) string {
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60
	cs := int(d.Milliseconds()%1000) / 10
	return fmt.Sprintf("%d:%02d:%02d.%02d", h, m, s, cs)
}

// Stats describes how well the two subtitles paired up.
type Stats struct {
	Paired        int // original lines that got a translation
	PrimaryOnly   int // original lines without a translation
	SecondaryOnly int // translation lines without an original
	// StartClose counts paired lines whose translation starts within half a
	// second of the original: translations of the same film follow the same
	// speech onsets, while unrelated dense subtitles only overlap by chance.
	StartClose int
}

// StartMatch is the share of paired lines that start together.
func (s Stats) StartMatch() float64 {
	if s.Paired == 0 {
		return 0
	}
	return float64(s.StartClose) / float64(s.Paired)
}

// PairRate is the share of lines that paired, ignoring the surplus of the
// longer file (SDH sound cues, signs). Matching releases score ~0.99; a
// subtitle from another cut of the film (extended / theatrical) scores lower.
func (s Stats) PairRate() float64 {
	unpaired := s.PrimaryOnly
	if s.SecondaryOnly < unpaired {
		unpaired = s.SecondaryOnly
	}
	if s.Paired+unpaired == 0 {
		return 0
	}
	return float64(s.Paired) / float64(s.Paired+unpaired)
}

func GenerateBilingualASS(primarySRT, secondarySRT, outPath string, style *config.StyleConfig) error {
	_, err := GenerateBilingualASSStats(primarySRT, secondarySRT, outPath, style)
	return err
}

// GenerateBilingualASSStats is GenerateBilingualASS that also reports pairing stats.
func GenerateBilingualASSStats(primarySRT, secondarySRT, outPath string, style *config.StyleConfig) (Stats, error) {
	var st Stats
	err := generate(primarySRT, secondarySRT, outPath, style, &st)
	return st, err
}

func generate(primarySRT, secondarySRT, outPath string, style *config.StyleConfig, stats *Stats) error {
	if style == nil {
		style = &config.DefaultConfig().Styling
	}

	prim, err := ParseSRT(primarySRT)
	if err != nil {
		return fmt.Errorf("failed to parse primary SRT: %w", err)
	}
	sec, err := ParseSRT(secondarySRT)
	if err != nil {
		return fmt.Errorf("failed to parse secondary SRT: %w", err)
	}
	// Inputs are often bilingual files themselves (e.g. a Chinese/French
	// release used as the Chinese source): keep only the Chinese lines on the
	// Chinese side and drop them from the original-language side.
	sec = keepLines(sec, isChineseLine)
	prim = keepLines(prim, func(l string) bool { return !isChineseLine(l) })
	if len(prim) == 0 {
		return fmt.Errorf("原语字幕没有解析出任何条目")
	}
	// Tracks converted from ASS are not always in time order.
	sort.SliceStable(prim, func(i, j int) bool { return prim[i].Start < prim[j].Start })
	sort.SliceStable(sec, func(i, j int) bool { return sec[i].Start < sec[j].Start })
	if len(sec) == 0 {
		return fmt.Errorf("中文字幕没有解析出任何条目")
	}
	st := *style
	style = &st
	if style.SecondaryFontSize <= 0 {
		style.SecondaryFontSize = style.PrimaryFontSize * 2 / 3
	}

	// Latin-only fonts (the Arial default) have no CJK / Thai glyphs and some
	// players (IINA, mpv) draw boxes instead of falling back.
	if style.FontName == "" || strings.EqualFold(style.FontName, "Arial") {
		style.FontName = fontForScript(prim)
	}

	outFile, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer outFile.Close()

	w := bufio.NewWriter(outFile)

	// Note: Explicit PlayResX/PlayResY to guarantee correct non-stretched font scale across players like Infuse
	header := fmt.Sprintf(`[Script Info]
Title: BabelSub Bilingual Subtitle (Language Learning Edition)
; Generated by BabelSub: https://github.com/Gawain12/BabelSub
; Notice: Automatically aligned/generated for language acquisition purposes.
; Content may contain occasional discrepancies or timing variances. Please use as study reference.
ScriptType: v4.00+
WrapStyle: 0
ScaledBorderAndShadow: yes
YCbCr Matrix: TV.601
PlayResX: %d
PlayResY: %d

[V4+ Styles]
Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding
Style: Default,%s,%d,%s,&H000000FF,&H00000000,&H80000000,0,0,0,0,100,100,0,0,1,2.5,1.0,2,30,30,%d,1

[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
`,
		style.PlayResX,
		style.PlayResY,
		style.FontName,
		style.PrimaryFontSize,
		style.PrimaryColor,
		style.MarginV,
	)
	w.WriteString(header)

	secFont := style.SecondaryFontName
	if secFont == "" {
		secFont = defaultCJKFont
	}
	secTag := fmt.Sprintf("{\\fn%s\\fs%d\\c%s}", secFont, style.SecondaryFontSize, style.SecondaryColor)
	used := make([]bool, len(sec))
	var events []event

	// Each translation line goes to the one original line it overlaps most
	// (a line half-overlapping its neighbour must not be shown twice); an
	// original line still fully inside a translation line shows it too.
	owner := make([]int, len(sec))
	for i, s := range sec {
		owner[i] = -1
		var best time.Duration
		for j, p := range prim {
			if p.Start >= s.End {
				break
			}
			if p.End <= s.Start {
				continue
			}
			overlap := minDur(p.End, s.End) - maxDur(p.Start, s.Start)
			shortest := minDur(p.End-p.Start, s.End-s.Start)
			// Require a meaningful overlap so a line is not attached to a neighbour.
			if shortest > 0 && overlap*3 < shortest {
				continue
			}
			if overlap > best {
				owner[i], best = j, overlap
			}
		}
	}
	for j, p := range prim {
		var matchedSec []string
		close := false
		for i, s := range sec {
			if s.Start >= p.End {
				break
			}
			if s.End <= p.Start {
				continue
			}
			covered := minDur(p.End, s.End) - maxDur(p.Start, s.Start)
			if owner[i] != j && !(p.End > p.Start && covered*5 >= (p.End-p.Start)*4) {
				continue
			}
			used[i] = true
			if d := s.Start - p.Start; d < 500*time.Millisecond && d > -500*time.Millisecond {
				close = true
			}
			if clean := strings.TrimSpace(s.Text); clean != "" {
				matchedSec = append(matchedSec, clean)
			}
		}

		text := p.Text
		if len(matchedSec) > 0 {
			text = fmt.Sprintf("%s\\N%s%s", p.Text, secTag, strings.Join(matchedSec, " "))
			stats.Paired++
			if close {
				stats.StartClose++
			}
		} else {
			stats.PrimaryOnly++
		}
		events = append(events, event{p.Start, p.End, text})
	}

	// Keep translated-only lines (signs, songs) that have no counterpart.
	for i, s := range sec {
		if !used[i] && strings.TrimSpace(s.Text) != "" {
			stats.SecondaryOnly++
			events = append(events, event{s.Start, s.End, secTag + s.Text})
		}
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].start < events[j].start })

	for _, e := range events {
		fmt.Fprintf(w, "Dialogue: 0,%s,%s,Default,,0,0,0,,%s\n", formatASSTime(e.start), formatASSTime(e.end), e.text)
	}

	return w.Flush()
}

type event struct {
	start, end time.Duration
	text       string
}

func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func maxDur(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

// keepLines filters the lines of entries that mix scripts. An entry whose
// lines all fail (or all pass) is left untouched, so plain single-language
// files are never altered.
func keepLines(entries []SubtitleEntry, keep func(string) bool) []SubtitleEntry {
	for i, e := range entries {
		var kept []string
		for _, l := range e.Lines {
			if keep(l) {
				kept = append(kept, l)
			}
		}
		if len(kept) > 0 && len(kept) < len(e.Lines) {
			entries[i].Lines = kept
			entries[i].Text = strings.Join(kept, " ")
		}
	}
	return entries
}

// isChineseLine reports whether a line is written in Chinese: it contains Han
// characters and no Japanese kana (kanji-only Japanese lines are rare enough).
func isChineseLine(s string) bool {
	han := false
	for _, r := range s {
		switch {
		case r >= 0x3040 && r <= 0x30FF:
			return false
		case r >= 0x4E00 && r <= 0x9FFF, r >= 0x3400 && r <= 0x4DBF:
			han = true
		}
	}
	return han
}

// defaultCJKFont is used for the Chinese line. It ships with macOS and is
// visible to fontconfig-based renderers (IINA / mpv), unlike PingFang SC;
// players on other systems fall back by glyph coverage.
const defaultCJKFont = "Hiragino Sans GB"

// fontForScript picks a font that covers the dominant script of the
// original-language lines.
func fontForScript(entries []SubtitleEntry) string {
	var kana, hangul, thai, han, total int
	for _, e := range entries {
		for _, r := range e.Text {
			switch {
			case r >= 0x3040 && r <= 0x30FF:
				kana++
			case r >= 0xAC00 && r <= 0xD7AF:
				hangul++
			case r >= 0x0E00 && r <= 0x0E7F:
				thai++
			case r >= 0x4E00 && r <= 0x9FFF:
				han++
			}
			total++
		}
	}
	if total == 0 {
		return "Arial"
	}
	switch {
	case hangul*20 > total:
		return "Apple SD Gothic Neo"
	case kana*20 > total:
		return "Hiragino Sans"
	case thai*20 > total:
		return "Thonburi"
	case han*20 > total:
		return defaultCJKFont
	}
	return "Arial"
}
