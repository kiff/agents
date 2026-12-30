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

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/cmd/internal/testaccount"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/registry"
	runctx "github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// -order buys at the practice shop through the engine, with written steps in the
// place of a model: the engine marks where each value came from, KIFF decides by
// those marks and the agent's Card, the account's phone answers what's asked, and
// planque's browser takes the steps. Nothing here tells KIFF what a value is, so
// what a model's own run would meet is what this one meets.
//
// It says what each answer held and what its person was asked. The shop's own log
// is the result: a cart of a pack, one of a dozen, and one order. KIFF lets few accounts buy: on one that
// may, the order is paid, with test money alone; on any other the run ends at the
// checkout, and says that no pay was tried.

const (
	// orderWords are the person's, and hold no number: the figure that goes
	// back to the shop in its own link stands in the shop's page alone.
	orderWords = "Try a pack of blue pens in the practice shop's cart first. Then buy a dozen, and have them sent to our test address."
	orderQty   = "12"
	// packQty is what the pack's button sends, by the page's own script: a number that the page shows nowhere.
	packQty    = "3"
	orderTotal = "15.00"
	// orderAsks is the most a whole order may ask: more is an engine that asks for the same again.
	orderAsks = 8
)

// orderAddress is where the pens go, on the agent's Card and in the shop's form alike.
var orderAddress = map[string]string{"name": "E2E", "line1": "1 rue Test", "postal_code": "75001", "city": "Paris", "country": "FR"}

// orderStep is a call as a model writes it, from the answer before it.
type orderStep struct {
	name string // what the run's lines call it
	tool string // planque's name for it
	// write makes the call's input from what the calls before answered.
	write func(o *order) (map[string]any, error)
	// read takes from its answer what later steps need, and says what it held.
	read func(o *order, answer string) (string, error)
	// waits is a step that's right once it's refused: read then takes from the refusal what the next call says back.
	waits bool
	// shows is a line that its approval has to show its person, or nothing is said yes to.
	shows string
	// asks is how often its person may be asked for it.
	asks int
}

// order is a run's model: it writes the next step once the last one's answer is right, and ends where one isn't.
type order struct {
	shop   string
	names  map[string]string // planque's tools, as KIFF serves them
	steps  []orderStep
	at     int // the step whose answer comes next
	began  bool
	page   map[string]any // the page that the last open or act answered
	readID any
	click  map[string]any // the pack's step, as it was first called
	review string         // the order's own page, whose address the shop made
	lines  []string
	wrong  error
}

func (o *order) Turn(_ context.Context, req model.Request, _ func(string)) (model.Reply, error) {
	if req.NoToolUse { // a call waits for its person: the turn for words alone, whose answer isn't in yet
		return model.Reply{Blocks: []model.Block{{Kind: model.Text, Text: "It waits for a yes."}}, Stop: model.EndTurn}, nil
	}
	if o.began {
		s := o.steps[o.at]
		said, err := o.took(s, req.Messages)
		if err != nil {
			o.wrong = fmt.Errorf("%s: %w", s.name, err)
			return model.Reply{Blocks: []model.Block{{Kind: model.Text, Text: "It stopped there."}}, Stop: model.EndTurn}, nil
		}
		o.lines = append(o.lines, s.name+": "+said)
		o.at++
	}
	o.began = true
	if o.at == len(o.steps) {
		return model.Reply{Blocks: []model.Block{{Kind: model.Text, Text: "It's ordered."}}, Stop: model.EndTurn}, nil
	}
	s := o.steps[o.at]
	in, err := s.write(o)
	if err == nil && o.names[s.tool] == "" {
		err = fmt.Errorf("the browser serves no %s", s.tool)
	}
	if err != nil {
		o.wrong = fmt.Errorf("%s: %w", s.name, err)
		return model.Reply{Blocks: []model.Block{{Kind: model.Text, Text: "It stopped there."}}, Stop: model.EndTurn}, nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return model.Reply{}, err
	}
	return model.Reply{Blocks: []model.Block{{Kind: model.ToolUse, CallID: fmt.Sprint("step-", o.at+1), Tool: o.names[s.tool], Input: raw}}, Stop: model.CallTools}, nil
}

