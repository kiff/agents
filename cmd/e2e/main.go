// Command e2e tries tafs as a person meets them, on our own test accounts.
//
//	-say           one sentence typed to Coach on tafs cloud, answered, connected and signed as a phone does, and what the
//	               taf then does with it (say.go)
//	-weekly        the weekly proof of one family of apps: a real Coach chat, approved through its component alone
//	-proof         the proof of one app, with no model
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
	"github.com/kiff/agents/tool/show"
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
	phone                      string
	approvalKey                string // E2E_APPROVAL_KEY: the phone's approval key (testaccount.ApprovalKeyReady)
	made                       string // -made: the file each taf this run makes is added to, for -sweep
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

func run(ctx context.Context, args []string, stdout *redacting, env func(string) string) error {
	// Before anything else: a test run reads the test stack's hosts alone, or nothing starts.
	if err := stack.Check(env); err != nil {
		return err
	}
	fs := flag.NewFlagSet("e2e", flag.ContinueOnError)
	stdout.ci = env("CI") == "true"
	cfg := config{log: stdout}
	maxCost := fs.Float64("max-cost", 3, "the most each run of the test may spend on the model, in US dollars")
	sayFile := fs.String("say", "", "only this, on the test stack (say.go): a JSON file with a person's sentence, the fact Coach may be told and the requests to make after; "+
		"what was signed goes to -transcript, the outcomes to the log, and it grades neither. -max-cost bounds it")
	fs.StringVar(&cfg.made, "made", env("E2E_MADE"), "a file each taf this run makes is added to (default $E2E_MADE), for -sweep after it; empty: none")
	disconnect := fs.String("disconnect", "", "only this: disconnect the test account's one grant whose id starts with this (grt_ and at least 4 more), as the owner's phone "+
		"(disconnect.go), a one-off for a grant an earlier run left. Needs E2E_KIFF_SESSION and E2E_PHONE_KEY")
	finishedGrants := fs.Bool("finished-grants", false, "only this: delete the test account's finished grants (disconnected or failed) with their own records, as the owner's phone "+
		"(finished.go), counted before and after; planque keeps one that still holds a secret. Needs E2E_KIFF_SESSION and E2E_PHONE_KEY")
	runsRead := fs.Bool("runs-read", false, "only this: the test account's own tafs and their runs of the last 72 h, read through tafs cloud's API "+
		"on the account's session alone (runsread.go), printed as codes and counts only. Needs E2E_KIFF_SESSION")
	handlingRead := fs.Bool("handling-read", false, "only this: each of the test account's own tafs' running list (handling on GET /v1/tafs/{id}/conversation), read through tafs cloud's API "+
		"on the account's session alone (handlingread.go), printed as fields and counts only. Needs E2E_KIFF_SESSION")
	handover := fs.String("handover", "", "only this, and paid (one Coach improve chat): Coach improves the test account's one taf whose id starts with this, through tafs cloud's "+
		"improve route as the apps do, and nothing reads the chat; it holds when tafs cloud makes the version by itself (handover.go). Needs E2E_KIFF_SESSION")
	archive := fs.String("archive", "", "only this: archive the test account's one taf whose id starts with this (agt_ and at least 4 more), as the owner's phone "+
		"(archive.go), a one-off for a taf a run made but never recorded for the sweep. Never Setup's agent. Needs E2E_KIFF_SESSION and E2E_PHONE_KEY")
	evalCardsMode := fs.Bool("eval-cards", false, "only this, by hand, on the test stack (E2E_STACK=test): issue the Eval agent's four Cards, "+
		"production's, pinned in evalcards.go, to chargebacks-eval, an agent holding none; step 1 previews, step 2 (-digest, -contract) submits")
	cardClassID := fs.String("card-class", "", "only this, by hand (cardclass.go): revise the test account's one Card with this id, in force and held by one agent, "+
		"to open -class on its -tool grant and change nothing else, as the owner's phone. Without -digest it previews and submits nothing; "+
		"with -digest and -contract (the two digests the preview printed) it submits exactly that. Needs E2E_KIFF_SESSION and E2E_PHONE_KEY")
	cardClassTool := fs.String("tool", "", "-card-class: the action whose grant opens the class, e.g. close_dispute")
	cardClassClass := fs.String("class", "", "-card-class: the class to open, e.g. irreversible")
	cardClassDigest := fs.String("digest", "", "-card-class: step 2, the openings digest step 1's preview printed")
	cardClassContract := fs.String("contract", "", "-card-class: step 2, with -digest, the contract digest step 1's preview printed")
	cardClassCount := fs.Int64("count", 0, "-card-class: also add a count total of this many calls (with -window), when the Card has none, or the number a pinned raise sets: "+
		"KIFF asks the owner on each call of an opened irreversible class unless the Card also counts its calls")
	cardClassWindow := fs.String("window", "", "-card-class -count: the count total's window, e.g. calendar_day")
	cardClassReadBack := fs.Bool("readback", false, "-card-class: read the Card in force and print it, its words and hold; nothing previewed or submitted")
	probeGuardExpect := fs.String("probe-guard", "", "only this, by hand (probeguard.go): five Cards, the browser's pay Card and its fill and click Card each with and without "+
		"KIFF's guard and a Card of reads with the guard's shape unmarked, through KIFF's draft preview (stored nowhere, confirmed never), each answer beside KIFF's with its ceiling on accept off and on; "+
		"holds when live KIFF reads as this one, off or on. Needs E2E_KIFF_SESSION and E2E_PHONE_KEY")
	exportMineRead := fs.Bool("export-mine", false, "only this, and free: read what Download my data gives the test account's owner at KIFF "+
		"(GET /v1/me/export/mine, exportmine.go) and check it holds their own answers and devices only, with no key or signature; "+
		"counts printed, nothing sent. Needs E2E_KIFF_SESSION and E2E_PHONE_KEY")
	sweepMode := fs.Bool("sweep", false, "only the teardown: archive the tafs -made names that are still there, as the owner's phone "+
		"(sweep.go). Needs E2E_KIFF_SESSION and E2E_PHONE_KEY")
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
	approvalKeyFile := fs.String("approval-key", "", "only this: make the test phone's approval key (a second key, never the phone key), write it to this file (0600) "+
		"and print its fingerprints for KIFF_PROOF_TEST_KEYS; the E2E sign-in workflow seals it with age as it's written. Needs nothing else")
	pilotSignin := fs.String("pilot-signin", "", "once, on the machine that runs a robot test user, before its account is a proof test account: make a phone key, print its "+
		"fingerprints for KIFF_PROOF_TEST_KEYS, sign it in to KIFF on that user's own -account (a person approves in a browser), make no agent, and write "+
		"the session's token and the key to this new file (0600; an existing one is never overwritten)")
	keyFile := fs.String("key", "", "-signin and -pilot-signin: the file -phone-key wrote (without it, a new key is made)")
	account := fs.String("account", "", "-signin: the test's own account's id (by default the account E2E_KIFF_SESSION is on)")
	proofName := fs.String("proof", "", "only this: the proof of one app (proof.go), "+
		"model-free, on the test account, posted to KIFF from a GitHub run: "+strings.Join(proofAppNames(), ", ")+
		". Needs PROOF_TENANT, PROOF_PHONE_KEY, PROOF_KIFF_SESSION, E2E_SETUP_KEY and the app's sandbox key, from the kiff-test environment")
	weeklyName := fs.String("weekly", "", "only this: the weekly proof of one family (weekly_main.go): a real Coach chat on tafs cloud, approved through "+
		"its component route alone, on the test account. Needs PROOF_TENANT, PROOF_PHONE_KEY, PROOF_KIFF_SESSION, E2E_SETUP_KEY and the family's sandbox key")
	weeklySheetsRun := fs.Bool("weekly-sheets", false, "only this, by hand: the Sheets dry run (weekly_sheets.go), a real Coach chat on tafs cloud "+
		"up to its approval card, never approved, then a second new chat. Needs PROOF_TENANT, PROOF_PHONE_KEY, PROOF_KIFF_SESSION and E2E_SETUP_KEY")
	proofDry := fs.Bool("proof-dry", false, "-proof with nothing asked, signed or posted: what the proof would ask for, its Cards and its checks. Needs no key")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *weeklySheetsRun {
		return runWeeklySheets(ctx, stdout, env)
	}
	if *sayFile != "" {
		return runSay(ctx, *sayFile, *transcript, *maxCost, stdout, env)
	}
	if *weeklyName != "" {
		return runWeeklyMode(ctx, *weeklyName, stdout, env)
	}
	if *proofName != "" || *proofDry {
		if *proofName == "" {
			return errors.New("-proof-dry goes with -proof <app>")
		}
		return runProofMode(ctx, *proofName, *proofDry, stdout, env)
	}
	var cancel context.CancelFunc
	ctx, cancel = context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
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
		return pilotSignIn(ctx, kiff.APIURL, *account, signinKey, &http.Client{Timeout: 30 * time.Second}, f, stdout)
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
		owner, err := testaccount.SetUpOwnerPhone(ctx, kiff.APIURL, pl, env("E2E_KIFF_SESSION"), cfg.phone, cfg.approvalKey, hc)
		if err != nil {
			return err
		}
		return enrolWith(ctx, kiff.APIURL, owner.Phone, os.Stdin, hc, stdout)
	}
	if *setupKeyFile != "" {
		f, err := os.OpenFile(*setupKeyFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		return setupKeyAgain(ctx, kiff.APIURL, env("E2E_KIFF_SESSION"), cfg.phone, setupAgentID, &http.Client{Timeout: 30 * time.Second}, f, stdout)
	}
	if *signin != "" {
		// Before a person is asked to approve anything: with the session it replaces, where the account's setup agent
		// stands. One that holds Cards would have Setup's draft refused after the click, so the sign-in then renews
		// the session alone and keeps Setup's key.
		tenant, keepSetup, err := signinStanding(ctx, kiff.APIURL, env("E2E_KIFF_SESSION"), cfg.phone, stdout)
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
		return kiffSignIn(ctx, kiff.APIURL, *account, setupAgentID, signinKey, approval, keepSetup || *sessionAlone, &http.Client{Timeout: 30 * time.Second}, f, stdout)
	}
	cfg.session, cfg.setupKey = env("E2E_KIFF_SESSION"), env("E2E_SETUP_KEY")
	if *sweepMode {
		return runSweep(ctx, kiff.APIURL, cmp.Or(env("E2E_PLANQUE"), "https://planque.kiff.dev"), cfg, stdout)
	}
	if *exportMineRead {
		return runExportMine(ctx, kiff.APIURL, cfg, stdout)
	}
	if *probeGuardExpect != "" {
		return runProbeGuard(ctx, kiff.APIURL, cfg, *probeGuardExpect, stdout)
	}
	if *evalCardsMode {
		return runEvalCards(ctx, kiff.APIURL, cfg, env("E2E_STACK"), *cardClassDigest, *cardClassContract, stdout)
	}
	if *cardClassID != "" {
		return runCardClass(ctx, kiff.APIURL, cfg, *cardClassID, *cardClassTool, *cardClassClass, countTotal{Limit: *cardClassCount, Window: *cardClassWindow}, *cardClassDigest, *cardClassContract, *cardClassReadBack, stdout)
	}
	if *runsRead {
		return runRunsRead(ctx, kiff.APIURL, cmp.Or(env("E2E_TAFS_CLOUD"), "https://cloud.tafs.kiff.dev"), cfg, time.Now(), stdout)
	}
	if *handlingRead {
		return runHandlingRead(ctx, kiff.APIURL, cmp.Or(env("E2E_TAFS_CLOUD"), "https://cloud.tafs.kiff.dev"), cfg, stdout)
	}
	if *handover != "" {
		return runHandover(ctx, kiff.APIURL, cmp.Or(env("E2E_TAFS_CLOUD"), "https://cloud.tafs.kiff.dev"), cfg, *handover, stdout)
	}
	if *archive != "" {
		return runArchive(ctx, kiff.APIURL, cfg, *archive, stdout)
	}
	if *finishedGrants {
		return runFinishedGrants(ctx, kiff.APIURL, cmp.Or(env("E2E_PLANQUE"), "https://planque.kiff.dev"), cfg, stdout)
	}
	if *disconnect != "" {
		return runDisconnect(ctx, kiff.APIURL, cmp.Or(env("E2E_PLANQUE"), "https://planque.kiff.dev"), cfg, *disconnect, stdout)
	}
	return errors.New("say what to run: -say, -weekly, -proof, or one of the account's own tools (-h lists them)")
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
	// A rules notice's rules, as data beside its words (draft-the-card@26):
	// one per tool, what happens past its limit and the figures the owner read.
	Rules []shownRule `json:"rules"`
	// A confirm that agrees to a rules notice: the notice's id.
	Agrees string `json:"agrees"`
	// A rules notice's lines, each with where it's kept, and their language
	// (show's kept.go): what each line claims is checked as data (unkeptLines).
	Lines []show.Line `json:"lines"`
	Lang  string      `json:"lang"`
}

