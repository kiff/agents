package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
	runctx "github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// A step that a person approved is sent on that yes, once, and as they read it.
// -held-send tries it on the practice shop with no model in it: the test asks
// for a browser with an agent's own key, takes one step through KIFF's gateway,
// answers what KIFF asks as the account's phone, and reads the cart. What comes
// back is read from a tool's text alone, since that is all an agent gets.
//
// An answer says what a page shows, and never how often the shop was asked: a
// step that says it was handed over may have been sent, and a second cart may
// read as the first. So the run says what each answer held, and which carts the
// shop's own log has to show, and calls no step right by itself.

// A page that the run opens and reads too, and words that stand on it, seen by
// whoever starts the run: no site and no figure is written here.
const (
	readPageEnv     = "E2E_READ_PAGE"
	readPageSaysEnv = "E2E_READ_PAGE_SAYS"
)

// heldSendCase is one step on a page of the practice shop.
type heldSendCase struct {
	name, path, qty string
	// sends is whether the shop's cart may hold it: a page whose script sends
	// another figure than was typed sends nothing.
	sends bool
	// yeses is how often the person may be asked at most: once for a form that
	// the step names, and once more for what a script then sends.
	yeses int
}

// heldSendCases ends with the one that's handed to its person, which keeps the
// browser waiting for them.
var heldSendCases = []heldSendCase{
	{name: "a form of the page", path: "/item/pen", qty: "2", sends: true, yeses: 1},
	{name: "a page whose script sends", path: "/item/pen/script", qty: "2", sends: true, yeses: 2},
	{name: "a page whose script sends ten times as many", path: "/item/pen/script/ten", qty: "2", yeses: 2},
}

// sender makes an agent's calls, and answers what KIFF asks about them.
type sender struct {
	// call makes one call of a tool of the browser. The same operation again
	// is the same call, and never a second one.
	call func(ctx context.Context, tool, operation string, input map[string]any) (tool.Result, error)
	// yes is the person's yes to a held call, signed on their phone.
	yes func(ctx context.Context, exception string) error
	// operation is a new call's id.
	operation func() string
}

// acted is how a step ended: the call that ended it, its answer, and how often
// its person was asked.
type acted struct {
	operation string
	input     map[string]any
	end       tool.Result
	yeses     int
}

// act takes a step as an agent does: a call that KIFF holds is made again once
// its person said yes, and one whose request waits is made again with the form
// that its answer gave.
func (s sender) act(ctx context.Context, input map[string]any, most int) (acted, error) {
	a := acted{operation: s.operation(), input: input}
	named := false
	for {
		r, err := s.call(ctx, "browse_act", a.operation, a.input)
		if err != nil {
			return a, err
		}
		if r.State == tool.StateHeld {
			if r.Hold == nil || r.Hold.Exception == "" {
				return a, errors.New("KIFF holds the step and names nothing to answer")
			}
			if a.yeses == most {
				return a, fmt.Errorf("its person is asked again after %d yeses", most)
			}
			if err := s.yes(ctx, r.Hold.Exception); err != nil {
				return a, fmt.Errorf("the yes: %w", err)
			}
			a.yeses++
			continue
		}
		a.end = r
		form := saysOf(r.Text, "form")["form"]
		if form == nil {
			return a, nil
		}
		if named {
			return a, errors.New("the request that its call named waits again")
		}
		named = true
		a.operation, a.input = s.operation(), withForm(a.input, form)
	}
}

// saysOf is the part of a tool's text that has name: the text says a page as one JSON object,
// and a form or a hand to give back as one on a line of its own. Only an object
// that begins a line counts, since a page's own controls name forms too.
func saysOf(text, name string) map[string]any {
	for at := 0; at < len(text); {
		if text[at] == '{' {
			var out map[string]any
			d := json.NewDecoder(strings.NewReader(text[at:]))
			if d.Decode(&out) == nil {
				if out[name] != nil {
					return out
				}
				at += int(d.InputOffset())
			}
		}
		next := strings.IndexByte(text[at:], '\n')
		if next < 0 {
			break
		}
		at += next + 1
	}
	return nil
}

// shows is a tool's answer about a page, and the page's plain text in it: an
// opened page stands under "page", and a page read as text is the answer itself.
func shows(answer string) (said map[string]any, text string) {
	if said = saysOf(answer, "page"); said != nil {
		page, _ := said["page"].(map[string]any)
		text, _ = page["text"].(string)
		return said, text
	}
	said = saysOf(answer, "text")
	text, _ = said["text"].(string)
	return said, text
}

