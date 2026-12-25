package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/kiff/agents/run"
)

// chatTries bounds how often a message looks at its chat again: once for each other message, or end of a run, that came
// between its look and its write.
const chatTries = 8

// chatBusy is the code of a message none of those looks could place: sent again, it may start its run.
const chatBusy = "chat_busy"

// inChat starts st, a person's own message, so that their chat has one run of theirs at work. With one there, the message
// goes into it (joined), as one written to a run at work does (steerRun). What a run at work can't take, files, what they
// had open, or more words than it holds, waits for it and starts after it, as a door's does. key is the message's own.
//
// Which run that is, is written with the run itself (run.Runs' CreateInChat): of two messages at once, one starts it and
// the other finds it here. A run its claimant left dead isn't at work by its own record, and holds nobody. A chat with no
// session yet has none, so its first message starts one.
func (s *Server) inChat(ctx context.Context, st Start, key string) (rn run.Run, joined bool, err error) {
	st.InChat = true
	// What KIFF holds under this message's name, once a start of it was refused for another's (ChatTaken), is let go when it
	// will have no run: it joined, or it's refused in a way that sending it again doesn't change. After a failure it stays,
	// for the same message sent again.
	letGo := func() {}
	defer func() {
		var refused conflictError
		if joined || errors.As(err, &refused) && refused.code != chatBusy || errors.Is(err, run.ErrNoAccess) {
			letGo()
		}
	}()
	for range chatTries {
		var at run.Run // the run their last message started, or none, or one whose record is gone
		var err error
		if st.Session != "" {
			if st.ChatRun, err = s.Runs.ChatRun(ctx, st.Tenant, st.Session); err == nil && st.ChatRun != "" {
				at, err = s.Runs.Get(ctx, st.Tenant, st.ChatRun)
			}
			if err != nil && !errors.Is(err, run.ErrNotFound) {
				return run.Run{}, false, err
			}
		}
		// Its own run, stored since the caller looked: a run and its place in the chat are one write, so after the read above
		// this says for certain. It's a message sent twice, never a line in the run it started.
		if st.ID != "" {
			if own, err := s.Runs.Get(ctx, st.Tenant, st.ID); err == nil {
				return own, false, run.ErrExists
			} else if !errors.Is(err, run.ErrNotFound) {
				return run.Run{}, false, err
			}
		}
		if has, err := holds(at, key, st.Input, st.Requester); has || err != nil {
			return at, has, err // sent twice at once
		}
		st.After = ""
		if at.AtWork(s.now()) && !at.Cancel && at.Requester == st.Requester {
			if len(st.Attachments) == 0 && st.Aside == "" {
				next, err := s.joins(ctx, st, at, key)
				if err == nil {
					return next, true, nil
				}
				if errors.Is(err, run.ErrTransition) {
					continue // it ended meanwhile
				}
				if !errors.Is(err, run.ErrFull) {
					return run.Run{}, false, err
				}
			}
			st.After = at.ID
		}
		rn, err := s.start(ctx, st)
		if !errors.Is(err, run.ErrChatRun) {
			return rn, false, err
		}
		var taken *ChatTaken
		if errors.As(err, &taken) {
			letGo = taken.LetGo
		}
	}
	return run.Run{}, false, conflict(chatBusy, "the chat's runs kept changing: send the message again")
}

// joins gives at, the chat's run at work, the message st, with the skills it would have loaded.
// Its person may have lost the agent since they opened the chat: asked again, as a start does.
func (s *Server) joins(ctx context.Context, st Start, at run.Run, key string) (run.Run, error) {
	if err := s.mayRead(ctx, st.Tenant, st.Agent, st.Requester.Key()); err != nil {
		return run.Run{}, err
	}
	if len(st.Skills) > 0 {
		if _, err := s.Sessions.AddSkills(ctx, st.Tenant, st.Session, st.Skills); err != nil {
			return run.Run{}, err
		}
	}
	next, _, err := run.SteerSaid(ctx, s.Runs, st.Tenant, at.ID, st.Input, st.Said, key, st.Requester, s.now())
	if errors.Is(err, run.ErrDedupConflict) {
		return next, dedupConflict()
	}
	return next, err
}

// answerJoined answers a message that went into rn: the run, joined, and streamed, what it does from here on.
func (s *Server) answerJoined(w http.ResponseWriter, r *http.Request, c Caller, rn run.Run, background bool) {
	view := s.viewRun(rn)
	view.Joined = true
	if background {
		writeJSON(w, http.StatusAccepted, view)
		return
	}
	state, err := s.Sessions.State(r.Context(), c.Tenant, rn.Session, rn.ID)
	if err != nil {
		state.Seq = 0 // nothing recorded yet, or it couldn't be read: from its start
	}
	sse := newStream(w)
	sse.send("run", view)
	s.follow(r, sse, c, rn, state.Seq)
}

// holds is whether at has the message of key already, still to read or read: one it ended without reading was never read,
// and is its person's to send again. The same key with other words, or another's, is a conflict.
func holds(at run.Run, key, text string, q run.Requester) (bool, error) {
	m, ok := at.SteeredWith(key)
	if !ok || !m.Taken && at.Status.Final() {
		return false, nil
	}
	if m.Text != text || m.Requester != q {
		return false, dedupConflict()
	}
	return true, nil
}

// joinedBefore is the run of the session a message of this key went into, among the agent's latest, as wroteBefore looks.
func (s *Server) joinedBefore(ctx context.Context, tenant, agent, sessionID, key, text string, q run.Requester) (run.Run, bool, error) {
	runs, err := s.Runs.List(ctx, tenant, agent, floodScan)
	if err != nil {
		return run.Run{}, false, err
	}
	for _, rn := range runs {
		if rn.Session != sessionID {
			continue
		}
		if has, err := holds(rn, key, text, q); has || err != nil {
			return rn, has, err
		}
	}
	return run.Run{}, false, nil
}
