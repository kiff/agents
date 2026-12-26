package server

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/kiff/agents/run"
)

// Pay is KIFF's word on one of a run's pay calls, as GET
// /agents/{id}/runs/{run_id}/pays/{proposal} answers it: the same fields as
// KIFF's GET /v1/me/pays/{proposal} (kiff.Pay), what was paid among them.
// Ended is the step a pay that bought nothing ended at, from kiff.PayEnded's
// list, or absent.
type Pay struct {
	Proposal string `json:"proposal"`
	Status   string `json:"status"`
	Asked    bool   `json:"asked"`
	Money    string `json:"money,omitempty"`
	Paid     *Paid  `json:"paid,omitempty"`
	Ended    string `json:"ended,omitempty"`
}

// Paid is what was paid and at which shop, as KIFF gave it (kiff.Paid).
type Paid struct {
	Amount   int64  `json:"amount"`
	Scale    int    `json:"scale"`
	Currency string `json:"currency"`
	Shop     string `json:"shop"`
}

// ErrNoPay is KIFF's answer that the agent has no pay call by that id.
var ErrNoPay = errors.New("server: no such pay")

// checkoutPay is planque's tool that pays a checkout: browse_pay, or KIFF's
// name for it, browse_pay and the grant's suffix.
var checkoutPay = regexp.MustCompile(`^browse_pay(_[a-z0-9]+)?$`)

// getPay is GET /agents/{id}/runs/{run_id}/pays/{proposal}: KIFF's word on a
// pay call the run made and that went through at the gateway (run.Done,
// with KIFF's key for it as its invocation), read with the agent's own key.
// Only a pay of that run is read: any other id, the agent's or not, is the
// same 404, and so is KIFF's own 404. A failed read is an error, never a
// status.
func (s *Server) getPay(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	if s.Pays == nil {
		return 0, nil, run.ErrNotFound
	}
	q, err := readerOf(r)
	if err != nil {
		return 0, nil, err
	}
	rn, err := s.agentRun(ctx, c, r)
	if err != nil {
		return 0, nil, err
	}
	if !readBy(rn, q) {
		return 0, nil, run.ErrNotFound
	}
	proposal := r.PathValue("proposal")
	if !madePay(rn, proposal) {
		return 0, nil, run.ErrNotFound
	}
	p, err := s.Pays(ctx, c.Tenant, rn.Agent, proposal)
	if errors.Is(err, ErrNoPay) {
		return 0, nil, run.ErrNotFound
	}
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, p, nil
}

// madePay reports whether proposal is KIFF's key for a checkout pay the run
// made that went through at the gateway.
func madePay(rn run.Run, proposal string) bool {
	if proposal == "" {
		return false
	}
	for _, d := range rn.Done {
		if d.Invocation == proposal && checkoutPay.MatchString(d.Tool) {
			return true
		}
	}
	return false
}
