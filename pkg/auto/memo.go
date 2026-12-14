package auto

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Extractions that timed out on the media server are remembered for a while
// so later runs try other sources first instead of waiting again.
const slowMemoTTL = 7 * 24 * time.Hour

var memoMu sync.Mutex

func memoPath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "babelsub", "slow_tracks.json")
}

func loadMemo() map[string]time.Time {
	m := map[string]time.Time{}
	if p := memoPath(); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			json.Unmarshal(b, &m)
		}
	}
	return m
}

func memoKey(itemID string, track int) string { return fmt.Sprintf("%s#%d", itemID, track) }

// knownSlow reports whether extracting this track recently failed slowly.
func knownSlow(itemID string, track int) bool {
	memoMu.Lock()
	defer memoMu.Unlock()
	t, ok := loadMemo()[memoKey(itemID, track)]
	return ok && time.Since(t) < slowMemoTTL
}

// rememberSlow records (failed=true) or clears a track's slow failure.
func rememberSlow(itemID string, track int, failed bool) {
	p := memoPath()
	if p == "" {
		return
	}
	memoMu.Lock()
	defer memoMu.Unlock()
	m := loadMemo()
	k := memoKey(itemID, track)
	if failed {
		m[k] = time.Now()
	} else if _, ok := m[k]; !ok {
		return
	} else {
		delete(m, k)
	}
	for key, t := range m {
		if time.Since(t) > slowMemoTTL {
			delete(m, key)
		}
	}
	os.MkdirAll(filepath.Dir(p), 0755)
	b, _ := json.Marshal(m)
	os.WriteFile(p, b, 0644)
}
