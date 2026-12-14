// Package auto makes a bilingual subtitle for a library item without human
// choices: it gathers candidate subtitles (tracks in the video, online
// sources), checks each one's language and length, then merges the best
// pairs until one pairs well enough to be trusted.
package auto

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Gawain12/BabelSub/pkg/adapter"
	"github.com/Gawain12/BabelSub/pkg/ass"
	"github.com/Gawain12/BabelSub/pkg/downloader"
	"github.com/Gawain12/BabelSub/pkg/lang"
	"github.com/Gawain12/BabelSub/pkg/pipeline"
)

// Searcher finds online subtitles (downloader.Provider).
type Searcher interface {
	SearchMovie(title, lang string, ids downloader.MovieIDs) ([]downloader.SubtitleSource, map[string]string)
}

type Options struct {
	Native      string  // original language; defaults to the item's inferred language
	Target      string  // translation language, "zh"
	OutPath     string  // where the accepted ASS is written
	MinPairRate float64 // default 0.9
	MaxMerges   int     // merge attempts before giving up, default 6
	Search      Searcher
}

// Status values of a Report.
const (
	StatusOK          = "ok"
	StatusNoPrimary   = "no_primary"   // no usable original-language subtitle
	StatusNoSecondary = "no_secondary" // no usable Chinese subtitle
	StatusMismatch    = "mismatch"     // candidates exist but none pair well
	StatusSkip        = "skip"         // nothing to do (e.g. a Chinese film)
	StatusError       = "error"
)

type Attempt struct {
	Primary    string  `json:"primary"`
	Secondary  string  `json:"secondary"`
	PairRate   float64 `json:"pair_rate"`
	StartMatch float64 `json:"start_match"`
	Error      string  `json:"error,omitempty"`
}

type Report struct {
	ItemID     string    `json:"item_id"`
	Title      string    `json:"title"`
	Year       int       `json:"year,omitempty"`
	Native     string    `json:"native"`
	Status     string    `json:"status"`
	Reason     string    `json:"reason,omitempty"`
	Output     string    `json:"output,omitempty"`
	Primary    string    `json:"primary,omitempty"`
	Secondary  string    `json:"secondary,omitempty"`
	PairRate   float64   `json:"pair_rate,omitempty"`
	StartMatch float64   `json:"start_match,omitempty"`
	Attempts   []Attempt `json:"attempts,omitempty"`
	Rejected   []string  `json:"rejected,omitempty"`
	Manual     []string  `json:"manual,omitempty"` // pages to download from by hand
	Seconds    float64   `json:"seconds"`
}

type candidate struct {
	desc     string
	src      pipeline.Source
	inVideo  bool
	score    int
	langs    []string // languages the source claims to contain
	provider string

	prepared bool
	file     string
	bad      string // why it was rejected
	aligned  bool   // timed against the video (in it, or synced to an in-video track)
}

func (c *candidate) bilingualWith(a, b string) bool {
	return hasLang(c.langs, a) && hasLang(c.langs, b)
}

func hasLang(list []string, code string) bool {
	for _, l := range list {
		if lang.Matches(l, code) {
			return true
		}
	}
	return false
}

