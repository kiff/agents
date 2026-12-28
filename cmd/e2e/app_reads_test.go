package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// appServer answers an app's reads, and counts them and how many stood side by side.
type appServer struct {
	mu        sync.Mutex
	asked     map[string]int
	now, most int
	other     []string
	home      string
	down      string
}

func (s *appServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.asked[r.URL.Path]++
	if r.Method != http.MethodGet {
		s.other = append(s.other, r.Method+" "+r.URL.Path)
	}
	s.now++
	s.most = max(s.most, s.now)
	s.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	defer func() { s.mu.Lock(); s.now--; s.mu.Unlock() }()
	switch {
	case r.URL.Path == s.down:
		w.WriteHeader(http.StatusServiceUnavailable)
	case r.URL.Path == "/v1/home":
		fmt.Fprint(w, s.home)
	case r.URL.Path == connectApps:
		var b strings.Builder
		for i := range 20 {
			// Each logo twice, as an app that is connected stands in two lists.
			fmt.Fprintf(&b, `{"logo":"/v1/logos/%032x"},{"logo":"/v1/logos/%032x"},`, i, i)
		}
		fmt.Fprintf(w, `{"apps":[%s]}`, strings.TrimSuffix(b.String(), ","))
	default:
		fmt.Fprint(w, `{}`)
	}
}

func readsOf(t *testing.T, s *appServer) (string, error) {
	t.Helper()
	s.asked = map[string]int{}
	srv := httptest.NewServer(s)
	defer srv.Close()
	var out bytes.Buffer
	at := time.Date(2026, 12, 28, 12, 10, 0, 0, time.UTC)
	err := appReads(context.Background(), &client{Base: srv.URL, HTTP: srv.Client(), Auth: func(*http.Request, []byte) {}}, func() time.Time { return at }, &out)
	return out.String(), err
}

func TestAnAppsReadsAreMadeSideBySideAndTwice(t *testing.T) {
	s := &appServer{home: `{"tafs":[{"id":"taf-1"},{"id":"taf-2"}]}`}
	said, err := readsOf(t, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range append([]string{connectApps, "/v1/logos/" + strings.Repeat("0", 32)}, homeReads...) {
		p, _, _ = strings.Cut(p, "?")
		if s.asked[p] != 2 {
			t.Errorf("%s was read %d times, not twice", p, s.asked[p])
		}
	}
	if s.most != logosAtOnce {
		t.Errorf("%d reads stood side by side at most, not %d", s.most, logosAtOnce)
	}
	if len(s.other) > 0 {
		t.Errorf("more than reads: %v", s.other)
	}
	for _, want := range []string{"round 1, from 12:10:00 UTC", "round 2, to 12:10:00 UTC", "Home lists 2 tafs", "logos: 20 named, 0 not given"} {
		if !strings.Contains(said, want) {
			t.Errorf("not said: %q\n%s", want, said)
		}
	}
	for _, id := range []string{"taf-1", strings.Repeat("0", 32)} {
		if strings.Contains(said, id) {
			t.Errorf("the log is public, and holds %q", id)
		}
	}
}

func TestAReadThatDoesntComeBackIsNoFigure(t *testing.T) {
	said, err := readsOf(t, &appServer{home: `{"tafs":[]}`, down: "/v1/brief"})
	if err == nil || !strings.Contains(said, "not read: /v1/brief: status 503") {
		t.Fatalf("a read that failed passed: %v\n%s", err, said)
	}
	if !strings.Contains(said, "Home lists 0 tafs") {
		t.Errorf("an account with no taf isn't said:\n%s", said)
	}
	if said, err = readsOf(t, &appServer{home: `{"tafs":null}`}); err != nil || !strings.Contains(said, "couldn't be read") || strings.Contains(said, "Home lists 0") {
		t.Errorf("a Home whose list is null is told as an account with none: %v\n%s", err, said)
	}
}
