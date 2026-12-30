package main

import (
	"context"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// The judge's kept sign-ins are asked for on the test stack alone, as the judge, by catalog entry: anything else asks nothing.
func TestAKeptSignInIsAskedAsTheJudgeOnTheTestStackAlone(t *testing.T) {
	judge := map[string]string{"E2E_STACK": "test", judgeAgentEnv: "agt_judge", judgeKeyEnv: "k"}
	for name, c := range map[string]struct {
		env     map[string]string
		entries string
		says    string
	}{
		"another stack":  {map[string]string{judgeAgentEnv: "agt_judge", judgeKeyEnv: "k"}, "connector:composio:gmail", "test stack alone"},
		"no judge's key": {map[string]string{"E2E_STACK": "test", judgeAgentEnv: "agt_judge"}, "connector:composio:gmail", "asks as the judge"},
		"not an entry":   {judge, "gmail", "takes catalog entries"},
		"a path in it":   {judge, "connector:composio:gmail/../x", "takes catalog entries"},
		"no toolkit":     {judge, "connector:gmail", "takes catalog entries"},
		"three parts":    {judge, "connector:composio:gmail:x", "takes catalog entries"},
		"nothing to ask": {judge, " , ", "needs one entry or more"},
	} {
		env := func(k string) string { return c.env[k] }
		err := runKeptRequest(context.Background(), c.entries, env, &redacting{})
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A managed app's connection is named by the entry it was asked by, and nothing else is.
func TestAKeptSignInIsKnownByItsEntry(t *testing.T) {
	var g testaccount.Grant
	g.Request.Connector.Provider, g.Request.Connector.Toolkit = "composio", "outlook"
	if got := keptGrantEntry(g); got != "connector:composio:outlook" || !keptEntry(got) {
		t.Fatalf("named %q", got)
	}
	if got := keptGrantEntry(testaccount.Grant{}); got != "" {
		t.Fatalf("a connection with no app named %q", got)
	}
}
