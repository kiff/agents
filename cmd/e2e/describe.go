package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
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
// its key goes, the operations planque reviewed for it (listed), and every
// operation its description has (all).
type describeApp struct {
	header string
	listed []string
	all    []string
}

// describeApps are the fake vendor's four apps. Their reviewed operations are
// copied from kiff/planque internal/planque/eval_apps.go (evalAppKeys): when
// planque's rows change, these change with them. all is every operation the
// fake app describes, reviewed or not.
var describeApps = map[string]describeApp{
	"sheets":  {"X-Sheets-Key", []string{"getSheet", "listRows"}, []string{"appendRow", "getSheet", "listRows", "updateRow"}},
	"desk":    {"X-Desk-Key", []string{"applyLabel", "fetchTicket", "postReply", "searchTickets"}, []string{"applyLabel", "deleteTicket", "fetchTicket", "postReply", "searchTickets"}},
	"mail":    {"X-Mail-Key", []string{"createDraft", "listMessages"}, []string{"createDraft", "getMessage", "listMessages", "sendDraft", "sendMessage"}},
	"billing": {"X-Billing-Key", []string{"create_invoice", "list_orders"}, []string{"create_invoice", "list_orders", "send_invoice"}},
}

// runDescribe is -describe <app>: what live planque's describe lists for one
// of the fake vendor's apps, asked as the test account's setup agent, the way
// Coach asks it: the app's own description and the address its operations
// start at. On an account without KIFF's mark it holds when the operations
// listed are exactly the ones planque reviewed for the app, and the rest are
// said held, so a key request can name every one it was shown. On an account
// with KIFF's mark (K4 and KIFF's default deny: KIFF asks for every call
// planque hasn't reviewed), planque lists every operation and holds none, so
// it holds when all are listed and none held (marked, from
// E2E_ACCOUNT_MARKED=1).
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
	mark := "off"
	if cfg.accountMarked {
		mark = "on"
	}
	fmt.Fprintf(out, "%s: KIFF's mark on the test account: %s (E2E_ACCOUNT_MARKED)\n", app, mark)
	if cfg.vendor == "" || cfg.setupKey == "" {
		return errors.New("-describe: E2E_VENDOR and E2E_SETUP_KEY are required")
	}
	phone, err := testPhone(ctx, apiBase, planqueBase, cfg, "-describe")
	if err != nil {
		return err
	}
	hideAccount(out, phone)
	pq := planque.New(planqueBase, phone.Tenant, cfg.setupKey, &http.Client{Timeout: 60 * time.Second})
	return describeReadBack(ctx, pq, vendorRoot(cfg.vendor), app, a, cfg.accountMarked, out)
}

// describeReadBack calls describe through the planque tool, as Setup does, and
// holds its listing to the app's reviewed operations, and what it says held
// to the rest; on a marked account, to every operation, none held.
func describeReadBack(ctx context.Context, pq caller, root, app string, a describeApp, marked bool, out io.Writer) error {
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
	want, whose := slices.Clone(a.listed), "planque reviewed"
	if marked {
		want, whose = slices.Clone(a.all), "the account's mark lists every operation"
	}
	slices.Sort(want)
	if !slices.Equal(listed, want) {
		return fmt.Errorf("%s: describe listed %s, and %s: %s", app, strings.Join(listed, ", "), whose, strings.Join(want, ", "))
	}
	held := describedHeld(r.Text)
	if wantHeld := len(a.all) - len(want); held != wantHeld {
		return fmt.Errorf("%s: describe said %d held, and %d aren't listed", app, held, wantHeld)
	}
	if marked {
		fmt.Fprintf(out, "%s: equal, the marked account's describe lists every operation and holds none (KIFF asks for the unreviewed ones)\n", app)
		return nil
	}
	fmt.Fprintf(out, "%s: equal, describe lists only the operations planque reviewed for it\n", app)
	return nil
}

// describedHeld is how many operations describe says it held back: the
// number its held line starts with, 0 with no held line, -1 for a held line
// that doesn't start with one.
func describedHeld(text string) int {
	var ans describeAnswer
	if json.Unmarshal([]byte(text), &ans) != nil || ans.Held == "" {
		return 0
	}
	f := strings.Fields(ans.Held)
	if len(f) == 0 {
		return -1
	}
	n, err := strconv.Atoi(f[0])
	if err != nil {
		return -1
	}
	return n
}
