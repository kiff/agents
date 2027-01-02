package drafts_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

// A change of the refunds taf: one figure of its owner's moves, its look goes. KIFF's answer to it says what stays.
const (
	moved = `{"agent":"refunds","put":[{"tool":"refund_charge","limits":[{"of":"sum(amount)","most":10000,"currency":"EUR","window":"calendar_day","past":"refused","asked":"never over a hundred a day"}]}],
		"away":[{"tool":"read_charge"},{"tool":"refund_charge","limit":{"of":"count","window":"calendar_day","past":"asks"}}]}`
	stands  = `[{"tool":"refund_charge","each_call":"runs","limits":[{"of":"sum(amount)","most":10000,"currency":"EUR","window":"calendar_day","past":"refused"}]}]`
	revised = `{"id":"drf_2","agent_id":"refunds","status":"draft","revision":true,"holds":[{"action":"refund_charge_k3f9","each_call":"runs","limits":[]}]}`
)

func changed(change, rules string) context.Context {
	return tool.WithNotice(context.Background(), func(context.Context) (tool.Notice, error) {
		n := tool.Notice{ID: "rules-1", Change: json.RawMessage(change)}
		_ = json.Unmarshal([]byte(rules), &n.Rules)
		return n, nil
	})
}

// KIFF is asked for what was said and nothing more, with each of the taf's tools by both names: before the notice, and for its draft
// with the rules it was read over.
func TestKIFFIsAskedForTheChangeAlone(t *testing.T) {
	const put = `[{"limits":[{"currency":"EUR","most":10000,"of":"sum(amount)","past":"refused","window":"calendar_day"}],"tool":"refund_charge"}]`
	const actions = `[{"tool":"refund_charge","on":"Stripe · Demo Shop","action":"refund_charge_k3f9"},{"tool":"read_charge","on":"Stripe · Demo Shop","action":"read_charge_k3f9"}]`
	held := func(t *testing.T, sent map[string]json.RawMessage, from string) {
		t.Helper()
		var c struct {
			From string          `json:"from"`
			Put  json.RawMessage `json:"put"`
			Away json.RawMessage `json:"away"`
		}
		if err := json.Unmarshal(sent["change"], &c); err != nil {
			t.Fatal(err)
		}
		if string(c.Put) != put || !strings.Contains(string(c.Away), `{"tool":"read_charge"}`) || !strings.Contains(string(c.Away), `"of":"count"`) || c.From != from {
			t.Errorf("KIFF was asked for %s", sent["change"])
		}
		if string(sent["actions"]) != actions || string(sent["agent_id"]) != `"refunds"` || sent["rules"] != nil || sent["connections"] != nil {
			t.Errorf("beside it stand %v", sent)
		}
	}
	tl, sent := kiffSays(t, stripe, 200, `{"rules":`+stands+`,"from":"before","stays":[{"each_call":true,"limits":[]}],"lines":[]}`)
	p, err := tl.Preview(context.Background(), json.RawMessage(moved), true)
	if err != nil || p.From != "before" || len(p.Rules) != 1 || !p.Stays[0].EachCall {
		t.Fatalf("%+v %v", p, err)
	}
	held(t, (*sent)[0], "")
	if string((*sent)[0]["delivers"]) != "true" {
		t.Error("KIFF isn't told that an address was given")
	}

	tl, sent = kiffSays(t, stripe, 201, revised)
	r, err := tl.Call(changed(strings.Replace(moved, `"agent":"refunds"`, `"agent":"refunds","from":"before"`, 1), stands), json.RawMessage(submitNotice))
	if err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	held(t, (*sent)[0], "before")
}

// Whole rules for a taf that has some in force would put back what nobody mentioned, so they're never a change. KIFF is asked first,
// since a draft that's refused after it was made still stands among what waits for the owner.
func TestWholeRulesAreNoChange(t *testing.T) {
	for name, c := range map[string]struct {
		status     int
		says, want string
		stands     bool // the rules are in force as they are: the owner's yes stands, which is no refusal
	}{
		"it has rules in force":    {200, `{"rules":` + stands + `,"stays":[{"each_call":false,"limits":[]}]}`, "change {agent, put, away} in place of rules", false},
		"they're in force as is":   {409, `{"error":"nothing_to_sign","message":"these rules are the ones already in force"}`, "For another taf beside it", true},
		"one that KIFF can't hold": {422, `{"error":"rules_not_held","message":"KIFF can't hold every rule","problems":[{"code":"window_unknown","tool":"refund_charge"}]}`, "window_unknown", false},
	} {
		tl := kiffAnswers(t, stripe, func(path string, _ map[string]json.RawMessage) (int, string) {
			if !strings.HasSuffix(path, "/preview") {
				t.Errorf("%s: a draft was made at %s", name, path)
			}
			return c.status, c.says
		})
		if r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice)); err != nil || r.IsError == c.stands || !strings.Contains(r.Text, c.want) {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
	for status, says := range map[int]string{200: `cut off`, 503: `{"error":"busy"}`} {
		tl := kiffAnswers(t, stripe, func(path string, _ map[string]json.RawMessage) (int, string) {
			if strings.HasSuffix(path, "/preview") {
				return status, says
			}
			return 201, taken
		})
		if r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice)); err == nil && !r.IsError {
			t.Errorf("%d: drafted with no word on what's in force: %+v", status, r)
		}
	}
}

