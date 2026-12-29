// Command lambda is the server on AWS Lambda: one function behind a function
// URL with AWS_IAM auth and invoke mode RESPONSE_STREAM, so server-sent
// events reach the client as they happen, which also takes EventBridge
// Scheduler's firings and executes background runs, each sent to it by an
// asynchronous invoke of itself.
//
// Everything account-specific comes from the environment, never from code:
//
//	AGENTS_TABLE      the DynamoDB table (store/dynamodb's)
//	AGENTS_CALLERS    assumed-role ARN prefixes allowed to call, comma-separated (lambdaurl.Auth)
//	AGENTS_GATEWAYS   the gateways an agent may name, comma-separated; KIFF's by default
//	AGENTS_TENANT_RUNS  how many runs a tenant may have going at once (PENDING or RUNNING);
//	                  10 by default. A request over it is 429.
//	AGENTS_KIFF_API   the KIFF API held calls are withdrawn from; KIFF's by default, and
//	                  required when AGENTS_GATEWAYS is set, so the two name the same KIFF
//	SCHEDULE_GROUP    EventBridge Scheduler's schedule group
//	SCHEDULE_TARGET   the function each firing invokes: this one
//	SCHEDULE_ROLE     the role EventBridge Scheduler invokes it with
//	AGENTS_SECRETS_PREFIX    the name prefix of the agents' KIFF keys in Secrets Manager (registry/secretsmanager)
//	AGENTS_MODEL_KEY_SECRET  the name of the secret holding the model provider's key; not under AGENTS_SECRETS_PREFIX
//	AGENTS_DRAFTS_PREFIX     the name prefix of taf drafts' claim secrets (#91); not under AGENTS_SECRETS_PREFIX.
//	                         Unset: no agent gets the draft tool, and POST /drafts/{id}/claim isn't served
//	AGENTS_DRAFTS_KMS_KEY    the KMS key draft records are sealed with, in the table (store/dynamodb Drafts).
//	                         Set: records are written there only, and the secrets under AGENTS_DRAFTS_PREFIX
//	                         are only read, for records written before. Unset: records stay secrets, as before
//	AGENTS_KEYS_KMS_KEY      the KMS key the tafs' KIFF keys are sealed with, in the table (store/dynamodb Keys);
//	                         another key than AGENTS_DRAFTS_KMS_KEY. Set: keys are written there only, through
//	                         PUT and DELETE /tenant/keys/{ref}, and a secret under AGENTS_SECRETS_PREFIX is moved
//	                         on its first read and deleted. Unset: keys stay secrets, as before
//	AGENTS_KEY_WRITERS       with AGENTS_KEYS_KMS_KEY: the caller roles that may write keys, each one of
//	                         AGENTS_CALLERS (tafs cloud's only)
//	AGENTS_ATTACHMENTS_BUCKET the private S3 bucket of the files people attach to chat messages
//	                         (kiff/tafs#209). Unset: no file is attached, and a message naming one is refused
//
// An EventBridge Scheduler schedule sends {"sweep":{}} every minute, through
// SCHEDULE_ROLE: the sweep ends the runs nobody else is left to end, and
// sends paused runs whose held calls KIFF resolved to the background to
// continue (cmd/kiffalerts records the answers).
//
// Lambda sets AWS_LAMBDA_FUNCTION_NAME itself: a background run is an
// asynchronous invoke of this same function, with a run event (runs.go).
//
// Who may invoke the function is the only guard on who the caller is: the
// function reads the signer Lambda verified from the event, and a direct
// invoke can send any event, a made-up function URL request naming tafs
// cloud's role and any tenant included. The code can't tell the two apart, so
// the function's resource policy and IAM must hold this:
//
//   - Only SCHEDULE_ROLE, and the function's own role on this function (to
//     send background runs), may call lambda:InvokeFunction directly. A run
//     event only executes a stored run once, as a request would.
//   - The function's asynchronous retries are off (MaximumRetryAttempts 0).
//   - Its role reads only secrets under AGENTS_SECRETS_PREFIX and the model
//     key's secret. With AGENTS_KEYS_KMS_KEY it may delete those under
//     AGENTS_SECRETS_PREFIX too, and Encrypt and Decrypt with that key only
//     under the encryption context {purpose, tenant, ref}.
//   - tafs cloud's role gets lambda:InvokeFunctionUrl, plus
//     lambda:InvokeFunction only under the lambda:InvokedViaFunctionUrl
//     condition, if the account's function URL authorization needs both.
//   - iam:PassRole on SCHEDULE_ROLE is limited to the operators who deploy,
//     so nobody else can make a schedule that invokes the function with an
//     event of their own.
//
// AGENTS_CALLERS ARNs are in the aws partition (arn:aws:sts::), as in every
// region tafs uses.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	ddb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	lambdasvc "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	sch "github.com/aws/aws-sdk-go-v2/service/scheduler"
	sm "github.com/aws/aws-sdk-go-v2/service/secretsmanager"

	"github.com/kiff/agents/attach"
	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/exports"
	"github.com/kiff/agents/files"
	tafkeys "github.com/kiff/agents/keys"
	"github.com/kiff/agents/logsafe"
	"github.com/kiff/agents/logsafe/anthropiclog"
	"github.com/kiff/agents/logsafe/awslog"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/model/anthropic"
	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/registry/secretsmanager"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/schedule"
	"github.com/kiff/agents/schedule/eventbridge"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/server/lambdaurl"
	"github.com/kiff/agents/server/reqlog"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/dynamodb"
	blobs3 "github.com/kiff/agents/store/s3"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/deliverfile"
	tooldrafts "github.com/kiff/agents/tool/drafts"
	"github.com/kiff/agents/tool/followup"
	"github.com/kiff/agents/tool/kiff"
	toolmemory "github.com/kiff/agents/tool/memory"
	"github.com/kiff/agents/tool/outcome"
	"github.com/kiff/agents/tool/planque"
	"github.com/kiff/agents/tool/result"
	"github.com/kiff/agents/tool/workout"
)

