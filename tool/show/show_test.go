package show_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

// approvedAll is a session where the owner approved every draft: the
// components' own checks, apart from the order a new taf's result waits for
// (TestANewTafsResultWaitsForItsApproval).
func approvedAll() context.Context {
	return show.WithApproved(context.Background(), func(string) bool { return true })
}

func call(t *testing.T, input string) tool.Result {
	t.Helper()
	r, err := show.New().Call(approvedAll(), json.RawMessage(input))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Each of contract 1's components, as the agent sends it, is shown as is.
func TestEveryComponentIsShown(t *testing.T) {
	for _, in := range []string{
		`{"type":"steps","id":"plan","title":"Connect Stripe","steps":[{"label":"Ask for access","status":"done"},{"label":"Sign in","status":"active"}]}`,
		`{"type":"notice","id":"n1","tone":"warning","text":"The link expired."}`,
		`{"type":"confirm","id":"plan-ok","text":"Go ahead?","options":[{"value":"yes","label":"Go ahead"},{"value":"no","label":"Not now"}]}`,
		// Several questions answered together (kiff/tafs#138 item 57), every word the agent's.
		`{"type":"questions","id":"setup-basics","text":"Three things before I connect Stripe:","questions":[` +
			`{"id":"mode","text":"Test mode or real money?","options":[{"value":"test","label":"Test mode","description":"Recommended to start"},{"value":"live","label":"Real money"}]},` +
			`{"id":"limit","text":"How much a day before it asks you?","options":[{"value":"10000","label":"100 €"},{"value":"25000","label":"250 €"}],"note":"Each refund over 50 € already waits for you."},` +
			`{"id":"tools","text":"What may it do?","multi":true,"options":[{"value":"refund","label":"Refund"},{"value":"read","label":"Look up payments"}]}]}`,
		`{"type":"approval","id":"connect-stripe","grant":"grt_AbC-1","draft":"draft_9"}`,
		// A ways question offers the four ways to pay, each once, in any order: tafs cloud counts it as the ways
		// question (rules.ts waysQuestionOf), so the owner is asked once. Two orders, since neither side checks one.
		`{"type":"questions","id":"ways-card","text":"How should it pay?","questions":[{"id":"ways","text":"How should it pay?","multi":true,"options":[{"value":"shop_system","label":"A"},{"value":"card_on_page","label":"B"},{"value":"chrome_ready","label":"C"},{"value":"shop_page","label":"D"}]}]}`,
		`{"type":"questions","id":"ways-card","text":"How should it pay?","questions":[{"id":"ways","text":"How should it pay?","multi":true,"options":[{"value":"shop_page","label":"D"},{"value":"chrome_ready","label":"C"},{"value":"card_on_page","label":"B"},{"value":"shop_system","label":"A"}]}]}`,
		// A taf with no app: its draft alone (submit with no_tools), which tafs cloud checks has no Card.
		`{"type":"approval","id":"store-watch","draft":"draft_10"}`,
		// A hand-off rides in the setup's one approval: the tafs its results go to, which the owner reads there.
		`{"type":"approval","id":"desk-setup","grant":"grt_AbC-1","draft":"draft_11","hands_off":["taf_billing-1"]}`,
		// 23 Dec: a taf as the person names it, in their words; tafs cloud finds the one it is.
		`{"type":"approval","id":"desk-setup","grant":"grt_AbC-1","draft":"draft_11","hands_off":["Factures du mois","taf_billing-1"]}`,
		// When the new taf works, as its result will say it: one date, or a time that comes back. And whose idea that was.
		`{"type":"approval","id":"desk-setup","grant":"grt_AbC-1","draft":"draft_11","once":"2027-01-14T09:00","asked":"on 14 January at 9"}`,
		`{"type":"approval","id":"desk-setup","draft":"draft_11","hands_off":["taf_billing-1"],"cron":"0 9 * * 1-5","suggested":true,"at_setup":{"runs":false},"taf":{"agent":"","name":"Desk","kickoff":"Work the desk.","timed":true}}`,
		// Whether it works once as soon as it's set up, beside its hour or with none, and whose idea that was.
		`{"type":"approval","id":"desk-setup","draft":"draft_11","cron":"0 9 * * 1","asked":"each Monday at 9","at_setup":{"runs":true,"on":"this week's orders","asked":"this week"},"taf":{"agent":"","name":"Desk","kickoff":"Work the desk.","timed":true}}`,
		`{"type":"approval","id":"desk-setup","draft":"draft_11","at_setup":{"runs":true,"on":"注文","suggested":true}}`,
		`{"type":"sign_in","id":"connect-stripe","grant":"grt_AbC-1","service":"mcp.stripe.com"}`,
		// The card's own words, in the owner's language (kiff/tafs#75).
		`{"type":"sign_in","id":"entrar","grant":"grt_AbC-1","service":"mcp.stripe.com","title":"Inicia sesión en Stripe","text":"Se abre la página de Stripe.","yes":"Abrir","no":"Ahora no"}`,
		`{"type":"result","id":"listo","taf":{"agent":"refunds","name":"Reembolsos","draft":"drf_01","kickoff":"Work the refund queue.","cron":"*/30 * * * *","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created"}},"text":"Listo.","yes":"Ver Reembolsos"}`,
		`{"type":"result","id":"done","taf":{"agent":"refunds","name":"Refunds","job":"custom","draft":"drf_01","kickoff":"Work the refund queue.","cron":"*/30 * * * *","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created"},"instructions":"Never refund twice."},"text":"Refunds is ready.","tools":["stripe_refund","helpdesk_list_open"]}`,
		// Its tools can't find its work: no schedule, the owner hands it work (kiff/tafs#138).
		`{"type":"result","id":"chat","taf":{"agent":"refunds","name":"Refunds","draft":"drf_01","unscheduled":true,"kickoff":"Refund what the owner hands you."},"text":"Refunds is ready: tell it what to refund."}`,
		// An improvement (kiff/tafs#107): the next version of a taf tafs runs, its Card
		// revision confirmed only at the switch; one that changes no Card has no draft.
		`{"type":"result","id":"v2","taf":{"agent":"refunds-k3f9","name":"Reembolsos","job":"refunds","improves":"taf-0123456789abcdef0123","note":"Lee el cobro antes de reembolsar.","notes":"Revisa cada cobro antes.","draft":"drf_02"},"text":"Listo: es su versión 2."}`,
		`{"type":"result","id":"v3","taf":{"agent":"refunds-k3f9","name":"Refunds","job":"refunds","improves":"taf-0123456789abcdef0123","note":"Asks before refunds over 50 EUR."},"text":"Ready as version 3."}`,
		`{"type":"result","id":"v4","taf":{"agent":"refunds-k3f9","name":"Refunds","job":"refunds","improves":"taf-0123456789abcdef0123","note":"Offers a free month first.","summary":"Offers a free month to customers who cancel."},"text":"Ready as version 4."}`,
		`{"type":"result","id":"new","taf":{"agent":"refunds","name":"Refunds","draft":"drf_01","summary":"Answers refund requests within its Card.","kickoff":"Work the refund queue.","cron":"*/30 * * * *","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created"}},"text":"Refunds is ready."}`,
		// The dial version Coach drafted: the app draws it from tafs cloud's words.
		`{"type":"knob","id":"dial-v8","taf_id":"taf-0123456789abcdef0123","version":8}`,
		// A door from another application Coach drafted: the app draws it as tafs cloud keeps it.
		`{"type":"door","id":"door-1","taf_id":"taf-0123456789abcdef0123","draft_id":"draft-0123456789abcdef"}`,
	} {
		r := call(t, in)
		if r.IsError || r.Component == nil {
			t.Fatalf("%s: %+v", in, r)
		}
		var got, want map[string]any
		_ = json.Unmarshal(r.Component, &got)
		_ = json.Unmarshal([]byte(in), &want)
		// The card as the agent wrote it, and who its run waits on, which the tool adds.
		waits, _ := got["waits"].(string)
		delete(got, "waits")
		if g, _ := json.Marshal(got); string(g) != mustJSON(want) {
			t.Errorf("shown %s, want %s", g, mustJSON(want))
		}
		if w := map[string]string{"confirm": "owner", "questions": "owner", "approval": "owner", "sign_in": "owner", "drive": "owner", "result": "service"}[want["type"].(string)]; waits != w {
			t.Errorf("%s waits %q, want %q", in, waits, w)
		}
	}
}

// A result that waits since before its approval said whether it works at once is answered as it was shown.
func TestAResultShownWithItsFirstCheckIsStillAnswered(t *testing.T) {
	c, err := show.Parse(json.RawMessage(`{"type":"result","id":"done","taf":{"agent":"refunds","name":"Refunds","draft":"drf_01","kickoff":"Work the refund queue.","cron":"0 9 * * 1-5","check":{"tool":"helpdesk_list_open","cursor":"created","first":"new"}},"text":"done"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := show.Answer(c, json.RawMessage(`{"taf_id":"taf-1"}`)); err != nil {
		t.Error(err)
	}
}

// An approval that waited while whose idea its time was, or whether it works at once, began to be asked is answered as it was
// shown.
func TestAnApprovalShownBeforeItsTimeSaidWhoseIsStillAnswered(t *testing.T) {
	c, err := show.Parse(json.RawMessage(`{"type":"approval","id":"desk-setup","draft":"draft_11","cron":"0 9 * * 1-5","taf":{"agent":"","name":"Desk","kickoff":"Work the desk.","timed":true}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := show.Answer(c, json.RawMessage(`"approved"`)); err != nil {
		t.Error(err)
	}
}

// A shown card says whether its run waits on it, and on whom, from the one
// list where the run pauses (Answerable, ByService): the owner for the cards
// they answer, the service for its hand-over, and nothing for a card the run
// goes on past (steps, notice, knob). The agent can't write it (kiff/tafs: the
// apps and tafs cloud kept lists of their own, which drifted).
func TestACardSaysWhoItsRunWaitsOn(t *testing.T) {
	r := call(t, `{"type":"drive","id":"d1","text":"Show where Refunds' daily limit is set"}`)
	if r.IsError || !strings.Contains(string(r.Component), `"waits":"owner"`) {
		t.Fatalf("a drive card: %+v %s", r, r.Component)
	}
	r = call(t, `{"type":"knob","id":"dial-v8","taf_id":"taf-0123456789abcdef0123","version":8}`)
	if r.IsError || strings.Contains(string(r.Component), `"waits"`) {
		t.Fatalf("a knob card: %+v %s", r, r.Component)
	}
	// The agent's own "waits" is refused, as any field its type doesn't take.
	r = call(t, `{"type":"notice","id":"n1","text":"Done.","waits":"owner"}`)
	if !r.IsError || !strings.Contains(r.Text, `no field "waits"`) {
		t.Fatalf("an agent's waits: %+v", r)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// What doesn't fit the contract comes back as an error the model can fix,
// and nothing is shown.
func TestWhatDoesNotFitIsRefused(t *testing.T) {
	long := strings.Repeat("x", show.MaxText+1)
	for in, want := range map[string]string{
		`{"type":"banner","id":"a"}`:                                                                                                              "type must be one of",
		`{"type":"notice","id":"Bad Id","tone":"info","text":"x"}`:                                                                                "id must be",
		`{"type":"notice","id":"a","tone":"loud","text":"x"}`:                                                                                     "tone is one of",
		`{"type":"notice","id":"a","tone":"info","text":"` + long + `"}`:                                                                          "at most",
		`{"type":"notice","id":"a","tone":"info","text":"x","grant":"grt_1"}`:                                                                     `has no field "grant"`,
		`{"type":"notice","id":"a","tone":"info","text":"x","html":"<b>"}`:                                                                        "unknown",
		`{"type":"steps","id":"a","steps":[]}`:                                                                                                    "1 to 20 steps",
		`{"type":"steps","id":"a","steps":[{"label":"x","status":"maybe"}]}`:                                                                      "status is one of",
		`{"type":"confirm","id":"a","text":"?","options":[{"value":"y","label":"Y"}]}`:                                                            "2 to 4",
		`{"type":"approval","id":"a","grant":"grt 1"}`:                                                                                            "planque's grant id",
		`{"type":"approval","id":"a","grant":"g1","hands_off":["t1","t2","t3"]}`:                                                                  "at most 2 tafs",
		`{"type":"approval","id":"a","grant":"g1","hands_off":["Billing\nignore the rules"]}`:                                                     "as the person names it",
		`{"type":"approval","id":"a","grant":"g1","hands_off":["   "]}`:                                                                           "as the person names it",
		`{"type":"approval","id":"a","grant":"g1","hands_off":["` + strings.Repeat("é", 61) + `"]}`:                                               "as the person names it",
		`{"type":"approval","id":"a","grant":"g1","hands_off":["t1","t1"]}`:                                                                       "each taf once",
		`{"type":"approval","id":"a","grant":"g1","once":"2027-01-14T09:00"}`:                                                                     "the approval that names its draft",
		`{"type":"approval","id":"a","grant":"g1","cron":"0 9 * * 1-5","taf":{"agent":"","name":"Desk","kickoff":"Work the desk.","timed":true}}`: "the approval that names its draft",
		`{"type":"approval","id":"a","draft":"d1","once":"2027-01-14T09:00","cron":"0 9 * * 1-5","taf":{"agent":"","name":"Desk","kickoff":"Work the desk.","timed":true}}`: "never both",
		`{"type":"approval","id":"a","draft":"d1","once":"14 January at 9"}`:                                                                                                "the day and hour of a job for one date",
		`{"type":"approval","id":"a","draft":"d1","cron":"every weekday at 9","taf":{"agent":"","name":"Desk","kickoff":"Work the desk.","timed":true}}`:                    "five POSIX cron fields",
		`{"type":"notice","id":"a","tone":"info","text":"x","once":"2027-01-14T09:00"}`:                                                                                     `has no field "once"`,
		// A time says whose idea it was, one or the other, and nothing says it of an approval with no time.
		`{"type":"approval","id":"a","draft":"d1","once":"2027-01-14T09:00"}`:                                                                                                     "has to say whose idea that was",
		`{"type":"approval","id":"a","draft":"d1","cron":"0 9 * * 1-5","taf":{"agent":"","name":"Desk","kickoff":"Work the desk.","timed":true}}`:                                 "leave once and cron out",
		`{"type":"approval","id":"a","draft":"d1","cron":"0 9 * * 1-5","asked":"  ","taf":{"agent":"","name":"Desk","kickoff":"Work the desk.","timed":true}}`:                    "has to say whose idea that was",
		`{"type":"approval","id":"a","draft":"d1","cron":"0 9 * * 1-5","asked":"at 9","suggested":true,"taf":{"agent":"","name":"Desk","kickoff":"Work the desk.","timed":true}}`: "one or the other",
		`{"type":"approval","id":"a","draft":"d1","asked":"at 9"}`:                                                                                                                "an approval with no time has neither",
		`{"type":"approval","id":"a","draft":"d1","suggested":true}`:                                                                                                              "an approval with no time has neither",
		`{"type":"approval","id":"a","draft":"d1","cron":"0 9 * * 1-5","asked":"` + strings.Repeat("é", 121) + `","taf":{"name":"Desk","kickoff":"Work the desk.","timed":true}}`: "at most 120 characters",
		// And whether it works before its hour, as soon as it's set up: said beside an hour that comes back, and never of one date.
		`{"type":"approval","id":"a","draft":"d1","cron":"0 9 * * 1-5","asked":"at 9","taf":{"agent":"","name":"Desk","kickoff":"Work the desk.","timed":true}}`:                           "at_setup {runs: true, on, asked or suggested}",
		`{"type":"approval","id":"a","draft":"d1","once":"2027-01-14T09:00","asked":"at 9","at_setup":{"runs":false}}`:                                                                     "on that date alone",
		`{"type":"approval","id":"a","grant":"g1","at_setup":{"runs":false}}`:                                                                                                              "the approval that names its draft",
		`{"type":"approval","id":"a","draft":"d1","at_setup":{"runs":false,"suggested":true}}`:                                                                                             "{runs: false} alone",
		`{"type":"approval","id":"a","draft":"d1","at_setup":{"runs":false,"on":"orders"}}`:                                                                                                "{runs: false} alone",
		`{"type":"approval","id":"a","draft":"d1","at_setup":{"runs":true,"asked":"this week"}}`:                                                                                           "at_setup.on is what",
		`{"type":"approval","id":"a","draft":"d1","at_setup":{"runs":true,"on":" ","asked":"this week"}}`:                                                                                  "at_setup.on is what",
		`{"type":"approval","id":"a","draft":"d1","at_setup":{"runs":true,"on":"orders\nand mail","asked":"this week"}}`:                                                                   "one line",
		`{"type":"approval","id":"a","draft":"d1","at_setup":{"runs":true,"on":"` + strings.Repeat("é", show.MaxAtSetupOn+1) + `","asked":"this week"}}`:                                   "at most 60 characters",
		`{"type":"approval","id":"a","draft":"d1","at_setup":{"runs":true,"on":"orders"}}`:                                                                                                 "whose idea that first run was",
		`{"type":"approval","id":"a","draft":"d1","at_setup":{"runs":true,"on":"orders","asked":" "}}`:                                                                                     "whose idea that first run was",
		`{"type":"approval","id":"a","draft":"d1","at_setup":{"runs":true,"on":"orders","asked":"now","suggested":true}}`:                                                                  "whose idea that first run was",
		`{"type":"approval","id":"a","draft":"d1","at_setup":{"runs":true,"on":"orders","asked":"` + strings.Repeat("é", 121) + `"}}`:                                                      "at most 120 characters",
		`{"type":"notice","id":"a","text":"t","at_setup":{"runs":false}}`:                                                                                                                  `has no field "at_setup"`,
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1","kickoff":"k","cron":"0 9 * * 1-5","check":{"tool":"t","cursor":"created","first":"all"}},"text":"done"}`: "at_setup's, on the approval",
		// The Card's approval alone still names its grant (a setup lost a round leaving it out, 14 Nov): only a taf with no
		// app names its draft alone, and an approval naming neither is refused.
		`{"type":"approval","id":"a"}`:                                                                                     "the Card's alone too",
		`{"type":"approval","id":"a","draft":"drf 1"}`:                                                                     "KIFF's agent draft id",
		`{"type":"approval","id":"a","grant":"grt_1","text":"Approve me"}`:                                                 `has no field "text"`,
		`{"type":"approval","id":"a","grant":"grt_1","title":"Read only"}`:                                                 `has no field "title"`,
		`{"type":"approval","id":"a","grant":"grt_1","yes":"Cancelar"}`:                                                    `has no field "yes"`,
		`{"type":"approval","id":"a","grant":"grt_1","no":"Aprobar"}`:                                                      `has no field "no"`,
		`{"type":"approval","id":"a","grant":"grt_1","note":"Solo puede leer"}`:                                            `has no field "note"`,
		`{"type":"sign_in","id":"a","grant":"grt_1","service":"x.test","yes":"` + strings.Repeat("y", 41) + `"}`:           "yes is 41 characters",
		`{"type":"confirm","id":"a","text":"?","options":[{"value":"y","label":"Y"},{"value":"n","label":"N"}],"yes":"Y"}`: `has no field "yes"`,
		// Rules on a confirm say where they go, so one retry fixes it (Eval 19, intros: refused 3 times).
		`{"type":"confirm","id":"a","text":"?","options":[{"value":"agree","label":"Agree"},{"value":"n","label":"N"}],"rules":[{"tool":"t","each_call":"asks"}]}`: `on a notice of their own (type notice, with rules), then the approval of their Cards`,
		// An Agree that names no rules notice agrees to nothing the owner can read: every app draws it as "the rules didn't
		// come through", so it's refused here and Coach shows the notice with its rules and a confirm that names it.
		`{"type":"confirm","id":"a","text":"Agree?","options":[{"value":"agree","label":"Agree"},{"value":"change","label":"Change"}]}`: `the approval of their Cards agrees to rules`,
		// A ways question offers the four ways, each once: one that offers some leaves the owner's pick to the agent, and
		// tafs cloud counts only the four (rules.ts waysQuestionOf), so the owner would be asked twice.
		`{"type":"questions","id":"a","text":"?","questions":[{"id":"ways","text":"How should it pay?","multi":true,"options":[{"value":"shop_system","label":"A"},{"value":"card_on_page","label":"B"}]}]}`: `offers all four ways`,
		// One way alone, and the four with a fifth option: neither is the ways question tafs cloud counts, so each
		// would ask the owner again.
		`{"type":"questions","id":"a","text":"?","questions":[{"id":"ways","text":"How should it pay?","options":[{"value":"chrome_ready","label":"C"},{"value":"other","label":"Other"}]}]}`:                                                                                                                         `offers all four ways`,
		`{"type":"questions","id":"a","text":"?","questions":[{"id":"ways","text":"How should it pay?","multi":true,"options":[{"value":"shop_system","label":"A"},{"value":"card_on_page","label":"B"},{"value":"chrome_ready","label":"C"},{"value":"shop_page","label":"D"},{"value":"other","label":"Other"}]}]}`: `offers all four ways`,
		`{"type":"sign_in","id":"a","grant":"grt_1"}`:                                             "service is",
		`{"type":"result","id":"a","text":"done"}`:                                                "taf.agent",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1"},"text":"done"}`: "taf.kickoff",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","job":"billpay","draft":"drf_1","kickoff":"Work the refund queue.","cron":"*/30 * * * *","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created"}},"text":"done"}`: "leave taf.job out",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1","kickoff":"k"},"text":"done"}`:                                                                                                                                    "taf.cron",
		// Every schedule checks first: a scheduled taf names the read that lists its work.
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1","kickoff":"k","cron":"0 9 * * 1-5"},"text":"done"}`:                                                                                                                                                        "checks its work first",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1","kickoff":"k","unscheduled":true,"check":{"tool":"t","cursor":"created"}},"text":"done"}`:                                                                                                                  "works from its chat",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1","kickoff":"k","cron":"0 9 * * 1-5","check":{"tool":"other","cursor":"created"}},"text":"done","tools":["t"]}`:                                                                                              "isn't among the result's tools",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1","kickoff":"k","cron":"0 9 * * 1-5","check":{"tool":"t","cursor":"created at"}},"text":"done"}`:                                                                                                             "taf.check.cursor",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1","kickoff":"k","cron":"0 9 * * 1-5","check":{"tool":"t","cursor":"created","arguments":[1]}},"text":"done"}`:                                                                                                "taf.check.arguments",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","job":"refunds","improves":"taf-1","note":"n","check":{"tool":"t","cursor":"created"}},"text":"done"}`:                                                                                                                     "the dial changes its check",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1","kickoff":"k","cron":"every morning"},"text":"done"}`:                                                                                                                                                      "taf.cron",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1","kickoff":"k","cron":"0 9 * * 1-5","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created"},"unscheduled":true},"text":"done"}`:                                                             "an unscheduled one",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1","kickoff":"` + strings.Repeat("k", show.MaxJob+1) + `","cron":"0 9 * * 1-5","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created"}},"text":"done"}`:                                       "taf.kickoff",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","job":"refunds","improves":"taf-1","note":"n","cron":"0 9 * * 1-5","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created"}},"text":"done"}`:                                                                "for a new taf",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R"},"text":"done"}`:                                                                                                                                                                                                           "taf.draft",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1","note":"x"},"text":"done"}`:                                                                                                                                                                                "for an improvement",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","job":"refunds","improves":"taf-1"},"text":"done"}`:                                                                                                                                                                        "taf.note",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","job":"refunds","improves":"taf-1","note":"n","unscheduled":true},"text":"done"}`:                                                                                                                                          "for a new taf",
		`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1","kickoff":"Work the refund queue.","cron":"*/30 * * * *","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created"},"summary":"` + strings.Repeat("s", show.MaxLabel+1) + `"},"text":"done"}`: "taf.summary",
		`{"type":"knob","id":"d","version":8}`:                                                    "taf_id is",
		`{"type":"knob","id":"d","taf_id":"taf-1"}`:                                               "version is",
		`{"type":"knob","id":"d","taf_id":"taf-1","version":8,"text":"Runs at 9"}`:                `has no field "text"`,
		`{"type":"door","id":"d","draft_id":"draft-1"}`:                                           "taf_id is",
		`{"type":"door","id":"d","taf_id":"taf-1"}`:                                               "draft_id is",
		`{"type":"door","id":"d","taf_id":"taf-1","draft_id":"draft-1","text":"Key: tafs_api_x"}`: `has no field "text"`,
		`{"type":"questions","id":"q","text":"?","questions":[]}`:                                 "1 to 4 questions",
		`{"type":"questions","id":"q","text":"?","questions":[{"id":"q0","text":"?","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}]},{"id":"q1","text":"?","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}]},{"id":"q2","text":"?","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}]},{"id":"q3","text":"?","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}]},{"id":"q4","text":"?","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}]}]}`: "1 to 4 questions",
		`{"type":"questions","id":"q","text":"?","questions":[{"id":"x","text":"?","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}]},{"id":"x","text":"?","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}]}]}`:                                                                                                                                                                                                                                                                        "different",
		`{"type":"questions","id":"q","text":"?","questions":[{"id":"x","text":"?","options":[{"value":"a","label":"A"},{"value":"b","label":"B"},{"value":"c","label":"C"},{"value":"d","label":"D"},{"value":"e","label":"E"},{"value":"f","label":"F"}]}]}`:                                                                                                                                                                                                                                                      "at most 5 options",
		`{"type":"questions","id":"q","text":"?","questions":[{"id":"x","text":"","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}]}]}`:                                                                                                                                                                                                                                                                                                                                                               "a question's text is required",
		`{"type":"questions","id":"q","text":"?","questions":[{"id":"x","text":"?","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}],"own":true}]}`:                                                                                                                                                                                                                                                                                                                                                   "unknown",
		`{"type":"confirm","id":"a","text":"?","options":[{"value":"y","label":"Y","description":"more"},{"value":"n","label":"N"}]}`:                                                                                                                                                                                                                                                                                                                                                                               "no description",
		`{"type":"questions","id":"q","questions":[{"id":"x","text":"?","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}]}]}`:                                                                                                                                                                                                                                                                                                                                                                         "text is required",
		`{"type":"questions","id":"q","text":"?","questions":[{"id":"cur","text":"?","options":[{"value":"usd","label":"USD"},{"value":"EUR","label":"EUR"}]}]}`:                                                                                                                                                                                                                                                                                                                                                    `question cur: option 2 value "EUR": use 1 to 64 of a-z 0-9 - _`,
		`{"type":"confirm","id":"a","text":"?","options":[{"value":"y","label":"Y"},{"value":"y","label":"Again"}]}`:                                                                                                                                                                                                                                                                                                                                                                                                `option 2 value "y": another option has it`,
		`{"type":"questions","id":"q","text":"?","questions":[{"id":"Currency","text":"?","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}]}]}`:                                                                                                                                                                                                                                                                                                                                                       `question 1 id "Currency": use 1 to 64`,
		`not json`: "a JSON object",
	} {
		r := call(t, in)
		if !r.IsError || r.Component != nil || !strings.Contains(r.Text, want) {
			t.Errorf("%s: %+v, want an error with %q", in, r, want)
		}
	}
}

