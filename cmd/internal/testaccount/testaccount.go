// Package testaccount is the test account as the end-to-end test and the
// Eval both reach it: a JSON client, the owner's phone toward planque and
// KIFF (signed as the tafs app signs), its grants and keys, and the sweep
// that archives what a run made.
package testaccount

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// client is a JSON client for one service, with a way to authenticate each
// request.
type Client struct {
	Base string
	Auth func(req *http.Request, body []byte)
	HTTP *http.Client
	// Refuse, when set, turns an answer into an error the caller stops on:
	// KIFF's refusal of a call for its key (KeyRefused), never tried again.
	Refuse func(method, path string, a Answer) error
}

// answer is a JSON answer, with its status.
type Answer struct {
	Status int
	Body   map[string]any
	Raw    string
}

func (a Answer) Err() error {
	if a.Status >= 200 && a.Status < 300 {
		return nil
	}
	msg, _ := a.Body["error"].(string)
	if m, _ := a.Body["message"].(string); m != "" {
		msg = m
	}
	return fmt.Errorf("%d: %s", a.Status, msg)
}

func (c *Client) Do(ctx context.Context, method, path string, body any) (Answer, error) {
	return c.DoWith(ctx, method, path, body, nil)
}

// doWith is do, with headers set outside the signed body: an API key goes
// to planque this way, the body carrying only its SHA-256.
func (c *Client) DoWith(ctx context.Context, method, path string, body any, header http.Header) (Answer, error) {
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			return Answer{}, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, bytes.NewReader(b))
	if err != nil {
		return Answer{}, err
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range header {
		req.Header[k] = v
	}
	if b != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Auth != nil {
		c.Auth(req, b)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Answer{}, err
	}
	defer resp.Body.Close()
	// Read whole: an answer cut short decodes as nothing, and a grant that
	// was there reads as missing. An account's grants list grows with every
	// run (kiff/tafs#214).
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxAnswer+1))
	if err != nil {
		return Answer{}, err
	}
	if len(raw) > MaxAnswer {
		return Answer{}, fmt.Errorf("%s %s: the answer is over %d bytes", method, path, MaxAnswer)
	}
	a := Answer{Status: resp.StatusCode, Raw: string(raw)}
	_ = json.Unmarshal(raw, &a.Body)
	if c.Refuse != nil {
		if err := c.Refuse(method, req.URL.Path, a); err != nil {
			return a, err
		}
	}
	return a, nil
}

// phone is the owner's phone toward planque: a P-256 key, as tafs'
// ApprovalSigner, signing each call (contract 2 on kiff/planque#1).
type Phone struct {
	Key     *ecdsa.PrivateKey
	Planque *Client
	Tenant  string
	// Lang is the phone's language, sent to planque with each call as the app sends it: planque's words come in it, and those
	// are what the phone signs. "" sends none, and they come in English.
	Lang string
	// ApprovalKey is the phone's approval key (E2E_APPROVAL_KEY), registered
	// on its KIFF session: it signs the owner's picks ("it only reads"), which
	// KIFF takes only from the approval key. Nil: the phone has none.
	ApprovalKey *ecdsa.PrivateKey
	// Session is its session at KIFF, which a tap is taken from in place of a signature (TapSignIn). Empty: it never taps.
	Session string
	// device is this phone's id in KIFF, sent with each signature (d=), so
	// planque asks KIFF whether it signed, as the tafs app does
	// (kiff/planque#12). Empty signs with the key alone.
	Device string
	// signIn completes the vendor's sign-in and returns the code from the
	// app's link: on its own at the fake vendor, by a person at Stripe.
	SignIn func(ctx context.Context, link string) (string, error)
	// vendorKey is the key an API-key grant's approval gives (E2E_DESK_KEY).
	VendorKey string
}

// parsePhone reads a base64 PKCS#8 P-256 key: the test's stable phone, so
// planque keeps it enrolled from one night to the next.
func ParsePhone(b64 string) (*ecdsa.PrivateKey, error) {
	der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, errors.New("E2E_PHONE_KEY is base64 PKCS#8")
	}
	k, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("E2E_PHONE_KEY is not an ECDSA key")
	}
	return ec, nil
}

