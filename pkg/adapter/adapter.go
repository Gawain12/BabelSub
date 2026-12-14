package adapter

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Gawain12/BabelSub/pkg/lang"
)

type MediaStream struct {
	Index        int    `json:"index"`
	Type         string `json:"type"` // "Audio", "Subtitle", "Video"
	Language     string `json:"language"`
	DisplayTitle string `json:"display_title"`
	Codec        string `json:"codec"`
	IsExternal   bool   `json:"is_external"`
	Path         string `json:"path,omitempty"`
	Key          string `json:"key,omitempty"` // server-specific stream key (Plex)
}

type MediaItem struct {
	ID            string        `json:"id"`
	Name          string        `json:"name"`
	OriginalTitle string        `json:"original_title,omitempty"`
	Year          int           `json:"year,omitempty"`
	Path          string        `json:"path"`
	ServerType    string        `json:"server_type"` // emby, jellyfin, plex
	Streams       []MediaStream `json:"streams"`
	HasBilingual  bool          `json:"has_bilingual"`
	TargetAudio   string        `json:"target_audio,omitempty"`
	MatchedBy     string        `json:"matched_by,omitempty"` // "audio" | "title" | "filename" | "country"
	Countries     []string      `json:"countries,omitempty"`
	DateCreated   string        `json:"date_created,omitempty"`
	RuntimeSec    int           `json:"runtime_sec,omitempty"`
	Container     string        `json:"container,omitempty"`
	MediaSourceID string        `json:"media_source_id,omitempty"`
	// MediaURL is the direct playable location of the underlying file when the
	// server exposes one (e.g. the target URL of a .strm file). It lets ffprobe
	// read container headers without going through the media server.
	MediaURL  string `json:"media_url,omitempty"`
	HasPoster bool   `json:"has_poster"`
	// External database IDs used for exact subtitle lookups.
	TMDB string `json:"tmdb,omitempty"`
	IMDB string `json:"imdb,omitempty"`
}

type MediaServerAdapter interface {
	Ping() error
	// ListMovies returns all movies; when targetAudioLang is non-empty only movies
	// whose audio track or production country matches are returned.
	ListMovies(targetAudioLang, nativeLang string) ([]MediaItem, error)
	RefreshItem(itemID string) error
	// FetchSubtitle downloads a subtitle stream (embedded or external) converted
	// to SRT by the media server itself, so no direct file access is needed.
	FetchSubtitle(item MediaItem, stream MediaStream) ([]byte, error)
	// FetchPoster returns the primary image of an item.
	FetchPoster(itemID string, maxHeight int) (*http.Response, error)
}

// TrackExtractor is implemented by servers that can extract an embedded
// subtitle track themselves. For remote (.strm / cloud) videos this is far
// faster than reading the whole file over the user's own connection.
type TrackExtractor interface {
	ExtractTrack(ctx context.Context, itemID string, index int) ([]byte, error)
}

func readAllLimited(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, 32<<20))
}

func knownLang(code string) bool {
	c := strings.ToLower(strings.TrimSpace(code))
	return c != "" && c != "und" && c != "unknown" && c != "mul" && c != "zxx"
}

// resolveLanguage fills TargetAudio/MatchedBy and reports whether the item
// passes the language filter. Real audio stream languages are authoritative;
// only items without them (e.g. unprobed .strm files) fall back to lang.Infer.
func resolveLanguage(mi *MediaItem, target string, audioMatch, hasAudioLang bool, firstAudio string) bool {
	if hasAudioLang {
		if target == "" {
			mi.TargetAudio, mi.MatchedBy = firstAudio, "audio"
			return true
		}
		if audioMatch {
			mi.MatchedBy = "audio"
		}
		return audioMatch
	}
	code, by := lang.Infer(mi.OriginalTitle, mi.Path, mi.Countries)
	// Wikidata's original language (prefetched for the library) corrects
	// guesses from the title or production country.
	if known := lang.CachedOriginal(mi.TMDB, mi.IMDB); len(known) > 0 {
		var agree bool
		if code, agree = lang.Reconcile(known, code, mi.OriginalTitle, mi.Countries); agree {
			by += "+wikidata"
		} else {
			by = "wikidata"
		}
	}
	if target != "" && !lang.Matches(code, target) {
		return false
	}
	mi.TargetAudio, mi.MatchedBy = code, by
	return true
}

type pendingItem struct {
	mi                       MediaItem
	audioMatch, hasAudioLang bool
	firstAudio               string
}

// finishItems resolves languages once the whole library is known, so the
// Wikidata lookup for items without audio language tags is one batch.
func finishItems(ctx context.Context, pending []pendingItem, target string) []MediaItem {
	var ids []lang.FilmID
	for _, p := range pending {
		if !p.hasAudioLang {
			ids = append(ids, lang.FilmID{TMDB: p.mi.TMDB, IMDB: p.mi.IMDB})
		}
	}
	if len(ids) > 0 {
		pctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		lang.PrefetchOriginal(pctx, ids)
		cancel()
	}
	var out []MediaItem
	for _, p := range pending {
		mi := p.mi
		if resolveLanguage(&mi, target, p.audioMatch, p.hasAudioLang, p.firstAudio) {
			out = append(out, mi)
		}
	}
	return out
}
