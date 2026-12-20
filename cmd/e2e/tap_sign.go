package main

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
)

// One signature over two requests, as the owner's app signs a combined step (kiff/tafs docs/secure-connection.md,
// kiff.requests.v1): each request's own message, exactly as its service checks it today, hashed; the two hashes
// sorted; one signature with the approval key over the account, the time and both. Each request goes with the same
// signature and the other's hash, and each service rebuilds only its own message.

// requestsMessage is the kiff.requests.v1 message over two request messages, signed at signedAt.
func requestsMessage(tenant, signedAt, a, b string) string {
	hashes := []string{sha256Hex(a), sha256Hex(b)}
	slices.Sort(hashes)
	return strings.Join([]string{"kiff.requests.v1", tenant, signedAt, hashes[0], hashes[1]}, "\n")
}

// signRequests is the two signature headers for requests whose messages are a and b, signed once at signedAt with
// key: each names the other's hash (with=sha256:…), in the services' v3 form.
func signRequests(key *ecdsa.PrivateKey, tenant, signedAt, a, b string) (forA, forB string, err error) {
	if a == b {
		return "", "", errors.New("two requests signed together must differ")
	}
	digest := sha256.Sum256([]byte(requestsMessage(tenant, signedAt, a, b)))
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return "", "", err
	}
	v3 := "t=" + signedAt + ",v3=" + base64.StdEncoding.EncodeToString(sig)
	return v3 + ",with=sha256:" + sha256Hex(b), v3 + ",with=sha256:" + sha256Hex(a), nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