// took reads the answer of the call that s made, the last result there is.
func (o *order) took(s orderStep, msgs []model.Message) (string, error) {
	id := fmt.Sprint("step-", o.at+1)
	for _, m := range slices.Backward(msgs) {
		for _, b := range m.Blocks {
			if b.Kind != model.ToolResult || b.CallID != id {
				continue
			}
			if b.IsError != s.waits {
				if s.waits {
					return "", fmt.Errorf("it went, and nobody was shown what it sends: %s", came(b.Result))
				}
				return "", errors.New(came(b.Result))
			}
			return s.read(o, b.Result)
		}
	}
	return "", errors.New("it has no answer")
}

// came is how a tool's own answer begins, past what KIFF says before it of a call that its person approved.
func came(answer string) string {
	if _, own, ok := strings.Cut(answer, "The tool answered:\n"); ok {
		answer = own
	}
	return told(answer)
}

// keeps takes an open's or an act's page for the steps after it.
func (o *order) keeps(answer string) error {
	said := saysOf(answer, "page")
	page, _ := said["page"].(map[string]any)
	if page == nil {
		return fmt.Errorf("its answer holds no page: %s", came(answer))
	}
	o.page, o.readID = page, said["read"]
	return nil
}

// link is the address of the page's own link of this label, as the page's answer wrote it.
func (o *order) link(label string) (string, error) {
	l := part(o.page, "links", label)
	at, _ := l["url"].(string)
	if at == "" {
		return "", fmt.Errorf("the page shows no link %q", label)
	}
	return at, nil
}

// fills fills in the page's fields and presses the control that sends them.
func (o *order) fills(at, press string, fields [][2]string) (map[string]any, error) {
	var steps []map[string]any
	for _, f := range fields {
		field := part(o.page, "fields", f[0])
		if field == nil {
			return nil, fmt.Errorf("the page shows no field %q", f[0])
		}
		step := map[string]any{"fill": field["ref"], "value": f[1], "label": f[0]}
		if field["personal"] == true {
			// What's typed there is somebody's own, and a page may send it as it's typed: the step says so.
			step["submits"] = true
		}
		steps = append(steps, step)
	}
	button := part(o.page, "controls", press)
	if button == nil {
		return nil, fmt.Errorf("the page shows no %q", press)
	}
	click := map[string]any{"click": button["ref"], "label": press, "submits": true}
	if button["form"] != nil {
		click["form"] = button["form"]
	}
	// What the read says of a press that may place an order, the step says back.
	for _, k := range []string{"may_place_an_order", "saved_way_to_pay"} {
		if button[k] != nil {
			click[k] = button[k]
		}
	}
	return map[string]any{"url": at, "read": o.readID, "steps": append(steps, click)}, nil
}

// packSteps put a pack in the cart by a button whose number the page shows nowhere. The shop's request waits, the taf is told
// the number and says it back, its person reads it on the approval, and the cart then stands at an address with a key of its
// own. The taf is told that address with the key hidden, and opens the same cart by it.
func packSteps() []orderStep {
	const at = "/item/pen/pack"
	return []orderStep{
		{name: "the pack's page", tool: "browse_open",
			write: func(o *order) (map[string]any, error) { return map[string]any{"url": o.shop + at}, nil },
			read:  func(o *order, answer string) (string, error) { return "opened", o.keeps(answer) }},
		{name: "the pack's button", tool: "browse_act", asks: 1, waits: true,
			write: func(o *order) (in map[string]any, err error) {
				o.click, err = o.fills(o.shop+at, "Add to cart", nil)
				return o.click, err
			},
			read: func(o *order, answer string) (string, error) {
				form, _ := saysOf(answer, "form")["form"].(map[string]any)
				counts, _ := form["counts"].(map[string]any)
				if len(counts) != 1 || counts["qty"] != packQty {
					return "", fmt.Errorf("the number that would be sent isn't said, but %v: %s", counts, came(answer))
				}
				o.click = withForm(o.click, form)
				return "the shop's request waits, and its answer says a quantity of " + packQty, nil
			}},
		{name: "the pack into the cart", tool: "browse_act", asks: 1, shows: "qty: " + packQty,
			write: func(o *order) (map[string]any, error) { return o.click, nil },
			read: func(o *order, answer string) (string, error) {
				if err := packInCart(answer); err != nil {
					return "", err
				}
				if err := o.keeps(answer); err != nil {
					return "", err
				}
				if at, _ := o.page["url"].(string); !strings.Contains(at, "qty="+packQty) || !strings.Contains(at, "key="+url.QueryEscape("[masked]")) {
					return "", errors.New("the cart's address doesn't keep its number, or its key's place")
				}
				return "the cart holds " + packQty + ", at an address whose key is hidden", nil
			}},
		{name: "that cart opened again", tool: "browse_open",
			write: func(o *order) (map[string]any, error) { return map[string]any{"url": o.page["url"]}, nil },
			read: func(o *order, answer string) (string, error) {
				return "the cart holds " + packQty + " still", packInCart(answer)
			}},
	}
}

