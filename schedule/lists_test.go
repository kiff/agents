package schedule

import (
	"errors"
	"strings"
	"testing"
)

// A check that names the wrong list says where the answer's lists are, as key
// paths only, so whoever drafted it fixes it without reading the answer
// (Outlook's list is "value", 5 Dec 2026). Never a value.
func TestAMisfitCheckNamesWhereTheListsAre(t *testing.T) {
	outlook := `{"@odata.context":"https://graph.example/$metadata#messages","@odata.nextLink":"https://graph.example/next",` +
		`"value":[{"id":"AAMk1","subject":"Refund for ana@example.com","receivedDateTime":"2026-12-05T14:00:00Z"}]}`
	cases := []struct {
		items, result, want string
		reason              CheckReason
	}{
		{"emails", outlook, `has no list at "emails"; its lists are at "value"`, ReasonNotAList},
		{"data.items", outlook, `has no "data.items"; its lists are at "value"`, ReasonNoItems},
		{"value.items", `{"meta":{"page":1},"result":{"rows":[{"id":1}],"tags":["a"]}}`, `has no "value.items"; its lists are at "result.rows", "result.tags"`, ReasonNoItems},
		{"data", `{"data":"Order 1042 for ana@example.com","count":3}`, `has no list at "data"; the answer holds no list`, ReasonNotAList},
		{"data", `{"data":{"x":1}}`, `has no list at "data"; the answer holds no list`, ReasonNotAList},
	}
	for _, c := range cases {
		_, _, _, _, err := Check{Tool: "t", Items: c.items, Cursor: "id"}.batch("", c.result)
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
