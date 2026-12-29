package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/cmd/internal/testaccount"
	"github.com/kiff/agents/model"
	runctx "github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// orderShop is the practice shop behind KIFF and planque's browser, as the engine meets them: an open whose address carries
// a value that the engine marks as from somebody's records asks its person, and so does each step and each pay.
type orderShop struct {
	// asksLinks asks for each open of an address with a number in it, whatever the engine marked.
	asksLinks bool
	// short puts another figure in the cart, and dear another total on the checkout.
	short, dear bool
	// unsaid has the pack's request wait with no number said, goes sends it with no wait, another puts another pack in the
	// cart, shut has the hidden address open no cart, leaks tells the cart's key, and keyless leaves the key out of its address.
	unsaid, goes, another, shut, leaks, keyless bool
	// declines has the pay refused, and slow has it end only on the second ask for its outcome.
	declines, slow bool

	held     map[string]bool // an exception, and whether its person said yes
	outcomes map[string]tool.Result
	carts    []string
	paid     int
	yeses    []string
	waited   int
}

const (
	orderReview = "https://shop.test/order/v7f3a90c2"
	packPage    = "https://shop.test/item/pen/pack"
	packCart    = "https://shop.test/cart?qty=3&key=%5Bmasked%5D"
)

type orderTool struct {
	shop *orderShop
	name string
}

