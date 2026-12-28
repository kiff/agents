package show_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

// kiffKeeps is KIFF as a change meets it: it answers with says, or refuses with no, and keeps what it was asked.
type kiffKeeps struct {
	says     drafts.Preview
	no       error
	asked    []show.Change
	delivers bool
}

func (k *kiffKeeps) Preview(_ context.Context, change json.RawMessage, delivers bool) (drafts.Preview, error) {
	var c show.Change
	if err := json.Unmarshal(change, &c); err != nil {
		return drafts.Preview{}, err
	}
	k.asked, k.delivers = append(k.asked, c), delivers
	return k.says, k.no
}

// The plumber's rules once his day's figure that asks is 100 and not 135: the ceiling and the look stay as he signed them.
func plumber() *kiffKeeps {
	return &kiffKeeps{says: drafts.Preview{From: "before", Rules: []json.RawMessage{
		json.RawMessage(`{"tool":"charge_card","each_call":"runs","limits":[
			{"of":"sum(amount)","most":10000,"currency":"EUR","window":"calendar_day","past":"asks"},
			{"of":"sum(amount)","most":41000,"currency":"EUR","window":"calendar_day","past":"refused"}]}`),
		json.RawMessage(`{"tool":"find_charge","each_call":"runs"}`),
	}, Stays: []drafts.Stays{{EachCall: true, Limits: []int{1}}, {EachCall: true}}}}
}

const askPast100 = `{"type":"notice","id":"rules-1","tone":"info","text":"Asks you past 100 euros a day.","change":{"agent":"agt_plumber",
	"put":[{"tool":"charge_card","limits":[{"asked":"ask me past 100 euros","of":"sum(amount)","amount":"100","currency":"EUR","window":"calendar_day","past":"asks"}]}]}}`

type drawn struct {
	Rules []struct {
		Tool      string `json:"tool"`
		Asked     string `json:"asked"`
		Suggested bool   `json:"suggested"`
		Stays     bool   `json:"stays"`
		Limits    []struct {
			Most      int64  `json:"most"`
			Asked     string `json:"asked"`
			Suggested bool   `json:"suggested"`
			Stays     bool   `json:"stays"`
		} `json:"limits"`
	} `json:"rules"`
	Change show.Change `json:"change"`
}

func change(t *testing.T, ctx context.Context, k show.Previewer, input string) (tool.Result, drawn) {
	t.Helper()
	r, err := show.New().Asking(k).Call(ctx, json.RawMessage(input))
	if err != nil {
		t.Fatal(err)
	}
	var d drawn
	if len(r.Component) > 0 {
		if err := json.Unmarshal(r.Component, &d); err != nil {
			t.Fatal(err)
		}
	}
	return r, d
}

func TestAChangeIsShownAsKIFFSaysTheRulesWouldStand(t *testing.T) {
	k := plumber()
	r, d := change(t, tool.WithGave(t.Context(), func() string { return "ask me past 100 euros, not 135" }), k, askPast100)
	if r.IsError || len(d.Rules) != 2 {
		t.Fatalf("the change wasn't shown whole: %+v", r)
	}
	if got := k.asked[0]; len(got.Put) != 1 || len(got.Put[0].Limits) != 1 || *got.Put[0].Limits[0].Most != 10000 || got.Put[0].EachCall != "" || got.From != "" || k.delivers {
		t.Errorf("KIFF was asked for more than what was said: %+v", got)
	}
	charge, look := d.Rules[0], d.Rules[1]
	if !charge.Stays || !look.Stays || charge.Limits[0].Stays || !charge.Limits[1].Stays {
		t.Errorf("the notice doesn't say what stays as KIFF does: %+v", d.Rules)
	}
	if charge.Limits[0].Asked != "ask me past 100 euros" || charge.Limits[1].Asked != "" || charge.Limits[1].Most != 41000 {
		t.Errorf("the words stand beside another limit than the one they changed: %+v", charge.Limits)
	}
	if d.Change.From != "before" || d.Change.Agent != "agt_plumber" || len(d.Change.Put) != 1 {
		t.Errorf("the notice doesn't keep the change for its draft: %+v", d.Change)
	}
}

