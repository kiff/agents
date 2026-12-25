package main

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
	"regexp"
	"strings"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// liveWeeklyCloud is tafs cloud's component route as the owner's phone calls
// it: the phone's KIFF session as bearer, its signed read of its grants on
// each call (planque takes each once), and the report signed as a setup call
// to KIFF (kiff.request.v1 over the request, in KIFF-Device-Signature).
type liveWeeklyCloud struct {
	t     *test
	coach string // Coach's taf id on tafs cloud
}

func (c *liveWeeklyCloud) client(sign bool) *client {
	t := c.t
	return &client{Base: strings.TrimRight(t.cfg.cloud, "/"), HTTP: t.hc, Auth: func(req *http.Request, body []byte) {
		t.cfg.asPerson(req, body)
		// The device that signs has its own language: tafs cloud reads planque's words in it, as that device did.
		if t.phone != nil && t.phone.Lang != "" {
			req.Header.Set("Accept-Language", t.phone.Lang)
		}
		if sign {
			req.Header.Set("KIFF-Device-Signature", deviceSignature(t.pk, t.tenant, req, body, time.Now()))
		}
	}}
}

// sealed is the person's phone calling tafs cloud with each call signed behind its screen lock, by its approval key.
func (t *test) sealed() *client {
	return &client{Base: strings.TrimRight(t.cfg.cloud, "/"), HTTP: t.hc, Auth: func(req *http.Request, body []byte) {
		t.cfg.asPerson(req, body)
		if t.phone != nil && t.phone.ApprovalKey != nil {
			req.Header.Set("KIFF-Device-Signature", deviceSignature(t.phone.ApprovalKey, t.tenant, req, body, time.Now()))
		}
	}}
}

// asPerson is a call to tafs cloud by the person's own device: their session, the zone the device is in, as the
// apps send it (X-Time-Zone), so an hour they say is an hour where they are, and the device's language.
func (c config) asPerson(req *http.Request, _ []byte) {
	req.Header.Set("Authorization", "Bearer "+c.session)
	if c.zone != "" {
		req.Header.Set("X-Time-Zone", c.zone)
	}
	if c.lang != "" {
		req.Header.Set("Accept-Language", c.lang)
	}
}

// deviceSignature is KIFF's setup-call signature over a request, as the
// phone makes it (testaccount.KIFFSession's scheme).
func deviceSignature(pk *ecdsa.PrivateKey, tenant string, req *http.Request, body []byte, now time.Time) string {
	at := now.UTC().Format(time.RFC3339)
	sum := sha256.Sum256(body)
	path := req.URL.Path
	if req.URL.RawQuery != "" {
		path += "?" + req.URL.RawQuery
	}
	msg := strings.Join([]string{"kiff.request.v1", tenant, req.Method, path, hex.EncodeToString(sum[:]), at}, "\n")
	digest := sha256.Sum256([]byte(msg))
	sig, _ := ecdsa.SignASN1(rand.Reader, pk, digest[:])
	return "t=" + at + ",v1=" + base64.StdEncoding.EncodeToString(sig)
}

func (c *liveWeeklyCloud) componentPath(component string) string {
	return "/v1/tafs/" + url.PathEscape(c.coach) + "/components/" + url.PathEscape(component) + "/approval"
}

func (c *liveWeeklyCloud) decide(ctx context.Context, cl *client, path string, body map[string]any) (weeklyDecision, error) {
	proof, err := c.t.phone.GrantsProof(ctx)
	if err != nil {
		return weeklyDecision{}, err
	}
	a, err := cl.DoWith(ctx, http.MethodPost, path, body, http.Header{"Planque-Device-Signature": {proof}})
	if err != nil {
		return weeklyDecision{}, err
	}
	if code, _ := a.Body["code"].(string); a.Status == http.StatusConflict && code == "card_not_waiting" {
		return weeklyDecision{}, errNotWaiting
	} else if a.Status == http.StatusConflict && code == "said_no" {
		return weeklyDecision{}, errSaidNo
	} else if a.Status == http.StatusConflict && code == "sign_in_not_confirmed" {
		return weeklyDecision{}, errConnecting
	}
	if err := a.Err(); err != nil {
		return weeklyDecision{}, err
	}
	var d weeklyDecision
	if err := json.Unmarshal([]byte(a.Raw), &d); err != nil {
		return weeklyDecision{}, fmt.Errorf("tafs cloud's answer: %w", err)
	}
	if d.Ask != nil {
		c.t.out.hide(d.Ask.ID, "<an ask>")
	}
	return d, nil
}

func (c *liveWeeklyCloud) Approval(ctx context.Context, component string, body map[string]any) (weeklyDecision, error) {
	return c.decide(ctx, c.client(false), c.componentPath(component), body)
}

func (c *liveWeeklyCloud) Report(ctx context.Context, component, ask string, body map[string]any) (weeklyDecision, error) {
	d, err := reported(ctx, pollWait(5*time.Second), func() (weeklyDecision, error) {
		return c.decide(ctx, c.client(true), c.componentPath(component)+"/"+url.PathEscape(ask), body)
	})
	if errors.Is(err, errNotWaiting) {
		return d, errors.New("what was signed couldn't be reported: the card stopped waiting") // signed already: never tried again
	}
	return d, err
}

