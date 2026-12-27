package show

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Answerable are the types that wait for an answer: showing one, the run
// waits for it (tool.StateAwaiting), and it comes back as the call's result,
// never as text in the chat. The others are shown and the run goes on. The
// owner answers each of them but a result, which the service that hands the
// owner over answers with what came of it (AnsweredBy).
var Answerable = []string{"confirm", "questions", "approval", "sign_in", "result", "drive", AskOwner}

// ByService are the types a service answers in the owner's place, naming
// itself (Answered.AnsweredBy); the owner answers the others.
var ByService = []string{"result"}

// Outcome is a result's answer: what came of handing the owner over. Exactly
// one is set: TafID, the new taf's id; Version, the improved taf's new
// version; or Failed, why neither was made.
type Outcome struct {
	TafID   string `json:"taf_id,omitempty"`
	Version int    `json:"version,omitempty"`
	Failed  string `json:"failed,omitempty"`
	// Check, beside TafID, is why the new taf's first check couldn't read
	// its work: the taf is set up, but it finds no work until its check is
	// fixed. Said in the same answer, so the run never calls the taf working.
	Check string `json:"check,omitempty"`
	// Look, beside TafID, is what the app's answer to the new taf's first look holds, by its fields' names, for the run to
	// hold against the job before it calls the taf ready. The run reads it in the answer; the owner's words don't have it.
	Look string `json:"look,omitempty"`
	// FirstRun, beside TafID, is what became of the run its owner approved for as soon as it was set up (AtSetup): that it's at
	// work and its end will come, that there was nothing to work on, or why it didn't start. The run reads it before it tells
	// them anything of that run.
	FirstRun string `json:"first_run,omitempty"`
	// Hours, beside Version, is the line the version's card says of when the taf works once it's installed: its new hours, or
	// that they stay. The run reads it before it writes to the person.
	Hours string `json:"hours,omitempty"`
}

// MaxOwn bounds the owner's own words in an answer.
const MaxOwn = 2000

// Answered is a card's answer as the run reads it, the show call's result:
// Answer as the app sent it, checked against the card, and Words, the owner's
// choice as the card showed it. Wrote is set instead when the owner wrote a
// message rather than answer the card: Answer is then null.
type Answered struct {
	Answer json.RawMessage `json:"answer"`
	Words  string          `json:"words"`
	Wrote  string          `json:"wrote,omitempty"`
	// AnsweredBy names the service that answered in the owner's place (a
	// result, ByService); empty when the owner answered.
	AnsweredBy string `json:"answered_by,omitempty"`
	// Plan, on a result, is which steps of the plan the owner still sees aren't finished (Unfinished), so the run's closing
	// message doesn't stand beside a plan that says otherwise.
	Plan string `json:"plan,omitempty"`
	// Card, on a result that changed what a taf is told and not its Card, is what that Card still lets it do (StillAllows).
	Card string `json:"card,omitempty"`
}

// maxCard bounds KIFF's words for a Card in an answer.
const maxCard = 6000

// ToldAlone is the agent in KIFF of the taf whose new version, by its result's answer a, changes what the taf is told and
// leaves its Card as it is; "" for any other card and any other answer.
func ToldAlone(c Component, a Answered) string {
	var o Outcome
	if c.Type != "result" || c.Taf == nil || c.Taf.Improves == "" || c.Taf.Draft != "" || c.Taf.Notes == "" && c.Taf.How == "" ||
		json.Unmarshal(a.Answer, &o) != nil || o.Version == 0 {
		return ""
	}
	return c.Taf.Agent
}

// StillAllows is what the run hears of agent's Card after a version that changed its instructions alone: KIFF's own words for
// it, or, where says is empty, that it wasn't read and how to.
func StillAllows(agent, says string) string {
	if says == "" {
		return "this version leaves the taf's Card as it is, and it couldn't be read just now: kiff_card {agent: \"" + agent + "\"} says what it still lets the taf do, whatever its instructions say."
	}
	if r := []rune(says); len(r) > maxCard {
		says = string(r[:maxCard]) + "… (cut: kiff_card says the rest)"
	}
	return "this version leaves the taf's Card as it is, and whatever its instructions say, the Card still lets it do all of this. " +
		"If they asked it to stop any of it, it hasn't stopped: submit its rules without that, and show the result again with the draft.\n" + says
}

