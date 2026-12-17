package testaccount

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// The test phone's approval key (E2E_APPROVAL_KEY): a second P-256 key,
// registered once as its KIFF session's approval key, as the tafs app's
// approval key is (POST /v1/me/device/approval-key, signed by the device
// key). From then on KIFF holds the session to it: a route that grants
// authority counts only with the approval key's signature, and every other
// signed route only with the device key's (kiff/cloud auth.HeldToApprovalKey).
// So the test signs each KIFF route with the one key KIFF takes there, from a
// list pinned to KIFF's own, and never tries the other key: a refusal for the
// key stops the run with the route named.

// ApprovalRules are KIFF's signed routes that take the approval key, as kiff/cloud
// api/internal/auth/policy.go has them at 8bdd1ae: PhoneApprovalRules (the approval
// key only, once the session holds one), PhoneApprovalByBodyRules and
// PhoneApprovalSoonRules (the device key or an approval; the approval key is what a
// body that grants authority needs). Read KIFF's lists again when KIFF changes them:
// a route left off here is signed with the device key and refused, and the run stops
// naming it.
var ApprovalRules = []string{
	"POST /v1/me/did-this-happen/{proposal}",
	"POST /v1/me/mandates",
	"POST /v1/me/mandates/{id}/extra-room",
	"POST /v1/me/agent-drafts/{id}/confirm",
	"POST /v1/agents/{id}/resume",
	"POST /v1/resume",
	"POST /v1/agents/{id}/grants",
	"POST /v1/me/window",
	"POST /v1/me/pairings",
	"POST /v1/me/passkeys",
	"DELETE /v1/me/passkeys/{id}",
	"POST /v1/me/asks/{id}/decline",
	"POST /v1/me/devices/{id}/lift-ask-pause",
	// PhoneApprovalByBodyRules.
	"POST /v1/me/agent-drafts",
	// PhoneApprovalSoonRules.
	"PUT /v1/groups/{id}/members/{subject}",
}

// ApprovalKeyPath is where a phone's session registers its approval key,
// signed by its device key.
const ApprovalKeyPath = "/v1/me/device/approval-key"

// ApprovalRoute reports whether KIFF takes method path only with the approval
// key from a session that holds one (ApprovalRules).
func ApprovalRoute(method, path string) bool {
	for _, rule := range ApprovalRules {
		m, pattern, _ := strings.Cut(rule, " ")
		if m == method && routeMatches(pattern, path) {
			return true
		}
	}
	return false
}

// routeMatches matches path against a ServeMux pattern whose {name} segments
// each stand for one non-empty segment.
func routeMatches(pattern, path string) bool {
	ps, xs := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(ps) != len(xs) {
		return false
	}
	for i, p := range ps {
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
			if xs[i] == "" {
				return false
			}
			continue
		}
		if p != xs[i] {
			return false
		}
	}
	return true
}

// KeyRefused is KIFF refusing a signed call for its key (approval_key_required
// or critical_key_required): the route's list here and KIFF's differ, or the
// session isn't what the test thinks. The run stops with it; the call is never
// signed again with the other key.
type KeyRefused struct {
	Method, Path, Code string
}

func (e *KeyRefused) Error() string {
	return fmt.Sprintf("KIFF refused %s %s for its key (%s): the test signs each route with the one key KIFF takes there "+
		"(testaccount.ApprovalRules, pinned to kiff/cloud 8bdd1ae), so its list and KIFF's differ; the run stops here, with nothing signed again",
		e.Method, e.Path, e.Code)
}

// keyRefusal is a's refusal for the key, or nil.
func keyRefusal(method, path string, a Answer) error {
	if a.Status != http.StatusForbidden {
		return nil
	}
	code, _ := a.Body["error"].(string)
	if code != "approval_key_required" && code != "critical_key_required" {
		return nil
	}
	return &KeyRefused{Method: method, Path: path, Code: code}
}

// KeyFingerprint is KIFF's short name for a public key (auth.DeviceKeyFingerprint):
// the first eight bytes of the SHA-256 of its SPKI DER, in four groups.
func KeyFingerprint(pub *ecdsa.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(der)
	h := hex.EncodeToString(sum[:8])
	return h[0:4] + " " + h[4:8] + " " + h[8:12] + " " + h[12:16], nil
}

// ParseApprovalKey reads E2E_APPROVAL_KEY (base64 PKCS#8 P-256), nil when it's
// unset, and refuses the phone key itself: KIFF takes a second key only.
func ParseApprovalKey(b64 string, phone *ecdsa.PrivateKey) (*ecdsa.PrivateKey, error) {
	if strings.TrimSpace(b64) == "" {
		return nil, nil
	}
	k, err := ParsePhone(b64)
	if err != nil {
		return nil, errors.New("E2E_APPROVAL_KEY is base64 PKCS#8 P-256")
	}
	if phone != nil && k.PublicKey.Equal(&phone.PublicKey) {
		return nil, errors.New("E2E_APPROVAL_KEY is the phone key: the approval key is a second key")
	}
	return k, nil
}

// ErrTestKeyRoute is KIFF's refusal of the registration to a session that
// holds a test key (test_key_route): KIFF takes a test phone's approval key
// only in its sign-in.
var ErrTestKeyRoute = errors.New("KIFF takes no approval key from a test phone's session (test_key_route)")