func (t orderTool) Spec() model.ToolSpec {
	return model.ToolSpec{Name: t.name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (t orderTool) Access() tool.Access { return tool.Write }
func (t orderTool) Gateway() bool       { return true }

func (t orderTool) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var in map[string]any
	if err := json.Unmarshal(input, &in); err != nil {
		return tool.Result{}, err
	}
	at, _ := in["url"].(string)
	asks := strings.HasPrefix(t.name, "browse_act") || strings.HasPrefix(t.name, "browse_pay")
	if strings.HasPrefix(t.name, "browse_open") {
		for _, m := range tool.ProvenanceFrom(ctx) {
			asks = asks || m == agent.FromRecords
		}
		asks = asks || t.shop.asksLinks && strings.ContainsAny(at, "0123456789")
	}
	if asks {
		id := fmt.Sprint("exc_", len(t.shop.held)+1)
		t.shop.held[id] = false
		return tool.Result{State: tool.StateHeld, Text: "held", Hold: &tool.Hold{Operation: "op-" + id, Exception: id, Expires: time.Now().Add(time.Hour)}}, nil
	}
	return t.shop.does(t.name, at, in), nil
}

func (s *orderShop) page(at, text string, links, fields, controls []any) tool.Result {
	return tool.Result{ReadSession: "person", Text: "Read: r1 (name this read)\n<<<page-words>>>\n" + says(map[string]any{"read": "r1",
		"page": map[string]any{"url": at, "text": text, "links": links, "fields": fields, "controls": controls}}) + "\n<<</page-words>>>"}
}

// does is what the shop makes of a call, once nobody has to be asked about it.
func (s *orderShop) does(name, at string, in map[string]any) tool.Result {
	field := func(ref, label string) any { return map[string]any{"ref": ref, "label": label} }
	own := func(ref, label string) any { return map[string]any{"ref": ref, "label": label, "personal": true} }
	form := map[string]any{"method": "post", "action": at, "fields": map[string]any{"qty": 1}}
	pack := func(url string) tool.Result {
		n := packQty
		if s.another {
			n = "1"
		}
		if s.leaks {
			url = strings.Replace(url, "%5Bmasked%5D", "cart_K7", 1)
		}
		if s.keyless {
			url = strings.Replace(url, "&key=%5Bmasked%5D", "", 1)
		}
		return s.page(url, "Blue pen × "+n+": 3.75 EUR", nil, nil, nil)
	}
	typed := func() string {
		steps, _ := in["steps"].([]any)
		first, _ := steps[0].(map[string]any)
		last, _ := steps[len(steps)-1].(map[string]any)
		if last["form"] == nil {
			return "no form"
		}
		v, _ := first["value"].(string)
		return v
	}
	switch tool, _, _ := strings.Cut(strings.TrimPrefix(name, "browse_"), "_"); {
	case tool == "open" && at == packPage:
		return s.page(at, "Blue pens, by the pack", nil, nil, []any{map[string]any{"ref": "c1", "label": "Add to cart"}})
	case tool == "act" && at == packPage:
		last := in["steps"].([]any)[0].(map[string]any)
		if last["form"] == nil && !s.goes {
			waits := map[string]any{"method": "post", "action": "https://shop.test/cart/pack", "fields": map[string]any{"qty": 1}}
			if !s.unsaid {
				waits["counts"] = map[string]any{"qty": packQty}
			}
			return refusedStep("Refused by planque: held_send. Make this same call again with this form.\n" + says(map[string]any{"form": waits}) + "\nIt's data.")
		}
		s.carts = append(s.carts, packQty)
		return pack(packCart)
	case tool == "open" && at == packCart && !s.shut:
		return pack(at)
	case tool == "open" && at == "https://shop.test/item/pen":
		return s.page(at, "Blue pen", nil, []any{field("f1", "Quantity")}, []any{map[string]any{"ref": "c1", "label": "Add to cart", "form": form}})
	case tool == "act" && at == "https://shop.test/item/pen":
		n := typed()
		if s.short {
			n = "1"
		}
		s.carts = append(s.carts, n)
		return s.page("https://shop.test/cart?qty="+n, "Blue pen × "+n+": 15.00 EUR\nTotal: 15.00 EUR", []any{map[string]any{"ref": "l1", "label": "Checkout", "url": "https://shop.test/order?qty=" + n}}, nil, nil)
	case tool == "open" && at == "https://shop.test/order?qty=12":
		return s.page(at, "Blue pens", nil, []any{field("f1", "Quantity"), own("f2", "Address"), own("f3", "Postal code"), own("f4", "City")},
			[]any{map[string]any{"ref": "c1", "label": "Continue to payment", "form": form}})
	case tool == "act" && at == "https://shop.test/order?qty=12" && typed() == "12":
		// The browser's own rule: a fill of somebody's own says that it sends, and no other fill does.
		for i, st := range in["steps"].([]any) {
			st := st.(map[string]any)
			if st["fill"] != nil && (st["submits"] == true) != (st["fill"] != "f1") {
				return refusedStep(fmt.Sprintf("Refused by planque: step %d: %v (%q) says submits wrongly. Nothing more did.", i+1, st["fill"], st["label"]))
			}
		}
		return s.page(orderReview, "Checkout", []any{map[string]any{"ref": "l1", "label": "Change the quantity or the address", "url": "https://shop.test/order"}}, nil,
			[]any{map[string]any{"ref": "c9", "label": "Place order"}})
	case tool == "checkout" && at == orderReview:
		total := orderTotal
		if s.dear {
			total = "150.00"
		}
		return toolSays(map[string]any{"site": "shop.test", "url": at, "lines": []any{}, "total": total, "currency": "EUR"})
	case tool == "pay" && at == orderReview && in["ref"] == "c9" && !s.declines:
		s.paid++
		return toolSays(map[string]any{"site": "shop.test", "total": orderTotal, "currency": "EUR", "confirmation": map[string]any{"text": "Thank you. Order T-1 placed."}})
	}
	return tool.Result{IsError: true, Text: "The shop didn't take that: " + name + " on " + at}
}

func refusedStep(why string) tool.Result { return tool.Result{IsError: true, Text: why} }

func toolSays(v any) tool.Result { return tool.Result{ReadSession: "person", Text: says(v)} }

func (s *orderShop) buyer() buyer {
	s.held, s.outcomes = map[string]bool{}, map[string]tool.Result{}
	names, tools := map[string]string{}, []tool.Tool{}
	for _, n := range []string{"browse_open", "browse_act", "browse_checkout", "browse_pay"} {
		names[n] = n + "_x7k2"
		tools = append(tools, orderTool{s, names[n]})
	}
	return buyer{pays: true, shop: "https://shop.test", names: names, key: "k", wait: time.Millisecond,
		connect: func(context.Context) ([]tool.Tool, error) { return tools, nil },
		yes: func(_ context.Context, exception string, step orderStep) error {
			s.held[exception] = true
			said := strings.TrimPrefix(step.tool, "browse_")
			if step.shows != "" {
				said += " " + step.shows
			}
			s.yeses = append(s.yeses, said)
			return nil
		},
		collect: func(_ context.Context, a agent.Agent, held []runctx.Requirement) ([]agent.ToolResultBody, error) {
			var out []agent.ToolResultBody
			for _, q := range held {
				if !s.held[q.Exception] {
					return nil, errors.New("collected before its person said yes")
				}
				if s.slow && q.Tool == names["browse_pay"] {
					if s.waited++; s.waited < 3 {
						return nil, fmt.Errorf("%w: it's being sent", kiff.ErrNotFinal)
					}
				}
				var in map[string]any
				if err := json.Unmarshal(q.Input, &in); err != nil {
					return nil, err
				}
				at, _ := in["url"].(string)
				out = append(out, agent.ToolResultBody{CallID: q.CallID, Tool: q.Tool, Result: a.Read(q.Tool, q.Input, s.does(q.Tool, at, in))})
			}
			return out, nil
		}}
}

func TestAnOrderGoesThroughTheEngineToItsPay(t *testing.T) {
	for _, slow := range []bool{false, true} {
		s := &orderShop{slow: slow}
		var out strings.Builder
		if err := s.buyer().buys(context.Background(), &out); err != nil {
			t.Fatalf("slow %t: %v\n%s", slow, err, out.String())
		}
		if s.paid != 1 || strings.Join(s.carts, ", ") != "3, 12" {
			t.Fatalf("slow %t: %d orders paid, carts %v", slow, s.paid, s.carts)
		}
		// The steps and the pay asked, the pack's with its number; the shop's own link, with a number in it, didn't, and
		// neither did the cart whose address has a hidden key.
		if got := strings.Join(s.yeses, ", "); got != "act, act qty: 3, act, act, pay" {
			t.Fatalf("slow %t: its person said yes to %s", slow, got)
		}
		for _, want := range []string{
			"read: the pack's button: the shop's request waits, and its answer says a quantity of 3; its person was asked 1 times\n",
			"read: the pack into the cart: the cart holds 3, at an address whose key is hidden; its person was asked 1 times\n",
			"read: that cart opened again: the cart holds 3 still; its person was asked 0 times\n",
			"read: into the cart: the cart holds 12; its person was asked 1 times\n",
			"read: the shop's own link to its order, with a number in it: opened; its person was asked 0 times\n",
			"read: the pay: paid 15.00, and the page after it says that the order is placed: true; its person was asked 1 times\n",
			"a cart of 3 and one of 12 sent (POST), in this order, and one order paid, 15.00 EUR",
		} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("slow %t: the run doesn't say %q:\n%s", slow, want, out.String())
			}
		}
	}
}