func NewPhone(key *ecdsa.PrivateKey, planqueURL, tenant string, hc *http.Client) *Phone {
	p := &Phone{Key: key, Tenant: tenant, SignIn: SignInVia(planqueURL)}
	p.Planque = p.planqueSignedBy(key, strings.TrimRight(planqueURL, "/"), hc)
	return p
}

// planqueSignedBy is planque's API as the phone calls it, each call signed by
// key: its device key, or for the owner's picks its approval key.
func (p *Phone) planqueSignedBy(key *ecdsa.PrivateKey, base string, hc *http.Client) *Client {
	tenant := p.Tenant
	return &Client{Base: base, HTTP: hc, Auth: func(req *http.Request, body []byte) {
		// To the nanosecond: planque refuses a signed request made twice, so
		// two reads in one second must differ.
		at := time.Now().UTC().Format(time.RFC3339Nano)
		sum := sha256.Sum256(body)
		msg := strings.Join([]string{"planque.request.v1", base, tenant, req.Method, req.URL.RequestURI(),
			hex.EncodeToString(sum[:]), at}, "\n")
		digest := sha256.Sum256([]byte(msg))
		sig, _ := ecdsa.SignASN1(rand.Reader, key, digest[:])
		req.Header.Set("Planque-Device-Signature", SignatureHeader(at, sig, p.Device))
		if p.Lang != "" {
			req.Header.Set("Accept-Language", p.Lang)
		}
	}}
}

// SignPlanqueWith signs the phone's planque calls with key from now on, its
// device in KIFF still named (d=), so planque asks KIFF which of the phone's
// keys signed: the owner's phone signs with its approval key (SetUpOwnerPhone).
// A nil key changes nothing.
func (p *Phone) SignPlanqueWith(key *ecdsa.PrivateKey) {
	if key == nil || p.Planque == nil {
		return
	}
	p.Planque = p.planqueSignedBy(key, p.Planque.Base, p.Planque.HTTP)
}

// signatureHeader is planque's device signature header: the time, the
// signature and, for a device KIFF knows, its id.
func SignatureHeader(at string, sig []byte, device string) string {
	h := "t=" + at + ",v1=" + base64.StdEncoding.EncodeToString(sig)
	if device != "" {
		h += ",d=" + device
	}
	return h
}

// thisDevice is the phone's id in KIFF: the device its session signed in
// as (GET /v1/me/devices, this_device), as the tafs app reads it.
func ThisDevice(ctx context.Context, kiff *Client) (string, error) {
	a, err := kiff.Do(ctx, http.MethodGet, "/v1/me/devices", nil)
	if err != nil {
		return "", err
	}
	if err := a.Err(); err != nil {
		return "", err
	}
	devices, _ := a.Body["devices"].([]any)
	for _, d := range devices {
		m, _ := d.(map[string]any)
		if id, _ := m["id"].(string); m["this_device"] == true && strings.HasPrefix(id, "dev_") {
			return id, nil
		}
	}
	return "", errors.New("KIFF lists no device for this session: renew it with -signin")
}

func (p *Phone) PublicKey() string {
	der, _ := x509.MarshalPKIXPublicKey(&p.Key.PublicKey)
	return base64.StdEncoding.EncodeToString(der)
}

func (p *Phone) AccountPath() string { return "/v1/accounts/" + url.PathEscape(p.Tenant) }

// GrantArgument is one argument the taf sets on a narrowed tool: where it
// goes in the vendor's arguments, and its type.
type GrantArgument struct {
	Path string `json:"path"`
	Type string `json:"type"`
}

// grantTool is one tool of a grant, as asked for.
type GrantTool struct {
	Tool  string         `json:"tool"`
	Name  string         `json:"name"`
	Title string         `json:"title"`
	Fixed map[string]any `json:"fixed_arguments"`
	// Arguments are what the taf sets on a narrowed tool, each at the
	// vendor's path. planque passes on nothing else.
	Arguments   map[string]GrantArgument `json:"arguments"`
	ReadOnly    bool                     `json:"read_only"`
	SetupReads  bool                     `json:"setup_reads"`
	AmountArg   string                   `json:"amount_argument"`
	ResourceArg string                   `json:"resource_argument"`
	UnitLookup  *struct {
		Tool string `json:"tool"`
	} `json:"unit_lookup"`
}

