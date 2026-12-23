package kdoc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Azedevco/KotlineLSP/internal/deps"
)

// indexVersion invalidates cached indexes when the extractor changes.
const indexVersion = "1"

// maxLoaded bounds the number of indexes held in memory.
const maxLoaded = 12

type entry struct {
	done chan struct{} // closed when ix is final
	ix   *Index        // nil when the jar has no sources
}

// Store resolves documentation for library jars. Indexes are built from "-sources.jar"
// artifacts (downloaded on demand), cached under <cache>/kdoc, and loaded lazily.
type Store struct {
	Dir     string // cache directory for indexes
	Offline bool
	Log     func(string, ...any)

	// Sources overrides how the sources jar of a library jar is obtained (tests). It returns
	// "" when there are none.
	Sources func(jar string) (string, error)

	mu      sync.Mutex
	entries map[string]*entry
	order   []string
}

// NewStore returns a store caching under <deps cache>/kdoc.
func NewStore(offline bool, logf func(string, ...any)) *Store {
	return &Store{Dir: filepath.Join(deps.CacheDir(), "kdoc"), Offline: offline, Log: logf}
}

func (s *Store) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log(format, args...)
	}
}

func (s *Store) sources(jar string) (string, error) {
	if s.Sources != nil {
		return s.Sources(jar)
	}
	p, found, err := deps.FetchSources(jar, s.Offline, nil)
	if err == nil && !found && s.Offline {
		return "", errUnknown // offline: absence of the file proves nothing
	}
	return p, err
}

var errUnknown = errors.New("not available offline")

func (s *Store) cacheFile(jar string) string {
	h := sha256.Sum256([]byte(indexVersion + "\x00" + jar))
	base := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(jar), ".jar"), ".classes")
	return filepath.Join(s.Dir, base+"-"+hex.EncodeToString(h[:])[:10]+".json")
}

// get returns the entry for jar, starting a background build if needed.
func (s *Store) get(jar string) *entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[jar]; ok {
		return e
	}
	if s.entries == nil {
		s.entries = map[string]*entry{}
	}
	e := &entry{done: make(chan struct{})}
	s.entries[jar] = e
	s.order = append(s.order, jar)
	for len(s.order) > maxLoaded {
		// evict the oldest finished entry
		evicted := false
		for i, k := range s.order {
			select {
			case <-s.entries[k].done:
				delete(s.entries, k)
				s.order = append(s.order[:i], s.order[i+1:]...)
				evicted = true
			default:
			}
			if evicted {
				break
			}
		}
		if !evicted {
			break
		}
	}
	go func() {
		defer close(e.done)
		e.ix = s.build(jar)
	}()
	return e
}

// build loads the cached index of jar or creates it from its sources jar.
func (s *Store) build(jar string) *Index {
	cache := s.cacheFile(jar)
	if data, err := os.ReadFile(cache); err == nil {
		ix := &Index{}
		if json.Unmarshal(data, ix) == nil {
			if ix.Len() == 0 {
				return nil
			}
			return ix
		}
	}
	src, err := s.sources(jar)
	if err != nil {
		if err != errUnknown {
			s.logf("sources %s: %v", filepath.Base(jar), err)
		}
		return nil // transient: not cached, retried next session
	}
	ix := newIndex()
	if src != "" {
		start := time.Now()
		got, err := ExtractJar(src)
		if err != nil {
			s.logf("sources %s: %v", filepath.Base(src), err)
		} else {
			ix = got
			s.logf("docs: %s: %d declarations in %.1fs", filepath.Base(src), ix.Len(), time.Since(start).Seconds())
		}
	}
	// remember the result, including "no docs", so nothing is fetched or parsed again
	if data, err := json.Marshal(ix); err == nil {
		os.MkdirAll(s.Dir, 0o755)
		tmp := cache + fmt.Sprintf(".%d.tmp", os.Getpid())
		if os.WriteFile(tmp, data, 0o644) == nil {
			os.Rename(tmp, cache)
		}
	}
	if ix.Len() == 0 {
		return nil
	}
	return ix
}

// Index returns the documentation index of jar, waiting up to wait for it to be built.
// It returns nil when there is none (yet).
func (s *Store) Index(jar string, wait time.Duration) *Index {
	e := s.get(jar)
	select {
	case <-e.done:
		return e.ix
	default:
	}
	if wait <= 0 {
		return nil
	}
	select {
	case <-e.done:
		return e.ix
	case <-time.After(wait):
		return nil
	}
}

// Prefetch builds the indexes of jars in the background with limited parallelism, which also
// downloads their sources. It returns immediately.
func (s *Store) Prefetch(jars []string) {
	go func() {
		workers := runtime.NumCPU() / 2
		if workers < 1 {
			workers = 1
		}
		if workers > 3 {
			workers = 3
		}
		sem := make(chan struct{}, workers)
		var wg sync.WaitGroup
		for _, jar := range jars {
			if _, ok := deps.CoordOfJar(jar); !ok && s.Sources == nil {
				continue
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(jar string) {
				defer wg.Done()
				defer func() { <-sem }()
				e := s.get(jar)
				<-e.done
			}(jar)
		}
		wg.Wait()
	}()
}