// Unfinished says which steps of the plan in component, a steps card as it was shown, are pending or active still, with
// what to do about it; "" when none is, or when component is no plan.
func Unfinished(component json.RawMessage) string {
	var c Component
	if json.Unmarshal(component, &c) != nil || c.Type != "steps" {
		return ""
	}
	var open []string
	for _, s := range c.Steps {
		if s.Status == "pending" || s.Status == "active" {
			open = append(open, fmt.Sprintf("%q is %s", s.Label, s.Status))
		}
	}
	if len(open) == 0 {
		return ""
	}
	return "the owner still sees your plan (steps " + c.ID + ") with steps that aren't finished: " + strings.Join(open, ", ") +
		". Show it again, under the same id, with each step as it stands now, before your closing message."
}

// QuestionAnswer is one question's answer on a questions card: one of its
// options' values, several on a multi question, or the owner's own words.
type QuestionAnswer struct {
	Value  *string  `json:"value,omitempty"`
	Values []string `json:"values,omitempty"`
	Own    *string  `json:"own,omitempty"`
}

// Answer checks answer against c, the card it answers, and returns it as the
// run reads it. Each type takes its own answer:
//   - confirm: one of the options' values, as a string;
//   - questions: {"<question>": {"value": …} | {"values": […]} | {"own": "…"}},
//     every question answered, a value only among its options;
//   - approval: "approved", "declined", "already approved: <why>" (nothing
//     was signed now: the connection and its Card were approved before, with
//     their own signature), or "failed: <why>" (the phone's approval didn't
//     go through);
//   - sign_in: "signed in", "not now", or "failed: <why>";
//   - result: an Outcome, {"taf_id": …, "check"?: "<why its first check couldn't read>", "look"?: "<what its first look's answer holds>",
//     "first_run"?: "<what became of the run its owner approved for as soon as it was set up>"} | {"version": n} |
//     {"failed": "<why>"};
//   - drive: "approved: the drive is on" (the person approved it with the
//     approval key, which tafs cloud checked before answering) or "declined".
func Answer(c Component, answer json.RawMessage) (Answered, error) {
	if !slices.Contains(Answerable, c.Type) {
		return Answered{}, fmt.Errorf("a %s isn't answered", c.Type)
	}
	switch c.Type {
	case "questions":
		return answerQuestions(c, answer)
	case AskOwner:
		return answerAskOwner(c, answer)
	case "result":
		return answerResult(c, answer)
	}
	var s string
	if err := json.Unmarshal(answer, &s); err != nil {
		return Answered{}, fmt.Errorf("a %s's answer is a string", c.Type)
	}
	failed := func(word string) (Answered, error) {
		why := strings.TrimSpace(strings.TrimPrefix(s, "failed:"))
		if why == "" || utf8.RuneCountInString(why) > MaxOwn {
			return Answered{}, errors.New(`"failed: " is followed by why, at most 2000 characters`)
		}
		return Answered{Answer: answer, Words: word + " · it didn't go through: " + why}, nil
	}
	already := func() (Answered, error) {
		why := strings.TrimSpace(strings.TrimPrefix(s, "already approved:"))
		if why == "" || utf8.RuneCountInString(why) > MaxOwn {
			return Answered{}, errors.New(`"already approved: " is followed by why, at most 2000 characters`)
		}
		return Answered{Answer: answer, Words: "Already approved"}, nil
	}
	switch c.Type {
	case "confirm":
		i := slices.IndexFunc(c.Options, func(o Option) bool { return o.Value == s })
		if i < 0 {
			return Answered{}, fmt.Errorf("%q isn't one of the card's options", s)
		}
		return Answered{Answer: answer, Words: c.Options[i].Label}, nil
	case "drive":
		switch s {
		case "approved: the drive is on":
			return Answered{Answer: answer, Words: "Approved"}, nil
		case "declined":
			return Answered{Answer: answer, Words: "Not now"}, nil
		}
		return Answered{}, errors.New(`a drive's answer is "approved: the drive is on" or "declined"`)
	case "approval":
		switch {
		case s == "approved":
			return Answered{Answer: answer, Words: "Approved"}, nil
		case s == "declined":
			return Answered{Answer: answer, Words: "Declined"}, nil
		case strings.HasPrefix(s, "already approved:"):
			return already()
		case strings.HasPrefix(s, "failed:"):
			return failed("Approve")
		}
		return Answered{}, errors.New(`an approval's answer is "approved", "declined", "already approved: <why>" or "failed: <why>"`)
	default: // sign_in
		switch {
		case s == "signed in":
			return Answered{Answer: answer, Words: "Signed in"}, nil
		case s == "not now":
			return Answered{Answer: answer, Words: cmpOr(c.No, "Not now")}, nil
		case strings.HasPrefix(s, "failed:"):
			return failed("Sign in")
		}
		return Answered{}, errors.New(`a sign_in's answer is "signed in", "not now" or "failed: <why>"`)
	}
}

