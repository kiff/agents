package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

// weeklyChat is Coach's chat on tafs cloud, as the owner's phone uses it.
type weeklyChat interface {
	// Start sends the owner's request in a new chat and returns its session.
	Start(ctx context.Context, text string) (string, error)
	// Send writes the owner's next message in the chat.
	Send(ctx context.Context, session, text string) error
	// Thread is the chat as it stands: whether Coach is at work, and its cards.
	Thread(ctx context.Context, session string) (weeklyThread, error)
	// Answer answers a card that waits for it, as data.
	Answer(ctx context.Context, component string, answer json.RawMessage, session string) error
}

// weeklyThread is Coach's chat as tafs cloud gives it.
type weeklyThread struct {
	Working bool
	Cards   []weeklyThreadCard
	// Spent is what the chat's model turns cost so far, in millionths of a
	// US dollar (the thread's usage.cost_micro_usd, from kiff/agents' runs).
	Spent int64
	// Failed are the chat's steps the app shows as failed (a step's failed or
	// error), by the words it shows; Refused counts the messages that carry a
	// connection the server refused (refused). A step not made (not_made) is
	// neither: nothing was sent, and the app shows it as not made.
	Failed  []string
	Refused int
	// Said are the chat's messages in order, as the app shows them.
	Said []weeklyLine
	// IDs are those messages' ids, and At when each was written, in the same order: tafs cloud's one form of a time, so two
	// compare as they are.
	IDs, At []string
	// Behind says that this read comes before something the run waits for (keptChat): the person's last message, or, in a
	// change's chat, a word of Coach's said after the last yes.
	Behind bool
	// Ended is tafs cloud's code for why the chat's newest run failed, "" when it didn't.
	Ended string
}

// weeklyLine is one message of a chat: whose it is, and its words.
type weeklyLine struct{ From, Text string }

// weeklyThreadCard is one card in the chat, and whether it's answered.
type weeklyThreadCard struct {
	Session string
	// Run and Seq are where in the chat's record Coach showed it.
	Run string
	Seq int64
	// After is how many of the chat's messages stand above it.
	After int
	Card  component
	Tools []string
	Signs *bool
	// NoButton says there's nothing to sign on the card now (signs.takes "none"): often it's drawn before its
	// connections could be read, and a later read has the button.
	NoButton bool
	Answered bool
	// TafID is the finished taf's own id, once tafs cloud has set it up: what every route of it takes. The card's
	// taf.agent is its name at KIFF, which none does.
	TafID string
	// Version is the version made of a change that was handed over, and NotMade why there is none.
	Version int
	NotMade string
}

// weeklyFamily is what a run asks of Coach: the request, worded as an owner
// would, the owner's one fact when Coach asks in words, and the tools the job
// needs.
type weeklyFamily struct {
	Name string
	Ask  string
	Fact string
	// Job is what the grant's tools must be.
	Job     weeklyJob
	CapUSD  float64
	MaxTurn int
	// Answer is what the person says to a limit Coach suggests (say_answer.go).
	// Empty when the plan has none.
	Answer sayAnswer
	// GoesOn says the chat began in an earlier run, which may have signed the
	// Card already: a taf handed over in it needs no approval of this one.
	GoesOn bool
	// InWords answers a yes-or-no card that agrees to no rules with Fact, typed,
	// as a person who has something to say does (-say). A proof has nobody to
	// say it: there such a card fails the run, or its no is tapped.
	InWords bool
	// FirstTurn ends the chat at Coach's first answer: nothing is answered, given or signed.
	FirstTurn bool
	// No declines the chat's first approval card, and is what the person then says they want instead (-say).
	No string
	// Changes says that Ask changes a taf at work. The chat has done its part once Coach hands the change over, which the
	// person signs as they switch to it, or once a card is approved in it, nothing waits, and Coach has had the last word.
	// They give Fact once: asked in words again, they have nothing more to say.
	Changes bool
}

