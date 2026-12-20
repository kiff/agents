package testaccount

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Bench task 16 (run 50655374802): the purchase grant carried a profile, and the harness approved it with its digest
// alone, so planque answered 409 ("approve the profile and KIFF's words on the phone first") and nothing from the shop
// ran. A grant with a profile is approved as the phone approves it, with KIFF's words' digests beside the grant's; a
// phone that can't read the words approves nothing; a grant with no profile is approved as before.
func TestAGrantWithAProfileIsApprovedWithKIFFsWords(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		mu.Lock()
		bodies = append(bodies, m)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"connected"}`)
	}))
	defer srv.Close()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p := NewPhone(key, srv.URL, "tnt", srv.Client())
	ctx := context.Background()
	withProfile := Grant{ID: "grt_buy", Digest: "d1"}
	withProfile.Request.Profile = json.RawMessage(`{"v":"kiff.profile.v1","operations":[]}`)
	plain := Grant{ID: "grt_read", Digest: "d2"}

	if _, _, err := p.ApproveSeen(ctx, withProfile); err == nil || !strings.Contains(err.Error(), "reads no KIFF words") || len(bodies) != 0 {
		t.Fatalf("no words to approve with: %v, sent %v", err, bodies)
	}
	p.Words = func(_ context.Context, profile json.RawMessage) (ProfileDigests, error) {
		if string(profile) != string(withProfile.Request.Profile) {
			return ProfileDigests{}, errors.New("another profile")
		}
		return ProfileDigests{ProfileSHA256: "aa", WordsSHA256: "bb"}, nil
	}
	if _, _, err := p.ApproveSeen(ctx, withProfile); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.ApproveSeen(ctx, plain); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 {
		t.Fatalf("approvals sent: %v", bodies)
	}
	if got, _ := json.Marshal(bodies[0]); string(got) != `{"digest":"d1","kiff_profile":{"profile_sha256":"aa","words_sha256":"bb"}}` {
		t.Fatalf("with a profile: %s", got)
	}
	if got, _ := json.Marshal(bodies[1]); string(got) != `{"digest":"d2"}` {
		t.Fatalf("with none: %s", got)
	}
	p.Words = func(context.Context, json.RawMessage) (ProfileDigests, error) {
		return ProfileDigests{}, errors.New("words' digest isn't the words")
	}
	if _, _, err := p.ApproveSeen(ctx, withProfile); err == nil || len(bodies) != 2 {
		t.Fatalf("words that don't check: %v, sent %d", err, len(bodies))
	}
}
