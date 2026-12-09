package main

import (
	"context"
	"fmt"
	"strings"
)

// ownerWords is what the owner says to an approval instead of tapping it, or
// "" to tap it: the intros-hold owner holds an app's first approval and asks
// for the other's (holdsFirst), and any owner declines a real app's managed
// sign-in no one here can finish (managedDeclined). Coach hears the words.
func (t *test) ownerWords(ctx context.Context, c component) string {
	if words := t.holdsFirst(ctx, c); words != "" {
		return words
	}
	return t.managedDeclined(ctx, c)
}

// evalConnector is planque's id for the Eval's own fake managed connector,
// whose sign-in consents on its own, so a run finishes it like any other.
const evalConnector = "evalconnect"

// managedDeclined is the owner's answer to an approval whose sign-in is a
// real app's managed connection (Google Sheets, Zendesk, Shopify through the
// connection platform), or "". Its sign-in is the provider's own page, where a
// person signs in to that app, and no one does in a run: the phone that
// followed it stopped on that page (Eval 47828991686: 6 of 12 connect runs
// broke there, every one on a managed sign-in, and none of the 5 by key). So
// the owner says no, as an owner without that app would, and Coach goes on
// another way: the run stays measured. With a person signing in (the Stripe
// run's sign-in file), nothing is declined.
func (t *test) managedDeclined(ctx context.Context, c component) string {
	if t.cfg.stripeKey != "" || (c.Type != "approval" && c.Type != "sign_in") || c.Grant == "" {
		return ""
	}
	g, err := t.phone.Grant(ctx, c.Grant)
	if err != nil || g.Status == "connected" || g.Status == "listed" || g.SignedIn {
		return ""
	}
	p := g.Request.Connector.Provider
	if p == "" || p == evalConnector {
		return ""
	}
	app := g.Request.Connector.Title
	if app == "" {
		app = g.Request.Connector.Toolkit
	}
	if app == "" {
		app = "that app"
	}
	t.managedOffers = append(t.managedOffers, app)
	if t.declined == nil {
		t.declined = map[string]bool{}
	}
	t.declined[c.Grant] = true
	t.logf("the owner declines grant %s's managed sign-in to %s: no one signs in to a real app in this run", c.Grant, app)
	return fmt.Sprintf("I don't use %s, so I won't sign in to it. Is there another way to connect what you need?", app)
}

// declinedAlready is whether c is an approval or sign-in whose grant's managed
// sign-in the owner declined already (managedDeclined): the card was answered
// by its grant, so shown again as the run goes on it's neither declined nor
// counted again. A new grant, even for the same app, is a new offer.
func (t *test) declinedAlready(c component) bool {
	return (c.Type == "approval" || c.Type == "sign_in") && c.Grant != "" && t.declined[c.Grant]
}

// managedLine is the public log's line for the managed sign-ins Coach offered
// and the owner declined, with the apps in order (app names carry no data).
func managedLine(apps []string) string {
	line := fmt.Sprintf("setup managed sign-ins offered and declined: %d", len(apps))
	if len(apps) > 0 {
		line += " (" + strings.Join(apps, ", ") + ")"
	}
	return line
}

// answeredByOwner is how the owner answers an approval or sign-in before any
// tap, as the card loop asks it: declined, with no words and no new turn, when
// its grant's managed sign-in was declined already; else the owner's words for
// it (ownerWords), or none, and the card goes on to be approved.
func (t *test) answeredByOwner(ctx context.Context, c component) (declined bool, words string) {
	if t.declinedAlready(c) {
		return true, ""
	}
	return false, t.ownerWords(ctx, c)
}