// Whose idea a rule was is said of what the change put alone, and that a rule stays is KIFF's word and never the agent's.
func TestWhatStaysIsNeverCalledTheAgentsIdea(t *testing.T) {
	put := func(limit string) string {
		return strings.Replace(askPast100, `{"asked":"ask me past 100 euros",`, `{`+limit, 1)
	}
	k := plumber()
	r, d := change(t, t.Context(), k, put(`"suggested":true,"stays":true,`))
	if r.IsError || !d.Rules[0].Limits[0].Suggested || d.Rules[0].Limits[0].Stays || d.Rules[0].Suggested || d.Rules[1].Suggested || d.Rules[0].Limits[1].Suggested {
		t.Errorf("a figure of the agent's own isn't told from what stays: %+v %+v", r, d.Rules)
	}
	k.says.Stays[0].Limits = []int{0, 1} // the figure was that one already
	if _, d := change(t, t.Context(), k, put(`"suggested":true,`)); d.Rules[0].Limits[0].Suggested || !d.Rules[0].Limits[0].Stays {
		t.Errorf("a limit that its owner signed reads as the agent's idea: %+v", d.Rules[0].Limits)
	}
}

func TestAWholeToolAndOneThatGoes(t *testing.T) {
	k := plumber()
	k.says.Rules = append(k.says.Rules[:1], json.RawMessage(`{"tool":"add_row","each_call":"runs"}`))
	k.says.Stays[1] = drafts.Stays{}
	r, d := change(t, t.Context(), k, `{"type":"notice","id":"rules-1","tone":"info","text":"Writes to your sheet.","change":{"agent":"agt_plumber",
		"put":[{"tool":"add_row","asked":"write to the sheet too","each_call":"runs"}],
		"away":[{"tool":"find_charge"},{"tool":"charge_card","limit":{"of":"count","window":"calendar_day","past":"refused"}}]}}`)
	if r.IsError || d.Rules[1].Asked != "write to the sheet too" || d.Rules[1].Stays {
		t.Errorf("a new tool isn't its person's: %+v %+v", r, d.Rules)
	}
	if a := k.asked[0].Away; len(a) != 2 || a[0].Limit != nil || a[1].Limit == nil || a[1].Limit.Of != "count" {
		t.Errorf("what goes isn't what was said: %+v", a)
	}
}

// Each of these is refused with nothing drawn, and KIFF isn't asked where the fault is in how the change is written.
func TestAChangeThatCantBeShown(t *testing.T) {
	refused := func(name, input, want string, k *kiffKeeps, asked int) {
		t.Run(name, func(t *testing.T) {
			r, _ := change(t, tool.WithGave(t.Context(), func() string { return "ask me past 100 euros" }), k, input)
			if !r.IsError || len(r.Component) > 0 || !strings.Contains(r.Text, want) {
				t.Errorf("not refused for %q: %+v", want, r)
			}
			if len(k.asked) != asked {
				t.Errorf("KIFF was asked %d times", len(k.asked))
			}
		})
	}
	refused("KIFF's own refusal", askPast100, "two limits fit", &kiffKeeps{no: drafts.Refused("two limits fit")}, 1)
	refused("a figure nobody gave", strings.Replace(askPast100, `"amount":"100"`, `"amount":"1000"`, 1), "neither in what the owner typed", plumber(), 0)
	refused("rules beside a change", strings.Replace(askPast100, `"change"`, `"rules":[],"change"`, 1), "never both", plumber(), 0)
	refused("no taf", strings.Replace(askPast100, "agt_plumber", "", 1), "names the taf by its agent", plumber(), 0)
	refused("a limit half named", `{"type":"notice","id":"rules-1","tone":"info","text":"x","change":{"agent":"agt_plumber","away":[{"tool":"charge_card","limit":{"of":"count","window":"","past":""}}]}}`, "a limit is named by", plumber(), 0)
	refused("an address where nothing buys", strings.Replace(askPast100, `"change"`, `"deliver_to":{"line1":"1 Rue de Test","postal_code":"75001","city":"Paris","country":"FR"},"change"`, 1), "no rule here buys", plumber(), 1)
}

