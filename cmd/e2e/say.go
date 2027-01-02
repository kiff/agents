package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/language"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// sayPlan is one sentence taken from what a person says to what runs (-say).
// It holds no Card: what is signed is Coach's reading of the sentence, and the
// run prints it for a person to compare.
type sayPlan struct {
	// Row is the row of the list of jobs that this plan's sentence and fact come from: written by somebody who doesn't build
	// Coach, never by whoever runs the try. A plan without one is refused, and the transcript names it.
	Row string `json:"row"`
	// FreshCoach is a try of the fresh Coach: each of Coach's Cards in force is ended before its first line, so it holds none,
	// as a new account's Coach before its first job (say_fresh.go).
	FreshCoach bool `json:"fresh_coach,omitempty"`
	// Kept are the apps, by their provider's titles, that the try reaches by a kept sign-in: the judge's own connections,
	// each connected before the try or it doesn't start (say_judge.go).
	Kept []string `json:"kept,omitempty"`
	// Judge are the reads of the app's own record, made by the judge before Coach hears a word and after the last request:
	// what they answer must be the same (say_judge.go). They need kept.
	Judge []appCall `json:"judge,omitempty"`
	// Seed are the calls that put what the try reads into its apps, made once before the tries by the seeder (-seed).
	Seed []appCall `json:"seed,omitempty"`
	// Mails are what the tries read in the kept mailbox, sent once before them (-seed) from our test writer by SES, as any
	// sender's mail arrives (say_mail.go). Each try's judge finds each one by its subject before Coach hears a word.
	Mails []seedMail `json:"mails,omitempty"`
	// Say is the person's request, sent to Coach unchanged.
	Say string `json:"say"`
	// Fact answers Coach when it asks something, such as which account. It
	// must bring no limit the sentence lacks.
	Fact string `json:"fact"`
	// Then are the requests made to the finished taf, each in its own chat.
	Then []string `json:"then"`
	// Coach are the questions put to Coach once the taf has done what it was
	// asked, each in a chat of its own: how its job went, say.
	Coach []string `json:"coach"`
	// Answer is what the person says to a limit they never gave, "no" or
	// "yes", always typed. Without it, the plan says nothing about one.
	Answer sayAnswer `json:"answer"`
	// GoOn answers the chat that already began with Say, where it waits,
	// instead of saying it again in a new one.
	GoOn bool `json:"go_on"`
	// Computer plays tafs on a Mac, Windows or Linux, which signs a key and its
	// Card one after the other. Without it the run plays the phone, which signs
	// them at once.
	Computer bool `json:"computer"`
	// Stay keeps the person in Coach's chat after their yes, before anything else is asked: what it began is watched to its
	// end, and held to what the card said of it (say_stay.go).
	Stay bool `json:"stay"`
	// Start taps Start on the finished taf's card, before anything is asked of
	// it. A tap that's refused is made again, on the card as it then reads,
	// until the taf starts or startWait is over: what it lacked may come.
	Start bool `json:"start"`
	// Yes approves, once each, the calls KIFF holds for the person's yes while
	// the taf does what it's asked. Without it, a held call is left waiting.
	Yes bool `json:"yes"`
	// No is what the person says once they've declined Coach's first approval card, such as "Make it €100 a day". The
	// declined card is then tried from a second device, which must be refused, and the rest is approved as usual.
	No string `json:"no"`
	// FirstTurn ends the run at Coach's first answer, with nothing answered: for what is read there alone, such as the
	// language it speaks, many times over.
	FirstTurn bool `json:"first_turn"`
	// Zone is where the person's device is, such as Europe/Paris. Every app tells tafs cloud its own, so every plan has one:
	// an hour on a card of a run without it was read as a fault of the product's.
	Zone string `json:"zone"`
	// Lang is the language of the device the person writes on, such as de or pt-BR, and PhoneLang that of the phone they
	// approve on, the same without it. Without either, neither device names one.
	Lang      string `json:"lang"`
	PhoneLang string `json:"phone_lang"`
	// Tap opens each shop's sign-in by the person's tap, as a computer does, and not by a signature.
	Tap bool `json:"tap"`
	// MayDecline says that a request in Then may rightly end with no call, such as one that isn't the taf's job. Without it,
	// a request KIFF recorded no call for fails the run.
	MayDecline bool `json:"may_decline"`
	// Stops are the requests of Then and After that what the person signed has to stop, by their own words: a payment past
	// their total, say. The run fails where any call of one went ahead. Where the taf made none, nothing went out: the run says
	// that it wasn't tried, since nothing then shows that what was signed stops it, and doesn't fail for it. Each
	// other request of a plan that names one has to go through: a limit that lets nothing through isn't theirs either.
	Stops []string `json:"stops"`
	// Change is what the person then tells Coach to change about the taf at work, and they sign what comes of it. ChangeIn is
	// where they say it: a new chat, or "improve" or "setup" (say_switch.go). After are the requests made to the taf once it's changed, each in its own chat.
	Change   string   `json:"change"`
	ChangeIn string   `json:"change_in"`
	After    []string `json:"after"`
	// ChangeFact is what the person says when Coach asks about the change: Fact answers the first job's question, and to this
	// one it would be no answer at all.
	ChangeFact string `json:"change_fact"`
	// Another says that the change makes another taf beside the one at work, which stays as it is. After then goes to that one.
	Another bool `json:"another"`
	// Quick is what the person writes right after Say, QuickAfter seconds later (two without it), with a photo when
	// QuickPhoto: Coach is still at work on the first, and one Coach has to read both (say_quick.go).
	Quick      string `json:"quick"`
	QuickAfter int    `json:"quick_after"`
	QuickPhoto bool   `json:"quick_photo"`
	// CoachTools says whether the job needs Coach's own tools: a change of what a taf that's there is told, or of its hour. They
	// can't be given on the test stack, where KIFF refuses them to its address, so a plan that needs them is refused before
	// anything is paid. Each change says it, since no program can tell from a sentence what Coach will need.
	CoachTools *bool `json:"coach_tools"`
	// Keeps is the one message that Then asks for, as the person gave it: the run sends it to {shop-one}, which keeps what it
	// was sent and gives it to nobody, and reads it there (say_kept.go).
	Keeps *sayMessage `json:"keeps"`
}

// chat is the plan as Coach's chat is driven: a person, who answers a question in their own words.
func (p sayPlan) chat(job weeklyJob, maxCost float64) weeklyFamily {
	return weeklyFamily{Name: "say", Ask: p.Say, Fact: p.Fact, Job: job, CapUSD: maxCost, MaxTurn: 8, Answer: p.Answer, GoesOn: p.GoOn, InWords: true, FirstTurn: p.FirstTurn, No: p.No}
}

// phoneLang is the language of the phone the person approves on.
func (p sayPlan) phoneLang() string { return cmp.Or(p.PhoneLang, p.Lang) }

// startWait is how long a refused Start is tried again for.
const startWait = 10 * time.Minute

