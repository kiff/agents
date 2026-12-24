package testaccount

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// fields reads a signature header: t, v3, with, d.
func fields(h string) map[string]string {
	m := map[string]string{}
	for _, f := range strings.Split(h, ",") {
		k, v, _ := strings.Cut(f, "=")
		m[k] = v
	}
	return m
}

// Each service checks what it received by itself: its own request's message,
// rebuilt from the request, with the other's hash as the header names it.
func TestAKeyAndItsCardGoUnderOneSignature(t *testing.T) {
	for _, status := range []string{"connected", "pending"} {
		device, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		approval, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		var called, sigs []string
		var planque, kiff *httptest.Server
		check := func(r *http.Request, header string, first ...string) {
			t.Helper()
			b, _ := io.ReadAll(r.Body)
			f := fields(r.Header.Get(header))
			own := hashOf(strings.Join(append(first, "acct", r.Method, r.URL.RequestURI(), hashOf(string(b)), f["t"]), "\n"))
			both := []string{own, strings.TrimPrefix(f["with"], "sha256:")}
			slices.Sort(both)
			sum := sha256.Sum256([]byte(strings.Join([]string{"kiff.requests.v1", "acct", f["t"], both[0], both[1]}, "\n")))
			sig, err := base64.StdEncoding.DecodeString(f["v3"])
			if err != nil || !ecdsa.VerifyASN1(&approval.PublicKey, sum[:], sig) {
				t.Errorf("%s %s: the signature doesn't cover the request as sent", r.Method, r.URL.Path)
			}
			called, sigs = append(called, r.URL.Path), append(sigs, f["v3"])
		}
		planque = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			check(r, "Planque-Device-Signature", "planque.request.v1", planque.URL)
			if r.Header.Get("Planque-Vendor-Key") != "rk_1" || fields(r.Header.Get("Planque-Device-Signature"))["d"] != "dev_1" {
				t.Error("the key or the device isn't sent")
			}
			_, _ = io.WriteString(w, `{"status":"`+status+`"}`)
		}))
		kiff = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			check(r, "KIFF-Device-Signature", "kiff.request.v1")
			if r.Header.Get("Authorization") != "Bearer s" {
				t.Error("the session isn't sent")
			}
			_, _ = io.WriteString(w, `{}`)
		}))
		p := NewPhone(device, planque.URL, "acct", planque.Client())
		p.ApprovalKey, p.VendorKey, p.Device = approval, "rk_1", "dev_1"
		got, err := p.GiveKeyWithCard(context.Background(), KIFFPhone(kiff.URL, "s", "acct", device, approval, kiff.Client()), Grant{ID: "g1", Digest: "d1", signs: "d1"}, "drf_1", map[string]any{"version": "v1"})
		planque.Close()
		kiff.Close()
		if err != nil || got != status {
			t.Fatalf("%s: got %q, %v", status, got, err)
		}
		want := []string{"/v1/accounts/acct/grants/g1/key", "/v1/me/agent-drafts/drf_1/confirm"}
		if status != "connected" {
			want = want[:1]
		}
		if !slices.Equal(called, want) || len(slices.Compact(sigs)) != 1 {
			t.Errorf("%s: called %v with %d signatures, want %v with one", status, called, len(slices.Compact(sigs)), want)
		}
	}
}

// The two hashes are signed in sorted order, so either service can rebuild the
// message knowing only its own and the other's.
func TestOneSignatureTakesItsRequestsInEitherOrder(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	low, high := strings.Repeat("0", 64), strings.Repeat("f", 64)
	sum := sha256.Sum256([]byte(strings.Join([]string{"kiff.requests.v1", "acct", "at", low, high}, "\n")))
	for _, pair := range [][2]string{{low, high}, {high, low}} {
		s, err := signTogether(key, "acct", "at", pair[0], pair[1])
		if err != nil {
			t.Fatal(err)
		}
		sig, _ := base64.StdEncoding.DecodeString(s)
		if !ecdsa.VerifyASN1(&key.PublicKey, sum[:], sig) {
			t.Errorf("signed %.4s then %.4s: not the sorted pair", pair[0], pair[1])
		}
	}
}
