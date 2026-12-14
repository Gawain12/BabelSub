package downloader

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

var subtitleExts = map[string]int{".srt": 4, ".ass": 3, ".ssa": 3, ".vtt": 2}

func isSubtitleExt(ext string) bool { return subtitleExts[strings.ToLower(ext)] > 0 }

func isZip(b []byte) bool { return bytes.HasPrefix(b, []byte("PK\x03\x04")) }
func isRar(b []byte) bool { return bytes.HasPrefix(b, []byte("Rar!\x1a\x07")) }
func is7z(b []byte) bool  { return bytes.HasPrefix(b, []byte("7z\xbc\xaf\x27\x1c")) }

// Name fragments used by Chinese fansub groups to tag subtitle variants.
var (
	simplifiedTags  = []string{"chs", "简", "gb", ".sc.", "_sc", "-sc", "zh-cn", "zh-hans", "zho"}
	traditionalTags = []string{"cht", "繁", "big5", ".tc.", "_tc", "-tc", "zh-tw", "zh-hant"}
	bilingualTags   = []string{"双语", "雙語", "&", "chs.eng", "chs_eng", "chs+eng", "简英", "简日", "中英", "中日"}
)

// subtitleScore ranks candidate files inside an archive / ASSRT file list.
// Lower than zero means "not a subtitle". Plain simplified-Chinese SRT wins,
// since ASSRT archives are used as the Chinese half of the bilingual file.
func subtitleScore(name string) int {
	ext := strings.ToLower(path.Ext(name))
	base := subtitleExts[ext]
	if base == 0 || strings.HasPrefix(path.Base(name), "._") || strings.Contains(name, "__MACOSX") {
		return -1
	}
	n := strings.ToLower(name)
	score := base
	if containsAny(n, simplifiedTags) {
		score += 4
	}
	if containsAny(n, traditionalTags) {
		score -= 2
	}
	if containsAny(n, bilingualTags) {
		score -= 3
	}
	return score
}

func containsAny(s string, subs []string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

// bestSubtitle returns the index of the best candidate name, or -1.
func bestSubtitle(names []string) int { return bestSubtitleFor(names, "") }

// langTags are file-name fragments naming a subtitle's language.
var langTags = map[string][]string{
	"en": {"eng", "english", "英文", "英语", ".en."},
	"ja": {"jpn", "jap", "japanese", "日文", "日语", ".ja."},
	"ko": {"kor", "korean", "韩文", "韩语", "韓", ".ko."},
	"fr": {"fre", "fra", "french", "法文", "法语", ".fr."},
	"de": {"ger", "deu", "german", "德文", "德语", ".de."},
	"es": {"spa", "spanish", "西班牙", ".es."},
	"it": {"ita", "italian", "意大利", ".it."},
	"ru": {"rus", "russian", "俄", ".ru."},
	"pt": {"por", "portuguese", "葡萄牙", ".pt."},
	"th": {"tha", "thai", "泰", ".th."},
}

// bestSubtitleFor picks the file for language lang ("" or "zh" = Chinese,
// preferring Simplified). Without a file tagged for lang it falls back to a
// bilingual one, and fails (-1) rather than return the wrong language.
func bestSubtitleFor(names []string, lang string) int {
	tags, ok := langTags[lang]
	if !ok {
		best, bestScore := -1, -1
		for i, n := range names {
			if s := subtitleScore(n); s > bestScore {
				best, bestScore = i, s
			}
		}
		return best
	}
	best, bestScore := -1, -1
	for i, n := range names {
		base := subtitleExts[strings.ToLower(path.Ext(n))]
		if base == 0 || strings.HasPrefix(path.Base(n), "._") || strings.Contains(n, "__MACOSX") {
			continue
		}
		low := strings.ToLower(n)
		score := -1
		switch {
		case containsAny(low, tags) && !containsAny(low, simplifiedTags) && !containsAny(low, traditionalTags) && !containsAny(low, bilingualTags):
			score = 20 + base
		case containsAny(low, bilingualTags) || (containsAny(low, tags) && containsAny(low, simplifiedTags)):
			score = 10 + base
		}
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	return best
}

// extractZip writes the best subtitle inside a zip archive to dstBase+ext.
func extractZip(data []byte, dstBase, lang string) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("无法解压: %w", err)
	}
	var names []string
	var files []*zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		names = append(names, f.Name)
		files = append(files, f)
	}
	i := bestSubtitleFor(names, lang)
	if i < 0 {
		return "", fmt.Errorf("压缩包内没有合适的 srt / ass 字幕 (%d 个文件)", len(names))
	}
	rc, err := files[i].Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()
	body, err := io.ReadAll(io.LimitReader(rc, maxDownload))
	if err != nil {
		return "", err
	}
	out := dstBase + strings.ToLower(path.Ext(names[i]))
	if err := os.WriteFile(out, body, 0644); err != nil {
		return "", err
	}
	return out, nil
}

// extractWithTool unpacks rar / 7z archives with whichever system tool is
// available (bsdtar ships with macOS and reads both), into a fresh
// directory, then keeps the best subtitle.
func extractWithTool(data []byte, ext, dstBase, lang string) (string, error) {
	dir, err := os.MkdirTemp("", "babelsub-archive-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	arc := filepath.Join(dir, "archive"+ext)
	if err := os.WriteFile(arc, data, 0600); err != nil {
		return "", err
	}
	out := filepath.Join(dir, "x")
	os.MkdirAll(out, 0700)
	tried := []string{}
	ok := false
	for _, c := range [][]string{
		{"bsdtar", "-xf", arc, "-C", out},
		{"tar", "-xf", arc, "-C", out},
		{"unar", "-q", "-o", out, arc},
		{"7z", "x", "-y", "-o" + out, arc},
		{"7zz", "x", "-y", "-o" + out, arc},
	} {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		tried = append(tried, c[0])
		if exec.Command(c[0], c[1:]...).Run() == nil {
			ok = true
			break
		}
	}
	if !ok {
		if len(tried) == 0 {
			return "", fmt.Errorf("需要 bsdtar / unar / 7z 之一来解压 %s 压缩包", ext)
		}
		return "", fmt.Errorf("无法解压 %s 压缩包 (试过 %s)", ext, strings.Join(tried, ", "))
	}
	var names, paths []string
	filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			rel, _ := filepath.Rel(out, p)
			names = append(names, rel)
			paths = append(paths, p)
		}
		return nil
	})
	i := bestSubtitleFor(names, lang)
	if i < 0 {
		return "", fmt.Errorf("压缩包内没有合适的 srt / ass 字幕 (%d 个文件)", len(names))
	}
	body, err := os.ReadFile(paths[i])
	if err != nil {
		return "", err
	}
	dst := dstBase + strings.ToLower(path.Ext(names[i]))
	if err := os.WriteFile(dst, body, 0644); err != nil {
		return "", err
	}
	return dst, nil
}
