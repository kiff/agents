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
	"github.com/kiff/agents/tool"
)

// Card is one KIFF Card in force that an agent holds, as KIFF's list (GET
// /v1/me/mandates?include=use) gives it to the agent's own key, at its
// current revision from the Card's statement. Its terms are KIFF's own,
// passed on as they came: what it grants, what it sums, its count lines
// with their room now, and what an exceeded call does.
type Card struct {
	ID         string          `json:"id"`
	Revision   int             `json:"revision"`
	Grants     json.RawMessage `json:"grants"`
	Aggregates json.RawMessage `json:"aggregates"`
	Limits     json.RawMessage `json:"limits"`
	OnExceed   string          `json:"on_exceed"`
}

// ListedTool is one tool KIFF's gateway lists to the agent: its name,
// whether the gateway marks it read only, and its vendor name as the gateway
// lists it from KIFF's record ("" when it lists none).
type ListedTool struct {
	Name       string `json:"name"`
	ReadOnly   bool   `json:"read_only"`
	VendorTool string `json:"vendor_tool,omitempty"`
}

// InForce is what an agent runs under, read with its own key: its Cards in
// force and the tools its gateway lists to it.
type InForce struct {
	Cards []Card       `json:"cards"`
	Tools []ListedTool `json:"tools"`
}

// maxCards bounds the list read: more than any account holds.
const maxCards = 4 << 20

// ReadCards asks KIFF for the Cards in force the key's agent holds, each at
// its current revision. KIFF answers an agent's key with its own Cards
// only. A Card listed but not in force is left out. Any answer that isn't
// KIFF's list, a Card with no id or no grants list, or a statement with no
// revision, is an error, never a shorter list, and the key never appears in
// one.
func ReadCards(ctx context.Context, hc *http.Client, apiURL, key string) ([]Card, error) {
	if hc == nil {
		hc = http.DefaultClient
	}
	base := strings.TrimSuffix(apiURL, "/")
	var list struct {
		Mandates *[]struct {
			ID         string          `json:"id"`
			Active     bool            `json:"active"`
			Grants     json.RawMessage `json:"grants"`
			Aggregates json.RawMessage `json:"aggregates"`
			Limits     json.RawMessage `json:"limits"`
			OnExceed   string          `json:"on_exceed"`
		} `json:"mandates"`
	}
	if err := getJSON(ctx, hc, base+"/v1/me/mandates?include=use", key, maxCards, &list); err != nil {
		return nil, fmt.Errorf("kiff: cards: %w", err)
	}
	if list.Mandates == nil {
		return nil, errors.New("kiff: cards: not an answer KIFF gives")
	}
	out := []Card{}
	for _, m := range *list.Mandates {
		if !m.Active {
			continue
		}
		if m.ID == "" || !isArray(m.Grants) {
			return nil, errors.New("kiff: cards: a Card in force with no id or no grants")
		}
		rev, err := readRevision(ctx, hc, base, key, m.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, Card{ID: m.ID, Revision: rev, Grants: m.Grants, Aggregates: orEmpty(m.Aggregates), Limits: orEmpty(m.Limits), OnExceed: m.OnExceed})
	}
	return out, nil
}

// readRevision is a Card's current revision: the highest its statement
// lists. None is an error.
func readRevision(ctx context.Context, hc *http.Client, base, key, id string) (int, error) {
	var s struct {
		Revisions []struct {
			Revision int `json:"revision"`
		} `json:"revisions"`
	}
	if err := getJSON(ctx, hc, base+"/v1/me/mandates/"+url.PathEscape(id)+"/statement", key, maxCards, &s); err != nil {
		return 0, fmt.Errorf("kiff: cards: %s's statement: %w", id, err)
	}
	rev := 0
	for _, r := range s.Revisions {
		rev = max(rev, r.Revision)
	}
	if rev < 1 {
		return 0, fmt.Errorf("kiff: cards: KIFF keeps no revision of %s", id)
	}
	return rev, nil
}

// getJSON reads a 200's JSON body into v with the key as bearer. Any other
// status is an error naming it, with the key scrubbed.
func getJSON(ctx context.Context, hc *http.Client, u, key string, limit int64, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := hc.Do(req)
	if err != nil {
		return scrub(err, key)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return scrub(err, key)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(scrub(errors.New(string(b[:min(len(b), 512)])), key).Error()))
	}
	if int64(len(b)) > limit {
		return errors.New("the answer is too large")
	}
	if err := json.Unmarshal(b, v); err != nil {
		return errors.New("not an answer KIFF gives")
	}
	return nil
}

func isArray(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return strings.HasPrefix(s, "[")
}

// orEmpty is a list KIFF left out or sent as null, as an empty list: a
// Card with no sums or no count lines has none.
func orEmpty(raw json.RawMessage) json.RawMessage {
	if s := strings.TrimSpace(string(raw)); s == "" || s == "null" {
		return json.RawMessage("[]")
	}
	return raw
}

// ListedTools are the tools the gateway at gateway lists to the agent whose
// key is key, by name, each read only when the gateway marks it so.
func ListedTools(ctx context.Context, hc *http.Client, gateway, key string) ([]ListedTool, error) {
	tools, err := New(gateway, key, hc).Tools(ctx)
	if err != nil {
		return nil, fmt.Errorf("kiff: tools: %w", scrub(err, key))
	}
	out := make([]ListedTool, 0, len(tools))
	for _, t := range tools {
		lt := ListedTool{Name: t.Spec().Name, ReadOnly: t.Access() == tool.Read}
		if g, ok := t.(*gatewayTool); ok {
			lt.VendorTool = g.vendor
		}
		out = append(out, lt)
	}
	return out, nil
}

// InForceReader reads what an agent runs under with the agent's own KIFF
// key (ReadCards, ListedTools from the gateway its definition names): the
// runtime's server.Server.InForce.
func InForceReader(agents registry.Agents, secrets registry.Secrets, hc *http.Client, apiURL string) func(ctx context.Context, tenant, agent string) (InForce, error) {
	return func(ctx context.Context, tenant, agent string) (InForce, error) {
		d, err := agents.Get(ctx, tenant, agent)
		if err != nil {
			return InForce{}, fmt.Errorf("kiff: in force: the agent: %v", err)
		}
		key, err := secrets.Key(ctx, tenant, d.KeyRef)
		if err != nil {
			return InForce{}, fmt.Errorf("kiff: in force: the agent's KIFF key: %v", err)
		}
		cards, err := ReadCards(ctx, hc, apiURL, key)
		if err != nil {
			return InForce{}, err
		}
		tools, err := ListedTools(ctx, hc, d.Gateway, key)
		if err != nil {
			return InForce{}, err
		}
		return InForce{Cards: cards, Tools: tools}, nil
	}
}