// RegisterApprovalKey registers approval as the session's approval key, once,
// signed by the device key (kiff is the session's client, KIFFPhone). KIFF
// answers a session that has one already with 409 approval_key_set and that
// key's fingerprint: ours is fine, and anything else stops the run before it
// spends, as does any other answer. It's called only on the e2e's own account.
func RegisterApprovalKey(ctx context.Context, kiff *Client, approval *ecdsa.PrivateKey) (string, error) {
	want, err := KeyFingerprint(&approval.PublicKey)
	if err != nil {
		return "", err
	}
	der, _ := x509.MarshalPKIXPublicKey(&approval.PublicKey)
	a, err := kiff.Do(ctx, http.MethodPost, ApprovalKeyPath, map[string]string{"public_key": base64.StdEncoding.EncodeToString(der)})
	if err != nil {
		return "", fmt.Errorf("registering the approval key: %w", err)
	}
	got, _ := a.Body["fingerprint"].(string)
	code, _ := a.Body["error"].(string)
	switch {
	case a.Status == http.StatusOK && got == want:
		return "registered the phone's approval key, public fingerprint " + want, nil
	case a.Status == http.StatusConflict && code == "approval_key_set" && got == want:
		return "the phone's approval key is registered already, public fingerprint " + want, nil
	case a.Status == http.StatusConflict && code == "approval_key_set":
		return "", fmt.Errorf("the session holds another approval key (%s, not E2E_APPROVAL_KEY's %s): sign in again before it runs", got, want)
	case a.Status == http.StatusOK:
		return "", fmt.Errorf("KIFF registered an approval key with fingerprint %q, not E2E_APPROVAL_KEY's %s", got, want)
	case code == "test_tenant_key":
		return "", fmt.Errorf("KIFF refused the approval key on the test account (test_tenant_key): %s isn't on KIFF_PROOF_TEST_KEYS yet", want)
	case code == "test_key_route":
		return "", fmt.Errorf("%w: sign in again with E2E_APPROVAL_KEY set (the E2E sign-in workflow's signin mode), so the sign-in carries %s", ErrTestKeyRoute, want)
	}
	return "", fmt.Errorf("registering the approval key: %w", a.Err())
}

// ApprovalStanding checks, from GET /v1/me, that the session and the key the test
// holds agree, before anything is spent: a session that approves with a key
// (approval_mode "key") needs E2E_APPROVAL_KEY, since KIFF takes nothing that
// grants authority from it with the device key; and a session that approves in a
// way the test can't (a passkey, a view-only session, a paired phone) stops it.
func ApprovalStanding(me Answer, approval *ecdsa.PrivateKey) error {
	mode, _ := me.Body["approval_mode"].(string)
	switch mode {
	case "", "device_key":
		return nil
	case "key":
		if approval == nil {
			return errors.New("the phone's session holds an approval key and E2E_APPROVAL_KEY isn't set: KIFF takes no confirm or share from it with the device key, so nothing runs")
		}
		return nil
	}
	return fmt.Errorf("the phone's session approves as %q, which the test can't sign: sign in again", mode)
}

// ApprovalKeyReady readies the phone's approval key on its session, before the
// run spends anything: E2E_APPROVAL_KEY read (b64; a run that needs it stops
// without it), the session's standing checked against it (me, GET /v1/me), and
// the key registered once on the session, signed by the device key (kiff,
// KIFFPhone). On a test phone's session KIFF refuses the registration route
// before it reads it (ErrTestKeyRoute): one that approves with a key already
// ("key") took it at its sign-in, which is where KIFF takes one from a test
// key, and it goes on. Which key it holds then shows at the run's first signed
// answer: a key other than E2E_APPROVAL_KEY's is refused there (KeyRefused),
// before anything is spent. A test session with no key yet stops, saying to
// sign in again with it. It returns the key, nil when there's none and none is
// needed, and what to log.
func ApprovalKeyReady(ctx context.Context, me Answer, kiff *Client, b64 string, phone *ecdsa.PrivateKey) (*ecdsa.PrivateKey, string, error) {
	if strings.TrimSpace(b64) == "" {
		return nil, "", errors.New("E2E_APPROVAL_KEY isn't set: the owner's picks, and once KIFF holds the session to it every confirm and share, " +
			"are signed by the phone's approval key, so nothing runs (mint it with the E2E sign-in workflow's approval-key mode)")
	}
	approval, err := ParseApprovalKey(b64, phone)
	if err != nil {
		return nil, "", err
	}
	if err := ApprovalStanding(me, approval); err != nil {
		return nil, "", err
	}
	said, err := RegisterApprovalKey(ctx, kiff, approval)
	if mode, _ := me.Body["approval_mode"].(string); mode == "key" && errors.Is(err, ErrTestKeyRoute) {
		short, ferr := KeyFingerprint(&approval.PublicKey)
		if ferr != nil {
			return nil, "", ferr
		}
		return approval, "the phone's session approves with the key its sign-in carried (KIFF takes none after from a test key); E2E_APPROVAL_KEY's public fingerprint is " + short, nil
	}
	if err != nil {
		return nil, "", err
	}
	return approval, said, nil
}
