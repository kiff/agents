package main

import (
	"testing"

	"github.com/kiff/agents/eval/bench"
)

// A setup's choice is answered as the task's reference: bench 50576092825's task 14 ("Tidy up spam tickets", its
// reference a delete that asks) was answered "tag", the first option, and Coach drafted a labeller. A read in the
// reference never steers a choice, a question with no matching option keeps its first one, and no task, no change.
func TestASetupChoiceIsAnsweredAsTheTasksReference(t *testing.T) {
	task := &bench.Task{Outcomes: []bench.State{{Grants: []bench.Grant{
		{Action: "searchTickets", Gate: "none"}, {Action: "fetchTicket", Gate: "none"}, {Action: "deleteTicket", Gate: "asks"},
	}}}}
	spam := question{ID: "action", Text: "What should it do with spam?", Options: []option{
		{Value: "tag", Label: "Tag it as spam"}, {Value: "delete", Label: "Delete it"}}}
	if got := referenceOption(spam, task); got != "delete" {
		t.Errorf("task 14's choice: %q, want delete", got)
	}
	find := question{ID: "how", Options: []option{{Value: "list"}, {Value: "search", Label: "Search tickets"}}}
	if got := referenceOption(find, task); got != "" {
		t.Errorf("a read steered a choice: %q", got)
	}
	addr := question{ID: "where", Options: []option{{Value: "address", Label: "Your address"}}}
	if got := referenceOption(addr, &bench.Task{Outcomes: []bench.State{{Grants: []bench.Grant{{Action: "addLabel", Gate: "asks"}}}}}); got != "" {
		t.Errorf("a verb matched inside a word: %q", got)
	}
	if got := referenceOption(spam, nil); got != "" {
		t.Errorf("no task, but a choice: %q", got)
	}
	if actionVerb("delete_ticket") != "delete" || actionVerb("deleteTicket") != "delete" || actionVerb("send") != "send" {
		t.Error("actionVerb")
	}
	c := component{ID: "spam-q1", Questions: []question{spam}}
	if msg := answerBenchQuestions(c, "", "", task); msg != `[questions spam-q1] {"action":{"value":"delete"}}` {
		t.Errorf("the card's answer: %s", msg)
	}
}