func main() {
	// An AWS call's error is logged by its service, operation and code.
	logsafe.Describe(awslog.Parts)
	// A turn the Claude API refused is logged by its status, type, request id and field.
	logsafe.Describe(anthropiclog.Parts)
	// A turn refused for one of its tools also says which tool, by name.
	logsafe.Describe(anthropic.ToolParts)
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	fn, err := setup(context.Background(), log)
	if err != nil {
		log.Error("setup", logsafe.Attr(err))
		os.Exit(1)
	}
	lambda.Start(fn.handle)
}

// function is what each invocation runs.
type function struct {
	http http.Handler
	// api is the server http serves; setup keeps it so its wiring can be read.
	api       *server.Server
	schedules *schedule.Service
	runner    server.Runner
	// runs is where fire reads a schedule's earlier runs, to tell a firing's
	// run how the last one that worked ended; nil: it isn't told.
	runs    run.Runs
	sweeper func(ctx context.Context, now time.Time) (int, error)
	// files are the attached files the sweep removes when due; nil: none.
	files *attach.Service
	// delivered are the files tafs' runs deliver, which the sweep removes
	// after 30 days; nil: none.
	delivered *files.Service
	// exports are people's own data exports, which the sweep removes after
	// 24 hours; nil: none.
	exports *exports.Service
	// cont is how the sweep continues a resolved paused run; setup keeps it
	// so its wiring can be read.
	cont func(ctx context.Context, tenant, id string) error
	// kiffAPI is the KIFF API Withdraw goes to; setup keeps it so its wiring
	// can be read.
	kiffAPI string
	// moveOld copies every key's old secret into the table, leaving the old
	// secrets for their deletion (the move_old_keys event); nil: keys aren't
	// kept in the table.
	moveOld func(ctx context.Context) (moveCounts, error)
	// moveOldAccounts copies each KIFF account's old alert secret into the
	// table (the move_old_accounts event); nil: they aren't kept there.
	moveOldAccounts func(ctx context.Context) (moveCounts, error)
	// now is the clock; nil is time.Now.
	now func() time.Time
	log *slog.Logger
}