// A taf whose Cards have all ended, by their day or by its owner, has nothing left to change: it's given whole rules, and a new app of
// its has an approval of its own.
func TestATafWhoseCardsHaveEndedIsGivenRulesAgain(t *testing.T) {
	for name, grants := range map[string]lists{"its app is connected": stripe, "its app is new": coming()} {
		var drafted []map[string]json.RawMessage
		tl := kiffAnswers(t, grants, func(path string, in map[string]json.RawMessage) (int, string) {
			if strings.HasSuffix(path, "/preview") {
				return 200, `{"rules":` + stands + `}`
			}
			drafted = append(drafted, in)
			return 201, revised
		})
		r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice))
		if err != nil || r.IsError || len(drafted) != 1 || drafted[0]["rules"] == nil || drafted[0]["change"] != nil {
			t.Errorf("%s: %+v %v, drafted %v", name, r, err, drafted)
		}
		// A new app rides on the change's one yes, as on a new taf's: named once, never dropped for an approval of its own.
		if new := name == "its app is new"; len(drafted) == 1 && (drafted[0]["connections"] != nil) != new {
			t.Errorf("%s: the draft's connections %s", name, drafted[0]["connections"])
		}
	}
}

// A refusal of KIFF's comes back whole, with nothing shown; a fault of its own server is no word on the change.
func TestAChangeThatKIFFRefuses(t *testing.T) {
	const two = `{"error":"rules_not_held","message":"KIFF can't make this change as it was said","problems":[{"code":"two_fit","tool":"refund_charge","can":["on Stripe · Demo Shop"]},{"code":"not_there","tool":"add_row"}]}`
	for name, says := range map[string]struct {
		status int
		body   string
		want   []string
	}{
		"each thing at once": {422, two, []string{"two_fit", "not_there", "add_row"}},
		"nothing changes":    {409, `{"error":"nothing_to_sign","message":"These rules are in force already"}`, []string{"in force already", "no approval to show"}},
	} {
		tl, _ := kiffSays(t, stripe, says.status, says.body)
		_, err := tl.Preview(context.Background(), json.RawMessage(moved), false)
		no := drafts.Refused("")
		if !errors.As(err, &no) {
			t.Fatalf("%s: %v", name, err)
		}
		for _, w := range says.want {
			if !strings.Contains(string(no), w) {
				t.Errorf("%s: %q isn't said: %s", name, w, no)
			}
		}
	}
	tl, _ := kiffSays(t, stripe, 503, `{"error":"busy"}`)
	if _, err := tl.Preview(context.Background(), json.RawMessage(moved), false); err == nil || errors.As(err, new(drafts.Refused)) {
		t.Errorf("KIFF's own fault reads as a word on the change: %v", err)
	}
	// The rules moved between the notice and its draft: it's shown again, and nothing is signed.
	tl, _ = kiffSays(t, stripe, 409, `{"error":"rules_moved","message":"these rules aren't in force any more"}`)
	if r, err := tl.Call(changed(moved, stands), json.RawMessage(submitNotice)); err != nil || !r.IsError || !strings.Contains(r.Text, `with the same change`) {
		t.Errorf("%+v %v", r, err)
	}
}

