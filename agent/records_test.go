package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strconv"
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
	if more, _ := wholeRecords(payments(100), 2000+len(`,{"id":"pi_000","amount":100}`), same); !strings.Contains(more, fmt.Sprintf("the first %d ", n+1)) {
		t.Errorf("a record that fits was left out: %d", n)
	}
}

// An answer that planque shortened on its way says itself where the app's own next page starts. What came here is a part of
// what the app sent, so the note of a second shortening says nothing of that page, and all the rest.
func TestAnAnswerShortenedBeforeSaysItsOwnNextPage(t *testing.T) {
	before := "The app's answer was too long. This holds the first 100 of the 600 records of \"data\" that came; its own next page starts after all 600."
	came := strings.Replace(payments(100), `{"object"`, `{"not_the_whole_answer":`+strconv.Quote(before)+`,"object"`, 1)
	came = strings.Replace(came, `"data":[`, `"data (the first 100 of 600)":[`, 1)
	got, ok := wholeRecords(came, 2000, same)
	body, note, cut := strings.Cut(got, "\n…(")
	if !ok || !cut || !strings.Contains(body, "starts after all 600") || strings.Contains(note, "next page") ||
		!strings.Contains(note, "of the 100 that came") || !strings.Contains(note, "start after the last one above") || !strings.Contains(note, "at a time.)") {
		t.Errorf("%v\n%s", ok, got)
	}
	// A field of the app's own that only stands somewhere, or one like it, is no word of planque's.
	for _, app := range []string{`{"object":"list","not_the_whole_answer":"x",`, `{"not_the_whole_answers":"x","object":"list",`} {
		theirs := strings.Replace(payments(100), `{"object":"list",`, app, 1)
		if got, _ := wholeRecords(theirs, 2000, same); !strings.Contains(got, "starts after all 100") {
			t.Errorf("%s: %s", app, got)
		}
	}
}

// merged is a record whole again: what its list said once, with its own.
func merged(shared, own map[string]any) map[string]any {
	out := maps.Clone(shared)
	for k, v := range own {
		in, both := shared[k].(map[string]any)
		if o, ok := v.(map[string]any); ok && both {
			v = merged(in, o)
		}
		out[k] = v
	}
	return out
}

// What every record has the same is said once, at any depth, and nothing is lost by it: each record can be written whole again.
func TestWhatEveryRecordHasTheSameIsSaidOnce(t *testing.T) {
	for name, c := range map[string]struct{ records, shared, rest string }{
		"two apps' shapes, a payment": {`[{"id":"a","currency":"eur","card":{"brand":"visa","checks":{"cvc":"pass"}}},{"id":"b","currency":"eur","card":{"brand":"amex","checks":{"cvc":"pass"}}}]`,
			`{"currency":"eur","card":{"checks":{"cvc":"pass"}}}`, `[{"id":"a","card":{"brand":"visa"}},{"id":"b","card":{"brand":"amex"}}]`},
		"and a ticket": {`[{"labels":["x","y"],"team":{"id":7,"name":"Ops"},"title":"One"},{"labels":["x","y"],"team":{"id":7,"name":"Ops"},"title":"Two"}]`,
			`{"labels":["x","y"],"team":{"id":7,"name":"Ops"}}`, `[{"title":"One"},{"title":"Two"}]`},
		"one that lacks it":              {`[{"a":1,"b":2},{"a":1}]`, `{"a":1}`, `[{"b":2},{}]`},
		"one with more in it":            {`[{"m":{"a":1}},{"m":{"a":1,"b":2}}]`, `{"m":{"a":1}}`, `[{},{"m":{"b":2}}]`},
		"one with an object of its kind": {`[{"i":1,"m":{}},{"i":1,"m":{"b":2}}]`, `{"i":1}`, `[{"m":{}},{"m":{"b":2}}]`},
		"a text beside a number":         {`[{"a":"1"},{"a":1}]`, ``, ``},
		"no field the same":              {`[{"a":1},{"a":2}]`, ``, ``},
		"a field named twice":            {`[{"a":1,"a":2},{"a":1,"a":2}]`, ``, ``},
		"not all objects":                {`[{"a":1},3]`, ``, ``},
	} {
		var records []json.RawMessage
		if err := json.Unmarshal([]byte(c.records), &records); err != nil {
			t.Fatal(err)
		}
		shared, rest := saidOnce(records)
		if c.shared == "" {
			if shared != nil || string(array(rest)) != c.records {
				t.Errorf("%s: %s apart from %s", name, shared, array(rest))
			}
			continue
		}
		if string(shared) != c.shared || string(array(rest)) != c.rest {
			t.Errorf("%s:\n got %s and %s\nwant %s and %s", name, shared, array(rest), c.shared, c.rest)
		}
		var of map[string]any
		var own, want []map[string]any
		if json.Unmarshal(shared, &of) != nil || json.Unmarshal(array(rest), &own) != nil || json.Unmarshal([]byte(c.records), &want) != nil {
			t.Fatalf("%s: not JSON", name)
		}
		for i := range own {
			if got := merged(of, own[i]); !reflect.DeepEqual(got, want[i]) {
				t.Errorf("%s: record %d is %v, was %v", name, i, got, want[i])
			}
		}
	}
}