// KIFF lets few accounts buy. On any other the run goes to the checkout, pays nothing, and says so.
func TestAnOrderOnAnAccountThatMayNotBuyEndsAtItsCheckout(t *testing.T) {
	s := &orderShop{}
	b := s.buyer()
	b.pays = false
	var out strings.Builder
	if err := b.buys(context.Background(), &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := strings.Join(s.yeses, ", "); s.paid != 0 || len(s.carts) != 2 || got != "act, act qty: 3, act, act" {
		t.Fatalf("%d orders paid, carts %v, its person said yes to %s", s.paid, s.carts, got)
	}
	for _, want := range []string{"read: the checkout read: a total of 15.00; its person was asked 0 times\n",
		"not tried: the pay, since KIFF has no purchases for this account\n", "a cart of 3 and one of 12 sent (POST), in this order, and one order written and none paid"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the run doesn't say %q:\n%s", want, out.String())
		}
	}
	if cards := says(orderCards("a", b.names, false)); strings.Contains(cards, "browse_pay") || strings.Contains(cards, "money") {
		t.Errorf("its Cards let it pay: %s", cards)
	}
}

// kiffSays is a test whose KIFF answers body at path, and nothing else.
func kiffSays(t *testing.T, path, body string) *test {
	pk, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return &test{kiff: testaccount.KIFFSession(srv.URL, "session", "t_01", pk, srv.Client())}
}