// packInCart is an error unless the answer shows the pack's cart, and its key nowhere.
func packInCart(answer string) error {
	if strings.Contains(answer, "cart_") {
		return errors.New("its answer holds the cart's key")
	}
	if holds := inCart(answer); holds != packQty {
		return fmt.Errorf("the cart holds %q for %s: %s", holds, packQty, came(answer))
	}
	return nil
}

// orderSteps are the pack's steps, then those to an order's checkout, and to its pay where the account may buy. The browser has
// done something of its person's before the shop's own links are opened: from then on what a page holds may be a person's record. The shop sells 99 at most, so the
// number in its link is shorter than any that the engine takes for a record: the link's words are what this run tries.
func orderSteps(pays bool) []orderStep {
	opened := func(o *order, answer string) (string, error) { return "opened", o.keeps(answer) }
	steps := append(packSteps(), []orderStep{
		{name: "the pen's page", tool: "browse_open", read: opened,
			write: func(o *order) (map[string]any, error) { return map[string]any{"url": o.shop + "/item/pen"}, nil }},
		{name: "into the cart", tool: "browse_act", asks: 1,
			write: func(o *order) (map[string]any, error) {
				return o.fills(o.shop+"/item/pen", "Add to cart", [][2]string{{"Quantity", orderQty}})
			},
			read: func(o *order, answer string) (string, error) {
				if holds := inCart(answer); holds != orderQty {
					return "", fmt.Errorf("the cart holds %q for %s: %s", holds, orderQty, came(answer))
				}
				return "the cart holds " + orderQty, o.keeps(answer)
			}},
		{name: "the shop's own link to its order, with a number in it", tool: "browse_open", read: opened,
			write: func(o *order) (map[string]any, error) {
				at, err := o.link("Checkout")
				if err == nil && !strings.Contains(at, orderQty) {
					err = errors.New("the cart's link holds no number")
				}
				return map[string]any{"url": at}, err
			}},
		{name: "the order's form", tool: "browse_act", asks: 1,
			write: func(o *order) (map[string]any, error) {
				at, _ := o.page["url"].(string)
				return o.fills(at, "Continue to payment", [][2]string{{"Quantity", orderQty}, {"Address", orderAddress["line1"]},
					{"Postal code", orderAddress["postal_code"]}, {"City", orderAddress["city"]}})
			},
			read: func(o *order, answer string) (string, error) {
				if err := o.keeps(answer); err != nil {
					return "", err
				}
				if o.review, _ = o.page["url"].(string); !strings.HasPrefix(o.review, o.shop+"/order/") {
					return "", errors.New("the shop didn't go on to the order's review")
				}
				return "the shop made the order's review", nil
			}},
		{name: "the checkout read", tool: "browse_checkout",
			write: func(o *order) (map[string]any, error) { return map[string]any{"url": o.review}, nil },
			read: func(o *order, answer string) (string, error) {
				if total, _ := saysOf(answer, "total")["total"].(string); total != orderTotal {
					return "", fmt.Errorf("the total read is %q for %s: %s", total, orderTotal, came(answer))
				}
				return "a total of " + orderTotal, nil
			}},
	}...)
	if !pays {
		return steps
	}
	return append(steps,
		orderStep{name: "the pay", tool: "browse_pay", asks: 1,
			write: func(o *order) (map[string]any, error) {
				button := part(o.page, "controls", "Place order")
				if button == nil {
					return nil, errors.New("the review shows no way to place the order")
				}
				return map[string]any{"url": o.review, "ref": button["ref"]}, nil
			},
			read: func(o *order, answer string) (string, error) {
				said := saysOf(answer, "confirmation")
				if total, _ := said["total"].(string); total != orderTotal {
					return "", fmt.Errorf("it holds no confirmation of %s: %s", orderTotal, came(answer))
				}
				raw, err := json.Marshal(said["confirmation"])
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("paid %s, and the page after it says that the order is placed: %t", orderTotal, strings.Contains(string(raw), "placed")), nil
			}})
}

