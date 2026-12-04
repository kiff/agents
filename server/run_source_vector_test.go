package server_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/kiff/agents/server"
)

// runSourceVector is testdata/agents-run-source.json: the run start's rule
// for an event source and its dedup key, as tafs cloud keeps it
// (vectors/agents-run-source.json there, byte for byte) to make every
// source it sends. A change to the rule here changes that file, and fails
// this test until both say the same.
type runSourceVector struct {
	MaxSource   int    `json:"max_source"`
	SourceChars string `json:"source_chars"`
	MaxDedupKey int    `json:"max_dedup_key"`
	Sources     struct {
		Valid   []string `json:"valid"`
		Invalid []string `json:"invalid"`
	} `json:"sources"`
}

// runSourceVectorSHA256 pins the copy: a change to it is a change to tafs
// cloud's file, made in both.
const runSourceVectorSHA256 = "20de818c1e03c5c657f3d32e009535f18ee75f504b1185e3bb6c42d06537e7ae"

func readRunSourceVector(t *testing.T) runSourceVector {
	t.Helper()
	raw, err := os.ReadFile("testdata/agents-run-source.json")
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != runSourceVectorSHA256 {
		t.Fatalf("testdata/agents-run-source.json is sha256 %x, not the pinned copy of tafs cloud's", sum)
	}
	var v runSourceVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The run start takes exactly the sources and keys tafs cloud's copy of the
// rule says: each valid source with a key starts a run, each invalid one,
// a source with no key, or a key past the limit is 400, and every ASCII
// character is a source's on its own exactly when the vector lists it.
func TestTheRunStartIsTafsCloudsRunSourceRule(t *testing.T) {
	v := readRunSourceVector(t)
	if v.MaxSource != server.MaxEventSource || v.MaxDedupKey != server.MaxEventKey {
		t.Fatalf("the vector says source %d, key %d; the server %d, %d", v.MaxSource, v.MaxDedupKey, server.MaxEventSource, server.MaxEventKey)
	}
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	n := 0
	start := func(source, key string) (int, map[string]any) {
		n++
		b := map[string]any{"input": "x", "background": true}
		if key != "" {
			b["dedup_key"] = key
		}
		if source != "" {
			b["source"] = source
		}
		return f.do("t1", "POST", "/agents/payouts/runs?as=service", b)
	}
	key := func() string { return fmt.Sprintf("vector-%d", n) }
	for _, s := range v.Sources.Valid {
		code, got := start(s, key())
		f.want(202, code, got, fmt.Sprintf("valid source %q", s))
	}
	for _, s := range v.Sources.Invalid {
		if s == "" {
			continue // no source at all is a run with none, not a bad one
		}
		code, got := start(s, key())
		f.want(400, code, got, fmt.Sprintf("invalid source %q", s))
	}
	code, got := start(v.Sources.Valid[0], "")
	f.want(400, code, got, "a source with no dedup_key")
	code, got = start("api", strings.Repeat("k", v.MaxDedupKey))
	f.want(202, code, got, "a key at the limit")
	code, got = start("api", strings.Repeat("k", v.MaxDedupKey+1))
	f.want(400, code, got, "a key past the limit")
	for c := 1; c < 128; c++ {
		s := string(rune(c))
		code, got := start(s, key())
		want := 400
		if strings.ContainsRune(v.SourceChars, rune(c)) {
			want = 202
		}
		f.want(want, code, got, fmt.Sprintf("the source %q", s))
	}
}
