package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/Gawain12/BabelSub/pkg/adapter"
	"github.com/Gawain12/BabelSub/pkg/auto"
	"github.com/Gawain12/BabelSub/pkg/config"
	"github.com/Gawain12/BabelSub/pkg/downloader"
	"github.com/Gawain12/BabelSub/pkg/media"
	"github.com/Gawain12/BabelSub/pkg/pipeline"
	"github.com/Gawain12/BabelSub/pkg/syncer"
)

// cmdAuto makes bilingual subtitles for library items without choosing
// sources by hand.
func cmdAuto() {
	fs := flag.NewFlagSet("auto", flag.ExitOnError)
	langFlag := fs.String("lang", "", "原语语言代码，默认用媒体库推断的结果")
	outDir := fs.String("out-dir", "", "输出目录；默认写在视频旁（本机可访问时）或当前目录")
	force := fs.Bool("force", false, "覆盖已存在的输出文件")
	report := fs.String("report", "", "把每部片的结果以 JSON Lines 追加到该文件")
	minRate := fs.Float64("min-rate", 0.9, "配对率下限，低于此值不输出")
	fs.Usage = func() {
		fmt.Println("用法: babelsub auto <片名|ID> [更多片名...] [--lang ja] [--out-dir 目录] [--report r.jsonl]")
		fmt.Println("自动挑选原语与中文字幕（视频内字幕轨优先，其次在线字幕），校验语言与时长，")
		fmt.Println("合成后检查配对率；不合格就换下一组，直到成功或说明原因。")
		fs.PrintDefaults()
	}
	fs.Parse(reorderFlags(os.Args[2:]))
	if fs.NArg() == 0 {
		fs.Usage()
		os.Exit(1)
	}

	cfg, adp := mustLoadServer()
	items, err := adp.ListMovies("", cfg.Language.NativeSub)
	if err != nil {
		fmt.Printf("[-] 检索媒体库失败: %v\n", err)
		os.Exit(1)
	}
	env := cliEnv(cfg, adp, items)
	search := downloader.NewProviderWithConfig(cfg.Providers)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	failed := 0
	for _, arg := range fs.Args() {
		hits := findItems(items, arg)
		if len(hits) != 1 {
			if len(hits) == 0 {
				fmt.Printf("[-] 媒体库中没有找到: %s\n", arg)
			} else {
				printAmbiguous(hits)
			}
			failed++
			continue
		}
		it := hits[0]
		fmt.Printf("\n[*] %s (%d) [ID %s]\n", it.Name, it.Year, it.ID)
		native, by := auto.ResolveNative(ctx, it, *langFlag, func(f string, a ...any) { fmt.Printf("    "+f+"\n", a...) })
		fmt.Printf("    原语 %s (依据 %s)\n", orDash(native), orDash(by))
		out := autoOutPath(cfg, it, native, *outDir)
		if _, err := os.Stat(out); err == nil && !*force {
			fmt.Printf("[=] 已存在，跳过 (用 --force 重新生成): %s\n", out)
			continue
		}
		work, _ := os.MkdirTemp("", "babelsub-auto-")
		rep := auto.Run(ctx, env, it, auto.Options{Native: native, OutPath: out, MinPairRate: *minRate, Search: search}, work)
		os.RemoveAll(work)
		switch rep.Status {
		case auto.StatusOK:
			fmt.Printf("[+] 完成 (配对率 %.0f%%, 起点吻合 %.0f%%, 用时 %.0fs): %s\n", rep.PairRate*100, rep.StartMatch*100, rep.Seconds, out)
			fmt.Printf("    原语: %s\n    中文: %s\n", rep.Primary, rep.Secondary)
		case auto.StatusSkip:
			fmt.Printf("[=] %s\n", rep.Reason)
		default:
			failed++
			fmt.Printf("[-] 未生成: %s\n", rep.Reason)
		}
		if *report != "" {
			appendReport(*report, rep)
		}
		if ctx.Err() != nil {
			fmt.Println("[-] 已取消")
			os.Exit(1)
		}
	}
	if failed > 0 {
		os.Exit(1)
	}
}

// reorderFlags lets flags follow the titles ("auto 片名 --lang ja").
func reorderFlags(args []string) []string {
	var flags, rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) > 1 && a[0] == '-' {
			flags = append(flags, a)
			if !containsEq(a) && i+1 < len(args) && !isBoolFlag(a) {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		rest = append(rest, a)
	}
	return append(flags, rest...)
}

func containsEq(s string) bool {
	for _, r := range s {
		if r == '=' {
			return true
		}
	}
	return false
}

func isBoolFlag(a string) bool { return a == "--force" || a == "-force" }

func autoOutPath(cfg *config.Config, it adapter.MediaItem, native, outDir string) string {
	name := filepath.Base(pipeline.OutputName(filepath.Base(it.Path), cfg.Language.NativeSub, native))
	if outDir != "" {
		return filepath.Join(outDir, name)
	}
	if li := resolveItemLocal(cfg, it); li.CanWrite {
		return pipeline.OutputName(li.LocalPath, cfg.Language.NativeSub, native)
	}
	return name
}

func cliEnv(cfg *config.Config, adp adapter.MediaServerAdapter, items []adapter.MediaItem) pipeline.Env {
	p := downloader.NewProviderWithConfig(cfg.Providers)
	env := pipeline.Env{
		Tools:    media.NewTools(cfg.FFmpegBin, cfg.FFprobeBin),
		Syncer:   syncer.NewSyncer(cfg.FFsubsyncBin),
		Style:    &cfg.Styling,
		Download: p.Fetch,
		Log:      func(f string, a ...any) { fmt.Printf("      "+f+"\n", a...) },
		Step:     func(i, n int, t string) { fmt.Printf("[%d/%d] %s...\n", i, n, t) },
	}
	if tx, ok := adp.(adapter.TrackExtractor); ok {
		env.ServerTrack = tx.ExtractTrack
	}
	env.ServerFetch = func(itemID string, idx int) ([]byte, error) {
		for _, it := range items {
			if it.ID != itemID {
				continue
			}
			for _, st := range it.Streams {
				if st.Index == idx && st.Type == "Subtitle" {
					return adp.FetchSubtitle(it, st)
				}
			}
		}
		return nil, fmt.Errorf("条目 %s 中没有字幕轨 #%d", itemID, idx)
	}
	return env
}

func appendReport(path string, rep *auto.Report) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		fmt.Printf("[-] 写报告失败: %v\n", err)
		return
	}
	defer f.Close()
	b, _ := json.Marshal(rep)
	f.Write(append(b, '\n'))
}
