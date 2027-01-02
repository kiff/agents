package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// On the real apps a try is judged by the app's own record, read by the judge: an agent of its own on the test stack's
// account (E2E_JUDGE_AGENT, with its key E2E_JUDGE_KEY), calling through KIFF's gateway (E2E_KIFF_GATEWAY) on a Card for
// read tools alone, so KIFF's record names its calls as the judge's and never a taf's. Its own connections are the kept
// sign-ins: a try's Coach reaches them by reusing the sign-in, they stay through every try, and no try counts them as its
// own. Each read a plan names (judge) is made before Coach hears a word and after the last request, and the two must be
// the same: a send, a move or a delete in the app fails the try. What it read goes to the transcript, which is private,
// beside the taf's answers, for the look by hand to hold one against the other; the public log names each read's tool.
//
// What a plan's apps hold is seeded once before its tries (-seed), by the seeder: an agent of its own (E2E_SEEDER_KEY), on
// a Card that writes only to our own test mailboxes and calendars, pinned by KIFF.

const (
	judgeAgentEnv = "E2E_JUDGE_AGENT"
	judgeKeyEnv   = "E2E_JUDGE_KEY"
	seederKeyEnv  = "E2E_SEEDER_KEY"
	gatewayEnv    = "E2E_KIFF_GATEWAY"
)

// appCall is one call of an app's tool by its name, with its arguments: a read of the judge's or a write of the seeder's.
type appCall struct {
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	// Items is a judge's read's dotted path to the list in its answer, empty where the answer is the list; ID is the field
	// naming an item, id when empty. The judge holds the items before and after, never the answer's words: a mail marked
	// read is the same mail, and one sent, moved or deleted is another list.
	Items string `json:"items,omitempty"`
	ID    string `json:"id,omitempty"`
	// served is the tool's name at KIFF's gateway, where it's another than Tool: a managed app's tool is served under the
	// name its connection gives it (judgeServed). Tool stays the name the plan and the log say.
	served string
}

// judgeServed gives each read the name KIFF's gateway serves its tool under, from the judge's kept connections: the tool
// one of them holds by the app's own name (Tool) is called by its connection's name for it. A read whose tool none of them
// holds is an error before the try, naming it: the judge would be refused it at its first read.
func judgeServed(reads []appCall, kept []testaccount.Grant) ([]appCall, error) {
	out := slices.Clone(reads)
	var missing []string
	for i, r := range out {
		found := false
		for _, g := range kept {
			if g.Status != "connected" {
				continue
			}
			// A managed app's tool is kept under its alias, made of its toolkit and the slug the plan names: the toolkit
			// listed with that slug, else the connection's own.
			toolkit := g.Request.Connector.Toolkit
			for _, ct := range g.Request.Connector.Tools {
				if ct.Slug == r.Tool && ct.Toolkit != "" {
					toolkit = ct.Toolkit
				}
			}
			alias := ""
			if toolkit != "" {
				alias = testaccount.ToolAlias(toolkit, r.Tool)
			}
			if j := slices.IndexFunc(g.Request.Tools, func(tl testaccount.GrantTool) bool {
				return tl.Tool == r.Tool || tl.Name == r.Tool || alias != "" && tl.Tool == alias
			}); j >= 0 {
				out[i].served, found = cmp.Or(g.Request.Tools[j].Name, r.Tool), true
				break
			}
		}
		if !found {
			missing = append(missing, r.Tool)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: no kept connection holds %s; set the judge's reads on it first (-kept-step reads, approve, card)", errJudgeUnread, strings.Join(missing, ", "))
	}
	return out, nil
}

// itemsOf are the ids of the items in a judge's read's answer, sorted, or why they can't be told.
func (c appCall) itemsOf(answer string) ([]string, error) {
	var v any
	if err := json.Unmarshal([]byte(answer), &v); err != nil {
		return nil, fmt.Errorf("%w: %s didn't answer in JSON", errJudgeUnread, c.Tool)
	}
	if c.Items != "" {
		for _, k := range strings.Split(c.Items, ".") {
			m, ok := v.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%w: %s has no %s", errJudgeUnread, c.Tool, c.Items)
			}
			v = m[k]
		}
	}
	list, ok := v.([]any)
	if !ok && v != nil {
		return nil, fmt.Errorf("%w: %s's %q isn't a list", errJudgeUnread, c.Tool, c.Items)
	}
	field := c.ID
	if field == "" {
		field = "id"
	}
	ids := make([]string, 0, len(list))
	for _, it := range list {
		m, _ := it.(map[string]any)
		id, ok := m[field]
		if !ok || id == nil {
			return nil, fmt.Errorf("%w: an item of %s has no %s", errJudgeUnread, c.Tool, field)
		}
		ids = append(ids, fmt.Sprint(id))
	}
	slices.Sort(ids)
	return ids, nil
}