func setup(ctx context.Context, log *slog.Logger) (*function, error) {
	env := func(name string) (string, error) {
		v := strings.TrimSpace(os.Getenv(name))
		if v == "" {
			return "", fmt.Errorf("set %s", name)
		}
		return v, nil
	}
	var missing []error
	need := func(name string) string {
		v, err := env(name)
		missing = append(missing, err)
		return v
	}
	table, callers := need("AGENTS_TABLE"), need("AGENTS_CALLERS")
	group, target, role := need("SCHEDULE_GROUP"), need("SCHEDULE_TARGET"), need("SCHEDULE_ROLE")
	prefix, keySecret := need("AGENTS_SECRETS_PREFIX"), need("AGENTS_MODEL_KEY_SECRET")
	self := need("AWS_LAMBDA_FUNCTION_NAME")
	if err := errors.Join(missing...); err != nil {
		return nil, err
	}
	if err := outsidePrefix(keySecret, prefix); err != nil {
		return nil, err
	}
	gateways := []string{kiff.URL}
	if v := strings.TrimSpace(os.Getenv("AGENTS_GATEWAYS")); v != "" {
		gateways = split(v)
	}
	// Planques an agent may ask for vendor access through (#91); none
	// unless set, so no agent gets the planque tool by default.
	planques := split(os.Getenv("AGENTS_PLANQUES"))
	// The URLs a run may be announced to (kiff/tafs#206), exactly; none
	// unless set, so no run is announced by default.
	notifyURLs := split(os.Getenv("AGENTS_NOTIFY_URLS"))
	for _, u := range notifyURLs {
		if p, err := url.Parse(u); err != nil || p.Scheme != "https" || p.Host == "" {
			return nil, fmt.Errorf("lambda: AGENTS_NOTIFY_URLS: %q is not an https URL", u)
		}
	}
	maxActive, err := tenantRuns(os.Getenv("AGENTS_TENANT_RUNS"))
	if err != nil {
		return nil, err
	}
	kiffAPI, err := kiffAPIFor(os.Getenv("AGENTS_GATEWAYS"), os.Getenv("AGENTS_KIFF_API"))
	if err != nil {
		return nil, err
	}
	auth, err := lambdaurl.Auth(split(callers))
	if err != nil {
		return nil, err
	}
	// An overview has server.OverviewReads out at once. The SDK keeps ten
	// connections of a host and closes the rest, so each overview would open most
	// of its own again.
	client := awshttp.NewBuildableClient().WithTransportOptions(func(t *http.Transport) {
		t.MaxIdleConnsPerHost = server.OverviewReads
	})
	cfg, err := config.LoadDefaultConfig(ctx, config.WithHTTPClient(client))
	if err != nil {
		return nil, err
	}
	db := ddb.NewFromConfig(cfg)
	store := dynamodb.New(db, table)
	agents := dynamodb.NewAgents(db, table)
	skills := dynamodb.NewSkills(db, table)
	// What each account's chats cost, for AI fair use (kiff/tafs#193): kept
	// in the same table, counted only for the chats tafs cloud names a period
	// for.
	use := dynamodb.NewUsage(db, table)
	secrets := sm.NewFromConfig(cfg)
	llm := &keyedModel{
		key:  func(ctx context.Context) (string, error) { return modelKey(ctx, secrets, keySecret) },
		make: func(key string) model.Model { return anthropic.New(option.WithAPIKey(key)) },
	}
	oldKeys := secretsmanager.New(secrets, prefix)
	var keys registry.Secrets = oldKeys
	// A secret per key costs as long as it's kept: with a key of their own,
	// the tafs' keys go to the table, sealed, written by tafs cloud through
	// the API (PUT and DELETE /tenant/keys/…); the secrets are read, moved
	// on that read, and deleted.
	var keyRecords *dynamodb.Keys
	var movingKeys tafkeys.Moving
	if kk := strings.TrimSpace(os.Getenv("AGENTS_KEYS_KMS_KEY")); kk != "" {
		keyRecords = dynamodb.NewKeys(db, table, kms.NewFromConfig(cfg), kk)
		movingKeys = tafkeys.Moving{New: keyRecords, Old: secretsmanager.NewOldKeys(oldKeys, secrets),
			Log: func(msg, tenant, ref string, err error) {
				log.Warn(msg, "tenant", tenant, "ref", ref, logsafe.Attr(err))
			}}
		keys = movingKeys
	}
	keyWriters := split(os.Getenv("AGENTS_KEY_WRITERS"))
	for _, w := range keyWriters {
		if !slices.Contains(split(callers), w) {
			return nil, fmt.Errorf("lambda: AGENTS_KEY_WRITERS %q is not one of AGENTS_CALLERS", w)
		}
	}
	if keyRecords != nil && len(keyWriters) == 0 {
		return nil, errors.New("lambda: AGENTS_KEYS_KMS_KEY needs AGENTS_KEY_WRITERS: no caller could write a key")
	}
	// A run started with notify is announced when it ends or pauses, from
	// any path that moves it (kiff/tafs#206). Every run that ends having
	// used AI is reported to KIFF with its agent's key, which keeps it and
	// works out its credits: run records go with their agents' keep rules.
	runs := run.Reporting{
		Runs:   run.Notifying{Runs: dynamodb.NewRuns(db, table), Log: func(msg string, err error) { log.Warn(msg, logsafe.Attr(err)) }},
		Report: kiff.UsageReporter(agents, keys, runHTTP(usageTimeout), kiffAPI),
		Log:    func(msg string, err error) { log.Warn(msg, logsafe.Attr(err)) },
	}
	var claims *drafts.Service
	var draftRecords *dynamodb.Drafts
	if dp := strings.TrimSpace(os.Getenv("AGENTS_DRAFTS_PREFIX")); dp != "" {
		if strings.HasPrefix(dp, prefix) || strings.HasPrefix(prefix, dp) {
			return nil, fmt.Errorf("lambda: AGENTS_DRAFTS_PREFIX %q and AGENTS_SECRETS_PREFIX %q must not overlap: a key reference could name a claim secret", dp, prefix)
		}
		var store drafts.Store = secretsmanager.NewDrafts(secrets, dp)
		// A secret per draft costs as long as it's kept: with a key, records
		// go to the table, sealed, and leave on their own; the secrets are
		// only read, for records written before.
		if kk := strings.TrimSpace(os.Getenv("AGENTS_DRAFTS_KMS_KEY")); kk != "" {
			draftRecords = dynamodb.NewDrafts(db, table, kms.NewFromConfig(cfg), kk)
			store = drafts.Moving{New: draftRecords, Old: secretsmanager.NewDrafts(secrets, dp), Log: func(msg string, err error) { log.Warn(msg, logsafe.Attr(err)) }}
		}
		var claimKeys drafts.Keys = secretsmanager.NewKeys(oldKeys, secrets)
		if keyRecords != nil {
			claimKeys = tafkeys.Claims{Moving: movingKeys}
		}
		claims = &drafts.Service{Store: store, Keys: claimKeys,
			KIFF: runDrafts(kiffAPI), Log: log}
		// The apps that a new taf's approval names are connected by the taf's own key as it's claimed: only with one
		// planque configured, so the address is never a choice.
		if len(planques) == 1 {
			claims.Planque = planque.DraftConnector(runHTTP(connectTimeout), planques[0])
		}
	}
	warm := runSessions()
	// A step paused in the owner's Chrome waits for the person, reading its run
	// at planque (tool/kiff/pause.go): only with one planque configured, so the
	// address is never a choice.
	if len(planques) == 1 {
		warm.Planque = planques[0]
	}
	// Where runs' turns go: the Claude API, unless Bedrock is configured as
	// the source or the backup (sourceConfig; off by default).
	sc, err := sourceConfigFrom(os.Getenv)
	if err != nil {
		return nil, err
	}
	// Record totals (runner.Runner.RecordTotals) only with AGENTS_TOTALS=record: off until the
	// callers show a run's count beside its words, so live agents change only then.
	// Kept sends (runner.Runner.KeepSends) only with AGENTS_KIFF_HOLD=on: off until KIFF holds a call
	// when asked, and a live hold is read back.
	rn := &runner.Runner{Runs: runs, Sessions: store, RecordTotals: strings.TrimSpace(os.Getenv("AGENTS_TOTALS")) == "record", KeepSends: strings.TrimSpace(os.Getenv("AGENTS_KIFF_HOLD")) == "on", Builder: &registry.Builder{
		Agents: agents, Secrets: keys, Skills: skills,
		Model: sourced(llm, sc, cfg, use, func(msg string, err error) { log.Warn(msg, logsafe.Attr(err)) }), Gateways: gateways,
		// A chat's next message reuses its agent's gateway session for up to two
		// minutes, keyed by tenant, agent and key (kiff.Sessions): its handshake
		// is skipped, and its tools are listed afresh each run.
		Connect: func(ctx context.Context, tenant, agent, gateway, key string) ([]tool.Tool, error) {
			return warm.Tools(ctx, gateway, tenant, agent, key)
		},
		Own: func(tenant, agent string, version int) []tool.Tool {
			return []tool.Tool{toolmemory.New(store, tenant, agent, version), workout.New()}
		},
		Drafts: draftTool(claims),
		// A taf hands its owner a step it may never take, with its own key.
		YourStep: func(key string) tool.Tool { return runYourStep(kiffAPI, key) },
		Planques: planques,
		Planque: func(base, gateway, tenant, key string) tool.Tool {
			return runPlanque(base, gateway, tenant, key)
		},
	}, Collect: kiff.Collect, Settle: kiff.Settle, Usage: use, Days: dynamodb.NewDays(db, table), Log: log,
		// Before each new run, KIFF's balance, with the agent's own key: an
		// allowed answer is kept a minute per agent, a refusal never.
		Allowance: kiff.AllowanceChecker(agents, keys, runHTTP(allowanceTimeout), kiffAPI, nil),
		Unstarted: runs.Report}
	// What a chat keeps of its reads for its next messages, sealed under the
	// tenant's own key (#172): off unless set, so nothing is kept by default.
	var sealingRecords *dynamodb.SealingKeys
	if sp := strings.TrimSpace(os.Getenv("AGENTS_SEALING_PREFIX")); sp != "" {
		if strings.HasPrefix(sp, prefix) || strings.HasPrefix(prefix, sp) {
			return nil, fmt.Errorf("lambda: AGENTS_SEALING_PREFIX %q and AGENTS_SECRETS_PREFIX %q must not overlap: a key reference could name a sealing key", sp, prefix)
		}
		oldSealing := secretsmanager.NewSealingKeys(secrets, sp)
		rn.Sealer = &session.KeySealer{Keys: oldSealing.Key}
		// With a KMS key of their own purpose, the sealing keys are kept in
		// the table instead: a tenant's old secret is moved there, its same
		// bytes, on its first read, and left for its deletion.
		if sk := strings.TrimSpace(os.Getenv("AGENTS_SEALING_KMS_KEY")); sk != "" {
			sealingRecords = dynamodb.NewSealingKeys(db, table, kms.NewFromConfig(cfg), sk)
			sealingRecords.Old = func(ctx context.Context, tenant string) ([]byte, error) {
				key, err := oldSealing.Existing(ctx, tenant)
				if errors.Is(err, secretsmanager.ErrNotFound) {
					return nil, dynamodb.ErrSealingKeyNotFound
				}
				return key, err
			}
			rn.Sealer = &session.KeySealer{Keys: sealingRecords.Key}
		}
	}
	scheduleStore := dynamodb.NewSchedules(db, table)
	// A question in a run a schedule started waits until that schedule's
	// next firing (the owner's 8b), read from the store as it is now.
	rn.NextFiring = nextFiring(scheduleStore)
	rn.Timetable = timetable(scheduleStore, log)
	schedules := &schedule.Service{
		Store: scheduleStore,
		// A check that couldn't be used says why, in one line (schedule.CheckReason).
		Log: log,
		// Each firing is kept in its schedule's history: run, or skipped as
		// missed or busy (schedule.Schedule's rules).
		History: scheduleStore,
		Busy:    agentAtWork(runs),
		// busy: latest keeps one firing per agent waiting until it is free.
		Waitings: dynamodb.NewWaitings(db, table),
		// A firing whose run couldn't begin is held for the sweep, which
		// hands it to an invocation of its own.
		Helds:     dynamodb.NewHelds(db, table),
		Again:     again(lambdasvc.NewFromConfig(cfg), self),
		Scheduler: eventbridge.New(sch.NewFromConfig(cfg), group, target, role),
		// The registry's Get is a consistent read, as Fire needs: it deletes
		// the schedules of an agent Live reports gone.
		Live: func(ctx context.Context, tenant, agent string) (bool, error) {
			_, err := agents.Get(ctx, tenant, agent)
			if errors.Is(err, registry.ErrNotFound) {
				return false, nil
			}
			return err == nil, err
		},
		// A follow-up fires only under the version it was set under.
		Version: func(ctx context.Context, tenant, agent string) (int, error) {
			d, err := agents.Get(ctx, tenant, agent)
			return d.Version, err
		},
	}
	// A check of a connected app reads through the agent's own Card, with
	// its own key, without the model: only a tool its gateway
	// lists as a read.
	schedules.Probe = checkRead(rn.Startable, func(ctx context.Context, tenant, agent string, c schedule.Check) (string, error) {
		return probe(ctx, rn.Builder, tenant, agent, c)
	})
	// A firing of a taf on a hosted-browser connection checks its saved sign-in first, at planque, with the taf's own
	// key (browser batch 2): only with one planque configured, so the address is never a choice.
	if len(planques) == 1 {
		schedules.SignedIn = planque.SignInChecker(agents, keys, runHTTP(signInTimeout), planques[0])
	}
	// Before a check is set to read another tool, or a version goes live with one: the same list.
	schedules.HasTool = func(ctx context.Context, tenant, agent, name string) error {
		_, err := checkTool(ctx, rn.Builder, tenant, agent, name)
		return err
	}
	// A taf's own follow-ups, on the same schedules.
	rn.Builder.FollowUp = func(tenant, agent string, version int) tool.Tool {
		return followup.New(schedules, runs, tenant, agent, version)
	}
	bg := background(lambdasvc.NewFromConfig(cfg), self)
	f := &function{
		api: &server.Server{Auth: auth, Agents: agents, Sessions: store, Notes: store, Schedules: schedules,
			Runs: runs, Runner: rn, Background: bg, Gateways: gateways, NotifyURLs: notifyURLs, MaxActive: maxActive, Log: log, Drafts: claimsOrNil(claims), Skills: skills, Usage: use, AISource: aiSource(sc)},
		kiffAPI:   kiffAPI,
		schedules: schedules,
		runner:    rn,
		runs:      runs,
		cont:      bg,
		log:       log,
	}
	// Cancelling a paused run, or removing an agent with paused runs, takes
	// back its held calls in KIFF with the agent's own key.
	f.api.Withdraw = kiff.Withdrawer(agents, keys, runHTTP(withdrawTimeout), f.kiffAPI)
	// Removing an agent archives its KIFF agent with the agent's own key,
	// which revokes that key in KIFF.
	f.api.ArchiveKIFF = kiff.Archiver(agents, keys, runHTTP(withdrawTimeout), f.kiffAPI)
	// A continue asks KIFF for the answers no alert has brought yet, with the
	// agent's own key (kiff/tafs#206).
	f.api.Answers = kiff.Answerer(agents, keys, runHTTP(withdrawTimeout))
	// A member's run, and their reads, need the account to say they may use
	// the agent (#221): asked with the agent's own key, kept a minute.
	access := kiff.Accessor(agents, keys, runHTTP(withdrawTimeout), f.kiffAPI, nil)
	f.api.Access = access
	rn.Access = access
	// What a run's requester may do now, for a service about to act for them.
	f.api.AccessNow = kiff.FreshAccessor(agents, keys, runHTTP(withdrawTimeout), f.kiffAPI)
	// A member's run grant, the person KIFF signed it for: taken
	// once KIFF mints them, AGENTS_RUN_GRANTS=take; required of every
	// member's run, =require. Unset: grants aren't taken, as before.
	if v := os.Getenv("AGENTS_RUN_GRANTS"); v == "take" || v == "require" {
		f.api.ResolveGrant = kiff.GrantResolver(agents, keys, runHTTP(withdrawTimeout), f.kiffAPI)
		f.api.RequireGrant = v == "require"
	}
	// Another person's sessions are served only with a read grant KIFF
	// recorded and resolves: with none, a caller reads its own.
	f.api.ResolveReadGrant = kiff.ReadGrantResolver(agents, keys, runHTTP(withdrawTimeout), f.kiffAPI)
	// KIFF's word on a run's pay call, read with the agent's own key, for
	// tafs cloud's check after a run that paid (GET …/runs/{run_id}/pays/{proposal}).
	pays := kiff.PayReader(agents, keys, runHTTP(withdrawTimeout), f.kiffAPI)
	f.api.Pays = func(ctx context.Context, tenant, agent, proposal string) (server.Pay, error) {
		p, err := pays(ctx, tenant, agent, proposal)
		if errors.Is(err, kiff.ErrNoPay) {
			return server.Pay{}, server.ErrNoPay
		}
		return payOf(p), err
	}
	if keyRecords != nil {
		f.api.Keys, f.api.KeyWriters = movingKeys, keyWriters
		// A key never read since the table came stays a secret of its own:
		// move_old_keys copies each, so the old secrets can go.
		f.moveOld = moveOldKeys(func(ctx context.Context) ([]secretsmanager.OldKey, error) { return oldKeys.List(ctx, secrets) }, movingKeys, log)
	}
	// Deleting an account erases its sealing key and its drafts' records
	// too (kiff/tafs#185), and its tafs' keys once they're kept here
	// (accountErase). Its alert secret is tafs cloud's to delete.
	var draftsTable, keysTable, sealingTable tenantEraser
	if draftRecords != nil {
		draftsTable = draftRecords
	}
	if keyRecords != nil {
		keysTable = keyRecords
	}
	if sealingRecords != nil {
		sealingTable = sealingRecords
	}
	f.api.Erase = accountErase(secrets, strings.TrimSpace(os.Getenv("AGENTS_SEALING_PREFIX")), strings.TrimSpace(os.Getenv("AGENTS_DRAFTS_PREFIX")), prefix, draftsTable, keysTable, sealingTable)
	// Each tenant's KIFF alert secret, kept in the table with a KMS key of
	// its own purpose: tafs cloud writes it through the API, kiffalerts reads
	// it, and an account's erase deletes it after the rest.
	if ak := strings.TrimSpace(os.Getenv("AGENTS_ALERTS_KMS_KEY")); ak != "" {
		if len(keyWriters) == 0 {
			return nil, errors.New("lambda: AGENTS_ALERTS_KMS_KEY needs AGENTS_KEY_WRITERS: no caller could write an alert secret")
		}
		alertRecords := dynamodb.NewAlertSecrets(db, table, kms.NewFromConfig(cfg), ak)
		f.api.AlertSecrets, f.api.KeyWriters = alertRecords, keyWriters
		f.api.Erase = thenErase(f.api.Erase, alertRecords.Erase)
		if ap := strings.TrimSpace(os.Getenv("KIFF_ACCOUNTS_PREFIX")); ap != "" {
			if strings.HasPrefix(ap, prefix) || strings.HasPrefix(prefix, ap) {
				return nil, fmt.Errorf("lambda: KIFF_ACCOUNTS_PREFIX %q and AGENTS_SECRETS_PREFIX %q must not overlap", ap, prefix)
			}
			oldAccounts := secretsmanager.NewAccounts(secrets, ap)
			f.moveOldAccounts = moveOldAccounts(func(ctx context.Context) ([]string, error) { return oldAccounts.List(ctx, secrets) }, oldAccounts, alertRecords, log)
		}
	}
	// The sweep ends a trial idle for a week in KIFF first, with the agent's
	// own key, which may end only its own trials (kiff/tafs#173).
	f.api.EndKIFFTrial = kiff.TrialEnder(agents, keys, runHTTP(withdrawTimeout), f.kiffAPI)
	// The files people attach to their chat messages (kiff/tafs#209): their
	// records in the table, their bytes in a private bucket.
	if bucket := strings.TrimSpace(os.Getenv("AGENTS_ATTACHMENTS_BUCKET")); bucket != "" {
		blobs := blobs3.New(s3.NewFromConfig(cfg), bucket)
		attached := &attach.Service{Store: dynamodb.NewAttachments(db, table), Blobs: blobs}
		f.api.Files, rn.Files, f.files = attached, attached, attached
		// The files tafs' runs deliver (package files): their records in the
		// table, their bytes in the same bucket under their own prefix.
		delivered := &files.Service{Store: dynamodb.NewFiles(db, table), Blobs: blobs, Log: log}
		f.api.Delivered, f.delivered = delivered, delivered
		// People's own data exports (package exports): their records in the
		// table, their bytes in the same bucket under their own prefix.
		exported := &exports.Service{Store: dynamodb.NewExports(db, table), Blobs: blobs, Log: log}
		f.api.Exports, f.exports = exported, exported
		// AGENTS_FILES_SHOWN=on once the apps show delivered files (their Files switch):
		// until then a run never tells anyone a file is in Files or in the chat.
		shown := strings.TrimSpace(os.Getenv("AGENTS_FILES_SHOWN")) == "on"
		rn.Builder.DeliverFile = func(tenant, agent, runID string) tool.Tool {
			return deliverfile.New(delivered, tenant, agent, runID, func(ctx context.Context, tenant, runID string) (string, error) {
				r, err := runs.Get(ctx, tenant, runID)
				return r.Session, err
			}).Shown(shown)
		}
	}
	// A run started with outcomes (a door from another application's request) answers with one of them.
	rn.Builder.Outcome = func(ctx context.Context, tenant, agent, runID string) (tool.Tool, error) {
		r, err := runs.Get(ctx, tenant, runID)
		if err != nil || len(r.Outcomes) == 0 {
			return nil, err
		}
		return outcome.New(r.Outcomes), nil
	}
	// A run no person's chat or door started (an app's event, its timetable, Run now) hands back what it found as a
	// card in the taf's chat; past what a card holds, as a file in Files, when the account keeps files.
	// AGENTS_RESULTS=on once tafs cloud serves the card: until then no run is given the tool, so none
	// writes its findings where nobody reads them.
	if strings.TrimSpace(os.Getenv("AGENTS_RESULTS")) == "on" {
		rn.Builder.Result = resultTool(runs, f.delivered)
	}
	// One line per request, with its W3C trace (server/reqlog).
	f.http = reqlog.Wrap(f.api.Handler(), log)
	f.sweeper = sweeping(runs, rn, f.cont, f.api.Answers)
	// A firing starts its run and executes it in its own invocation.
	schedules.Start = f.fire
	// A run started by hand with a check's items, looked at by the next
	// firing: one that ended having done nothing hands its items again.
	schedules.RunEnded = func(ctx context.Context, tenant, id string) (bool, error) {
		return handedEnded(ctx, runs, tenant, id)
	}
	return f, nil
}

