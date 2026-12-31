// Package chat is the owner talking to an agent. A conversation is one chat
// session, and each message the owner sends is a run in it, started and
// executed by a server.Runner: stored, claimed, recorded, and then ended, or
// paused when KIFF holds one of its calls. The Runner carries the
// conversation on from the session's finished runs: what the owner and the
// agent said in them (Conversation), not what tools returned.
package chat

import (
	"context"
	"encoding/json"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/attach"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/session"
)

// Chat is the owner's conversation with one agent.
type Chat struct {
	Runner        server.Runner
	Tenant, Agent string
	// Session is the conversation's session: empty until the first message
	// opens it, then every message's.
	Session string
	// Skills are the agent's skills the conversation opens with ("name@version",
	// the definition's own), as tafs cloud names them for a new Coach
	// conversation (kiff/tafs#525, way 1); sent with the first message only.
	Skills []string
	// Only limits the conversation's session for good (session.Only), as
	// tafs cloud does for a way in narrower than the agent's own; sent with
	// the first message only. Nil: none.
	Only *session.Only
}

// Send runs text, the owner's message, as a new run in the conversation, and
// streams it to emit (nil: none). A message sent while another run of the
// conversation is paused is a run of its own. It returns the run as stored
// where it stopped; a run that failed is stored ERROR, and its cause is
// returned too.
func (c *Chat) Send(ctx context.Context, text string, emit func(agent.Event)) (run.Run, error) {
	st := server.Start{Tenant: c.Tenant, Agent: c.Agent, Session: c.Session, Trigger: run.ByOwner, Input: text}
	if c.Session == "" {
		st.Skills, st.Only = c.Skills, c.Only
	}
	r, err := c.Runner.Start(ctx, st)
	if err != nil {
		return r, err
	}
	c.Session = r.Session
	return c.Runner.Execute(ctx, c.Tenant, r.ID, emit)
}

// Conversation turns the owner's and the agent's messages among events into
// model messages, joining consecutive ones of the same role. Tool calls and
// their results are left out, so what it returns is always valid to send;
// each call is there as a line of the agent's (session.Called), and so is what
// a service refused the agent itself (session.OwnRefused).
//
// What a run answered to a message that carried a page the person had open
// (agent.TextBody.Aside) is read as data, fenced (agent.PageAnswer): it may
// repeat the page, and a later turn has the agent's full tools.
func Conversation(events []session.Event) []model.Message {
	var msgs []model.Message
	paged := map[string]bool{}
	for _, e := range events {
		var role model.Role
		var text string
		var theirs model.Theirs
		switch e.Kind {
		case session.OwnerMessage:
			role = model.User
		case session.AgentMessage, session.Report:
			role = model.Assistant
		case session.Called:
			// What a run called and what came of it, in words: the call's own
			// events are gone once the run ends, and without them a look-up
			// made in one message didn't count in the next (the R-3005 test).
			var body agent.CalledBody
			if json.Unmarshal(e.Body, &body) != nil || body.Tool == "" {
				continue
			}
			role, text = model.Assistant, agent.CalledLine(body)
		case session.OwnRefused:
			// What a service refused the agent itself (a connection it asked for): without it, a later message said that
			// nothing had been tried.
			var body agent.OwnRefusedBody
			if json.Unmarshal(e.Body, &body) != nil {
				continue
			}
			if role, text = model.Assistant, agent.RefusedLine(body); text == "" {
				continue
			}
		case session.Answered:
			// The owner's answer to a card, as data the runner recorded:
			// never their text, which only looks like one.
			var body agent.AnsweredBody
			if json.Unmarshal(e.Body, &body) != nil || body.ID == "" {
				continue
			}
			role, text, theirs = model.Assistant, agent.AnsweredLine(body), agent.AnsweredTheirs(body)
		case session.TakenBack:
			// A card shown earlier that the agent took back: without it, the history shows the card and nothing after.
			var body agent.TakenBackBody
			if json.Unmarshal(e.Body, &body) != nil || body.ID == "" {
				continue
			}
			role, text = model.Assistant, agent.TakenBackLine(body)
		case session.Component:
			// What the agent showed stays in its history, so an answer
			// that names a component ("[approval connect-stripe] approved")
			// can be followed up: the grant it named, the options it gave.
			role, text = model.Assistant, "[shown] "+agent.Unforged(string(e.Body))
		default:
			continue
		}
		var blocks []model.Block
		if text == "" {
			var body agent.TextBody
			if json.Unmarshal(e.Body, &body) != nil || (body.Text == "" && len(body.Attachments) == 0) {
				continue
			}
			if role == model.User && body.Aside {
				paged[e.Run] = true
			}
			switch {
			case body.Text == "":
			case role == model.Assistant && paged[e.Run]:
				blocks = append(blocks, model.Block{Kind: model.Text, Text: agent.PageAnswer(body.Text)})
			default:
				// Only a Called event is a line of the record: anything
				// written to look like one, by the owner or the agent, isn't.
				b := model.Block{Kind: model.Text, Text: agent.Unforged(body.Text)}
				if role == model.User && !body.Service {
					b.Theirs = agent.Said(b.Text)
				}
				blocks = append(blocks, b)
			}
			// The files sent with an owner's message, by reference: the
			// runner loads their bytes for a turn (attach.Service.Load).
			if role == model.User {
				blocks = append(blocks, attach.Blocks(body.Attachments)...)
			}
		} else {
			blocks = []model.Block{{Kind: model.Text, Text: text, Theirs: theirs}}
		}
		if len(blocks) == 0 {
			continue
		}
		if n := len(msgs); n > 0 && msgs[n-1].Role == role {
			msgs[n-1].Blocks = append(msgs[n-1].Blocks, blocks...)
			continue
		}
		msgs = append(msgs, model.Message{Role: role, Blocks: blocks})
	}
	// A conversation the model carries on ends with its own answer.
	if n := len(msgs); n > 0 && msgs[n-1].Role == model.User {
		msgs = msgs[:n-1]
	}
	return msgs
}