// What of KIFF's answer can't be read is nobody's notice: the owner would read rules that lack a part.
func TestAnAnswerThatCantBeReadIsNoNotice(t *testing.T) {
	for name, spoil := range map[string]func(*drafts.Preview){
		"a field it doesn't know": func(s *drafts.Preview) {
			s.Rules[1] = json.RawMessage(`{"tool":"find_charge","each_call":"runs","until":"May"}`)
		},
		"no word of what stays":      func(s *drafts.Preview) { s.Stays = nil },
		"a limit that isn't there":   func(s *drafts.Preview) { s.Stays[1].Limits = []int{0} },
		"no digest of what was read": func(s *drafts.Preview) { s.From = "" },
	} {
		t.Run(name, func(t *testing.T) {
			k := plumber()
			spoil(&k.says)
			if r, err := show.New().Asking(k).Call(t.Context(), json.RawMessage(askPast100)); err == nil || len(r.Component) > 0 {
				t.Errorf("shown all the same: %+v", r)
			}
		})
	}
	if r, _ := change(t, t.Context(), nil, askPast100); !r.IsError {
		t.Error("a change was shown with nobody to ask how the rules would stand")
	}
}

// Invariant: that a rule stays as its owner signed it is KIFF's word alone
// Category: security
// Attack: the agent marks a rule or a limit of its own as one that stays, or says which rules the change was read over
// Refused: neither stands on the notice nor reaches KIFF, for a new taf's rules and for a change
func TestThatARuleStaysIsNeverTheAgentsToSay(t *testing.T) {
	const marked = `{"tool":"charge_card","stays":true,"suggested":true,"each_call":"runs","limits":[{"stays":true,"suggested":true,"of":"count","most":3,"window":"calendar_day","past":"refused"}]}`
	r := call(t, `{"type":"notice","id":"rules-1","tone":"info","text":"x","rules":[`+marked+`]}`)
	if r.IsError || strings.Contains(string(r.Component), "stays") {
		t.Errorf("a new taf's rule stays by the agent's word: %+v %s", r, r.Component)
	}
	k := plumber()
	r, d := change(t, t.Context(), k, `{"type":"notice","id":"rules-1","tone":"info","text":"x","change":{"agent":"agt_plumber","from":"another","put":[`+marked+`]}}`)
	if r.IsError {
		t.Fatalf("%+v", r)
	}
	if put := k.asked[0].Put[0]; k.asked[0].From != "" || put.Stays || put.Limits[0].Stays || d.Change.Put[0].Stays {
		t.Errorf("the agent's marks reached KIFF: %+v", k.asked[0])
	}
	if d.Rules[0].Suggested {
		t.Error("a rule that its owner signed reads as the agent's idea")
	}
}

// What a look is needed for may be a rule that stays, and never one that isn't among them.
func TestALookIsNeededForWhatStands(t *testing.T) {
	for tool, fits := range map[string]bool{"charge_card": true, "send_mail": false} {
		k := plumber()
		k.says.Stays[1] = drafts.Stays{}
		r, _ := change(t, t.Context(), k, `{"type":"notice","id":"rules-1","tone":"info","text":"x","change":{"agent":"agt_plumber","put":[{"tool":"find_charge","each_call":"runs","for":{"tool":"`+tool+`"}}]}}`)
		if r.IsError == fits {
			t.Errorf("needed for %s: %+v", tool, r)
		}
	}
}