func answerResult(c Component, answer json.RawMessage) (Answered, error) {
	var o Outcome
	dec := json.NewDecoder(bytes.NewReader(answer))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		return Answered{}, errors.New(`a result's answer is {"taf_id": "…"} (with "check": "<why>" when its first check couldn't read, "look": "<what its first look's answer holds>", and "first_run": "<what became of its run as soon as it was set up>"), {"version": n} (with "hours": "<when it works once installed>") or {"failed": "<why>"}`)
	}
	set := 0
	for _, b := range []bool{o.TafID != "", o.Version != 0, o.Failed != ""} {
		if b {
			set++
		}
	}
	check, look, firstRun, hours := strings.TrimSpace(o.Check), strings.TrimSpace(o.Look), strings.TrimSpace(o.FirstRun), strings.TrimSpace(o.Hours)
	switch {
	case set != 1:
		return Answered{}, errors.New(`a result's answer sets exactly one of taf_id, version and failed`)
	case o.Check != "" && o.TafID == "":
		return Answered{}, errors.New("check goes only with taf_id: why a new taf's first check couldn't read")
	case o.Check != "" && (check == "" || utf8.RuneCountInString(check) > MaxOwn):
		return Answered{}, errors.New("check says why, at most 2000 characters")
	case o.Look != "" && o.TafID == "":
		return Answered{}, errors.New("look goes only with taf_id: what the answer to a new taf's first look holds")
	case o.Look != "" && (look == "" || utf8.RuneCountInString(look) > MaxOwn):
		return Answered{}, errors.New("look says what the answer holds, at most 2000 characters")
	case o.FirstRun != "" && o.TafID == "":
		return Answered{}, errors.New("first_run goes only with taf_id: what became of a new taf's run as soon as it was set up")
	case o.FirstRun != "" && (firstRun == "" || utf8.RuneCountInString(firstRun) > MaxOwn):
		return Answered{}, errors.New("first_run says what became of it, at most 2000 characters")
	case o.Hours != "" && o.Version == 0:
		return Answered{}, errors.New("hours goes only with version: when the taf works once that version is installed")
	case o.Hours != "" && (hours == "" || utf8.RuneCountInString(hours) > MaxOwn):
		return Answered{}, errors.New("hours says when it works, at most 2000 characters")
	case o.TafID != "":
		if c.Taf.Improves != "" {
			return Answered{}, errors.New("this result improves a taf: its answer is {version} or {failed}")
		}
		if !refPattern.MatchString(o.TafID) {
			return Answered{}, errors.New("taf_id is the new taf's tafs id")
		}
		if check != "" {
			return Answered{Answer: answer, Words: c.Taf.Name + " is set up, but its first check couldn't read its work: " + check}, nil
		}
		return Answered{Answer: answer, Words: c.Taf.Name + " is set up"}, nil
	case o.Version != 0:
		if c.Taf.Improves == "" {
			return Answered{}, errors.New("this result sets up a new taf: its answer is {taf_id} or {failed}")
		}
		if o.Version < 1 {
			return Answered{}, errors.New("version is the taf's new version, from 1")
		}
		return Answered{Answer: answer, Words: fmt.Sprintf("Version %d of %s is ready to try", o.Version, c.Taf.Name)}, nil
	}
	why := strings.TrimSpace(o.Failed)
	if why == "" || utf8.RuneCountInString(why) > MaxOwn {
		return Answered{}, errors.New("failed says why, at most 2000 characters")
	}
	return Answered{Answer: answer, Words: "It didn't go through: " + why}, nil
}