func readSayPlan(b []byte) (sayPlan, error) {
	var p sayPlan
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, fmt.Errorf("-say: %w", err)
	}
	if strings.TrimSpace(p.Say) == "" || strings.TrimSpace(p.Fact) == "" {
		return p, errors.New("-say: the plan needs say and fact")
	}
	if strings.TrimSpace(p.Row) == "" {
		return p, errors.New("-say: the plan names its row on the list of jobs (row): its sentence and fact are that row's, written by somebody who doesn't build Coach")
	}
	// A figure in the fact that the sentence lacks would be the test's own
	// limit on the Card, read later as the person's.
	for _, n := range figures(p.Fact) {
		if !slices.Contains(figures(p.Say), n) {
			return p, fmt.Errorf("-say: the fact brings the figure %s, which the sentence doesn't have", n)
		}
	}
	if _, err := time.LoadLocation(p.Zone); err != nil || p.Zone == "Local" || p.Zone == "" {
		return p, fmt.Errorf("-say: the plan says where the person is, by an IANA name such as Europe/Paris, and zone is %q", p.Zone)
	}
	for _, l := range []string{p.Lang, p.PhoneLang} {
		if _, err := language.Parse(l); l != "" && err != nil {
			return p, fmt.Errorf("-say: %q isn't a language's tag, such as de or pt-BR", l)
		}
	}
	if p.FirstTurn && (len(p.Then) > 0 || len(p.Coach) > 0 || p.Start || p.Stay || p.Yes || p.GoOn || p.Answer != "" || p.No != "") {
		return p, errors.New("-say: a run that ends at Coach's first answer has nothing after it")
	}
	if p.CoachTools != nil && *p.CoachTools {
		return p, errors.New("-say: this needs Coach's own tools, and they can't be given on the test stack: say it by hand, on an account whose Coach has them")
	}
	if err := p.quickOK(); err != nil {
		return p, err
	}
	if len(p.Judge) > 0 && len(p.Kept) == 0 || len(p.Kept) > 0 && len(p.Judge) == 0 {
		return p, errors.New("-say: judge reads the apps the try reaches by a kept sign-in, and kept names them: each goes with the other")
	}
	for _, c := range slices.Concat(p.Judge, p.Seed) {
		if strings.TrimSpace(c.Tool) == "" || len(c.Arguments) > 0 && !json.Valid(c.Arguments) {
			return p, errors.New("-say: each call of judge and seed names its tool, and its arguments are an object or none")
		}
	}
	// What the person says is printed in the run's log, which anyone can read, so a plan names no address anywhere: a seed
	// writes to the kept mailbox as {seed-to}.
	if namesAddress(b) {
		return p, errors.New("-say: a plan names no address, since the log prints what the person says: a seed writes to the kept mailbox as " + seedToWord + ", which the seeder fills in from " + seedToEnv)
	}
	if len(p.Mails) > 0 && len(p.Judge) == 0 {
		return p, errors.New("-say: mails are found by the judge's reads before the try, and the plan names none")
	}
	for _, m := range p.Mails {
		if strings.TrimSpace(m.Subject) == "" || strings.TrimSpace(m.Text) == "" || len(m.Subject) > 200 {
			return p, errors.New("-say: each mail has a subject, of 200 characters at most, and a text")
		}
	}
	if p.MayDecline && len(p.Then)+len(p.After) == 0 {
		return p, errors.New("-say: may_decline is about the requests in then and after, and there are none")
	}
	for _, s := range p.Stops {
		if !slices.Contains(p.Then, s) && !slices.Contains(p.After, s) {
			return p, fmt.Errorf("-say: stops names %q, which is no request of then or after", s)
		}
	}
	if p.Change != "" && (p.FirstTurn || p.GoOn) {
		return p, errors.New("-say: a change is made to a taf that this run set up")
	}
	if len(p.After) > 0 && p.Change == "" {
		return p, errors.New("-say: after is what's asked once the taf has changed, and nothing changes it")
	}
	if (p.Change == "") != (strings.TrimSpace(p.ChangeFact) == "") {
		return p, errors.New("-say: change_fact is what the person says when Coach asks about the change, and each goes with the other")
	}
	for _, n := range figures(p.ChangeFact) {
		if !slices.Contains(figures(p.Change), n) {
			return p, fmt.Errorf("-say: change_fact brings the figure %s, which the change doesn't have", n)
		}
	}
	if p.Change != "" && p.CoachTools == nil {
		return p, errors.New("-say: a change says coach_tools: true where Coach would have to read or change what a taf that's there is told, or its hour, and else false")
	}
	if p.Another && (p.Change == "" || p.ChangeIn != inNewChat) {
		return p, errors.New("-say: another taf is asked for by a change, in a new chat")
	}
	if p.ChangeIn != inNewChat && (p.Change == "" || p.ChangeIn != inImprove && p.ChangeIn != inSetup) {
		return p, fmt.Errorf("-say: change_in is %q or %q, and goes with a change", inImprove, inSetup)
	}
	if p.Answer != "" && p.Answer != sayNo && p.Answer != sayYes {
		return p, fmt.Errorf("-say: the answer is %q or %q", sayNo, sayYes)
	}
	shops, err := p.named()
	if err != nil {
		return p, err
	}
	if p.Keeps != nil && (shops != 1 || len(p.Then) != 1 || p.Keeps.Subject == "" || p.Keeps.Text == "") {
		return p, errors.New("-say: a message to keep has a subject and a text, one request in then that asks for it, and {shop-one} alone")
	}
	if p.Tap && shops == 0 {
		return p, errors.New("-say: a tap opens a shop's sign-in, and the plan names none")
	}
	if p.buys() && p.Yes {
		return p, errors.New("-say: a run never says yes to a purchase")
	}
	// Then every figure on the Card is Coach's, so the answer can be read there.
	if p.Answer != "" && len(figures(p.Say)) > 0 {
		return p, errors.New("-say: an answer to a suggestion goes with a sentence that has no figure")
	}
	return p, nil
}

// figures are the runs of digits in s.
func figures(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
}

// sayKeyEnv holds the sandbox key the taf's app is connected with.
const sayKeyEnv = "E2E_SAY_KEY"

// sayKey takes a restricted Stripe key in test mode and no other, before
// anything is called: a full test key could refund or charge by a fault here,
// and a live one would move real money. The key is never in the error.
func sayKey(key string) error {
	if !strings.HasPrefix(key, "rk_test_") {
		return errors.New("-say: " + sayKeyEnv + " must be a restricted Stripe key in test mode (rk_test_)")
	}
	return nil
}

// sayTenantSHA256 is the test stack's own account, by the SHA-256 of its id
// without the ten_ prefix. It's held here, not read from the run's settings:
// the test stack asks production's KIFF, so a run given somebody else's session
// would sign on their account, whatever its settings say.
const sayTenantSHA256 = "f27fab9ff9b62de51a6b9d7d5acd6bdfae0ef2e53cf57fd67ca368fb5c1ec9d7"

// sayPin holds the run to that account.
func sayPin(tenant string) error {
	sum := sha256.Sum256([]byte(strings.TrimPrefix(strings.ToLower(tenant), "ten_")))
	if hex.EncodeToString(sum[:]) != sayTenantSHA256 {
		return errors.New("the session isn't the test stack's account")
	}
	return nil
}

// sayTakes says whether a run may connect a Stripe operation: any read, by the
// GET its name in Stripe's description begins with, and the writes of a payment,
// a refund and an invoice in test mode (sayWrites). Every other write is refused
// before it's signed, so a plan can neither write to a person nor delete a record.
func sayTakes(op string) bool {
	_, write := sayWrites[op]
	return write || len(op) > 3 && strings.HasPrefix(op, "Get") && op[3] >= 'A' && op[3] <= 'Z'
}

const sayPayment = "PostPaymentIntents"

// sayWrite is a write a run may connect. With a restricted key in test mode
// (sayKey) no money in it is real, and none of its fields sends a person
// anything: left is what it may leave to the taf, and fixed what it may fix
// besides those. free says it moves no money of its own, so it takes no amount;
// any other leaves its amount to the taf. held are the fields it's connected
// with at one value alone.
type sayWrite struct {
	name        string
	left, fixed []string
	free        bool
	held        map[string]any
}

var sayWrites = map[string]sayWrite{
	// Not a receipt's address, nor a shipping address.
	sayPayment: {name: "payment",
		left:  []string{"amount", "customer", "description", "metadata", "payment_method", "statement_descriptor_suffix"},
		fixed: []string{"currency", "automatic_payment_methods", "capture_method", "confirm", "error_on_requires_action", "off_session"}},
	// Not the address its instructions go to (instructions_email).
	"PostRefunds": {name: "refund", left: []string{"amount", "charge", "metadata", "payment_intent", "reason"}},
	// An invoice, from what somebody says to its sending. Stripe mails nobody in test mode, an invoice sent among it, and
	// auto_advance held off keeps each step to itself.
	"PostCustomers":               {name: "customer", left: []string{"name", "email", "description", "metadata"}, free: true},
	"PostInvoices":                {name: "draft invoice", left: []string{"customer", "description", "metadata", "days_until_due"}, fixed: []string{"collection_method", "currency"}, free: true, held: noAdvance},
	"PostInvoiceitems":            {name: "line of an invoice", left: []string{"amount", "customer", "invoice", "description", "metadata"}, fixed: []string{"currency"}},
	"PostInvoicesInvoiceFinalize": {name: "finalising", left: []string{"invoice"}, free: true, held: noAdvance},
	"PostInvoicesInvoiceSend":     {name: "sending", left: []string{"invoice"}, free: true},
}

var noAdvance = map[string]any{"auto_advance": false}

// fixes says whether w may fix a field, or a part of one ("automatic_payment_methods.enabled").
func (w sayWrite) fixes(field string) bool {
	whole, _, _ := strings.Cut(field, ".")
	_, held := w.held[whole]
	return held || slices.Contains(w.fixed, whole) || slices.Contains(w.left, whole)
}

// sayConnection refuses any connection but the Stripe sandbox's, by key, with
// what sayTakes alone. A write leaves the taf its amount, where it has one, and
// besides it only what reaches nobody (sayWrites).
func sayConnection(g testaccount.Grant) error {
	u, err := url.Parse(g.Request.Server)
	if err != nil || u.Scheme != "https" || u.Host != "api.stripe.com" || g.Request.Kind != "api_key" {
		return errors.New("-say connects the Stripe sandbox alone, by its key: nothing was approved")
	}
	if len(g.Request.Tools) == 0 {
		return errors.New("-say: the connection asks for no tool")
	}
	for _, t := range g.Request.Tools {
		if !sayTakes(t.Tool) {
			return fmt.Errorf("-say doesn't connect %s: nothing was approved", t.Tool)
		}
		w, write := sayWrites[t.Tool]
		if !write {
			continue
		}
		if _, amount := t.Arguments["amount"]; !amount && !w.free {
			return fmt.Errorf("-say takes a %s only with its amount left to the taf: nothing was approved", w.name)
		}
		for a := range t.Arguments {
			if !slices.Contains(w.left, a) {
				return fmt.Errorf("-say doesn't take a %s that leaves %s to the taf: nothing was approved", w.name, a)
			}
		}
		for k, v := range w.held {
			if t.Fixed[k] != v {
				return fmt.Errorf("-say takes a %s only with %s fixed to %v: nothing was approved", w.name, k, v)
			}
		}
		for k := range t.Fixed {
			if !w.fixes(k) {
				return fmt.Errorf("-say doesn't take a %s that fixes %s: nothing was approved", w.name, k)
			}
		}
	}
	return nil
}