// Run produces opt.OutPath for it, or explains why it could not.
func Run(ctx context.Context, env pipeline.Env, it adapter.MediaItem, opt Options, workDir string) *Report {
	start := time.Now()
	if env.Log == nil {
		env.Log = func(string, ...any) {}
	}
	if env.Step == nil {
		env.Step = func(int, int, string) {}
	}
	if opt.Target == "" {
		opt.Target = "zh"
	}
	if opt.MinPairRate == 0 {
		opt.MinPairRate = 0.9
	}
	if opt.MaxMerges == 0 {
		opt.MaxMerges = 6
	}
	native := lang.Normalize(opt.Native)
	if native == "" {
		native, _ = ResolveNative(ctx, it, "", env.Log)
	}
	rep := &Report{ItemID: it.ID, Title: it.Name, Year: it.Year, Native: native}
	defer func() { rep.Seconds = time.Since(start).Seconds() }()

	switch {
	case native == "":
		rep.Status, rep.Reason = StatusError, "无法判断影片原语，请用 --lang 指定"
		return rep
	case lang.Matches(native, opt.Target):
		rep.Status, rep.Reason = StatusSkip, "影片原语就是中文，不需要双语字幕"
		return rep
	}
	os.MkdirAll(workDir, 0755)

	env.Step(1, 3, "收集候选字幕")
	prims, secs := trackCandidates(it, native, opt.Target)
	if opt.Search != nil {
		p, s, manual := onlineCandidates(opt.Search, it, native, opt.Target, env.Log)
		prims, secs = append(prims, p...), append(secs, s...)
		rep.Manual = manual
	}
	sortCands(prims)
	sortCands(secs)
	env.Log("原语(%s)候选 %d 个，中文候选 %d 个", lang.Lookup(native).Name, len(prims), len(secs))
	for _, c := range prims {
		env.Log("  原语  %3d  %s", c.score, c.desc)
	}
	for _, c := range secs {
		env.Log("  中文  %3d  %s", c.score, c.desc)
	}

	env.Step(2, 3, "校验并配对")
	anchors := anchorCandidates(it, prims, secs, native, opt.Target)
	sort.SliceStable(anchors, func(i, j int) bool {
		return !knownSlow(it.ID, anchors[i].src.Track) && knownSlow(it.ID, anchors[j].src.Track)
	})
	var anchor *candidate
	anchorTried := false
	ids := map[*candidate]int{}
	id := func(c *candidate) int {
		if v, ok := ids[c]; ok {
			return v
		}
		ids[c] = len(ids)
		return ids[c]
	}
	prepared := 0
	slowExtract := ""
	logf := func(f string, a ...any) bool { env.Log(f, a...); return true }
	var getAnchor func() *candidate
	var prepare func(c *candidate, want string) bool
	prepare = func(c *candidate, want string) bool {
		if c.prepared {
			return c.bad == ""
		}
		c.prepared = true
		if prepared >= 12 {
			c.bad = "候选太多，未尝试"
			return false
		}
		prepared++
		extracting := c.src.Kind == pipeline.KindTrack
		t0 := time.Now()
		file, err := pipeline.Resolve(ctx, quiet(env), c.src, filepath.Join(workDir, fmt.Sprintf("c%d", id(c))))
		if err != nil && extracting && ctx.Err() == nil && time.Since(t0) < 5*time.Minute {
			// The server sometimes gives up on a read of the remote file;
			// a second try often succeeds.
			env.Log("    提取失败，重试一次")
			file, err = pipeline.Resolve(ctx, quiet(env), c.src, filepath.Join(workDir, fmt.Sprintf("c%d", id(c))))
		}
		if err != nil {
			c.bad = "获取失败: " + firstLine(err.Error())
		} else {
			c.file = file
			c.bad = validate(file, want, opt.Target, c, it.RuntimeSec)
		}
		if extracting {
			slow := time.Since(t0) > 3*time.Minute
			rememberSlow(it.ID, c.src.Track, err != nil && slow)
			// Every extraction reads the whole video on the server; once one
			// is slow (large/remote file), more would cost as much each.
			if d := time.Since(t0); slow {
				if slowExtract == "" {
					env.Log("    服务器提取用了 %.0f 分钟，其他字幕轨改为最后再试", d.Minutes())
				}
				slowExtract = "slow"
			}
		}
		if c.bad == "" && c.inVideo {
			c.aligned = true
		}
		if c.bad == "" && !c.inVideo {
			if a := getAnchor(); a != nil && a != c {
				synced := filepath.Join(workDir, fmt.Sprintf("c%d.anchored.srt", id(c)))
				if err := env.Syncer.SyncWithContext(ctx, a.file, c.file, synced, func(string) {}); err != nil {
					c.bad = "对齐到视频失败: " + firstLine(err.Error())
				} else if st, err := ass.GenerateBilingualASS(synced, a.file, synced+".check.ass", env.Style); err != nil {
					c.bad = "核对失败: " + firstLine(err.Error())
				} else if r := st.PairRate(); logf("    与时间基准: 配对率 %.0f%%，起点吻合 %.0f%%", r*100, st.StartMatch()*100) && (r < opt.MinPairRate-0.05 || st.StartMatch() < minAnchorStart) {
					c.bad = fmt.Sprintf("和视频内字幕对不上（配对 %.0f%%，起点吻合 %.0f%%），版本不同或不是这部片", r*100, st.StartMatch()*100)
				} else {
					c.file, c.aligned = synced, true
					c.desc += fmt.Sprintf(" [已对齐画面 %.0f%%]", r*100)
				}
			}
		}
		if c.bad == "" && !lang.Matches(want, "zh") && sdhShare(c.file) > 0.08 {
			c.score -= 6 // sound cues ([DOOR SLAMS]) clutter the original line
			c.desc += " (SDH)"
		}
		if c.bad == "" && lang.Matches(want, "zh") {
			if v := zhVariant(c.file); v == "trad" {
				c.score -= tradPenalty
				if !strings.Contains(c.desc, "繁") && !strings.Contains(strings.ToLower(c.desc), "traditional") {
					c.desc += " (繁体)"
				}
			}
		}
		if c.bad != "" {
			env.Log("  [×] %s — %s", c.desc, c.bad)
			rep.Rejected = append(rep.Rejected, c.desc+" — "+c.bad)
			return false
		}
		env.Log("  [✓] %s", c.desc)
		return true
	}

	// getAnchor extracts the first usable text track of the video. Downloaded
	// subtitles are aligned to it, so the result follows the picture even
	// when neither side of the pair comes from the video.
	getAnchor = func() *candidate {
		if anchorTried {
			return anchor
		}
		anchorTried = true
		for _, a := range anchors {
			if !prepare(a, a.langs[0]) {
				continue
			}
			if bad := checkCoverage(a.file, it.RuntimeSec); bad != "" {
				env.Log("  [×] 不能作时间基准: %s — %s", a.desc, bad)
				continue
			}
			env.Log("  时间基准: %s", a.desc)
			anchor = a
			return a
		}
		return nil
	}

	type pair struct{ p, s *candidate }
	// eff demotes tracks not yet extracted once extraction proved slow, so
	// downloaded subtitles are tried first and the tracks only as a last resort.
	eff := func(c *candidate) int {
		if !c.prepared && c.src.Kind == pipeline.KindTrack && (slowExtract != "" || knownSlow(it.ID, c.src.Track)) {
			return c.score - 60
		}
		return c.score
	}
	tried := map[pair]bool{}
	bestPair := func() (pair, bool) {
		var best pair
		found := false
		for _, p := range prims {
			if p.prepared && p.bad != "" {
				continue
			}
			for _, sc := range secs {
				if sc.prepared && sc.bad != "" {
					continue
				}
				pr := pair{p, sc}
				if tried[pr] {
					continue
				}
				if !found || eff(p)+eff(sc) > eff(best.p)+eff(best.s) {
					best, found = pr, true
				}
			}
		}
		return best, found
	}

	// good: the pair lines up in time and its lines start together (two
	// unrelated dense subtitles can overlap a lot, but rarely start together).
	good := func(a Attempt) bool {
		return a.Error == "" && a.PairRate >= opt.MinPairRate && a.StartMatch >= minPairStart
	}
	var best *Attempt
	var bestOut string
	n := 0
	for n < opt.MaxMerges {
		if ctx.Err() != nil {
			rep.Status, rep.Reason = StatusError, "已取消"
			return rep
		}
		pr, ok := bestPair()
		if !ok {
			break
		}
		if !prepare(pr.p, native) || !prepare(pr.s, opt.Target) {
			continue
		}
		// Preparing may have re-ranked candidates (e.g. found Traditional).
		if again, _ := bestPair(); again != pr {
			continue
		}
		tried[pr] = true
		n++
		att := Attempt{Primary: pr.p.desc, Secondary: pr.s.desc}
		out := filepath.Join(workDir, fmt.Sprintf("try%d.ass", n))
		mode := pipeline.SyncPrimary
		if (pr.p.aligned && pr.s.aligned) || pr.p == pr.s {
			mode = pipeline.SyncNone
		}
		req := pipeline.Request{
			Primary:   pipeline.Source{Kind: pipeline.KindFile, Path: pr.p.file, InVideo: pr.p.aligned, Label: pr.p.desc},
			Secondary: pipeline.Source{Kind: pipeline.KindFile, Path: pr.s.file, InVideo: pr.s.aligned, Label: pr.s.desc},
			SyncMode:  mode,
			OutPath:   out,
		}
		env.Log("尝试 #%d: %s + %s", n, pr.p.desc, pr.s.desc)
		_, stats, err := pipeline.RunStats(ctx, quiet(env), req, filepath.Join(workDir, fmt.Sprintf("run%d", n)))
		if err != nil {
			att.Error = firstLine(err.Error())
			env.Log("  失败: %s", att.Error)
		} else {
			att.PairRate = stats.PairRate()
			att.StartMatch = stats.StartMatch()
			env.Log("  配对 %d 句，配对率 %.0f%%，起点吻合 %.0f%%", stats.Paired, att.PairRate*100, att.StartMatch*100)
		}
		rep.Attempts = append(rep.Attempts, att)
		if err == nil && (best == nil || good(att) && !good(*best) || good(att) == good(*best) && att.PairRate > best.PairRate) {
			a := att
			best, bestOut = &a, out
		}
		if err == nil && good(att) {
			break
		}
	}

	env.Step(3, 3, "输出")
	switch {
	case best != nil && good(*best):
		if err := copyFile(bestOut, opt.OutPath); err != nil {
			rep.Status, rep.Reason = StatusError, err.Error()
			return rep
		}
		rep.Status, rep.Output = StatusOK, opt.OutPath
		rep.Primary, rep.Secondary, rep.PairRate, rep.StartMatch = best.Primary, best.Secondary, best.PairRate, best.StartMatch
		env.Log("已写入 %s", opt.OutPath)
	case !anyGood(prims):
		rep.Status = StatusNoPrimary
		rep.Reason = fmt.Sprintf("找不到可用的%s字幕（视频内没有该语言的文字字幕轨，网上也没有合格的）", lang.Lookup(native).Name)
	case !anyGood(secs):
		rep.Status, rep.Reason = StatusNoSecondary, "找不到可用的中文字幕"
	case best == nil:
		rep.Status, rep.Reason = StatusError, "所有尝试都失败了"
	case best.PairRate >= opt.MinPairRate:
		rep.Status = StatusMismatch
		rep.PairRate = best.PairRate
		rep.Reason = fmt.Sprintf("最好的一组时间上能对上 %.0f%%，但只有 %.0f%% 的句子起点一致，可能不是同一部片的字幕，没有输出", best.PairRate*100, best.StartMatch*100)
	default:
		rep.Status = StatusMismatch
		rep.PairRate = best.PairRate
		rep.Reason = fmt.Sprintf("最好的一组只有 %.0f%% 能对上（低于 %.0f%%），多半来自不同剪辑版本，没有输出", best.PairRate*100, opt.MinPairRate*100)
	}
	if rep.Status != StatusOK {
		env.Log("[-] %s", rep.Reason)
		for _, m := range rep.Manual {
			env.Log("    可手动下载: %s", m)
		}
	}
	return rep
}

