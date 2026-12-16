package coachreplay

import (
	"encoding/json"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/session"
)

// Silent is I1, "a chat never ends silent", read on a kept session: the seq of
// each message the person wrote that nothing they can see answered before
// their next one, or before the session's end. Seen is Coach's words (an
// agent_message that isn't an aside, or a run's report), a card it showed
// (component), a result, or an error the chat shows. A tool call, its result
// and usage alone are work the person never sees.
//
// Pass a session whose runs have ended: a message still being answered reads
// as silent.
func Silent(events []session.Event) []int64 {
	var out []int64
	waiting := int64(-1) // the person's unanswered message, if any
	for _, e := range events {
		switch e.Kind {
		case session.OwnerMessage:
			if waiting >= 0 {
				out = append(out, waiting)
			}
			waiting = e.Seq
		case session.AgentMessage:
			var b agent.TextBody
			if json.Unmarshal(e.Body, &b) == nil && b.Aside {
				continue
			}
			waiting = -1
		case session.Report, session.Component, session.Result, session.Error:
			waiting = -1
		}
	}
	if waiting >= 0 {
		out = append(out, waiting)
	}
	return out
}
