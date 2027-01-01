package show

import (
	"encoding/json"
	"slices"
	"strings"
)

// The base's words: what Coach is told of each card type when its definition names its types (NewCoach), written anew beside
// what every other Coach is told (coachSpec), never cut from it. Each says a card's shape, what fills it and what the tool
// refuses: nothing a capable model would do right without, no job, app or sentence of a try, and nothing KIFF holds or a tool
// says itself. A type with none written here keeps its words from today's (coachDescription), and so does every type, while
// any type given has none.

// baseOpening opens the base's words, whatever types they're of.
const baseOpening = "Show the owner a component in the chat; the app draws it. Showing an id again replaces that component in place."

// baseWords are the base's words of each card type written so far, in Types order.
var baseWords = map[string]string{
	"notice": "notice {tone: info|success|warning|error, title?, text}. A rules notice adds rules, each tool and its limits as data, " +
		"or change, for a taf that has rules already, and deliver_to? and lang?: KIFF writes the taf's Cards from its rules, and " +
		"kiff_draft takes the notice by its id. KIFF words what runs, what asks and each limit on the approval after it, which agrees " +
		"to the notice and its rules in one tap.",
	"questions": "questions {text, questions: 1 to 4 of {id, text, options: 0 to 5 of {value, label, description?}, multi?, note?}}: " +
		"asked together, and answered together. Under each the app adds a field for the owner's own words, and Chat about this; one " +
		"with options [] takes their own words alone. The answers come back as one message: [questions <id>] then a JSON object from " +
		"each question's id to {value}, {values} (multi) or {own} (their own words).",
	"approval": "approval {grant, draft?}: the app shows planque's grant and KIFF's draft as those services word them, and the owner " +
		"approves it on their own device. A taf with no app (submit with no_tools) has no grant: {draft} alone. A new taf's approval says when " +
		"it works, once or cron, as its result will, whose idea that time was, asked or suggested, and at_setup when it works once as " +
		"soon as it's set up; with cron it holds its taf, with check (or checks, for more than one list) or timed, so its owner reads what each run looks at; with no time, " +
		"it starts nothing by itself and its result is unscheduled. An approval takes no words of " +
		"yours: what it grants, and its buttons, are planque's, KIFF's and the app's.",
	"result": "result {taf: {agent, name, draft, kickoff, instructions, and cron with check (or checks, for more than one list), cron with timed, once, or unscheduled, " +
		"look?, summary?}, text, tools}: hands the owner over to a new taf, made from the KIFF draft they approved; show refuses it " +
		"until that draft's approval was answered approved. A new taf has no job. summary is one line on what the taf does. To " +
		"improve a taf instead: result {taf: {agent, name, job, improves, note, notes?, draft?, summary?}, text, tools}: improves is " +
		"its tafs id, note what changed, notes its new instructions whole (left out, they stay), and draft the KIFF draft revising " +
		"its Cards, which the owner confirms when they switch to the new version. A result waits while the taf or its version is " +
		"made, and the call's result says what came of it: {taf_id} (set up; with check, set up but its first check couldn't read " +
		"its work), {version}, or {failed} with why. Its one button, yes, opens the taf.",
	// A card only a Coach that names it has (CoachOnlyTypes).
	AskTaf: "ask_taf {taf_id, text}: opens one of the owner's tafs' own chat with their request in their words " +
		"written in its box, for them to send there; it starts nothing, and waits for nothing. taf_id is the taf's tafs id.",
}

// baseClosing closes the base's words.
const baseClosing = "A component grants nothing: a grant's status is planque's."

// baseDescription is the base's words for given, or false where a type given has none written yet.
func baseDescription(given []string) (string, bool) {
	parts := []string{baseOpening}
	for _, t := range slices.Concat(Types, CoachOnlyTypes) {
		if !contains(given, t) {
			continue
		}
		w, ok := baseWords[t]
		if !ok {
			return "", false
		}
		parts = append(parts, w)
	}
	return strings.Join(append(parts, baseClosing), " "), true
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// InBaseWords says whether a Coach given these card types is told the base's words: each has words of the base's. The
// base's other tools follow it, so a Coach is told one way or the other, never both.
func InBaseWords(given []string) bool {
	_, ok := baseDescription(given)
	return ok && len(given) > 0
}

// baseSchema is schema, the base's cut of today's, with each of baseSchemaWords' old texts in it given the base's words, and
// how many were: an old text no longer there is left as it is, and a test says so.
func baseSchema(schema []byte) ([]byte, int) {
	out, n := string(schema), 0
	for _, w := range baseSchemaWords {
		old, words := quoted(w.old), quoted(w.words)
		if strings.Count(out, old) != 1 {
			continue
		}
		out, n = strings.Replace(out, old, words, 1), n+1
	}
	return []byte(out), n
}

// quoted is s as a JSON string, as the schema writes its texts: no HTML is escaped there.
func quoted(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}
