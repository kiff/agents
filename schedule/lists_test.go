package schedule

import (
	"errors"
	"strings"
	"testing"
)

// A check that names the wrong list, in an answer that has more than one or none, says where the answer's lists are, as key
// paths only, so whoever drafted it fixes it without reading the answer
// (Outlook's list is "value", 5 Dec 2026). Never a value.
func TestAMisfitCheckNamesWhereTheListsAre(t *testing.T) {
	outlook := `{"@odata.context":"https://graph.example/$metadata#messages","@odata.nextLink":"https://graph.example/next",` +
		`"value":[{"id":"AAMk1","subject":"Refund for ana@example.com","receivedDateTime":"2026-12-05T14:00:00Z"}]}`
	cases := []struct {
		items, result, want string
		reason              CheckReason
	}{
		{"emails", strings.Replace(outlook, `"value"`, `"sent":[{"id":"AAMk1"}],"value"`, 1), `has no list at "emails"; its lists are at "sent", "value"`, ReasonNotAList},
		{"data.items", strings.Replace(outlook, `"value"`, `"sent":[{"id":"AAMk1"}],"value"`, 1), `has no "data.items"; its lists are at "sent", "value"`, ReasonNoItems},
		// One list: it's the one, and what it lacks is said, both faults at once.
		{"emails", outlook, `the check's items have no "created" field; those that hold a time are "receivedDateTime"`, ReasonNoCursor},
		{"value.items", `{"meta":{"page":1},"result":{"rows":[{"id":1}],"total":1}}`, `the check's items have no "created" field`, ReasonNoCursor},
		// Two lists and nothing else may be lists by name: the object is named, its keys aren't.
		{"value.items", `{"meta":{"page":1},"result":{"rows":[{"id":1}],"tags":[{"name":"a"}]}}`, `has no "value.items"; its lists are at "result"`, ReasonNoItems},
		{"data", `{"data":"Order 1042 for ana@example.com","count":3}`, `has no list at "data"; the answer holds no list`, ReasonNotAList},
		{"data", `{"data":{"x":1}}`, `has no list at "data"; the answer holds no list`, ReasonNotAList},
	}
	for _, c := range cases {
		_, _, _, _, err := Check{Tool: "t", Items: c.items, Cursor: "created"}.batch("", c.result, "")
		var ce *CheckError
		if !errors.As(err, &ce) || ce.Reason != c.reason {
			t.Fatalf("%s: err %v, want %s", c.items, err, c.reason)
		}
		if !strings.HasSuffix(err.Error(), c.want) {
			t.Fatalf("%s: %q, want it to end %q", c.items, err.Error(), c.want)
		}
		for _, value := range []string{"ana@example.com", "AAMk1", "Refund", "graph.example", "1042", "2026-12-05"} {
			if strings.Contains(err.Error(), value) {
				t.Fatalf("%s: %q carries a value from the answer (%s)", c.items, err.Error(), value)
			}
		}
	}
	if got := listsAt([]any{1}); got != `the answer itself is the list (items "")` {
		t.Fatalf("a bare list: %q", got)
	}
}

// A key that doesn't read as a field name may be data (a person's name, a phone
// number, an id): it is never said. An object keyed by data is named itself, and
// nothing under it is.
func TestListsAtNamesAMapKeyedByDataByItsOwnKey(t *testing.T) {
	result := `{"by_customer":{"Ana Lopez":[{"x":1}],"+33612345678":[1],"AAMk1":[{"x":2}],"cus_Q1w2e3":[3]},` +
		`"Ana Lopez":[1],"meta":{"page_items":[1]}}`
	_, _, _, _, err := Check{Tool: "t", Items: "data.items", Cursor: "id"}.batch("", result, "")
	var ce *CheckError
	if !errors.As(err, &ce) || ce.Reason != ReasonNoItems {
		t.Fatalf("err %v, want %s", err, ReasonNoItems)
	}
	if want := `its lists are at "by_customer", "meta.page_items"`; !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("%q, want it to end %q", err.Error(), want)
	}
	for _, key := range []string{"Ana", "Lopez", "+33612345678", "33612345678", "AAMk1", "cus_Q1w2e3", "Q1w2e3"} {
		if strings.Contains(err.Error(), key) {
			t.Fatalf("%q says a key that may be data (%s)", err.Error(), key)
		}
	}
}

