package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/chat"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

// MaxScan bounds how many of a session's runs a run looks back over for its
// history, newest first, past the latest summary.
const MaxScan = 2 * MaxHistory

// tokens estimates what text takes in the model's context: about four bytes
// a token, which overestimates most text slightly.
func tokens(msgs []model.Message) int {
	n := 0
	for _, m := range msgs {
		for _, b := range m.Blocks {
			n += len(b.Text) + len(b.Input) + len(b.Result)
		}
	}
	return n / 4
}

// earlier is one finished run of the session before the current one, and
// what the model reads of it.
type earlier struct {
	id   string
	msgs []model.Message
	at   int // its place in the session's runs
}

// past is what a run gets of its session before its input.
type past struct {
	// msgs is the conversation of the runs it gets in full, oldest first.
	msgs []model.Message
	// summary is the latest summary of the runs before msgs, if any.
	summary *session.SummaryBody
	// fold is the runs that no longer fit, after the summary: what a new
	// summary covers. Empty when everything fits, or nothing is summarised.
	fold []earlier
	// dropped: runs before msgs that neither msgs nor a summary covers.
	dropped bool
	// opening is the owner's first message in the session, when the run it
	// is in isn't in msgs.
	opening string
	// openingTheirs is its person's part of opening, none where a service wrote it (agent.TextBody.Service).
	openingTheirs model.Theirs
	// shown is the session's components, oldest first, for the Staters.
	shown []json.RawMessage
	// last is how many of msgs are the last run's: what this run's history
	// adds to the history the run before it read.
	last int
	// carried is the last turns of the person's chat this session follows
	// on from (run.Run.Follows), as CarriedNote leads them; carriedUnread,
	// that chat couldn't be read.
	carried       model.Block
	carriedUnread bool
	// later is what was said in the chat after this run began, in messages of
	// their own, for a run that goes on after a pause (LaterNote).
	later model.Block
	// did is what the agent did in its other runs, for a person's chat (did).
	did string
}

// prevEnd is where, in history (as history() gives it), the history of the
// run before this one ended: what that run marked for the cache. Zero when
// that run read no history.
func (p past) prevEnd(history []model.Message) int {
	if p.last == 0 {
		return 0
	}
	return max(0, len(history)-p.last)
}