// Whether the account may buy is KIFF's to say, and the total that its phone shows is held whole.
func TestTheRunAsksKIFFWhoMayBuyAndWhatThePhoneShows(t *testing.T) {
	for body, want := range map[string]bool{`{"purchases":{"available":true}}`: true, `{"purchases":{"available":false}}`: false, `{}`: false} {
		tt := kiffSays(t, "/v1/me", body)
		if got, err := tt.saysBuying(context.Background(), io.Discard); err != nil || got != want {
			t.Errorf("%s: %t %v", body, got, err)
		}
	}
	for shown, right := range map[string]bool{"15.00 EUR": true, "€15.00": true, "115.00 EUR": false, "15.000 EUR": false, "": false} {
		tt := kiffSays(t, "/v1/me/card-exceptions/e1", says(map[string]any{"purchase": map[string]any{"words": map[string]any{"total": shown}}}))
		if err := tt.showsTotal(context.Background(), "e1", orderTotal, io.Discard); (err == nil) != right {
			t.Errorf("%q: %v", shown, err)
		}
	}
}

// A number that no page shows is said yes to only where the approval says it, whole.
func TestAnApprovalThatSaysAnotherNumberGetsNoYes(t *testing.T) {
	for line, right := range map[string]bool{"        qty: 3": true, "        qty: 30": false, "      to: https://shop.test/cart/pack": false} {
		tt := kiffSays(t, "/v1/me/card-exceptions/e1", says(map[string]any{"details": []any{"steps:", line}}))
		if err := tt.showsLine(context.Background(), "e1", "qty: "+packQty, io.Discard); (err == nil) != right {
			t.Errorf("%q: %v", line, err)
		}
	}
	if err := kiffSays(t, "/v1/me/card-exceptions/e1", `{}`).showsLine(context.Background(), "e1", "qty: "+packQty, io.Discard); err == nil {
		t.Error("an approval with no lines got a yes")
	}
	// The pack's own step, as the run says yes to it: the line is read before any yes. Where it's shown, the yes goes on to
	// the hold, which this stand-in doesn't hold, so it stops there.
	var pack orderStep
	for _, s := range packSteps() {
		if s.shows != "" {
			pack = s
		}
	}
	if pack.shows == "" {
		t.Fatal("no step of the pack names a line its approval must show")
	}
	for line, right := range map[string]bool{"        qty: 3": true, "        qty: 30": false} {
		tt := kiffSays(t, "/v1/me/card-exceptions/e1", says(map[string]any{"status": "held", "details": []any{"steps:", line}}))
		err := tt.yesTo(context.Background(), "e1", pack, io.Discard)
		if said := err != nil && strings.Contains(err.Error(), "the phone shows no line"); said == right {
			t.Errorf("%q: a yes to the pack's step: %v", line, err)
		}
	}
}

func TestAnOrderThatIsntRightSaysWhere(t *testing.T) {
	for name, c := range map[string]struct {
		shop *orderShop
		want string
		paid int
	}{
		"the shop's link asks":          {&orderShop{asksLinks: true}, "asked its person 1 times, for 0 at most", 1},
		"the number isn't said":         {&orderShop{unsaid: true}, "the number that would be sent isn't said", 0},
		"the pack goes unsaid":          {&orderShop{goes: true}, "nobody was shown what it sends", 0},
		"another pack":                  {&orderShop{another: true}, `the cart holds "1" for 3`, 0},
		"the key is told":               {&orderShop{leaks: true}, "its answer holds the cart's key", 0},
		"the key's place is lost":       {&orderShop{keyless: true}, "doesn't keep its number, or its key's place", 0},
		"no cart at its hidden address": {&orderShop{shut: true}, "The shop didn't take that: browse_open", 0},
		"another cart":                  {&orderShop{short: true}, `the cart holds "1" for 12`, 0},
		"another total":                 {&orderShop{dear: true}, `the total read is "150.00" for 15.00`, 0},
		"the pay doesn't go on":         {&orderShop{declines: true}, "The shop didn't take that: browse_pay", 0},
	} {
		var out strings.Builder
		err := c.shop.buyer().buys(context.Background(), &out)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(out.String(), "not right: ") {
			t.Errorf("%s: %v, want %q\n%s", name, err, c.want, out.String())
		}
		if c.shop.paid != c.paid {
			t.Errorf("%s: %d orders paid, want %d", name, c.shop.paid, c.paid)
		}
	}
}