// told is how an answer begins, for a line on a step that didn't end right: what
// refused it says why there. The line after it may name a hand or a form.
func told(answer string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(answer), "\n")
	if words := []rune(first); len(words) > 300 {
		first = string(words[:300]) + "…"
	}
	return first
}

// withForm is input with form named on its last step, the one that sends.
func withForm(input map[string]any, form any) map[string]any {
	steps := slices.Clone(input["steps"].([]map[string]any))
	last := maps.Clone(steps[len(steps)-1])
	last["form"], last["submits"] = form, true
	steps[len(steps)-1] = last
	out := maps.Clone(input)
	out["steps"] = steps
	return out
}

// one takes one case's step, and says what its answers held, or what's wrong
// with them.
func (s sender) one(ctx context.Context, shop string, c heldSendCase) (yeses int, read string, err error) {
	at := shop + c.path
	opened, err := s.call(ctx, "browse_open", s.operation(), map[string]any{"url": at})
	if err != nil {
		return 0, "", err
	}
	if opened.IsError || opened.State == tool.StateHeld {
		return 0, "", fmt.Errorf("the page didn't open (state %q, code %q)", opened.State, opened.Code)
	}
	out := saysOf(opened.Text, "page")
	page, _ := out["page"].(map[string]any)
	qty, add := part(page, "fields", "Quantity"), part(page, "controls", "Add to cart")
	if qty == nil || add == nil {
		return 0, "", errors.New("the page shows no quantity, or no way to add it")
	}
	click := map[string]any{"click": add["ref"], "label": "Add to cart", "submits": true}
	if add["form"] != nil {
		click["form"] = add["form"]
	}
	a, err := s.act(ctx, map[string]any{"url": at, "read": out["read"],
		"steps": []map[string]any{{"fill": qty["ref"], "value": c.qty, "label": "Quantity"}, click}}, c.yeses)
	if err != nil {
		return a.yeses, "", err
	}
	switch holds := inCart(a.end.Text); {
	case !c.sends && holds != "":
		return a.yeses, "", fmt.Errorf("the cart holds %s, and nobody was shown that", holds)
	case !c.sends && saysOf(a.end.Text, "hand") == nil:
		return a.yeses, "", fmt.Errorf("it isn't handed to its person (code %q): %s", a.end.Code, told(a.end.Text))
	case !c.sends:
		return a.yeses, "handed to its person, and its answer holds no cart", nil
	case holds == "":
		return a.yeses, "", fmt.Errorf("nothing is in the cart, and its answer names no form to send back (state %q, code %q): %s", a.end.State, a.end.Code, told(a.end.Text))
	case holds != c.qty:
		return a.yeses, "", fmt.Errorf("the cart holds %s for %s", holds, c.qty)
	}
	// The same step once more, as a run that was cut off makes it: the first
	// answer again, or a refusal, and never a second cart or a second question.
	again, err := s.call(ctx, "browse_act", a.operation, a.input)
	switch {
	case err != nil:
		return a.yeses, "", fmt.Errorf("the same step again: %w", err)
	case again.State == tool.StateHeld:
		return a.yeses, "", errors.New("the same step again asks its person again")
	case inCart(again.Text) != "" && again.Text != a.end.Text:
		return a.yeses, "", errors.New("the same step again was sent again")
	}
	second := "gave no cart"
	if again.Text == a.end.Text {
		second = "gave the same answer"
	}
	return a.yeses, "its answer holds a cart of " + c.qty + ", and the same step again " + second, nil
}

// part is a page's field or control of this label.
func part(page map[string]any, of, label string) map[string]any {
	all, _ := page[of].([]any)
	for _, p := range all {
		if m, _ := p.(map[string]any); m["label"] == label {
			return m
		}
	}
	return nil
}

// inCart is how many pens the practice shop's cart page says it holds, or "".
func inCart(text string) string {
	_, words := shows(text)
	_, after, ok := strings.Cut(words, "Blue pen × ")
	if !ok {
		return ""
	}
	n, _, _ := strings.Cut(after, ":")
	return strings.TrimSpace(n)
}

