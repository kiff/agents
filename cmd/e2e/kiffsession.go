package main

import (
	"github.com/kiff/agents/cmd/internal/testaccount"

	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// setupAgentID is the agent the test's Setup (Coach) is drafted as: the one agent KIFF gives Setup's role to.
const setupAgentID = testaccount.SetupAgentID

// kiffSignIn is the one-time setup of the test's own account: a new phone
// key, KIFF's device sign-in with it, approved by a person in their browser on
// that account (whose id is account), then the setup agent, made through a
// draft with no tools that the phone confirms by submitting it. The test's
// account is its own: people use none of what it does, so neither its holds'
// alerts nor its grants reach anyone. It writes the session's token, the setup
// agent's key and the phone key (base64 PKCS#8) to out (three lines, 0600) for
// the test's secrets, and prints none of them. Approved on any other account,
// it writes nothing.
//
// With keepSetup (-session-alone, or the account's Setup holds Cards, so KIFF refuses a draft
// with no tools for it, revoked Cards counted too), it mints no Setup key:
// the session is new, Setup's key stays the one the test holds, and the
// second line is empty, which says to leave E2E_SETUP_KEY as it is.
//
// With approval (E2E_APPROVAL_KEY), the sign-in carries it as the session's
// approval key, so KIFF binds it as it makes the session: a test phone's
// session can't register one later (KIFF keeps POST /v1/me/device/approval-key
// from every session that holds a test key), and a sign-in is where KIFF takes
// one, checked against its test keys.
func kiffSignIn(ctx context.Context, apiBase, account, setupAgent string, key, approval *ecdsa.PrivateKey, keepSetup bool, hc *http.Client, out io.Writer, say io.Writer) error {
	if account == "" {
		return errors.New("-account: the test's own account's id")
	}
	key, err := keyOrNew(key)
	if err != nil {
		return err
	}
	if approval != nil && approval.PublicKey.Equal(&key.PublicKey) {
		return errors.New("E2E_APPROVAL_KEY is the phone key: the approval key is a second key")
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	token, tenant, err := deviceSignIn(ctx, apiBase, key, approval, "kiff/agents e2e (#91)", hc, say)
	if err != nil {
		return err
	}
	if tenant != account {
		signOut(ctx, apiBase, token, hc, say)
		return errors.New("the sign-in was approved on another account, not the test's own: approve on that one")
	}
	fmt.Fprintln(say, "signed in to KIFF; the session is bound to the test phone's key")
	if approval != nil {
		// What KIFF made, not what was asked: a session that doesn't approve
		// with the approval key can't run the Eval, so nothing is written.
		mode, err := approvalMode(ctx, testaccount.KIFFSession(apiBase, token, tenant, key, hc))
		if err != nil || mode != "key" {
			signOut(ctx, apiBase, token, hc, say)
			return fmt.Errorf("KIFF made the session approve as %q, not with the approval key (%v): nothing is written, sign in again", mode, err)
		}
		fmt.Fprintln(say, "the session's approval_mode: \"key\"")
	}

	if keepSetup {
		fmt.Fprintln(say, "the session alone: no setup agent is made and no key is claimed for it; E2E_SETUP_KEY stays as it is (line 2 is empty)")
		_, err = fmt.Fprintf(out, "%s\n\n%s\n", token, base64.StdEncoding.EncodeToString(der))
		return err
	}
	setupKey, err := mintSetupKey(ctx, apiBase, testaccount.KIFFSession(apiBase, token, tenant, key, hc), setupAgent, hc, say)
	if err != nil {
		// The session is good and the person approved it once: it's kept (line 2 empty, no Setup key), so the claim
		// can be tried again with -setup-key and that session, without asking anyone to approve again.
		if _, werr := fmt.Fprintf(out, "%s\n\n%s\n", token, base64.StdEncoding.EncodeToString(der)); werr != nil {
			return werr
		}
		return fmt.Errorf("signed in and the session is kept, but %w: claim it again with -setup-key", err)
	}
	_, err = fmt.Fprintf(out, "%s\n%s\n%s\n", token, setupKey, base64.StdEncoding.EncodeToString(der))
	return err
}

// approvalMode is the session's approval mode, as KIFF's GET /v1/me shows it.
func approvalMode(ctx context.Context, k *testaccount.Client) (string, error) {
	me, err := k.Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return "", fmt.Errorf("reading the session: %v %v", err, me.Err())
	}
	mode, _ := me.Body["approval_mode"].(string)
	return mode, nil
}

// mintSetupKey drafts the test's Setup as setupAgent, with no tools, through the phone's session k (the draft signed
// with its key), and claims the agent's key: Setup's role alone, or an error and no key.
func mintSetupKey(ctx context.Context, apiBase string, k *testaccount.Client, setupAgent string, hc *http.Client, say io.Writer) (string, error) {
	d, err := k.Do(ctx, http.MethodPost, "/v1/me/agent-drafts", map[string]any{"agent_id": setupAgent, "label": "Setup (e2e)", "cards": []any{}, "no_tools": true})
	if err == nil && d.Status == http.StatusConflict {
		// The account's Setup already holds Cards (an app's Coach started there with its own): a draft with no tools
		// can't add a key to it, and the test never works around that. Its Setup is the app's, or a new account's.
		return "", fmt.Errorf("the account's %s agent already holds Cards (an app's Coach), so the test can't mint its own key for it: %v", setupAgent, d.Err())
	}
	if err != nil || d.Err() != nil {
		return "", fmt.Errorf("the setup agent's draft: %v %v", err, d.Err())
	}
	id, _ := d.Body["id"].(string)
	secret, _ := d.Body["claim_secret"].(string)
	if st, _ := d.Body["status"].(string); st != "confirmed" {
		return "", fmt.Errorf("the setup agent's draft is %q, not confirmed on submit", st)
	}
	claim := &client{Base: strings.TrimRight(apiBase, "/"), HTTP: hc,
		Auth: func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer "+secret) }}
	c, err := claim.Do(ctx, http.MethodPost, "/v1/agent-drafts/"+id+"/claim", map[string]any{})
	if err != nil || c.Err() != nil {
		return "", fmt.Errorf("claiming the setup agent's key: %v %v", err, c.Err())
	}
	setupKey, _ := c.Body["plaintext"].(string)
	// Setup's key is Setup's role alone: anything else (none, or a taf's gateway_agent) means KIFF didn't mint it as
	// Setup's, and the test's Coach would run as a taf.
	if roles, _ := c.Body["roles"].([]any); len(roles) != 1 || roles[0] != testaccount.SetupRole {
		return "", fmt.Errorf("the setup agent's key holds roles %v; it should hold setup_reader alone", roles)
	}
	fmt.Fprintf(say, "the setup agent %s has its key, with no tools\n", setupAgent)
	return setupKey, nil
}

// signOut ends a session the test won't keep, as the app's sign out does: one
// approved on the wrong account, or with the wrong role, would otherwise stay
// live there for its 90 days, listed as a device.
func signOut(ctx context.Context, apiBase, token string, hc *http.Client, say io.Writer) {
	c := &client{Base: strings.TrimRight(apiBase, "/"), HTTP: hc,
		Auth: func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer "+token) }}
	if a, err := c.Do(ctx, http.MethodPost, "/v1/auth/device/logout", nil); err != nil || a.Err() != nil {
		fmt.Fprintf(say, "the session couldn't be signed out (%v %v): remove the device in KIFF\n", err, a.Err())
		return
	}
	fmt.Fprintln(say, "the session is signed out")
}

// signInPlatform is the platform the test's sign-in names with an approval
// key: the account owner's phone it stands in for.
const signInPlatform = "android"

// devicePoll is how often deviceSignIn asks whether the person approved.
var devicePoll = 5 * time.Second

// deviceSignIn is KIFF's device sign-in with key, approved by a person in
// their browser within 10 minutes: the session's token and the account it is
// on. With approval, the start carries it (approval_public_key), and the
// session KIFF makes is bound to it. It prints the link to approve, never the
// token.
func deviceSignIn(ctx context.Context, apiBase string, key, approval *ecdsa.PrivateKey, deviceName string, hc *http.Client, say io.Writer) (token, tenant string, err error) {
	ph := &phone{Key: key}
	anon := &client{Base: strings.TrimRight(apiBase, "/"), HTTP: hc}
	start := map[string]string{"public_key": ph.PublicKey(), "device_name": deviceName}
	if approval != nil {
		start["approval_public_key"] = (&phone{Key: approval}).PublicKey()
		// The test signs in as the account owner's phone. Once the account has
		// a device that approves (the test's own earlier sign-in), KIFF binds
		// a new approval key only for a phone or a tablet that names its
		// platform, and makes any other session view-only (kiff/cloud
		// device_auth.go phoneEnrols).
		start["platform"] = signInPlatform
		short, _, err := keyFingerprints(approval)
		if err != nil {
			return "", "", err
		}
		fmt.Fprintf(say, "the sign-in carries the approval key %s\n", short)
	}
	a, err := anon.Do(ctx, http.MethodPost, "/v1/auth/device/start", start)
	if err != nil || a.Err() != nil {
		return "", "", fmt.Errorf("starting the device sign-in: %v %v", err, a.Err())
	}
	deviceCode, _ := a.Body["device_code"].(string)
	link, _ := a.Body["verification_uri_complete"].(string)
	fmt.Fprintf(say, "Approve this sign-in as the person, on the KIFF account it's for, within 10 minutes:\n  %s\n", link)
	for deadline := time.Now().Add(10 * time.Minute); time.Now().Before(deadline); {
		select {
		case <-ctx.Done():
			return "", "", ctx.Err()
		case <-time.After(devicePoll):
		}
		a, err := anon.Do(ctx, http.MethodPost, "/v1/auth/device/token", map[string]string{"device_code": deviceCode})
		if err != nil {
			return "", "", err
		}
		if a.Status == http.StatusOK {
			token, _ = a.Body["access_token"].(string)
			tenant, _ = a.Body["tenant"].(string)
			return token, tenant, nil
		}
		if e, _ := a.Body["error"].(string); e != "authorization_pending" && e != "slow_down" {
			return "", "", fmt.Errorf("the device sign-in: %w", a.Err())
		}
	}
	return "", "", errors.New("nobody approved the sign-in in time")
}

// stepNine is each of step 9's people and the role they hold on the shared
// account: Maria an editor who manages Support, Luis a
// viewer in it.
var stepNine = map[string]string{"maria": "editor", "luis": "viewer"}

// peopleKey makes one of step 9's people a new phone key, before any
// sign-in: the shared account is a test account, which takes only keys on
// KIFF's test keys (a sign-in with any other is refused, 409
// test_tenant_key), so the key is made first, its fingerprint added to that
// list, and only then signed in with (peopleSignIn). It writes the key
// (base64 PKCS#8, one line) to out (0600) and prints only its fingerprints.
func peopleKey(person string, out io.Writer, say io.Writer) error {
	if _, ok := stepNine[person]; !ok {
		return fmt.Errorf("-person %q: maria or luis", person)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	short, full, err := keyFingerprints(key)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "%s\n", base64.StdEncoding.EncodeToString(der)); err != nil {
		return err
	}
	fmt.Fprintf(say, "%s's new phone key: %s (SHA-256 of its SPKI: %s)\n", person, short, full)
	return nil
}

// keyFingerprints are a phone key's names in KIFF_PROOF_TEST_KEYS: the
// short form KIFF shows ("3f2a 91c0 7b1e 0d44", auth.DeviceKeyFingerprint)
// and the whole SHA-256 of its public key (SPKI DER), in hex.
func keyFingerprints(key *ecdsa.PrivateKey) (short, full string, err error) {
	spki, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(spki)
	full = hex.EncodeToString(sum[:])
	return full[0:4] + " " + full[4:8] + " " + full[8:12] + " " + full[12:16], full, nil
}

// peopleSignIn signs one of step 9's people in, as their own phone would
// (kiff/tafs#294): KIFF's device sign-in with the phone key peopleKey made,
// which that person approves on the shared account, whose id is account. It
// makes no agent: the person only uses what is shared with them. It writes
// the phone key (base64 PKCS#8) and the session's token to out (two lines,
// 0600), for a script that puts them in the repository's secrets, and
// prints neither: only the account and the role KIFF gives the session, to
// check by eye.
func peopleSignIn(ctx context.Context, apiBase, account, person string, key *ecdsa.PrivateKey, hc *http.Client, out io.Writer, say io.Writer) error {
	want, ok := stepNine[person]
	if !ok {
		return fmt.Errorf("-person %q: maria or luis", person)
	}
	if account == "" {
		return errors.New("-account: the shared account's id")
	}
	if key == nil {
		return errors.New("-key: the phone key -people-key made, once its fingerprint is on KIFF's test keys")
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	token, tenant, err := deviceSignIn(ctx, apiBase, key, nil, "kiff/agents e2e, "+person, hc, say)
	if err != nil {
		return err
	}
	me, err := testaccount.KIFFSession(apiBase, token, tenant, key, hc).Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return fmt.Errorf("KIFF didn't take %s's new session: %v %v", person, err, me.Err())
	}
	name, _ := me.Body["tenant_display_name"].(string)
	role, _ := me.Body["member_role"].(string)
	id, _ := me.Body["tenant_id"].(string)
	if tenant != account || id != account {
		// Approved on another account (the person's own, say), with whatever
		// role: nothing is written, and the session is signed out.
		signOut(ctx, apiBase, token, hc, say)
		return fmt.Errorf("%s signed in to %q, not to the shared account: approve on that one", person, name)
	}
	if role != want {
		signOut(ctx, apiBase, token, hc, say)
		return fmt.Errorf("%s signed in to %q as %q, not as %s", person, name, role, want)
	}
	fmt.Fprintf(say, "%s is signed in to %q as %s; the session is bound to a new phone key\n", person, name, role)
	_, err = fmt.Fprintf(out, "%s\n%s\n", base64.StdEncoding.EncodeToString(der), token)
	return err
}

// pilotSignIn signs a robot test user's phone key in to KIFF, on that user's
// own account, for the machine it runs on (a laptop's keychain, never a
// shared runner). The account is a proof test account
// (KIFF_PROOF_TEST_TENANTS), which takes no key that isn't on KIFF's test
// keys once it's listed: so either this runs before the account is listed,
// or with key, made first by -phone-key and listed already. It uses key, or
// makes one, prints only its two fingerprints for KIFF_PROOF_TEST_KEYS, signs
// in with it (a person approves in a browser, by email code, so no other key
// joins the account), and checks the sign-in landed on account. It makes no
// agent: the test user builds its tafs through Coach, as a person does. It
// writes the session's token and the phone key (base64 PKCS#8), two lines,
// to out (0600), and prints neither. Approved on another account, it signs
// that session out and writes nothing.
func pilotSignIn(ctx context.Context, apiBase, account string, key *ecdsa.PrivateKey, hc *http.Client, out io.Writer, say io.Writer) error {
	if account == "" {
		return errors.New("-account: the test user's own account's id")
	}
	key, err := keyOrNew(key)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	short, full, err := keyFingerprints(key)
	if err != nil {
		return err
	}
	fmt.Fprintf(say, "the test user's new phone key: %s (SHA-256 of its SPKI: %s); list it in KIFF_PROOF_TEST_KEYS with the account\n", short, full)
	token, tenant, err := deviceSignIn(ctx, apiBase, key, nil, "test pilot", hc, say)
	if err != nil {
		return err
	}
	if tenant != account {
		signOut(ctx, apiBase, token, hc, say)
		return errors.New("the sign-in was approved on another account, not the test user's own: approve on that one")
	}
	fmt.Fprintln(say, "signed in to KIFF on the test user's account; the session is bound to its key")
	_, err = fmt.Fprintf(out, "%s\n%s\n", token, base64.StdEncoding.EncodeToString(der))
	return err
}

// keyOrNew is key, or a new P-256 key when there's none.
func keyOrNew(key *ecdsa.PrivateKey) (*ecdsa.PrivateKey, error) {
	if key != nil {
		return key, nil
	}
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

// phoneKey makes a new phone key before any sign-in, for an account that's
// already a proof test account: KIFF refuses a sign-in there with any key not
// on KIFF_PROOF_TEST_KEYS (409 test_tenant_key), so the key is made first,
// its fingerprints added to that list and KIFF deployed, and only then signed
// in with (-signin or -pilot-signin, with -key). It writes the key (base64
// PKCS#8, one line) to out (0600) and prints only its fingerprints.
func phoneKey(out io.Writer, say io.Writer) error {
	return newTestKey(out, say, "a new phone key: %s (SHA-256 of its SPKI: %s); add it to KIFF_PROOF_TEST_KEYS and deploy KIFF before signing in with it\n")
}

// approvalKey makes the test phone's approval key: a second P-256 key, never
// the phone key, which the e2e registers once as its session's approval key
// (POST /v1/me/device/approval-key) and signs approval routes with, as the
// tafs app's approval key does. It writes the key (base64 PKCS#8, one line)
// to out, which the E2E sign-in workflow seals with age as it's written, and
// prints only its fingerprints: the short one for KIFF_PROOF_TEST_KEYS, which
// must hold it before the e2e registers it, on a test account that holds only
// test keys.
func approvalKey(out io.Writer, say io.Writer) error {
	return newTestKey(out, say, "a new approval key: %s (SHA-256 of its SPKI: %s); add it to KIFF_PROOF_TEST_KEYS and deploy KIFF before the e2e registers it\n")
}

// newTestKey writes a new P-256 key to out and prints its fingerprints to say
// with line, which takes the short one and the whole one. The key is never
// printed.
func newTestKey(out io.Writer, say io.Writer, line string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	short, full, err := keyFingerprints(key)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "%s\n", base64.StdEncoding.EncodeToString(der)); err != nil {
		return err
	}
	fmt.Fprintf(say, line, short, full)
	return nil
}

// signinStanding reads, with the session -signin replaces (when there is one), where the account's setup agent stands,
// before anyone is asked to approve anything. It returns that session's account, and keepSetup when Setup holds Cards:
// KIFF then refuses Setup's draft with no tools, so the sign-in renews the session alone and keeps Setup's key. With no
// session yet, or one KIFF no longer takes, it says so and the sign-in goes on: the draft's own refusal still stops it.
func signinStanding(ctx context.Context, apiBase, session, phone string, say io.Writer) (tenant string, keepSetup bool, err error) {
	if session == "" || phone == "" {
		fmt.Fprintln(say, "no session to read the account with first (E2E_KIFF_SESSION, E2E_PHONE_KEY): signing in")
		return "", false, nil
	}
	pk, err := testaccount.ParsePhone(phone)
	if err != nil {
		return "", false, err
	}
	hc := &http.Client{Timeout: 30 * time.Second}
	me, err := testaccount.KIFFSession(apiBase, session, "", pk, hc).Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		fmt.Fprintf(say, "the current session can't read the account first (%v %v): signing in\n", err, me.Err())
		return "", false, nil
	}
	tenant, _ = me.Body["tenant_id"].(string)
	st, refused := testaccount.SetupStanding(ctx, testaccount.KIFFSession(apiBase, session, tenant, pk, hc))
	fmt.Fprintln(say, st)
	if refused {
		fmt.Fprintln(say, "the sign-in renews the session alone and keeps Setup's key (E2E_SETUP_KEY)")
	}
	return tenant, refused, nil
}

// setupKeyAgain mints Setup's key again with the session the test already holds (E2E_KIFF_SESSION and E2E_PHONE_KEY),
// no sign-in and no one's approval: the phone's session may draft an agent signed with its key, as -signin's new
// session does. It reads where the account's setup agent stands first, and writes the same three lines as -signin: the
// session and the phone key as they are, and Setup's new key.
func setupKeyAgain(ctx context.Context, apiBase, session, phone, setupAgent string, hc *http.Client, out, say io.Writer) error {
	if session == "" || phone == "" {
		return errors.New("-setup-key needs E2E_KIFF_SESSION and E2E_PHONE_KEY, the session it mints with")
	}
	pk, err := testaccount.ParsePhone(phone)
	if err != nil {
		return err
	}
	me, err := testaccount.KIFFSession(apiBase, session, "", pk, hc).Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return fmt.Errorf("KIFF didn't take the session (renew it with -signin): %v %v", err, me.Err())
	}
	tenant, _ := me.Body["tenant_id"].(string)
	k := testaccount.KIFFSession(apiBase, session, tenant, pk, hc)
	st, refused := testaccount.SetupStanding(ctx, k)
	if refused {
		return fmt.Errorf("not minting: %s", st)
	}
	fmt.Fprintln(say, st)
	setupKey, err := mintSetupKey(ctx, apiBase, k, setupAgent, hc, say)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n%s\n%s\n", session, setupKey, strings.TrimSpace(phone))
	return err
}
