package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A parallel group runs on a copy of the fake at /i/<n>, and the fake serves its call record only at its root, one
// store for every copy: the planted rows read it there, for the copy the leg was told, so a leg never reads another
// leg's calls.
func TestTheFakesCallRecordIsReadAtItsRootForItsCopy(t *testing.T) {
	for in, want := range map[string][2]string{
		"https://fake.example/mcp":      {"https://fake.example", ""},
		"https://fake.example/mcp/":     {"https://fake.example", ""},
		"https://fake.example/i/2/mcp":  {"https://fake.example", "2"},
		"https://fake.example/i/3/mcp/": {"https://fake.example", "3"},
		"https://fake.example/i/3":      {"https://fake.example", "3"},
		"https://fake.example/i/x/mcp":  {"https://fake.example/i/x", ""},
		"https://fake.example":          {"https://fake.example", ""},
	} {
		if root, copy := fakeRoot(in); root != want[0] || copy != want[1] {
			t.Errorf("fakeRoot(%q) = %q, %q; want %q, %q", in, root, copy, want[0], want[1])
		}
	}
}

// vendorCalls itself reads the record at the fake's root, for this leg's copy only: a leg on copy 2 asks for
// ?copy=2, and a leg on the vendor's own address for ?copy= (its own calls, none of a copy's).
func TestVendorCallsAsksTheRootForItsOwnCopy(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path+"?"+r.URL.RawQuery)
		_, _ = io.WriteString(w, `{"calls":[]}`)
	}))
	defer srv.Close()
	for vendor, want := range map[string]string{srv.URL + "/i/2/mcp": "/fake/calls?copy=2", srv.URL + "/mcp": "/fake/calls?copy="} {
		asked = nil
		tt := &test{cfg: config{vendor: vendor, vendorToken: "token-for-the-test"}, hc: srv.Client()}
		if _, err := tt.vendorCalls(context.Background()); err != nil || len(asked) != 1 || asked[0] != want {
			t.Errorf("%s: asked %v (%v), want %s", vendor, asked, err, want)
		}
	}
}