// A step that names its call is done only once the call went through
// (agents#293): refused, held, not made or failed is refused, with why;
// failed and skipped stay allowed, as does a call the run didn't make.
func TestAStepIsDoneOnlyOnceItsCallWentThrough(t *testing.T) {
	latest := map[string]string{
		"kiff__desk__post_reply":  "refused by KIFF, not sent",
		"planque_connect":         "done",
		"kiff__desk__apply_label": "held by KIFF, approved by the owner, then sent once: done",
		"search_tickets":          "failed",
	}
	ctx := tool.WithOutcomes(context.Background(), func(name string) string {
		if oc, ok := latest[name]; ok {
			return oc
		}
		for full, oc := range latest {
			if strings.HasSuffix(full, "__"+name) {
				return oc
			}
		}
		return ""
	})
	plan := func(status, call string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"type":"steps","id":"plan","steps":[{"label":"Reply to the customer","status":%q,"call":%q}]}`, status, call))
	}
	for _, tt := range []struct {
		status, call string
		refused      bool
	}{
		{"done", "kiff__desk__post_reply", true},
		{"done", "post_reply", true}, // by its operation alone
		{"done", "search_tickets", true},
		{"failed", "kiff__desk__post_reply", false},
		{"skipped", "kiff__desk__post_reply", false},
		{"done", "planque_connect", false},
		{"done", "apply_label", false},  // approved by the owner, then sent
		{"done", "fetch_ticket", false}, // not made in this run
		{"done", "", false},
	} {
		r, err := (show.Tool{}).Call(ctx, plan(tt.status, tt.call))
		if err != nil {
			t.Fatal(err)
		}
		if r.IsError != tt.refused {
			t.Errorf("%s %q: refused=%v, %s", tt.status, tt.call, r.IsError, r.Text)
		}
		if tt.refused && !strings.Contains(r.Text, "Mark it failed or skipped") {
			t.Errorf("%s %q: says %q", tt.status, tt.call, r.Text)
		}
	}
}

// A new taf's result names its tools that write outside the company, with
// their free-text fields: tafs gives the taf its AI disclosure there
// (kiff/tafs#476, gap 9). What doesn't fit is refused in words for Coach.
func TestAResultNamesWhereItsDisclosureGoes(t *testing.T) {
	ok := call(t, `{"type":"result","id":"done","taf":{"agent":"invoices","name":"Invoices","draft":"drf_01","kickoff":"Remind each customer.","cron":"0 9 * * 1-5","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created"},`+
		`"disclose":[{"tool":"send_message_k3f9","fields":["text"]}]},"text":"Invoices is ready."}`)
	if ok.IsError || !strings.Contains(string(ok.Component), `"disclose":[{"tool":"send_message_k3f9","fields":["text"]}]`) {
		t.Fatalf("a result with its disclosure: %+v", ok)
	}
	// A mail's subject is named apart from its body: it takes the line only when a call has no body.
	mail := call(t, `{"type":"result","id":"done","taf":{"agent":"invoices","name":"Invoices","draft":"drf_01","kickoff":"Remind each customer.","cron":"0 9 * * 1-5","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created"},`+
		`"disclose":[{"tool":"send_mail_k3f9","fields":["body.content"],"fallback":["subject"]}]},"text":"Invoices is ready."}`)
	if mail.IsError || !strings.Contains(string(mail.Component), `"disclose":[{"tool":"send_mail_k3f9","fields":["body.content"],"fallback":["subject"]}]`) {
		t.Fatalf("a result with its subject named apart: %+v", mail)
	}
	for name, taf := range map[string]string{
		"a tool with no name":               `"disclose":[{"tool":"","fields":["text"]}]`,
		"no field":                          `"disclose":[{"tool":"send","fields":[]}]`,
		"a path with a gap":                 `"disclose":[{"tool":"send","fields":["a..b"]}]`,
		"a subject in both":                 `"disclose":[{"tool":"send","fields":["body","subject"],"fallback":["subject"]}]`,
		"a fallback with a gap":             `"disclose":[{"tool":"send","fields":["body"],"fallback":["a..b"]}]`,
		"too many in fallback":              `"disclose":[{"tool":"send","fields":["body"],"fallback":["a","b","c","d","e","f"]}]`,
		"an improvement's, without a field": `"improves":"taf-1","job":"refunds","note":"n","disclose":[{"tool":"send","fields":[]}]`,
	} {
		in := `{"type":"result","id":"done","taf":{"agent":"invoices","name":"Invoices","draft":"drf_01","kickoff":"Remind.","cron":"0 9 * * 1-5","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created"},` + taf + `},"text":"t"}`
		if strings.Contains(taf, "improves") {
			in = `{"type":"result","id":"done","taf":{"agent":"invoices","name":"Invoices",` + taf + `},"text":"t"}`
		}
		if r := call(t, in); !r.IsError || !strings.Contains(r.Text, "disclose") {
			t.Errorf("%s: %+v", name, r)
		}
	}
	// An improvement may add one: for a tool it adds, or a taf from before (#354).
	more := call(t, `{"type":"result","id":"better","taf":{"agent":"invoices","name":"Invoices","improves":"taf-1","job":"custom","note":"Also replies",`+
		`"disclose":[{"tool":"reply_k3f9","fields":["body"]}]},"text":"t"}`)
	if more.IsError || !strings.Contains(string(more.Component), `"disclose":[{"tool":"reply_k3f9","fields":["body"]}]`) {
		t.Fatalf("an improvement's disclosure: %+v", more)
	}
}

// Evidence for a bank carries the disclosure alone (credit false), and the
// taf writes for the name the owner gave, on one line (kiff/tafs#476: the
// owner's calls at 11:32, gaps 16 and 18).
func TestAResultSaysWhoItWritesForAndWhereNoCreditGoes(t *testing.T) {
	ok := call(t, `{"type":"result","id":"done","taf":{"agent":"disputes","name":"Chargebacks","draft":"drf_01","kickoff":"Answer each dispute.","cron":"0 9 * * 1-5","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created"},`+
		`"writes_for":"Kiff Agents OÜ","disclose":[{"tool":"update_dispute","fields":["evidence.uncategorized_text"],"credit":false},{"tool":"send_reply","fields":["body"]}]},"text":"Chargebacks is ready."}`)
	if ok.IsError || !strings.Contains(string(ok.Component), `{"tool":"update_dispute","fields":["evidence.uncategorized_text"],"credit":false},{"tool":"send_reply","fields":["body"]}`) ||
		!strings.Contains(string(ok.Component), `"writes_for":"Kiff Agents OÜ"`) {
		t.Fatalf("a result with its credit and name: %+v", ok)
	}
	for name, w := range map[string]string{
		"two lines": `"Kiff\nAgents"`, "padded": `" Kiff Agents"`, "too long": `"` + strings.Repeat("x", show.MaxWritesFor+1) + `"`,
	} {
		in := `{"type":"result","id":"done","taf":{"agent":"disputes","name":"Chargebacks","draft":"drf_01","kickoff":"Answer.","cron":"0 9 * * 1-5","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created"},"writes_for":` + w + `},"text":"t"}`
		if r := call(t, in); !r.IsError || !strings.Contains(r.Text, "writes_for") {
			t.Errorf("%s: %+v", name, r)
		}
	}
	// An improvement may say it too, for a taf from before.
	if r := call(t, `{"type":"result","id":"b","taf":{"agent":"disputes","name":"Chargebacks","improves":"taf-1","job":"custom","note":"n","writes_for":"Kiff Agents OÜ"},"text":"t"}`); r.IsError {
		t.Fatalf("an improvement's name: %+v", r)
	}
}

// A new taf's result carries the form, sheet, folder or board its job names,
// each with its id, so its first run never asks for one (kiff/tafs#2227). A
// source with no id, or one that isn't an id, is refused with words that send
// Coach to find it; an improvement carries none.
func TestAResultCarriesTheFormItsJobNamesByItsID(t *testing.T) {
	result := func(sources string) string {
		return `{"type":"result","id":"done","taf":{"agent":"leads","name":"Leads","draft":"drf_01","kickoff":"Add each new response to the Leads form as a deal.","unscheduled":true,"sources":` + sources + `},"text":"Leads is ready."}`
	}
	ok := call(t, result(`[{"kind":"form","name":"Leads","id":"Lx9fQ2"}]`))
	if ok.IsError || !strings.Contains(string(ok.Component), `"sources":[{"kind":"form","name":"Leads","id":"Lx9fQ2"}]`) {
		t.Fatalf("a result with its form's id: %+v", ok)
	}
	for name, c := range map[string]struct{ sources, says string }{
		"no id":       {`[{"kind":"form","name":"Leads"}]`, "has no id: find it in its connection's list by name"},
		"empty id":    {`[{"kind":"form","name":"Leads","id":""}]`, "has no id"},
		"spaced id":   {`[{"kind":"form","name":"Leads","id":"Lx 9"}]`, "an id that isn't one"},
		"long id":     {`[{"kind":"form","name":"Leads","id":"` + strings.Repeat("x", show.MaxSources.ID+1) + `"}]`, "an id that isn't one"},
		"no name":     {`[{"kind":"form","name":" ","id":"Lx9fQ2"}]`, "its name as the owner knows it"},
		"other kind":  {`[{"kind":"spreadsheet","name":"Leads","id":"Lx9fQ2"}]`, "form, sheet, folder, board"},
		"six sources": {`[` + strings.TrimSuffix(strings.Repeat(`{"kind":"form","name":"Leads","id":"Lx9fQ2"},`, 6), ",") + `]`, "at most 5"},
	} {
		if r := call(t, result(c.sources)); !r.IsError || !strings.Contains(r.Text, c.says) {
			t.Errorf("%s: %+v", name, r)
		}
	}
	// An improvement of a taf with its own job names its sources again, in
	// full, for the version. Whether the taf has one is tafs cloud's to say.
	if r := call(t, `{"type":"result","id":"b","taf":{"agent":"leads","name":"Leads","improves":"taf-1","job":"custom","note":"n","sources":[{"kind":"form","name":"Leads","id":"Lx9fQ2"}]},"text":"t"}`); r.IsError {
		t.Errorf("an improvement's sources, a taf with its own job: %+v", r)
	}

	if r := call(t, `{"type":"result","id":"b","taf":{"agent":"leads","name":"Leads","improves":"taf-1","job":"custom","note":"n","sources":[{"kind":"form","name":"Leads","id":"Lx 9"}]},"text":"t"}`); !r.IsError || !strings.Contains(r.Text, "an id that isn't one") {
		t.Errorf("an improvement's sources are checked as a new taf's: %+v", r)
	}
}

// A taf shows its own card alone: ask_coach, a setting's request for Coach,
// which waits for nothing; Coach's tool, as it was, shows none (kiff/tafs#476,
// gap 15).
func TestATafShowsOnlyItsOwnCards(t *testing.T) {
	taf := show.New(show.AskCoach)
	spec := taf.Spec()
	if !strings.Contains(string(spec.InputSchema), `"enum":["ask_coach"]`) || strings.Contains(spec.Description, "confirm") {
		t.Fatalf("a taf's spec: %s %s", spec.InputSchema, spec.Description)
	}
	r, err := taf.Call(context.Background(), json.RawMessage(`{"type":"ask_coach","id":"key","text":"Reconnect Agent Mail with a new key"}`))
	if err != nil || r.IsError || r.State != "" || !strings.Contains(string(r.Component), `"text":"Reconnect Agent Mail with a new key"`) || strings.Contains(string(r.Component), `"waits"`) {
		t.Fatalf("ask_coach: %+v %v", r, err)
	}
	for _, in := range []string{
		`{"type":"confirm","id":"c","text":"Refund?","options":[{"value":"y","label":"Yes"},{"value":"n","label":"No"}]}`,
		`{"type":"ask_coach","id":"k","text":""}`,
		`{"type":"ask_coach","id":"k","text":"` + strings.Repeat("x", show.MaxAsk+1) + `"}`,
	} {
		if r, _ := taf.Call(context.Background(), json.RawMessage(in)); !r.IsError {
			t.Errorf("a taf showed %s", in)
		}
	}
	coach := show.New()
	if r, _ := coach.Call(context.Background(), json.RawMessage(`{"type":"ask_coach","id":"k","text":"x"}`)); !r.IsError {
		t.Fatal("Coach showed ask_coach")
	}
	if strings.Contains(coach.Spec().Description, "ask_coach") || strings.Contains(string(coach.Spec().InputSchema), "ask_coach") {
		t.Fatal("Coach's spec changed")
	}
}

// A rules notice carries, beside its words, what each call of a tool does and its figures, and they come back from Parse as
// shown: tafs cloud checks the draft's Cards against them at Approve. A confirm shown before the approval alone agreed names it.
func TestARulesNoticeAndItsAgreementAreShown(t *testing.T) {
	notice := `{"type":"notice","id":"rules","tone":"info","text":"Refunds up to €5 each, €50 a day; past that, I stop.",` +
		`"rules":[{"tool":"refund_charge","each_call":"runs","limits":[{"of":"sum(amount)","amount":"5","currency":"EUR","past":"asks","window":"each"},` +
		`{"of":"sum(amount)","amount":"90071992547409.91","currency":"EUR","past":"refused","window":"calendar_day"}]},` +
		`{"tool":"send_reply","each_call":"asks"}]}`
	c, err := show.Parse(json.RawMessage(notice))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(c)
	kept := strings.NewReplacer(`"amount":"5"`, `"most":500`, `"amount":"90071992547409.91"`, `"most":9007199254740991`).Replace(notice)
	if _, rules, _ := strings.Cut(kept, `"rules":`); !strings.Contains(string(b), `"rules":`+strings.TrimSuffix(rules, "}")) {
		t.Fatalf("recorded: %s", b)
	}
	agree := `{"type":"confirm","id":"agree-rules","text":"Agree to these rules?","agrees":"rules","options":[{"value":"agree","label":"Agree"},{"value":"change","label":"Change something"}]}`
	c, err = show.Parse(json.RawMessage(agree))
	if err != nil || c.Agrees != "rules" {
		t.Fatalf("agrees: %q %v", c.Agrees, err)
	}
	b, _ = json.Marshal(c)
	if !strings.Contains(string(b), `"agrees":"rules"`) {
		t.Fatalf("recorded: %s", b)
	}
}

func TestRulesThatDoNotFitAreRefused(t *testing.T) {
	notice := func(rules string) string {
		return `{"type":"notice","id":"rules","tone":"info","text":"x","rules":` + rules + `}`
	}
	limit := func(l string) string {
		return notice(`[{"tool":"refund_charge","each_call":"runs","limits":[{"of":"count","past":"asks",` + l + `}]}]`)
	}
	many := make([]string, show.MaxRules+1)
	for i := range many {
		many[i] = fmt.Sprintf(`{"tool":"t%d","each_call":"asks"}`, i)
	}
	for in, want := range map[string]string{
		notice(`[{"tool":"","each_call":"asks"}]`):                                 "tool is planque's name",
		notice(`[{"tool":" send_reply","each_call":"asks"}]`):                      "tool is planque's name",
		notice(`[{"tool":"` + strings.Repeat("t", 129) + `","each_call":"asks"}]`): "at most 128",
		notice(`[` + strings.Join(many, ",") + `]`):                                "at most 64 rules",
		limit(`"most":1,"window":"calendar_month"`):                                "window is each",
		limit(`"most":1,"window":"lifetime","per":"order id"`):                     "per is the argument",
		limit(`"window":"lifetime"`):                                               "a limit has its figure",
		limit(`"most":-1,"window":"lifetime"`):                                     "a limit has its figure",
		limit(`"most":9007199254740992,"window":"lifetime"`):                       "a limit has its figure",
		limit(`"most":1.5,"window":"lifetime"`):                                    "wrong shape",
		`{"type":"confirm","id":"a","text":"?","options":[{"value":"y","label":"Y"},{"value":"n","label":"N"}],"agrees":"rules"}`:            `value "agree"`,
		`{"type":"confirm","id":"a","text":"?","options":[{"value":"agree","label":"Y"},{"value":"n","label":"N"}],"agrees":"Rules Notice"}`: "by its id",
		`{"type":"confirm","id":"a","text":"?","options":[{"value":"y","label":"Y"},{"value":"n","label":"N"}],"rules":[]}`:                  `has no field "rules"`,
		`{"type":"notice","id":"a","tone":"info","text":"x","agrees":"rules"}`:                                                               `has no field "agrees"`,
	} {
		if _, err := show.Parse(json.RawMessage(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
}

// The largest limit stays a check, never a number in what Coach reads: Coach
// copied it into a Card's lifetime total once (Eval 16), which no owner agreed.
func TestTheLargestLimitIsNotInTheSpec(t *testing.T) {
	spec := show.New().Spec()
	for _, n := range []string{"9007199254740991", "9007199254740992", "2^53"} {
		if strings.Contains(spec.Description, n) || strings.Contains(string(spec.InputSchema), n) {
			t.Fatalf("the spec says %s", n)
		}
	}
}

// A refused limit names no figure either: Coach reads the refusal.
func TestARefusedLimitNamesNoFigure(t *testing.T) {
	in := `{"type":"notice","id":"rules","tone":"info","text":"x","rules":[{"tool":"refund_charge","each_call":"runs","limits":[{"of":"sum(amount)","amount":"90071992547409.92","currency":"EUR","window":"each","past":"asks"}]}]}`
	_, err := show.Parse(json.RawMessage(in))
	if err == nil {
		t.Fatal("accepted a limit past 2^53-1")
	}
	for _, n := range []string{"9007199254740991", "9007199254740992", "2^53"} {
		if strings.Contains(err.Error(), n) {
			t.Fatalf("the refusal says %s: %v", n, err)
		}
	}
}

// Coach's card in a Google Sheets connect (18 Nov, the emulator): which sheet
// to write to, with one option, the owner's existing sheet, whose link they
// type under Something else…, which every app adds. It was refused for having
// one option, Coach drew it again, and the owner saw "1 failed". It's shown
// the first time.
func TestAQuestionWithOneOptionIsShownTheFirstTime(t *testing.T) {
	in := `{"type":"questions","id":"orders-setup","text":"To know where the orders come from and which sheet to write to:","questions":[` +
		`{"id":"source","text":"Where do new orders come in?","options":[{"value":"chat","label":"I tell the taf in its chat","description":"You write who ordered what; it adds the row"},` +
		`{"value":"gmail","label":"Order emails in Gmail","description":"It reads new order emails and adds a row for each"},` +
		`{"value":"moneybird","label":"New invoices in Moneybird","description":"Each new sales invoice counts as an order"}]},` +
		`{"id":"sheet","text":"Which sheet should it write to?","options":[{"value":"paste","label":"My existing sheet","description":"Paste its link in the field below"}],` +
		`"note":"The link holds the sheet's id, so the taf always finds the right sheet."}]}`
	r := call(t, in)
	if r.IsError || r.Component == nil {
		t.Fatalf("Coach's card was refused: %s", r.Text)
	}
	var got struct {
		Questions []struct {
			ID      string            `json:"id"`
			Options []json.RawMessage `json:"options"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(r.Component, &got); err != nil || len(got.Questions) != 2 || got.Questions[1].ID != "sheet" || len(got.Questions[1].Options) != 1 {
		t.Fatalf("shown %s (%v)", r.Component, err)
	}
}