// anchorCandidates lists the video's embedded text tracks usable as a timing
// reference: original language first, then Chinese, English, any other.
// External files on the server are left out (they may be another release).
func anchorCandidates(it adapter.MediaItem, prims, secs []*candidate, native, target string) []*candidate {
	var out []*candidate
	for _, c := range append(append([]*candidate{}, prims...), secs...) {
		if c.src.Kind == pipeline.KindTrack {
			out = append(out, c)
		}
	}
	var en, rest []*candidate
	for _, c := range allTextTracks(it) {
		l := c.langs[0]
		if c.src.Kind != pipeline.KindTrack || lang.Matches(l, native) || lang.Matches(l, target) {
			continue
		}
		if lang.Matches(l, "en") {
			en = append(en, c)
		} else {
			rest = append(rest, c)
		}
	}
	return append(append(out, en...), rest...)
}

// checkCoverage rejects partial tracks (signs, a single reel).
func checkCoverage(file string, runtimeSec int) string {
	entries, err := ass.ParseSRT(file)
	if err != nil {
		return "无法解析"
	}
	if len(entries) < 100 {
		return fmt.Sprintf("只有 %d 句", len(entries))
	}
	if runtimeSec > 0 {
		last := entries[len(entries)-1].End
		if last < time.Duration(runtimeSec)*time.Second*55/100 {
			return "只覆盖部分片长"
		}
	}
	return ""
}