// appEventSource is the source tafs cloud starts an app's event's run with.
const appEventSource = "app_event"

// resultTool gives the result tool only to the runs tafs cloud draws a card
// for: no requester, and started by an app's event or by the agent's
// timetable (Run now fires the timetable too). An allow list, as tafs
// cloud's: a retry, a hand-off, a door's run or a task under a person's
// grant gets no tool, so it writes no card nobody draws. A long result is
// kept in delivered when the account has files.
func resultTool(runs interface {
	Get(ctx context.Context, tenant, id string) (run.Run, error)
}, delivered *files.Service) func(ctx context.Context, tenant, agent, runID string) (tool.Tool, error) {
	return func(ctx context.Context, tenant, agent, runID string) (tool.Tool, error) {
		r, err := runs.Get(ctx, tenant, runID)
		if err != nil || r.Requester.Kind != "" || (r.Trigger != run.BySchedule && r.Source != appEventSource) {
			return nil, err
		}
		var fs result.Deliverer
		if delivered != nil {
			fs = delivered
		}
		return result.New(fs, tenant, agent, runID, func(ctx context.Context, tenant, runID string) (string, error) {
			r, err := runs.Get(ctx, tenant, runID)
			return r.Session, err
		}), nil
	}
}

// draftTool is the draft tool on claims, or nil when drafts are off.
func draftTool(claims *drafts.Service) func(tenant, key string) tool.Tool {
	if claims == nil {
		return nil
	}
	return func(tenant, key string) tool.Tool { return tooldrafts.New(claims, tenant, key) }
}