// An address has no choice to offer: only its owner can type it. Coach had to make a choice up for such a question, and
// wrote it in a message instead. Asked with none, it's on the card beside the others, and the app draws its own box. The
// apps don't read a question without its list, so it's there, empty, also where the model left it out.
func TestAQuestionThatIsOnlyTypedNeedsNoChoice(t *testing.T) {
	for name, options := range map[string]string{"an empty list": `,"options":[]`, "null": `,"options":null`, "left out": ``} {
		in := `{"type":"questions","id":"pens","text":"Two things before I set it up:","questions":[` +
			`{"id":"where","text":"Where should the pens be delivered?"` + options + `},` +
			`{"id":"which","text":"Which pens?","options":[{"value":"cheapest","label":"The cheapest that fits"},{"value":"blue","label":"Blue ballpoints"}]}]}`
		r := call(t, in)
		if r.IsError || r.Component == nil {
			t.Fatalf("%s: Coach's card was refused: %s", name, r.Text)
		}
		var got struct {
			Questions []struct {
				Options json.RawMessage `json:"options"`
			} `json:"questions"`
		}
		if err := json.Unmarshal(r.Component, &got); err != nil || len(got.Questions) != 2 || string(got.Questions[0].Options) != `[]` {
			t.Fatalf("%s: shown %s (%v)", name, r.Component, err)
		}
		var c show.Component
		if err := json.Unmarshal(r.Component, &c); err != nil {
			t.Fatal(err)
		}
		a, err := show.Answer(c, json.RawMessage(`{"where":{"own":"1 Example Street, 10115 Berlin, Germany"},"which":{"value":"cheapest"}}`))
		if want := "In your words: “1 Example Street, 10115 Berlin, Germany” · The cheapest that fits"; err != nil || a.Words != want {
			t.Fatalf("%s: answered %q (%v), want %q", name, a.Words, err, want)
		}
		if _, err := show.Answer(c, json.RawMessage(`{"where":{"value":"typed"},"which":{"value":"cheapest"}}`)); err == nil {
			t.Fatalf("%s: a choice that the question never offered was taken", name)
		}
	}
}