// grant is a grant as the phone reads it.
type Grant struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	// SignedIn: planque holds the grant's sign-in, or its key: adding tools
	// takes an approval alone, with no second sign-in or key.
	SignedIn bool `json:"signed_in"`
	// SignIn is whether approving it now takes a sign-in at the vendor:
	// "needed" or "none", from the same state its words are; "" for a key's
	// or the browser's grant (planque's sign_in).
	SignIn string `json:"sign_in"`
	// SignInTap is that the person's own tap opens its sign-in, with no signature: nothing is connected by it.
	SignInTap bool     `json:"sign_in_tap"`
	Text      string   `json:"text"`
	Digest    string   `json:"digest"`
	Tools     []string `json:"tools"`
	Reason    string   `json:"reason"`
	// Approval is who approved it and when; none while nobody has.
	Approval json.RawMessage `json:"approval"`
	// Account is a connected app's account, as the provider names it: the
	// one its events are subscribed on.
	Account string `json:"account"`
	// Request is what the owner approved: the tools, as asked for.
	Request struct {
		Server string `json:"server"`
		Agent  string `json:"agent"`
		// AskedBy is the KIFF agent that asked, or planque's words for an
		// account's key: Agent is the one the connection is for.
		AskedBy string      `json:"asked_by"`
		Kind    string      `json:"kind"`
		Tools   []GrantTool `json:"tools"`
		// Browser is what a browser's connection is limited to: the sites it opens, and its driver, empty for the browser
		// planque runs.
		Browser struct {
			Sites  []string `json:"sites"`
			Driver string   `json:"driver"`
		} `json:"browser"`
		// Profile is the exact profile the owner approved with the grant
		// (planque keeps it as sent): its operations, each with its effect
		// and resource, such as a draft's outside.
		Profile json.RawMessage `json:"profile"`
		// Connector is a provider's app's sign-in: UsualAccess when planque
		// couldn't narrow it to the taf's tools, so it asks for more.
		Connector struct {
			UsualAccess bool `json:"usual_access"`
			// Provider is the managed connection's platform, and Toolkit and
			// Title the app as it lists it ("Google Sheets"): set only on a
			// managed app's grant, whose sign-in is the provider's own page.
			Provider string `json:"provider"`
			Toolkit  string `json:"toolkit"`
			Title    string `json:"title"`
			// Tools are the app's tools as the provider names them (its slug, OUTLOOK_LIST_MESSAGES), each with its
			// toolkit: planque serves each under an alias made of the two (ToolAlias), never by the slug.
			Tools []struct {
				Slug    string `json:"slug"`
				Toolkit string `json:"toolkit"`
			} `json:"tools"`
		} `json:"connector"`
	} `json:"request"`
	// Events is the grant's record, such as "read list_accounts at …" when
	// Setup read what the sign-in covers (kiff/planque#14).
	Events []struct {
		What string `json:"what"`
	} `json:"events"`
	Raw json.RawMessage `json:"-"`
	// signs is the digest the phone made itself, words the language of the words it covers, and unsignable why there's none (checked).
	signs, words, unsignable string
}

// MaxAnswer bounds an answer the e2e reads.
const MaxAnswer = 32 << 20

func (p *Phone) Grants(ctx context.Context) ([]Grant, error) {
	a, err := p.Planque.Do(ctx, http.MethodGet, p.AccountPath()+"/grants", nil)
	if err != nil {
		return nil, err
	}
	if err := a.Err(); err != nil {
		return nil, fmt.Errorf("planque grants: %w", err)
	}
	var out struct {
		Grants []json.RawMessage `json:"grants"`
	}
	if err := json.Unmarshal([]byte(a.Raw), &out); err != nil {
		return nil, fmt.Errorf("planque grants: %w", err)
	}
	gs := make([]Grant, len(out.Grants))
	for i, view := range out.Grants {
		if err := json.Unmarshal(view, &gs[i]); err != nil {
			return nil, fmt.Errorf("planque grants: %w", err)
		}
		gs[i] = gs[i].checked(view)
	}
	return gs, nil
}