// A list whose records are alike fits where it didn't, whole, and says what each record has; in a list by itself too. One
// record that differs is read as it is.
func TestAListOfLikeRecordsFits(t *testing.T) {
	list := func(odd int) string {
		var rs []string
		for i := range 50 {
			state := "succeeded"
			if i == odd {
				state = "failed"
			}
			rs = append(rs, fmt.Sprintf(`{"id":"pi_%03d","terms":"%s","state":"%s"}`, i, strings.Repeat("as agreed ", 10), state))
		}
		return "[" + strings.Join(rs, ",") + "]"
	}
	for name, c := range map[string]struct{ text, says string }{
		"in an answer": {`{"data":` + list(-1) + `,"has_more":false}`, `Every one of "data", of all 50 that came`},
		"by itself":    {list(-1), "Every one, of all 50 that came"},
	} {
		got, ok := wholeRecords(c.text, 2000, same)
		body, note, _ := strings.Cut(got, "\n")
		if !ok || len(got) > 2400 || !json.Valid([]byte(body)) || strings.Count(body, `"id"`) != 50 || strings.Contains(body, "agreed") ||
			!strings.Contains(note, c.says) || strings.Count(note, "as agreed") != 10 || !strings.Contains(note, `"state":"succeeded"`) || strings.Contains(note, "This is the first") {
			t.Errorf("%s: %v %s", name, ok, got)
		}
	}
	got, ok := wholeRecords(list(49), 1000, same)
	body, note, _ := strings.Cut(got, "\n…(")
	if !ok || !strings.Contains(body, `"state":"succeeded"`) || strings.Contains(note, `"state"`) || !strings.Contains(note, "as agreed") {
		t.Errorf("with one that failed: %v %s", ok, got)
	}
	if len(body)+strings.Count(note, "as agreed ")*10 > 1000 {
		t.Errorf("what's said once isn't counted in what fits: %d bytes", len(got))
	}
}

// What's said once is still a value that the run read.
func TestWhatIsSaidOnceIsARecordStill(t *testing.T) {
	text := `{"data":[{"id":"QX77-1204","to":"ana.lopez@school.example","n":1},{"id":"QX77-1205","to":"ana.lopez@school.example","n":2}]}`
	got, ok := wholeRecords(text, len(text)-20, same)
	if !ok || strings.Count(got, "ana.lopez") != 1 {
		t.Fatalf("%v: %s", ok, got)
	}
	for _, v := range []string{"ana.lopez@school.example", "QX77-1205"} {
		if mark := recordsOf([]string{got}).mark(v, nil); mark != FromRecords {
			t.Errorf("%s is %s", v, mark)
		}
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
	if rs, _, with := longestList(json.RawMessage(whole)); len(rs) != 2 || string(with(rs[:1])) != `[{"a":1}]` {
		t.Errorf("a list by itself: %s", with(rs[:1]))
	}
}

// Each list an app answers has its count beside it, and the rest of the answer is as it came: what an app says of more stands
// there in its own field, and the count says nothing of it.
func TestAListHasItsCountBesideIt(t *testing.T) {
	list := func(n int) string { return "[" + strings.TrimSuffix(strings.Repeat(`{"id":"m"},`, n), ",") + "]" }
	for name, c := range map[string]struct{ text, want string }{
		"a list":                 {`{"data":` + list(17) + `}`, `{"data":` + list(17) + `,"data (counted)":17}`},
		"one with more after it": {`{"data":{"messages":` + list(3) + `,"nextPageToken":"x"}}`, `{"data":{"messages":` + list(3) + `,"messages (counted)":3,"nextPageToken":"x"}}`},
		"two lists":              {`{"a":{"rows":` + list(2) + `},"b":{"rows":` + list(4) + `}}`, `{"a":{"rows":` + list(2) + `,"rows (counted)":2},"b":{"rows":` + list(4) + `,"rows (counted)":4}}`},
		"one record":             {`{"data":[{"id":"m","parts":` + list(5) + `}]}`, ``},
		"no records":             {`{"tags":["a","b"],"data":[]}`, ``},
		"a list by itself":       {list(3), ``},
		"words":                  {`17 messages`, ``},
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
	for _, own := range []string{"counted-messages", "messages-counted"} {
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
	if !strings.Contains(long, `"data (counted)":100`) || !strings.Contains(long, `"has_more":`) || !strings.Contains(long, "of the 100 that came") {
		t.Errorf("cut: %s", long)
	}
}