// shownRule is one tool's rule on a rules notice: its tool by planque's name,
// ask or refuse past its limit, and its figures.
type shownRule struct {
	Tool   string       `json:"tool"`
	Over   string       `json:"over"`
	Limits []shownLimit `json:"limits"`
	// Suggested, as tafs cloud marks it: the tool is Coach's idea, not the person's.
	Suggested bool `json:"suggested"`
}

// shownLimit is one of a rule's figures. Its own over, when it says one, is
// what the owner agreed past that figure; else the rule's over is.
type shownLimit struct {
	Quantity string `json:"quantity"`
	Window   string `json:"window"`
	Limit    *int64 `json:"limit"`
	Over     string `json:"over"`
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

// answerQuestions is the owner's one message for a questions card, as the
// app sends it: each question's id to {value} or {own}. A test-or-live
// question gets test (kiff/tafs#89); own, when given, answers the first
// other question in the owner's words, and every question that offers
// numbers too: a limit tapped from Setup's options beside the owner's own
// limits contradicts them (Eval 43686790277: €5 and €50 typed, 50 and 200
// tapped), and a judge then grades against an owner who said both. A
// question without numbers (where requests reach the taf) takes its first
// option, as before.
func answerQuestions(c component, own string) string {
	answers := map[string]map[string]string{}
	first := true
	for _, q := range c.Questions {
		switch test, ok := modeOptions(q.Options); {
		case ok:
			answers[q.ID] = map[string]string{"value": test}
		case own != "" && (first || offersNumbers(q.Options)):
			answers[q.ID], first = map[string]string{"own": own}, false
		case len(q.Options) > 0:
			answers[q.ID] = map[string]string{"value": q.Options[0].Value}
		}
	}
	b, _ := json.Marshal(answers)
	return fmt.Sprintf("[questions %s] %s", c.ID, b)
}

// offersNumbers is whether a question's options carry a number (a limit,
// an amount, a count): the owner's own words answer it, never a tap.
func offersNumbers(options []option) bool {
	for _, o := range options {
		if strings.ContainsAny(o.Value+o.Label, "0123456789") {
			return true
		}
	}
	return false
}

// activity is KIFF's record of the account's calls (GET /v1/me/activity),
// as much as the e2e reads.
type activity struct {
	Calls []struct {
		Actor   string    `json:"actor_id"`
		Action  string    `json:"action_name"`
		Outcome string    `json:"outcome"`
		At      time.Time `json:"created_at"`
	} `json:"calls"`
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 240 {
		s = string(r[:240]) + "…"
	}
	return s
}

// deskOf is the fake vendor's desk, from its MCP server's address (…/mcp).
func deskOf(vendor string) string {
	return strings.TrimSuffix(strings.TrimRight(vendor, "/"), "/mcp") + "/desk"
}