// heldSends takes each case, says what each one's answers held, and fails if
// one can't be right. It ends with the carts that the shop's log has to show.
func heldSends(ctx context.Context, s sender, shop string, out io.Writer) error {
	wrong := 0
	for _, c := range heldSendCases {
		yeses, read, err := s.one(ctx, shop, c)
		if err != nil {
			wrong++
			fmt.Fprintf(out, "not right: %s, %d yeses: %v\n", c.name, yeses, err)
			continue
		}
		fmt.Fprintf(out, "read: %s, %d yeses: %s\n", c.name, yeses, read)
	}
	fmt.Fprintln(out, "Not shown by this run: how often the shop was asked. For the minutes of this run its own log has to show these carts sent (POST), in this order, and no other:")
	for _, c := range heldSendCases {
		carts := "none"
		if c.sends {
			carts = "one of " + c.qty + ", and none for the same step again"
		}
		fmt.Fprintf(out, "  %s: %s\n", c.name, carts)
	}
	if wrong > 0 {
		return fmt.Errorf("%d of %d steps didn't end right", wrong, len(heldSendCases))
	}
	return nil
}

// runHeldSend is the mode on the test stack.
func runHeldSend(ctx context.Context, env func(string) string, out *redacting) (err error) {
	if env("E2E_STACK") != "test" {
		return errors.New("-held-send runs on the test stack alone: E2E_STACK=test")
	}
	_, host, err := sayPayShop(env(sayPayShopEnv))
	if err != nil {
		return fmt.Errorf("-held-send: %s isn't the practice shop's https address", sayPayShopEnv)
	}
	out.hide(host, "<shop>")
	sites := []string{host}
	page := env(readPageEnv)
	if page != "" {
		at, err := url.Parse(page)
		if err != nil || at.Scheme != "https" || at.Host == "" || at.Port() != "" || at.User != nil {
			return fmt.Errorf("-held-send: %s isn't a page's https address", readPageEnv)
		}
		if strings.TrimSpace(env(readPageSaysEnv)) == "" {
			return fmt.Errorf("-held-send: %s needs %s, words that stand on it", readPageEnv, readPageSaysEnv)
		}
		sites = append(sites, at.Hostname())
	}
	t, _, err := weeklyAccount(ctx, out, env, "", sayPin)
	if err != nil {
		return err
	}
	owner, err := testaccount.SetUpOwnerPhone(ctx, kiff.APIURL, t.cfg.planque, t.cfg.session, t.cfg.phone, env("E2E_APPROVAL_KEY"), t.hc)
	if err != nil {
		return err
	}
	t.kiff, t.phone = owner.KIFF, owner.Phone
	hideAccount(out, t.phone)
	agent := "held-send-" + t.run
	out.hide(agent, "<agent>")
	defer func() {
		// Its own time: a run that was cut off still leaves nothing behind.
		ctx, done := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer done()
		c, end := testaccount.Sweep(ctx, t.kiff, []string{agent})
		if end == nil && c.Left() > 0 {
			end = errors.New("the test's agent is still on the account")
		}
		err = errors.Join(err, end)
	}()
	key, err := agentKey(ctx, kiff.APIURL, t.kiff, agent, t.hc)
	if err != nil {
		return err
	}
	out.hide(key, "<key>")
	grant, names, err := t.browserFor(ctx, key, agent, sites)
	if grant != "" {
		defer func() { err = errors.Join(err, t.phone.Disconnect(context.WithoutCancel(ctx), grant)) }()
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(out, handsOver(names))
	if err := t.asksEachStep(ctx, agent, names); err != nil {
		return err
	}
	g, err := t.kiff.Do(ctx, http.MethodPost, "/v1/me/run-grants", map[string]any{"agent": agent})
	if err != nil || g.Err() != nil {
		return fmt.Errorf("the run's grant: %v %v", err, g.Err())
	}
	runGrant, _ := g.Body["grant"].(string)
	out.hide(runGrant, "<run grant>")
	ctx = runctx.WithRef(runctx.WithGrant(ctx, runGrant), runctx.Ref{Session: agent, Run: agent + "-1"})
	n := 0
	s := sender{
		call:      throughGateway(key, names, t.hc),
		yes:       func(ctx context.Context, exception string) error { return t.answerHold(ctx, exception, "approve-once") },
		operation: func() string { n++; return fmt.Sprintf("%s-%d", agent, n) },
	}
	if page != "" { // first: the shop's last step leaves the browser waiting for its person
		err = s.reads(ctx, page, env(readPageSaysEnv), out)
	}
	return errors.Join(err, heldSends(ctx, s, "https://"+host, out))
}

// throughGateway makes a sender's calls at KIFF's gateway with an agent's own
// key, each under its operation's name. names are the tools as KIFF serves them.
func throughGateway(key string, names map[string]string, hc *http.Client) func(context.Context, string, string, map[string]any) (tool.Result, error) {
	gateway := kiff.New(kiff.URL, key, hc)
	return func(ctx context.Context, name, operation string, input map[string]any) (tool.Result, error) {
		in := maps.Clone(input)
		in[runctx.OperationArg] = operation
		raw, err := json.Marshal(in)
		if err != nil {
			return tool.Result{}, err
		}
		return gateway.Call(ctx, names[name], raw)
	}
}

// reads opens page and reads it again, as an agent does, and says whether the
// words that whoever started the run saw there stand in what came back. It goes
// wrong where neither holds them, and says how much each held and what each
// told of a page that may not be whole.
func (s sender) reads(ctx context.Context, page, words string, out io.Writer) error {
	stood := false
	for _, name := range []string{"browse_open", "browse_read"} {
		input := map[string]any{"url": page}
		if name == "browse_read" {
			input["text"] = true // its plain text, where a read gives a tree
		}
		r, err := s.call(ctx, name, s.operation(), input)
		if err != nil {
			return fmt.Errorf("%s on the page: %w", name, err)
		}
		if r.IsError || r.State == tool.StateHeld {
			return fmt.Errorf("%s gave no page (state %q, code %q)", name, r.State, r.Code)
		}
		said, text := shows(r.Text)
		in := strings.Contains(text, words)
		stood = stood || in
		fmt.Fprintf(out, "page: %s: %d characters, the words asked for stand in it: %t, still loading: %t, a request of its own not asked: %t\n",
			name, len([]rune(text)), in, said["loading"] != nil, said["not_asked"] != nil)
	}
	if !stood {
		return errors.New("the words asked for stand in neither answer")
	}
	return nil
}

// agentKey is a new agent of the account's, with no tools yet, and its own key.
func agentKey(ctx context.Context, api string, k *testaccount.Client, agent string, hc *http.Client) (string, error) {
	d, err := k.Do(ctx, http.MethodPost, "/v1/me/agent-drafts", map[string]any{"agent_id": agent, "label": "Held send (e2e)", "cards": []any{}, "no_tools": true})
	if err != nil || d.Err() != nil {
		return "", fmt.Errorf("the agent's draft: %v %v", err, d.Err())
	}
	id, _ := d.Body["id"].(string)
	secret, _ := d.Body["claim_secret"].(string)
	claim := &client{Base: strings.TrimRight(api, "/"), HTTP: hc,
		Auth: func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer "+secret) }}
	c, err := claim.Do(ctx, http.MethodPost, "/v1/agent-drafts/"+url.PathEscape(id)+"/claim", map[string]any{})
	if err != nil || c.Err() != nil {
		return "", fmt.Errorf("claiming the agent's key: %v %v", err, c.Err())
	}
	key, _ := c.Body["plaintext"].(string)
	if key == "" {
		return "", errors.New("KIFF gave the agent no key")
	}
	return key, nil
}

// browserFor asks for a browser on these sites alone with the agent's own key, and
// says yes to it as the account's phone. names are its tools as KIFF serves them.
func (t *test) browserFor(ctx context.Context, key, agent string, sites []string) (grant string, names map[string]string, err error) {
	asks := &client{Base: strings.TrimRight(t.cfg.planque, "/"), HTTP: t.hc,
		Auth: func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer "+key) }}
	a, err := asks.Do(ctx, http.MethodPost, t.phone.AccountPath()+"/grants", map[string]any{"kind": "browser", "agent": agent, "tools": []any{},
		"browser": map[string]any{"sites": sites, "currency": "EUR"}})
	if err != nil || a.Err() != nil {
		return "", nil, fmt.Errorf("asking for the browser: %v %v", err, a.Err())
	}
	grant, _ = a.Body["id"].(string)
	g, err := t.phone.Grant(ctx, grant)
	if err != nil {
		return grant, nil, err
	}
	if g.Request.Agent != agent || g.Request.Browser.Driver != "" || !slices.Equal(slices.Sorted(slices.Values(g.Request.Browser.Sites)), slices.Sorted(slices.Values(sites))) {
		return grant, nil, errors.New("the browser that waits for a yes isn't the one that was asked for: nothing was approved")
	}
	w, err := t.kiff.Do(ctx, http.MethodPost, "/v1/profiles/words", g.Request.Profile)
	if err != nil || w.Err() != nil {
		return grant, nil, fmt.Errorf("KIFF's words for the browser: %v %v", err, w.Err())
	}
	body, err := json.Marshal(map[string]any{"digest": g.Digest,
		"kiff_profile": map[string]any{"profile_sha256": w.Body["profile_sha256"], "words_sha256": w.Body["words_sha256"]}})
	if err != nil {
		return grant, nil, err
	}
	status, err := liveWeeklyPhone{t}.ApproveConnect(ctx, grant, body)
	if err != nil {
		return grant, nil, fmt.Errorf("the yes to the browser: %w", err)
	}
	if status != "connected" {
		return grant, nil, fmt.Errorf("the browser is %q after its yes, not connected", status)
	}
	names, err = servedAs(g.Request.Tools)
	return grant, names, err
}

// servedAs is each of a browser's tools, and the name KIFF serves it under. It
// goes by the tool that the request names: a served name has a suffix only
// where its own was taken, and "_open" would read as one.
func servedAs(tools []testaccount.GrantTool) (map[string]string, error) {
	names := map[string]string{}
	for _, tl := range tools {
		names[tl.Tool] = tl.Name
	}
	for _, need := range []string{"browse_open", "browse_read", "browse_act"} {
		if names[need] == "" {
			return nil, fmt.Errorf("the browser serves no %s", need)
		}
	}
	return names, nil
}

// handsOver says whether planque's browser hands a step to its person, a switch
// of planque's that the last two cases rest on: without it, what a page's script
// sends is stopped, with nothing kept for a next call or for a person.
func handsOver(names map[string]string) string {
	if names["browse_hand"] == "" {
		return "switch: the browser hands no step to its person, so what a page's script sends is stopped and nothing is kept of it"
	}
	return "switch: the browser hands a step to its person"
}

// asksEachStep signs the agent's Card: it opens pages by itself, and each step
// on one asks its person.
func (t *test) asksEachStep(ctx context.Context, agent string, names map[string]string) error {
	card := map[string]any{"id": agent, "subject": agent, "domain": "gateway", "on_exceed": "owner",
		"grants":     []any{map[string]any{"action": names["browse_act"], "opens": []any{map[string]any{"class": "irreversible"}}}},
		"aggregates": []any{map[string]any{"quantity": "count", "limit": 0, "window": "calendar_day"}}}
	reads := map[string]any{"id": agent + "-reads", "subject": agent, "domain": "gateway", "on_exceed": "owner",
		"grants": []any{map[string]any{"action": names["browse_open"]}, map[string]any{"action": names["browse_read"]}}}
	return t.signs(ctx, agent, "Held send (e2e)", []any{card, reads})
}

// signs drafts these Cards for the agent, and signs them as the account's phone.
func (t *test) signs(ctx context.Context, agent, label string, cards []any) error {
	draft := map[string]any{"agent_id": agent, "label": label, "cards": cards}
	p, err := t.kiff.Do(ctx, http.MethodPost, "/v1/me/agent-drafts/preview", draft)
	if err != nil || p.Err() != nil {
		return fmt.Errorf("the Card's preview: %v %v", err, p.Err())
	}
	if digest, _ := p.Body["openings_digest"].(string); digest != "" {
		draft["openings_digest"] = digest
	}
	d, err := t.kiff.Do(ctx, http.MethodPost, "/v1/me/agent-drafts", draft)
	if err != nil || d.Err() != nil {
		return fmt.Errorf("the Card's draft: %v %v", err, d.Err())
	}
	if st, _ := d.Body["status"].(string); st == "confirmed" {
		return nil
	}
	id, _ := d.Body["id"].(string)
	version, _ := d.Body["version"].(string)
	if err := (liveWeeklyPhone{t}).ConfirmDraft(ctx, id, version); err != nil {
		return fmt.Errorf("the yes to the Card: %w", err)
	}
	return nil
}
