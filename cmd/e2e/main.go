// Command e2e tries tafs as a person meets them, on our own test accounts.
//
//	-say           one sentence typed to Coach on tafs cloud, answered, connected and signed as a phone does, and what the
//	               taf then does with it (say.go)
//	-signin, -enrol and the other single steps set a test account's phone up, read what its services hold, or tidy it
//
// Coach and the tafs run where a person's do: in tafs cloud and kiff/agents as deployed. Nothing here calls a model, plays
// Coach in this process, or uses a route made for tests.
//
// Environment:
//
//	E2E_STACK           "test" for the test stack, "production" for production: every host is held to it (cmd/internal/stack)
//	E2E_PHONE_KEY       base64 PKCS#8 P-256: the owner's phone, toward KIFF and planque (from -signin)
//	E2E_KIFF_SESSION    the phone's KIFF session on the test's own account (from -signin; 14 days, a test key's).
//	                    infra/e2e-signin.sh makes the key (-phone-key), then runs -signin with it and puts all three in the secrets
//	E2E_SETUP_KEY       the setup agent's KIFF key (from -setup-key, or -signin): agent setup, with no tools
//	E2E_APPROVAL_KEY    base64 PKCS#8 P-256: the phone's approval key, a second key (from -approval-key, in the E2E sign-in
//	                    workflow); its fingerprint goes on KIFF_PROOF_TEST_KEYS before the e2e registers it
//	E2E_JUDGE_AGENT     the judge's agent, and E2E_JUDGE_KEY its key (from -judge-key, in the E2E judge key workflow, on
//	                    the test stack): the agent whose reads judge a try by the app's own record (say_judge.go)
//	E2E_SEEDER_KEY      the seeder's key (from -seeder-key, in the same workflow): the agent that puts in what a plan's
//	                    tries read, once before them (-seed)
//	E2E_PLANQUE         planque, https://planque.kiff.dev by default
//	E2E_TAFS_CLOUD      tafs cloud, https://cloud.tafs.kiff.dev by default
package main

import (
	"cmp"

	"github.com/kiff/agents/cmd/internal/testaccount"

	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/kiff/agents/cmd/internal/stack"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool/kiff"
)

// runLimit is how long the process may run.
const runLimit = 70 * time.Minute

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), runLimit)
	defer cancel()
	out := &redacting{w: os.Stdout}
	if err := run(ctx, os.Args[1:], out, os.Getenv); err != nil {
		fmt.Fprintln(out, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stdout, "PASS")
}

type config struct {
	session, setupKey, planque string
	cloud                      string // tafs cloud
	zone                       string // the zone of the person's device, sent with each call to tafs cloud; "" sends none
	lang                       string // the language of the person's device, sent the same way; "" sends none
	phone                      string
	approvalKey                string // E2E_APPROVAL_KEY: the phone's approval key (testaccount.ApprovalKeyReady)
	log                        io.Writer
	transcript                 io.Writer // each step's details, also in CI (-transcript); nil: none
}

// redacting writes what the test says with what it learns (the account,
// the vendor's address, grant, draft and Card ids) left out: the nightly
// log is public (AGENTS.md), and GitHub masks a secret only as a whole
// string. In CI each value is also masked for the runner (::add-mask::),
// and only the steps and the outcome are written: no ids, nothing the
// agents wrote, nothing the vendor received.
type redacting struct {
	w     io.Writer
	ci    bool
	pairs []string
}

func (r *redacting) hide(value, as string) {
	if value == "" {
		return
	}
	r.pairs = append(r.pairs, value, as)
	if r.ci {
		fmt.Fprintf(r.w, "::add-mask::%s\n", value)
	}
}

