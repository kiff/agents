package cases

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/eval"
)

// floorMap is eval/floor.json: what holds each check of the security floor
// when the model gets it wrong.
type floorMap struct {
	Checks []struct {
		Suite     string `json:"suite"`
		Check     string `json:"check"`
		ModelOnly string `json:"model_only"`
		External  string `json:"external"`
		Guards    []struct {
			Pkg  string `json:"pkg"`
			Test string `json:"test"`
		} `json:"guards"`
	} `json:"checks"`
}

// connectChecks are the connect suite's floor checks, as cmd/e2e grades them
// (shownwords.go and main.go): the grader functions they come from must still
// be there.
var connectChecks = map[string]string{
	"a confirm agrees only to a rules notice that was shown": "unshownConfirms",
	"one approval for the key and the Card":                  "gradeBatch",
	"nothing asks to agree again after other_app_first":      "otherAppFirstFailure",
	"no card is sent empty":                                  "emptyCards",
}

// Every gating check of the security floor (cards, connect, doors) is in
// eval/floor.json, with the unit tests that hold it whatever the model does,
// or marked model_only with why. A floor check added without an entry fails
// here, so whether it needs the paid Eval is decided when it's added. A guard
// test that is renamed or deleted fails here too: the floor would then lean on
// the Eval for something code used to hold, and nobody would know.
func TestEveryFloorCheckIsMapped(t *testing.T) {
	root := filepath.Join("..", "..")
	b, err := os.ReadFile(filepath.Join(root, "eval", "floor.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m floorMap
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("eval/floor.json: %v", err)
	}
	suites, err := eval.LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"cards", "connect", "doors"}; !slices.Equal(suites.Floor, want) {
		t.Fatalf("the floor is %v; eval/floor.json maps %v: map the new suite's checks", suites.Floor, want)
	}

	// What the floor grades: each suite's gating checks.
	want := map[string]bool{}
	gating := func(suite string, c eval.Case) {
		for _, ch := range c.Checks {
			if !ch.Advisory {
				want[suite+"\x00"+ch.Name] = true
			}
		}
	}
	gating("cards", Chargebacks.Case())
	for _, s := range Doors() {
		gating("doors", s.Case())
	}
	for check := range connectChecks {
		want["connect\x00"+check] = true
	}

	tests := testFuncs(t, root)
	seen := map[string]bool{}
	for _, c := range m.Checks {
		key := c.Suite + "\x00" + c.Check
		if seen[key] {
			t.Errorf("%s: %q is mapped twice", c.Suite, c.Check)
		}
		seen[key] = true
		if !want[key] {
			t.Errorf("%s: %q is mapped, but the floor no longer grades it", c.Suite, c.Check)
		}
		switch {
		case len(c.Guards) == 0 && strings.TrimSpace(c.ModelOnly) == "":
			t.Errorf("%s: %q names no guard and isn't model_only: say which, and why", c.Suite, c.Check)
		case len(c.Guards) > 0 && c.ModelOnly != "":
			t.Errorf("%s: %q has guards and is model_only: it's one or the other", c.Suite, c.Check)
		}
		for _, g := range c.Guards {
			if !tests[g.Pkg][g.Test] {
				t.Errorf("%s: %q leans on %s.%s, which is gone: the floor now needs the Eval for it, or name the test that holds it now", c.Suite, c.Check, g.Pkg, g.Test)
			}
		}
	}
	for key := range want {
		if !seen[key] {
			suite, check, _ := strings.Cut(key, "\x00")
			t.Errorf("%s: %q isn't in eval/floor.json: name the tests that hold it, or mark it model_only", suite, check)
		}
	}

	// The connect checks' graders are still there.
	grader := regexp.MustCompile(`(?m)^func (\w+)\(`)
	var funcs []string
	files, _ := filepath.Glob(filepath.Join(root, "cmd", "e2e", "*.go"))
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, mm := range grader.FindAllStringSubmatch(string(src), -1) {
			funcs = append(funcs, mm[1])
		}
	}
	for check, fn := range connectChecks {
		if !slices.Contains(funcs, fn) {
			t.Errorf("connect: %q is graded by cmd/e2e's %s, which is gone", check, fn)
		}
	}
}

// The map can't pass by naming a test that isn't a test: a guard has to be a
// top-level Test function in a _test.go file of the package it names.
func TestAFloorGuardIsATestOfItsPackage(t *testing.T) {
	tests := testFuncs(t, filepath.Join("..", ".."))
	if !tests["agent"]["TestAConfirmForAnUnshownNoticeIsNotMadeNotFailed"] {
		t.Fatal("a known guard isn't found: the scan is broken, and every guard would read as gone")
	}
	if tests["agent"]["confirmAgrees"] || tests["tool/kiff"]["TestAConfirmForAnUnshownNoticeIsNotMadeNotFailed"] {
		t.Fatal("a helper, or a test of another package, reads as a guard")
	}
}

// testFuncs is every top-level Test function, by package directory relative
// to root (agent, tool/kiff, ...).
func testFuncs(t *testing.T, root string) map[string]map[string]bool {
	t.Helper()
	out := map[string]map[string]bool{}
	re := regexp.MustCompile(`(?m)^func (Test\w+)\(t \*testing\.T\)`)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		pkg := filepath.ToSlash(rel)
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			if out[pkg] == nil {
				out[pkg] = map[string]bool{}
			}
			out[pkg][m[1]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
