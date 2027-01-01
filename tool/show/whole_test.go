package show_test

import (
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/schedule"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

const cleaning = `"taf":{"agent":"cleaning-k3f9","name":"Cleaning","kickoff":"Remind the team to clean the machine.","timed":true}`

// wholeCard is an approval of drf_1 with rest.
func wholeCard(id, rest string) string {
	return `{"type":"approval","id":"` + id + `","draft":"drf_1",` + rest + `}`
}

const nine = `"cron":"0 9 * * 1-5","suggested":true,"at_setup":{"runs":false},`

func TestAnApprovalHoldsItsWholeTaf(t *testing.T) {
	for name, c := range map[string]struct {
		card string
		not  string // what the refusal says; "": the card is shown
	}{
		"at its hour":                 {wholeCard("a1", nine+cleaning), ""},
		"in its chat alone":           {wholeCard("a1", `"taf":{"name":"Cleaning","kickoff":"Remind the team."}`), ""},
		"with its tools":              {wholeCard("a1", `"tools":["outlook_query_emails_mmu3"],"taf":{"name":"Mail","kickoff":"List them.","look":{"tool":"outlook_query_emails_mmu3"}}`), ""},
		"tools its Cards don't hold":  {wholeCard("a1", `"tools":["outlook_send"],"taf":{"name":"Mail","kickoff":"List them.","look":{"none":true}}`), "approval a1 names outlook_send"},
		"tools with no taf":           {wholeCard("a1", `"tools":["outlook_query_emails_mmu3"]`), "tools stand beside taf"},
		"no draft":                    {`{"type":"approval","id":"a1","grant":"grt_1",` + cleaning + `}`, "names the taf's draft"},
		"an improvement":              {wholeCard("a1", `"taf":{"name":"Cleaning","improves":"taf_1","note":"at ten"}`), "holds a new taf"},
		"its hour said twice":         {wholeCard("a1", nine+strings.Replace(cleaning, `"timed"`, `"cron":"0 9 * * 1-5","timed"`, 1)), "are the approval's own"},
		"its draft said twice":        {wholeCard("a1", nine+strings.Replace(cleaning, `"timed"`, `"draft":"drf_1","timed"`, 1)), "are the approval's own"},
		"no instructions":             {wholeCard("a1", `"taf":{"name":"Cleaning"}`), "taf.kickoff"},
		"no look for its work":        {wholeCard("a1", nine+`"taf":{"name":"Cleaning","kickoff":"Clean."}`), "checks its work first"},
		"an hour, and no taf":         {wholeCard("a1", strings.TrimSuffix(nine, ",")), "an approval with cron holds its taf"},
		"a date, and no taf":          {wholeCard("a1", `"once":"2026-12-26T09:00","suggested":true`), ""},
		"at its hour, with two lists": {wholeCard("a1", nine+twoLists), ""},
		"a first run in its check":    {wholeCard("a1", nine+`"taf":{"name":"Mail","kickoff":"List them.","check":{"tool":"outlook_query_emails_mmu3","cursor":"received","first":"all"}}`), "taf.check.first"},
		"every five minutes, timed":   {wholeCard("a1", strings.Replace(nine, "0 9", "*/5 *", 1)+cleaning), ": cron's minute is one number"},
	} {
		ctx := tool.WithEarlier(t.Context(), func(string) []string {
			return []string{`{"id":"drf_1","agent_id":"cleaning-k3f9","status":"draft","holds":[{"action":"outlook_query_emails_mmu3","each_call":"runs"}]}`}
		})
		r, err := show.New().Call(ctx, json.RawMessage(c.card))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.not == "" && (r.IsError || !r.Waits() || !strings.Contains(string(r.Component), `"waits":"owner"`) || !strings.Contains(r.Text, "the owner's answer")) {
			t.Errorf("%s: %+v; want it shown, waiting for its owner", name, r)
		}
		if c.not != "" && (!r.IsError || r.Component != nil || !strings.Contains(r.Text, c.not)) {
			t.Errorf("%s: %+v; want a refusal that says %q", name, r, c.not)
		}
	}
}

// twoLists is a new taf that reads two lists: the work it watches and where the answers to it come.
const twoLists = `"tools":["outlook_query_emails_mmu3"],"taf":{"name":"Keeper","kickoff":"Keep each customer who cancels.","checks":[` +
	`{"tool":"outlook_query_emails_mmu3","arguments":{"folder":"cancellations"},"items":"value","cursor":"received"},` +
	`{"tool":"outlook_query_emails_mmu3","arguments":{"folder":"replies"},"items":"value","cursor":"received"}]}`

// An approval with an hour holds every list its taf reads, on its one yes.
func TestAnApprovalAtItsHourHoldsEachListItsTafReads(t *testing.T) {
	ctx := tool.WithEarlier(t.Context(), func(string) []string {
		return []string{`{"id":"drf_1","agent_id":"keeper-k3f9","status":"draft","holds":[{"action":"outlook_query_emails_mmu3","each_call":"runs"}]}`}
	})
	r, err := show.New().Call(ctx, json.RawMessage(wholeCard("a1", nine+twoLists)))
	if err != nil || r.IsError {
		t.Fatalf("%v, %+v", err, r)
	}
	if shown := string(r.Component); !strings.Contains(shown, `"cancellations"`) || !strings.Contains(shown, `"replies"`) {
		t.Errorf("the card doesn't hold both lists: %s", shown)
	}
}

// Invariant: what a yes to a new taf's approval makes is what its owner read on that card
// Category: truth
// Attack: a second card over the same draft says another hour, another name or other tools, and the yes makes the first one's
// Refused: the second card, before anybody can say yes to it, with the way on: a draft of its own
func TestOneDraftMakesOneTaf(t *testing.T) {
	const wrote = `{"answer":"Make it 14:00","answered_by":"ana"}`
	at14 := strings.Replace(nine, "0 9", "0 14", 1)
	bare := strings.TrimSuffix(nine, ",")
	for name, c := range map[string]struct {
		first, answer string
		refused       bool // the first card was, as it was shown
		next          string
		not           string
	}{
		"another hour":                {wholeCard("a1", nine+cleaning), wrote, false, wholeCard("a2", at14+cleaning), "stands on approval a1 already"},
		"another name":                {wholeCard("a1", nine+cleaning), wrote, false, wholeCard("a2", nine+strings.Replace(cleaning, "Cleaning", "Kitchen", 1)), "stands on approval a1 already"},
		"other instructions, one id":  {wholeCard("a1", nine+cleaning), wrote, false, wholeCard("a1", nine+strings.Replace(cleaning, "the machine", "the kitchen", 1)), "stands on approval a1 already"},
		"a tool more":                 {wholeCard("a1", nine+cleaning), wrote, false, wholeCard("a2", nine+`"tools":["outlook_query_emails"],`+strings.Replace(cleaning, `"timed"`, `"look":{"none":true},"timed"`, 1)), "stands on approval a1 already"},
		"another tool, all else same": {wholeCard("a1", nine+`"tools":["outlook_query_emails"],`+strings.Replace(cleaning, `"timed"`, `"look":{"none":true},"timed"`, 1)), wrote, false, wholeCard("a2", nine+`"tools":["outlook_list_folders"],`+strings.Replace(cleaning, `"timed"`, `"look":{"none":true},"timed"`, 1)), "stands on approval a1 already"},
		"another hand-off":            {wholeCard("a1", nine+cleaning), wrote, false, wholeCard("a2", nine+`"hands_off":["Mail"],`+cleaning), "stands on approval a1 already"},
		"another first run":           {wholeCard("a1", nine+cleaning), wrote, false, wholeCard("a2", strings.Replace(nine, `"runs":false`, `"runs":true,"suggested":true,"on":"this week's list"`, 1)+cleaning), "stands on approval a1 already"},
		"the taf left out":            {wholeCard("a1", nine+cleaning), wrote, false, wholeCard("a2", bare), "an approval with cron holds its taf"},
		"the taf put in":              {wholeCard("a1", bare), wrote, false, wholeCard("a2", nine+cleaning), "stands on approval a1 already"},
		"the same again":              {wholeCard("a1", nine+cleaning), wrote, false, wholeCard("a2", nine+cleaning), ""},
		"a draft of its own":          {wholeCard("a1", nine+cleaning), wrote, false, strings.Replace(wholeCard("a2", at14+cleaning), "drf_1", "drf_2", 1), ""},
		"the first was never shown":   {wholeCard("a1", nine+cleaning), "leave taf.draft out", true, wholeCard("a2", at14+cleaning), ""},
		"two that hold no taf":        {wholeCard("a1", bare), wrote, false, wholeCard("a2", strings.TrimSuffix(at14, ",")), "an approval with cron holds its taf"},
		"a result, its taf made":      {wholeCard("a1", nine+cleaning), `{"answer":{"taf_id":"taf_9"},"words":"Cleaning is set up","answered_by":"tafs cloud"}`, false, cleaningDone, "is set up already, by its approval a1"},
		"a result, its taf not made":  {wholeCard("a1", nine+cleaning), `{"answer":{"failed":"no plan"},"words":"It didn't go through: no plan","answered_by":"tafs cloud"}`, false, cleaningDone, "comes after its approval"},
		"a result, a yes with no taf": {wholeCard("a1", bare), `{"answer":"approved","words":"Approved"}`, false, cleaningDone, ""},
	} {
		msgs := []model.Message{
			{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "s1", Tool: show.Name, Input: json.RawMessage(c.first)}}},
			{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "s1", Result: c.answer, IsError: c.refused}}},
		}
		approved := show.ApprovedIn(msgs)
		ctx := show.WithDrawn(show.WithApproved(t.Context(), func(d string) bool { return approved[d] }), show.DrawnIn(msgs))
		r, err := show.New().Call(ctx, json.RawMessage(c.next))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.not == "" && (r.IsError || !r.Waits()) {
			t.Errorf("%s: %+v; want it shown", name, r)
		}
		if c.not != "" && (!r.IsError || r.Component != nil || !strings.Contains(r.Text, c.not)) {
			t.Errorf("%s: %+v; want a refusal that says %q", name, r, c.not)
		}
	}
}

