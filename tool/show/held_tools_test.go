package show_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

// A new taf's ready card names the tools its Cards hold, by KIFF's own names in its answer to the draft, and no others. A
// name that isn't there finds no title for the card its owner reads, and no tool for the first look.
func TestANewTafsResultNamesTheToolsItsCardsHold(t *testing.T) {
	// The draft tool's answer as the chat keeps it: KIFF's, and words of ours after it.
	drafted := func(id, holds string) string {
		return `{"id":"` + id + `","agent_id":"mail-k3f9","status":"draft"` + holds + `}` + "\nNext: show its approval."
	}
	const mail = `,"holds":[{"action":"outlook_query_emails_mmu3","each_call":"runs"},{"action":"outlook_get_message_mmu3","each_call":"runs"}]`
	result := func(tools, taf string) string {
		return `{"type":"result","id":"done","text":"Ready.","tools":[` + tools + `],"taf":{"agent":"mail-k3f9","name":"Mail","draft":"drf_1","kickoff":"List them.",` + taf + `}}`
	}
	const right, wrong = `"outlook_query_emails_mmu3","outlook_get_message_mmu3"`, `"outlook_query_emails","outlook_get_message"`
	look := func(name string) string { return `"unscheduled":true,"look":{"tool":"` + name + `"}` }
	check := func(name string) string {
		return `"cron":"0 8 * * *","check":{"tool":"` + name + `","cursor":"received"}`
	}
	for name, c := range map[string]struct {
		said   []string
		result string
		not    []string // what the refusal names; none: the card is shown
	}{
		"its own names":            {[]string{drafted("drf_1", mail)}, result(right, look("outlook_query_emails_mmu3")), nil},
		"the names it asked for":   {[]string{drafted("drf_1", mail)}, result(wrong, look("outlook_query_emails")), []string{"outlook_query_emails, outlook_get_message,"}},
		"one of two":               {[]string{drafted("drf_1", mail)}, result(`"outlook_query_emails_mmu3","outlook_get_message"`, look("outlook_query_emails_mmu3")), []string{"names outlook_get_message,"}},
		"its check, with no list":  {[]string{drafted("drf_1", mail)}, result(``, check("outlook_query_emails")), []string{"names outlook_query_emails,"}},
		"its check, by its name":   {[]string{drafted("drf_1", mail)}, result(``, check("outlook_query_emails_mmu3")), nil},
		"another draft's names":    {[]string{drafted("drf_1", mail), drafted("drf_2", `,"holds":[{"action":"outlook_query_emails","each_call":"runs"}]`)}, result(wrong, look("outlook_query_emails")), []string{"outlook_query_emails, outlook_get_message,"}},
		"a draft with no Card":     {[]string{drafted("drf_1", `,"holds":[]`)}, result(`"outlook_query_emails"`, look("outlook_query_emails")), []string{"names outlook_query_emails,", "has no Card"}},
		"KIFF didn't say":          {[]string{drafted("drf_1", ``)}, result(wrong, look("outlook_query_emails")), nil},
		"its answer isn't here":    {nil, result(wrong, look("outlook_query_emails")), nil},
		"an answer that isn't one": {[]string{"Not submitted: planque holds no grant."}, result(wrong, look("outlook_query_emails")), nil},
	} {
		ctx := tool.WithEarlier(show.WithApproved(t.Context(), func(d string) bool { return d == "drf_1" }), func(tl string) []string {
			if tl != "kiff_draft" {
				return nil
			}
			return c.said
		})
		r, err := show.New().Call(ctx, json.RawMessage(c.result))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(c.not) == 0 {
			if r.IsError || !r.Waits() {
				t.Errorf("%s: %+v; want it shown", name, r)
			}
			continue
		}
		if !r.IsError || r.Component != nil || r.Waits() {
			t.Errorf("%s: %+v; want it refused, and nothing drawn", name, r)
		}
		for _, w := range c.not {
			if !strings.Contains(r.Text, w) {
				t.Errorf("%s: %q; want it to say %q", name, r.Text, w)
			}
		}
		if !strings.Contains(name, "no Card") && !strings.Contains(r.Text, "outlook_query_emails_mmu3, outlook_get_message_mmu3") {
			t.Errorf("%s: %q; want the taf's own names in it", name, r.Text)
		}
	}
}
