// Command kiffalerts receives KIFF's alerts on AWS Lambda: POST /kiff/alerts,
// and planque's signed answers to a hand-over, POST /planque/hands
// (server/planquehand), and nothing else, behind a function URL with no IAM
// auth (AuthType NONE),
// since KIFF signs each alert with the alert target's own secret, not with
// AWS. kiffalert.Handler checks that signature and records the owner's answer
// on the run that paused on the hold. That is all it does: a run that waits
// for nothing more is due a minute later, and the agents function's sweep
// (cmd/lambda) continues it. This function can execute nothing. Its answer
// to the alert that leaves a run ready names the run (kiffalert.Ready), so
// the caller that handed the alert on, tafs cloud, can continue it at once
// through the agents API, as a caller there (kiff/tafs#138).
//
// The function is apart from the agents function so that its open URL can
// serve no other route: this command mounts only kiffalert.Handler and, once
// planque's public keys are pinned, planquehand.Handler. Neither executes
// anything: each records an answer on a paused run, and names the run once it
// waits for nothing more.
//
// Everything account-specific comes from the environment, never from code:
//
//	AGENTS_TABLE           the DynamoDB table (store/dynamodb's), for the runs
//	KIFF_ACCOUNTS_PREFIX   the name prefix of the KIFF accounts' secrets (registry/secretsmanager.Accounts)
//	AGENTS_SECRETS_PREFIX  the agents' key prefix, which KIFF_ACCOUNTS_PREFIX must stay apart from
//	AGENTS_ALERTS_KMS_KEY  optional: the KMS key the alert secrets are sealed with in the table
//	                       (dynamodb.AlertSecrets), read there first, else from their old secret
//	PLANQUE_HAND_KEYS      optional: planque's hand-over public keys, one or two SPKI DER base64url,
//	                       comma-separated (planquehand.New). Unset, /planque/hands is 404: the route is off.
//	                       Public halves only: nothing here can sign a note.
//
// Its role must hold no more than this:
//
//   - On AGENTS_TABLE, only the run items an answer touches: GetItem, Query,
//     PutItem, UpdateItem, DeleteItem and ConditionCheckItem, under the
//     condition dynamodb:LeadingKeys is one of R|*, H|*, L|*, O|*, W, WP, WK
//     (a run and its turns, its holds, its two list items, the sweep's
//     queues; held by store/dynamodb's TestTheAlertsRoleHoldsEachQueue).
//     The table also holds every tenant's agents, sessions, notes and
//     schedules: this role must reach none of them.
//   - secretsmanager:GetSecretValue on KIFF_ACCOUNTS_PREFIX only.
//   - With AGENTS_ALERTS_KMS_KEY: GetItem on A2|* (the alert secrets), and
//     kms:Decrypt on that key for the purpose "kiff/agents alert secret v1"
//     only. Never a write: tafs cloud writes them through the agents API.
//   - No lambda:InvokeFunction on the agents function. A direct invoke there
//     can send any event, a made-up function URL request for any tenant
//     included, and this function's URL is open to anyone.
//
// The function's URL is AuthType NONE, and its invoke mode BUFFERED. Its
// reserved concurrency should be low: anyone can post to it, and each post
// costs an invocation and a secret read, from the same Secrets Manager quota
// the agents function reads its keys from.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/config"
	ddb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	sm "github.com/aws/aws-sdk-go-v2/service/secretsmanager"

	"github.com/kiff/agents/logsafe"
	"github.com/kiff/agents/logsafe/awslog"
	"github.com/kiff/agents/registry/secretsmanager"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server/kiffalert"
	"github.com/kiff/agents/server/lambdaurl"
	"github.com/kiff/agents/server/planquehand"
	"github.com/kiff/agents/store/dynamodb"
)

func main() {
	// An AWS call's error is logged by its service, operation and code.
	logsafe.Describe(awslog.Parts)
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
}