// weeklyResult is what came of the chat.
type weeklyResult struct {
	Approvals []string // tafs cloud's answers to Coach, one per tap
	Grants    []string // the grants the taps approved
	Taf       string   // the taf Coach handed over
	Another   string   // one more that it made later in the run, beside that one
	Session   string   // Coach's chat
	Turns     int
	Spent     int64
	// Chat is Coach's chat as last read: its messages and cards.
	Chat weeklyThread
	// Taps are the confirm cards the script tapped: the card, the option's
	// words, and the rules notice it agreed to, if any.
	Taps []weeklyTap
	// TurnedDown are tafs cloud's reasons for each card that failed at the
	// person's tap, before anything was signed. Coach heard them too.
	TurnedDown []string
	// Late is how many times a card was read again because it had nothing to sign yet.
	Late int
	// Told is what the person's answer to a suggestion met, when they had one.
	Told sayTold
	// Again is how often Coach's turn ended with nothing to answer after the person had said what they had to say, so that
	// they said it once more. Somebody who isn't a script may stop there.
	Again int
	// SaidNo is whether the person declined a card, and the no was kept.
	SaidNo bool
	// Improves is whether what Coach handed over is the next version of a taf at work.
	Improves bool
}

// weeklyTap is one tap on a confirm card.
type weeklyTap struct{ Card, Words, Agrees string }

var (
	errNoCard     = errors.New("no approval card in the turns allowed")
	errCostCap    = errors.New("cost cap")
	errInWords    = errors.New("a card asks for agreement with no notice shown")
	errNotWaiting = errors.New("the card doesn't wait for an answer any more")
	errNotAsked   = errors.New("a card names a grant the setup agent didn't ask for")
	errSaidNo     = errors.New("the person said no to this card")
	errNoNotKept  = errors.New("the person's no wasn't kept")
	// errNothingAfter says that Coach never spoke again after the last yes, so nobody can say that the change was made.
	errNothingAfter = errors.New("the setup agent said nothing after the last approval")
	// errAskedAgain says that the person was asked in words again, after the one thing they had to say to a change.
	errAskedAgain = errors.New("the setup agent changed nothing, and asks again after the person's one answer")
	// errSaidItAlready says that Coach ended with nothing to answer after the person had given their one fact, in a run whose
	// person answers in their own words: saying it again would be helping Coach along, so a fair try stops there, and that
	// point is what it found.
	errSaidItAlready = errors.New("Coach ended with nothing to answer after the person had said their one fact: a fair try stops here, without saying it again")
	approvalish      = regexp.MustCompile(`(?i)^\s*(yes|ok|okay|approve[ds]?|agree[ds]?|confirm(ed)?|accept(ed)?|go ahead|sure)\b`)
)

