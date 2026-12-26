package kiff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/undrawn"
)

// Pay is KIFF's word on one of an agent's own pay calls (GET
// /v1/me/pays/{proposal}): its status as KIFF's purchase case reads it
// (sending, done, refused_by_tool or unknown), whether KIFF asked the owner
// what happened, and, once done, whether the money is captured, only
// authorized, or differs from the payment approved (captured past what was
// authorized, or with no authorization), and, for a pay its case ended not
// bought, the step planque's pay task ended it at (PayEnded). Paid is, beside
// a Money, what was paid and at which shop, and only whole.
type Pay struct {
	Proposal string `json:"proposal"`
	Status   string `json:"status"`
	Asked    bool   `json:"asked"`
	Money    string `json:"money,omitempty"`
	Paid     *Paid  `json:"paid,omitempty"`
	Ended    string `json:"ended,omitempty"`
}

// Paid is a pay's sum, in the currency's smallest unit with how many decimals
// that has (250 and 2 for 2.50), by the card's own events, and the shop, by
// the name its order was drawn with. The name came from the shop's page, and
// KIFF gives it as a name and no more: it's shown, and nothing is decided by it.
type Paid struct {
	Amount   int64  `json:"amount"`
	Scale    int    `json:"scale"`
	Currency string `json:"currency"`
	Shop     string `json:"shop"`
}

// currencyCode is a currency's own code, and maxShop the longest shop's name
// KIFF gives, in characters.
var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

const maxShop = 60

// whole reports whether p says all of a payment, as KIFF gives one. The shop's
// name is the shop's own text beside a sum: one that breaks the line or turns
// its direction could make it read as another sum or shop.
func (p *Paid) whole() bool {
	return p != nil && p.Amount > 0 && p.Scale >= 0 && p.Scale <= 4 && currencyCode.MatchString(p.Currency) &&
		strings.TrimSpace(p.Shop) != "" && utf8.RuneCountInString(p.Shop) <= maxShop && !strings.ContainsFunc(p.Shop, undrawn.Is)
}

// ErrNoPay is KIFF's 404: no pay call of this agent by that id.
var ErrNoPay = errors.New("kiff: no such pay")

// payStatuses and payMoney are the values KIFF answers; anything else is
// an answer KIFF doesn't give.
var (
	payStatuses = map[string]bool{"sending": true, "done": true, "refused_by_tool": true, "unknown": true}
	payMoney    = map[string]bool{"": true, "captured": true, "authorized": true, "differs": true}
)

// PayEnded is every step KIFF may name as where a pay that bought nothing
// ended (KIFF's contract.PayEndedStep, planque's payjob.Ended): the pay
// task's own two, before the browser worker runs, and the worker's steps
// before anything is clicked. A step's name only, never a page's words.
// KIFF's contract/testdata/pay-ended.json is the list; a test holds this one
// to it, name for name, from a copy in testdata.
var PayEnded = map[string]bool{
	"card_unread": true, "card_not_this_case": true,
	"busy": true, "case_not_fillable": true, "no_pay_guard": true, "not_approved": true, "egress": true, "off_site": true,
	"chrome_missing": true, "profile_dir": true, "profile_sweep": true, "proxy": true, "core_dumps": true,
	"chrome_start": true, "attach": true, "open": true, "redirected": true, "checkout_differs": true, "address": true,
	"pay_control": true, "payment_frame": true, "fill": true, "read_again": true, "checkout_changed": true,
	"address_after_fill": true, "pay_control_changed": true, "arm": true,
}

// ReadPay asks KIFF for the key's agent's pay call proposal, with that
// agent's own key. A 404 is ErrNoPay; any other answer but a 200 that reads
// as a Pay for that proposal is an error, and the key never appears in one.
func ReadPay(ctx context.Context, hc *http.Client, apiURL, key, proposal string) (Pay, error) {
	if hc == nil {
		hc = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(apiURL, "/")+"/v1/me/pays/"+url.PathEscape(proposal), nil)
	if err != nil {
		return Pay{}, fmt.Errorf("kiff: pay: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := hc.Do(req)
	if err != nil {
		return Pay{}, fmt.Errorf("kiff: pay: %w", scrub(err, key))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return Pay{}, ErrNoPay
	default:
		return Pay{}, fmt.Errorf("kiff: pay: %s: %s", resp.Status, strings.TrimSpace(scrub(errors.New(string(b)), key).Error()))
	}
	var p Pay
	if err := json.Unmarshal(b, &p); err != nil || p.Proposal != proposal || !payStatuses[p.Status] || !payMoney[p.Money] ||
		(p.Money != "" && p.Status != "done") {
		return Pay{}, errors.New("kiff: pay: not an answer KIFF gives")
	}
	// Why a pay bought nothing is kept only as a step on the list, and only
	// on a pay KIFF says was refused: anything else is dropped, never passed
	// on, and the pay's status stands as KIFF gave it.
	if p.Status != "refused_by_tool" || !PayEnded[p.Ended] {
		p.Ended = ""
	}
	// What was paid stands beside a money and only whole, else it's dropped the
	// same way: the pay went through, and nobody is told a sum KIFF didn't give.
	if p.Money == "" || !p.Paid.whole() {
		p.Paid = nil
	}
	return p, nil
}

// PayReader reads an agent's pay call with the agent's own KIFF key
// (ReadPay): the runtime's server.Server.Pays.
func PayReader(agents registry.Agents, secrets registry.Secrets, hc *http.Client, apiURL string) func(ctx context.Context, tenant, agent, proposal string) (Pay, error) {
	return func(ctx context.Context, tenant, agent, proposal string) (Pay, error) {
		d, err := agents.Get(ctx, tenant, agent)
		if err != nil {
			return Pay{}, fmt.Errorf("kiff: pay: the agent: %v", err)
		}
		key, err := secrets.Key(ctx, tenant, d.KeyRef)
		if err != nil {
			return Pay{}, fmt.Errorf("kiff: pay: the agent's KIFF key: %v", err)
		}
		return ReadPay(ctx, hc, apiURL, key, proposal)
	}
}