// claimsOrNil keeps a nil service a nil interface, so the claim route is
// not served.
func claimsOrNil(claims *drafts.Service) server.Drafts {
	if claims == nil {
		return nil
	}
	return claims
}

// defaultTenantRuns is how many runs a tenant may have going at once when
// AGENTS_TENANT_RUNS isn't set.
const defaultTenantRuns = 10

// tenantRuns reads AGENTS_TENANT_RUNS: a whole number, 1 or more.
func tenantRuns(v string) (int, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return defaultTenantRuns, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("AGENTS_TENANT_RUNS %q: a whole number, 1 or more", v)
	}
	return n, nil
}

// kiffAPIFor is the KIFF API held calls are withdrawn from: api, or KIFF's
// own when neither it nor gateways is set. A withdrawal sends the agent's
// KIFF key there, and must reach the KIFF that holds the call: with gateways
// set, an agent's calls may be held by another KIFF (a staging one, say), so
// api must be set too. It must be https, with a host and nothing after it.
func kiffAPIFor(gateways, api string) (string, error) {
	api = strings.TrimSpace(api)
	if api == "" {
		if strings.TrimSpace(gateways) != "" {
			return "", errors.New("set AGENTS_KIFF_API: AGENTS_GATEWAYS is set, so held calls may not be KIFF's own to withdraw")
		}
		return kiff.APIURL, nil
	}
	// kiff.Withdraw appends its route to this as a string, so anything after
	// the host would move it: a '?' or '#', even with nothing after it, makes
	// the route a query or a fragment, and extra slashes another path. Its
	// 404 would read as no hold to withdraw, and the call would stay live.
	// So only "https://host" is taken, or with one trailing slash, and what
	// is returned is built from the parsed host, not the spelling given.
	u, err := url.Parse(api)
	bad := err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || strings.ContainsAny(api, "?#")
	if bad {
		return "", fmt.Errorf("AGENTS_KIFF_API %q: https:// and a host, nothing after it", api)
	}
	return "https://" + u.Host, nil
}

