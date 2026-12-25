package schedule

import (
	"fmt"
	"strings"
	"testing"
)

// What an answer holds is its fields and their kinds, with no value in it, and what isn't named is said to be there.
func TestAnAnswerIsSaidByItsFields(t *testing.T) {
	for _, c := range []struct{ name, answer, want string }{
		{"a list with no time in it", `{"object":"list","has_more":false,"data":[{"id":"ch_1","amount":1200},{"id":"ch_2","amount":900,"receipt_email":"ana@example.com"}]}`,
			`the answer: data (list), has_more (yes or no), object (text); data[]: amount (number), id (text), receipt_email (text, not in all)`},
		{"times, by their form and by their field's name", `[{"created":1766600000,"count":1766600000,"start":"2026-12-05T14:00:00Z","end":null}]`,
			`the answer[]: count (number), created (time), end (empty), start (time)`},
		{"a field that is empty in some", `{"data":[{"paid_at":null},{"paid_at":"2026-12-05T14:00:00Z"},{"paid_at":"  "}]}`,
			`the answer: data (list); data[]: paid_at (empty or time)`},
		{"what's under an item", `{"data":[{"billing_details":{"email":"ana@example.com"}}]}`,
			`the answer: data (list); data[]: billing_details (object); data[].billing_details: email (text)`},
		{"an empty list", `{"data":[]}`, `the answer: data (list); data: an empty list, so what an item has isn't known`},
		{"no list at all", `[]`, `the answer: an empty list, so what an item has isn't known`},
		{"a list of values", `{"names":["Ana","Luis"]}`, `the answer: names (list); names[]: text`},
		{"an object with nothing in it", `{"data":[{}]}`, `the answer: data (list); data[]: no fields`},
		{"keys that may be somebody's", `{"totals":{"ana@example.com":3}}`,
			`the answer: totals (object); totals: fields whose names may be somebody's data, so they aren't named`},
		{"keys by a customer's id", `{"totals":{"cus_9f81a2":3}}`,
			`the answer: totals (object); totals: fields whose names may be somebody's data, so they aren't named`},
		{"keys with nothing but lists under them", `{"by":{"Ana":[1],"Luis":[2]}}`,
			`the answer: by (object); by: fields whose names may be somebody's data, so they aren't named`},
		{"names with a digit or an @", `{"line1":"x","@odata.etag":"y"}`, `the answer: @odata.etag (text), line1 (text)`},
		{"past the depth", `{"a":{"b":{"c":{"d":{"e":1}}}}}`,
			`the answer: a (object); a: b (object); a.b: c (object); a.b.c: d (object); and more that isn't named here`},
		{"words", "the app's own words", `text, whose fields can't be named`},
	} {
		if got := holds(c.answer); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

// Past its room it names the fields that fit and says that there's more, so that nobody takes a field that wasn't named for
// one that isn't there.
func TestAnAnswerTooWideSaysThereIsMore(t *testing.T) {
	var fields []string
	for i := range 200 {
		fields = append(fields, fmt.Sprintf(`"%s_field":1`, strings.Repeat(string(rune('a'+i%26)), 1+i/26)))
	}
	got := holds(`{"data":[{` + strings.Join(fields, ",") + `,"zz":{"under":1}}]}`)
	if !strings.HasPrefix(got, "the answer: data (list); data[]: a_field (number), aa_field (number), ") ||
		!strings.HasSuffix(got, "_field (number); and more that isn't named here") || len(got) > holdsRoom+40 || strings.Contains(got, "under") {
		t.Errorf("a wide answer, %d bytes: %s", len(got), got)
	}
}