// A change is submitted for the taf it's of. One that takes the last rule away is no taf with no app, and a rule that stays may be for
// an app that isn't connected now.
func TestAChangeIsOfItsOwnTaf(t *testing.T) {
	tl, sent := kiffSays(t, stripe, 201, revised)
	if r, _ := tl.Call(changed(strings.Replace(moved, `"refunds"`, `"deposits"`, 1), stands), json.RawMessage(submitNotice)); !r.IsError || len(*sent) != 0 {
		t.Errorf("submitted for another taf: %+v", r)
	}
	for name, rules := range map[string]string{"none left": `[]`, "an app that's gone": `[{"tool":"add_row_9zzz","each_call":"runs","stays":true}]`,
		"its own list on an older Card": `[{"tool":"tafs_create_item","each_call":"runs","stays":true}]`} {
		tl, sent := kiffSays(t, stripe, 201, revised)
		if r, _ := tl.Call(changed(moved, rules), json.RawMessage(submitNotice)); r.IsError || len(*sent) != 1 || (*sent)[0]["change"] == nil {
			t.Errorf("%s: %+v %v", name, r, *sent)
		}
	}
}

// What the owner is shown is what the draft is made from, through both tools: KIFF's list stands on the notice with what stays marked,
// and the draft names the change and the rules it was read over, as the notice has them.
func TestAChangeGoesFromItsNoticeToItsDraft(t *testing.T) {
	tl, sent := kiffSays(t, stripe, 200, `{"rules":`+stands+`,"from":"before","stays":[{"each_call":true,"limits":[]}]}`)
	shown, err := show.New().Asking(tl).Call(tool.WithTyped(context.Background(), func() string { return "never over a hundred a day, 100 euros" }),
		json.RawMessage(`{"type":"notice","id":"rules-1","tone":"info","text":"Refunds, up to a figure a day.","change":`+strings.NewReplacer(`"most":10000`, `"amount":"100"`).Replace(moved)+`}`))
	if err != nil || shown.IsError {
		t.Fatalf("%+v %v", shown, err)
	}
	var card struct {
		Rules  []json.RawMessage `json:"rules"`
		Change json.RawMessage   `json:"change"`
	}
	if err := json.Unmarshal(shown.Component, &card); err != nil || len(card.Rules) != 1 || !strings.Contains(string(card.Rules[0]), `"stays":true`) {
		t.Fatalf("the notice: %s %v", shown.Component, err)
	}
	next, again := kiffSays(t, stripe, 201, revised)
	ctx := tool.WithNotice(context.Background(), func(context.Context) (tool.Notice, error) {
		return tool.Notice{ID: "rules-1", Rules: card.Rules, Change: card.Change}, nil
	})
	if r, err := next.Call(ctx, json.RawMessage(submitNotice)); err != nil || r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	asked, drafted := string((*sent)[0]["change"]), string((*again)[0]["change"])
	if !strings.Contains(asked, `"most":10000`) || strings.Replace(drafted, `"from":"before",`, "", 1) != asked || drafted == asked {
		t.Errorf("KIFF was asked for %s and then for %s", asked, drafted)
	}
}

// KIFF is told of each tool the taf has, by both names, whether the change says it or not, and of none that its taf can't call any more.
func TestKIFFIsToldEveryToolOfTheTaf(t *testing.T) {
	grants := lists{all: append([]tool.GrantTools{{ID: "grt_Z9zzz", Vendor: "Sheets", Title: "Sheets", Status: "revoked", Names: []string{"add_row_z9zz"},
		Tools: []tool.GrantTool{{Tool: "add_row", Name: "add_row_z9zz"}}}}, stripe.all...)}
	tl, sent := kiffSays(t, grants, 200, `{"rules":[],"from":"before","stays":[]}`)
	if _, err := tl.Preview(context.Background(), json.RawMessage(`{"agent":"refunds","away":[{"tool":"read_charge"}]}`), false); err != nil {
		t.Fatal(err)
	}
	if got := string((*sent)[0]["actions"]); !strings.Contains(got, `"tool":"refund_charge"`) || !strings.Contains(got, `"tool":"read_charge"`) || strings.Contains(got, "add_row") {
		t.Errorf("KIFF was told of %s", got)
	}
}

// A change is told of a tool that the agent looks with too where it names that tool, and of no other look: that one isn't the taf's.
func TestAChangeIsToldOfALookItNamesAlone(t *testing.T) {
	grants := lists{all: append([]tool.GrantTools{{ID: "grt_Z9zzz", Vendor: "Mail", Title: "Mail", Status: "connected",
		Tools: []tool.GrantTool{{Tool: "list_messages", Name: "list_messages_z9zz", Look: true}, {Tool: "list_folders", Name: "list_folders_z9zz", Look: true}}}}, stripe.all...)}
	for away, told := range map[string]bool{"list_messages": true, "read_charge": false} {
		tl, sent := kiffSays(t, grants, 200, `{"rules":[],"from":"before","stays":[]}`)
		if _, err := tl.Preview(context.Background(), json.RawMessage(`{"agent":"refunds","away":[{"tool":"`+away+`"}]}`), false); err != nil {
			t.Fatal(err)
		}
		if got := string((*sent)[0]["actions"]); strings.Contains(got, "list_messages") != told || strings.Contains(got, "list_folders") || !strings.Contains(got, "refund_charge") {
			t.Errorf("%s: KIFF was told of %s", away, got)
		}
	}
}

