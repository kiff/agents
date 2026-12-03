package kiff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/kiff/agents/registry"
)

// Pay is KIFF's word on one of an agent's own pay calls (GET
// /v1/me/pays/{proposal}): its status as KIFF's purchase case reads it
// (sending, done, refused_by_tool or unknown), whether KIFF asked the owner
// what happened, and, once done, whether the money is captured, only
// authorized, or differs from the payment approved (captured past what was
// authorized, or with no authorization). It holds no amount and no shop.
type Pay struct {
	Proposal string `json:"proposal"`
	Status   string `json:"status"`
	Asked    bool   `json:"asked"`
	Money    string `json:"money,omitempty"`
}

// ErrNoPay is KIFF's 404: no pay call of this agent by that id.
var ErrNoPay = errors.New("kiff: no such pay")

// payStatuses and payMoney are the values KIFF answers; anything else is
// an answer KIFF doesn't give.
var (
	payStatuses = map[string]bool{"sending": true, "done": true, "refused_by_tool": true, "unknown": true}
	payMoney    = map[string]bool{"": true, "captured": true, "authorized": true, "differs": true}
)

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
