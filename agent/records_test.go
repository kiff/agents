package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
)

func same(s string) string { return s }

// payments is a list as an app gives it: n records, most of whose fields hold nothing.
func payments(n int) string {
	var rs []string
	for i := range n {
		rs = append(rs, fmt.Sprintf(`{"id":"pi_%03d","amount":%d,"canceled_at":null,"card":{"brand":"visa","network":null},"shipping":null,"tries":[null,1]}`, i, 100+i))
	}
	return `{"object":"list","has_more":true,"data":[` + strings.Join(rs, ",") + `],"tags":["a","b"]}`
}

// A list that's too long is read by whole records, and says how many came and where to go on.
func TestALongListIsReadByWholeRecords(t *testing.T) {
	got, ok := wholeRecords(payments(100), 2000, same)
	body, note, cut := strings.Cut(got, "\n…(")
	if !ok || !cut || len(body) > 2000 {
		t.Fatalf("%v, %d bytes: %s", ok, len(body), got)
	}
	var page struct {
		HasMore bool `json:"has_more"`
		Data    []struct {
			ID     string
			Amount int
		}
		Tags []string
	}
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatalf("not whole: %v\n%s", err, body)
	}
	n := len(page.Data)
	if n < 20 || page.Data[n-1].ID != fmt.Sprintf("pi_%03d", n-1) || page.Data[n-1].Amount != 99+n || !page.HasMore || len(page.Tags) != 2 {
		t.Errorf("%d records: %s", n, body)
	}
	for _, want := range []string{fmt.Sprintf("the first %d of \"data\", of the 100 that came", n), fmt.Sprintf("at most %d at a time", n), "starts after all 100"} {
		if !strings.Contains(note, want) {
			t.Errorf("not said: %q\n%s", want, note)
		}
	}
	// One more wouldn't have fitted.
	if more, _ := wholeRecords(payments(100), 2000+len(`,{"id":"pi_000","amount":100,"card":{"brand":"visa"},"tries":[null,1]}`), same); !strings.Contains(more, fmt.Sprintf("the first %d ", n+1)) {
		t.Errorf("a record that fits was left out: %d", n)
	}
}

// The empty fields go first: a list that fits without them is whole, and a null in a list keeps its place.
func TestFieldsWithNothingInThemGoFirst(t *testing.T) {
	long := payments(20)
	got, ok := wholeRecords(long, len(long)-400, same)
	body, note, _ := strings.Cut(got, "\n")
	if !ok || strings.Contains(body, `:null`) || !strings.Contains(body, `"tries":[null,1]`) || !strings.Contains(body, "pi_019") || strings.Contains(note, "first") || !strings.Contains(note, "left out") {
		t.Errorf("%v: %s", ok, got)
	}
}

// What the model reads is what has to fit: its dates are in it too.
func TestTheDatesCountInWhatFits(t *testing.T) {
	double := func(s string) string { return s + strings.Repeat(" ", len(s)) }
	plain, _ := wholeRecords(payments(100), 3000, same)
	dated, ok := wholeRecords(payments(100), 3000, double)
	if body, _, _ := strings.Cut(dated, "\n…("); !ok || len(body) > 3000 || strings.Count(dated, `"id"`) >= strings.Count(plain, `"id"`) {
		t.Errorf("%v: %d bytes", ok, len(body))
	}
}

// Anything that isn't a list of records is cut as it was.
func TestOtherLongAnswersAreCutAsBefore(t *testing.T) {
	for name, text := range map[string]string{
		"words":                        strings.Repeat("word ", 1000),
		"one long record":              `{"data":[{"text":"` + strings.Repeat("x", 5000) + `"},{"text":"b"}]}`,
		"no list":                      `{"text":"` + strings.Repeat("x", 5000) + `"}`,
		"JSON with something after it": payments(100) + " and more",
	} {
		if got, ok := wholeRecords(text, 2000, same); ok {
			t.Errorf("%s: %.80s", name, got)
		}
	}
	whole := `[{"a":1},{"a":2}]`
	if rs, _, first := longestList(json.RawMessage(whole)); len(rs) != 2 || string(first(1)) != `[{"a":1}]` {
		t.Errorf("a list by itself: %s", first(1))
	}
}

