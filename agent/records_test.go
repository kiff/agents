package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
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
