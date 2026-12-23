package main

import (
	"github.com/kiff/agents/cmd/internal/testaccount"

	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The nightly log is public: neither the account nor the vendor's address
// may reach it, whole or as a bare host.
func TestTheLogHidesTheAccountAndTheVendor(t *testing.T) {
	var b bytes.Buffer
	out := &redacting{w: &b}
	out.hide("https://abc123.lambda-url.example/mcp", "<the vendor>/mcp")
	out.hide("abc123.lambda-url.example", "<the vendor>")
	out.hide("t_0123456789", "<the account>")
	fmt.Fprintln(out, "server https://abc123.lambda-url.example/mcp, sign in at abc123.lambda-url.example, account t_0123456789")
	if got, want := b.String(), "server <the vendor>/mcp, sign in at <the vendor>, account <the account>\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// In CI the runner masks each value too, and only the steps are written.
func TestInCIOnlyTheStepsAreWrittenAndEveryIdIsMasked(t *testing.T) {
	var b bytes.Buffer
	out := &redacting{w: &b, ci: true}
	out.hide("grt_abc", "<a grant>")
	tt := &test{out: out, cfg: config{log: out}}
	tt.logf("grant %s approved", "grt_abc")
	fmt.Fprintln(out, "FAIL: the grant grt_abc: 409")
	if got, want := b.String(), "::add-mask::grt_abc\nFAIL: the grant <a grant>: 409\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// The phone signs planque's requests as a KIFF device (d=), as the tafs app
// does, so planque can drop the key-enrolled path (kiff/planque#12).
func TestThePhoneSignsAsItsKIFFDevice(t *testing.T) {
	if h := testaccount.SignatureHeader("2026-10-20T09:00:00Z", []byte("sig"), "dev_1"); !strings.HasSuffix(h, ",d=dev_1") || !strings.HasPrefix(h, "t=2026-10-20T09:00:00Z,v1=") {
		t.Fatalf("header = %q", h)
	}
	if h := testaccount.SignatureHeader("2026-10-20T09:00:00Z", []byte("sig"), ""); strings.Contains(h, "d=") {
		t.Fatalf("header without a device = %q", h)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/me/devices" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"devices":[{"id":"dev_other","this_device":false},{"id":"dev_phone","this_device":true}]}`))
	}))
	defer srv.Close()
	got, err := testaccount.ThisDevice(context.Background(), &client{Base: srv.URL, HTTP: srv.Client(), Auth: func(*http.Request, []byte) {}})
	if err != nil || got != "dev_phone" {
		t.Fatalf("thisDevice = %q, %v", got, err)
	}
	none := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"devices":[{"id":"dev_other","this_device":false}]}`))
	}))
	defer none.Close()
	if _, err := testaccount.ThisDevice(context.Background(), &client{Base: none.URL, HTTP: none.Client(), Auth: func(*http.Request, []byte) {}}); err == nil {
		t.Fatal("a session with no device of its own passed")
	}
}

// Archiving a taf is a signed setup call from the phone's session
// (kiff/agents#78); revoking a Card isn't signed.
func TestArchivingATafIsSigned(t *testing.T) {
	for _, c := range []struct {
		method, path string
		signed       bool
	}{
		{http.MethodPost, "/v1/me/agents/taf-x7k3/archive", true},
		{http.MethodPost, "/v1/me/agent-drafts/drf_1/confirm", true},
		{http.MethodPost, "/v1/me/mandates/m_1/revoke", false},
		{http.MethodGet, "/v1/me/agents/taf-x7k3/archive", false},
		{http.MethodPost, "/v1/agents/taf-x7k3/grants", true},
		{http.MethodDelete, "/v1/agents/taf-x7k3/grants", true},
		{http.MethodGet, "/v1/agents/taf-x7k3/grants", false},
	} {
		if got := testaccount.SignedPath(c.method, c.path); got != c.signed {
			t.Errorf("%s %s: signed %v, want %v", c.method, c.path, got, c.signed)
		}
	}
}

// An account's grants list grows with every run: a list over a megabyte is
// read whole, so a grant at its end is found, and one cut short or not
// JSON is an error, never an empty list (kiff/tafs#214).
func TestPhoneReadsALongGrantsList(t *testing.T) {
	var gs []string
	for i := range 3000 {
		gs = append(gs, fmt.Sprintf(`{"id":"grt_%04d","status":"disconnected","text":"%s"}`, i, strings.Repeat("x", 400)))
	}
	list := `{"grants":[` + strings.Join(gs, ",") + `]}`
	body := list
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer srv.Close()
	p := &phone{Planque: &client{Base: srv.URL, HTTP: srv.Client()}, Tenant: "t1"}
	if len(list) < 1<<20 {
		t.Fatalf("the list is only %d bytes", len(list))
	}
	if g, err := p.Grant(context.Background(), "grt_2999"); err != nil || g.ID != "grt_2999" {
		t.Fatalf("the last grant of a long list: %+v %v", g, err)
	}
	body = list[:len(list)/2]
	if _, err := p.Grants(context.Background()); err == nil {
		t.Fatal("a list cut short read as a list")
	}
}
