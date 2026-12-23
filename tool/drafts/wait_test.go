package drafts

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/cloud/contract"
)

// How long a held call waits for its owner is a term of the Card (hold_expiry). The tool says it's there, and what it's for,
// in no figure of its own: which waits KIFF takes, and what it gives when none is said, are KIFF's to say. What the job
// needs goes to KIFF as written, and nothing is sent when nothing was said.
func TestTheDraftsToolTakesHowLongAQuestionWaits(t *testing.T) {
	d := cardsDescription(t)
	i := strings.Index(d, "hold_expiry?: ")
	if i < 0 {
		t.Fatal("the drafts tool doesn't say a Card can hold how long a question waits")
	}
	said, _, _ := strings.Cut(d[i:], "}. ")
	for _, w := range []string{"where this job needs another wait than KIFF's own", "KIFF writes its own on a new Card", "a changed Card keeps the one it has"} {
		if !strings.Contains(said, w) {
			t.Errorf("the drafts tool doesn't say %q", w)
		}
	}
	for _, w := range []string{"minute", "a day", "24h", "7 days"} {
		if strings.Contains(said, w) {
			t.Errorf("the drafts tool gives KIFF's figure itself: %q", w)
		}
	}
	for wait, sent := range map[string]string{"8h": `"hold_expiry":"8h"`, "": ""} {
		raw, _ := json.Marshal([]contract.Card{{ID: "dates", Subject: "agt", Domain: "gateway", Grants: []contract.CardGrant{{Action: "add_event"}}, OnExceed: "owner", HoldExpiry: wait}})
		cards, why := cardsOf(raw)
		if why != "" {
			t.Fatalf("%q refused: %s", wait, why)
		}
		out, _ := json.Marshal(cards)
		if sent != "" && !strings.Contains(string(out), sent) || sent == "" && strings.Contains(string(out), "hold_expiry") {
			t.Errorf("a wait of %q is sent as %s", wait, out)
		}
	}
}
