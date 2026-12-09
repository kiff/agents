package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/planque"
)

// caller is the planque tool, as describeReadBack calls it.
type caller interface {
	Call(context.Context, json.RawMessage) (tool.Result, error)
}

// describeApp is one of the fake vendor's apps as Coach is told of it: where
// its key goes, and the operations planque reviewed for it, the only ones its
// describe may list.
type describeApp struct {
	header string
	listed []string
}

// describeApps are the fake vendor's four apps. Their operations are copied
// from kiff/planque internal/planque/eval_apps.go (evalAppKeys): when planque's
// rows change, these change with them.
var describeApps = map[string]describeApp{
	"sheets":  {"X-Sheets-Key", []string{"getSheet", "listRows"}},
	"desk":    {"X-Desk-Key", []string{"applyLabel", "fetchTicket", "postReply", "searchTickets"}},
	"mail":    {"X-Mail-Key", []string{"createDraft", "listMessages"}},
	"billing": {"X-Billing-Key", []string{"create_invoice", "list_orders"}},
}

// runDescribe is -describe <app>: what live planque's describe lists for one
// of the fake vendor's apps, asked as the test account's setup agent, the way
// Coach asks it: the app's own description and the address its operations
// start at. It holds when the operations listed are exactly the ones planque
// reviewed for the app, so a key request can name every one it was shown.
//
// It uses no model and makes no grant: describe keeps nothing, and costs one
// of the account's API reads for the day. The log is public: the operations'
// names, the total and what planque says it held back, never the vendor's
// address (the caller hides it) or anything else of the answer.
func runDescribe(ctx context.Context, apiBase, planqueBase string, cfg config, app string, out io.Writer) error {
	a, ok := describeApps[app]
	if !ok {
		return fmt.Errorf("-describe takes sheets, desk, mail or billing, not %q", app)
	}
	if cfg.vendor == "" || cfg.setupKey == "" {
		return errors.New("-describe: E2E_VENDOR and E2E_SETUP_KEY are required")
	}
	phone, err := testPhone(ctx, apiBase, planqueBase, cfg, "-describe")
	if err != nil {
		return err
	}
	pq := planque.New(planqueBase, phone.Tenant, cfg.setupKey, &http.Client{Timeout: 60 * time.Second})
	return describeReadBack(ctx, pq, vendorRoot(cfg.vendor), app, a, out)
}

// describeReadBack calls describe through the planque tool, as Setup does, and
// holds its listing to the app's reviewed operations.
func describeReadBack(ctx context.Context, pq caller, root, app string, a describeApp, out io.Writer) error {
	in, _ := json.Marshal(map[string]any{"action": "describe", "api": map[string]any{
		"url":  root + "/" + app + "/openapi.json",
		"base": root + "/" + app + "/v1",
		"auth": map[string]string{"in": "header", "name": a.header},
	}})
	r, err := pq.Call(ctx, in)
	if err != nil {
		return fmt.Errorf("%s: planque didn't answer describe: %w", app, err)
	}
	if r.IsError {
		fmt.Fprintf(out, "%s: planque refused describe: %s\n", app, oneLine(r.Text))
		return fmt.Errorf("%s: describe was refused", app)
	}
	line := describeLine(r.Text)
	fmt.Fprintf(out, "%s: %s\n", app, line)
	listed := describedNames(r.Text)
	slices.Sort(listed)
	want := slices.Clone(a.listed)
	slices.Sort(want)
	if !slices.Equal(listed, want) {
		return fmt.Errorf("%s: describe listed %s, and planque reviewed %s", app, strings.Join(listed, ", "), strings.Join(want, ", "))
	}
	fmt.Fprintf(out, "%s: equal, describe lists only the operations planque reviewed for it\n", app)
	return nil
}