// Each list an app answers has its count beside it, and the app's own field that says there are more, whatever the app calls it.
// The rest of the answer is as it came.
func TestAListHasItsCountBesideIt(t *testing.T) {
	list := func(n int) string { return "[" + strings.TrimSuffix(strings.Repeat(`{"id":"m"},`, n), ",") + "]" }
	for name, c := range map[string]struct{ text, want string }{
		"no more":                 {`{"has_more":false,"data":` + list(17) + `}`, `{"has_more":false,"data":` + list(17) + `,"data (counted)":17}`},
		"more, by a flag":         {`{"data":` + list(2) + `,"has_more":true}`, `{"data":` + list(2) + `,"data (counted; more: has_more)":2,"has_more":true}`},
		"more, by a token":        {`{"data":{"messages":` + list(3) + `,"nextPageToken":"x"}}`, `{"data":{"messages":` + list(3) + `,"messages (counted; more: nextPageToken)":3,"nextPageToken":"x"}}`},
		"more, by a link":         {`{"@odata.nextLink":"https://a.example","value":` + list(2) + `}`, `{"@odata.nextLink":"https://a.example","value":` + list(2) + `,"value (counted; more: @odata.nextLink)":2}`},
		"more, in an object":      {`{"nodes":` + list(2) + `,"page":{"hasNextPage":true}}`, `{"nodes":` + list(2) + `,"nodes (counted; more: hasNextPage)":2,"page":{"hasNextPage":true}}`},
		"the last page":           {`{"messages":` + list(2) + `,"nextPageToken":""}`, `{"messages":` + list(2) + `,"messages (counted)":2,"nextPageToken":""}`},
		"two lists, one has more": {`{"a":{"rows":` + list(2) + `,"next_page":"x"},"b":{"rows":` + list(4) + `}}`, `{"a":{"rows":` + list(2) + `,"rows (counted; more: next_page)":2,"next_page":"x"},"b":{"rows":` + list(4) + `,"rows (counted)":4}}`},
		"more, asked for after":   {`{"results":` + list(2) + `,"paging":{"next":{"after":"40"}}}`, `{"results":` + list(2) + `,"results (counted; more: next)":2,"paging":{"next":{"after":"40"}}}`},
		"more, at an address":     {`{"next":"https://a.example/?page=2","results":` + list(2) + `}`, `{"next":"https://a.example/?page=2","results":` + list(2) + `,"results (counted; more: next)":2}`},
		// Named like it, and saying nothing of the page: a calendar's token for a later sync comes on the last one.
		"a later sync's token": {`{"nextSyncToken":"CPj","items":` + list(2) + `}`, `{"nextSyncToken":"CPj","items":` + list(2) + `,"items (counted)":2}`},
		"a link to read more":  {`{"moreInfo":"https://a.example","orders":` + list(2) + `}`, `{"moreInfo":"https://a.example","orders":` + list(2) + `,"orders (counted)":2}`},
		"a day named next":     {`{"next":"2027-01-14","visits":` + list(2) + `}`, `{"next":"2027-01-14","visits":` + list(2) + `,"visits (counted)":2}`},
		"an invoice's next try, its lines whole": {`{"next_payment_attempt":1793892934,"lines":{"data":` + list(2) + `,"has_more":false}}`,
			`{"next_payment_attempt":1793892934,"lines":{"data":` + list(2) + `,"data (counted)":2,"has_more":false}}`},
		"its own no beside a yes around it": {`{"has_more":true,"lines":{"data":` + list(2) + `,"has_more":false}}`,
			`{"has_more":true,"lines":{"data":` + list(2) + `,"data (counted)":2,"has_more":false}}`},
		"a yes around it, and nothing of its own": {`{"has_more":true,"page":{"data":` + list(2) + `}}`,
			`{"has_more":true,"page":{"data":` + list(2) + `,"data (counted; more: has_more)":2}}`},
		"one record":       {`{"data":[{"id":"m","parts":` + list(5) + `}]}`, ``},
		"no records":       {`{"tags":["a","b"],"data":[]}`, ``},
		"a list by itself": {list(3), ``},
		"words":            {`17 messages`, ``},
	} {
		if c.want == "" {
			c.want = c.text
		}
		got := countLists(c.text)
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, c.want)
		}
	}
}

// The count is no value a run read: what the person's data is told by stays what the app answered.
func TestACountIsNoRecordOfThePersons(t *testing.T) {
	text := `{"messages":[{"id":"QX77-1204"},{"id":"QX77-1205"}],"nextPageToken":"zz81"}`
	if got, want := resultValues(countLists(text)), append(resultValues(text), "2"); len(got) != len(want) {
		t.Errorf("%q, want %q", got, want)
	}
	r := recordsOf([]string{countLists(text)})
	for _, own := range []string{"counted-messages", "more-counted"} {
		if got := r.mark(own, nil); got != FromUnknown {
			t.Errorf("%s is %s", own, got)
		}
	}
}

type listTool struct {
	reads  bool
	vendor string
	answer tool.Result
}

func (l listTool) Spec() model.ToolSpec { return model.ToolSpec{Name: "list"} }
func (l listTool) Access() tool.Access {
	if l.reads {
		return tool.Read
	}
	return tool.Write
}
func (l listTool) Gateway() bool      { return l.vendor != "" }
func (l listTool) VendorTool() string { return l.vendor }
func (l listTool) Call(context.Context, json.RawMessage) (tool.Result, error) {
	return l.answer, nil
}

// Only what an app was asked to list is counted: no act's answer, whose status the run keeps, no page's links, no refusal, and
// nothing of the agent's own tools. A list that's cut says how many came all the same.
func TestOnlyAnAppsListIsCounted(t *testing.T) {
	answer := `{"status":"open","data":[{"id":"a"},{"id":"b"}]}`
	for name, c := range map[string]struct {
		tool    listTool
		counted bool
	}{
		"an app's list": {listTool{true, "GMAIL_FETCH_EMAILS", tool.Result{Text: answer}}, true},
		"an act":        {listTool{false, "STRIPE_CREATE_REFUND", tool.Result{Text: answer}}, false},
		"a page":        {listTool{true, "browse_read", tool.Result{Text: answer}}, false},
		"a refusal":     {listTool{true, "GMAIL_FETCH_EMAILS", tool.Result{Text: answer, IsError: true}}, false},
		"its own tool":  {listTool{true, "", tool.Result{Text: answer}}, false},
	} {
		got := call(context.Background(), c.tool, model.Block{Tool: "list", Input: json.RawMessage(`{}`)}, 1000).Text
		if strings.Contains(got, `"data (counted)":2`) != c.counted || !c.counted && got != answer {
			t.Errorf("%s: %s", name, got)
		}
	}
	long := call(context.Background(), listTool{true, "GMAIL_FETCH_EMAILS", tool.Result{Text: payments(100)}}, model.Block{Tool: "list", Input: json.RawMessage(`{}`)}, 2000).Text
	if !strings.Contains(long, `"data (counted; more: has_more)":100`) || !strings.Contains(long, "of the 100 that came") {
		t.Errorf("cut: %s", long)
	}
}