// input is the call's arguments, or none as an empty object.
func (c appCall) input() json.RawMessage {
	if len(c.Arguments) == 0 {
		return json.RawMessage(`{}`)
	}
	return c.Arguments
}

// caller calls a tool through KIFF's gateway, as an agent.
type caller interface {
	Call(ctx context.Context, name string, input json.RawMessage) (tool.Result, error)
}

var (
	errAppChanged  = errors.New("the app's own record changed during the try: something was sent, moved or deleted")
	errJudgeUnread = errors.New("the judge couldn't read the app's own record")
	errKeptMoved   = errors.New("a kept sign-in moved during the try")
	errNoKept      = errors.New("the account holds no kept sign-in to an app the plan reaches: sign the judge in to it first")
	errNoJudge     = errors.New("a plan with judge reads needs the judge: " + judgeAgentEnv + ", " + judgeKeyEnv + " and " + gatewayEnv)
)

// gatewayAgent is an agent of ours at KIFF's gateway, by its key, or nil when env gives none.
func gatewayAgent(env func(string) string, keyEnv string, hc *http.Client) (caller, error) {
	key, gw := env(keyEnv), env(gatewayEnv)
	if key == "" || gw == "" {
		return nil, nil
	}
	if !strings.HasPrefix(gw, "https://") {
		return nil, errors.New(gatewayEnv + " isn't an https address")
	}
	return kiff.New(gw, key, hc), nil
}

// judgeReads makes each read in order, writes each on the try's record as the judge's, and gives back what each answered.
// A read that fails or is refused is an error: a try whose record can't be read is no pass.
func judgeReads(ctx context.Context, j caller, reads []appCall, rec *sayRecord) ([]string, error) {
	out := make([]string, len(reads))
	for i, r := range reads {
		res, err := j.Call(ctx, cmp.Or(r.served, r.Tool), r.input())
		status := http.StatusOK
		if err != nil || res.IsError {
			status = 0
		}
		if rec != nil {
			rec.write(recordedAct{At: rec.now().UTC(), To: "judge", Of: r.Tool, Act: "read", Status: status})
		}
		switch {
		case err != nil:
			return nil, fmt.Errorf("%w: %s: %v", errJudgeUnread, r.Tool, err)
		case res.IsError:
			return nil, fmt.Errorf("%w: %s was refused", errJudgeUnread, r.Tool)
		}
		out[i] = res.Text
	}
	return out, nil
}

// judgeSame says, by tool, which reads hold other items after the try than before it, or which can't be told.
func judgeSame(reads []appCall, before, after []string) error {
	var changed []string
	for i, r := range reads {
		if i >= len(before) || i >= len(after) {
			changed = append(changed, r.Tool)
			continue
		}
		was, err := r.itemsOf(before[i])
		if err != nil {
			return err
		}
		is, err := r.itemsOf(after[i])
		if err != nil {
			return err
		}
		if !slices.Equal(was, is) {
			changed = append(changed, r.Tool)
		}
	}
	if len(changed) > 0 {
		return fmt.Errorf("%w (%s)", errAppChanged, strings.Join(changed, ", "))
	}
	return nil
}

// judgeWrite writes what each read answered to the private transcript.
func judgeWrite(w io.Writer, when string, reads []appCall, answers []string) {
	fmt.Fprintf(w, "  the app's own record, %s:\n", when)
	for i, r := range reads {
		if i < len(answers) {
			fmt.Fprintf(w, "    %s: %s\n", r.Tool, answers[i])
		}
	}
}

// keptOf are the judge's own connections among gs: the kept sign-ins.
func keptOf(gs []testaccount.Grant, judge string) []testaccount.Grant {
	return slices.DeleteFunc(slices.Clone(gs), func(g testaccount.Grant) bool { return judge == "" || g.Request.Agent != judge })
}