func (p *Phone) Grant(ctx context.Context, id string) (Grant, error) {
	gs, err := p.Grants(ctx)
	if err != nil {
		return Grant{}, err
	}
	for _, g := range gs {
		if g.ID == id {
			return g, nil
		}
	}
	return Grant{}, fmt.Errorf("planque has no grant %s for this account", id)
}

// GrantsProof is the phone's signed read of its account's grants, as the app
// hands it to tafs cloud (Planque-Device-Signature) for tafs cloud to read
// them from planque: signed fresh each time, as planque takes each once.
func (p *Phone) GrantsProof(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.Planque.Base+p.AccountPath()+"/grants", nil)
	if err != nil {
		return "", err
	}
	p.Planque.Auth(req, nil)
	if h := req.Header.Get("Planque-Device-Signature"); h != "" {
		return h, nil
	}
	return "", errors.New("the phone made no signature for its grants")
}

// approveAndSignIn is the owner approving a grant on the phone, signing in
// at the vendor in a browser that follows redirects up to the app's return
// link, and the phone confirming with the code that link carries. A grant
// whose sign-in planque already holds (its tools set after connecting
// first) connects on approval, with no sign-in. It returns the status.
func (p *Phone) ApproveAndSignIn(ctx context.Context, g Grant) (string, error) {
	status, _, err := p.ApproveSeen(ctx, g)
	return status, err
}

// ApproveSeen is ApproveAndSignIn, and whether planque's approval answered
// with a sign-in link (a key given is no sign-in).
func (p *Phone) ApproveSeen(ctx context.Context, g Grant) (status string, askedSignIn bool, err error) {
	if g.Request.Kind == "api_key" && !g.SignedIn {
		status, err := p.GiveKey(ctx, g)
		return status, false, err
	}
	if err := g.Signable(); err != nil {
		return "", false, err
	}
	connected, link, err := p.Approve(ctx, g)
	if err != nil {
		return "", false, err
	}
	if connected {
		return "connected, with no second sign-in", false, nil
	}
	askedSignIn = link != ""
	code, err := p.SignIn(ctx, link)
	if err != nil {
		return "", askedSignIn, err
	}
	st, err := p.Confirm(ctx, g.ID, code)
	if err != nil {
		return "", askedSignIn, err
	}
	switch st {
	case "connected":
		return "signed in at the vendor, confirmed: connected", true, nil
	case "listed":
		return "signed in at the vendor, confirmed: listed (the vendor's tools, for Setup to choose from)", true, nil
	default:
		return "", askedSignIn, fmt.Errorf("after confirm the grant is %q", st)
	}
}

// Approve is the owner's yes on g, signed by this phone, and what planque answers: connected, where it holds the sign-in
// already, or the vendor's sign-in link, which a browser finishes and Confirm closes. Nothing is followed here.
func (p *Phone) Approve(ctx context.Context, g Grant) (connected bool, link string, err error) {
	connected, link, _, err = p.approve(ctx, g)
	return connected, link, err
}

// Resume is this phone's yes again on g, a managed app's sign-in that finished at the provider and never came back to the
// app: signed over its words, which name the account it's in, planque keeps the sign-in and answers a new one-use code for
// Confirm. Other words, or another phone, and planque gives a new link instead, which Resume reports as no code.
func (p *Phone) Resume(ctx context.Context, g Grant) (code, link string, err error) {
	_, link, code, err = p.approve(ctx, g)
	return code, link, err
}

