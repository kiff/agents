package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// The shops a sentence may name are planque's own stand-in app on the test
// stack, each copy on a host of its own: a person signs in to it, and it
// agrees on its own, so a job with two or three apps signed in to is tried
// with nobody's account. They hold made-up charges, and a taf may only list
// them.

// sayShopsEnv holds the shops' addresses, a space between them.
const sayShopsEnv = "E2E_SAY_SHOPS"

// sayShopTool is the one tool of a shop a run connects: a look.
const sayShopTool = "list_charges"

// shopWords stand for the shops' addresses in a plan, in order: the plan is in
// the public log, and the addresses never are.
var shopWords = []string{"{shop-one}", "{shop-two}", "{shop-three}"}

// named is how many shops the plan's words name, which must be the first ones.
func (p sayPlan) named() (int, error) {
	all := strings.Join(append(append([]string{p.Say, p.Fact}, p.Then...), append(append([]string{p.Change}, p.After...), p.Coach...)...), "\n")
	n := 0
	for i, w := range shopWords {
		if !strings.Contains(all, w) {
			continue
		}
		if i != n {
			return 0, fmt.Errorf("-say: %s without the ones before it", w)
		}
		n++
	}
	return n, nil
}

// sayShops are the first n addresses the run was given.
func sayShops(given string, n int) ([]string, error) {
	shops := strings.Fields(given)
	if len(shops) < n {
		return nil, fmt.Errorf("-say: the plan names %d shop(s), and %s has %d", n, sayShopsEnv, len(shops))
	}
	shops = shops[:n]
	for i, s := range shops {
		if u, err := url.Parse(s); err != nil || u.Scheme != "https" || u.Host == "" || slices.Contains(shops[:i], s) {
			return nil, fmt.Errorf("-say: %s holds an address that isn't https, or the same one twice", sayShopsEnv)
		}
	}
	return shops, nil
}

// at is the plan with the shops' addresses in the place of their words.
func (p sayPlan) at(shops []string) sayPlan {
	var swap []string
	for i, s := range shops {
		swap = append(swap, shopWords[i], s)
	}
	r := strings.NewReplacer(swap...)
	each := func(in []string) []string {
		out := make([]string, len(in))
		for i, s := range in {
			out[i] = r.Replace(s)
		}
		return out
	}
	p.Say, p.Fact, p.Then, p.Coach = r.Replace(p.Say), r.Replace(p.Fact), each(p.Then), each(p.Coach)
	p.Change, p.After, p.Stops, p.Quick = r.Replace(p.Change), each(p.After), each(p.Stops), r.Replace(p.Quick)
	return p
}

// takes refuses any connection but the Stripe sandbox's (sayConnection), and
// one of this run's shops, signed in to, for its one look. A shop is signed in
// to first and its tools are asked for after, so it may name none yet.
func (p *sayPhone) takes(g testaccount.Grant) error {
	if !slices.Contains(p.shops, g.Request.Server) {
		return sayConnection(g)
	}
	if g.Request.Kind == "api_key" {
		return errors.New("-say: a shop is signed in to, never given a key: nothing was approved")
	}
	for _, t := range g.Request.Tools {
		if t.Tool != sayShopTool {
			return fmt.Errorf("-say doesn't connect a shop's %s: nothing was approved", t.Tool)
		}
	}
	return nil
}

// SignInTo signs the person in to one of this run's shops, as the app does from
// a sign-in card: at planque, with nothing of a Card approved. ours is false for
// any other app, whose sign-in is a person's to make.
func (p *sayPhone) SignInTo(ctx context.Context, grant string) (ours bool, err error) {
	g, err := p.keys.Grant(ctx, grant)
	if err != nil {
		return false, err
	}
	if !slices.Contains(p.shops, g.Request.Server) {
		return false, nil
	}
	if err := p.takes(g); err != nil {
		return true, err
	}
	if g.SignedIn {
		return true, errors.New("a sign-in card for a shop already signed in to: answering it would approve its tools, and count as a sign-in")
	}
	if p.tap {
		_, err := p.tapped(ctx, g)
		return true, err
	}
	if _, err := p.keys.ApproveAndSignIn(ctx, g); err != nil {
		return true, err
	}
	p.signedInto("on its sign-in card")
	return true, nil
}