// sdhShare is the share of cues that are sound descriptions or speaker
// labels, typical of subtitles for the deaf and hard of hearing.
func sdhShare(file string) float64 {
	entries, err := ass.ParseSRT(file)
	if err != nil || len(entries) == 0 {
		return 0
	}
	n := 0
	for _, e := range entries {
		for _, l := range e.Lines {
			l = strings.TrimLeft(l, "- ")
			if strings.HasPrefix(l, "[") || strings.HasPrefix(l, "(") || strings.HasPrefix(l, "♪") || sdhLabel.MatchString(l) {
				n++
				break
			}
		}
	}
	return float64(n) / float64(len(entries))
}

var sdhLabel = regexp.MustCompile(`^[A-Z][A-Z .'-]{1,20}:`)

var tradOnly = []rune("們這說個來為會時後裡還麼過對發點國學無與東車長門問開關見現體電話讓認應該聽愛樣經頭種覺難幫邊")
var simpOnly = []rune("们这说个来为会时后里还么过对发点国学无与东车长门问开关见现体电话让认应该听爱样经头种觉难帮边")

// zhVariant tells Simplified ("simp") from Traditional ("trad") Chinese.
func zhVariant(file string) string {
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	t, sp := 0, 0
	set := func(rs []rune) map[rune]bool {
		m := map[rune]bool{}
		for _, r := range rs {
			m[r] = true
		}
		return m
	}
	tm, sm := set(tradOnly), set(simpOnly)
	for _, r := range string(b) {
		if tm[r] {
			t++
		} else if sm[r] {
			sp++
		}
	}
	switch {
	case t > sp*2 && t >= 20:
		return "trad"
	case sp >= 20:
		return "simp"
	}
	return ""
}