func (p *Phone) approve(ctx context.Context, g Grant) (connected bool, link, code string, err error) {
	if err := g.Signable(); err != nil {
		return false, "", "", err
	}
	// A grant with a profile is approved with KIFF's words for it, which this
	// phone doesn't read: planque would refuse the digest alone.
	if len(g.Request.Profile) > 0 && string(g.Request.Profile) != "null" {
		return false, "", "", errors.New("approve: the grant has a profile, and this phone reads no KIFF words to approve it with")
	}
	a, err := p.Planque.Do(ctx, http.MethodPost, p.AccountPath()+"/grants/"+url.PathEscape(g.ID)+"/approve", map[string]any{"digest": g.Digest})
	if err != nil {
		return false, "", "", err
	}
	if err := a.Err(); err != nil {
		return false, "", "", fmt.Errorf("approve: %w", err)
	}
	if st, _ := a.Body["status"].(string); st == "connected" {
		return true, "", "", nil
	}
	link, _ = a.Body["sign_in_url"].(string)
	code, _ = a.Body["confirm"].(string)
	return false, link, code, nil
}

// Confirm closes the sign-in of the grant id with the code planque's return link carried, signed by this phone, as its
// app does, and gives the grant's status after it.
func (p *Phone) Confirm(ctx context.Context, id, code string) (string, error) {
	a, err := p.Planque.Do(ctx, http.MethodPost, p.AccountPath()+"/grants/"+url.PathEscape(id)+"/confirm", map[string]string{"confirm": code})
	if err != nil {
		return "", err
	}
	if err := a.Err(); err != nil {
		return "", fmt.Errorf("confirm: %w", err)
	}
	st, _ := a.Body["status"].(string)
	return st, nil
}

// signIn follows a vendor sign-in link as a browser would, until planque
// sends it to the owner's app (tafs://planque/signed-in), and returns the
// confirmation code. The fake vendor consents on its own. It takes no page:
// a sign-in that ends on one fails, naming the page's host and path.
func SignIn(ctx context.Context, link string) (string, error) {
	return signIn(ctx, link, "")
}

// SignInVia is SignIn for a phone on planque at planqueURL, which also takes
// planque's own "open tafs" page as the person's tap does: planque ends an
// Android phone's sign-in on that page, never on a redirect, since Chrome on
// Android drops a server redirect to an app with no tap behind it (planque
// server.go returnToApp). Only that page, from planque's host, with its
// button on the app's own link, is read; a page anywhere else still fails.
func SignInVia(planqueURL string) func(ctx context.Context, link string) (string, error) {
	host := ""
	if u, err := url.Parse(planqueURL); err == nil && u.Scheme == "https" {
		host = u.Host
	}
	return func(ctx context.Context, link string) (string, error) {
		return signIn(ctx, link, host)
	}
}

// signInTransport is the sign-in's transport: nil, the default, except in
// tests, whose servers have their own certificates.
var signInTransport http.RoundTripper

// openButton is planque's open page's button (server.go openTmpl), whose
// link is the app's with the confirmation code.
var openButton = regexp.MustCompile(`<a id="open" href="([^"]+)"`)

// maxOpenPage bounds planque's open page. It carries its pictures in itself,
// ahead of the button: about 85 KB today.
const maxOpenPage = 1 << 20