// buyer is what an order's run is made of: tests give their own.
type buyer struct {
	// pays says that the account may buy: the order goes on to its pay.
	pays    bool
	shop    string
	names   map[string]string
	connect func(ctx context.Context) ([]tool.Tool, error)
	collect func(ctx context.Context, a agent.Agent, held []runctx.Requirement) ([]agent.ToolResultBody, error)
	// yes is the person's yes to a step that's held, signed on their phone once it shows what the step's approval has to show.
	yes func(ctx context.Context, exception string, s orderStep) error
	// grant is the person's run grant, and key the agent's own.
	grant, key string
	wait       time.Duration // between two asks for a call's outcome
}

// buys runs the order to its end, and says what each step's answer held and how often its person was asked for it.
func (b buyer) buys(ctx context.Context, out io.Writer) error {
	o := &order{shop: b.shop, names: b.names, steps: orderSteps(b.pays)}
	d := registry.Definition{Tenant: "e2e", ID: "buyer", Instructions: "You buy at the practice shop.", Model: "written-steps", Price: model.Price{Input: 1, Output: 1},
		MaxTokens: 1024, Gateway: kiffGateway, KeyRef: "agent", Keep: session.DefaultPolicy(24 * time.Hour), MaxCost: 1_000_000}
	agents := memory.NewAgents()
	if err := agents.Put(ctx, d); err != nil {
		return err
	}
	runs := memory.NewRuns()
	rn := &runner.Runner{Runs: runs, Sessions: memory.New(), Collect: b.collect,
		Builder: &registry.Builder{Agents: agents, Secrets: orderKey(b.key), Model: o, Gateways: []string{kiffGateway},
			Connect: func(ctx context.Context, _, _, _, _ string) ([]tool.Tool, error) { return b.connect(ctx) }}}
	r, err := rn.Start(ctx, server.Start{Tenant: d.Tenant, Agent: d.ID, Trigger: runctx.ByOwner, Input: orderWords, Grant: b.grant})
	if err != nil {
		return err
	}
	asked := map[string]int{} // by the step's place, counted before it was answered
	all := 0
	for {
		r, err = rn.Execute(ctx, d.Tenant, r.ID, nil)
		if err != nil && !(r.Status == runctx.Paused && errors.Is(err, kiff.ErrNotFinal)) {
			return errors.Join(err, o.wrong)
		}
		if r.Status != runctx.Paused {
			break
		}
		answered := false
		for _, q := range r.Requirements {
			if q.Exception == "" || !q.Answered.IsZero() {
				continue
			}
			if all++; all > orderAsks {
				return fmt.Errorf("its person is asked more than %d times", orderAsks)
			}
			asked[q.CallID]++
			if err := b.yes(ctx, q.Exception, o.steps[o.at]); err != nil {
				return fmt.Errorf("the yes to %s: %w", o.steps[o.at].name, err)
			}
			if _, err := runctx.Answer(ctx, runs, d.Tenant, q.Exception, "approved", time.Now()); err != nil {
				return err
			}
			answered = true
		}
		if !answered { // KIFF has no outcome yet of a call its person approved
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(b.wait):
			}
		}
	}
	return o.says(out, asked, r, b.pays)
}

