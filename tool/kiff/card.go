package kiff

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/kiff/agents/registry"
)

// CardsOf is what the Cards of other, an agent of the account, let it do now, in KIFF's own words: the gateway's read-only
// kiff_card, which answers for another agent to Coach's key alone. Nothing is called against a Card.
func (c *Client) CardsOf(ctx context.Context, other string) (string, error) {
	var res struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := c.call(ctx, "tools/call", map[string]any{"name": "kiff_card", "arguments": map[string]any{"agent": other}}, &res); err != nil {
		return "", err
	}
	var says []string
	for _, b := range res.Content {
		if t := strings.TrimSpace(b.Text); t != "" {
			says = append(says, t)
		}
	}
	if res.IsError || len(says) == 0 {
		return "", errors.New("kiff: kiff_card didn't say what the agent's Cards are")
	}
	return strings.Join(says, "\n"), nil
}

// CardReader is CardsOf through the gateway of agent, with that agent's own KIFF key. hc bounds how long KIFF is waited for.
func CardReader(agents registry.Agents, secrets registry.Secrets, hc *http.Client) func(ctx context.Context, tenant, agent, other string) (string, error) {
	return func(ctx context.Context, tenant, agent, other string) (string, error) {
		d, err := agents.Get(ctx, tenant, agent)
		if err != nil {
			return "", fmt.Errorf("kiff: cards: the agent that asks: %v", err)
		}
		key, err := secrets.Key(ctx, tenant, d.KeyRef)
		if err != nil {
			return "", fmt.Errorf("kiff: cards: its KIFF key: %v", err)
		}
		return New(d.Gateway, key, hc).CardsOf(ctx, other)
	}
}