// A total that counted several tools is to count its own alone: that's said by an empty list, and one left out says nothing of it.
func TestATotalIsToCountItsOwnToolAlone(t *testing.T) {
	for said, want := range map[string]string{`"with":[],`: `"with":[]`, ``: ``} {
		k := plumber()
		r, _ := change(t, tool.WithGave(t.Context(), func() string { return "ask me past 100 euros" }), k, strings.Replace(askPast100, `{"asked":"ask me past 100 euros",`, `{`+said+`"asked":"ask me past 100 euros",`, 1))
		if r.IsError {
			t.Fatalf("%q: %+v", said, r)
		}
		var kept struct {
			Change json.RawMessage `json:"change"`
		}
		if err := json.Unmarshal(r.Component, &kept); err != nil || len(k.asked) != 1 {
			t.Fatal(err)
		}
		if got := k.asked[0].Put[0].Limits[0].With; (got != nil) != (want != "") || strings.Contains(string(kept.Change), `"with"`) != (want != "") {
			t.Errorf("%q: KIFF was asked with %v, and the notice keeps %s", said, got, kept.Change)
		}
	}
}

// inForce is a taf's one rule as KIFF answers a change to it: the sum counted in the currency of the limit in force, whatever the change said.
func inForce(name, of, window, past string, most string, more string) *kiffKeeps {
	return &kiffKeeps{says: drafts.Preview{From: "before", Rules: []json.RawMessage{json.RawMessage(
		`{"tool":"` + name + `","each_call":"runs","limits":[{"of":"` + of + `","most":` + most + `,"currency":"EUR","window":"` + window + `","past":"` + past + `"}]` + more + `}`)},
		Stays: []drafts.Stays{{EachCall: true}}}}
}

// "up to 3 euros", sent as a sum that's no money, skipped both the units and the owner's own figures, and KIFF made it euros: 300 for
// 30000, and three hundredths for 3. It's refused for any tool, whosever idea it's said to be, and in letters as in digits.
func TestASumSentAsNoMoneyThatKIFFCountsInACurrency(t *testing.T) {
	buys := `,"purchase":{"currency":"EUR","ways":["card_on_page"],"categories":["stationery_stores"]}`
	for name, c := range map[string]struct{ tool, of, window, more, gave, marks string }{
		"a purchase":                 {"browse_pay", "sum(total)", "each", buys, "make it up to 3 euros by yourself", `"asked":"up to 3 euros",`},
		"a deposit":                  {"charge_card", "sum(amount)", "calendar_day", "", "ask me past 3 euros a day", `"asked":"past 3 euros",`},
		"a figure in letters":        {"charge_card", "sum(amount)", "calendar_day", "", "ask me past three euros a day", `"asked":"past three euros",`},
		"said to be the agent's own": {"charge_card", "sum(amount)", "calendar_day", "", "ask me at some point", `"suggested":true,`},
	} {
		for most, wrong := range map[string]string{"30000": "a hundredfold", "3": "a hundredth", "300": "the right one, by luck"} {
			t.Run(name+", "+wrong, func(t *testing.T) {
				k := inForce(c.tool, c.of, c.window, "asks", most, c.more)
				ctx := tool.WithGave(t.Context(), func() string { return c.gave })
				put := func(figure string) string {
					return `{"type":"notice","id":"rules-1","tone":"info","text":"x","change":{"agent":"agt_plumber","put":[{"tool":"` + c.tool + `","limits":[{` + c.marks + `"of":"` + c.of + `",` + figure + `,"window":"` + c.window + `","past":"asks"}]}]}}`
				}
				r, _ := change(t, ctx, k, put(`"most":`+most+`,"currency":"none"`))
				if !r.IsError || len(r.Component) > 0 || !strings.Contains(r.Text, "in EUR") || !strings.Contains(r.Text, "write it in amount") || strings.Count(r.Text, "limit 1 of rule 1") != 1 {
					t.Errorf("not refused with how to write it: %+v", r)
				}
				if r, _ := change(t, ctx, inForce(c.tool, c.of, c.window, "asks", "300", c.more), put(`"amount":"3","currency":"EUR"`)); r.IsError {
					t.Errorf("the same sum, written as money, is refused: %s", r.Text)
				}
			})
		}
	}
}