func signIn(ctx context.Context, link, planqueHost string) (string, error) {
	if link == "" {
		return "", errors.New("approve gave no sign-in link")
	}
	hc := &http.Client{Timeout: 30 * time.Second, Transport: signInTransport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || len(via) > 10 {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	at := resp.Request.URL.Host + resp.Request.URL.Path // never its query, which may carry a code
	raw := resp.Header.Get("Location")
	if resp.StatusCode == http.StatusOK && planqueHost != "" && resp.Request.URL.Host == planqueHost &&
		strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		b, err := io.ReadAll(io.LimitReader(resp.Body, maxOpenPage))
		if err != nil {
			return "", err
		}
		m := openButton.FindSubmatch(b)
		if m == nil {
			return "", fmt.Errorf("the sign-in ended on a planque page at %s with no button to the app", at)
		}
		raw = html.UnescapeString(string(m[1]))
		if loc, err := url.Parse(raw); err != nil || loc.Scheme != "tafs" || loc.Host != "planque" || loc.Path != "/signed-in" {
			return "", fmt.Errorf("the sign-in's page at %s opens something other than the app's sign-in link", at)
		}
	}
	loc, err := url.Parse(raw)
	if err != nil || loc.Scheme != "tafs" {
		return "", fmt.Errorf("the sign-in ended at %d on %s, not at the app's link", resp.StatusCode, at)
	}
	code := loc.Query().Get("confirm")
	if code == "" {
		return "", errors.New("the app's link carries no confirmation code")
	}
	return code, nil
}

// TapSignIn is the person signing in to an app as they do on a computer: their tap opens its page, with their session and no
// signature, and planque holds the sign-in unused until they sign for something. Between the two the connection has to read
// as pending: a page that's only been opened is nobody's yes.
func (p *Phone) TapSignIn(ctx context.Context, g Grant) (string, error) {
	switch {
	case p.Session == "":
		return "", errors.New("a tap needs the phone's session at KIFF")
	case !g.SignInTap:
		return "", errors.New("planque takes no tap for this connection: it's approved with a signature")
	}
	if err := g.Signable(); err != nil {
		return "", err
	}
	tapped := &Client{Base: p.Planque.Base, HTTP: p.Planque.HTTP, Auth: func(req *http.Request, _ []byte) {
		req.Header.Set("Authorization", "Bearer "+p.Session)
		if p.Lang != "" {
			req.Header.Set("Accept-Language", p.Lang)
		}
	}}
	at := p.AccountPath() + "/grants/" + url.PathEscape(g.ID) + "/sign-in/"
	a, err := tapped.Do(ctx, http.MethodPost, at+"open", map[string]string{"digest": g.Digest})
	if err != nil {
		return "", err
	}
	if err := a.Err(); err != nil {
		return "", fmt.Errorf("opening the sign-in by a tap: %w", err)
	}
	link, _ := a.Body["sign_in_url"].(string)
	said, _ := a.Body["status"].(string)
	open, err := p.Grant(ctx, g.ID)
	if err != nil {
		return "", err
	}
	if said != "pending" || open.Status != "pending" {
		return "", fmt.Errorf("a sign-in that was only opened reads as %q, and as %q in the list: it's pending", said, open.Status)
	}
	code, err := p.SignIn(ctx, link)
	if err != nil {
		return "", err
	}
	if a, err = tapped.Do(ctx, http.MethodPost, at+"confirm", map[string]string{"confirm": code}); err != nil {
		return "", err
	}
	if err := a.Err(); err != nil {
		return "", fmt.Errorf("confirming the sign-in a tap opened: %w", err)
	}
	if st, _ := a.Body["status"].(string); st != "listed" {
		return "", fmt.Errorf("after a sign-in that a tap opened, the connection is %q", st)
	}
	return "signed in at the vendor by a tap, confirmed: listed", nil
}

func (p *Phone) Disconnect(ctx context.Context, id string) error {
	a, err := p.Planque.Do(ctx, http.MethodDelete, p.AccountPath()+"/grants/"+url.PathEscape(id), nil)
	if err != nil {
		return err
	}
	return a.Err()
}

// giveKey approves an API-key grant as the owner's phone does: it signs the
// grant's digest and the key's SHA-256, and sends the key itself in
// planque's Planque-Vendor-Key header, never in the signed body. The key is
// the test vendor's (E2E_DESK_KEY).
func (p *Phone) GiveKey(ctx context.Context, g Grant) (string, error) {
	if p.VendorKey == "" {
		return "", errors.New("an API-key grant needs E2E_DESK_KEY, the test vendor's key")
	}
	if err := g.Signable(); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(p.VendorKey))
	a, err := p.Planque.DoWith(ctx, http.MethodPost, p.AccountPath()+"/grants/"+url.PathEscape(g.ID)+"/key",
		map[string]string{"digest": g.Digest, "key_sha256": hex.EncodeToString(sum[:])},
		http.Header{"Planque-Vendor-Key": {p.VendorKey}})
	if err != nil {
		return "", err
	}
	if err := a.Err(); err != nil {
		return "", fmt.Errorf("key: %w", err)
	}
	switch st, _ := a.Body["status"].(string); st {
	case "connected":
		return "the key given on the phone: connected", nil
	case "listed":
		return "the key given on the phone: listed (the vendor's operations, for Setup to choose from)", nil
	default:
		return "", fmt.Errorf("after the key the grant is %q", st)
	}
}

