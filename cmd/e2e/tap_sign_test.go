package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

// One signature covers both requests: each header carries it and the other's hash, and a service that rebuilds its
// own message and takes the other's hash from with= verifies it, in either order.
func TestTwoRequestsAreSignedOnceAsTheAppSignsThem(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	planque := "planque.request.v1\nhttps://planque.test\nt1\nPOST\n/v1/grants/g1/approve\nabc\n2026-12-20T09:00:00Z"
	kiff := "kiff.request.v1\nt1\nPOST\n/v1/me/agent-drafts/d1/confirm\ndef\n2026-12-20T09:00:00Z"
	forP, forK, err := signRequests(key, "t1", "2026-12-20T09:00:00Z", planque, kiff)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(forP, ",with=sha256:"+sha256Hex(kiff)) || !strings.HasSuffix(forK, ",with=sha256:"+sha256Hex(planque)) {
		t.Fatalf("each header names the other's hash: %s / %s", forP, forK)
	}
	verify := func(header, own, other string) bool {
		sig := strings.TrimPrefix(strings.Split(strings.Split(header, ",v3=")[1], ",with=")[0], "")
		raw, err := base64.StdEncoding.DecodeString(sig)
		if err != nil {
			return false
		}
		digest := sha256.Sum256([]byte(requestsMessage("t1", "2026-12-20T09:00:00Z", own, other)))
		return ecdsa.VerifyASN1(&key.PublicKey, digest[:], raw)
	}
	if !verify(forP, planque, kiff) || !verify(forK, kiff, planque) {
		t.Error("a service rebuilding its own message doesn't verify the one signature")
	}
	if requestsMessage("t1", "x", planque, kiff) != requestsMessage("t1", "x", kiff, planque) {
		t.Error("the message depends on which request comes first")
	}
	if _, _, err := signRequests(key, "t1", "x", kiff, kiff); err == nil {
		t.Error("one request signed with itself")
	}
}