// Two calls of one turn run beside each other: one card stands, whichever came first.
func TestOneDraftStandsOnOneCardInOneTurn(t *testing.T) {
	ctx := show.WithDrawn(t.Context(), show.DrawnIn(nil))
	var shown atomic.Int32
	var wg sync.WaitGroup
	for _, name := range []string{"Cleaning", "Kitchen", "Stairs", "Windows"} {
		wg.Go(func() {
			r, err := show.New().Call(ctx, json.RawMessage(wholeCard("a1", nine+strings.Replace(cleaning, "Cleaning", name, 1))))
			if err == nil && r.Waits() {
				shown.Add(1)
			}
		})
	}
	wg.Wait()
	if shown.Load() != 1 {
		t.Fatalf("%d cards shown over one draft; want one", shown.Load())
	}
}

const cleaningDone = `{"type":"result","id":"done","text":"Ready.","taf":{"agent":"cleaning-k3f9","draft":"drf_1","name":"Cleaning","kickoff":"Remind the team to clean the machine.","timed":true,"cron":"0 9 * * 1-5"}}`

func TestAWholeApprovalIsAnsweredByItsOwnerOrWithWhatCameOfIt(t *testing.T) {
	whole, plain := card(t, wholeCard("a1", nine+cleaning)), card(t, wholeCard("a1", strings.TrimSuffix(nine, ",")))
	for name, c := range map[string]struct {
		card    show.Component
		answer  string
		service bool
		words   string // "": refused
	}{
		"its owner's yes":             {whole, `"approved"`, false, "Approved"},
		"its owner's no":              {whole, `"declined"`, false, "Declined"},
		"its owner's phone failed":    {whole, `"failed: no signal"`, false, "Approve · it didn't go through"},
		"made":                        {whole, `{"taf_id":"taf_9"}`, true, "Cleaning is set up"},
		"not made":                    {whole, ` {"failed":"no plan"}`, true, "It didn't go through: no plan"},
		"made on a colleague's yes":   {whole, `{"taf_id":"taf_9","by_colleague":true}`, true, "Cleaning is set up, on a colleague's yes"},
		"not made, a colleague's":     {whole, `{"failed":"no plan","by_colleague":true}`, true, "It didn't go through, on a colleague's yes: no plan"},
		"a colleague's, and no end":   {whole, `{"by_colleague":true}`, true, ""},
		"its owner names a colleague": {whole, `{"taf_id":"taf_9","by_colleague":true}`, false, ""},
		"a version":                   {whole, `{"version":2}`, true, ""},
		"a service says yes":          {whole, `"approved"`, true, ""},
		"a service says no":           {whole, `"declined"`, true, ""},
		"its owner says it's made":    {whole, `{"taf_id":"taf_9"}`, false, ""},
		"no taf on it, a service":     {plain, `{"taf_id":"taf_9"}`, true, ""},
		"no taf on it, its owner":     {plain, `"approved"`, false, "Approved"},
		"no taf on it, made, theirs":  {plain, `{"taf_id":"taf_9"}`, false, ""},
	} {
		answer := json.RawMessage(c.answer)
		err := show.TakesFrom(c.card, answer, c.service)
		var a show.Answered
		if err == nil {
			a, err = show.Answer(c.card, answer)
		}
		if (err != nil) != (c.words == "") || a.Words != c.words {
			t.Errorf("%s: %+v, %v; want %q", name, a, err, c.words)
		}
	}
	// A result of its own follows its owner's own yes in the chat, so there it says nothing of a colleague.
	result := show.Component{Type: "result", Taf: whole.Taf}
	if _, err := show.Answer(result, json.RawMessage(`{"taf_id":"taf_9","by_colleague":true}`)); err == nil {
		t.Error("a result with no approval's yes behind it was said to be on a colleague's")
	}
}

