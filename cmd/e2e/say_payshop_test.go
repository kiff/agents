package main

import (
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

const payHost = "shop.example.com"

func browserGrant(driver string, sites []string, tools ...string) testaccount.Grant {
	var g testaccount.Grant
	g.Request.Kind, g.Request.Browser.Driver, g.Request.Browser.Sites = "browser", driver, sites
	for _, t := range tools {
		g.Request.Tools = append(g.Request.Tools, testaccount.GrantTool{Tool: t})
	}
	return g
}

// A run gives its yes to planque's own browser on the plan's shop, and to no other browser, site or tool.
func TestABrowserIsConnectedToThePlansShopAlone(t *testing.T) {
	buying := []string{"browse_open", "browse_act", "browse_checkout", "browse_pay"}
	p := &sayPhone{buysAt: payHost}
	if err := p.takes(browserGrant("", []string{payHost}, buying...)); err != nil {
		t.Fatal(err)
	}
	for name, g := range map[string]testaccount.Grant{
		"any site":              browserGrant("", nil, buying...),
		"another site":          browserGrant("", []string{"other.example.com"}, buying...),
		"one more site":         browserGrant("", []string{payHost, "other.example.com"}, buying...),
		"the person's Chrome":   browserGrant("extension", []string{payHost}, buying...),
		"no tool":               browserGrant("", []string{payHost}),
		"a tool that isn't its": browserGrant("", []string{payHost}, "browse_open", "send_email"),
	} {
		if p.takes(g) == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if (&sayPhone{}).takes(browserGrant("", nil, buying...)) == nil {
		t.Error("a plan that names no shop to buy from connected a browser")
	}
}

// The shop's address comes from the run's environment, and a plan that buys never says yes to a purchase.
func TestAPlanThatBuysNamesItsShopAndApprovesNoPurchase(t *testing.T) {
	plan, err := readSayPlan([]byte(`{"row":"r1","zone":"Europe/Paris","say":"Buy our paper at {pay-shop}.","fact":"One box."}`))
	if err != nil || !plan.buys() {
		t.Fatalf("buys %v, %v", plan.buys(), err)
	}
	if got := plan.at(nil, "https://"+payHost+"/").Say; got != "Buy our paper at https://"+payHost+"/." {
		t.Errorf("said %q", got)
	}
	if _, err := readSayPlan([]byte(`{"row":"r1","zone":"Europe/Paris","say":"Buy our paper at {pay-shop}.","fact":"One box.","then":["Buy one."],"yes":true}`)); err == nil || !strings.Contains(err.Error(), "yes to a purchase") {
		t.Errorf("a plan that says yes to a purchase: %v", err)
	}
	if _, host, err := sayPayShop("https://" + payHost + "/"); err != nil || host != payHost {
		t.Errorf("host %q, %v", host, err)
	}
	for _, bad := range []string{"", "http://" + payHost, "https://" + payHost + ":8443/", "shop"} {
		if _, _, err := sayPayShop(bad); err == nil {
			t.Errorf("%q taken as the shop", bad)
		}
	}
}