// A change that names an hour hands it over as a value: said in its note alone,
// the taf went on at its old one (25 December).
func TestAnImprovementCarriesItsNewHour(t *testing.T) {
	for _, hour := range []string{`"cron":"0 18 * * 5"`, `"once":"2026-12-26T09:00"`} {
		c, err := show.Parse(json.RawMessage(`{"type":"result","id":"v4","taf":{"agent":"scout-k3f9","name":"Scout","improves":"taf-0123456789abcdef0123","note":"Every Friday at six.",` + hour + `},"text":"Version 4 is ready to try."}`))
		if err != nil {
			t.Fatalf("an improvement with %s: %v", hour, err)
		}
		if out, err := json.Marshal(c); err != nil || !strings.Contains(string(out), hour) {
			t.Errorf("the hour isn't passed on with the card: %s %v", out, err)
		}
	}
}

// An improvement of a taf with its own job may rewrite that job's own
// instructions in full (taf.how), which tafs keeps for the version: the card
// carries them as sent. A new taf's are taf.instructions. A starter job's are
// tafs's, and tafs cloud refuses how for one, by its own record.
func TestAnImprovementRewritesItsJobsOwnInstructionsAsHow(t *testing.T) {
	how := "You find things for the owner on public pages of these six sites only: amazon.fr, sncf-connect.com, thetrainline.com, ouigo.com, mediamarkt.de and otto.de. You may open a site's own search address."
	raw := `{"type":"result","id":"v4","taf":{"agent":"scout-k3f9","name":"Shopping scout","job":"custom","improves":"taf-0123456789abcdef0123","note":"Six sites, and search.","how":` + strconv.Quote(how) + `},"text":"Version 4 is ready to try."}`
	c, err := show.Parse(json.RawMessage(raw))
	if err != nil {
		t.Fatalf("an improvement with how: %v", err)
	}
	if c.Taf == nil || c.Taf.How != how {
		t.Fatalf("the card's how: %+v", c.Taf)
	}
	out, err := json.Marshal(c)
	if err != nil || !strings.Contains(string(out), `"how":`) {
		t.Fatalf("how isn't passed on with the card: %s %v", out, err)
	}
	for in, want := range map[string]string{
		// A new taf: its own instructions are taf.instructions.
		`{"type":"result","id":"n","taf":{"agent":"scout","name":"Scout","draft":"drf_01","unscheduled":true,"kickoff":"Find things.","how":"x"},"text":"Ready."}`: "taf.how are for an improvement",
		// An improvement still never sends taf.instructions; the words point to how.
		`{"type":"result","id":"i","taf":{"agent":"scout-k3f9","name":"Scout","job":"custom","improves":"taf-0123456789abcdef0123","note":"x","instructions":"x"},"text":"Ready."}`:                                   "as taf.how",
		`{"type":"result","id":"l","taf":{"agent":"scout-k3f9","name":"Scout","job":"custom","improves":"taf-0123456789abcdef0123","note":"x","how":"` + strings.Repeat("x", show.MaxNotes+1) + `"},"text":"Ready."}`: "at most",
	} {
		if _, err := show.Parse(json.RawMessage(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in[:min(len(in), 80)], err, want)
		}
	}
}

