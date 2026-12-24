package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// coachToolsAt is Coach's own tools as tafs cloud says they stand (GET /v1/setup): given, or the next request to sign for them.
type coachToolsAt struct {
	State   string `json:"state"`
	Early   bool   `json:"talks_first"`
	Connect *struct {
		Body json.RawMessage `json:"body"`
	} `json:"connect"`
	Card *struct {
		Body json.RawMessage `json:"body"`
	} `json:"card"`
}

// coachToolsReads is how many times the tools are read before a run gives up: two to sign for, and the rest for tafs cloud to
// see that the taf is ready, which is when it offers them.
const coachToolsReads = 12

// giveCoachTools gives Coach its tools as the person's phone does: the list of tools signed first, then Coach's Cards, each as
// tafs cloud writes it and each held to what it may be. It ends once tafs cloud says that Coach has them.
func giveCoachTools(ctx context.Context, cloud, gateway, kiff *client, tafs string, wait func(context.Context) error, out io.Writer) error {
	server := strings.TrimRight(tafs, "/") + "/v1/mcp"
	connected, carded := 0, 0
	for range coachToolsReads {
		at, err := readCoachTools(ctx, cloud)
		if err != nil {
			return err
		}
		switch {
		case at.State == "given" && !at.Early:
			if connected+carded == 0 {
				return errors.New("Coach had its tools before they were given")
			}
			fmt.Fprintf(out, "  Coach's own tools: given, %d tools and %d Cards signed\n", connected, carded)
			return nil
		case at.State == "to_give" && at.Connect != nil && connected == 0:
			if connected, err = coachBatch(at.Connect.Body, server); err != nil {
				return err
			}
			if err := sendSigned(ctx, gateway, testaccount.GatewayBatchPath, at.Connect.Body); err != nil {
				return fmt.Errorf("connecting Coach's tools: %w", err)
			}
			continue
		case at.State == "to_give" && at.Card != nil && carded == 0:
			if carded, err = coachCardsIn(at.Card.Body); err != nil {
				return err
			}
			if err := sendSigned(ctx, kiff, "/v1/me/agent-drafts", at.Card.Body); err != nil {
				return fmt.Errorf("Coach's Cards: %w", err)
			}
			continue
		case at.State != "to_give" && at.State != "given":
			return fmt.Errorf("Coach's tools can't be given: tafs cloud says %q", at.State)
		}
		if err := wait(ctx); err != nil {
			return err
		}
	}
	return fmt.Errorf("Coach's tools were never all given: %d tools and %d Cards signed", connected, carded)
}

func readCoachTools(ctx context.Context, cloud *client) (coachToolsAt, error) {
	var out struct {
		Tools coachToolsAt `json:"tools"`
	}
	a, err := cloud.Do(ctx, http.MethodGet, "/v1/setup", nil)
	if err == nil {
		err = a.Err()
	}
	if err == nil {
		err = json.Unmarshal([]byte(a.Raw), &out)
	}
	if err != nil {
		return coachToolsAt{}, fmt.Errorf("Coach's tools couldn't be read: %w", err)
	}
	return out.Tools, nil
}

// coachBatch counts the tools in the list the phone signs, and refuses one that isn't tafs cloud's own here.
func coachBatch(body json.RawMessage, server string) (int, error) {
	var b struct {
		Connections []struct {
			Name     string `json:"name"`
			URL      string `json:"url"`
			Audience string `json:"audience"`
			Mode     string `json:"mode"`
			Control  bool   `json:"control"`
		} `json:"connections"`
	}
	if err := json.Unmarshal(body, &b); err != nil || len(b.Connections) == 0 {
		return 0, errors.New("Coach's list of tools can't be read: nothing was signed")
	}
	for _, c := range b.Connections {
		if c.URL != server || c.Audience != server || c.Mode != "verify" || !c.Control {
			return 0, fmt.Errorf("Coach's list has %q, which isn't tafs cloud's own here: nothing was signed", c.Name)
		}
	}
	return len(b.Connections), nil
}

// coachCardsIn counts the Cards in Coach's draft, and refuses a draft for another agent.
func coachCardsIn(body json.RawMessage) (int, error) {
	var d struct {
		Agent string `json:"agent_id"`
		Cards []struct {
			Subject string `json:"subject"`
		} `json:"cards"`
	}
	if err := json.Unmarshal(body, &d); err != nil || len(d.Cards) == 0 {
		return 0, errors.New("Coach's Cards can't be read: nothing was signed")
	}
	if d.Agent != testaccount.SetupAgentID {
		return 0, errors.New("the Cards aren't Coach's: nothing was signed")
	}
	for _, c := range d.Cards {
		if c.Subject != d.Agent {
			return 0, errors.New("one of the Cards isn't Coach's: nothing was signed")
		}
	}
	return len(d.Cards), nil
}

func sendSigned(ctx context.Context, c *client, path string, body json.RawMessage) error {
	a, err := c.Do(ctx, http.MethodPost, path, body)
	if err != nil {
		return err
	}
	return a.Err()
}

// takeCoachTools takes Coach's Cards back, so that the next run finds a person who hasn't given Coach its tools. With no Card in
// force, tafs cloud asks for them anew.
func takeCoachTools(ctx context.Context, kiff kiffDoer, out io.Writer) error {
	a, err := kiff.Do(ctx, http.MethodGet, "/v1/me/mandates", nil)
	if err == nil {
		err = a.Err()
	}
	var l struct {
		Cards []struct {
			ID      string `json:"id"`
			Subject string `json:"subject"`
			Active  bool   `json:"active"`
		} `json:"mandates"`
	}
	if err == nil {
		err = json.Unmarshal([]byte(a.Raw), &l)
	}
	if err != nil {
		return fmt.Errorf("Coach's Cards couldn't be read: %w", err)
	}
	n := 0
	for _, c := range l.Cards {
		if !c.Active || c.Subject != testaccount.SetupAgentID {
			continue
		}
		r, err := kiff.Do(ctx, http.MethodPost, "/v1/me/mandates/"+url.PathEscape(c.ID)+"/revoke", nil)
		if err == nil {
			err = r.Err()
		}
		if err != nil {
			return fmt.Errorf("taking Coach's Cards back: %w", err)
		}
		n++
	}
	if n > 0 {
		fmt.Fprintf(out, "  Coach's own tools: %d Cards taken back\n", n)
	}
	return nil
}