// withdrawTimeout bounds one withdrawal from KIFF: a cancel waits on each of
// its run's held calls in turn.
const withdrawTimeout = 15 * time.Second

// signInTimeout bounds a firing's sign-in check at planque: past it, the firing runs as if none were set.
const signInTimeout = 25 * time.Second

// connectTimeout bounds planque's connecting of a draft's apps, each asked of its own server: past it, the caller asks again.
const connectTimeout = 20 * time.Second

// usageTimeout bounds one usage report to KIFF: a run's end doesn't wait
// longer on it, and one not taken in time is sent again by the sweep.
const usageTimeout = 5 * time.Second

// allowanceTimeout bounds asking KIFF whether a run may start: a chat's
// first words wait on it, when no answer is kept. One not answered in time
// fails the start, and a firing is held for the sweep (schedule.Helds).
const allowanceTimeout = 3 * time.Second

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// handle runs one invocation: a request through the function URL, a
// background run, the sweep, or a schedule's firing. Anything else is
// refused.
func (f *function) handle(ctx context.Context, raw json.RawMessage) (any, error) {
	var shape struct {
		RequestContext *struct {
			HTTP *struct{} `json:"http"`
		} `json:"requestContext"`
		Run             json.RawMessage `json:"run"`
		Sweep           json.RawMessage `json:"sweep"`
		MoveOld         json.RawMessage `json:"move_old_keys"`
		MoveOldAccounts json.RawMessage `json:"move_old_accounts"`
		Schedule        string          `json:"schedule"`
		Due             string          `json:"due"`
	}
	if err := json.Unmarshal(raw, &shape); err != nil {
		return nil, fmt.Errorf("lambda: the event is not JSON: %w", err)
	}
	switch {
	case shape.RequestContext != nil && shape.RequestContext.HTTP != nil:
		var e events.LambdaFunctionURLRequest
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil, err
		}
		return lambdaurl.Serve(ctx, f.http, e, f.log)
	case len(shape.Run) > 0:
		var e runEvent
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil, fmt.Errorf("lambda: a run event that isn't one: %w", err)
		}
		ctx, _ = reqlog.Continue(ctx, e.Run.Trace)
		return nil, f.execute(ctx, e.Run.Tenant, e.Run.ID)
	case len(shape.Sweep) > 0:
		return nil, f.sweep(ctx)
	case len(shape.MoveOld) > 0:
		if f.moveOld == nil {
			return nil, errors.New("lambda: the tafs' keys aren't kept in the table here")
		}
		counts, err := f.moveOld(ctx)
		f.log.InfoContext(ctx, "old keys moved", "listed", counts.Listed, "copied", counts.Copied, "already", counts.Already, "failed", counts.Failed)
		return counts, err
	case len(shape.MoveOldAccounts) > 0:
		if f.moveOldAccounts == nil {
			return nil, errors.New("lambda: the alert secrets aren't kept in the table here")
		}
		counts, err := f.moveOldAccounts(ctx)
		f.log.InfoContext(ctx, "old alert secrets moved", "listed", counts.Listed, "copied", counts.Copied, "already", counts.Already, "failed", counts.Failed)
		return counts, err
	case shape.Schedule != "" && shape.Due != "":
		tenant, id, due, err := eventbridge.ParseEvent(raw)
		if err != nil {
			return nil, err
		}
		if err := f.schedules.Fire(ctx, tenant, id, due); err != nil {
			f.log.ErrorContext(ctx, "firing", "schedule", eventbridge.Name(tenant, id), logsafe.Attr(err))
			return nil, err
		}
		return nil, nil
	}
	return nil, errors.New("lambda: an event this function doesn't take")
}