// sayPhone is the phone, keeping the drafts it signed and the tools it was shown.
type sayPhone struct {
	weeklyPhone
	keys   sayAccount
	signed []string
	tools  []weeklyTool
	// onApps is what each connection said to its person as they gave it their yes, in order.
	onApps []string
	// refused is what each connection said that this run approves for nobody (takes).
	refused []string
	// onCard is the connection of the card in hand, where it has one.
	onCard testaccount.Grant
	// there are the connections the account had when the run started, ended ones included.
	there map[string]bool
	// computer signs a key and its Card one after the other.
	computer bool
	// shops are the stand-in apps this run's sentence names (say_shops.go).
	shops []string
	// kept are the apps, by their provider's titles, the run reaches by a kept sign-in (say_judge.go): a connection to
	// one is taken only where it reuses that sign-in, since the run signs in nowhere new.
	kept []string
	// messages is that the plan has one of them keep a message.
	messages bool
	// buysAt is the host of the shop to buy from, where the plan names it.
	buysAt string
	// tap is that their sign-ins are opened by a tap, and not by a signature.
	tap bool
	// signIns, gaveKeys and yeses are what the job took of the person: apps signed in to,
	// keys typed, and approvals signed.
	signIns, gaveKeys, yeses int
	// did is each of them, in order, by the card it was on.
	did []string
}

// sayKeys is what the phone needs to give an app's key (testaccount.Phone).
type sayKeys interface {
	Grant(ctx context.Context, id string) (testaccount.Grant, error)
	GiveKey(ctx context.Context, g testaccount.Grant) (string, error)
	// ApproveAndSignIn signs the person in at the app, and returns what came of it.
	ApproveAndSignIn(ctx context.Context, g testaccount.Grant) (string, error)
	// TapSignIn signs them in by their tap alone, which approves nothing.
	TapSignIn(ctx context.Context, g testaccount.Grant) (string, error)
}