// driveCoach is the person's side of the chat: the owner's request, then each of
// Coach's cards answered as the owner's phone does, until Coach hands a taf
// over. The scripted turns answer questions and choices only, never with an
// approval in words: the only approval is the component route
// (approveCard). The cost is checked after each turn, and the run stops once
// it has passed the cap (so one turn can take it past).
func driveCoach(ctx context.Context, chat weeklyChat, cloud weeklyCloud, phone weeklyPhone, f weeklyFamily, tenant string, wait func(context.Context) error) (weeklyResult, error) {
	var r weeklyResult
	kept := &keptChat{weeklyChat: chat}
	chat = kept
	session, err := chat.Start(ctx, f.Ask)
	if err != nil {
		return r, fmt.Errorf("starting Coach's chat: %w", err)
	}
	r.Session = session
	limit := int64(f.CapUSD * 1e6)
	inWords := map[string]bool{} // the yes-or-no cards answered in the person's words
	given := map[string]bool{}   // the cards answered, by their showing
	// Answered, and still open while another card of the same turn waits: its answer is on its way, as the app says.
	answered := func(c weeklyThreadCard) bool { return c.Card.Type != "result" && given[c.showing()] }
	toldFact := false // whether the person has said their one fact, in words
	saidFact := false // whether they have given it on a card
	declined := ""    // the showing of the card they said no to, until they've said what they want instead
	for r.Turns = 1; r.Turns <= f.MaxTurn; r.Turns++ {
		th, late, err := signable(ctx, chat, session, answered, wait)
		if err != nil {
			return r, err
		}
		r.Late += late
		r.Chat = th
		if r.Spent = th.Spent; r.Spent >= limit {
			return r, fmt.Errorf("%w: US$%.2f spent of US$%.2f", errCostCap, float64(r.Spent)/1e6, f.CapUSD)
		}
		if f.FirstTurn {
			return r, nil
		}
		// The rules notices this chat showed, by id: what a confirm may agree to.
		notices := map[string]bool{}
		for _, c := range th.Cards {
			if c.Session == session && c.Card.Type == "notice" {
				notices[c.Card.ID] = true
			}
		}
		if r.Told.next(f.Answer, th, session) {
			if err := chat.Send(ctx, session, f.Answer.toShown()); err != nil {
				return r, err
			}
			continue
		}
		if declined != "" {
			// The chat every device reads: the declined card is answered there, also while another card waits.
			if !slices.ContainsFunc(th.Cards, func(c weeklyThreadCard) bool { return c.showing() == declined && c.Answered }) {
				return r, fmt.Errorf("%w: the declined card still reads open", errNoNotKept)
			}
			declined, r.SaidNo = "", true
			if err := chat.Send(ctx, session, f.No); err != nil {
				return r, err
			}
			continue
		}
		acted := false
		for _, c := range th.Cards {
			if !c.toRead(session) || answered(c) {
				continue
			}
			stale := false
			switch c.Card.Type {
			case "approval", "sign_in":
				if r.Told.left[c.Card.ID] {
					continue
				}
				if f.No != "" && !r.SaidNo && c.Card.Type == "approval" {
					if err := declineCard(ctx, chat, cloud, phone, c); err != nil {
						return r, err
					}
					declined = c.showing()
					break
				}
				// Only a grant the setup agent asked for is approved, and so taken
				// away after: any other is someone else's, and the run stops
				// before the phone acts. It's recorded before the phone acts on
				// it, so a connect that fails half-way is still taken away.
				if c.Card.Grant != "" {
					asked, err := phone.Asked(ctx, c.Card.Grant)
					if err != nil {
						return r, fmt.Errorf("reading the setup agent's asked grants: %w", err)
					}
					if !asked {
						return r, errNotAsked
					}
					r.Grants = append(r.Grants, c.Card.Grant)
				}
				if at, can := phone.(weeklySignsIn); can && c.Card.Type == "sign_in" {
					ours, err := at.SignInTo(ctx, c.Card.Grant)
					if err != nil {
						return r, fmt.Errorf("signing in at the app: %w", err)
					}
					if ours {
						if err := chat.Answer(ctx, c.Card.ID, json.RawMessage(signedIn), session); err != nil {
							return r, err
						}
						break
					}
				}
				answer, err := approveCard(ctx, cloud, phone, weeklyShown{ID: c.Card.ID, Session: session, Grant: c.Card.Grant, Draft: c.Card.Draft, Tools: c.Tools, SignsCard: c.Signs}, tenant, f.Job)
				if errors.Is(err, errNotWaiting) {
					stale = true // Coach showed it again since: read the chat, as the app does
					break
				}
				if f.InWords && errors.Is(err, errTurnedDown) {
					// The person sees a card that failed, and Coach, who was told, goes on: so does the run, and counts it.
					r.TurnedDown = append(r.TurnedDown, answer)
					break
				}
				if err != nil {
					return r, err
				}
				if !strings.HasSuffix(answer, toolsNext) { // signed in alone: nothing was approved yet
					r.Approvals = append(r.Approvals, answer)
					if f.Changes {
						kept.approvedAt(th)
					}
				}
			case "questions":
				raw, err := json.Marshal(f.Answer.typed(c.Card, f.Answer.ahead(f.Fact)))
				if err != nil {
					return r, err
				}
				if err := chat.Answer(ctx, c.Card.ID, raw, session); err != nil {
					return r, err
				}
				saidFact = true
			case "confirm":
				// A Start is tapStart's, when the plan asks for it: never a choice among others.
				if startOption(c.Card) != "" || inWords[c.Card.ID] || !f.Answer.taps(c.Card, th, session) {
					continue
				}
				// A yes or no that agrees to no rules is a question: its yes isn't the script's to give, and its no
				// would say what the person never said. They answer it in their own words.
				if f.InWords && c.Card.Agrees == "" && slices.ContainsFunc(c.Card.Options, agreeing) {
					inWords[c.Card.ID], saidFact = true, true
					if err := chat.Send(ctx, session, f.Answer.ahead(f.Fact)); err != nil {
						return r, err
					}
					acted = true
					break
				}
				pick, err := scriptedChoice(c.Card, notices)
				if err != nil {
					return r, err
				}
				tap := weeklyTap{Card: c.Card.ID, Words: pick.Label}
				if approvalish.MatchString(pick.Label) || approvalish.MatchString(pick.Value) {
					tap.Agrees = c.Card.Agrees
				}
				r.Taps = append(r.Taps, tap)
				b, _ := json.Marshal(pick.Value)
				if err := chat.Answer(ctx, c.Card.ID, b, session); err != nil {
					return r, err
				}
			case "result":
				if c.Card.Taf != nil {
					r.Taf = c.Card.Taf.Agent
				}
				if f.Changes && c.Card.Taf != nil && c.Card.Taf.Improves != "" {
					r.Improves = true
					return r, nil
				}
				if len(r.Approvals) == 0 && !f.GoesOn {
					return r, errors.New("Coach handed a taf over with no approval through the component route")
				}
				return r, nil
			default:
				continue
			}
			acted = true
			if !stale {
				given[c.showing()] = true
			}
			break
		}
		if !acted && slices.ContainsFunc(th.Cards, func(c weeklyThreadCard) bool { return c.toRead(session) && given[c.showing()] }) {
			// Every open card has its answer: Coach goes on from it, and nothing is said twice.
			if err := wait(ctx); err != nil {
				return r, err
			}
			continue
		}
		if !acted && len(inWords) > 0 && len(th.Said) > 0 && th.Said[len(th.Said)-1].From == "owner" {
			// They've just answered a card in words, and it still reads open: Coach hasn't begun, so nothing is said twice.
			if err := wait(ctx); err != nil {
				return r, err
			}
			continue
		}
		if !acted && f.Changes && len(r.Approvals) > 0 && len(th.Said) > 0 && th.Said[len(th.Said)-1].From != "owner" {
			if th.Behind {
				return r, errNothingAfter
			}
			return r, nil
		}
		if !acted {
			if f.Changes && toldFact {
				return r, errAskedAgain
			}
			if toldFact || saidFact {
				r.Again++
				if f.InWords {
					return r, errSaidItAlready
				}
			}
			toldFact = true
			// Coach asked in words: the owner gives the one fact, never a yes.
			if err := chat.Send(ctx, session, f.Answer.ahead(f.Fact)); err != nil {
				return r, err
			}
		}
	}
	if len(r.Approvals) == 0 {
		return r, errNoCard
	}
	return r, fmt.Errorf("no taf handed over in %d turns", f.MaxTurn)
}