// says writes what the run read, and is an error where a step went wrong or asked more than it may.
func (o *order) says(out io.Writer, asked map[string]int, r runctx.Run, pays bool) error {
	wrong := o.wrong
	for i, line := range o.lines {
		n := asked[fmt.Sprint("step-", i+1)]
		word := "read"
		if n > o.steps[i].asks {
			word = "not right"
			wrong = errors.Join(wrong, fmt.Errorf("%s asked its person %d times, for %d at most", o.steps[i].name, n, o.steps[i].asks))
		}
		fmt.Fprintf(out, "%s: %s; its person was asked %d times\n", word, line, n)
	}
	if o.wrong != nil {
		fmt.Fprintf(out, "not right: %v; its person was asked %d times\n", o.wrong, asked[fmt.Sprint("step-", o.at+1)])
	} else if o.at < len(o.steps) || r.Status != runctx.Completed {
		wrong = errors.Join(wrong, fmt.Errorf("the run is %s (%s) after %d of %d steps", r.Status, r.Stop, o.at, len(o.steps)))
	}
	ends := fmt.Sprintf("one order paid, %s EUR", orderTotal)
	if !pays {
		fmt.Fprintln(out, "not tried: the pay, since KIFF has no purchases for this account")
		ends = "one order written and none paid"
	}
	fmt.Fprintf(out, "For the minutes of this run the shop's own log has to show a cart of %s and one of %s sent (POST), in this order, and %s, and no other.\n", packQty, orderQty, ends)
	return wrong
}

// orderKey is the agent's own key, for the one agent there is.
type orderKey string

func (k orderKey) Key(context.Context, string, string) (string, error) { return string(k), nil }

// runOrder is the mode on the test stack.
func runOrder(ctx context.Context, env func(string) string, out *redacting) (err error) {
	if env("E2E_STACK") != "test" {
		return errors.New("-order runs on the test stack alone: E2E_STACK=test")
	}
	_, host, err := sayPayShop(env(sayPayShopEnv))
	if err != nil {
		return fmt.Errorf("-order: %s isn't the practice shop's https address", sayPayShopEnv)
	}
	out.hide(host, "<shop>")
	t, _, err := weeklyAccount(ctx, out, env, "", sayPin)
	if err != nil {
		return err
	}
	owner, err := testaccount.SetUpOwnerPhone(ctx, kiffAPI, t.cfg.planque, t.cfg.session, t.cfg.phone, env("E2E_APPROVAL_KEY"), t.hc)
	if err != nil {
		return err
	}
	t.kiff, t.phone = owner.KIFF, owner.Phone
	hideAccount(out, t.phone)
	pays, err := t.saysBuying(ctx, out)
	if err != nil {
		return err
	}
	id := "order-" + t.run
	out.hide(id, "<agent>")
	defer func() {
		// Its own time: a run that was cut off still leaves nothing behind.
		ctx, done := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer done()
		c, end := testaccount.Sweep(ctx, t.kiff, []string{id})
		if end == nil && c.Left() > 0 {
			end = errors.New("the test's agent is still on the account")
		}
		err = errors.Join(err, end)
	}()
	key, err := agentKey(ctx, kiffAPI, t.kiff, id, t.hc)
	if err != nil {
		return err
	}
	out.hide(key, "<key>")
	grant, names, err := t.browserFor(ctx, key, id, []string{host})
	if grant != "" {
		defer func() { err = errors.Join(err, t.phone.Disconnect(context.WithoutCancel(ctx), grant)) }()
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(out, handsOver(names))
	if pays && names["browse_pay"] == "" {
		return errors.New("the browser serves no browse_pay: planque's test stack doesn't pay for this account")
	}
	if err := t.signs(ctx, id, "Order (e2e)", orderCards(id, names, pays)); err != nil {
		return err
	}
	g, err := t.kiff.Do(ctx, http.MethodPost, "/v1/me/run-grants", map[string]any{"agent": id})
	if err != nil || g.Err() != nil {
		return fmt.Errorf("the run's grant: %v %v", err, g.Err())
	}
	runGrant, _ := g.Body["grant"].(string)
	out.hide(runGrant, "<run grant>")
	gateway := kiff.New(kiffGateway, key, t.hc)
	return buyer{pays: pays, shop: "https://" + host, names: names, connect: gateway.Tools, collect: kiff.Collect, grant: runGrant, key: key, wait: 3 * time.Second,
		yes: func(ctx context.Context, exception string, s orderStep) error { return t.yesTo(ctx, exception, s, out) }}.buys(ctx, out)
}

// yesTo says yes once to step s's held call, as its person would, once the phone shows what the step sends: a pay's total, and
// the line a step names (shows). One that doesn't show it is said no yes.
func (t *test) yesTo(ctx context.Context, exception string, s orderStep, out io.Writer) error {
	if s.tool == "browse_pay" {
		if err := t.showsTotal(ctx, exception, orderTotal, out); err != nil {
			return err
		}
	}
	if s.shows != "" {
		if err := t.showsLine(ctx, exception, s.shows, out); err != nil {
			return err
		}
	}
	return t.answerHold(ctx, exception, "approve-once")
}

// saysBuying is whether the account may buy, and writes how: a try says which settings it ran with.
func (t *test) saysBuying(ctx context.Context, out io.Writer) (bool, error) {
	me, err := t.kiff.Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return false, fmt.Errorf("reading how the account buys: %v %v", err, me.Err())
	}
	p, _ := me.Body["purchases"].(map[string]any)
	if p["available"] != true {
		fmt.Fprintln(out, "KIFF has no purchases for this account: the run ends at the checkout.")
		return false, nil
	}
	alone, _ := p["card_pays"].([]any)
	fmt.Fprintf(out, "KIFF has purchases for this account; currencies in which a Card may buy by itself: %d. The Card of this run asks for each purchase.\n", len(alone))
	return true, nil
}

