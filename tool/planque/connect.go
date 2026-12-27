package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/kiff/agents/drafts"
)

// DraftConnector has planque connect the apps that a taf's approved draft
// names (drafts.Service.Planque): POST
// /v1/accounts/{tenant}/drafts/{draft}/connect, with the taf's own KIFF key,
// sending nothing but the draft. planque reads the approval from KIFF and
// checks who signed it; the caller is never believed. It is no tool, so no
// model reaches it.
func DraftConnector(hc *http.Client, base string) drafts.Planque {
	c := *hc
	// Never followed: a redirect would carry the key to wherever the answer pointed.
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return draftConnector{hc: &c, base: strings.TrimSuffix(base, "/")}
}

type draftConnector struct {
	hc   *http.Client
	base string
}

// ConnectDraft answers what planque said of each app. In planque's own words
// a 403 is an approval that doesn't check, and a 404 one that names no app.
// An error is anything else, and says nothing of any app.
func (d draftConnector) ConnectDraft(ctx context.Context, tenant, draft, key string) (drafts.Connected, error) {
	u := d.base + "/v1/accounts/" + url.PathEscape(tenant) + "/drafts/" + url.PathEscape(draft) + "/connect"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader("{}"))
	if err != nil {
		return drafts.Connected{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	res, err := d.hc.Do(req)
	if err != nil {
		return drafts.Connected{}, fmt.Errorf("planque: connecting a draft's apps: %v", scrubKey(err, key))
	}
	defer res.Body.Close()
	var out struct {
		Connections []drafts.Connection `json:"connections"`
		Error       string              `json:"error"`
	}
	read := json.NewDecoder(io.LimitReader(res.Body, 256<<10)).Decode(&out)
	said := read == nil && out.Error != ""
	switch {
	case res.StatusCode == http.StatusForbidden && said:
		return drafts.Connected{Outcome: drafts.ConnectRefused}, nil
	case res.StatusCode == http.StatusNotFound && said:
		return drafts.Connected{Outcome: drafts.ConnectNone}, nil
	case res.StatusCode != http.StatusOK:
		return drafts.Connected{}, fmt.Errorf("planque: connecting a draft's apps answered %d", res.StatusCode)
	case read != nil || out.Connections == nil:
		return drafts.Connected{}, fmt.Errorf("planque: connecting a draft's apps: an answer that can't be read")
	}
	for i, c := range out.Connections {
		// A word planque adds later is never taken for connected: it's asked again.
		if c.Status != "connected" && c.Status != "changed" {
			out.Connections[i].Status = "failed"
		}
	}
	return drafts.Connected{Outcome: drafts.ConnectAnswered, Apps: out.Connections}, nil
}