// errConnecting is a card that was signed while its apps are still being
// connected ("Connecting …"): there's nothing more to sign, and the same report
// asks again.
var errConnecting = errors.New("the apps of the signed card aren't all connected yet")

// connectingReports is how many times a report is made while they are.
const connectingReports = 24

// reported makes a report until its apps are connected, or it has waited enough.
func reported(ctx context.Context, wait func(context.Context) error, report func() (weeklyDecision, error)) (weeklyDecision, error) {
	for n := 1; ; n++ {
		d, err := report()
		if !errors.Is(err, errConnecting) || n == connectingReports {
			return d, err
		}
		if err := wait(ctx); err != nil {
			return d, err
		}
	}
}

// liveWeeklyPhone is the phone's own calls: planque's grant as it reads it,
// KIFF's draft, and the calls an ask names.
type liveWeeklyPhone struct{ t *test }

// Asked reads planque's asked-grants with the setup agent's key.
func (p liveWeeklyPhone) Asked(ctx context.Context, grant string) (bool, error) {
	if p.t.cfg.setupKey == "" {
		return false, errors.New("no setup key to list the asked grants")
	}
	gs, err := p.t.askedGrants(ctx)
	if err != nil {
		return false, err
	}
	for _, g := range gs {
		if g.ID == grant {
			return true, nil
		}
	}
	return false, nil
}

func (p liveWeeklyPhone) Grant(ctx context.Context, id string) (string, []weeklyTool, error) {
	g, err := p.t.phone.Grant(ctx, id)
	if err != nil {
		return "", nil, err
	}
	p.t.out.hide(g.ID, "<a grant>")
	if err := g.Signable(); err != nil {
		return "", nil, err
	}
	var tools []weeklyTool
	for _, tl := range g.Request.Tools {
		tools = append(tools, weeklyTool{Name: catalogName(tl), Op: tl.Tool})
	}
	return g.Digest, tools, nil
}

// catalogName is a grant tool's catalog name: its name without the grant's
// suffix ("_" and four letters or digits).
func catalogName(tl testaccount.GrantTool) string {
	n := tl.Name
	if i := strings.LastIndex(n, "_"); i > 0 && suffixed.MatchString(n[i:]) {
		return n[:i]
	}
	return n
}

func (p liveWeeklyPhone) DraftVersion(ctx context.Context, draft string) (string, error) {
	p.t.out.hide(draft, "<a draft>")
	return p.t.draftVersion(ctx, draft)
}

// KeyWithCard gives a grant the key and confirms its Card's draft, under one signature.
func (p liveWeeklyPhone) KeyWithCard(ctx context.Context, g testaccount.Grant, draft, version string) (string, error) {
	body, confirmed, err := p.t.confirmBody(ctx, draft, version)
	if err != nil {
		return "", err
	}
	status, err := p.t.phone.GiveKeyWithCard(ctx, p.t.kiff, g, draft, body)
	if err == nil && status == "connected" {
		confirmed()
	}
	return status, err
}

func (p liveWeeklyPhone) ConfirmDraft(ctx context.Context, draft, version string) error {
	body, confirmed, err := p.t.confirmBody(ctx, draft, version)
	if err != nil {
		return err
	}
	d, err := p.t.kiff.Do(ctx, http.MethodPost, "/v1/me/agent-drafts/"+url.PathEscape(draft)+"/confirm", body)
	if err != nil {
		return err
	}
	if err := d.Err(); err != nil {
		return err
	}
	confirmed()
	return nil
}

// ApproveConnect sends planque's approve body as tafs cloud built it. A grant
// planque already holds the sign-in of connects at once; one signed in at the
// provider is confirmed with planque's one-use code. A vendor's sign-in page
// is never opened: the weekly proof clicks no consent page,
// so a connection that needs one ends not connected.
func (p liveWeeklyPhone) ApproveConnect(ctx context.Context, grant string, body json.RawMessage) (string, error) {
	path := p.t.phone.AccountPath() + "/grants/" + url.PathEscape(grant) + "/approve"
	a, err := p.t.phone.Planque.Do(ctx, http.MethodPost, path, body)
	if err != nil {
		return "", err
	}
	if err := a.Err(); err != nil {
		return "", err
	}
	status, _ := a.Body["status"].(string)
	link, _ := a.Body["sign_in_url"].(string)
	code, _ := a.Body["confirm"].(string)
	switch {
	case link != "":
		return "sign_in_needed", nil
	case status == "signed_in" && code != "":
		c, err := p.t.phone.Planque.Do(ctx, http.MethodPost, p.t.phone.AccountPath()+"/grants/"+url.PathEscape(grant)+"/confirm", map[string]string{"confirm": code})
		if err != nil {
			return "", err
		}
		if err := c.Err(); err != nil {
			return "", err
		}
		st, _ := c.Body["status"].(string)
		return st, nil
	case status == "":
		return "", errors.New("planque's approve answered no status")
	}
	return status, nil
}

// suffixed is a catalog tool's name as planque gives it a taf: the name, or
// the name and "_" and four letters or digits of the grant.
var suffixed = regexp.MustCompile(`^_[a-z0-9]{4}$`)