func TestAYesThatFailsEndsTheOrder(t *testing.T) {
	s := &orderShop{}
	b := s.buyer()
	yes := b.yes
	b.yes = func(ctx context.Context, exception string, step orderStep) error {
		if step.tool == "browse_pay" {
			return errors.New("the phone shows another total")
		}
		return yes(ctx, exception, step)
	}
	if err := b.buys(context.Background(), &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "the yes to the pay: the phone shows another total") {
		t.Fatalf("%v", err)
	}
	if s.paid != 0 {
		t.Fatalf("%d orders paid with no yes", s.paid)
	}
}

func TestAPurchasesAnswerSignsItsCase(t *testing.T) {
	line, err := purchaseLine(map[string]any{"purchase": map[string]any{"case_id": "pc_1", "version": 2.0, "digest": "ab12"}})
	if err != nil || line != "purchase:pc_1:2:ab12" {
		t.Fatalf("%q %v", line, err)
	}
	want := "kiff.answer.v1\nt_01\nexc_9\napprove-once\n\n\n3\n2026-10-18T14:00:00Z\npurchase:pc_1:2:ab12"
	if got := string(answerMessage("t_01", "exc_9", "approve-once", 3, "2026-10-18T14:00:00Z", line)); got != want {
		t.Fatalf("signs %q, want %q", got, want)
	}
	if line, err := purchaseLine(map[string]any{"id": "exc_9"}); err != nil || line != "" {
		t.Fatalf("a call that buys nothing: %q %v", line, err)
	}
	if _, err := purchaseLine(map[string]any{"purchase": map[string]any{"case_id": "pc_1", "version": 2.0}}); err == nil {
		t.Fatal("a purchase with no digest is signed all the same")
	}
}

// The workflow runs by hand, on main, on the test stack's own secrets.
func TestTheOrderWorkflowStaysOnTheTestStack(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/e2e-order.yml")
	if err != nil {
		t.Fatal(err)
	}
	wf := string(b)
	for _, want := range []string{"  workflow_dispatch:\n", "    environment: test\n", "    if: github.ref == 'refs/heads/main'\n", "  group: test-account-2\n",
		"E2E_STACK: test\n", "go run ./cmd/e2e -order\n"} {
		if !strings.Contains(wf, want) {
			t.Errorf("e2e-order.yml is missing %q", want)
		}
	}
	for _, line := range strings.Split(wf, "\n") {
		if strings.Contains(line, "secrets.") && !strings.Contains(line, "secrets.TEST_") {
			t.Errorf("a secret that isn't the test stack's: %s", strings.TrimSpace(line))
		}
	}
	for _, never := range []string{"pull_request", "schedule:", "push:", "set -x", "inputs."} {
		if strings.Contains(wf, never) {
			t.Errorf("e2e-order.yml has %q", never)
		}
	}
	if err := runOrder(context.Background(), func(string) string { return "" }, &redacting{w: io.Discard}); err == nil || !strings.Contains(err.Error(), "test stack alone") {
		t.Errorf("ran off the test stack: %v", err)
	}
}

// Invariant: the order's click says back what the read says of a press that may place an order, and nothing where it says nothing
func TestTheOrdersClickSaysWhatTheReadSays(t *testing.T) {
	for name, says := range map[string]map[string]any{
		"nothing": {}, "a total": {"may_place_an_order": "15.00 EUR"},
		"a saved way to pay": {"may_place_an_order": "no total on the page", "saved_way_to_pay": true},
	} {
		button := map[string]any{"ref": "c1", "label": "Continue"}
		maps.Copy(button, says)
		o := &order{page: map[string]any{"controls": []any{button}}}
		in, err := o.fills("https://shop.example/order", "Continue", nil)
		if err != nil {
			t.Fatal(err)
		}
		steps := in["steps"].([]map[string]any)
		want := map[string]any{"click": "c1", "label": "Continue", "submits": true}
		maps.Copy(want, says)
		if click := steps[len(steps)-1]; !reflect.DeepEqual(click, want) {
			t.Errorf("%s: %v, want %v", name, click, want)
		}
	}
}