// A new taf's card carries every list its schedule reads, on its one yes: the work it watches and where the answers come.
func TestANewTafsCardCarriesEachListItReads(t *testing.T) {
	if show.MaxChecks != schedule.MaxChecks {
		t.Fatalf("show reads at most %d lists and the schedule %d", show.MaxChecks, schedule.MaxChecks)
	}
	const tafWith = `"taf":{"name":"Keeper","kickoff":"Keep each customer who cancels.",`
	list := func(tool string) string { return `{"tool":"` + tool + `","items":"data","cursor":"created"}` }
	for name, c := range map[string]struct {
		rest string
		not  string
	}{
		"two lists":                                {`"tools":["billing_list","mail_list"],` + tafWith + `"checks":[` + list("billing_list") + `,` + list("mail_list") + `]}`, ""},
		"one, as a list":                           {`"tools":["billing_list"],` + tafWith + `"checks":[` + list("billing_list") + `]}`, ""},
		"both ways at once":                        {`"tools":["billing_list","mail_list"],` + tafWith + `"check":` + list("billing_list") + `,"checks":[` + list("mail_list") + `]}`, "never both"},
		"the same list twice":                      {`"tools":["billing_list"],` + tafWith + `"checks":[` + list("billing_list") + `,` + list("billing_list") + `]}`, "each list once"},
		"the same list twice, written otherwise":   {`"tools":["billing_list"],` + tafWith + `"checks":[{"tool":"billing_list","arguments":{"a":1,"b":2},"items":"data","cursor":"created"},{"tool":"billing_list","arguments":{"b":2, "a":1},"items":"data","cursor":"created"}]}`, "each list once"},
		"the same read, named by its id":           {`"tools":["billing_list"],` + tafWith + `"checks":[` + list("billing_list") + `,{"tool":"billing_list","items":"data","cursor":"created","id":"id"}]}`, "each list once"},
		"one read, two ids":                        {`"tools":["billing_list"],` + tafWith + `"checks":[` + list("billing_list") + `,{"tool":"billing_list","items":"data","cursor":"created","id":"number"}]}`, ""},
		"a list's field wrong, named by its place": {`"tools":["billing_list","mail_list"],` + tafWith + `"checks":[` + list("billing_list") + `,{"tool":"mail_list","items":"data","cursor":""}]}`, "taf.checks[1].cursor"},
		"a first run in one of the lists":          {`"tools":["billing_list","mail_list"],` + tafWith + `"checks":[{"tool":"billing_list","items":"data","cursor":"created","first":"all"},` + list("mail_list") + `]}`, "leave taf.checks[0].first out"},
		"timed, with lists":                        {`"tools":["billing_list","mail_list"],` + tafWith + `"timed":true,"checks":[` + list("billing_list") + `,` + list("mail_list") + `]}`, "leave taf.checks out"},
		"a look beside lists":                      {`"tools":["billing_list","mail_list"],` + tafWith + `"look":{"tool":"billing_list"},"checks":[` + list("billing_list") + `,` + list("mail_list") + `]}`, "a taf with no taf.checks"},
		"a list its Card doesn't hold":             {`"tools":["billing_list","zz_list"],` + tafWith + `"checks":[` + list("billing_list") + `,` + list("zz_list") + `]}`, "taf.look or taf.checks"},
		"five lists":                               {`"tools":["a","b","c","d","e"],` + tafWith + `"checks":[` + list("a") + `,` + list("b") + `,` + list("c") + `,` + list("d") + `,` + list("e") + `]}`, "at most 4 lists"},
		"a list its tools don't hold":              {`"tools":["billing_list"],` + tafWith + `"checks":[` + list("billing_list") + `,` + list("mail_list") + `]}`, "mail_list"},
	} {
		ctx := tool.WithEarlier(t.Context(), func(string) []string {
			return []string{`{"id":"drf_1","agent_id":"keeper-k3f9","status":"draft","holds":[{"action":"billing_list","each_call":"runs"},{"action":"mail_list","each_call":"runs"},{"action":"a","each_call":"runs"},{"action":"b","each_call":"runs"},{"action":"c","each_call":"runs"},{"action":"d","each_call":"runs"},{"action":"e","each_call":"runs"}]}`}
		})
		r, err := show.New().Call(ctx, json.RawMessage(wholeCard("a1", nine+c.rest)))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.not == "" && (r.IsError || !r.Waits()) {
			t.Errorf("%s: %+v; want it shown", name, r)
		}
		if c.not != "" && (!r.IsError || !strings.Contains(r.Text, c.not)) {
			t.Errorf("%s: %+v; want a refusal that says %q", name, r.Text, c.not)
		}
	}
}
