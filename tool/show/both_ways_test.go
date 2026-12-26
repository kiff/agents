package show_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/tool/show"
)

// A question that asks whether tools ask their owner first names them and offers both ways, or it isn't shown: one way alone,
// beside a no, would leave its owner a choice they weren't given. The app is sent the question without what's for the chat's
// record alone.
func TestAQuestionAboutAskingOffersBothWays(t *testing.T) {
	const asks, runs = `{"value":"each","label":"Ask me at each page","each_call":"asks"}`, `{"value":"go","label":"By itself","each_call":"runs"}`
	card := func(more, options string) string {
		return `{"type":"questions","id":"q","text":"Pages","questions":[{"id":"pages","text":"Pages?"` + more + `,"options":[` + options + `]}]}`
	}
	const names = `,"tools":["browse_open"]`
	for name, c := range map[string]struct{ card, refused string }{
		"both ways":                    {card(names, asks+","+runs), ""},
		"about something else":         {card("", `{"value":"a","label":"A"},{"value":"b","label":"B"}`), ""},
		"one way, and a no":            {card(names, asks+`,{"value":"no","label":"Don't set it up"}`), "each of its options says each_call"},
		"one way twice":                {card(names, asks+`,{"value":"all","label":"At every step","each_call":"asks"}`), "it offers both ways"},
		"both ways, several at a time": {card(names+`,"multi":true`, asks+","+runs), "takes one answer"},
		"no tool named":                {card("", asks+","+runs), "only where the question names its tools"},
		"a confirm's option":           {`{"type":"confirm","id":"c","text":"Pages?","options":[` + asks + "," + runs + `]}`, "a confirm's options take no each_call"},
	} {
		r, err := show.Tool{}.Call(context.Background(), json.RawMessage(c.card))
		if err != nil || r.IsError != (c.refused != "") || !strings.Contains(r.Text, c.refused) {
			t.Errorf("%s: %+v %v", name, r, err)
		}
		if out := string(r.Component); c.refused == "" && (out == "" || strings.Contains(out, "each_call") || strings.Contains(out, "tools")) {
			t.Errorf("%s: the app is sent %s", name, out)
		}
	}
}