// anyGood is true while some candidate has not been rejected.
func anyGood(cs []*candidate) bool {
	for _, c := range cs {
		if c.bad == "" {
			return true
		}
	}
	return false
}

// quiet folds a nested pipeline's step titles into indented log lines.
func quiet(env pipeline.Env) pipeline.Env {
	log := env.Log
	env.Log = func(f string, a ...any) { log("    "+f, a...) }
	env.Step = func(_, _ int, t string) { log("    · %s", t) }
	return env
}

func sortCands(cs []*candidate) {
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].score > cs[j].score })
}

// Start-agreement thresholds, measured on real pairs: translations of the
// same film start together 68–100% of the time, unrelated subtitles ~30–36%.
// Against an in-video track in another language segmentation differs more.
const (
	minPairStart   = 0.5
	minAnchorStart = 0.4
)

// tradPenalty ranks Traditional Chinese below Simplified ones of similar quality.
const tradPenalty = 12

var textCodecs = map[string]bool{
	"subrip": true, "srt": true, "ass": true, "ssa": true, "mov_text": true, "webvtt": true,
	"vtt": true, "text": true, "subviewer": true, "microdvd": true, "sami": true, "smi": true,
}

// allTextTracks returns a candidate for every text subtitle stream of it
// (embedded or external), forced/signs tracks excluded.
func allTextTracks(it adapter.MediaItem) []*candidate {
	videoPath := it.Path
	if it.MediaURL != "" {
		videoPath = it.MediaURL
	}
	var out []*candidate
	for _, st := range it.Streams {
		if st.Type != "Subtitle" || !textCodecs[strings.ToLower(st.Codec)] {
			continue
		}
		title := strings.ToLower(st.DisplayTitle)
		if strings.Contains(title, "forced") || strings.Contains(title, "强制") {
			continue // signs / foreign-dialogue only
		}
		code := st.Language
		if code == "" || code == "und" {
			code = guessTitleLang(st.DisplayTitle)
		}
		c := &candidate{inVideo: true, langs: []string{lang.Normalize(code)}}
		if st.IsExternal {
			c.src = pipeline.Source{Kind: pipeline.KindServer, ItemID: it.ID, StreamIndex: st.Index}
			c.desc = fmt.Sprintf("媒体库外挂字幕 #%d %s", st.Index, st.DisplayTitle)
		} else {
			c.src = pipeline.Source{Kind: pipeline.KindTrack, Path: videoPath, Track: st.Index, ItemID: it.ID}
			c.desc = fmt.Sprintf("视频内字幕轨 #%d %s", st.Index, st.DisplayTitle)
		}
		c.src.Label = c.desc
		out = append(out, c)
	}
	return out
}