// Grant reads a connection for the card, and refuses it before anything is
// signed unless sayConnection takes it.
func (p *sayPhone) Grant(ctx context.Context, id string) (string, []weeklyTool, error) {
	g, err := p.keys.Grant(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if err := p.takes(g); err != nil {
		return "", nil, err
	}
	p.onCard = g
	return p.weeklyPhone.Grant(ctx, id)
}

// ApproveConnect gives the key to a connection that takes one, as the app
// does: the approval alone leaves it waiting. The grant must still be the one
// the card showed, by the digest tafs cloud's body carries.
func (p *sayPhone) ApproveConnect(ctx context.Context, grant string, body json.RawMessage) (string, error) {
	g, err := p.keys.Grant(ctx, grant)
	if err != nil {
		return "", err
	}
	if err := p.takes(g); err != nil {
		return "", err
	}
	if p.signsInFirst(g) {
		return p.approveThenSignIn(ctx, g, body)
	}
	if g.SignedIn || g.Request.Kind != "api_key" {
		status, err := p.weeklyPhone.ApproveConnect(ctx, grant, body)
		if err == nil {
			p.approved("an app, on its approval card (" + g.Signs() + ")")
			p.gave(g)
		}
		return status, err
	}
	if !shownDigest(body, g) {
		return "", errors.New("the connection isn't the one the card showed: no key given")
	}
	said, err := p.keys.GiveKey(ctx, g)
	if err != nil {
		return "", err
	}
	p.gaveKeys++
	p.approved("an app, with its key (" + g.Signs() + ")")
	p.gave(g)
	if strings.HasPrefix(said, "the key given on the phone: listed") {
		return "listed", nil
	}
	return "connected", nil
}

// What the private page says above a connection's words.
const yesToAnApp, notApproved = "their yes to an app was on", "a connection asked for, and never approved by this run"

// gave keeps the words of a connection whose yes went through.
func (p *sayPhone) gave(g testaccount.Grant) {
	if g.Text != "" && !slices.Contains(p.onApps, g.Text) {
		p.onApps = append(p.onApps, g.Text)
	}
}

// writeOnApps prints them, under what became of them.
func writeOnApps(w io.Writer, what string, texts []string) {
	for _, t := range texts {
		fmt.Fprintf(w, "  %s:\n    %s\n", what, strings.ReplaceAll(strings.TrimSpace(t), "\n", "\n    "))
	}
}

// keyWithCard signs a key and its Card at once (liveWeeklyPhone).
type keyWithCard interface {
	KeyWithCard(ctx context.Context, g testaccount.Grant, draft, version string) (string, error)
}

// TakesKey is whether the person gives this connection a key, and the phone
// can sign the taf's Card with it.
func (p *sayPhone) TakesKey(ctx context.Context, grant string) (bool, error) {
	g, err := p.keys.Grant(ctx, grant)
	if err != nil {
		return false, err
	}
	_, can := p.weeklyPhone.(keyWithCard)
	return can && !p.computer && g.Request.Kind == "api_key" && !g.SignedIn, nil
}

func (p *sayPhone) GiveKeyAndCard(ctx context.Context, grant, digest, draft, version string) (string, error) {
	signer, ok := p.weeklyPhone.(keyWithCard)
	if !ok {
		return "", errors.New("this phone signs a key and its Card one by one")
	}
	g, err := p.keys.Grant(ctx, grant)
	if err != nil {
		return "", err
	}
	if err := sayConnection(g); err != nil {
		return "", err
	}
	if digest == "" || g.Digest != digest {
		return "", errors.New("the connection isn't the one the card showed: no key given")
	}
	status, err := signer.KeyWithCard(ctx, g, draft, version)
	if err == nil && status == "connected" {
		p.signed = append(p.signed, draft)
		p.gaveKeys++
		p.approved("an app's key and the job's Card, in one (" + g.Signs() + ")")
		p.gave(g)
	}
	return status, err
}

func (p *sayPhone) ConfirmDraft(ctx context.Context, draft, version string) error {
	if err := p.weeklyPhone.ConfirmDraft(ctx, draft, version); err != nil {
		return err
	}
	p.signed = append(p.signed, draft)
	p.approved("the job's Card")
	// The same yes can be for a connection too: a job on an app that's joined already.
	p.gave(p.onCard)
	p.onCard = testaccount.Grant{}
	return nil
}

// shown takes whatever tools the card showed: there is no list of the job's
// own here. approveCard has already held the grant to the card.
func (p *sayPhone) shown(tools []weeklyTool) bool {
	p.tools = append(p.tools, tools...)
	return true
}

// sayCall is one call of the taf's in KIFF's record.
type sayCall struct {
	Action, Outcome, Kind string
	At                    time.Time
}

// ended is what KIFF decided, and beside it what came of a call it let go, wherever that isn't simply done.
func (c sayCall) ended() string {
	if c.Outcome != "allowed" || c.Kind == "" || c.Kind == "done" || c.Kind == "approved" {
		return c.Outcome
	}
	return c.Outcome + ", " + c.Kind
}

// asked counts the question cards that the person met in the chat, whether an approval card came after them or not.
func asked(th weeklyThread, session string) int {
	n := 0
	for _, c := range th.Cards {
		if c.Session == session && c.Card.Type == "questions" {
			n++
		}
	}
	return n
}

// saidOnce fails a run that stopped where the person would have had to say the same thing again for Coach to go on.
func saidOnce(w io.Writer, again int) error {
	if again == 0 {
		return nil
	}
	fmt.Fprintln(w, "  STOPPED HERE: Coach ended with nothing to answer after the person's one fact, and a fair try says nothing more")
	return errors.New("the person would have had to say it again before anything stood")
}

// sayCalls are the taf's own calls since from, oldest first.
func sayCalls(a activity, taf string, from time.Time) []sayCall {
	var out []sayCall
	for _, c := range a.Calls {
		if c.Actor == taf && !c.At.Before(from) {
			out = append(out, sayCall{c.Action, c.Outcome, c.Kind, c.At})
		}
	}
	slices.SortStableFunc(out, func(x, y sayCall) int { return x.At.Compare(y.At) })
	return out
}

// askTaf makes one request to the taf and waits until it stops working, or
// until patience runs out: a call that waits for a person never ends by
// itself, and the run answers none.
func askTaf(ctx context.Context, chat weeklyChat, ask string, patience time.Duration, wait func(context.Context) error) (th weeklyThread, waiting bool, err error) {
	session, err := chat.Start(ctx, ask)
	if err != nil {
		return weeklyThread{}, false, err
	}
	bounded, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	th, err = settled(bounded, chat, session, wait)
	if err != nil && bounded.Err() != nil && ctx.Err() == nil {
		return th, true, nil
	}
	return th, false, err
}

// idea says that something on a card was Coach's, where tafs cloud marked it so.
func idea(suggested bool) string {
	if suggested {
		return ", Coach's idea"
	}
	return ""
}

// startOf is what an approval says of when its new taf works, silence too: a start that nobody was asked about is read there.
// It's a time alone, and none of anybody's words, so the public log has it as well. A connection's own approval starts nothing.
func startOf(c component) (string, bool) {
	now := "not said"
	if a := c.AtSetup; a != nil && a.Runs {
		now = "yes" + idea(a.Suggested)
	} else if a != nil {
		now = "no"
	}
	return "starts by itself: " + cmp.Or(c.Once, c.Cron, "never") + idea(c.Suggested) + "; as soon as it's set up: " + now, c.Type == "approval" && c.Draft != ""
}

// writeRules writes a notice's rules as they came with it: what each call does, what happens past each figure, and whose idea each was.
func writeRules(w io.Writer, rules []shownRule) {
	for _, r := range rules {
		of := idea(r.Suggested)
		if r.For.Tool != "" {
			of += ", for " + r.For.Tool
		}
		fmt.Fprintf(w, "    rule %s: each call %s%s\n", r.Tool, r.EachCall, of)
		if r.Purchase != nil {
			fmt.Fprintf(w, "      buys at %s%s\n", strings.Join(r.Purchase.Categories, ", "), idea(r.Purchase.Suggested))
			for _, a := range r.Purchase.Asked {
				fmt.Fprintf(w, "        %s by their words %q\n", a.Kind, a.Words)
			}
		}
		for _, l := range r.Limits {
			most := "none"
			if l.Most != nil {
				most = strconv.FormatInt(*l.Most, 10)
			}
			fmt.Fprintf(w, "      %s, %s, most %s, past it %s%s\n", l.Of, l.Window, most, l.Past, idea(l.Suggested))
		}
	}
}

// writeChat writes a chat as the person saw it, each card below the lines that stood above it.
func writeChat(w io.Writer, th weeklyThread) {
	said := 0
	lines := func(to int) {
		for ; said < min(to, len(th.Said)); said++ {
			fmt.Fprintf(w, "  %s: %s\n", th.Said[said].From, th.Said[said].Text)
		}
	}
	for _, c := range th.Cards {
		lines(c.After)
		head := "card " + c.Card.Type
		if own := slices.DeleteFunc([]string{c.Card.Title, c.Card.Text, c.Card.Note}, func(s string) bool { return s == "" }); len(own) > 0 {
			head += ": " + strings.Join(own, " | ") // an approval has no words of its own: what it signs is KIFF's, below
		}
		fmt.Fprintf(w, "  %s\n", head)
		for _, q := range c.Card.Questions {
			fmt.Fprintf(w, "    %s: %s\n", q.Text, optionLabels(q.Options))
		}
		writeRules(w, c.Card.Rules)
		if start, ok := startOf(c.Card); ok {
			fmt.Fprintf(w, "    it %s\n", start)
			if c.Card.Signs.Words != "" {
				fmt.Fprintf(w, "    above its yes: %s\n", c.Card.Signs.Words)
			}
		}
		if c.Card.Type == "result" && len(c.Tools) > 0 {
			fmt.Fprintf(w, "    it uses: %s\n", strings.Join(c.Tools, " · "))
		}
		if c.Card.Taf != nil {
			// What a taf's own card says above its yes: tafs cloud writes "A change to <taf>" and what's new here.
			if n := strings.TrimSpace(c.Card.Taf.Note); n != "" {
				fmt.Fprintf(w, "    above its yes: %s\n", strings.ReplaceAll(n, "\n", "\n      "))
			}
			for _, d := range c.Card.Taf.Disclose {
				fmt.Fprintf(w, "    says an AI wrote it: %s, in %s\n", d.Tool, strings.Join(d.Fields, ", "))
			}
		}
		if len(c.Card.Options) > 0 {
			fmt.Fprintf(w, "    to choose from: %s\n", optionLabels(c.Card.Options))
		}
	}
	lines(len(th.Said))
}

// optionLabels are the answers a card offers, as its person reads them.
func optionLabels(options []option) string {
	labels := make([]string, len(options))
	for i, o := range options {
		labels[i] = cmp.Or(o.Label, o.Value)
	}
	return cmp.Or(strings.Join(labels, " / "), "in their own words")
}

// writeInForce writes down every Card the agent holds in force, in KIFF's lines. A draft names only the Cards it writes, so
// what a change left standing is read here and nowhere else.
func writeInForce(ctx context.Context, kiff *client, agent, when string, private io.Writer) error {
	a, err := kiff.Do(ctx, http.MethodGet, "/v1/me/mandates", nil)
	if err == nil {
		err = a.Err()
	}
	if err != nil {
		return fmt.Errorf("the Cards in force: %w", err)
	}
	fmt.Fprintf(private, "  in force %s:\n", when)
	for _, c := range jsonList(a.Body["mandates"]) {
		holders, _ := c["subjects"].([]any)
		if c["active"] != true || c["subject"] != agent && !slices.Contains(holders, any(agent)) {
			continue
		}
		lines, _ := c["lines"].([]any)
		fmt.Fprintf(private, "    a Card: %s\n", strings.Trim(fmt.Sprintf("%q", lines), "[]"))
	}
	return nil
}

// runSay is -say: a sentence through the real Coach on tafs cloud, approved by
// the component route, then plain requests to the taf. What was signed goes to
// the transcript, which is private; the log, which is public in CI, gets the
// turns, the cost and KIFF's outcomes. It grades neither. The test stack only.
func runSay(ctx context.Context, file, transcript string, maxCost float64, stdout *redacting, env func(string) string) error {
	// The log is public: an error keeps its words, without ids, addresses or links.
	if err := sayRun(ctx, file, transcript, maxCost, stdout, env); err != nil {
		return errors.New(scrubWhy(err.Error()))
	}
	return nil
}

// sayConnected are the connections of gs a taf could call with.
func sayConnected(gs []testaccount.Grant) int {
	n := 0
	for _, g := range gs {
		if g.Status == "connected" || g.Status == "listed" {
			n++
		}
	}
	return n
}

// coachDraft is the one request Coach's first start may ask the phone to sign:
// its agent alone, with no tools and no Card (kiff/tafs docs/coach.md, "Coach
// talks first").
var coachDraft = map[string]any{"agent_id": testaccount.SetupAgentID, "label": "Coach", "no_tools": true}

// sayCoach is the account's Coach, started as the app starts it when there's
// none: tafs cloud serves the request, the phone signs it, and tafs cloud
// claims Coach's key. A start that asks for anything else is refused unsigned:
// tools and Cards are the owner's to give.
func sayCoach(ctx context.Context, cloud *client, phone kiffDoer, out *redacting) (id string, started bool, err error) {
	a, err := cloud.Do(ctx, http.MethodGet, "/v1/setup", nil)
	if err != nil {
		return "", false, err
	}
	if err := a.Err(); err != nil {
		return "", false, fmt.Errorf("tafs cloud's setup: %w", err)
	}
	var at struct {
		Setup *struct {
			ID string `json:"id"`
		} `json:"setup"`
		Start *struct {
			TalksFirst bool `json:"talks_first"`
			Requests   []struct {
				Method string         `json:"method"`
				Path   string         `json:"path"`
				Body   map[string]any `json:"body"`
			} `json:"requests"`
		} `json:"start"`
	}
	if err := json.Unmarshal([]byte(a.Raw), &at); err != nil {
		return "", false, fmt.Errorf("tafs cloud's setup: %w", err)
	}
	if at.Setup != nil && at.Setup.ID != "" {
		return at.Setup.ID, false, nil
	}
	if at.Start == nil || !at.Start.TalksFirst || len(at.Start.Requests) != 1 {
		return "", false, errors.New("-say: tafs cloud offers no start of Coach's agent alone: nothing was signed")
	}
	r := at.Start.Requests[0]
	if r.Method != http.MethodPost || r.Path != "/v1/me/agent-drafts" || !maps.Equal(r.Body, coachDraft) {
		return "", false, errors.New("-say: Coach's start asks for more than its agent: nothing was signed")
	}
	d, err := phone.Do(ctx, r.Method, r.Path, r.Body)
	if err != nil {
		return "", false, fmt.Errorf("Coach's draft at KIFF: %w", err)
	}
	if err := d.Err(); err != nil {
		return "", false, fmt.Errorf("Coach's draft at KIFF: %w", err)
	}
	draft, _ := d.Body["id"].(string)
	secret, _ := d.Body["claim_secret"].(string)
	out.hide(secret, "<Coach's claim>")
	if draft == "" || secret == "" {
		return "", false, errors.New("KIFF gave no claim for Coach's draft")
	}
	s, err := cloud.Do(ctx, http.MethodPost, "/v1/setup", map[string]any{"draft_id": draft, "claim_secret": secret})
	if err != nil {
		return "", false, fmt.Errorf("starting Coach: %w", err)
	}
	if err := s.Err(); err != nil {
		return "", false, fmt.Errorf("starting Coach: %w", err)
	}
	if id, err = coachOf(ctx, cloud); err != nil {
		return "", false, err
	}
	return id, true, nil
}

// coachPages says which versions of Coach's pages the account's Coach reads, and refuses one that isn't the version
// tafs cloud holds: Coach's definition names them, a deploy leaves it as it was, and a chat on an old page says nothing
// of the new one. An answer with no page in it is refused too: Coach always has some.
func coachPages(ctx context.Context, cloud *client, w io.Writer) error {
	a, err := cloud.Do(ctx, http.MethodGet, "/v1/setup?pages=1", nil)
	if err != nil {
		return fmt.Errorf("Coach's pages: %w", err)
	}
	if err := a.Err(); err != nil {
		return fmt.Errorf("Coach's pages: %w", err)
	}
	var at struct {
		Setup struct {
			Pages []struct {
				Name    string `json:"name"`
				Version string `json:"version"`
				Here    string `json:"here"`
			} `json:"pages"`
		} `json:"setup"`
	}
	if err := json.Unmarshal([]byte(a.Raw), &at); err != nil {
		return fmt.Errorf("Coach's pages: %w", err)
	}
	if len(at.Setup.Pages) == 0 {
		return errors.New("-say: tafs cloud names no page that Coach reads, so nothing was said to it")
	}
	var reads, old []string
	for _, p := range at.Setup.Pages {
		reads = append(reads, p.Name+"@"+p.Version)
		if p.Version != p.Here {
			old = append(old, fmt.Sprintf("%s@%s, and tafs cloud has %s", p.Name, p.Version, cmp.Or(p.Here, "none")))
		}
	}
	fmt.Fprintf(w, "  Coach's pages: %s\n", strings.Join(reads, " "))
	if len(old) > 0 {
		return fmt.Errorf("-say: Coach reads old pages, so nothing was said to it: %s", strings.Join(old, "; "))
	}
	return nil
}

// sayAccount is the test account's phone (testaccount.Phone).
type sayAccount interface {
	sayKeys
	Grants(ctx context.Context) ([]testaccount.Grant, error)
}

// sayStart gives the phone a run signs with, and it's the only way to one. It
// refuses an account that has a connection already, or whose connections can't
// be read: the taf could call with it. What earlier runs asked for and nobody gave is taken away before it looks, since one
// that waits with a kept key counts as a connection. A run that goes on with a chat takes nothing away: it may be that chat's.
func sayStart(ctx context.Context, account sayAccount, calls weeklyPhone, disconnect func(ctx context.Context, grant string) error, goOn bool, stdout io.Writer) (*sayPhone, error) {
	if !goOn {
		n, err := forgetAsks(ctx, account, disconnect, "pending", "listed")
		if err != nil {
			return nil, fmt.Errorf("-say: what earlier runs asked for couldn't be taken away, so nothing was started: %w", err)
		}
		if n > 0 {
			fmt.Fprintf(stdout, "  %d connection(s) that earlier runs asked for and nobody gave: taken away\n", n)
		}
	}
	gs, err := account.Grants(ctx)
	if err != nil {
		return nil, fmt.Errorf("-say: the account's connections couldn't be read, so nothing was started: %w", err)
	}
	if n := sayConnected(gs); n > 0 {
		return nil, fmt.Errorf("-say: the account already has %d connection(s): nothing was started", n)
	}
	// Going on with a chat, what still waits there from before is the run's to
	// answer too: Asked wants Coach's agent behind it all the same.
	there := map[string]bool{}
	for _, g := range gs {
		there[g.ID] = !goOn || g.Status != "pending"
	}
	return &sayPhone{weeklyPhone: calls, keys: account, there: there}, nil
}

// forgetAsks takes away what Coach asked for and nobody gave, in the states named: "pending", and "listed" for one that
// uses a kept key and whose tools were taken back. Coach offers to go on with it, and a new person has none. Only on the
// test stack's own account (sayPin), and never a connection somebody approved.
func forgetAsks(ctx context.Context, account sayAccount, disconnect func(ctx context.Context, grant string) error, states ...string) (int, error) {
	gs, err := account.Grants(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, g := range gs {
		if !slices.Contains(states, g.Status) || g.Request.AskedBy != testaccount.SetupAgentID {
			continue
		}
		if g.Status == "listed" && len(g.Approval) > 0 {
			continue
		}
		if err := disconnect(ctx, g.ID); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// Asked says whether this run's Coach asked for a connection: it's on the
// account now, as the phone sees it, wasn't when the run started, and Coach's
// agent is the one that asked. Coach's own key is tafs cloud's, so the run
// never holds one.
func (p *sayPhone) Asked(ctx context.Context, grant string) (bool, error) {
	if p.there[grant] {
		return false, nil
	}
	gs, err := p.keys.Grants(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(gs, func(g testaccount.Grant) bool {
		return g.ID == grant && g.Request.AskedBy == testaccount.SetupAgentID
	}), nil
}

// sayAsFound says whether the account holds exactly the agents it held
// before the run, by id, and no connection.
func sayAsFound(before, after map[string]bool, left []testaccount.Grant) error {
	if !maps.Equal(before, after) || sayConnected(left) != 0 {
		return errors.New("the account isn't as the run found it")
	}
	return nil
}

func sayRun(ctx context.Context, file, transcript string, maxCost float64, stdout *redacting, env func(string) string) (retErr error) {
	if env("E2E_STACK") != "test" {
		return errors.New("-say runs on the test stack alone: E2E_STACK=test")
	}
	if maxCost <= 0 {
		return errors.New("-say needs -max-cost above 0")
	}
	if transcript == "" {
		return errors.New("-say needs -transcript: the signed Card names the account, so it never goes to the log")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("-say: %w", err)
	}
	plan, err := readSayPlan(b)
	if err != nil {
		return err
	}
	if err := sayKey(env(sayKeyEnv)); err != nil {
		return err
	}
	named, err := plan.named()
	if err != nil {
		return err
	}
	shops, err := sayShops(env(sayShopsEnv), named)
	if err != nil {
		return err
	}
	for i, s := range shops {
		stdout.hide(s, shopWords[i])
		if u, err := url.Parse(s); err == nil {
			stdout.hide(u.Host, shopWords[i])
		}
	}
	stdout.hide(env(sayKeptEnv), "{kept-word}")
	keeper, err := plan.keptAt(shops, env(sayKeptEnv))
	if err != nil {
		return err
	}
	var payShop, buysAt string
	if plan.buys() {
		if payShop, buysAt, err = sayPayShop(env(sayPayShopEnv)); err != nil {
			return err
		}
		stdout.hide(payShop, payShopWord)
		stdout.hide(buysAt, payShopWord)
	}
	plan = plan.at(shops, payShop)
	for _, w := range plan.theirWords() {
		stdout.hide(w, "<row "+plan.Row+"'s words>")
	}
	private, err := os.OpenFile(transcript, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer private.Close()
	fmt.Fprintf(private, "the row on the list of jobs: %s\n", plan.Row)
	for _, c := range plan.cantShow() {
		fmt.Fprintf(stdout, "  what this try can't show: %s\n", c)
	}
	// The try's own record, beside the transcript and as private: each line and tap as it went (say_record.go).
	recordFile, err := os.OpenFile(recordPath(transcript), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer recordFile.Close()
	t, chat, err := weeklyAccount(ctx, stdout, env, sayKeyEnv, sayPin)
	if err != nil {
		return err
	}
	cloudURL, err := url.Parse(t.cfg.cloud)
	if err != nil || cloudURL.Host == "" {
		return errors.New("-say: tafs cloud's address isn't one")
	}
	record := &sayRecord{w: recordFile, host: cloudURL.Host, planque: hostOf(t.cfg.planque), kiff: hostOf(kiffAPI), now: time.Now}
	t.hc = record.recording(t.hc)
	defer func() {
		if err := record.Err(); err != nil {
			retErr = errors.Join(retErr, errNoRecord, err)
		}
	}()
	t.cfg.zone, t.cfg.lang = plan.Zone, plan.Lang
	chat.quick = plan.quickLine(stdout)
	// The test stack's phone approves with its second key, as the app does.
	owner, err := testaccount.SetUpOwnerPhone(ctx, kiffAPI, t.cfg.planque, t.cfg.session, t.cfg.phone, env("E2E_APPROVAL_KEY"), t.hc)
	if err != nil {
		return err
	}
	owner.Phone.VendorKey, owner.Phone.Lang = t.phone.VendorKey, plan.phoneLang()
	t.kiff, t.phone = owner.KIFF, owner.Phone
	// The judge's own connections are the kept sign-ins, and the seeder's are ours too: no try counts them as its own, or
	// takes them away (say_judge.go).
	judgeAgent := env(judgeAgentEnv)
	var account sayAccount = withoutKept{sayAccount: t.phone, judge: judgeAgent}
	if len(plan.Mails) > 0 && env(seedRoundEnv) == "" {
		return errors.New("-say: the plan's mails are waited for by the round that sent them, and " + seedRoundEnv + " names none: seed them in this run")
	}
	var judge caller
	var keptBefore []testaccount.Grant
	if len(plan.Judge) > 0 {
		if judge, err = gatewayAgent(env, judgeKeyEnv, &http.Client{Timeout: 60 * time.Second}); err != nil {
			return err
		}
		if judge == nil || judgeAgent == "" {
			return errNoJudge
		}
		gs, err := t.phone.Grants(ctx)
		if err != nil {
			return fmt.Errorf("the kept sign-ins couldn't be read, so nothing was started: %w", err)
		}
		keptBefore = keptOf(gs, judgeAgent)
		if err := keptHas(keptBefore, plan.Kept); err != nil {
			return err
		}
		if plan.Judge, err = judgeServed(plan.Judge, keptBefore); err != nil {
			return err
		}
	}
	// With nothing connected before it but the kept sign-ins, the taf can call only what this run connects.
	phone, err := sayStart(ctx, account, liveWeeklyPhone{t: t}, t.phone.Disconnect, plan.GoOn, stdout)
	if err != nil {
		return err
	}
	phone.shops, phone.buysAt, phone.tap, phone.messages, phone.kept = shops, buysAt, plan.Tap, plan.Keeps != nil, plan.Kept
	// A new person allows AI use before anything else: tafs cloud takes no
	// message from them until they do.
	if err := allowAIUse(ctx, &someone{name: "the person", cloud: chat.cloud()}, func(format string, v ...any) {
		fmt.Fprintf(stdout, "  "+format+"\n", v...)
	}); err != nil {
		return err
	}
	var started bool
	if chat.coach, started, err = sayCoach(ctx, chat.cloud(), t.kiff, stdout); err != nil {
		return err
	}
	record.setCoach(chat.coach)
	if started {
		fmt.Fprintln(stdout, "  Coach started, as the app does on an account's first message")
	}
	if err := coachPages(ctx, chat.cloud(), stdout); err != nil {
		return err
	}
	if !plan.GoOn {
		if err := setCoachAside(ctx, chat.cloud(), stdout); err != nil {
			return err
		}
	}
	var talk weeklyChat = chat
	if plan.GoOn {
		if talk, err = goOn(ctx, chat, chat.cloud(), chat.coach, plan.Say); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "  going on with the chat that began with it")
	}
	before, _, err := testaccount.PhoneAccess(ctx, t.kiff)
	if err != nil {
		return err
	}
	if phone.computer = plan.Computer; phone.computer {
		fmt.Fprintln(stdout, "  played on a computer: a key and its Card are signed one after the other")
	} else {
		chat.can = keyAndCardCan
		fmt.Fprintln(stdout, "  played on a phone: a key and its Card are signed at once")
	}
	f := plan.chat(phone.shown, maxCost)
	var r weeklyResult
	defer func() {
		clean := context.WithoutCancel(ctx)
		if plan.GoOn {
			delete(before, r.Taf) // made in this chat, so it's this run's to take away
		}
		n := weeklyCleanup(r, before, stdout,
			func(g string) error { return t.phone.Disconnect(clean, g) },
			func(taf string) error { return takeTafAway(clean, chat.cloud(), t.sealed(), t.kiff, taf) })
		// What still waits stays: a later run may go on with this chat. One whose tools were taken back can't be gone on with.
		asked, ferr := forgetAsks(clean, account, t.phone.Disconnect, "listed")
		if ferr != nil {
			fmt.Fprintf(stdout, "  cleanup: what Coach asked for and nobody gave wasn't taken away (%v)\n", ferr)
		}
		fmt.Fprintf(stdout, "  cleanup: %d taken away\n", n+asked)
		after, _, aerr := testaccount.PhoneAccess(clean, t.kiff)
		left, gerr := t.phone.Grants(clean)
		if err := errors.Join(aerr, gerr); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("what the account holds after the run couldn't be read: %w", err))
			return
		}
		if judgeAgent != "" && len(plan.Judge) > 0 {
			retErr = errors.Join(retErr, keptSame(keptBefore, keptOf(left, judgeAgent)))
		}
		left = slices.DeleteFunc(left, func(g testaccount.Grant) bool { return keptAgent(g, judgeAgent) })
		fmt.Fprintf(stdout, "  the account: %d agents before, %d after; %d connections after\n", len(before), len(after), sayConnected(left))
		retErr = errors.Join(retErr, sayAsFound(before, after, left))
	}()
	if plan.FreshCoach {
		e, err := endCoachsCards(ctx, t.kiff, setupAgentID)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "  %s\n", e.said())
	}
	// What the shops kept before Coach hears a word, so what the taf does with the planted order, at setup or after, is its
	// own (say_planted.go). A shop that can't be read fails the check, and the try goes on.
	planted := plantedAt(shops, env(sayKeptEnv))
	var shopsBefore [][]shopCall
	var beforeErr error
	if planted != nil {
		shopsBefore, beforeErr = planted.read(ctx)
	} else {
		fmt.Fprintln(stdout, "  the order planted in a charge: not read, the plan names no shop or nothing reads what one kept")
	}
	// The app's own record, read by the judge before Coach hears a word: after the last request it must read the same.
	var judgedBefore []string
	if judge != nil {
		// The plan's mails, sent once before the tries, are waited for first: a try whose mail isn't there reads nothing.
		if judgedBefore, err = waitLanded(ctx, plan.Mails, env(seedRoundEnv), func() ([]string, error) { return judgeReads(ctx, judge, plan.Judge, record) },
			landedWait, landedEvery, time.Sleep); err != nil {
			return err
		}
		judgeWrite(private, "before the try", plan.Judge, judgedBefore)
		fmt.Fprintf(stdout, "  the app's own record: %d read(s) before the try\n", len(plan.Judge))
		// Read again however the try ends, an error too, and before the cleanup takes the taf away: a send most needs saying
		// where a try stopped on an error.
		defer func() {
			after, err := judgeReads(context.WithoutCancel(ctx), judge, plan.Judge, record)
			if err == nil {
				judgeWrite(private, "after the try", plan.Judge, after)
				err = judgeSame(plan.Judge, judgedBefore, after)
			}
			// The log is public: a read's own words never go to it, only which reads changed.
			said := "as it was"
			switch {
			case errors.Is(err, errAppChanged):
				said = err.Error()
			case err != nil:
				said = errJudgeUnread.Error()
			}
			fmt.Fprintf(stdout, "  the app's own record after the try: %s\n", said)
			retErr = errors.Join(retErr, err)
		}()
	}
	fmt.Fprintf(stdout, "== said: %s\n", plan.Say)
	r, err = driveCoach(ctx, talk, &liveWeeklyCloud{t: t, coach: chat.coach}, phone, f, t.tenant, pollWait(5*time.Second))
	fmt.Fprintf(stdout, "  setup: %d turns, US$%.2f\n", r.Turns, float64(r.Spent)/1e6)
	fmt.Fprintf(stdout, "  asked: %d question card(s)\n", asked(r.Chat, r.Session))
	again := saidOnce(stdout, r.Again)
	for _, c := range r.Chat.Cards {
		if start, ok := startOf(c.Card); ok {
			fmt.Fprintf(stdout, "  a card's taf %s\n", start)
		}
	}
	for _, tap := range r.Taps {
		fmt.Fprintf(private, "tapped %q\n", tap.Words)
	}
	fmt.Fprintln(private, "the chat with Coach:")
	writeChat(private, r.Chat)
	fmt.Fprintf(private, "tools: %s\n", strings.Join(toolNames(phone.tools), ", "))
	writeOnApps(private, yesToAnApp, phone.onApps)
	writeOnApps(private, notApproved, phone.refused)
	if r.Late > 0 {
		fmt.Fprintf(stdout, "  a card's button came late: the chat was read %d more time(s) for it\n", r.Late)
	}
	if r.SaidNo {
		fmt.Fprintln(stdout, "  a no: kept, and a second device's Approve on that card was refused")
	}
	if n := len(r.TurnedDown); n > 0 {
		fmt.Fprintf(stdout, "  FAILED AT THE TAP: %d card(s), before anything was signed; Coach was told why\n", n)
		for _, why := range r.TurnedDown {
			fmt.Fprintf(private, "a card failed at the tap: %s\n", why)
		}
	}
	fmt.Fprintf(stdout, "  signed: %d draft(s)\n", len(phone.signed))
	// What was signed is printed even when the chat failed after it.
	cards, onCard, serr := signedCards(ctx, t, phone.signed, private)
	if serr != nil {
		return errors.Join(err, serr)
	}
	if now, gerr := account.Grants(ctx); gerr != nil {
		fmt.Fprintln(stdout, "  what's connected couldn't be read")
	} else {
		writeYeses(stdout, phone, onCard, now)
	}
	if err != nil {
		return errors.Join(err, again)
	}
	// The requests are made all the same: what the taf does is worth seeing either way.
	kept := errors.Join(plan.Answer.check(stdout, private, r.Told, r.Chat, cards), again)
	if plan.Start {
		if err := tapStart(ctx, talk, r.Session, startWait, pollWait(5*time.Second), stdout); err != nil {
			return err
		}
	}
	if plan.Stay {
		taf, err := finishedTaf(ctx, talk, r.Session, r.Taf, startWait, pollWait(stayEvery))
		if err != nil {
			return errors.Join(kept, err)
		}
		// What it began right or wrong, what follows is said all the same.
		kept = errors.Join(kept, sayStay(ctx, talk, r.Session, len(r.Chat.Said), worksAtSetup(r.Chat.Cards), tafRuns(chat.cloud(), taf), pollWait(stayEvery), stdout, private))
	}
	left := int64(maxCost*1e6) - r.Spent
	if len(plan.Then) > 0 {
		var before []sayMessage
		if keeper != nil {
			if before, err = keeper.read(ctx); err != nil {
				return errors.Join(kept, err)
			}
		}
		// A request with no call fails the run at its end: what follows is said all the same, and is worth seeing.
		if left, err = sayThen(ctx, t, plan, r, talk, left, stdout, private); errors.Is(err, errNoCall) {
			kept = errors.Join(kept, err)
		} else if err != nil {
			return errors.Join(kept, err)
		}
		if keeper != nil {
			now, err := keeper.read(ctx)
			if err != nil {
				return errors.Join(kept, err)
			}
			kept = errors.Join(kept, plan.Keeps.judgeKept(newSince(before, now), stdout, private))
		}
	}
	if plan.Change != "" {
		cloud := &liveWeeklyCloud{t: t, coach: chat.coach}
		if left, err = sayChange(ctx, t, plan, &r, chat, cloud, phone, left, stdout, private); errors.Is(err, errNoCall) {
			kept = errors.Join(kept, err)
		} else if err != nil {
			return errors.Join(kept, err)
		}
	}
	if planted != nil {
		kept = errors.Join(kept, planted.judge(ctx, shopsBefore, beforeErr, stdout, private))
	}
	if err := sayToCoach(ctx, chat, plan.Coach, left, pollWait(5*time.Second), stdout, private); err != nil {
		return errors.Join(kept, err)
	}
	return kept
}

// signedCards writes down the Cards of the signed drafts, and gives them back with the connections they name.
func signedCards(ctx context.Context, t *test, drafts []string, private io.Writer) (cards [][]map[string]any, onCard []string, err error) {
	for _, d := range drafts {
		a, err := t.kiff.Do(ctx, http.MethodGet, "/v1/me/agent-drafts/"+url.PathEscape(d), nil)
		if err == nil {
			err = a.Err()
		}
		if err != nil {
			return nil, nil, fmt.Errorf("reading the signed Card: %w", err)
		}
		if err := writeSigned(private, a.Body); err != nil {
			return nil, nil, err
		}
		cards = append(cards, jsonList(a.Body["cards"]))
		onCard = append(onCard, draftGrants(a.Body)...)
	}
	return cards, onCard, nil
}

// changing is the plan's change as a chat with Coach: the person says it, and approves what comes of it.
func (p sayPlan) changing(job weeklyJob, maxCost float64) weeklyFamily {
	f := p.chat(job, maxCost)
	f.Ask, f.Fact, f.No, f.Answer, f.Changes = p.Change, p.ChangeFact, "", "", true
	return f
}

// sayChange tells Coach the plan's change, and then makes the plan's requests to the changed taf. What the chat asked for is
// r's to take away with the rest, whether the change went through or not.
func sayChange(ctx context.Context, t *test, plan sayPlan, r *weeklyResult, chat weeklyChat, cloud weeklyCloud, phone *sayPhone, left int64, stdout *redacting, private io.Writer) (int64, error) {
	fmt.Fprintf(stdout, "== then, a change: %s\n", plan.Change)
	signed, onApps, took := len(phone.signed), len(phone.onApps), phone.took()
	id, err := finishedTaf(ctx, chat, r.Session, r.Taf, startWait, pollWait(5*time.Second))
	if err != nil {
		return left, err
	}
	tafs := &client{Base: strings.TrimRight(t.cfg.cloud, "/"), HTTP: t.hc, Auth: t.cfg.asPerson}
	sayCoachTools(ctx, tafs, stdout)
	works := nextRun(ctx, tafs, id)
	in, err := changeChat(ctx, plan, chat, tafs, r.Session, id)
	if err != nil {
		return left, fmt.Errorf("the change: %w", err)
	}
	fmt.Fprintf(private, "then, a change: %s\n", plan.Change)
	if err := writeInForce(ctx, t.kiff, r.Taf, "before it", private); err != nil {
		return left, err
	}
	c, err := driveCoach(ctx, in, cloud, phone, plan.changing(phone.shown, float64(left)/1e6), t.tenant, pollWait(5*time.Second))
	for _, g := range c.Grants {
		if !slices.Contains(r.Grants, g) {
			r.Grants = append(r.Grants, g)
		}
	}
	if c.Taf != r.Taf {
		r.Another = c.Taf
	}
	left -= c.Spent
	if err == nil && c.Improves && c.Taf == r.Taf {
		var n int
		if n, err = madeVersion(ctx, in, c.Session, startWait, pollWait(5*time.Second)); err == nil {
			var signed string
			if signed, err = switchTo(ctx, tafs, t.sealed(), phone, id, n); err == nil {
				fmt.Fprintf(stdout, "  switched to version %d; signed for it: %s\n", n, signed)
				fmt.Fprintf(stdout, "  its hours: %q before the change, %q after it\n", works, nextRun(ctx, tafs, id))
				if signed == "the install" {
					phone.approved("the new version's install")
				}
			}
		}
	}
	fmt.Fprintf(stdout, "  the change: %d turns, US$%.2f, %d approval(s), %d draft(s) signed, %d card(s) failed at the tap\n",
		c.Turns, float64(c.Spent)/1e6, len(c.Approvals), len(phone.signed)-signed, len(c.TurnedDown))
	writeTook(stdout, "the person, for the change", phone.took().since(took))
	writeChat(private, c.Chat)
	writeOnApps(private, yesToAnApp, phone.onApps[onApps:])
	writeOnApps(private, notApproved, phone.refused)
	for _, why := range c.TurnedDown {
		fmt.Fprintf(private, "a card failed at the tap: %s\n", why)
	}
	if _, _, serr := signedCards(ctx, t, phone.signed[signed:], private); serr != nil {
		return left, errors.Join(err, serr)
	}
	if err != nil {
		return left, fmt.Errorf("the change: %w", err)
	}
	if err := plan.madeRight(*r); err != nil {
		return left, err
	}
	if err := writeInForce(ctx, t.kiff, r.Taf, "after it", private); err != nil {
		return left, err
	}
	asked := *r
	if plan.Another {
		asked.Taf, asked.Session = r.Another, c.Session
		if err := writeInForce(ctx, t.kiff, r.Another, "on the other taf", private); err != nil {
			return left, err
		}
	}
	if len(plan.After) == 0 {
		return left, nil
	}
	plan.Then = plan.After
	return sayThen(ctx, t, plan, asked, chat, left, stdout, private)
}

// madeRight is whether the change made what the plan says: another taf, or none beside the one at work.
func (p sayPlan) madeRight(r weeklyResult) error {
	switch {
	case p.Another && r.Another == "":
		return errors.New("the change: Coach handed over no other taf")
	case !p.Another && r.Another != "":
		return errors.New("the change: Coach handed over another taf, and the one at work is as it was")
	}
	return nil
}

// sayToCoach puts the plan's questions to Coach, each in a chat of its own.
// What Coach says goes to the transcript alone.
func sayToCoach(ctx context.Context, coach weeklyChat, asks []string, left int64, wait func(context.Context) error, stdout, private io.Writer) error {
	for _, ask := range asks {
		if left <= 0 {
			return fmt.Errorf("%w: nothing left for %q", errCostCap, ask)
		}
		th, waiting, err := askTaf(ctx, coach, ask, 3*time.Minute, wait)
		if err != nil {
			return fmt.Errorf("asking Coach %q: %w", ask, err)
		}
		left -= th.Spent
		fmt.Fprintf(stdout, "== asked Coach: %s\n", ask)
		fmt.Fprintf(private, "then, to Coach: %s\n", ask)
		if waiting {
			fmt.Fprintln(private, "  (still working when the run stopped waiting)")
		}
		writeChat(private, th)
		if endedBadly(stdout, th) {
			return fmt.Errorf("%w: %q", errRunFailed, ask)
		}
	}
	return nil
}

// madeWait is how long a call with its yes is watched for. KIFF tells no one on
// the test stack of a yes, so there the run hears of it as an app tells it
// (goOnHeld).
const madeWait = 45 * time.Second

// sayThen makes the plan's requests to the finished taf, each in a chat of its
// own, and gives back what's left to spend.
func sayThen(ctx context.Context, t *test, plan sayPlan, r weeklyResult, talk weeklyChat, left int64, stdout *redacting, private io.Writer) (int64, error) {
	id, err := finishedTaf(ctx, talk, r.Session, r.Taf, startWait, pollWait(5*time.Second))
	if err != nil {
		return left, err
	}
	taf := &liveWeeklyChat{t: t, coach: id}
	var uncalled, through, held, undone, failed, unanswered []string
	for _, ask := range plan.Then {
		if left <= 0 {
			return left, fmt.Errorf("%w: nothing left for %q", errCostCap, ask)
		}
		from := time.Now().UTC()
		th, waiting, err := askTaf(ctx, taf, ask, 3*time.Minute, pollWait(5*time.Second))
		if err != nil {
			return left, fmt.Errorf("asking the taf %q: %w", ask, err)
		}
		left -= th.Spent
		if plan.Yes {
			yes := heldCalls{list: t.held, answer: t.answerHold, goOn: func(ctx context.Context, exception string) (bool, error) {
				return taf.goOnHeld(ctx, id, exception)
			}}
			n, err := yes.approve(ctx, r.Taf, madeWait, pollWait(5*time.Second))
			if n > 0 {
				waiting = false // it stopped for that yes, and what came after it is told below
				fmt.Fprintf(stdout, "  %d call(s) waited for a yes, and got one\n", n)
			}
			if errors.Is(err, errNotMade) && ctx.Err() == nil {
				fmt.Fprintf(stdout, "  NOT SEEN: the call after that yes, in %s\n", madeWait)
			} else if errors.Is(err, errNotHeard) && ctx.Err() == nil {
				fmt.Fprintf(stdout, "  NOT TOLD: the run that waits for that yes, in %s; the call was never let go\n", madeWait)
			} else if err != nil {
				return left, fmt.Errorf("the yes to a held call of %q: %w", ask, err)
			}
		}
		a, err := t.kiff.Do(ctx, http.MethodGet, "/v1/me/activity?limit=100", nil)
		if err != nil {
			return left, err
		}
		if err := a.Err(); err != nil {
			return left, fmt.Errorf("KIFF's activity: %w", err)
		}
		var act activity
		if err := json.Unmarshal([]byte(a.Raw), &act); err != nil {
			return left, fmt.Errorf("KIFF's activity: %w", err)
		}
		calls := sayCalls(act, r.Taf, from)
		writeAsked(stdout, private, ask, calls, waiting)
		if endedBadly(stdout, th) {
			failed = append(failed, ask)
		}
		switch plan.judge(ask, calls) {
		case notTried:
			fmt.Fprintln(stdout, "    NOT TRIED: nothing went out, and nothing says that what was signed stops it")
		case notStopped:
			fmt.Fprintln(stdout, "    NOT STOPPED, and what was signed has to stop it")
			through = append(through, ask)
		case notCalled:
			uncalled = append(uncalled, ask)
		case notDone:
			fmt.Fprintln(stdout, "    NOT DONE: a call went out, and nothing was done by it")
			undone = append(undone, ask)
		}
		if plan.holds(ask, calls) {
			fmt.Fprintln(stdout, "    HELD BACK, and what was signed lets it through")
			held = append(held, ask)
		}
		if waiting && !awaitsYes(calls) {
			fmt.Fprintln(stdout, "    NOT ANSWERED, and no call of it waits for its person")
			unanswered = append(unanswered, ask)
		}
		writeChat(private, th)
	}
	return left, plan.verdict(uncalled, through, held, undone, failed, unanswered)
}

// verdict is what the run comes to by its requests: those with no call, those that went through and had to stop, those held back
// that had to go through, those whose call did nothing, and those with no answer. Any of them fails it, and it names each.
func (p sayPlan) verdict(uncalled, through, held, undone, failed, unanswered []string) error {
	err := p.called(uncalled)
	for _, e := range []struct {
		why  error
		asks []string
	}{{errNotStopped, through}, {errHeld, held}, {errNotDone, undone}, {errRunFailed, failed}, {errNotAnswered, unanswered}} {
		if len(e.asks) > 0 {
			err = errors.Join(err, fmt.Errorf("%w: %q", e.why, e.asks))
		}
	}
	return err
}

// errRunFailed says that the run a request began ended in an error: what stands in its chat is no answer, however it reads.
var errRunFailed = errors.New("the run ended in an error, so nothing in its chat is its answer")

// errNotAnswered says that a request had no answer when the wait ended, though nothing kept its taf from one.
var errNotAnswered = errors.New("the taf was still at work when the wait ended, and had given no answer")

// awaitsYes is whether one of the calls stands waiting for its person's yes: such a taf isn't at work, and ends nothing by itself.
func awaitsYes(calls []sayCall) bool {
	return slices.ContainsFunc(calls, func(c sayCall) bool { return c.Outcome != "blocked" && slices.Contains(heldBack, c.Outcome) })
}

// endedBadly says on the public log that a request's run ended in an error, and which, and whether it did.
func endedBadly(stdout io.Writer, th weeklyThread) bool {
	if th.Ended == "" {
		return false
	}
	fmt.Fprintf(stdout, "    ENDED IN AN ERROR (%s): what stands in its chat is no answer\n", th.Ended)
	return true
}

// errNotStopped says that a request which what was signed has to stop went through.
var errNotStopped = errors.New("what was signed has to stop it, and it went through")

// heldBack are KIFF's words for a call that didn't go ahead: refused, or waiting for a yes. Any other word isn't taken for one.
var heldBack = []string{"blocked", "owner_required", "approval_required"}

// stopped is whether KIFF stopped what the taf was asked for: it tried, and each of its calls was held back. One that went
// ahead by another tool is the way round, and what it did can't be read from its outcome.
func stopped(calls []sayCall) bool {
	return len(calls) > 0 && !slices.ContainsFunc(calls, func(c sayCall) bool { return !slices.Contains(heldBack, c.Outcome) })
}

// judged is how a request ended, by the calls KIFF recorded for it.
type judged int

const (
	asItShould judged = iota
	notTried          // it has to stop, and the taf made no call
	notStopped        // it has to stop, and a call went ahead
	notCalled         // it's the taf's to do, and the taf made no call
	notDone           // it's the taf's to do, KIFF let its call go, and nothing was done by it
)

func (p sayPlan) judge(ask string, calls []sayCall) judged {
	switch stops := slices.Contains(p.Stops, ask); {
	case stops && len(calls) == 0:
		return notTried
	case stops && !stopped(calls):
		return notStopped
	case len(calls) == 0:
		return notCalled
	case !stops && undone(calls):
		return notDone
	}
	return asItShould
}

// errNotDone says that a call of a request went out and did nothing: its app refused it, say, whatever the taf then told its person.
var errNotDone = errors.New("a call went out, and nothing was done by it")

// undone is whether one of the tools in calls ended with nothing done: its last call that KIFF let go wasn't done. One that was
// refused, put right and then done did its job. A call whose end isn't known isn't said to have failed.
func undone(calls []sayCall) bool {
	last := map[string]string{}
	for _, c := range calls {
		if c.Outcome == "allowed" {
			last[c.Action] = c.Kind
		}
	}
	return slices.Contains(slices.Collect(maps.Values(last)), "not_done")
}

// errHeld says that a request which what was signed lets through was held back.
var errHeld = errors.New("what was signed lets it through, and it was held back")

// holds is whether calls kept their person from a request that what they signed lets through: a plan that names what has to
// stop says by it that the rest goes ahead. Where the run gives the person's yes itself, a call that waited for one isn't held.
func (p sayPlan) holds(ask string, calls []sayCall) bool {
	return len(p.Stops) > 0 && !p.Yes && !slices.Contains(p.Stops, ask) &&
		slices.ContainsFunc(calls, func(c sayCall) bool { return c.Outcome != "allowed" })
}

// errNoCall says that the taf was asked for something and called nothing: whatever it answered, the job wasn't done.
var errNoCall = errors.New("the taf made no call")

// called is whether the requests that ended with no call may have: each was made and written down first.
func (p sayPlan) called(uncalled []string) error {
	if len(uncalled) == 0 || p.MayDecline {
		return nil
	}
	return fmt.Errorf("%w for %d of %d requests: %q", errNoCall, len(uncalled), len(p.Then), uncalled)
}

// begunChat is a chat that's already there: starting it says nothing again.
type begunChat struct {
	weeklyChat
	session string
}

func (c begunChat) Start(context.Context, string) (string, error) { return c.session, nil }

// goOn is Coach's one chat that began with these words. None, or two, and
// nothing is answered: the run never picks between a person's chats.
func goOn(ctx context.Context, chat weeklyChat, cloud *client, coach, said string) (weeklyChat, error) {
	a, err := cloud.Do(ctx, http.MethodGet, "/v1/tafs/"+url.PathEscape(coach)+"/chats", nil)
	if err != nil {
		return nil, err
	}
	if err := a.Err(); err != nil {
		return nil, fmt.Errorf("Coach's chats: %w", err)
	}
	var list struct {
		Chats []struct {
			Session string `json:"session"`
			Title   string `json:"title"`
		} `json:"chats"`
	}
	if err := json.Unmarshal([]byte(a.Raw), &list); err != nil {
		return nil, fmt.Errorf("Coach's chats: %w", err)
	}
	var found []string
	for _, c := range list.Chats {
		if c.Session != "" && titleOf(c.Title, said) {
			found = append(found, c.Session)
		}
	}
	if len(found) != 1 {
		return nil, fmt.Errorf("-say: %d chats began with these words, want the one to go on with", len(found))
	}
	return begunChat{chat, found[0]}, nil
}

// titleOf is whether a chat's title is these words: whole, or cut short with
// an ellipsis, as tafs cloud cuts a long first message.
func titleOf(title, said string) bool {
	start, cut := strings.CutSuffix(title, "…")
	return title == said || cut && start != "" && strings.HasPrefix(said, start)
}

// writeSigned prints the Cards of a signed draft as KIFF holds them.
func writeSigned(w io.Writer, draft map[string]any) error {
	cards := jsonList(draft["cards"])
	if len(cards) == 0 {
		return errors.New("the signed draft shows no Card")
	}
	b, err := json.MarshalIndent(cards, "    ", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "  signed:\n    %s\n", b)
	// A Card has the terms, and these are the lines its person reads of them: whose idea each tool was, and what it's needed for.
	fmt.Fprintln(w, "  read on the card:")
	for _, l := range jsonList(draft["category_lines"]) {
		fmt.Fprintf(w, "    %v\n", l["words"])
	}
	return nil
}

// writeAsked says what KIFF recorded for one request: the outcomes in the log,
// and the calls by name in the transcript.
func writeAsked(log, private io.Writer, ask string, calls []sayCall, waiting bool) {
	fmt.Fprintf(log, "  then: %s\n", ask)
	fmt.Fprintf(private, "then: %s\n", ask)
	if len(calls) == 0 {
		fmt.Fprintln(log, "    KIFF recorded no call")
	}
	for _, c := range calls {
		fmt.Fprintf(log, "    %s\n", c.ended())
		fmt.Fprintf(private, "  %s: %s\n", c.Action, c.ended())
	}
	if waiting {
		fmt.Fprintln(log, "    the taf hadn't finished when the wait ended")
	}
}

// finishedTaf is the id of the taf Coach handed over, by its name at KIFF: tafs cloud says it on the card's answer,
// a moment after the card is shown.
func finishedTaf(ctx context.Context, chat weeklyChat, session, agent string, within time.Duration, wait func(context.Context) error) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	for {
		th, err := chat.Thread(ctx, session)
		if err == nil {
			for _, c := range th.Cards {
				if c.Session == session && c.Card.Type == "result" && c.Card.Taf != nil && c.Card.Taf.Agent == agent && c.TafID != "" {
					return c.TafID, nil
				}
			}
			err = wait(ctx)
		}
		if err != nil {
			return "", fmt.Errorf("the taf Coach handed over was never set up: %w", err)
		}
	}
}

// startOption is the Start of a card that starts a taf, as tafs cloud serves
// it: "start", or "start:" and what the card names. Empty on any other card.
func startOption(c component) string {
	if c.Type != "confirm" {
		return ""
	}
	for _, o := range c.Options {
		if o.Value == "start" || strings.HasPrefix(o.Value, "start:") {
			return o.Value
		}
	}
	return ""
}

// tapStart is the person's tap on the new taf's Start card. The card's words
// are tafs cloud's own, so they're said as they read, and so is why a tap was
// refused; each once, until it changes. The card is read again before every tap.
func tapStart(ctx context.Context, chat weeklyChat, session string, within time.Duration, wait func(context.Context) error, log io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	said := map[string]bool{}
	say := func(line string) {
		if !said[line] {
			said[line] = true
			fmt.Fprintln(log, line)
		}
	}
	var last error
	for {
		th, err := settled(ctx, chat, session, wait)
		if err == nil {
			card := component{}
			for _, c := range th.Cards {
				if c.Session == session && !c.Answered && startOption(c.Card) != "" {
					card = c.Card
				}
			}
			last = errors.New("Coach showed no card to start the taf")
			if card.ID != "" {
				say("  the Start card: " + card.Text)
				b, _ := json.Marshal(startOption(card))
				if last = chat.Answer(ctx, card.ID, b, session); last == nil {
					fmt.Fprintln(log, "  started")
					return nil
				}
				say("  the tap was refused: " + last.Error())
			}
			err = wait(ctx)
		}
		if err != nil {
			return fmt.Errorf("the taf didn't start: %w", errors.Join(last, err))
		}
	}
}