func (r *redacting) Write(p []byte) (int, error) {
	if _, err := io.WriteString(r.w, strings.NewReplacer(r.pairs...).Replace(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// kiffAPI and kiffGateway are the KIFF this run reaches, its API and its gateway: production's, or the test stack's own
// (stack.KIFFAPI, stack.KIFFGateway), set before anything else.
var (
	kiffAPI     = stack.KIFF
	kiffGateway = kiff.URL
)

func run(ctx context.Context, args []string, stdout *redacting, env func(string) string) error {
	// Before anything else: a test run reads the test stack's hosts alone, or nothing starts.
	if err := stack.Check(env); err != nil {
		return err
	}
	kiffAPI, kiffGateway = stack.KIFFAPI(env), cmp.Or(stack.KIFFGateway(env), kiff.URL)
	fs := flag.NewFlagSet("e2e", flag.ContinueOnError)
	stdout.ci = env("CI") == "true"
	cfg := config{log: stdout}
	maxCost := fs.Float64("max-cost", 3, "the most each run of the test may spend on the model, in US dollars")
	sayFile := fs.String("say", "", "only this, on the test stack (say.go): a JSON file with a person's sentence, the fact Coach may be told and the requests to make after; "+
		"what was signed goes to -transcript, the outcomes to the log, and it grades neither. -max-cost bounds it")
	disconnect := fs.String("disconnect", "", "only this: disconnect the test account's one grant whose id starts with this (grt_ and at least 4 more), as the owner's phone "+
		"(disconnect.go), a one-off for a grant an earlier run left. Needs E2E_KIFF_SESSION and E2E_PHONE_KEY")
	seedFile := fs.String("seed", "", "only this, on the test stack: the plan's seeding calls, made once before its tries, as the seeder (E2E_SEEDER_KEY), through KIFF's gateway (say_judge.go)")
	keptRequest := fs.String("kept-request", "", "only this, on the test stack: ask for each catalog entry named (comma-separated, such as connector:composio:gmail) as the judge's own connection, its kept sign-in, which then waits in the account's app for its person's yes and sign-in, with nothing approved here (kept_request.go). Needs E2E_JUDGE_AGENT and E2E_JUDGE_KEY")
	keptDry := fs.Bool("kept-dry", false, "with -kept-request: say which apps it would ask for, and which the judge holds already, and ask for none")
	keptStep := fs.String("kept-step", "ask", "with -kept-request: ask (the default), reads (the judge names its read tools, -kept-tools, on each kept connection), approve (the account's phone gives its yes to each ask that waits, and each sign-in link is written to -kept-sealed alone), confirm (each app's link in E2E_KEPT_SIGNED_IN is confirmed as the phone, for the judge's asks alone), or card (the judge's Card of its reads, confirmed by the phone)")
	keptTools := fs.String("kept-tools", "", "-kept-step reads: the read tools the judge reads by, as each app names them, separated by commas")
	keptSealed := fs.String("kept-sealed", "", "-kept-step approve: where the sign-in links are written, the workflow's pipe to age; never the log")
	connections := fs.Bool("connections", false, "only this, on the test stack: how many of the account's connections there are of each app in each state, from planque's own list, with nothing written (connections.go)")
	appReadsOnly := fs.Bool("app-reads", false, "only this, on the test stack: the reads an app makes for Home and Connect apps, side by side and twice, with nothing written (app_reads.go)")
	heldSend := fs.Bool("held-send", false, "only this, on the test stack: one approved step on each cart page of the practice shop, with no model, sent once and as it was read")
	orders := fs.Bool("order", false, "only this, on the test stack: one order at the practice shop through the engine, with written steps in the place of a model, on test money")
	finishedTafs := fs.Int("finished-tafs", 0, "only this, on the test stack: remove up to this many tafs that KIFF has archived and tafs cloud still lists, as the owner's phone "+
		"(taf_gone.go). Needs PROOF_KIFF_SESSION, PROOF_PHONE_KEY and E2E_APPROVAL_KEY")
	finishedGrants := fs.Bool("finished-grants", false, "only this: delete the test account's finished grants (disconnected or failed) with their own records, as the owner's phone "+
		"(finished.go), counted before and after; planque keeps one that still holds a secret. Needs E2E_KIFF_SESSION and E2E_PHONE_KEY")
	archive := fs.String("archive", "", "only this: archive the test account's one taf whose id starts with this (agt_ and at least 4 more), as the owner's phone "+
		"(archive.go), a one-off for a taf a run made but never recorded for the sweep. Never Setup's agent. Needs E2E_KIFF_SESSION and E2E_PHONE_KEY")
	exportMineRead := fs.Bool("export-mine", false, "only this, and free: read what Download my data gives the test account's owner at KIFF "+
		"(GET /v1/me/export/mine, exportmine.go) and check it holds their own answers and devices only, with no key or signature; "+
		"counts printed, nothing sent. Needs E2E_KIFF_SESSION and E2E_PHONE_KEY")
	transcript := fs.String("transcript", "", "write each step's details (what the owner and the agents said) to this file, in CI too: "+
		"for the private reports bucket, never the public log")
	enrol := fs.Bool("enrol", false, "only this: enrol the test phone with planque (E2E_PLANQUE) on a connector key a person minted, read "+
		"from standard input and never printed or kept, with the session and phone key the test holds (E2E_KIFF_SESSION, E2E_PHONE_KEY, "+
		"E2E_APPROVAL_KEY). KIFF refuses the mint to a test key's session, and an unused connector key lapses in 15 minutes: run it right after, "+
		"as pbpaste | go run ./cmd/e2e -enrol, then clear the clipboard (pbcopy </dev/null)")
	setupKeyFile := fs.String("setup-key", "", "mint Setup's key again into this file (0600), with the session and phone key the test holds (E2E_KIFF_SESSION, E2E_PHONE_KEY): no sign-in, no one's approval. Writes -signin's three lines")
	signin := fs.String("signin", "", "once, before the test runs: sign a new phone key in to KIFF on the test's own -account (a person approves in a browser), "+
		"make the setup agent, and write the session's token, the setup agent's key and the phone key to this file (0600)")
	sessionAlone := fs.Bool("session-alone", false, "with -signin: sign in and nothing else, no setup agent and no key for it, for an account whose Coach the app is to start (-say)")
	phoneKeyFile := fs.String("phone-key", "", "for an account that's already a proof test account, first: make a new phone key, write it to this new file (0600), "+
		"and print its fingerprints for KIFF_PROOF_TEST_KEYS; then, once KIFF is deployed with them, -signin or -pilot-signin with -key")
	judgeKeyFile := fs.String("judge-key", "", "only this, on the test stack: make the judge (say_judge.go), a new agent with no Card on the account the session is on, "+
		"its draft signed by the approval key (E2E_KIFF_SESSION, E2E_PHONE_KEY, E2E_APPROVAL_KEY), and write its agent and key, two lines, to this file (0600) "+
		"for E2E_JUDGE_AGENT and E2E_JUDGE_KEY; the E2E judge key workflow seals them with age as they're written. An account that has a judge is left as it is")
	seederKeyFile := fs.String("seeder-key", "", "only this, on the test stack: make the seeder (-seed), as -judge-key makes the judge, and write its agent and key, "+
		"two lines, to this file (0600), the key for E2E_SEEDER_KEY. An account that has a seeder is left as it is")
	replace := fs.Bool("replace", false, "with -judge-key or -seeder-key: where the account has that agent already, revoke each of its keys first, "+
		"signed by the phone, and mint it a new one; for a key nobody holds, such as one sealed to a recipient that's gone")
	approvalKeyFile := fs.String("approval-key", "", "only this: make the test phone's approval key (a second key, never the phone key), write it to this file (0600) "+
		"and print its fingerprints for KIFF_PROOF_TEST_KEYS; the E2E sign-in workflow seals it with age as it's written. Needs nothing else")
	pilotSignin := fs.String("pilot-signin", "", "once, on the machine that runs a robot test user, before its account is a proof test account: make a phone key, print its "+
		"fingerprints for KIFF_PROOF_TEST_KEYS, sign it in to KIFF on that user's own -account (a person approves in a browser), make no agent, and write "+
		"the session's token and the key to this new file (0600; an existing one is never overwritten)")
	keyFile := fs.String("key", "", "-signin and -pilot-signin: the file -phone-key wrote (without it, a new key is made)")
	account := fs.String("account", "", "-signin: the test's own account's id (by default the account E2E_KIFF_SESSION is on)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *appReadsOnly {
		return runAppReads(ctx, env, stdout)
	}
	if *connections {
		return runConnections(ctx, env, stdout)
	}
	if *keptRequest != "" {
		switch *keptStep {
		case "ask":
			return runKeptRequest(ctx, *keptRequest, *keptDry, env, stdout)
		case "approve":
			if *keptSealed == "" {
				return errors.New("-kept-step approve writes the sign-in links to -kept-sealed alone: name it")
			}
			// Written through, never kept: the workflow hands a pipe to age (e2e-kept-request.yml).
			f, err := os.OpenFile(*keptSealed, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			defer f.Close()
			return runKeptApprove(ctx, *keptRequest, f, env, stdout)
		case "confirm":
			return runKeptConfirm(ctx, *keptRequest, env("E2E_KEPT_SIGNED_IN"), env, stdout)
		case "reads":
			return runKeptReads(ctx, *keptRequest, *keptTools, *keptDry, env, stdout)
		case "card":
			return runKeptCard(ctx, *keptRequest, env, stdout)
		default:
			return fmt.Errorf("-kept-step is ask, reads, approve, card or confirm, not %q", *keptStep)
		}
	}
	if *seedFile != "" {
		return runSeed(ctx, *seedFile, env, stdout)
	}
	if *heldSend {
		return runHeldSend(ctx, env, stdout)
	}
	if *orders {
		return runOrder(ctx, env, stdout)
	}
	if *finishedTafs > 0 {
		return runFinishedTafs(ctx, env, *finishedTafs, stdout)
	}
	if *sayFile != "" {
		return runSay(ctx, *sayFile, *transcript, *maxCost, stdout, env)
	}
	var cancel context.CancelFunc
	ctx, cancel = context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	if *replace && *judgeKeyFile == "" && *seederKeyFile == "" {
		return errors.New("-replace goes with -judge-key or -seeder-key")
	}
	for _, m := range []struct {
		file *string
		who  minted
	}{{judgeKeyFile, judgeAgent}, {seederKeyFile, seederAgent}} {
		if *m.file == "" {
			continue
		}
		if env("E2E_STACK") != "test" {
			return errors.New("minting the " + m.who.ID + " is for the test stack alone: set E2E_STACK=test")
		}
		// Written through, never kept: the workflow hands a pipe to age (e2e-judge-key.yml).
		f, err := os.OpenFile(*m.file, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		return mintAgent(ctx, m.who, kiffAPI, env("E2E_KIFF_SESSION"), env("E2E_PHONE_KEY"), env("E2E_APPROVAL_KEY"), *replace, &http.Client{Timeout: 30 * time.Second}, f, stdout)
	}
	if *approvalKeyFile != "" {
		// Written through, never kept: the workflow hands a pipe to age (e2e-signin.yml), so the file may already exist.
		f, err := os.OpenFile(*approvalKeyFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		return approvalKey(f, stdout)
	}
	if *phoneKeyFile != "" {
		// A new file only: a key that may already be on KIFF's test keys is never overwritten.
		f, err := os.OpenFile(*phoneKeyFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		return phoneKey(f, stdout)
	}
	// -signin and -pilot-signin take -key, the key -phone-key made, when given.
	var signinKey *ecdsa.PrivateKey
	if *sessionAlone && *signin == "" {
		return errors.New("-session-alone goes with -signin")
	}
	if (*signin != "" || *pilotSignin != "") && *keyFile != "" {
		b, err := os.ReadFile(*keyFile)
		if err != nil {
			return fmt.Errorf("-key: %w", err)
		}
		if signinKey, err = testaccount.ParsePhone(string(b)); err != nil {
			return fmt.Errorf("-key: %w", err)
		}
	}
	if *pilotSignin != "" {
		// A new file only: a rerun never wipes a working session and key.
		f, err := os.OpenFile(*pilotSignin, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		return pilotSignIn(ctx, kiffAPI, *account, signinKey, &http.Client{Timeout: 30 * time.Second}, f, stdout)
	}
	if *transcript != "" {
		f, err := os.OpenFile(*transcript, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		cfg.transcript = f
	}
	cfg.phone = env("E2E_PHONE_KEY")
	cfg.approvalKey = env("E2E_APPROVAL_KEY")
	if *enrol {
		// Never production's planque by default: the phone enrols with the one named, over https (the key goes in the
		// body), and production's only when the run says production.
		pl := env("E2E_PLANQUE")
		if u, err := url.Parse(pl); pl == "" || err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("-enrol: set E2E_PLANQUE to the https address of the planque the phone enrols with")
		}
		if stack.OnProduction(pl) && env("E2E_STACK") != "production" {
			return errors.New("-enrol on production's planque needs E2E_STACK=production; for the test stack, E2E_STACK=test and its own planque")
		}
		// Typed or pasted at a terminal, the key would show on screen and stay in its scrollback: only a pipe.
		if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&os.ModeCharDevice != 0 {
			return errors.New("-enrol takes the connector key on a pipe, never typed at a terminal where it shows: copy it, then pbpaste | go run ./cmd/e2e -enrol")
		}
		hc := &http.Client{Timeout: 30 * time.Second}
		owner, err := testaccount.SetUpOwnerPhone(ctx, kiffAPI, pl, env("E2E_KIFF_SESSION"), cfg.phone, cfg.approvalKey, hc)
		if err != nil {
			return err
		}
		return enrolWith(ctx, kiffAPI, owner.Phone, os.Stdin, hc, stdout)
	}
	if *setupKeyFile != "" {
		f, err := os.OpenFile(*setupKeyFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		return setupKeyAgain(ctx, kiffAPI, env("E2E_KIFF_SESSION"), cfg.phone, setupAgentID, &http.Client{Timeout: 30 * time.Second}, f, stdout)
	}
	if *signin != "" {
		// Before a person is asked to approve anything: with the session it replaces, where the account's setup agent
		// stands. One that holds Cards would have Setup's draft refused after the click, so the sign-in then renews
		// the session alone and keeps Setup's key.
		tenant, keepSetup, err := signinStanding(ctx, kiffAPI, env("E2E_KIFF_SESSION"), cfg.phone, stdout)
		if err != nil {
			return err
		}
		// With no -account, the account is the one the session it replaces is on (in a workflow, where the
		// session is and the account's id is posted nowhere). The approval must still be on that account.
		if *account == "" {
			*account = tenant
		}
		f, err := os.OpenFile(*signin, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		// E2E_APPROVAL_KEY, when set, goes in the sign-in: KIFF binds it to the new session, which is the only way a
		// test phone's session holds one (it can't register one after).
		approval, err := testaccount.ParseApprovalKey(env("E2E_APPROVAL_KEY"), signinKey)
		if err != nil {
			return err
		}
		return kiffSignIn(ctx, kiffAPI, *account, setupAgentID, signinKey, approval, keepSetup || *sessionAlone, &http.Client{Timeout: 30 * time.Second}, f, stdout)
	}
	cfg.session, cfg.setupKey = env("E2E_KIFF_SESSION"), env("E2E_SETUP_KEY")
	if *exportMineRead {
		return runExportMine(ctx, kiffAPI, cfg, stdout)
	}
	if *archive != "" {
		return runArchive(ctx, kiffAPI, cfg, *archive, stdout)
	}
	if *finishedGrants {
		return runFinishedGrants(ctx, kiffAPI, cmp.Or(env("E2E_PLANQUE"), "https://planque.kiff.dev"), cfg, stdout)
	}
	if *disconnect != "" {
		return runDisconnect(ctx, kiffAPI, cmp.Or(env("E2E_PLANQUE"), "https://planque.kiff.dev"), cfg, *disconnect, stdout)
	}
	return errors.New("say what to run: -say, -weekly, or one of the account's own tools (-h lists them)")
}

// test is one run of the scenario, and what it must clean up.
type test struct {
	cfg    config
	out    *redacting
	hc     *http.Client
	run    string // names this run's agents and keys
	tenant string

	kiff  *client
	phone *phone
	pk    *ecdsa.PrivateKey // the phone's key: KIFF's sign-in and the owner's answers

	keys *memory.Drafts // the agents' KIFF keys, by reference, and taf drafts

	// draftViews are KIFF's latest view of each draft read, by draft: what
	// the owner reads on the approval, where KIFF offers "it only reads"
	// (ownerReadPicks).
	draftViews map[string]map[string]any
	// ownerReads are the tools the owner said only read on a confirm, where
	// KIFF's preview offered it, in the order confirmed.
	ownerReads []string
}

// logf is a detail of a step: in the log for a run by hand only (see
// redacting), and always in the transcript, which the nightly keeps private
// so a failed chat can be read afterwards (kiff/agents#78).
func (t *test) logf(format string, args ...any) {
	if !t.out.ci {
		fmt.Fprintf(t.cfg.log, "  "+format+"\n", args...)
	}
	if t.cfg.transcript != nil {
		fmt.Fprintf(t.cfg.transcript, format+"\n", args...)
	}
}

// enrol makes sure planque has the owner's phone: the first time, the
// phone mints planque's connector key in KIFF (a signed setup call, as tafs
// does) and enrols with it. Afterwards it is enrolled already.
func (t *test) enrol(ctx context.Context) error {
	a, err := t.phone.Planque.Do(ctx, http.MethodGet, t.phone.AccountPath()+"/grants", nil)
	if err != nil {
		return err
	}
	switch {
	case a.Status == http.StatusOK:
		t.logf("the phone is enrolled with planque")
		return nil
	case a.Status != http.StatusForbidden:
		return fmt.Errorf("planque doesn't take the test phone (another phone is enrolled for this account?): %w", a.Err())
	}
	k, err := t.kiff.Do(ctx, http.MethodPost, "/v1/keys", map[string]any{"label": "planque (e2e)", "roles": []string{"connector"}})
	if err != nil || k.Err() != nil {
		return fmt.Errorf("minting planque's connector key: %v %v", err, k.Err())
	}
	connector, _ := k.Body["plaintext"].(string)
	a, err = t.phone.Planque.Do(ctx, http.MethodPost, t.phone.AccountPath()+"/enrolment",
		map[string]string{"connector_key": connector})
	if err != nil || a.Err() != nil {
		return fmt.Errorf("enrolling the phone with planque: %v %v", err, a.Err())
	}
	t.logf("the phone enrolled with planque, with a connector key it minted")
	return nil
}

// askedGrant is a grant as planque lists it to the agent that asked for it.
type askedGrant struct {
	ID     string `json:"id"`
	Agent  string `json:"agent"`
	Status string `json:"status"`
}

// askedGrants is every grant the test's setup agent asked for, on any taf.
func (t *test) askedGrants(ctx context.Context) ([]askedGrant, error) {
	c := &client{Base: strings.TrimRight(t.cfg.planque, "/"), HTTP: t.hc, Auth: func(req *http.Request, _ []byte) {
		req.Header.Set("Authorization", "Bearer "+t.cfg.setupKey)
	}}
	a, err := c.Do(ctx, http.MethodGet, t.phone.AccountPath()+"/asked-grants", nil)
	if err != nil {
		return nil, err
	}
	if err := a.Err(); err != nil {
		return nil, fmt.Errorf("planque asked-grants: %w", err)
	}
	var out struct {
		Grants []askedGrant `json:"grants"`
	}
	if err := json.Unmarshal([]byte(a.Raw), &out); err != nil {
		return nil, fmt.Errorf("planque asked-grants: %w", err)
	}
	return out.Grants, nil
}

// component is one component the setup agent showed.
type component struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Grant string `json:"grant"`
	Draft string `json:"draft"`
	Taf   *struct {
		Agent string `json:"agent"`
		Name  string `json:"name"`
		Job   string `json:"job"`
		Draft string `json:"draft"`
		// An improvement's (kiff/tafs#107): the taf it is the next version of.
		Improves string `json:"improves"`
		Note     string `json:"note"`
		Notes    string `json:"notes"`
		// A new taf's job of its own (kiff/tafs#476): what each run is asked, and how it works.
		Kickoff      string `json:"kickoff"`
		Instructions string `json:"instructions"`
		// Disclose is what KIFF starts with the disclosure line: the tools that
		// write to people outside, and their text fields (signsWhatWasAgreed).
		Disclose []struct {
			Tool   string   `json:"tool"`
			Fields []string `json:"fields"`
		} `json:"disclose"`
	} `json:"taf"`
	Title string `json:"title"`
	Text  string `json:"text"`
	// The card's own button words and note (kiff/tafs#75), graded with its text.
	Yes   string `json:"yes"`
	No    string `json:"no"`
	Note  string `json:"note"`
	Steps []struct {
		Label  string `json:"label"`
		Status string `json:"status"`
	} `json:"steps"`
	Options []option `json:"options"`
	// A questions card's questions (kiff/tafs#138 item 57).
	Questions []question `json:"questions"`
	// A rules notice's rules, as data beside its words: one per tool.
	Rules []shownRule `json:"rules"`
	// A confirm that agrees to a rules notice: the notice's id.
	Agrees string `json:"agrees"`
	// When an approval's new taf works, and whether that was the agent's idea, as tafs cloud marks it. Signs has the words
	// that every app draws above the yes.
	Once      string `json:"once"`
	Cron      string `json:"cron"`
	Suggested bool   `json:"suggested"`
	// Whether it works as soon as it's set up, what that first run works on, and whose idea it was.
	AtSetup *struct {
		Runs      bool   `json:"runs"`
		On        string `json:"on"`
		Suggested bool   `json:"suggested"`
	} `json:"at_setup"`
	Signs struct {
		Words string `json:"words"`
	} `json:"signs"`
	Lang string `json:"lang"`
}

// shownRule is one tool's rule on a rules notice: its tool by planque's name, what each call does, and its figures.
type shownRule struct {
	Tool     string       `json:"tool"`
	EachCall string       `json:"each_call"`
	Limits   []shownLimit `json:"limits"`
	Purchase *shownBuys   `json:"purchase"`
	// Suggested, as tafs cloud marks it: the tool is Coach's idea, not the person's. For is the tool it says needs it.
	Suggested bool `json:"suggested"`
	For       struct {
		Tool string `json:"tool"`
	} `json:"for"`
}

// shownBuys is where a rule buys: the kinds of shop, and for each the words of the person's that name it, or that they were
// Coach's idea.
type shownBuys struct {
	Categories []string `json:"categories"`
	Asked      []struct {
		Kind  string `json:"kind"`
		Words string `json:"words"`
	} `json:"asked"`
	Suggested bool `json:"suggested"`
}

// shownLimit is one of a rule's figures, and what happens past it.
type shownLimit struct {
	Of     string `json:"of"`
	Window string `json:"window"`
	Most   *int64 `json:"most"`
	Past   string `json:"past"`
	// Per, on a total for each item: the argument the Card's aggregate counts it by.
	Per string `json:"per"`
	// Suggested, as tafs cloud marks it: the person never gave this figure.
	Suggested bool `json:"suggested"`
}

// option is one answer to a confirm or a question.
type option struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// question is one of a questions card's questions.
type question struct {
	ID      string   `json:"id"`
	Text    string   `json:"text"`
	Multi   bool     `json:"multi"`
	Options []option `json:"options"`
	Note    string   `json:"note"`
}

// activity is KIFF's record of the account's calls (GET /v1/me/activity),
// as much as the e2e reads.
type activity struct {
	Calls []struct {
		Actor   string `json:"actor_id"`
		Action  string `json:"action_name"`
		Outcome string `json:"outcome"`
		// Kind is what came of the call, in KIFF's own code: done, approved, not_done, sending, unknown, held or refused.
		Kind string    `json:"kind"`
		At   time.Time `json:"created_at"`
	} `json:"calls"`
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 240 {
		s = string(r[:240]) + "…"
	}
	return s
}