// The owner in KIFF is a phone's session, as the tafs app's: KIFF's device
// sign-in, approved once in a browser by someone on the test account, binds
// a session to the test phone's key for 90 days. Its setup calls are signed
// with that key (KIFF-Device-Signature over kiff.request.v1), as tafs signs
// them (kiff/tafs ios/Tafs/KIFF/KIFFClient.swift).

// signedPaths are the calls KIFF takes from a phone's session only signed.
var SignedPaths = []string{"/v1/keys", "/v1/me/agent-drafts", ApprovalKeyPath}

func SignedPath(method, path string) bool {
	draft := strings.HasPrefix(path, "/v1/me/agent-drafts/")
	// Sharing a taf with a group, and unsharing it (step 9, kiff/tafs#294).
	sharing := strings.HasPrefix(path, "/v1/agents/") && strings.HasSuffix(path, "/grants")
	switch method {
	case http.MethodPost:
		return slices.Contains(SignedPaths, path) || draft && strings.HasSuffix(path, "/confirm") || sharing ||
			// Archiving a taf at the end of a run (kiff/agents#78, PhoneSignedRules).
			strings.HasPrefix(path, "/v1/me/agents/") && strings.HasSuffix(path, "/archive")
	case http.MethodDelete:
		// Going back from trying a version (kiff/tafs#173), and revoking a
		// key the phone minted.
		return draft && strings.HasSuffix(path, "/trial") || sharing || strings.HasPrefix(path, "/v1/keys/")
	}
	return false
}

// kiffSession is KIFF's API as the owner's phone calls it.
func KIFFSession(base, token, tenant string, key *ecdsa.PrivateKey, hc *http.Client) *Client {
	return KIFFPhone(base, token, tenant, key, nil, hc)
}

// KIFFPhone is KIFFSession for a phone that holds an approval key too: each
// route on ApprovalRules is signed by approval, and every other signed route by
// the device key, the one key KIFF takes on each from a session held to its
// approval key. With approval nil, the device key signs every signed route, as
// for a session that has none. Either way, KIFF refusing a call for its key
// stops the caller (KeyRefused): nothing is signed again with the other key.
func KIFFPhone(base, token, tenant string, key, approval *ecdsa.PrivateKey, hc *http.Client) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), HTTP: hc, Refuse: keyRefusal, Auth: func(req *http.Request, body []byte) {
		req.Header.Set("Authorization", "Bearer "+token)
		switch {
		case approval != nil && ApprovalRoute(req.Method, req.URL.Path):
			signRequest(req, body, tenant, approval)
		case SignedPath(req.Method, req.URL.Path):
			signRequest(req, body, tenant, key)
		}
	}}
}

// signRequest signs a request as the phone does for KIFF: kiff.request.v1 over the account, the call and its body.
func signRequest(req *http.Request, body []byte, tenant string, key *ecdsa.PrivateKey) {
	at := time.Now().UTC().Format(time.RFC3339)
	sum := sha256.Sum256(body)
	msg := strings.Join([]string{"kiff.request.v1", tenant, req.Method, req.URL.Path + query(req), hex.EncodeToString(sum[:]), at}, "\n")
	digest := sha256.Sum256([]byte(msg))
	sig, _ := ecdsa.SignASN1(rand.Reader, key, digest[:])
	req.Header.Set("KIFF-Device-Signature", "t="+at+",v1="+base64.StdEncoding.EncodeToString(sig))
}

func query(req *http.Request) string {
	if req.URL.RawQuery == "" {
		return ""
	}
	return "?" + req.URL.RawQuery
}

