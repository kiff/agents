package drafts_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/tool"
)

// kiffAsksAnyway is KIFF's own list (testdata/kiff-asks-anyway.json), which contract.yml holds to KIFF's code.
func kiffAsksAnyway(t *testing.T) (why, needs []string) {
	t.Helper()
	b, err := os.ReadFile("testdata/kiff-asks-anyway.json")
	if err != nil {
		t.Fatal(err)
	}
	var l struct{ Why, Needs []string }
	if err := json.Unmarshal(b, &l); err != nil || len(l.Why) < 8 || len(l.Needs) < 4 {
		t.Fatalf("%v %+v", err, l)
	}
	return l.Why, l.Needs
}

// buysAlone is a shop's browser, and a purchase in it that goes by itself.
const buysAlone = `{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"30","currency":"EUR","window":"each","past":"asks"}]}`

func shopOf(tools ...string) lists {
	g := tool.GrantTools{ID: "grt_cccc1", Vendor: "Browser", Title: "Browser", Status: "connected"}
	for _, n := range tools {
		g.Tools = append(g.Tools, tool.GrantTool{Tool: n, Name: n + "_cccc"})
	}
	return lists{all: []tool.GrantTools{g}}
}

// answers is the chat of a run in which kiff_draft answered said, and nobody typed a word about being asked.
func answers(rules string, said ...string) context.Context {
	ctx := tool.WithTyped(chat("rules-1", rules), func() string { return "Buy my books, up to 30 euros by yourself." })
	ctx = tool.WithPicked(ctx, func() []tool.Picked { return nil })
	return tool.WithEarlier(ctx, func(name string) []string {
		if name != "kiff_draft" {
			return nil
		}
		return said
	})
}

const draftOf = `{"id":"drf_1","agent_id":"refunds","status":"draft","claim_secret":"kiff_claim_x","holds":[{"action":"browse_open_cccc","each_call":%q},{"action":"browse_pay_cccc","each_call":"runs"}]%s}`

// Every reason that KIFF has, through both of the draft tool's own checks, one after the other: a page tool beside a purchase
// that goes by itself, which KIFF asks about. The model hears that reason, is told to mend the notice, and the notice so mended
// has its approval. It's never sent back to "runs", and the owner is never asked to agree to what KIFF does by itself.
func TestEachReasonOfKIFFsHasAWayOn(t *testing.T) {
	whys, needs := kiffAsksAnyway(t)
	needed := []string{"[]"}
	for _, n := range needs {
		needed = append(needed, `["`+n+`"]`)
	}
	for _, why := range whys {
		for _, need := range needed {
			t.Run(why+need, func(t *testing.T) {
				tl, _ := kiffSays(t, shopOf("browse_open", "browse_pay"), 201, fmt.Sprintf(draftOf, "asks", `,"asks_anyway":[{"tool":"browse_open","action":"browse_open_cccc","why":"`+why+`","needs":`+need+`}]`))
				first, err := tl.Call(answers(`[{"tool":"browse_open","each_call":"runs"},`+buysAlone+`]`), json.RawMessage(submitNotice))
				if err != nil || first.IsError || strings.Contains(first.Text, "approval {") || !strings.Contains(first.Text, `show notice "rules-1" again`) {
					t.Fatalf("%+v %v", first, err)
				}
				if !strings.Contains(first.Text, `"why":"`+why+`","needs":`+need) || !strings.Contains(first.Text, "\n- browse_open: ") || strings.Contains(first.Text, "as it wrote it") || strings.Contains(first.Text, "as KIFF wrote it") {
					t.Errorf("KIFF's reason isn't said, or this tool has no words for it: %s", first.Text)
				}
				// A figure is asked for only where KIFF names one, and never as one of ours.
				if asked := strings.Contains(first.Text, "ask them for it once, and name no figure of your own"); asked != (need != "[]") {
					t.Errorf("asked for a figure: %v, needs %s: %s", asked, need, first.Text)
				}
				if fact := strings.Contains(first.Text, "ask them nothing about it"); fact != (need == "[]") {
					t.Errorf("told as a fact: %v, needs %s: %s", fact, need, first.Text)
				}
				if strings.Contains(first.Text, "on no Card") {
					t.Errorf("KIFF names no figure that's on no Card, and one is spoken of: %s", first.Text)
				}
				mended, _ := kiffSays(t, shopOf("browse_open", "browse_pay"), 201, fmt.Sprintf(draftOf, "asks", ""))
				second, err := mended.Call(answers(`[{"tool":"browse_open","each_call":"asks"},`+buysAlone+`]`, first.Text), json.RawMessage(submitNotice))
				if err != nil || second.IsError || !strings.Contains(second.Text, "approval {") {
					t.Errorf("mended as it was told, no way on: %s %v", second.Text, err)
				}
			})
		}
	}
}

// What KIFF says and this tool has no words for reaches the model as KIFF wrote it, and nothing is made of it.
func TestAReasonNobodyKnowsIsSaidAsKIFFWroteIt(t *testing.T) {
	tl, _ := kiffSays(t, shopOf("browse_open", "browse_pay"), 201, fmt.Sprintf(draftOf, "asks", `,"asks_anyway":[{"tool":"browse_open","action":"browse_open_cccc","why":"at_night","needs":["daylight"]}]`))
	r, err := tl.Call(answers(`[{"tool":"browse_open","each_call":"runs"},`+buysAlone+`]`), json.RawMessage(submitNotice))
	if err != nil || r.IsError || !strings.Contains(r.Text, `KIFF's reason, as it wrote it, is "at_night".`) || !strings.Contains(r.Text, `It would run inside "daylight", as KIFF wrote it.`) || strings.Contains(r.Text, "no figure changes") {
		t.Errorf("%+v %v", r, err)
	}
}

