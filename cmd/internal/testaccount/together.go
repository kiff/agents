package testaccount

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// GiveKeyWithCard gives a connection its key and confirms the taf's Card under
// one signature of the approval key, as the app does behind one fingerprint
// (kiff.requests.v1, kiff/tafs docs/secure-connection.md): the message holds
// the hash of each request's own message, and each request carries the other's.
// The key goes first, and the Card is never confirmed for one that didn't
// connect: then status says where the connection stands, with no error.
func (p *Phone) GiveKeyWithCard(ctx context.Context, kiff *Client, g Grant, draft string, confirm map[string]any) (status string, err error) {
	if p.ApprovalKey == nil {
		return "", errors.New("one signature for a key and its Card needs the phone's approval key")
	}
	if p.VendorKey == "" {
		return "", errors.New("an API-key grant needs the test vendor's key")
	}
	if err := g.Signable(); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(p.VendorKey))
	key := map[string]string{"digest": g.Digest, "key_sha256": hex.EncodeToString(sum[:])}
	keyPath := p.AccountPath() + "/grants/" + url.PathEscape(g.ID) + "/key"
	cardPath := "/v1/me/agent-drafts/" + url.PathEscape(draft) + "/confirm"
	keyBody, err := json.Marshal(key)
	if err != nil {
		return "", err
	}
	cardBody, err := json.Marshal(confirm)
	if err != nil {
		return "", err
	}
	at := time.Now().UTC().Format(time.RFC3339)
	keyHash := hashOf(strings.Join([]string{"planque.request.v1", p.Planque.Base, p.Tenant, http.MethodPost, keyPath, hashOf(string(keyBody)), at}, "\n"))
	cardHash := hashOf(strings.Join([]string{"kiff.request.v1", p.Tenant, http.MethodPost, cardPath, hashOf(string(cardBody)), at}, "\n"))
	sig, err := signTogether(p.ApprovalKey, p.Tenant, at, keyHash, cardHash)
	if err != nil {
		return "", err
	}

	device := ""
	if p.Device != "" {
		device = ",d=" + p.Device
	}
	a, err := signedAs(p.Planque, "Planque-Device-Signature", "t="+at+",v3="+sig+",with=sha256:"+cardHash+device).
		DoWith(ctx, http.MethodPost, keyPath, key, http.Header{"Planque-Vendor-Key": {p.VendorKey}})
	if err != nil {
		return "", err
	}
	if err := a.Err(); err != nil {
		return "", fmt.Errorf("key: %w", err)
	}
	if status, _ = a.Body["status"].(string); status != "connected" {
		return status, nil
	}
	c, err := signedAs(kiff, "KIFF-Device-Signature", "t="+at+",v3="+sig+",with=sha256:"+keyHash).
		Do(ctx, http.MethodPost, cardPath, confirm)
	if err != nil {
		return status, err
	}
	if err := c.Err(); err != nil {
		return status, fmt.Errorf("the Card: %w", err)
	}
	return status, nil
}

// signTogether is one signature over two requests, by the hashes of their messages.
func signTogether(key *ecdsa.PrivateKey, tenant, at, one, other string) (string, error) {
	both := []string{one, other}
	slices.Sort(both)
	digest := sha256.Sum256([]byte(strings.Join([]string{"kiff.requests.v1", tenant, at, both[0], both[1]}, "\n")))
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	return base64.StdEncoding.EncodeToString(sig), err
}

// signedAs is c with its signature header replaced by one made beforehand.
func signedAs(c *Client, header, value string) *Client {
	with := *c
	with.Auth = func(req *http.Request, body []byte) {
		if c.Auth != nil {
			c.Auth(req, body)
		}
		req.Header.Set(header, value)
	}
	return &with
}

func hashOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