func trackCandidates(it adapter.MediaItem, native, target string) (prims, secs []*candidate) {
	for _, c := range allTextTracks(it) {
		code := c.langs[0]
		title := strings.ToLower(c.desc)
		switch {
		case lang.Matches(code, native):
			c.score = 100
			if strings.Contains(title, "sdh") || strings.Contains(title, "cc") {
				c.score -= 5
			}
			if c.src.Kind == pipeline.KindServer {
				c.score -= 5
			}
			prims = append(prims, c)
		case lang.Matches(code, target):
			c.score = 100
			switch {
			case containsAny(title, "简", "simplified", "chs", "hans", "gb"):
				c.score += 3
			case containsAny(title, "繁", "traditional", "cht", "hant", "big5", "hong kong", "粵", "粤", "cantonese"):
				c.score -= tradPenalty
			}
			if c.src.Kind == pipeline.KindServer {
				c.score -= 5
			}
			secs = append(secs, c)
		}
	}
	return
}

func guessTitleLang(title string) string {
	t := strings.ToLower(title)
	switch {
	case containsAny(t, "中文", "简体", "繁体", "chinese", "chs", "cht"):
		return "zh"
	}
	for _, w := range strings.FieldsFunc(t, func(r rune) bool { return r == ' ' || r == '(' || r == ')' || r == '-' || r == '/' }) {
		if info := lang.Lookup(w); info.Code != "" && len(info.Countries) > 0 {
			return info.Code
		}
	}
	return ""
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

var downloadsRe = regexp.MustCompile(`(\d+) 次下载`)

func onlineCandidates(search Searcher, it adapter.MediaItem, native, target string, log func(string, ...any)) (prims, secs []*candidate, manual []string) {
	ids := downloader.LibraryMovie(it.Name, it.OriginalTitle, it.Path, it.Year, it.TMDB, it.IMDB)
	results, failed := search.SearchMovie(it.Name, native+","+target, ids)
	for name, e := range failed {
		log("  %s 检索失败: %s", name, firstLine(e))
	}
	release := releaseTokens(filepath.Base(it.Path))
	osUsed := map[string]int{}
	for _, r := range results {
		code := lang.Normalize(r.Language)
		if r.Language == "zh-cn" || r.Language == "zh-tw" || r.Language == "chs" || r.Language == "cht" {
			code = "zh"
		}
		langs := r.Langs
		if len(langs) == 0 {
			langs = []string{code}
		}
		isNative, isTarget := hasLang(langs, native), hasLang(langs, target)
		if !isNative && !isTarget {
			continue
		}
		if r.Manual {
			entry := fmt.Sprintf("%s %s", r.DownloadURL, r.Filename)
			// Pages offering the original language are the scarce ones.
			if mark := []rune(lang.Lookup(native).Name); len(mark) > 0 && (isNative || strings.ContainsRune(r.Filename+r.Info, mark[0])) {
				manual = append([]string{entry}, manual...)
			} else {
				manual = append(manual, entry)
			}
			continue
		}
		info := r.Info
		if strings.Contains(info, "机器翻译") || strings.Contains(info, "机翻") {
			continue
		}
		// SubtitleCat's non-English files are machine translations even when
		// uploaded as the page's original; only its English is trustworthy.
		if r.Provider == downloader.SubtitleCat && code != "en" {
			continue
		}
		bonus := releaseMatch(release, strings.ToLower(r.Filename+" "+info))
		base := 0
		switch r.Provider {
		case downloader.OpenSubtitles:
			// Every download counts against a daily quota; keep the best
			// few per language (results come sorted by popularity).
			side := target
			if isNative {
				side = native
			}
			if osUsed[side] >= 3 {
				continue
			}
			osUsed[side]++
			base = 70
			if m := downloadsRe.FindStringSubmatch(info); m != nil {
				d, _ := strconv.Atoi(m[1])
				base += min(d/2000, 8)
			}
			if strings.Contains(info, "SDH") {
				base -= 3
			}
			if r.Language == "zh-tw" {
				base -= 4
			}
		case downloader.ASSRT:
			base = 72
		case downloader.SubtitleCat:
			base = 50
		default:
			base = 40
		}
		mk := func(score int) *candidate {
			return &candidate{
				desc:     fmt.Sprintf("%s %s", r.Provider, trimName(r.Filename)),
				src:      pipeline.Source{Kind: pipeline.KindURL, URL: r.DownloadURL, Label: r.Provider + " " + trimName(r.Filename)},
				score:    score,
				langs:    langs,
				provider: r.Provider,
			}
		}
		if isNative && isTarget {
			// A release carrying both languages (one bilingual file, or one
			// file per language in an archive): ask for each side's file.
			p, s := mk(base+bonus*4+5), mk(base+bonus*4+5)
			p.src.URL = withLang(r.DownloadURL, native)
			s.src.URL = withLang(r.DownloadURL, target)
			p.desc += " (" + lang.Lookup(native).Name + ")"
			s.desc += " (中文)"
			prims = append(prims, p)
			secs = append(secs, s)
			continue
		}
		if isNative {
			prims = append(prims, mk(base+bonus*4))
		} else {
			secs = append(secs, mk(base+bonus*4))
		}
	}
	if len(manual) > 6 {
		manual = manual[:6]
	}
	return
}

// withLang asks an assrt:// source for the file of one language.
func withLang(u, code string) string {
	if !strings.HasPrefix(u, downloader.ASSRT+"://") {
		return u
	}
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	return u + sep + "lang=" + code
}

func trimName(s string) string {
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}

var sourceTags = []string{"web-dl", "webdl", "webrip", "bluray", "blu-ray", "bdrip", "brrip", "remux", "hdtv", "dvdrip", "amzn", "nf", "atvp", "dsnp", "hmax", "itunes", "hulu", "mubi", "criterion"}

// releaseTokens extracts what identifies a release in a video file name:
// the source/service tags and the release group.
func releaseTokens(name string) []string {
	low := strings.ToLower(strings.TrimSuffix(name, filepath.Ext(name)))
	var out []string
	for _, t := range sourceTags {
		if regexp.MustCompile(`(^|[^a-z])` + regexp.QuoteMeta(t) + `([^a-z]|$)`).MatchString(low) {
			out = append(out, t)
		}
	}
	if i := strings.LastIndex(low, "-"); i >= 0 && i < len(low)-1 {
		g := low[i+1:]
		if len(g) >= 2 && !strings.ContainsAny(g, " .") {
			out = append(out, "-"+g)
		}
	}
	return out
}

// releaseMatch counts the release tokens found in a candidate's name; the
// group counts double since it pins the exact encode.
func releaseMatch(tokens []string, text string) int {
	n := 0
	for _, t := range tokens {
		if strings.HasPrefix(t, "-") {
			if strings.Contains(text, t[1:]) {
				n += 2
			}
			continue
		}
		if strings.Contains(text, t) {
			n++
		}
	}
	return min(n, 4)
}

// validate checks that file really is a subtitle in want covering the film.
func validate(file, want, target string, c *candidate, runtimeSec int) string {
	entries, err := ass.ParseSRT(file)
	if err != nil {
		return "无法解析: " + firstLine(err.Error())
	}
	if len(entries) < 30 {
		return fmt.Sprintf("只有 %d 句，不像完整字幕", len(entries))
	}
	var lines []string
	var last time.Duration
	junk, whole := 0, 0
	for _, e := range entries {
		lines = append(lines, e.Lines...)
		if e.End > last {
			last = e.End
		}
		if timecodeRe.MatchString(strings.Join(e.Lines, " ")) {
			junk++
		}
		if e.Start%time.Second == 0 {
			whole++
		}
	}
	// Badly converted files (e.g. from DVD/EBU tools) keep frame timecodes
	// in the text or round every start to the second; both look fine in a
	// player list but are visibly wrong on screen.
	if junk*10 > len(entries) {
		return fmt.Sprintf("文件损坏：%d%% 的句子正文里混有时间码", junk*100/len(entries))
	}
	if whole*10 > len(entries)*8 {
		return fmt.Sprintf("时间轴精度损坏：%d%% 的句子起点被取整到整秒", whole*100/len(entries))
	}
	prof := lang.Profile(lines)
	share := lang.Share(prof, want)
	other := lang.Share(prof, target)
	if want == target {
		other = lang.Share(prof, "en")
	}
	switch {
	case want == "":
		// Unlabelled track: nothing to check the language against.
	case detectable(want):
		// Bilingual files carry about half of each language.
		if share < 0.5 && !(share >= 0.3 && c.bilingualWith(want, target)) && !(share >= 0.3 && other >= 0.3) {
			return fmt.Sprintf("内容不是%s（%s）", lang.Lookup(want).Name, describe(prof))
		}
	default:
		// No detector for this language: at least make sure it is not
		// Chinese or English mislabelled.
		if lang.Share(prof, "zh") > 0.6 || (want != "en" && lang.Share(prof, "en") > 0.6) {
			return fmt.Sprintf("内容不是%s（%s）", lang.Lookup(want).Name, describe(prof))
		}
	}
	if runtimeSec > 0 && !c.inVideo {
		rt := time.Duration(runtimeSec) * time.Second
		switch {
		case last > rt+3*time.Minute:
			return fmt.Sprintf("字幕长 %s，视频只有 %s，多半是其他剪辑版本", fmtDur(last), fmtDur(rt))
		case last < rt*55/100:
			return fmt.Sprintf("字幕只到 %s，视频长 %s，不完整或是分段字幕", fmtDur(last), fmtDur(rt))
		}
	}
	return ""
}

// timecodeRe matches a stray timestamp such as "00:01:24:20" or "0:01:24.20".
var timecodeRe = regexp.MustCompile(`\b\d{1,2}:\d{2}:\d{2}[:.,]\d{2,3}\b`)

var detectableLangs = map[string]bool{"zh": true, "ja": true, "ko": true, "th": true, "ru": true, "ar": true, "he": true, "el": true, "hi": true,
	"en": true, "fr": true, "de": true, "es": true, "it": true, "pt": true, "nl": true, "sv": true, "da": true, "no": true, "pl": true, "tr": true}

func detectable(code string) bool { return detectableLangs[lang.Normalize(code)] }

func describe(prof map[string]float64) string {
	type kv struct {
		k string
		v float64
	}
	var list []kv
	for k, v := range prof {
		list = append(list, kv{k, v})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].v > list[j].v })
	var parts []string
	for i, x := range list {
		if i == 3 || x.v < 0.05 {
			break
		}
		parts = append(parts, fmt.Sprintf("%s %.0f%%", x.k, x.v*100))
	}
	if len(parts) == 0 {
		return "无法识别"
	}
	return strings.Join(parts, " / ")
}