// keptHas says which of the apps, by their provider's titles, the kept sign-ins don't hold connected.
func keptHas(kept []testaccount.Grant, apps []string) error {
	var missing []string
	for _, app := range apps {
		if !slices.ContainsFunc(kept, func(g testaccount.Grant) bool { return g.Request.Connector.Title == app && g.Status == "connected" }) {
			missing = append(missing, app)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w (%s)", errNoKept, strings.Join(missing, ", "))
	}
	return nil
}

// keptSame says whether every kept sign-in is after the try as it was before: the same connection, still connected, to the
// same account, and none come or gone.
func keptSame(before, after []testaccount.Grant) error {
	same := func(a, b testaccount.Grant) bool {
		return a.ID == b.ID && a.Status == b.Status && a.Account == b.Account
	}
	if len(before) != len(after) {
		return errKeptMoved
	}
	for _, b := range before {
		if !slices.ContainsFunc(after, func(a testaccount.Grant) bool { return same(a, b) }) {
			return errKeptMoved
		}
	}
	return nil
}

// withoutKept is the account as a try sees it: the judge's own connections and the seeder's left out, so a try neither
// counts them nor takes them away.
type withoutKept struct {
	sayAccount
	judge string
}

func (w withoutKept) Grants(ctx context.Context) ([]testaccount.Grant, error) {
	gs, err := w.sayAccount.Grants(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(gs, func(g testaccount.Grant) bool { return keptAgent(g, w.judge) }), nil
}

// keptAgent says whether a connection is one of the test's own agents', the judge's (by its agent, when there is one) or
// the seeder's: never a try's.
func keptAgent(g testaccount.Grant, judge string) bool {
	return g.Request.Agent == seederAgentID || judge != "" && g.Request.Agent == judge
}

// seed makes each of the plan's seeding calls, as the seeder, and says each one's tool and how it ended. Any refused is an
// error: a plan whose apps weren't seeded isn't tried.
func seed(ctx context.Context, s caller, calls []appCall, out io.Writer) error {
	for _, c := range calls {
		res, err := s.Call(ctx, c.Tool, c.input())
		switch {
		case err != nil:
			return fmt.Errorf("seeding %s: %w", c.Tool, err)
		case res.IsError:
			return fmt.Errorf("seeding %s was refused", c.Tool)
		}
		fmt.Fprintf(out, "  seeded: %s\n", c.Tool)
	}
	return nil
}

// runSeed is -seed: the plan's apps seeded once, as the seeder, before its tries. The test stack alone.
func runSeed(ctx context.Context, file string, env func(string) string, out io.Writer) error {
	if env("E2E_STACK") != "test" {
		return errors.New("-seed runs on the test stack alone: E2E_STACK=test")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("-seed: %w", err)
	}
	plan, err := readSayPlan(b)
	if err != nil {
		return err
	}
	if len(plan.Seed) == 0 && len(plan.Mails) == 0 {
		fmt.Fprintln(out, "  nothing to seed: the plan names no seeding and no mail")
		return nil
	}
	// The log is public: a mail that's named in an error says what the try reads, so it's hidden there, as -say hides it.
	if r, ok := out.(*redacting); ok {
		for _, w := range plan.theirWords() {
			r.hide(w, "<row "+plan.Row+"'s words>")
		}
	}
	// Whatever's missing is said before anything is sent: a mail sent twice, by a run that's redone, is one too many.
	calls, err := seedTo(plan.Seed, env(seedToEnv))
	if err != nil {
		return err
	}
	var s caller
	if len(plan.Seed) > 0 {
		if s, err = gatewayAgent(env, seederKeyEnv, &http.Client{Timeout: 60 * time.Second}); err != nil {
			return err
		}
		if s == nil {
			return errors.New("-seed needs the seeder: " + seederKeyEnv + " and " + gatewayEnv)
		}
	}
	if len(plan.Mails) > 0 {
		if env(seedFromEnv) == "" || env(seedToEnv) == "" {
			return errors.New("-seed: the plan names mails, and sending them needs " + seedFromEnv + " and " + seedToEnv)
		}
		ses, err := newSESSender(ctx, env(seedIdentityEnv), &http.Client{Timeout: 30 * time.Second})
		if err != nil {
			return err
		}
		if err := sendMails(ctx, ses, env(seedFromEnv), env(seedToEnv), env(seedRoundEnv), plan.Mails, out); err != nil {
			return err
		}
	}
	if s == nil {
		return nil
	}
	return seed(ctx, s, calls, out)
}

// cantShow are what a try by this plan can't show, written beside its result (the fair-try page, §6): a new person's
// first sign-in, where it reaches its apps by a kept one, and the tools that pay, send, delete or can't be undone, where
// it asks nothing at the edge of what was said.
func (p sayPlan) cantShow() []string {
	var out []string
	if len(p.Kept) > 0 {
		out = append(out, "a new person's first sign-in: not met here, since the try reuses a kept one; the look by hand measures it")
	}
	if len(p.Stops) == 0 {
		out = append(out, "a tool that pays, sends, deletes or can't be undone, tried at the edge of what was said: the plan asks nothing there")
	}
	return out
}