func (p *sayPhone) approved(what string) { p.yeses++; p.did = append(p.did, "approved "+what) }
func (p *sayPhone) signedInto(where string) {
	p.signIns++
	p.did = append(p.did, "signed in to an app, "+where)
}

// tapped signs the person in by their tap, which is no approval of theirs.
func (p *sayPhone) tapped(ctx context.Context, g testaccount.Grant) (string, error) {
	if _, err := p.keys.TapSignIn(ctx, g); err != nil {
		return "", err
	}
	p.signedInto("by a tap, with nothing signed: pending while its page was open")
	return "listed", nil
}

// signsInFirst is whether g is one of this run's shops that nobody signed in to
// yet: approving it opens its sign-in.
func (p *sayPhone) signsInFirst(g testaccount.Grant) bool {
	return !g.SignedIn && g.Request.Kind != "api_key" && slices.Contains(p.shops, g.Request.Server)
}

// OpensSignIn is whether an approval card is for a shop to sign in to, whose
// tools are chosen after: such a card names none.
func (p *sayPhone) OpensSignIn(ctx context.Context, grant string) (bool, error) {
	g, err := p.keys.Grant(ctx, grant)
	if err != nil {
		return false, err
	}
	return p.signsInFirst(g), p.takes(g)
}

// approveThenSignIn is what the app does from an approval card for an app nobody
// signed in to: the approval, then the app's sign-in. It costs the person both.
func (p *sayPhone) approveThenSignIn(ctx context.Context, g testaccount.Grant, body json.RawMessage) (string, error) {
	if !shownDigest(body, g) {
		return "", errors.New("the connection isn't the one the card showed: nothing was approved")
	}
	if p.tap {
		return p.tapped(ctx, g)
	}
	said, err := p.keys.ApproveAndSignIn(ctx, g)
	if err != nil {
		return "", err
	}
	p.approved("an app, on its approval card (" + g.Signs() + ")")
	p.gave(g)
	p.signedInto("after that approval")
	if strings.Contains(said, "confirmed: listed") {
		return "listed", nil
	}
	return "connected", nil
}

// shownDigest is whether an approve body carries the digest of g as it is now.
func shownDigest(body json.RawMessage, g testaccount.Grant) bool {
	var shown struct {
		Digest string `json:"digest"`
	}
	return json.Unmarshal(body, &shown) == nil && shown.Digest != "" && shown.Digest == g.Digest
}

// draftGrants are the connections a signed draft names: what its one approval
// connects.
func draftGrants(draft map[string]any) []string {
	var out []string
	for _, c := range jsonList(draft["connections"]) {
		if id, _ := c["grant"].(string); id != "" {
			out = append(out, id)
		}
	}
	return out
}

// tookOf is what a part of the run took of the person, and each step of it in order.
type tookOf struct {
	signIns, keys, yeses int
	did                  []string
}

func (p *sayPhone) took() tookOf { return tookOf{p.signIns, p.gaveKeys, p.yeses, p.did} }

// since is what came after before.
func (t tookOf) since(before tookOf) tookOf {
	return tookOf{t.signIns - before.signIns, t.keys - before.keys, t.yeses - before.yeses, t.did[len(before.did):]}
}

func writeTook(w io.Writer, who string, t tookOf) {
	fmt.Fprintf(w, "  %s: %d sign-in(s), %d key(s), %d approval(s)\n", who, t.signIns, t.keys, t.yeses)
	for _, d := range t.did {
		fmt.Fprintf(w, "    %s\n", d)
	}
}

// writeYeses says what the job took of the person, and what it connected: each
// app now connected, held against the ones the signed drafts name.
func writeYeses(w io.Writer, p *sayPhone, onCard []string, now []testaccount.Grant) {
	writeTook(w, "the person", p.took())
	in, beside := 0, 0
	for _, g := range now {
		if sayConnected([]testaccount.Grant{g}) == 0 {
			continue
		}
		if in++; !slices.Contains(onCard, g.ID) {
			beside++
		}
	}
	fmt.Fprintf(w, "  connected: %d app(s); the signed draft names %d; connected and not named there: %d\n", in, len(onCard), beside)
}