func fmtDur(d time.Duration) string {
	m := int(d.Minutes())
	return fmt.Sprintf("%d:%02d", m/60, m%60)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if r := []rune(s); len(r) > 160 {
		s = string(r[:160]) + "…"
	}
	return s
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// ResolveNative decides the original language of it. An explicit choice
// wins; a language read from the audio track is trusted; a guess from the
// title or production country is checked against Wikidata's original
// language for the film's TMDB / IMDb ID.
func ResolveNative(ctx context.Context, it adapter.MediaItem, explicit string, log func(string, ...any)) (code, by string) {
	if c := lang.Normalize(explicit); c != "" {
		return c, "manual"
	}
	guess := lang.Normalize(it.TargetAudio)
	if it.MatchedBy == "audio" && guess != "" {
		return guess, "audio"
	}
	if strings.Contains(it.MatchedBy, "wikidata") && guess != "" {
		return guess, it.MatchedBy // the library listing already checked it
	}
	langs, err := lang.OriginalLanguages(ctx, it.TMDB, it.IMDB)
	switch {
	case err != nil:
		if log != nil {
			log("查询 Wikidata 原始语言失败 (%v)，沿用推断: %s", err, guess)
		}
	case len(langs) > 0:
		code, agree := lang.Reconcile(langs, guess, it.OriginalTitle, it.Countries)
		if agree {
			return guess, it.MatchedBy + "+wikidata"
		}
		if log != nil && guess != "" {
			log("Wikidata 记载原始语言为 %s，修正推断 (%s → %s)", strings.Join(langs, "/"), guess, code)
		}
		return code, "wikidata"
	}
	return guess, it.MatchedBy
}