// toRead is whether a card of this chat still has something for the run: one
// nobody answered, or a finished taf's. tafs cloud answers that one itself, as
// soon as it has set the taf up, so the run mostly finds it answered.
func (c weeklyThreadCard) toRead(session string) bool {
	return c.Session == session && (!c.Answered || c.Card.Type == "result")
}

// showing is one time Coach showed a card. A card shown again under its id is another showing, and asks again; one that
// stays open while Coach says more, or while its words are served anew, is still the one the person answered.
func (c weeklyThreadCard) showing() string { return fmt.Sprintf("%s %s %d", c.Card.ID, c.Run, c.Seq) }

// unheard is whether the chat's last word is the person's, with nothing shown
// after it that waits for them: Coach hasn't begun on it yet, however idle the
// chat looks. A chat read before its first message is kept has no words at all,
// and Coach hasn't begun on that one either: a second message sent then starts
// a turn of its own, which can't see the first (run 51159903422).
func (th weeklyThread) unheard() bool {
	return th.Behind || (len(th.Said) == 0 || th.Said[len(th.Said)-1].From == "owner") &&
		!slices.ContainsFunc(th.Cards, func(c weeklyThreadCard) bool { return !c.Answered })
}

// keptChat is Coach's chat with what the person sent kept in mind. A read made right after a message can come from before
// it: Coach then looks idle, with its own words last, and a second message would start a run beside the first, which can't
// see it (run 51502741111). Such a read is marked Behind, and waited out.
type keptChat struct {
	weeklyChat
	seen, sent int             // the person's messages as last read, and with those sent since
	before     map[string]bool // the messages that stood there at the last yes of a change; nil when there was none
}

// approvedAt keeps what was already said when a card was approved. Until something else is said last, with no card open, a
// read may come from between the tap and Coach's going on: Coach looks idle there, and its last words are from before the
// yes. They're told by their ids, since the server takes some messages away once a card is answered.
func (c *keptChat) approvedAt(th weeklyThread) {
	c.before = map[string]bool{}
	for _, id := range th.IDs {
		c.before[id] = true
	}
}

func (c *keptChat) Send(ctx context.Context, session, text string) error {
	if err := c.weeklyChat.Send(ctx, session, text); err != nil {
		return err
	}
	c.sent = max(c.seen, c.sent) + 1
	return nil
}