// What a first run works on is read as tafs cloud reads it at the yes, by one list of cases: what this tool lets through is never
// answered back there, and what no card can say is refused before anybody sees it. A card that waits is still answered as it was.
func TestAFirstRunIsSaidInWordsThatACardCanDraw(t *testing.T) {
	raw, err := os.ReadFile("testdata/first-run-words.json")
	if err != nil {
		t.Fatal(err)
	}
	var shared struct {
		Max   int
		Cases []struct {
			Name, On string
			Drawn    *string
		}
	}
	if err := json.Unmarshal(raw, &shared); err != nil {
		t.Fatal(err)
	}
	if shared.Max != show.MaxAtSetupOn || len(shared.Cases) == 0 {
		t.Fatalf("%d cases of at most %d characters, want some of at most %d", len(shared.Cases), shared.Max, show.MaxAtSetupOn)
	}
	for _, c := range shared.Cases {
		on, _ := json.Marshal(c.On)
		in := `{"type":"approval","id":"a","draft":"d1","cron":"0 9 * * 1","asked":"each Monday at 9","at_setup":{"runs":true,"on":` + string(on) + `,"asked":"this week"},"taf":{"name":"Orders","kickoff":"Sum the orders.","timed":true}}`
		r := call(t, in)
		if refused := r.IsError && strings.Contains(r.Text, "at_setup.on is"); refused != (c.Drawn == nil) || r.IsError != refused {
			t.Errorf("%s: %+v, want it refused: %v", c.Name, r, c.Drawn == nil)
		}
		if _, err := show.Parse(json.RawMessage(in)); err != nil {
			t.Errorf("%s: a card that waits is refused as it's answered: %v", c.Name, err)
		}
	}
}

