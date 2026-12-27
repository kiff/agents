package show

import (
	"encoding/json"
	"strings"
	"testing"
)

// A taf's hour is its timetable's. Said in the job's words too, it stood there still after the timetable had moved: one screen
// said eight and nine. Each field that holds words of the job says so, and the one that holds the hour says it's enough.
func TestTheJobsWordsSayNothingOfWhen(t *testing.T) {
	var in struct {
		Properties struct {
			Taf struct {
				Properties map[string]struct {
					Description string `json:"description"`
				} `json:"properties"`
			} `json:"taf"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(New().Spec().InputSchema, &in); err != nil {
		t.Fatal(err)
	}
	for field, says := range map[string]string{
		"kickoff":      "Never when it runs, nor from what day: cron or once alone says that, and every screen reads it there. A day that the work itself is about stays",
		"instructions": "nothing of when it runs",
		"how":          "They say nothing of when it runs: an hour that older ones name goes at this change",
		"summary":      "what the taf does, never when,",
		"cron":         "one that changes when it works and nothing else says it here alone",
	} {
		if got := in.Properties.Taf.Properties[field].Description; !strings.Contains(got, says) {
			t.Errorf("taf.%s doesn't say %q: %q", field, says, got)
		}
	}
}

// Instructions guide a taf, and only its Card stops it: said to whoever writes a version, where it says what a version takes, and
// where its answer's card is said.
func TestAVersionSaysThatOnlyTheCardStopsATaf(t *testing.T) {
	for _, says := range []string{
		"Instructions guide a taf, and only its Card stops it: where they want it to stop doing something that its Card lets it do, that goes off its Card with this same version",
		"Less is always theirs to have, with nothing to ask them",
		"with card, what its Card still lets it do",
	} {
		if got := New().Spec().Description; !strings.Contains(got, says) {
			t.Errorf("a version doesn't say %q", says)
		}
	}
}