func (c *keptChat) Thread(ctx context.Context, session string) (weeklyThread, error) {
	th, err := c.weeklyChat.Thread(ctx, session)
	n := ownerLines(th)
	c.seen, th.Behind = n, th.Behind || n < c.sent
	if c.before != nil && !slices.ContainsFunc(th.Cards, func(k weeklyThreadCard) bool { return !k.Answered }) &&
		(len(th.IDs) == 0 || c.before[th.IDs[len(th.IDs)-1]]) {
		th.Behind = true
	}
	return th, err
}

// buttonReads is how many times in a row a card with nothing to sign is read
// again before it's tapped as it is: tafs cloud then answers it with no step.
const buttonReads = 12

// signable is the chat once Coach has stopped, and once no approval the person
// still has to answer is drawn without its button, and how many reads that
// took. They can't sign such a card either: the app reads the chat again, and
// the button comes. One they answered has none any more, and none is coming.
func signable(ctx context.Context, chat weeklyChat, session string, answered func(weeklyThreadCard) bool, wait func(context.Context) error) (weeklyThread, int, error) {
	th, err := settled(ctx, chat, session, wait)
	for late := 0; ; late++ {
		if err != nil || late >= buttonReads || !slices.ContainsFunc(th.Cards, func(c weeklyThreadCard) bool { return c.NoButton && c.toRead(session) && !answered(c) }) {
			return th, late, err
		}
		if err := wait(ctx); err != nil {
			return th, late, err
		}
		th, err = settled(ctx, chat, session, wait)
	}
}

// startReads is how many reads in a row an unheard message is given to start.
const startReads = 12

// settled waits until Coach isn't at work in the chat, and has begun on what
// was said last.
func settled(ctx context.Context, chat weeklyChat, session string, wait func(context.Context) error) (weeklyThread, error) {
	for idle := 0; ; idle++ {
		th, err := chat.Thread(ctx, session)
		if err != nil {
			return th, fmt.Errorf("reading Coach's chat: %w", err)
		}
		if th.Working {
			idle = 0
		} else if !th.unheard() || idle >= startReads {
			return th, nil
		}
		if err := wait(ctx); err != nil {
			return th, err
		}
	}
}

// agreeing is whether an option says yes.
func agreeing(o option) bool {
	return approvalish.MatchString(o.Label) || approvalish.MatchString(o.Value)
}

// scriptedChoice is the owner's tap on a confirm card. An
// agreeing option is tapped only when the card agrees to a rules notice this
// chat showed (its agrees names a notice among the chat's own cards), as the
// app does on the owner's tap. Otherwise the first option that doesn't agree;
// and when every option agrees, the run fails: the only approval of a write
// or a grant is the approval route.
func scriptedChoice(c component, notices map[string]bool) (option, error) {
	if c.Agrees != "" && notices[c.Agrees] {
		for _, o := range c.Options {
			if agreeing(o) {
				return o, nil
			}
		}
	}
	for _, o := range c.Options {
		if !agreeing(o) {
			return o, nil
		}
	}
	return option{}, errInWords
}

// pollWait is the wait between reads of a chat at work.
func pollWait(d time.Duration) func(context.Context) error {
	return func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
			return nil
		}
	}
}

// weeklyCleanup takes away what the run recorded: each grant it approved
// (only grants the setup agent asked for are recorded) is disconnected, and
// each taf Coach handed over is archived only if the run made it, that is it
// wasn't on the account (before) when the run began. It returns how many it
// took away.
func weeklyCleanup(r weeklyResult, before map[string]bool, log io.Writer, disconnect, archive func(string) error) int {
	mine := 0
	for _, g := range r.Grants {
		if err := disconnect(g); err != nil {
			fmt.Fprintf(log, "  cleanup: a grant this run asked for wasn't disconnected (%v)\n", err)
			continue
		}
		mine++
	}
	for _, taf := range []string{r.Taf, r.Another} {
		switch {
		case taf == "":
		case before[taf]:
			fmt.Fprintln(log, "  cleanup: the taf Coach handed over was on the account before this run, so it's left as it is")
		default:
			if err := archive(taf); err != nil {
				fmt.Fprintf(log, "  cleanup: a taf this run made wasn't taken away (%v)\n", err)
			} else {
				mine++
			}
		}
	}
	return mine
}