// What the owner reads is KIFF's answer, so it's that figure that's held against theirs, and not the one KIFF was asked for.
func TestAFigureIsHeldAsKIFFAnswersIt(t *testing.T) {
	ctx := tool.WithGave(t.Context(), func() string { return "ask me past 100 euros" })
	answered := func(old, now string) *kiffKeeps {
		k := plumber()
		k.says.Rules[0] = json.RawMessage(strings.Replace(string(k.says.Rules[0]), old, now, 1))
		return k
	}
	for name, k := range map[string]*kiffKeeps{
		"a hundredfold":    answered(`"most":10000`, `"most":1000000`),
		"a hundredth":      answered(`"most":10000`, `"most":100`),
		"another currency": answered(`"most":10000,"currency":"EUR"`, `"most":10000,"currency":"JPY"`),
	} {
		if r, _ := change(t, ctx, k, askPast100); !r.IsError || !strings.Contains(r.Text, "neither in what the owner typed") {
			t.Errorf("%s is shown: %+v", name, r)
		}
	}
	// Said to be the agent's own, or in letters, a figure is let through as it was put, and not as another.
	for _, marks := range []string{`{"suggested":true,`, `{"asked":"ask me past",`} {
		put := strings.Replace(askPast100, `{"asked":"ask me past 100 euros",`, marks, 1)
		if r, _ := change(t, ctx, answered(`"most":10000`, `"most":1000000`), put); !r.IsError {
			t.Errorf("%s vouches for a figure that it wasn't said of", marks)
		}
	}
	// One limit of two with one name stays, and it's the other that's held.
	k := plumber()
	k.says.Rules[0] = json.RawMessage(`{"tool":"charge_card","each_call":"runs","limits":[
		{"of":"sum(amount)","most":90000,"currency":"EUR","window":"calendar_day","past":"asks","with":[{"tool":"find_charge"}]},
		{"of":"sum(amount)","most":1000000,"currency":"EUR","window":"calendar_day","past":"asks"}]}`)
	k.says.Stays[0].Limits = []int{0}
	if r, _ := change(t, ctx, k, askPast100); !r.IsError || !strings.Contains(r.Text, "10000.00") && !strings.Contains(r.Text, "10,000") || strings.Contains(r.Text, "900") {
		t.Errorf("the limit that stays is held in place of the one that changes: %+v", r)
	}
	// 410 is nobody's words here: the owner signed it, and the change didn't put it.
	if r, _ := change(t, ctx, plumber(), askPast100); r.IsError {
		t.Errorf("a figure that stays is held against today's words: %s", r.Text)
	}
}

// KIFF names a rule's connection only where two have the tool. The agent may name it all the same, and is held to it no less.
func TestAChangeThatNamesTheConnection(t *testing.T) {
	ctx := tool.WithGave(t.Context(), func() string { return "ask me past 100 euros" })
	on := strings.Replace(askPast100, `"tool":"charge_card",`, `"tool":"charge_card","on":"Stripe",`, 1)
	if r, d := change(t, ctx, plumber(), on); r.IsError || d.Rules[0].Limits[0].Asked != "ask me past 100 euros" {
		t.Errorf("the owner's words don't stand beside what they changed: %+v", r)
	}
	if r, _ := change(t, ctx, plumber(), strings.Replace(on, `"amount":"100","currency":"EUR"`, `"most":100,"currency":"none"`, 1)); !r.IsError || !strings.Contains(r.Text, "in EUR") {
		t.Errorf("a sum sent as no money is shown: %+v", r)
	}
}

// Hours and pieces are sums that are no money, and KIFF says so of them too.
func TestASumThatIsNoMoneyIsShown(t *testing.T) {
	k := inForce("book_time", "sum(hours)", "calendar_day", "asks", "8", "")
	k.says.Rules[0] = json.RawMessage(strings.Replace(string(k.says.Rules[0]), `"currency":"EUR",`, "", 1))
	ctx := tool.WithGave(t.Context(), func() string { return "ask me past eight hours a day" })
	if r, _ := change(t, ctx, k, `{"type":"notice","id":"rules-1","tone":"info","text":"x","change":{"agent":"agt_plumber","put":[{"tool":"book_time","limits":[{"asked":"past eight hours","of":"sum(hours)","most":8,"currency":"none","window":"calendar_day","past":"asks"}]}]}}`); r.IsError {
		t.Errorf("a sum of hours is refused: %s", r.Text)
	}
}
