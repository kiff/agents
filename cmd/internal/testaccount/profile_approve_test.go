package testaccount

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// planque takes a grant with a profile only with KIFF's words for it, which
// the test phone doesn't read: it approves none, and sends its digest alone
// for a grant that has no profile.
func TestAGrantWithAProfileIsNotApproved(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"connected"}`)
	}))
	defer srv.Close()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p := NewPhone(key, srv.URL, "tnt", srv.Client())
	withProfile := Grant{ID: "grt_buy", Digest: "d1", signs: "d1"}
	withProfile.Request.Profile = json.RawMessage(`{"v":"kiff.profile.v1","operations":[]}`)
	if _, _, err := p.ApproveSeen(context.Background(), withProfile); err == nil || !strings.Contains(err.Error(), "reads no KIFF words") || len(bodies) != 0 {
		t.Fatalf("a profile: %v, sent %v", err, bodies)
	}
	if _, _, err := p.ApproveSeen(context.Background(), Grant{ID: "grt_read", Digest: "d2", signs: "d2"}); err != nil || len(bodies) != 1 || strings.TrimSpace(bodies[0]) != `{"digest":"d2"}` {
		t.Fatalf("no profile: %v, sent %v", err, bodies)
	}
}