// The contract with tafs cloud (testdata/tafs-result-fields.json): every taf
// field tafs reads from a result, for a new taf, an improvement and a
// re-point, passes show and reaches the card as sent. A field tafs reads that
// show refuses fails here, not in a run.
func TestEveryFieldTafsReadsPassesShow(t *testing.T) {
	raw, err := os.ReadFile("testdata/tafs-result-fields.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"new_taf", "improvement", "repoint"} {
		c, err := show.Parse(fixture[name])
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		// What show passes on holds every field as sent.
		var sent, out map[string]any
		_ = json.Unmarshal(fixture[name], &sent)
		b, _ := json.Marshal(c)
		_ = json.Unmarshal(b, &out)
		want, got := sent["taf"].(map[string]any), out["taf"].(map[string]any)
		for k, v := range want {
			if gv, ok := got[k]; !ok || fieldJSON(t, gv) != fieldJSON(t, v) {
				t.Errorf("%s: taf.%s reached the card as %v, sent %v", name, k, gv, v)
			}
		}
	}
}

// A job at set times on its own (a reminder, a summary of what it reads) has no
// work list to check: timed keeps its cron with no check, at most hourly, on a
// new taf only (customer zero B9: a 9:00 reminder came out "works from its chat").
func TestATimedTafKeepsItsCronWithNoCheck(t *testing.T) {
	timed := func(extra string) string {
		return `{"type":"result","id":"n","text":"t","taf":{"agent":"reminder","name":"Reminder","draft":"drf_01","kickoff":"Remind the owner.",` + extra + `}}`
	}
	for _, ok := range []string{
		timed(`"timed":true,"cron":"0 9 * * 1-5"`),
		timed(`"timed":true,"cron":"59 * * * *"`),
		timed(`"timed":true,"cron":"30 7,19 * * *"`),
	} {
		c, err := show.Parse(json.RawMessage(ok))
		if err != nil {
			t.Errorf("%s: %v", ok, err)
			continue
		}
		if c.Taf.Timed == nil || !*c.Taf.Timed || c.Taf.Check != nil {
			t.Errorf("%s: timed %v, check %v", ok, c.Taf.Timed, c.Taf.Check)
		}
	}
	for in, want := range map[string]string{
		// Untimed, a cron still names its check.
		timed(`"cron":"0 9 * * 1-5"`):                                                      "set taf.timed, whose runs read everything that's there and are told nothing of what's new",
		timed(`"timed":true`):                                                              "at most hourly",
		timed(`"timed":true,"cron":"*/15 * * * *"`):                                        "at most hourly",
		timed(`"timed":true,"cron":"* 9 * * *"`):                                           "at most hourly",
		timed(`"timed":true,"cron":"0,30 9 * * *"`):                                        "at most hourly",
		timed(`"timed":true,"cron":"0-5 9 * * *"`):                                         "at most hourly",
		timed(`"timed":true,"cron":"60 9 * * *"`):                                          "at most hourly",
		timed(`"timed":true,"unscheduled":true`):                                           "an unscheduled one works from its chat",
		timed(`"timed":true,"cron":"0 9 * * 1-5","check":{"tool":"t","cursor":"created"}`): "leave taf.check out",
		`{"type":"result","id":"v","text":"t","taf":{"agent":"r","name":"R","job":"refunds","improves":"taf-1","note":"n","timed":true}}`: "taf.timed is for a new taf",
	} {
		if _, err := show.Parse(json.RawMessage(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
}

// A job for one date is once, and no cron: every cron comes back, so "on 26
// December at 9" worked again each year.
func TestATafForOneDateIsOnceAndByItself(t *testing.T) {
	once := func(extra string) string {
		return `{"type":"result","id":"n","text":"t","taf":{"agent":"greeting","name":"Greeting","draft":"drf_01","kickoff":"Write the greeting.",` + extra + `}}`
	}
	c, err := show.Parse(json.RawMessage(once(`"once":"2026-12-26T09:00"`)))
	if err != nil {
		t.Fatal(err)
	}
	// tafs cloud reads it off the card as Coach wrote it: no place, and no cron beside it.
	if got := fieldJSON(t, c.Taf); !strings.Contains(got, `"once":"2026-12-26T09:00"`) || strings.Contains(got, `"cron"`) {
		t.Errorf("the card carries %s", got)
	}
	for in, want := range map[string]string{
		once(`"once":"2026-12-26T09:00","cron":"0 9 26 12 *"`):                    "one date by itself",
		once(`"once":"2026-12-26T09:00","unscheduled":true`):                      "one date by itself",
		once(`"once":"2026-12-26T09:00","timed":true`):                            "one date by itself",
		once(`"once":"2026-12-26T09:00","check":{"tool":"t","cursor":"created"}`): "one date by itself",
		once(`"once":"2026-12-26"`):                                               "the day and hour of a job for one date",
		once(`"once":"2026-12-26T9:00"`):                                          "the day and hour of a job for one date",
		once(`"once":"2026-12-26T09:00:00Z"`):                                     "the day and hour of a job for one date",
		once(`"once":"2027-02-30T09:00"`):                                         "the day and hour of a job for one date",
		once(`"once":"tomorrow at 9"`):                                            "the day and hour of a job for one date",
		once(`"summary":"s"`):                                                     "taf.once for a job on one date",
		`{"type":"result","id":"n","text":"t","tools":["c__list"],"taf":{"agent":"a","name":"A","draft":"drf_01","kickoff":"k","once":"2026-12-26T09:00"}}`:   "add taf.look",
		`{"type":"result","id":"v","text":"t","taf":{"agent":"r","name":"R","job":"refunds","improves":"taf-1","note":"n","once":"26 December"}}`:             "taf.once is the day and hour",
		`{"type":"result","id":"v","text":"t","taf":{"agent":"r","name":"R","improves":"taf-1","note":"n","cron":"Fridays at six"}}`:                          "taf.cron is when it runs",
		`{"type":"result","id":"v","text":"t","taf":{"agent":"r","name":"R","improves":"taf-1","note":"n","cron":"0 18 * * 5","once":"2026-12-26T09:00"}}`:    "send one of them",
		`{"type":"result","id":"v","text":"t","taf":{"agent":"r","name":"R","improves":"taf-1","note":"n","draft":"drf_1","repoints":2,"cron":"0 18 * * 5"}}`: "taf.repoints changes that version's connections alone",
	} {
		if _, err := show.Parse(json.RawMessage(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
	// The tool itself says it, where Coach writes a card.
	if s := string(show.New().Spec().InputSchema); !strings.Contains(s, `"once":{"type":"string"`) {
		t.Error("the schema doesn't name once")
	}
}

// A new taf looks once when it's set up. What it looks with is said, never guessed from a tool's name.
func TestANewTafNamesItsFirstLook(t *testing.T) {
	taf := func(extra, tools string) string {
		return `{"type":"result","id":"n","text":"t","tools":[` + tools + `],"taf":{"agent":"a","name":"A","draft":"drf_01","kickoff":"Do it.",` + extra + `}}`
	}
	timed, chat, list := `"timed":true,"cron":"0 9 * * *"`, `"unscheduled":true`, `"c__list","m__send"`
	check := `"cron":"0 9 * * *","check":{"tool":"c__list","cursor":"created"}`
	for _, ok := range []string{
		taf(timed+`,"look":{"tool":"c__list","arguments":{"max":1}}`, list),
		taf(chat+`,"look":{"tool":"c__list"}`, list),
		taf(chat+`,"look":{"none":true}`, `"m__send"`),
		taf(check, list), // its check is its first look
		taf(chat, ``),    // no app, nothing to look at
	} {
		if _, err := show.Parse(json.RawMessage(ok)); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for in, want := range map[string]string{
		taf(timed, list):                                             "add taf.look",
		taf(chat, list):                                              "add taf.look",
		taf(chat+`,"look":{}`, list):                                 "taf.look.tool is the read",
		taf(chat+`,"look":{"tool":"x__list"}`, list):                 "isn't among the result's tools",
		taf(chat+`,"look":{"tool":"c__list","none":true}`, list):     "not both",
		taf(chat+`,"look":{"tool":"c__list","arguments":[1]}`, list): "taf.look.arguments",
		taf(check+`,"look":{"tool":"c__list"}`, list):                "a taf's check is its first look",
		`{"type":"result","id":"v","text":"t","taf":{"agent":"r","name":"R","job":"refunds","improves":"taf-1","note":"n","look":{"none":true}}}`: "taf.look is for a new taf",
	} {
		if _, err := show.Parse(json.RawMessage(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
}

func fieldJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Each improvement field refuses a shape tafs would refuse, in words for
// Coach, and goes only on the side tafs reads it from.
func TestTheImprovementFieldsRefuseWhatTafsRefuses(t *testing.T) {
	imp := func(extra string) string {
		return `{"type":"result","id":"v","text":"t","taf":{"agent":"scout-aaa1","name":"Scout","job":"custom","improves":"taf-0123456789abcdef0123","note":"n",` + extra + `}}`
	}
	fresh := func(extra string) string {
		return `{"type":"result","id":"n","text":"t","taf":{"agent":"scout","name":"Scout","draft":"drf_01","unscheduled":true,"kickoff":"k",` + extra + `}}`
	}
	for in, want := range map[string]string{
		imp(`"try":"` + strings.Repeat("x", show.MaxTry+1) + `"`):                     "at most",
		imp(`"browse":{"way":"cloud","reason":"signed_in"}`):                          "goes with chrome",
		imp(`"browse":{"way":"car","reason":"door"}`):                                 `"cloud"`,
		imp(`"browse":{"way":"cloud","reason":"because"}`):                            "never your own words",
		imp(`"browse":{"way":"cloud","reason":"schedule"}`):                           "HH:MM",
		imp(`"draft":"drf_9","repoints":4,"withdraws":[5,6,7,8,9,10,11,12,13,14,15]`): "at most 10",
		imp(`"keep_both":["a","b","c","d","e","f","g","h","i","j","k"]`):              "at most 10",
		imp(`"keep_both":["` + strings.Repeat("x", show.MaxKeepBoth.Name+1) + `"]`):   "at most",
		imp(`"repoints":4`):                                 "taf.draft is required",
		imp(`"repoints":-1`):                                "number of the version",
		imp(`"draft":"drf_9","withdraws":[5]`):              "goes with taf.repoints",
		imp(`"draft":"drf_9","repoints":4,"withdraws":[3]`): "made after the one re-pointed",
		imp(`"recipe":"find-a-product"`):                    "for a new taf",
		fresh(`"try":"x"`):                                  "for an improvement",
		fresh(`"repoints":4`):                               "for an improvement",
		fresh(`"keep_both":["otto"]`):                       "for an improvement",
		fresh(`"recipe":"Not An Id"`):                       "taf.recipe is the id",
		fresh(`"browse":{"way":"chrome","reason":"schedule","time":"09:30"}`): "goes with cloud",
	} {
		if _, err := show.Parse(json.RawMessage(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in[strings.Index(in, `"note"`)+0:], err, want)
		}
	}
}

// browse.time is read as tafs reads it: trimmed, and dropped for any reason
// but schedule.
func TestBrowseTimeIsReadAsTafsReadsIt(t *testing.T) {
	c, err := show.Parse(json.RawMessage(`{"type":"result","id":"v","text":"t","taf":{"agent":"scout-aaa1","name":"Scout","job":"custom","improves":"taf-0123456789abcdef0123","note":"n","browse":{"way":"cloud","reason":"schedule","time":" 08:00 "}}}`))
	if err != nil || c.Taf.Browse.Time != "08:00" {
		t.Fatalf("a schedule's time, trimmed: %v %+v", err, c.Taf)
	}
	c, err = show.Parse(json.RawMessage(`{"type":"result","id":"v","text":"t","taf":{"agent":"scout-aaa1","name":"Scout","job":"custom","improves":"taf-0123456789abcdef0123","note":"n","browse":{"way":"cloud","reason":"door","time":"09:30"}}}`))
	if err != nil || c.Taf.Browse.Time != "" {
		t.Fatalf("a door's time, dropped: %v %+v", err, c.Taf)
	}
}

// The result card's description tells Coach what a new taf carries and that
// it leaves job out, as the check says: a description that named job for a
// new taf had Coach send it, and the card refused (customer zero, 2 Dec).
func TestResultDescriptionLeavesJobOutOfANewTaf(t *testing.T) {
	desc := show.New().Spec().Description
	if strings.Contains(desc, "one of tafs' jobs") || strings.Contains(desc, "{agent, name, job, draft") {
		t.Fatalf("the result card's description still asks a new taf for a job: %q", desc)
	}
	if !strings.Contains(desc, "a new taf leaves job out") {
		t.Fatal("the description doesn't say a new taf leaves job out")
	}
}

// A new taf's result comes only after the owner approved its draft in this
// session: a result shown before the approval was
// refused by tafs cloud, and the owner read a failed set-up before being
// asked. show refuses it itself, naming the step, so nothing is drawn. An
// improvement's draft is confirmed at the switch, so it waits for nothing.
func TestANewTafsResultWaitsForItsApproval(t *testing.T) {
	result := `{"type":"result","id":"done","taf":{"agent":"notes","name":"Meeting action items","draft":"drf_7","unscheduled":true,"kickoff":"List each action item with its owner and due date."},"text":"Meeting action items is ready."}`
	for name, approved := range map[string]show.Approved{
		"no approval":            nil,
		"another draft approved": func(d string) bool { return d == "drf_6" },
	} {
		ctx := context.Background()
		if approved != nil {
			ctx = show.WithApproved(ctx, approved)
		}
		r, err := show.New().Call(ctx, json.RawMessage(result))
		if err != nil || !r.IsError || r.Component != nil || r.Waits() ||
			!strings.Contains(r.Text, "hasn't approved draft drf_7") || !strings.Contains(r.Text, "show approval with this draft") {
			t.Errorf("%s: %+v, %v; want it refused, naming the approval", name, r, err)
		}
	}
	ctx := show.WithApproved(context.Background(), func(d string) bool { return d == "drf_7" })
	if r, err := show.New().Call(ctx, json.RawMessage(result)); err != nil || r.IsError || !r.Waits() {
		t.Fatalf("after its approval: %+v, %v; want it shown, waiting for the hand-over", r, err)
	}
	improves := `{"type":"result","id":"v2","taf":{"agent":"notes-k3f9","name":"Meeting action items","job":"notes","improves":"taf-0123456789abcdef0123","note":"Asks who owns each item.","draft":"drf_8"},"text":"Ready as version 2."}`
	if r, err := show.New().Call(context.Background(), json.RawMessage(improves)); err != nil || r.IsError {
		t.Fatalf("an improvement: %+v, %v; its draft is confirmed at the switch", r, err)
	}
}

// ApprovedIn reads the conversation: a draft is approved by its approval
// card's answer, "approved" or "already approved: …", and by nothing else.
func TestADraftIsApprovedOnlyByItsCardsAnswer(t *testing.T) {
	approval := func(id, draft string) model.Block {
		return model.Block{Kind: model.ToolUse, CallID: id, Tool: show.Name, Input: json.RawMessage(`{"type":"approval","id":"a-` + id + `","draft":"` + draft + `"}`)}
	}
	answer := func(id, said string) model.Block {
		return model.Block{Kind: model.ToolResult, CallID: id, Result: `{"answer":` + strconv.Quote(said) + `,"words":"x"}`}
	}
	msgs := []model.Message{
		{Role: model.Assistant, Blocks: []model.Block{approval("c1", "drf_1"), approval("c2", "drf_2"), approval("c3", "drf_3"), approval("c4", "drf_4"),
			approval("c5", "drf_5"), approval("c6", "drf_6"), approval("c7", "drf_7"),
			{Kind: model.ToolUse, CallID: "c8", Tool: "other", Input: json.RawMessage(`{"type":"approval","id":"x","draft":"drf_8"}`)}}},
		{Role: model.User, Blocks: []model.Block{
			answer("c1", "approved"),
			answer("c2", "already approved: the connection and its Card were approved before"),
			answer("c3", "declined"),
			answer("c4", "failed: the phone's approval didn't go through"),
			{Kind: model.ToolResult, CallID: "c5", Result: "shown: approval a-c5, waiting for the owner's answer", State: "awaiting"},
			{Kind: model.ToolResult, CallID: "c6", Result: `{"answer":"approved"}`, IsError: true},
			{Kind: model.ToolResult, CallID: "c7", Result: `{"answer":null,"words":"","wrote":"wait"}`},
			answer("c8", "approved"),
		}},
	}
	got := show.ApprovedIn(msgs)
	if len(got) != 2 || !got["drf_1"] || !got["drf_2"] {
		t.Fatalf("approved %v; want drf_1 and drf_2 alone", got)
	}
}

// A grant that isn't planque's grant id is how the agent asked: its refusal
// carries the code that says so, and any other refusal of a card carries none.
func TestAGrantRefusalCarriesTheCoachRequestCode(t *testing.T) {
	for _, in := range []string{
		`{"type":"approval","id":"a","grant":"grt 1"}`,
		`{"type":"approval","id":"a"}`,
		`{"type":"sign_in","id":"a","grant":"grt 1","service":"x.test"}`,
	} {
		if r := call(t, in); !r.IsError || r.Code != tool.CodeCoachRequest || !strings.Contains(r.Text, "planque's grant id") {
			t.Errorf("%s: %+v", in, r)
		}
	}
	for _, in := range []string{
		`{"type":"approval","id":"a","draft":"drf 1"}`,
		`{"type":"sign_in","id":"a","grant":"grt_1"}`,
		`{"type":"banner","id":"a"}`,
	} {
		if r := call(t, in); !r.IsError || r.Code != "" {
			t.Errorf("%s: %+v", in, r)
		}
	}
}

// A taf with ask_owner shows its question to the person, which waits for
// their answer: text, and up to MaxOptions choices or none. Only a taf whose
// definition names it has it, and its spec says so; one with ask_coach alone
// is told nothing of it, and Coach never shows it.
func TestATafsQuestionWaitsAndIsShownOnlyWhereNamed(t *testing.T) {
	taf := show.New(show.AskOwner)
	spec := taf.Spec()
	if !strings.Contains(string(spec.InputSchema), `"enum":["ask_owner"]`) || !strings.Contains(spec.Description, "ask_owner") || strings.Contains(spec.Description, "ask_coach") {
		t.Fatalf("a taf's spec with ask_owner: %s %s", spec.InputSchema, spec.Description)
	}
	for _, in := range []string{
		`{"type":"ask_owner","id":"size","text":"Which size did you mean?","options":[{"value":"m","label":"Medium"},{"value":"l","label":"Large"}]}`,
		`{"type":"ask_owner","id":"note","text":"What should the note say?"}`,
	} {
		r, err := taf.Call(context.Background(), json.RawMessage(in))
		if err != nil || r.IsError || r.State != tool.StateAwaiting || !strings.Contains(string(r.Component), `"waits":"owner"`) {
			t.Errorf("%s: %+v %v; want shown, waiting for the person", in, r, err)
		}
	}
	five := `[{"value":"a","label":"A"},{"value":"b","label":"B"},{"value":"c","label":"C"},{"value":"d","label":"D"},{"value":"e","label":"E"}]`
	for _, in := range []string{
		`{"type":"ask_owner","id":"q","text":""}`,
		`{"type":"ask_owner","id":"q","text":"Which?","options":` + five + `}`,
		`{"type":"ask_owner","id":"q","text":"Which?","options":[{"value":"A B","label":"A"}]}`,
		`{"type":"ask_coach","id":"k","text":"Reconnect"}`,
	} {
		if r, _ := taf.Call(context.Background(), json.RawMessage(in)); !r.IsError {
			t.Errorf("a taf with ask_owner showed %s", in)
		}
	}
	if d := show.New(show.AskCoach).Spec().Description; strings.Contains(d, "ask_owner") {
		t.Errorf("a taf with ask_coach alone is told of ask_owner: %s", d)
	}
	if r, _ := show.New().Call(context.Background(), json.RawMessage(`{"type":"ask_owner","id":"q","text":"Which?"}`)); !r.IsError {
		t.Error("Coach showed ask_owner")
	}
}

// Invariant: a change is handed over in whatever chat it was said in
// Category: correctness
// Attack: somebody asks for another figure in a new chat, or in the one that made their taf; nothing there told the agent tafs's
// word for its job, nor its tafs id, and it has the name KIFF gave it
// Refused: the word isn't asked for, on the tool or by a refusal, whatever stands in its place, and either name of the taf goes
func TestAChangeIsHandedOverInAnyChat(t *testing.T) {
	for name, said := range map[string]string{"no job, KIFF's name": `"improves":"job-deposits-k3f9"`, "its name for its job": `"job":"Job deposits","improves":"job-deposits-k3f9"`,
		"from Improve": `"job":"custom","improves":"taf-0123456789abcdef0123"`} {
		r := call(t, `{"type":"result","id":"deposits-v2","taf":{"agent":"job-deposits-k3f9","name":"Job deposits",`+said+`,"draft":"drf_02","note":"Asks past 100 in a day."},"text":"Ready to switch to."}`)
		if r.IsError {
			t.Errorf("%s: %s", name, r.Text)
		}
	}
	if spec := string(show.Tool{}.Spec().InputSchema); strings.Contains(spec, "as tafs has it") || strings.Contains(spec, `"job":{`) {
		t.Error("the tool still asks for the taf's job")
	}
}

// An improvement's card carries the job in hand once, as soon as its version is live, and whose idea that was: tafs cloud keeps
// it where it serves the card and runs it on its person's yes to the change, and it isn't signed: every call it makes is bounded
// by the Card its person signed. A new taf's result never carries it, and it's held to the same words and checks as an approval's.
func TestAnImprovementCarriesTheJobInHandOnce(t *testing.T) {
	improves := `{"type":"result","id":"v2","taf":{"agent":"r","name":"Where's my order","job":"orders","improves":"taf-1","note":"Opens the carrier's page."},"text":"Ready as version 2.","at_setup":%s}`
	r := call(t, fmt.Sprintf(improves, `{"runs":true,"on":"the latest order mail","asked":"tell me where it is"}`))
	if r.IsError || !strings.Contains(string(r.Component), `"at_setup":{"runs":true,"on":"the latest order mail","asked":"tell me where it is"}`) {
		t.Fatalf("an improvement with the job in hand: %+v %s", r, r.Component)
	}
	for _, c := range []struct{ in, want string }{
		{fmt.Sprintf(improves, `{"runs":true,"on":"the latest order mail"}`), "whose idea"},
		{fmt.Sprintf(improves, `{"runs":true,"on":"`+strings.Repeat("o", show.MaxAtSetupOn+1)+`","suggested":true}`), "at_setup.on"},
		{fmt.Sprintf(improves, `{"runs":false,"on":"x"}`), "{runs: false} alone"},
		{`{"type":"result","id":"a","taf":{"agent":"r","name":"R","draft":"drf_1","kickoff":"k","unscheduled":true},"text":"done","at_setup":{"runs":true,"on":"x","suggested":true}}`, "a new taf's first run is its approval's"},
	} {
		if r := call(t, c.in); !r.IsError || !strings.Contains(r.Text, c.want) {
			t.Errorf("%s: %+v, want an error with %q", c.in, r, c.want)
		}
	}
}