// A page tool that asks because its owner signed it so is no slip of the agent's beside a purchase that a change lets run.
func TestWhatStaysNeedsNoWordsOfTheirs(t *testing.T) {
	const buys = `{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"]},"limits":[{"of":"sum(total)","most":3000,"currency":"EUR","window":"each","past":"asks"}]}`
	shop := lists{all: []tool.GrantTools{{ID: "grt_cccc1", Vendor: "Browser", Title: "Browser", Status: "connected", Names: []string{"browse_open_cccc", "browse_pay_cccc"},
		Tools: []tool.GrantTool{{Tool: "browse_open", Name: "browse_open_cccc"}, {Tool: "browse_pay", Name: "browse_pay_cccc"}}}}}
	for stays, fits := range map[string]bool{`,"stays":true`: true, ``: false} {
		tl, sent := kiffSays(t, shop, 201, revised)
		r, err := tl.Call(changed(`{"agent":"refunds","from":"before","put":[`+buys+`]}`, `[{"tool":"browse_open","each_call":"asks"`+stays+`},`+buys+`]`), json.RawMessage(submitNotice))
		if err != nil || r.IsError == fits || (len(*sent) == 1) != fits {
			t.Errorf("%q: %+v %v", stays, r, err)
		}
	}
}

// A new address may be all that a change says: KIFF hears that one was given at the draft as it did at the notice, and never which.
func TestAnAddressAloneIsAChange(t *testing.T) {
	tl, sent := kiffSays(t, stripe, 201, revised)
	ctx := tool.WithNotice(context.Background(), func(context.Context) (tool.Notice, error) {
		return tool.Notice{ID: "rules-1", Change: json.RawMessage(`{"agent":"refunds","from":"before"}`), Rules: []json.RawMessage{json.RawMessage(`{"tool":"refund_charge","each_call":"runs","stays":true}`)}, Delivers: true}, nil
	})
	r, err := tl.Call(ctx, json.RawMessage(submitNotice))
	if err != nil || r.IsError || len(*sent) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if got := (*sent)[0]; string(got["delivers"]) != "true" || string(got["change"]) != `{"from":"before"}` || got["deliver_to"] != nil {
		t.Errorf("KIFF was asked for %v", got)
	}
}

// A draft names the apps that its one approval connects, which is all that tells two accounts of one app apart, a new taf's
// or a change's alike. Whether the taf has rules in force is asked first, by a preview of what the draft sends, its connections
// included, then the draft once: nothing is asked without them.
func TestADraftIsAskedWithItsConnectionsEachTime(t *testing.T) {
	var asked []string
	tl := kiffAnswers(t, coming(), func(path string, in map[string]json.RawMessage) (int, string) {
		asked = append(asked, path)
		if in["connections"] == nil {
			return 422, `{"error":"rules_not_held","message":"KIFF can't hold every rule","problems":[{"code":"two_fit","tool":"refund_charge"}]}`
		}
		if strings.HasSuffix(path, "/preview") {
			return 200, `{"rules":[]}`
		}
		return 201, taken
	})
	r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice))
	if err != nil || r.IsError || !slices.Equal(asked, []string{"/v1/me/agent-drafts/preview", "/v1/me/agent-drafts"}) {
		t.Errorf("%+v %v, asked %v", r, err, asked)
	}
}

// A taf at work that's given a new app has its rules in force all the same: whole rules are refused for it too, and nothing is made.
func TestWholeRulesAreNoChangeForATafWithANewApp(t *testing.T) {
	tl := kiffAnswers(t, coming(), func(path string, in map[string]json.RawMessage) (int, string) {
		if strings.HasSuffix(path, "/preview") {
			return 200, `{"rules":` + stands + `,"stays":[{"each_call":false,"limits":[]}]}`
		}
		t.Error("a draft was made")
		return 201, revised
	})
	r, err := tl.Call(chat("rules-1", agreed), json.RawMessage(submitNotice))
	if err != nil || !r.IsError || !strings.Contains(r.Text, "change {agent, put, away} in place of rules") {
		t.Errorf("%+v %v", r, err)
	}
}

