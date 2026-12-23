package deps

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A repository whose host refuses connections (or no longer resolves, like the retired
// maven.pkg.jetbrains.space) must be skipped after the first failure instead of costing
// retries for every artifact, and must not hide artifacts that the other repositories have.
func TestFetcherSkipsUnreachableRepository(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadURL := "http://" + ln.Addr().String() + "/"
	ln.Close() // nothing listens there any more: connection refused

	var hits atomic.Int32
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if strings.Contains(r.URL.Path, "/missing/") {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("<project/>"))
	}))
	defer good.Close()

	f := &Fetcher{Repos: []string{deadURL, good.URL + "/"}, CacheDir: t.TempDir()}
	start := time.Now()
	for _, a := range []string{"a", "b", "c"} {
		c := Coord{"org.example", a, "1.0"}
		p, err := f.Get(c, a+"-1.0.pom")
		if err != nil {
			t.Fatalf("Get(%s): %v", a, err)
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("took %v; the unreachable repository was retried", d)
	}
	if !f.isDead(deadURL) {
		t.Errorf("unreachable repository not remembered")
	}
	// a file the reachable repository does not have is missing even though another
	// repository was skipped: the resolver is online
	if _, err := f.Get(Coord{"org.example", "missing", "1.0"}, "missing-1.0.pom"); err != errNotFound {
		t.Errorf("missing artifact: err = %v, want errNotFound", err)
	}
}

// When no repository can be reached at all the machine is probably offline: nothing may be
// recorded as missing, or the next (online) run would not download it.
func TestFetcherOfflineDoesNotMarkMissing(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadURL := "http://" + ln.Addr().String() + "/"
	ln.Close()
	dir := t.TempDir()
	f := &Fetcher{Repos: []string{deadURL}, CacheDir: dir}
	// an androidx group is only looked up in the configured repositories (no Google fallback)
	c := Coord{"androidx.example", "a", "1.0"}
	if _, err := f.Get(c, "a-1.0.pom"); err == nil || err == errNotFound {
		t.Fatalf("err = %v, want a network error", err)
	}
	if _, err := os.Stat(dir + "/androidx/example/a/1.0/a-1.0.pom.missing"); err == nil {
		t.Errorf("artifact marked missing while offline")
	}
}