// tenantEraser is a store that erases a tenant's items.
type tenantEraser interface {
	Erase(ctx context.Context, tenant string) error
}

// accountErase is what deleting an account erases beyond the API's own
// stores, in this order, stopping at the first failure:
//   - the drafts' records in the table, when kept there (draftsTable);
//   - in Secrets Manager: the tenant's sealing key, its drafts' old claim
//     secrets and, when the tafs' keys are kept in the table (keysTable),
//     their old secrets under keysPrefix;
//   - then the tafs' keys in the table, their removed keys' marks included.
//
// The old secrets go before the table's keys, so no key moves back in
// between. Nil: nothing to erase.
func accountErase(sm secretsmanager.EraseAPI, sealingPrefix, draftsPrefix, keysPrefix string, draftsTable, keysTable, sealingTable tenantEraser) func(context.Context, string) error {
	var steps []func(context.Context, string) error
	if draftsTable != nil {
		steps = append(steps, draftsTable.Erase)
	}
	if sealingPrefix != "" || draftsPrefix != "" || keysTable != nil {
		e := secretsmanager.NewEraser(sm, sealingPrefix, draftsPrefix)
		if keysTable != nil {
			if keysPrefix == "" {
				// Never the table's keys without their old secrets: refuse.
				steps = append(steps, func(context.Context, string) error {
					return errors.New("lambda: the tafs' keys are kept in the table, but their old secrets' prefix is unknown")
				})
			}
			e.KeysPrefix = keysPrefix
		}
		steps = append(steps, e.Erase)
	}
	if keysTable != nil {
		steps = append(steps, keysTable.Erase)
	}
	if sealingTable != nil {
		if sealingPrefix == "" {
			// Never the table's sealing key without its old secret: refuse.
			steps = append(steps, func(context.Context, string) error {
				return errors.New("lambda: the sealing keys are kept in the table, but their old secrets' prefix is unknown")
			})
		}
		steps = append(steps, sealingTable.Erase)
	}
	if len(steps) == 0 {
		return nil
	}
	return func(ctx context.Context, tenant string) error {
		for _, step := range steps {
			if err := step(ctx, tenant); err != nil {
				return err
			}
		}
		return nil
	}
}

// payOf is KIFF's word on a pay as the runtime's own route answers it: the
// same fields, each passed on (TestEachWordOfAPayIsPassedOn).
func payOf(p kiff.Pay) server.Pay {
	return server.Pay{Proposal: p.Proposal, Status: p.Status, Asked: p.Asked, Money: p.Money, Paid: (*server.Paid)(p.Paid), Ended: p.Ended}
}
