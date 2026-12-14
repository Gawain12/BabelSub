package main

import (
	"fmt"

	"github.com/Gawain12/BabelSub/pkg/adapter"
	"github.com/Gawain12/BabelSub/pkg/config"
	"github.com/Gawain12/BabelSub/pkg/downloader"
	"github.com/Gawain12/BabelSub/pkg/media"
	"github.com/Gawain12/BabelSub/pkg/pipeline"
	"github.com/Gawain12/BabelSub/pkg/syncer"
)

// baseEnv holds the parts of a pipeline environment that come from config
// alone; the CLI and the web server add their own media-server hooks.
func baseEnv(cfg *config.Config) pipeline.Env {
	style := cfg.Styling
	return pipeline.Env{
		Tools:    media.NewTools(cfg.FFmpegBin, cfg.FFprobeBin),
		Syncer:   syncer.NewSyncer(cfg.FFsubsyncBin),
		Style:    &style,
		Download: downloader.NewProvider(cfg.Providers).Fetch,
	}
}

// fetchStream downloads subtitle stream idx of a library item.
func fetchStream(adp adapter.MediaServerAdapter, it adapter.MediaItem, idx int) ([]byte, error) {
	for _, st := range it.Streams {
		if st.Index == idx && st.Type == "Subtitle" {
			return adp.FetchSubtitle(it, st)
		}
	}
	return nil, fmt.Errorf("条目 %s 中没有字幕轨 #%d", it.ID, idx)
}

func cliEnv(cfg *config.Config, adp adapter.MediaServerAdapter, items []adapter.MediaItem) pipeline.Env {
	env := baseEnv(cfg)
	env.Log = func(f string, a ...any) { fmt.Printf("      "+f+"\n", a...) }
	env.Step = func(i, n int, t string) { fmt.Printf("[%d/%d] %s...\n", i, n, t) }
	if adp == nil {
		return env
	}
	if tx, ok := adp.(adapter.TrackExtractor); ok {
		env.ServerTrack = tx.ExtractTrack
	}
	env.ServerFetch = func(itemID string, idx int) ([]byte, error) {
		for _, it := range items {
			if it.ID == itemID {
				return fetchStream(adp, it, idx)
			}
		}
		return nil, fmt.Errorf("媒体库中没有条目 %s", itemID)
	}
	return env
}