// The sweep (-sweep) is the test account's teardown, the workflow's last
// step whatever the steps before it did. A run's cleanup archives the tafs
// it made, and KIFF revokes an archived agent's keys; the account's hourly
// prune then deletes both. What a run never cleaned up stays: a run cut off
// before its cleanup. The sweep takes those, and nothing else: the tafs this
// job's runs made (-made, written as each draft is confirmed).
//
// It works as the owner's phone, so it makes only the calls KIFF takes from
// a phone's session: it reads the phone's own access (GET /v1/me/access, the
// account's agents that aren't archived, and which one is Setup's) and
// archives each taf by its id, signed. KIFF never lets a phone's session
// list the account's keys, so the sweep doesn't ask: an earlier version did,
// was refused every time (403), and swept nothing.
//
// A taf this job made that is no longer in the phone's access is already
// archived: nothing to do. Setup's agent is never archived, even if -made
// names it. Tafs left by runs before this one aren't found from a phone's
// session; whoever holds the account's dashboard removes those. The log
// says only how many: the nightly log is public.

// sweepCounts is what a sweep did, for the log.
type SweepCounts struct {
	archived, gone, failed, left int
}

func (c SweepCounts) String() string {
	return fmt.Sprintf("sweep: %d tafs archived (their keys with them), %d already gone, %d failed; %d left to sweep",
		c.archived, c.gone, c.failed, c.left)
}

// sweep archives the tafs this job's runs made, through KIFF as the owner's
// phone, and counts what is still there after.
func Sweep(ctx context.Context, kiffc *Client, made []string) (SweepCounts, error) {
	var c SweepCounts
	there, setup, err := PhoneAccess(ctx, kiffc)
	if err != nil {
		return c, err
	}
	for _, a := range made {
		switch {
		case a == setup:
			// Setup's agent is the account's, never a run's to take.
		case !there[a]:
			c.gone++
		default:
			ans, err := kiffc.Do(ctx, http.MethodPost, "/v1/me/agents/"+url.PathEscape(a)+"/archive", map[string]string{})
			switch {
			case err == nil && ans.Err() == nil:
				c.archived++
			case err == nil && ans.Status == http.StatusNotFound:
				// The prune deleted it between the read and the call.
				c.gone++
			default:
				c.failed++
			}
		}
	}
	// What's still there, as KIFF answers the phone after: an archived agent
	// has left its access.
	if there, _, err = PhoneAccess(ctx, kiffc); err == nil {
		for _, a := range made {
			if a != setup && there[a] {
				c.left++
			}
		}
	}
	if c.failed > 0 {
		return c, fmt.Errorf("%d of the sweep's calls failed", c.failed)
	}
	return c, err
}

// phoneAccess is the account's agents that aren't archived, as KIFF tells
// the phone (GET /v1/me/access), and which of them is Setup's.
func PhoneAccess(ctx context.Context, kiffc *Client) (there map[string]bool, setup string, err error) {
	a, err := kiffc.Do(ctx, http.MethodGet, "/v1/me/access", nil)
	if err != nil {
		return nil, "", err
	}
	if err := a.Err(); err != nil {
		return nil, "", fmt.Errorf("reading the phone's access: %w", err)
	}
	var out struct {
		Agents     map[string]json.RawMessage `json:"agents"`
		SetupAgent string                     `json:"setup_agent"`
	}
	if err := json.Unmarshal([]byte(a.Raw), &out); err != nil {
		return nil, "", fmt.Errorf("reading the phone's access: %w", err)
	}
	there = make(map[string]bool, len(out.Agents))
	for id := range out.Agents {
		there[id] = true
	}
	return there, out.SetupAgent, nil
}

// Left is how many of the swept tafs are still there after the sweep.
func (c SweepCounts) Left() int { return c.left }

// ToolAlias is the name planque gives a managed app's tool, from its toolkit and the provider's slug for it: "connector_"
// and the first 16 bytes of SHA-256 over the toolkit, a newline and the slug, in hex (planque's connector.Tool.Alias).
func ToolAlias(toolkit, slug string) string {
	sum := sha256.Sum256([]byte(toolkit + "\n" + slug))
	return "connector_" + hex.EncodeToString(sum[:16])
}
