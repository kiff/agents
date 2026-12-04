package server

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/kiff/agents/run"
)

// InForce is what an agent runs under, as GET /agents/{id}/cards answers it:
// the KIFF Cards in force it holds, each at its current revision with KIFF's
// terms as they came, and the tools KIFF's gateway lists to it. The same
// fields as kiff.InForce.
type InForce struct {
	Cards []InForceCard `json:"cards"`
	Tools []ListedTool  `json:"tools"`
}

// InForceCard is one Card in force (kiff.Card).
type InForceCard struct {
	ID         string          `json:"id"`
	Revision   int             `json:"revision"`
	Grants     json.RawMessage `json:"grants"`
	Aggregates json.RawMessage `json:"aggregates"`
	Limits     json.RawMessage `json:"limits"`
	OnExceed   string          `json:"on_exceed"`
}

// ListedTool is one tool the gateway lists to the agent (kiff.ListedTool).
type ListedTool struct {
	Name     string `json:"name"`
	ReadOnly bool   `json:"read_only"`
	// VendorTool is the tool's own name at its vendor, as KIFF's gateway
	// lists it from KIFF's record; "" when it lists none.
	VendorTool string `json:"vendor_tool,omitempty"`
}

// getInForce is GET /agents/{id}/cards: what the agent runs under, read
// with its own KIFF key, so tafs cloud can judge an install the owner isn't
// there to sign (tafs' Install line B) without the owner's session. Read as
// the service only, and only by tafs cloud's own role (KeyWriters, the role
// that writes the tafs' keys): any other caller of the API, a run among
// them, gets the same 404 as no route. A failed read is an error, never an
// empty list: no Card read is never no Card.
func (s *Server) getInForce(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	if s.InForce == nil || s.keyWriter(c) != nil {
		return 0, nil, run.ErrNotFound
	}
	if err := asService(r); err != nil {
		return 0, nil, err
	}
	id := r.PathValue("id")
	if _, err := s.Agents.Get(ctx, c.Tenant, id); err != nil {
		return 0, nil, err
	}
	v, err := s.InForce(ctx, c.Tenant, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, v, nil
}