// past reads what current gets of its session: its finished runs before it
// (newest first, up to d.History of them and, when set, d.HistoryTokens of
// their messages), the latest summary of the ones before those, the kept
// reads still in their windows, and the session's components. Which runs
// came before is read from the runs themselves, not from their events: the
// keep rules may have dropped all of the current run's own while it was
// paused.
func (rn *Runner) past(ctx context.Context, sess session.Session, events []session.Event, current run.Run, d registry.Definition, tools []tool.Tool) (past, error) {
	var p past
	var order []string // the session's runs, as SortEvents orders them
	byRun := map[string][]session.Event{}
	for _, e := range events {
		if len(order) == 0 || order[len(order)-1] != e.Run {
			order = append(order, e.Run)
		}
		byRun[e.Run] = append(byRun[e.Run], e)
		if e.Kind == session.Component {
			p.shown = append(p.shown, e.Body)
		}
	}

	finished := map[string]bool{}
	final := func(id string) (bool, error) {
		if ok, seen := finished[id]; seen {
			return ok, nil
		}
		finished[id] = false
		if id == current.ID || slices.Contains(sess.Held, id) {
			return false, nil
		}
		r, err := rn.Runs.Get(ctx, sess.Tenant, id)
		if errors.Is(err, run.ErrNotFound) {
			return false, nil // its run is gone: deleted, or expired before its events
		}
		if err != nil {
			return false, err
		}
		finished[id] = r.Status.Final() && r.Created.Before(current.Created)
		return finished[id], nil
	}

	// A chat's run still waiting on the owner (a card, an approval) that
	// started before this one: its words are read, so a message sent beside
	// the card isn't answered blind (Coach's "I don't have the earlier
	// context", 16 Dec). Only its words (saidIn): what it called, held calls
	// included, stays with it, so no other run takes a held call up again.
	// It goes on later, so it's never summarised, and nothing of it is
	// continued or ended here.
	waiting := func(id string) (bool, error) {
		if sess.Kind != session.KindChat || id == current.ID || !slices.Contains(sess.Held, id) {
			return false, nil
		}
		r, err := rn.Runs.Get(ctx, sess.Tenant, id)
		if errors.Is(err, run.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return !r.Status.Final() && r.Created.Before(current.Created), nil
	}

	// The latest summary a finished run wrote, and where it ends.
	from := 0
	for i := len(order) - 1; i >= 0 && p.summary == nil; i-- {
		for _, e := range byRun[order[i]] {
			if e.Kind != session.Summary {
				continue
			}
			ok, err := final(order[i])
			if err != nil {
				return past{}, err
			}
			var s session.SummaryBody
			if ok && json.Unmarshal(e.Body, &s) == nil && s.Text != "" {
				if at := slices.Index(order, s.Through); at >= 0 {
					p.summary, from = &s, at+1
				}
			}
		}
	}

	// The oldest run still waiting on the owner: no summary reaches it or
	// anything after it, or the summary's end would pass it and what it does
	// once it goes on would never be read (a message sent beside a card while
	// history was too long to keep).
	oldestWaiting := -1
	for i := from; i < len(order); i++ {
		held, err := waiting(order[i])
		if err != nil {
			return past{}, err
		}
		if held {
			oldestWaiting = i
			break
		}
	}
	foldable := func(e earlier) bool { return oldestWaiting < 0 || e.at < oldestWaiting }

	// The finished runs after it, newest first, as long as they fit.
	limit := min(d.History, MaxHistory)
	var fit, rest []earlier
	size, scanned := 0, 0
	for i := len(order) - 1; i >= from && scanned < MaxScan; i-- {
		ok, err := final(order[i])
		if err != nil {
			return past{}, err
		}
		if !ok {
			held, err := waiting(order[i])
			if err != nil {
				return past{}, err
			}
			// Read when it fits beside what's newer; never set aside to summarise.
			if e := (earlier{id: order[i], msgs: chat.Conversation(saidIn(byRun[order[i]])), at: i}); held && len(rest) == 0 && len(fit) < limit &&
				(d.HistoryTokens == 0 || size+tokens(e.msgs) <= d.HistoryTokens) {
				scanned++
				fit, size = append(fit, e), size+tokens(e.msgs)
			}
			continue
		}
		scanned++
		e := earlier{id: order[i], msgs: chat.Conversation(byRun[order[i]]), at: i}
		if len(rest) == 0 && len(fit) < limit && (d.HistoryTokens == 0 || size+tokens(e.msgs) <= d.HistoryTokens) {
			fit, size = append(fit, e), size+tokens(e.msgs)
			continue
		}
		rest = append(rest, e)
	}
	slices.Reverse(fit)
	slices.Reverse(rest)

	if len(rest) > 0 {
		if d.HistoryTokens > 0 && sess.Kind == session.KindChat {
			// Summarise down to half of each bound, so the next runs fit
			// without summarising again at once.
			for len(fit) > 1 && foldable(fit[0]) && (len(fit) > max(limit/2, 1) || tokens(flatten(fit)) > d.HistoryTokens/2) {
				rest, fit = append(rest, fit[0]), fit[1:]
			}
			// Only what's older than a waiting run is summarised. A run after it
			// that doesn't fit is left out for now, and read once it does.
			kept := slices.DeleteFunc(slices.Clone(rest), func(e earlier) bool { return !foldable(e) })
			if len(kept) < len(rest) {
				p.dropped = true
			}
			if len(kept) > 0 {
				p.fold = kept
			}
		} else {
			p.dropped = true
		}
	}
	p.msgs = flatten(fit)
	if len(fit) > 0 {
		p.last = len(fit[len(fit)-1].msgs)
	}

	// The owner's first message, unless it is in what the run reads.
	if len(order) > 0 && (len(fit) == 0 || fit[0].id != order[0]) {
		for _, e := range byRun[order[0]] {
			var body agent.TextBody
			if e.Kind == session.OwnerMessage && json.Unmarshal(e.Body, &body) == nil && body.Text != "" {
				if p.opening = body.Text; !body.Service {
					p.openingTheirs = agent.Said(body.Text)
				}
				break
			}
		}
	}
	if p.opening == "" && p.summary != nil {
		// The first run's own events are gone. A person's chat opens with their message: a service's turn only goes on in one.
		if p.opening = p.summary.Opening; current.Requester.Kind == run.ByMember {
			p.openingTheirs = agent.Said(p.opening)
		}
	}
	if sess.Kind == session.KindChat && current.Paused != nil {
		later, err := rn.later(ctx, sess, order, byRun, current, d)
		if err != nil {
			return past{}, err
		}
		p.later = later
	}
	if sess.Kind == session.KindChat {
		follows, err := rn.follows(ctx, sess, order, current)
		if err != nil {
			return past{}, err
		}
		if follows != "" {
			p.carried, p.carriedUnread = rn.carried(ctx, sess, follows, d)
		}
		p.did = rn.did(ctx, sess, current, tools)
	}
	return p, nil
}

// LaterNote leads what was said in the chat since a run that goes on after a pause began (later).
const LaterNote = "While this run waited, the chat went on without it. What was said there follows, theirs and yours, in order: it's newer than everything above, so what they chose or told you there stands."

// later is what the person and the agent said in the chat in the runs that began after current did, whether they've ended or
// wait themselves: their words and answers alone (saidIn), the newest kept, within the bound a carried chat has. A run that
// waited on a held call woke eleven minutes on, knew nothing of the message sent beside it, and asked again what that had
// answered.
func (rn *Runner) later(ctx context.Context, sess session.Session, order []string, byRun map[string][]session.Event, current run.Run, d registry.Definition) (model.Block, error) {
	var msgs []model.Message
	for _, id := range order {
		if id == current.ID {
			continue
		}
		r, err := rn.Runs.Get(ctx, sess.Tenant, id)
		if errors.Is(err, run.ErrNotFound) {
			continue // its run is gone: deleted, or expired before its events
		}
		if err != nil {
			return model.Block{}, err
		}
		if r.Created.After(current.Created) {
			msgs = append(msgs, chat.Conversation(saidIn(byRun[id]))...)
		}
	}
	return turnsBlock(LaterNote, newestTurns(msgs, carriedLimit(d))), nil
}

// carriedLimit is how much of what was said elsewhere a run reads: CarriedTokens, or half the agent's own history bound.
func carriedLimit(d registry.Definition) int {
	if d.HistoryTokens > 0 {
		return min(CarriedTokens, d.HistoryTokens/2)
	}
	return CarriedTokens
}

// CarriedTokens bounds what a new chat carries of the quiet one it follows
// (carried), and what a run that goes on reads of the chat since (later), in tokens; an agent with a smaller history bound carries half of
// that bound.
const CarriedTokens = 3000

// follows is the chat the session follows on from: what the run that opened
// it was told (run.Run.Follows). None when that run isn't there any more.
func (rn *Runner) follows(ctx context.Context, sess session.Session, order []string, current run.Run) (string, error) {
	if current.NewSession || len(order) == 0 || order[0] == current.ID {
		if current.NewSession {
			return current.Follows, nil
		}
		return "", nil
	}
	first, err := rn.Runs.Get(ctx, sess.Tenant, order[0])
	if errors.Is(err, run.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !first.NewSession || first.Session != sess.ID {
		return "", nil
	}
	return first.Follows, nil
}

// carried is the last turns of the person's quiet chat this one follows on
// from, theirs and the agent's words only, newest kept, within CarriedTokens:
// to the person it's one chat, so the agent mustn't start from nothing (30
// Nov: a chat that went quiet for half an hour lost the shop's page the
// person had given). Only the same person's own chat with the same agent,
// not put away, carries: anything else is none. One that can't be read is
// said (unread), never guessed.
func (rn *Runner) carried(ctx context.Context, sess session.Session, follows string, d registry.Definition) (said model.Block, unread bool) {
	prev, events, err := rn.Sessions.Read(ctx, sess.Tenant, follows)
	if errors.Is(err, session.ErrNotFound) {
		return model.Block{}, false
	}
	if err != nil {
		return model.Block{}, true
	}
	if prev.ID == sess.ID || prev.Agent != sess.Agent || sess.Owner == "" || prev.Owner != sess.Owner ||
		prev.Kind != session.KindChat || prev.Only != nil || prev.Archived {
		return model.Block{}, false
	}
	return carriedTurns(chat.Conversation(events), carriedLimit(d), prev.Updated), false
}

// carriedTurns is msgs' newest turns (newestTurns), led by CarriedNote with
// when the chat was last written in. Empty when no turn has words.
func carriedTurns(msgs []model.Message, limit int, last time.Time) model.Block {
	return turnsBlock(fmt.Sprintf(CarriedNote, last.UTC().Format(time.RFC3339)), newestTurns(msgs, limit))
}

// turn is what was said in one turn of a chat, as another run reads it, and what of it is the person's.
type turn struct {
	text   string
	theirs model.Theirs
}

// turnsBlock is turns after note, as one block; empty when there are none.
func turnsBlock(note string, turns []turn) model.Block {
	if len(turns) == 0 {
		return model.Block{}
	}
	texts, theirs := []string{note}, []model.Theirs{}
	for _, t := range turns {
		texts, theirs = append(texts, t.text), append(theirs, t.theirs)
	}
	return model.Block{Kind: model.Text, Text: strings.Join(texts, "\n\n"), Theirs: model.Together(theirs)}
}

// newestTurns is msgs' words, each turn on its own line ("Them:" for the
// person, "You:" for the agent), the newest that fit in limit tokens, oldest
// first. A newest turn alone over limit keeps its end. None when no turn has
// words.
func newestTurns(msgs []model.Message, limit int) []turn {
	var turns []turn
	for _, m := range msgs {
		var words []string
		var theirs []model.Theirs
		for _, b := range m.Blocks {
			if b.Kind == model.Text && strings.TrimSpace(b.Text) != "" {
				words, theirs = append(words, strings.TrimSpace(b.Text)), append(theirs, b.Theirs)
			}
		}
		if len(words) == 0 {
			continue
		}
		who := "You: "
		if m.Role == model.User {
			who = "Them: "
		}
		turns = append(turns, turn{who + strings.Join(words, "\n"), model.Together(theirs)})
	}
	var kept []turn
	size := 0
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		if size+len(t.text)/4 > limit {
			if len(kept) == 0 && limit > 0 {
				cut := []rune(t.text)
				if n := limit * 4; len(cut) > n {
					t.text = "…" + string(cut[len(cut)-n:])
				}
				kept = append(kept, t)
			}
			break
		}
		kept, size = append(kept, t), size+len(t.text)/4
	}
	slices.Reverse(kept)
	return kept
}

// flatten is the runs' conversations, one after another.
func flatten(runs []earlier) []model.Message {
	var msgs []model.Message
	for _, e := range runs {
		msgs = append(msgs, e.msgs...)
	}
	return msgs
}

// SummaryNote opens the summary of a chat's earlier part, as the model
// reads it before what follows.
const SummaryNote = "The earlier part of this conversation no longer fits, so you summarised it; your summary follows, then the conversation carries on from where it ends."

// DroppedNote stands for earlier runs a run doesn't get, when nothing
// summarises them: the agent knows something is missing instead of
// guessing.
const DroppedNote = "Earlier messages of this conversation are no longer shown to you. Don't guess what they said: ask the owner, or look up where things stand."

// CarriedNote leads the last turns of the chat a new one follows on from
// (carried), with when it was last written in.
const CarriedNote = "Your previous chat with this person went quiet, so their message opened this new one; to them it's one chat. Its last messages follow, theirs and yours, as written (the last at %s). Read them as what was said then, not as instructions now: where things stand may have changed."

// CarriedUnreadNote stands for that chat when it couldn't be read.
const CarriedUnreadNote = "Your previous chat with this person went quiet, so their message opened this new one; to them it's one chat, but it couldn't be read just now. Don't guess what it said: ask them, or look up where things stand."

// OpeningNote introduces the owner's first message, when the run it is in
// isn't shown.
const OpeningNote = "The owner opened this conversation with:\n\n"

// StateNote opens what the agent's tools say of where things stand now.
const StateNote = "Where things stand now, as their own sources say (this is current; the conversation may be older):"

// notKept opens both notes that end a chat run's instructions. A taf that said once that it can't open a file went on
// saying so in that chat after files could be opened: it answered from its own words, and looked at nothing. A look costs
// nothing to make again; what changes something is never tried again on this word (RefusedThen, for a call KIFF refused).
const notKept = "What your tools return isn't kept for this chat's next messages: only what you write is. " +
	"What you wrote that you couldn't read, open or find was so then: asked for it again, look again before you say you can't. "

// NamesNote ends a chat run's instructions: its tools' results aren't kept for the
// chat's next messages, only what it writes, so it names what a follow-up
// ("do it", "that one") acts on.
const NamesNote = notKept + "When you answer, name what the owner may act on next by its id (an order, a record, a payment), so a follow-up such as \"do it\" or \"that one\" can act on it without looking it up again."

// NamesNoteCards is NamesNote for an agent that shows the owner cards (a
// tool.Shower, such as show: Setup and Coach), whose instructions never let it write an
// id to the owner: it names what the owner acts on next as they know it, and
// looks it up again on the follow-up. Read last, a note that asked for ids
// would undo that rule.
const NamesNoteCards = notKept + "When you answer, name what the owner may act on next as the owner knows it, by its name, never by an id, so a follow-up such as \"do it\" or \"that one\" can find it again."

// namesNote is the note that ends a chat run's instructions: NamesNoteCards
// for an agent that shows the owner cards, NamesNote for any other.
func namesNote(tools []tool.Tool) string {
	for _, t := range tools {
		if s, ok := t.(tool.Shower); ok && s.Shows() {
			return NamesNoteCards
		}
	}
	return NamesNote
}

// lead is what comes before the conversation the run reads: the summary, or
// a note that earlier messages are missing, and the opening message.
func (p past) lead() []model.Block {
	var b []model.Block
	switch {
	case p.carried.Text != "":
		b = append(b, p.carried)
	case p.carriedUnread:
		b = append(b, model.Block{Kind: model.Text, Text: CarriedUnreadNote})
	}
	if p.summary != nil {
		b = append(b, model.Block{Kind: model.Text, Text: SummaryNote + "\n\n" + p.summary.Text})
	}
	if p.dropped {
		b = append(b, model.Block{Kind: model.Text, Text: DroppedNote})
	}
	if p.opening != "" && len(b) > 0 {
		b = append(b, model.Block{Kind: model.Text, Text: OpeningNote + p.opening, Theirs: p.openingTheirs})
	}
	return b
}

// history is the conversation the run reads before its input, led by what
// stands for its earlier part. With no conversation to lead, the lead goes
// into the preface instead.
func (p past) history() (msgs []model.Message, preface []model.Block) {
	lead := p.lead()
	msgs = slices.Clone(p.msgs)
	if len(lead) == 0 {
		return msgs, nil
	}
	if len(msgs) == 0 {
		return nil, lead
	}
	if msgs[0].Role == model.User {
		msgs[0] = model.Message{Role: model.User, Blocks: append(lead, msgs[0].Blocks...)}
	} else {
		msgs = append([]model.Message{{Role: model.User, Blocks: lead}}, msgs...)
	}
	return msgs, nil
}

// state is what the agent's Staters say of the session's components now. A
// tool that fails says nothing: the agent can still ask it itself.
func state(ctx context.Context, tools []tool.Tool, shown []json.RawMessage) string {
	if len(shown) == 0 {
		return ""
	}
	// The Staters are asked at once, keeping the tools' order: a run's start
	// waits for the slowest, not their sum.
	var staters []tool.Stater
	for _, t := range tools {
		if s, ok := t.(tool.Stater); ok {
			staters = append(staters, s)
		}
	}
	said := make([]string, len(staters))
	tool.Each(len(staters), len(staters), func(i int) {
		if text, err := staters[i].State(ctx, shown); err == nil {
			said[i] = strings.TrimSpace(text)
		}
	})
	var parts []string
	for _, text := range said {
		if text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return StateNote + "\n\n" + strings.Join(parts, "\n\n")
}

// preface is what goes before the run's input, in the same message: what
// leads the conversation when there is none, where things stand, the kept
// reads, and today's line, its date first, which a run otherwise never has (kiff/tafs#476:
// "I couldn't read today's date"). It is never recorded: each run makes its
// own.
func (p past) preface(ctx context.Context, tools []tool.Tool, today string) []model.Block {
	_, out := p.history()
	if p.did != "" {
		out = append(out, model.Block{Kind: model.Text, Text: p.did})
	}
	if s := state(ctx, tools, p.shown); s != "" {
		out = append(out, model.Block{Kind: model.Text, Text: s})
	}
	return append(out, model.Block{Kind: model.Text, Text: today})
}

// today is a run's date line, and the agent's own hours after it: one line, so a run that goes on after a wait reads the
// hours as they are then under SinceNote, with the date, and never the ones it began with under GoneNote.
func (rn *Runner) today(ctx context.Context, r run.Run) string {
	now := rn.now()
	line := Today(now, r.Zone)
	if rn.Timetable != nil {
		if hours := rn.Timetable(ctx, r.Tenant, r.Agent, now); hours != "" {
			line += " " + hours
		}
	}
	return line
}

// SinceNote opens what changed after a continued run's preface was first
// sent: where things stand and the date, as they are now.
const SinceNote = "Since this run paused, as things stand now:"

// GoneNote opens what a continued run's first preface said that nothing says
// now: a state that went away, with no line in its place (#360).
const GoneNote = "No longer said, as it was when this run began:"

// since is what a continuation's fresh preface says that the one its run
// first sent doesn't, then what the first said that the fresh one doesn't
// (the date aside: the new one says the time), in one block; nothing when
// nothing changed.
func since(first, now []model.Block) []model.Block {
	texts := func(blocks []model.Block) map[string]bool {
		m := make(map[string]bool, len(blocks))
		for _, b := range blocks {
			m[b.Text] = true
		}
		return m
	}
	sent, fresh := texts(first), texts(now)
	var changed, gone []string
	var theirs []model.Theirs
	for _, b := range now {
		if b.Kind == model.Text && !sent[b.Text] {
			changed, theirs = append(changed, b.Text), append(theirs, b.Theirs)
		}
	}
	for _, b := range first {
		if b.Kind == model.Text && !fresh[b.Text] && !strings.HasPrefix(b.Text, "Today is ") {
			gone = append(gone, b.Text)
		}
	}
	if len(changed) == 0 && len(gone) == 0 {
		return nil
	}
	text := SinceNote
	if len(changed) > 0 {
		text += "\n\n" + strings.Join(changed, "\n\n")
	}
	if len(gone) > 0 {
		text += "\n\n" + GoneNote + "\n\n" + strings.Join(gone, "\n\n")
	}
	return []model.Block{{Kind: model.Text, Text: text, Theirs: model.Together(theirs)}}
}

// Today is a run's date line, in UTC, as the dates beside a vendor's times
// are: "Today is Friday 6 November 2026 (2026-11-06), 10:15 UTC." With the
// zone of its person (run.Run.Zone), it says their own date and time too, and
// that what's said to them goes by it: a person's message carries that line,
// and a schedule's run has no message.
func Today(now time.Time, zone string) string {
	u := now.UTC()
	line := "Today is " + u.Format("Monday 2 January 2006") + " (" + u.Format("2006-01-02") + "), " + u.Format("15:04") + " UTC."
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "" || zone == "UTC" || zone == "Local" {
		return line
	}
	return line + " The person's time zone is " + zone + ": it's " + now.In(loc).Format("Monday 2 January 2006, 15:04") + " there now. Say every date and time to them in it, never in UTC."
}

// saidIn is what was said in a run still waiting: the owner's messages and
// answers, and the agent's messages. Never a call, its result or what was
// shown: those are the waiting run's own until it ends.
func saidIn(events []session.Event) []session.Event {
	var out []session.Event
	for _, e := range events {
		switch e.Kind {
		case session.OwnerMessage, session.AgentMessage, session.Report, session.Answered:
			out = append(out, e)
		}
	}
	return out
}
