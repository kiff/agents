// Package kiffapitest stands in for whom KIFF lets ask: a test that answers for KIFF by hand answers whoever asks, and KIFF doesn't.
package kiffapitest

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The keys that the runtime asks KIFF with: Coach's own, and a taf's.
const (
	Setup = "setup"
	Agent = "agent"
)

// Route is one that the runtime asks with an agent's key, by KIFF's own list, and whose key asks it.
type Route struct {
	Route string   `json:"route"`
	Keys  []string `json:"keys"`
}

// Claim is asked with the draft's own secret and no key, so it's on no list of keys.
const Claim = "POST /v1/agent-drafts/{id}/claim"

// Routes is KIFF's list, read from the version of its contract that this module is built with: KIFF's tests ask each of them with
// that key. There's no copy here to add to, so a new route is in KIFF first.
func Routes(t testing.TB) []Route {
	t.Helper()
	dir, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/kiff/cloud/contract").Output()
	if err != nil {
		t.Fatalf("KIFF's contract: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(dir)), "testdata", "engine_routes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var routes []Route
	if err := json.Unmarshal(raw, &routes); err != nil || len(routes) == 0 {
		t.Fatalf("%d routes, %v", len(routes), err)
	}
	return routes
}

var part = regexp.MustCompile(`\{[^/]*\}`)

// Shape is a route with each part that varies as {}.
func Shape(route string) string { return part.ReplaceAllString(route, "{}") }

// Client asks as the runtime does with a key of that kind: what KIFF wouldn't let it ask is refused in KIFF's own words, and reaches
// no server of the test's.
func Client(t testing.TB, key string) *http.Client {
	t.Helper()
	open := []*regexp.Regexp{path(Claim)}
	for _, r := range Routes(t) {
		if slices.Contains(r.Keys, key) {
			open = append(open, path(r.Route))
		}
	}
	return &http.Client{Transport: only{open}}
}

func path(route string) *regexp.Regexp {
	return regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(Shape(route)), `\{\}`, `[^/]+`) + "$")
}

type only struct{ open []*regexp.Regexp }

func (o only) RoundTrip(r *http.Request) (*http.Response, error) {
	asked := r.Method + " " + r.URL.Path
	if slices.ContainsFunc(o.open, func(p *regexp.Regexp) bool { return p.MatchString(asked) }) {
		return http.DefaultTransport.RoundTrip(r)
	}
	return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{"Content-Type": {"application/json"}}, Request: r,
		Body: io.NopCloser(strings.NewReader(`{"error":"runtime_key_forbidden","message":"this key can't use this route"}`))}, nil
}
