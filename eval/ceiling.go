package eval

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// The caps each kind of step runs under when its command sets none: cmd/e2e's
// -max-cost (a Coach chat's run) and cmd/eval's (one case's run).
const (
	e2eMaxCostUSD  = 3.0
	evalMaxCostUSD = 2.0
)

var (
	stepName = regexp.MustCompile(`^\s*- name: (.+?)\s*$`)
	maxCost  = regexp.MustCompile(`-max-cost (\d+(?:\.\d+)?)`)
	// benchList is cmd/e2e's -bench with more than one task: each is a run.
	benchList = regexp.MustCompile(`-bench ([a-z0-9-]+(?:,[a-z0-9-]+)+)`)
	// The cases end the command, before the `|| status=$?` a quality step keeps its exit status with
	// (infra/eval-verdict.sh).
	report = regexp.MustCompile(`-report \S+((?: [a-z0-9-]+)+)(?: \|\| status=\$\?)?\s*$`)
)

// Ceiling is what a run of these suites may spend on its agents' runs, in
// millionths of a US dollar, at repeat: each of their steps in workflow
// (eval.yml) at the cap its command sets, a Coach chat's -max-cost
// (cmd/e2e's own 3 when it sets none) and each case's -max-cost for a
// cmd/eval run (2 when none), times repeat. It is the run's caps, written
// before a dispatch so a run's cost is known before it starts: the judges
// aren't in it, and a chat's cap holds for each of Coach's runs in it (one an
// owner turn), so a long chat may pass it. A step whose command repeats at
// $QUALITY_REPEAT (a quality suite's) runs at repeat too, as eval.yml sets it:
// the bar is one run of every suite. A step it can't find a command for is an
// error: no ceiling, no dispatch.
func (s Suites) Ceiling(workflow string, suites []string, repeat int) (int64, error) {
	if repeat < 1 {
		return 0, fmt.Errorf("repeat %d", repeat)
	}
	commands := map[string]string{}
	name := ""
	lines := strings.Split(strings.ReplaceAll(workflow, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		if m := stepName.FindStringSubmatch(lines[i]); m != nil {
			name = m[1]
			continue
		}
		line := strings.TrimSpace(lines[i])
		line = strings.TrimPrefix(line, "run: ")
		if name == "" || !(strings.HasPrefix(line, "go run ./cmd/e2e ") || strings.HasPrefix(line, "go run ./cmd/eval -run ")) {
			continue
		}
		for strings.HasSuffix(line, `\`) && i+1 < len(lines) {
			i++
			line = strings.TrimSuffix(line, `\`) + " " + strings.TrimSpace(lines[i])
		}
		commands[name] = line
	}
	quality := repeat
	var micro int64
	for _, suite := range suites {
		sv, ok := s.Suites[suite]
		if !ok {
			return 0, fmt.Errorf("no suite %q", suite)
		}
		for _, step := range sv.Steps {
			cmd, ok := commands[step]
			if !ok {
				return 0, fmt.Errorf("suite %s: no command for its step %q in the workflow", suite, step)
			}
			c, err := stepCeiling(cmd, quality)
			if err != nil {
				return 0, fmt.Errorf("suite %s: step %q %w", suite, step, err)
			}
			micro += c
		}
	}
	return micro, nil
}

// errNoCases is a cmd/eval step whose command names no cases after -report.
var errNoCases = errors.New("names no cases after -report")

// stepCeiling is what one step's command may spend on its agents' runs at
// repeat: its -max-cost (cmd/e2e's own 3, cmd/eval's 2, when it sets none),
// for each case of a cmd/eval run, times repeat.
func stepCeiling(cmd string, repeat int) (int64, error) {
	usd, runs := e2eMaxCostUSD, 1
	if strings.HasPrefix(cmd, "go run ./cmd/eval ") {
		usd = evalMaxCostUSD
		m := report.FindStringSubmatch(cmd)
		if m == nil {
			return 0, errNoCases
		}
		runs = len(strings.Fields(m[1]))
	}
	if m := benchList.FindStringSubmatch(cmd); m != nil && strings.HasPrefix(cmd, "go run ./cmd/e2e ") {
		runs = len(strings.Split(m[1], ","))
	}
	if m := maxCost.FindStringSubmatch(cmd); m != nil {
		usd, _ = strconv.ParseFloat(m[1], 64)
	}
	return int64(math.Round(usd*1e6)) * int64(runs) * int64(repeat), nil
}