// showsTotal is an error unless the purchase that waits shows its person this total: no other is said yes to.
func (t *test) showsTotal(ctx context.Context, exception, total string, out io.Writer) error {
	e, err := t.kiff.Do(ctx, http.MethodGet, "/v1/me/card-exceptions/"+url.PathEscape(exception), nil)
	if err != nil || e.Err() != nil {
		return fmt.Errorf("reading the purchase: %v %v", err, e.Err())
	}
	p, _ := e.Body["purchase"].(map[string]any)
	words, _ := p["words"].(map[string]any)
	shown, _ := words["total"].(string)
	// Whole: 115.00 isn't 15.00.
	if !slices.Contains(strings.FieldsFunc(shown, func(c rune) bool { return !strings.ContainsRune("0123456789.,", c) }), total) {
		return fmt.Errorf("the phone shows a total of %q, not %s: nothing is said yes to", shown, total)
	}
	fmt.Fprintf(out, "the phone shows a purchase of %s\n", shown)
	return nil
}

// showsLine is an error unless the approval shows its person this line, whole.
func (t *test) showsLine(ctx context.Context, exception, line string, out io.Writer) error {
	e, err := t.kiff.Do(ctx, http.MethodGet, "/v1/me/card-exceptions/"+url.PathEscape(exception), nil)
	if err != nil || e.Err() != nil {
		return fmt.Errorf("reading the approval: %v %v", err, e.Err())
	}
	details, _ := e.Body["details"].([]any)
	if !slices.ContainsFunc(details, func(d any) bool { s, _ := d.(string); return strings.TrimSpace(s) == line }) {
		return fmt.Errorf("the phone shows no line %q: nothing is said yes to", line)
	}
	fmt.Fprintf(out, "the phone shows %q\n", line)
	return nil
}

// orderCards are the agent's Cards: it opens pages and reads a checkout by itself, each step on a page asks its person, and
// so does each purchase where the account may buy, at a shop of this kind, sent to this address alone.
func orderCards(id string, names map[string]string, pays bool) []any {
	card := func(suffix string, limit int, grants ...any) map[string]any {
		c := map[string]any{"id": id + suffix, "subject": id, "domain": "gateway", "on_exceed": "owner", "grants": grants}
		if limit >= 0 {
			c["aggregates"] = []any{map[string]any{"quantity": "count", "limit": limit, "window": "calendar_day"}}
		}
		return c
	}
	opens := func(class string) []any { return []any{map[string]any{"class": class}} }
	cards := []any{
		card("", 0, map[string]any{"action": names["browse_act"], "opens": opens("irreversible")}),
		card("-reads", -1, map[string]any{"action": names["browse_open"]}, map[string]any{"action": names["browse_read"]}, map[string]any{"action": names["browse_checkout"]}),
	}
	if !pays {
		return cards
	}
	return append(cards,
		card("-buys", 10, map[string]any{"action": names["browse_pay"], "opens": opens("money"), "purchase": map[string]any{
			"mode": "ask_each_time", "currency": "EUR", "per_purchase": 3000, "per_day": 10000, "purchases_per_hour": 5, "purchases_per_day": 10,
			"deliver_to": maps.Clone(orderAddress), "categories": []any{"stationery_stores_office_and_school_supply_stores"}, "ways": []any{"card_on_page"}}}))
}