// One-word keys may be names: an object of two or more lists and nothing else
// is named by its own key, and none of its keys is said.
func TestListsAtNeverSaysTheKeysOfAMapOfLists(t *testing.T) {
	_, _, _, _, err := Check{Tool: "t", Items: "data.items", Cursor: "id"}.batch("", `{"by":{"Ana":[1],"Lopez":[2]},"meta":{"next":"x"}}`, "")
	var ce *CheckError
	if !errors.As(err, &ce) || ce.Reason != ReasonNoItems {
		t.Fatalf("err %v, want %s", err, ReasonNoItems)
	}
	if want := `its lists are at "by"`; !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("%q, want it to end %q", err.Error(), want)
	}
	for _, key := range []string{"Ana", "Lopez"} {
		if strings.Contains(err.Error(), key) {
			t.Fatalf("%q says a key that may be data (%s)", err.Error(), key)
		}
	}
	// A single list under a field, or a list beside other fields, keeps its path.
	if got := listsAt(map[string]any{"data": map[string]any{"items": []any{}, "total": 3.0}}); got != `its lists are at "data.items"` {
		t.Fatalf("got %q", got)
	}
}

// The limit that stays, said so a later change sees it: a list at the answer's
// top level is named by its key when the key reads as a field name, since a
// one-word name there can't be told from a field.
func TestListsAtNamesATopLevelOneWordKey(t *testing.T) {
	got := listsAt(map[string]any{"by": map[string]any{"Ana": []any{1.0}, "Lopez": []any{2.0}}, "Carolina": []any{1.0}})
	if got != `its lists are at "Carolina", "by"` {
		t.Fatalf("got %q", got)
	}
}

// Where a check's list is was guessed before anybody saw an answer. When the answer has one list the check can read, that's
// the one, wherever it is; when it could be more than one, none is picked.
func TestACheckFindsTheOneListItCanRead(t *testing.T) {
	const mail = `{"id":"AAMk1","subject":"School trip","receivedDateTime":"2026-12-05T14:00:00Z","attachments":[{"id":"a","receivedDateTime":"2026-12-05T14:00:00Z"}]}`
	for name, c := range map[string]struct {
		items, result string
		n             int
		reason        CheckReason
	}{
		"guessed another name":           {items: "emails", result: `{"value":[` + mail + `]}`, n: 1},
		"Outlook's own answer":           {items: "emails", result: `{"@odata.context":"https://graph.example/$metadata#messages","value":[` + mail + `]}`, n: 1},
		"lists by customer":              {items: "emails", result: `{"Ana Lopez":[` + mail + `],"Bo Smith":[` + mail + `]}`, reason: ReasonNotAList},
		"guessed a path that isn't":      {items: "data.items", result: `{"data":{"response_data":{"value":[` + mail + `]}},"successful":true}`, n: 1},
		"the answer itself is the list":  {items: "value", result: `[` + mail + `]`, n: 1},
		"another list beside it":         {items: "emails", result: `{"value":[` + mail + `],"warnings":[{"code":"slow"}],"next":"p2"}`, n: 1},
		"nothing there today":            {items: "emails", result: `{"value":[],"total":0}`},
		"two lists it could read":        {items: "emails", result: `{"inbox":[` + mail + `],"sent":[` + mail + `],"page":1}`, reason: ReasonNotAList},
		"two empty lists":                {items: "emails", result: `{"inbox":[],"warnings":[],"page":1}`, reason: ReasonNotAList},
		"the one it names, among others": {items: "sent", result: `{"inbox":[` + mail + `],"sent":[],"page":1}`},
	} {
		_, next, n, _, err := Check{Tool: "t", Items: c.items, Cursor: "receivedDateTime", First: FirstAll}.batch("Work.", c.result, "")
		var ce *CheckError
		if c.reason != "" {
			if !errors.As(err, &ce) || ce.Reason != c.reason {
				t.Errorf("%s: %v, want %s", name, err, c.reason)
			}
			continue
		}
		if err != nil || n != c.n || next.Items != c.items {
			t.Errorf("%s: %d items, items %q, %v; want %d", name, n, next.Items, err, c.n)
		}
	}
	// A wrong cursor names the fields that hold a time, and no value.
	_, _, _, _, err := Check{Tool: "t", Items: "value", Cursor: "created", First: FirstAll}.batch("Work.", `{"value":[`+mail+`]}`, "")
	if err == nil || !strings.HasSuffix(err.Error(), `no "created" field; those that hold a time are "receivedDateTime"`) || strings.Contains(err.Error(), "2026") {
		t.Errorf("a wrong cursor: %v", err)
	}
}