// A page tool that asks beside a purchase that goes by itself passes only where KIFF said, in this chat and of this taf, that it
// asks: its newest word where the rule let the tool run. A tool that KIFF only held so, with no reason said, counts as well.
func TestOnlyWhatKIFFAsksPassesForNobodysPick(t *testing.T) {
	const asks = `,"asks_anyway":[{"tool":"browse_open","action":"browse_open_cccc","why":"cant_be_undone","needs":["count"]}]`
	saidIt := fmt.Sprintf(draftOf, "asks", asks) + "\nKIFF asks the owner before every call of these"
	runs := fmt.Sprintf(draftOf, "runs", "")
	mended := fmt.Sprintf(draftOf, "asks", "")
	noReason, _ := kiffSays(t, shopOf("browse_open", "browse_pay"), 201, mended)
	held, _ := noReason.Call(answers(`[{"tool":"browse_open","each_call":"runs"},`+buysAlone+`]`), json.RawMessage(submitNotice))
	for name, c := range map[string]struct {
		said []string
		ok   bool
	}{
		"KIFF said nothing yet":               {nil, false},
		"KIFF said it":                        {[]string{saidIt}, true},
		"and the draft after it was mended":   {[]string{saidIt, mended}, true},
		"held so, with no reason":             {[]string{held.Text}, true},
		"it runs by KIFF's newest word":       {[]string{saidIt, runs}, false},
		"said of another taf":                 {[]string{strings.Replace(saidIt, `"refunds"`, `"other"`, 1)}, false},
		"only a draft whose own rule asked":   {[]string{mended}, false},
		"of another tool":                     {[]string{strings.ReplaceAll(saidIt, "browse_open", "browse_read")}, false},
		"an answer that is no draft of rules": {[]string{"No draft by that id."}, false},
	} {
		t.Run(name, func(t *testing.T) {
			tl, sent := kiffSays(t, shopOf("browse_open", "browse_pay"), 201, mended)
			r, err := tl.Call(answers(`[{"tool":"browse_open","each_call":"asks"},`+buysAlone+`]`, c.said...), json.RawMessage(submitNotice))
			if err != nil || r.IsError == c.ok || (len(*sent) == 1) != c.ok {
				t.Fatalf("%+v %v", r, err)
			}
			if !c.ok && (!strings.Contains(r.Text, "with each_call runs there") || strings.Contains(r.Text, "ask them that once")) {
				t.Errorf("the refusal invites a question: %s", r.Text)
			}
		})
	}
	// Each of the browser's tools by itself: KIFF's word on one is none on another.
	tl, _ := kiffSays(t, shopOf("browse_open", "browse_read", "browse_pay"), 201, mended)
	r, _ := tl.Call(answers(`[{"tool":"browse_open","each_call":"asks"},{"tool":"browse_read","each_call":"asks"},`+buysAlone+`]`, saidIt), json.RawMessage(submitNotice))
	if !r.IsError || !strings.Contains(r.Text, "and browse_read of the same browser") {
		t.Errorf("%+v", r)
	}
	if why, _ := kiffAsksAnyway(t); !slices.Contains(why, "cant_be_undone") {
		t.Error("the reason these cases use isn't KIFF's")
	}
}

// A page tool that runs with a figure of the agent's own stops a purchase that goes by itself just the same, past that figure.
// It's refused by its name, but for one that KIFF said needs a figure: what its owner picked then is one, however it's marked.
func TestAFigureNobodyGaveDoesntStopAPurchase(t *testing.T) {
	const (
		ours     = `{"tool":"browse_open","each_call":"runs","limits":[{"of":"calls","most":1,"window":"rolling_24h","past":"asks","suggested":true}]},`
		theirs   = `{"tool":"browse_open","each_call":"runs","limits":[{"of":"calls","most":9,"window":"rolling_24h","past":"asks","asked":"nine pages a day"}]},`
		needs    = `,"asks_anyway":[{"tool":"browse_open","action":"browse_open_cccc","why":"cant_be_undone","needs":["count"]}]`
		unneeded = `,"asks_anyway":[{"tool":"browse_open","action":"browse_open_cccc","why":"not_known","needs":[]}]`
	)
	for name, c := range map[string]struct {
		rules string
		said  []string
		ok    bool
	}{
		"the agent's own":                   {ours + buysAlone, nil, false},
		"the owner's":                       {theirs + buysAlone, nil, true},
		"the agent's own, of the purchase":  {strings.Replace(buysAlone, `"past":"asks"`, `"past":"asks","suggested":true`, 1), nil, true},
		"beside a purchase that asks":       {ours + strings.Replace(buysAlone, `"runs"`, `"asks"`, 1), nil, true},
		"KIFF needs one":                    {ours + buysAlone, []string{fmt.Sprintf(draftOf, "asks", needs)}, true},
		"KIFF needed one, and it runs now":  {ours + buysAlone, []string{fmt.Sprintf(draftOf, "asks", needs), fmt.Sprintf(draftOf, "some", "")}, true},
		"KIFF asks, and no figure helps it": {ours + buysAlone, []string{fmt.Sprintf(draftOf, "asks", unneeded)}, false},
	} {
		t.Run(name, func(t *testing.T) {
			tl, sent := kiffSays(t, shopOf("browse_open", "browse_pay"), 201, fmt.Sprintf(draftOf, "some", ""))
			r, err := tl.Call(answers("["+c.rules+"]", c.said...), json.RawMessage(submitNotice))
			if err != nil || r.IsError == c.ok || (len(*sent) == 1) != c.ok || !c.ok && !strings.Contains(r.Text, "and browse_open of the same browser has a limit that the owner never gave") {
				t.Errorf("%+v %v", r, err)
			}
		})
	}
}