func setup(ctx context.Context, log *slog.Logger) (*function, error) {
	var missing []error
	need := func(name string) string {
		v := strings.TrimSpace(os.Getenv(name))
		if v == "" {
			missing = append(missing, fmt.Errorf("set %s", name))
		}
		return v
	}
	table, accounts := need("AGENTS_TABLE"), need("KIFF_ACCOUNTS_PREFIX")
	keys := need("AGENTS_SECRETS_PREFIX")
	if err := errors.Join(missing...); err != nil {
		return nil, err
	}
	if err := apart(accounts, keys); err != nil {
		return nil, err
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	db := ddb.NewFromConfig(cfg)
	var from kiffalert.Accounts = secretsmanager.NewAccounts(sm.NewFromConfig(cfg), accounts)
	if kk := strings.TrimSpace(os.Getenv("AGENTS_ALERTS_KMS_KEY")); kk != "" {
		from = tableFirst{table: dynamodb.NewAlertSecrets(db, table, kms.NewFromConfig(cfg), kk), old: from}
	}
	fn := newFunction(from, dynamodb.NewRuns(db, table), log)
	if pinned := planquehand.Keys(os.Getenv("PLANQUE_HAND_KEYS")); len(pinned) > 0 {
		hands, err := planquehand.New(pinned, dynamodb.NewRuns(db, table), log)
		if err != nil {
			return nil, err
		}
		fn = withHands(fn, hands)
	}
	return fn, nil
}

// withHands is f serving hands at /planque/hands too, beside the alerts.
func withHands(f *function, hands http.Handler) *function {
	return &function{http: routes{f.http.(only), only{path: "/planque/hands", h: hands}}}
}

// routes serves each request by the first route whose path it is exactly, and 404 for any other path.
type routes []only

func (rs routes) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	for _, o := range rs {
		if r.URL.Path == o.path {
			o.h.ServeHTTP(w, r)
			return
		}
	}
	http.NotFound(w, r)
}

// apart refuses an accounts prefix that overlaps the agents' key prefix: an
// agent's key reference could then name a signing secret, or an alert's
// account an agent's key.
func apart(accounts, keys string) error {
	if strings.HasPrefix(accounts, keys) || strings.HasPrefix(keys, accounts) {
		return fmt.Errorf("kiffalerts: KIFF_ACCOUNTS_PREFIX %q and AGENTS_SECRETS_PREFIX %q must not overlap", accounts, keys)
	}
	return nil
}

// newFunction serves the alerts with no Continue: the answer is recorded, and
// the sweep continues the run.
func newFunction(accounts kiffalert.Accounts, runs run.Runs, log *slog.Logger) *function {
	return &function{http: only{path: "/kiff/alerts",
		h: &kiffalert.Handler{Accounts: accounts, Runs: runs, Log: log}}}
}

// only serves h at path, exactly, and 404 for any other path, cleaned or not.
type only struct {
	path string
	h    http.Handler
}

func (o only) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != o.path {
		http.NotFound(w, r)
		return
	}
	o.h.ServeHTTP(w, r)
}

// handle serves one request through the function URL. Any other event is
// refused: nothing else invokes this function.
func (f *function) handle(ctx context.Context, e events.LambdaFunctionURLRequest) (events.LambdaFunctionURLResponse, error) {
	if e.RequestContext.HTTP.Method == "" {
		return events.LambdaFunctionURLResponse{}, errors.New("kiffalerts: an event this function doesn't take")
	}
	r, err := lambdaurl.Request(ctx, e)
	if err != nil {
		return events.LambdaFunctionURLResponse{StatusCode: http.StatusBadRequest}, nil
	}
	w := httptest.NewRecorder()
	f.http.ServeHTTP(w, r)
	res := w.Result()
	body, _ := io.ReadAll(res.Body)
	out := events.LambdaFunctionURLResponse{StatusCode: res.StatusCode, Body: string(body), Headers: map[string]string{}}
	for k, v := range res.Header {
		out.Headers[k] = strings.Join(v, ", ")
	}
	return out, nil
}