// coming is the taf's one app while it waits for the approval that connects it.
func coming() lists {
	l := stripe
	l.all = slices.Clone(stripe.all)
	l.all[0].Status, l.all[0].Connection = "pending", json.RawMessage(`{"id":"grt_K3f9x","tools":["refund_charge_k3f9","read_charge_k3f9"]}`)
	return l
}

// A change whose rule is for an app that waits for its yes connects it under that one yes, as a new taf's does: the notice's
// preview and its draft both name it, so KIFF says the app with the change and the owner is asked once. A connection that waits
// and that no rule of the change is for is another app's, with its own approval: it isn't named, or the change would be refused
// for an app it isn't about. One the change reaches only in part is named, and KIFF says which of its tools no Card names.
func TestAChangeConnectsTheAppItsRulesBring(t *testing.T) {
	const parcel = `{"id":"grt_P4rcl","tools":["track_parcel_p4rc"]}`
	site := tool.GrantTools{ID: "grt_P4rcl", Vendor: "Carrier", Title: "Carrier's site", Status: "pending", Connection: json.RawMessage(parcel),
		Names: []string{"track_parcel_p4rc"}, Tools: []tool.GrantTool{{Tool: "track_parcel", Name: "track_parcel_p4rc"}}}
	other := tool.GrantTools{ID: "grt_M4ilx", Vendor: "Mail", Title: "Mail", Status: "pending", Connection: json.RawMessage(`{"id":"grt_M4ilx","tools":["send_mail_m4il"]}`),
		Names: []string{"send_mail_m4il"}, Tools: []tool.GrantTool{{Tool: "send_mail", Name: "send_mail_m4il"}}}
	both := tool.GrantTools{ID: "grt_P4rcl", Vendor: "Carrier", Title: "Carrier's site", Status: "pending", Connection: json.RawMessage(`{"id":"grt_P4rcl","tools":["track_parcel_p4rc","cancel_parcel_p4rc"]}`),
		Names: []string{"track_parcel_p4rc", "cancel_parcel_p4rc"}, Tools: []tool.GrantTool{{Tool: "track_parcel", Name: "track_parcel_p4rc"}, {Tool: "cancel_parcel", Name: "cancel_parcel_p4rc"}}}
	const change = `{"agent":"refunds","from":"before","put":[{"tool":"track_parcel","each_call":"runs","asked":"tell me where my parcel is"}]}`
	for name, c := range map[string]struct {
		waits []tool.GrantTools
		named string // the connections the preview and the draft carry, "" for none
	}{
		"the site its rule is for":                 {[]tool.GrantTools{site}, "[" + parcel + "]"},
		"beside another app's, which it isn't for": {[]tool.GrantTools{site, other}, "[" + parcel + "]"},
		"only another app's":                       {[]tool.GrantTools{other}, ""},
		"an app it reaches in part":                {[]tool.GrantTools{both}, `[{"id":"grt_P4rcl","tools":["track_parcel_p4rc","cancel_parcel_p4rc"]}]`},
	} {
		grants := stripe
		grants.all = append(slices.Clone(stripe.all), c.waits...)
		var previewed, drafted []map[string]json.RawMessage
		tl := kiffAnswers(t, grants, func(path string, in map[string]json.RawMessage) (int, string) {
			if strings.HasSuffix(path, "/preview") {
				previewed = append(previewed, in)
				return 200, `{"rules":` + stands + `,"from":"before"}`
			}
			drafted = append(drafted, in)
			return 201, revised
		})
		if _, err := tl.Preview(context.Background(), json.RawMessage(change), false); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		r, err := tl.Call(changed(change, stands), json.RawMessage(submitNotice))
		if err != nil || r.IsError || len(previewed) != 1 || len(drafted) != 1 {
			t.Fatalf("%s: %+v %v, previewed %d, drafted %d", name, r, err, len(previewed), len(drafted))
		}
		for what, sent := range map[string]map[string]json.RawMessage{"the preview": previewed[0], "the draft": drafted[0]} {
			if got := string(sent["connections"]); got != c.named || sent["change"] == nil || sent["rules"] != nil {
				t.Errorf("%s: %s carries connections %s, want %q", name, what, got, c.named)
			}
		}
		// What follows the draft says the one yes connects them, where it named any, and never a yes of their own.
		if c.named != "" && (!strings.Contains(r.Text, "the owner's one yes to the new version connects them") || strings.Contains(r.Text, "each with no draft")) {
			t.Errorf("%s: after the draft: %s", name, r.Text)
		}
	}
}
