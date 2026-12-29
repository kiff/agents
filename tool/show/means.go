package show

import (
	"encoding/json"
	"strings"
)

// What an answer that isn't a plain yes means, as the model reads it. Each says
// only what's true of its own card, whenever it's read: what else the job has
// connected or paid is another card's.
const (
	saidNo = "What comes next is theirs to say, and it isn't asked again unless they ask for it."

	meansDeclined        = "The owner said no to this approval: it set nothing up, gave nothing and paid nothing. " + saidNo
	meansDriveDeclined   = "The owner said no to this drive: nothing was done on their phone for it. " + saidNo
	meansNotNow          = "The owner isn't signing in now: nothing was connected by it, and they refused nothing else. " + saidNo
	meansNotTheirNo      = "This isn't the owner's no to it: the answer says what happened."
	meansApprovedAlready = "The owner approved it before, with that approval: this card asks nothing more of them."
)

// Means is what answer, given to a card of type typ, means: said by the tool
// that asked, so no skill has to explain it. "" where the answer says it all: a
// yes, a choice, the owner's own words, or what came of a result (Outcome).
func Means(typ string, answer json.RawMessage) string {
	var s string
	if json.Unmarshal(answer, &s) != nil {
		return ""
	}
	switch typ {
	case "approval":
		switch {
		case s == "declined":
			return meansDeclined
		case strings.HasPrefix(s, "already approved:"):
			return meansApprovedAlready
		case strings.HasPrefix(s, "failed:"):
			return meansNotTheirNo
		}
	case "sign_in":
		switch {
		case s == "not now":
			return meansNotNow
		case strings.HasPrefix(s, "failed:"):
			return meansNotTheirNo
		}
	case "drive":
		if s == "declined" {
			return meansDriveDeclined
		}
	}
	return ""
}

// FailedWhy is why an approval's or a sign-in's answer "failed: <why>" says it didn't go through, and "" for any other.
// It's for the run alone: an app writes it in whatever words it has (a server's refusal among them), so the line the
// person reads (Answered.Words) never carries it.
func FailedWhy(typ string, answer json.RawMessage) string {
	var s string
	if typ != "approval" && typ != "sign_in" || json.Unmarshal(answer, &s) != nil || !strings.HasPrefix(s, "failed:") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(s, "failed:"))
}

// WithMeans is result, an Answered as the run keeps it, as the model reads it
// for the card input: beside the answer, what it means (Means). It's for the
// model alone, so it's never in Answered, whose shape the services that read a
// run share.
func WithMeans(input, result json.RawMessage) string {
	var card struct {
		Type string `json:"type"`
	}
	var a Answered
	if json.Unmarshal(input, &card) != nil || json.Unmarshal(result, &a) != nil {
		return string(result)
	}
	means := Means(card.Type, a.Answer)
	if means == "" {
		return string(result)
	}
	text, err := json.Marshal(struct {
		Answered
		Means string `json:"means"`
	}{a, means})
	if err != nil {
		return string(result)
	}
	return string(text)
}