func answerQuestions(c Component, answer json.RawMessage) (Answered, error) {
	var answers map[string]QuestionAnswer
	if err := json.Unmarshal(answer, &answers); err != nil || answers == nil {
		return Answered{}, errors.New(`a questions card's answer is {"<question>": {"value": …} | {"values": […]} | {"own": "…"}}`)
	}
	for id := range answers {
		if !slices.ContainsFunc(c.Questions, func(q Question) bool { return q.ID == id }) {
			return Answered{}, fmt.Errorf("the card has no question %q", id)
		}
	}
	var words []string
	for _, q := range c.Questions {
		a, ok := answers[q.ID]
		if !ok {
			return Answered{}, fmt.Errorf("question %q isn't answered", q.ID)
		}
		label := func(v string) (string, error) {
			i := slices.IndexFunc(q.Options, func(o Option) bool { return o.Value == v })
			if i < 0 {
				return "", fmt.Errorf("%q isn't one of question %q's options", v, q.ID)
			}
			return q.Options[i].Label, nil
		}
		set := 0
		for _, b := range []bool{a.Value != nil, a.Values != nil, a.Own != nil} {
			if b {
				set++
			}
		}
		if set != 1 {
			return Answered{}, fmt.Errorf("question %q takes one of value, values or own", q.ID)
		}
		switch {
		case a.Value != nil:
			l, err := label(*a.Value)
			if err != nil {
				return Answered{}, err
			}
			words = append(words, l)
		case a.Values != nil:
			if !q.Multi || len(a.Values) == 0 {
				return Answered{}, fmt.Errorf("question %q takes values only when it's multi, and at least one", q.ID)
			}
			var ls []string
			for _, v := range a.Values {
				l, err := label(v)
				if err != nil {
					return Answered{}, err
				}
				ls = append(ls, l)
			}
			words = append(words, strings.Join(ls, ", "))
		default:
			own := strings.TrimSpace(*a.Own)
			if own == "" || utf8.RuneCountInString(own) > MaxOwn {
				return Answered{}, fmt.Errorf("question %q's own words are 1 to 2000 characters", q.ID)
			}
			words = append(words, "In your words: “"+own+"”")
		}
	}
	return Answered{Answer: answer, Words: strings.Join(words, " · ")}, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// answerAskOwner is a taf's question answered by one of its options' values.
// The choice goes on as the person's own message (Wrote), never as the
// call's result, where it would read as data: what they chose, in the
// card's words. Words they write instead come the same way (a message to the
// session the run waits in).
func answerAskOwner(c Component, answer json.RawMessage) (Answered, error) {
	var s string
	if err := json.Unmarshal(answer, &s); err != nil || len(c.Options) == 0 {
		return Answered{}, errors.New("an ask_owner is answered with one of its options' values, or in the person's own words, as a message")
	}
	i := slices.IndexFunc(c.Options, func(o Option) bool { return o.Value == s })
	if i < 0 {
		return Answered{}, fmt.Errorf("%q isn't one of the card's options", s)
	}
	return Answered{Answer: json.RawMessage("null"), Words: c.Options[i].Label, Wrote: c.Options[i].Label}, nil
}
