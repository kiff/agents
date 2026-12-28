package main

import (
	"net/http"
	"os"
	"time"

	draftsapi "github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/server/reqlog"
	"github.com/kiff/agents/tool/kiff"
	"github.com/kiff/agents/tool/planque"
)

// A run's own calls to our services (the gateway's session, the planque
// tool and its KIFF read-through, the your-step tool, the drafts client) go
// through runHTTP, so each carries the run's trace on (reqlog.Onward): the
// run's lines and the gateway's, KIFF's and planque's share one trace. Each
// keeps the timeout it had with no client given; 0 is none, as
// http.DefaultClient. Vendors are never called through these.
func runHTTP(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: reqlog.Onward{Test: onTestStack()}}
}

// testFunction is the name infra/aws.sh gives this function on the test stack, and nowhere else.
const testFunction = "agents-test"

// onTestStack says whether this function is the test stack's.
func onTestStack() bool { return os.Getenv("AWS_LAMBDA_FUNCTION_NAME") == testFunction }

// runSessions is the run's warm gateway sessions.
func runSessions() *kiff.Sessions { return &kiff.Sessions{HTTP: runHTTP(0)} }

// runGateway is a KIFF gateway client with the run's key.
func runGateway(gateway, key string) *kiff.Client { return kiff.New(gateway, key, runHTTP(0)) }

// runPlanque is the planque tool, its reads through KIFF's gateway.
func runPlanque(base, gateway, tenant, key string) *planque.Tool {
	return planque.New(base, tenant, key, runHTTP(30*time.Second)).ReadThrough(runGateway(gateway, key))
}

// runYourStep is the tool a taf hands its owner a step with.
func runYourStep(api, key string) *kiff.YourStep {
	return kiff.NewYourStep(api, key, runHTTP(15*time.Second))
}

// runDrafts is the drafts service's KIFF client.
func runDrafts(api string) *draftsapi.Client { return draftsapi.New(api, runHTTP(30*time.Second)) }
