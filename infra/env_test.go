package infra

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Every Bedrock setting the function reads (cmd/lambda/source.go) is kept by
// aws.sh across a rerun of Infra, as given or as the function has it. One it
// didn't keep was dropped by the next run: the store reviewers' slice and each
// account's share went back to their defaults, which are other limits.
func TestARerunKeepsEveryBedrockSetting(t *testing.T) {
	src, err := os.ReadFile("../cmd/lambda/source.go")
	if err != nil {
		t.Fatal(err)
	}
	var read []string
	for _, m := range regexp.MustCompile(`"(AGENTS_(?:MODEL|BEDROCK)_[A-Z_]+)"`).FindAllStringSubmatch(string(src), -1) {
		if !slices.Contains(read, m[1]) {
			read = append(read, m[1])
		}
	}
	if len(read) < 5 {
		t.Fatalf("read %d settings from source.go, want the source, fallback, cap, share and reserved ones: %v", len(read), read)
	}

	script, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	loop := regexp.MustCompile(`(?s)\nfor k in (AGENTS_MODEL_SOURCE.*?); do`).FindStringSubmatch(string(script))
	if loop == nil {
		t.Fatal("aws.sh's loop that keeps the Bedrock settings isn't there")
	}
	kept := strings.Fields(strings.ReplaceAll(loop[1], "\\", " "))
	for _, k := range read {
		if !slices.Contains(kept, k) {
			t.Errorf("%s is read by the function but not kept by aws.sh: a rerun of Infra would drop it", k)
		}
	}
}

// Every setting either function reads is written or kept by aws.sh: Infra sets
// each function's whole environment at once, so one it leaves out is dropped by
// the next run. A switch turned on by hand (the hold on held calls, the result
// tool) went off without a word.
func TestARerunKeepsEverySettingTheFunctionsRead(t *testing.T) {
	script, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	sh := string(script)

	fn := regexp.MustCompile(`(?s)\nENV_FN=\$\(cat <<EOF\n(.*?)\nEOF\n`).FindStringSubmatch(sh)
	if fn == nil {
		t.Fatal("aws.sh's ENV_FN isn't there")
	}
	loop := regexp.MustCompile(`(?s)\nfor k in (AGENTS_MODEL_SOURCE.*?); do`).FindStringSubmatch(sh)
	if loop == nil {
		t.Fatal("aws.sh's loop that keeps settings as the function has them isn't there")
	}
	written := names(fn[1])
	kept := strings.Fields(strings.ReplaceAll(loop[1], "\\", " "))
	// Left to cmd/lambda's defaults on purpose, and said so in aws.sh.
	defaults := []string{"AGENTS_GATEWAYS", "AGENTS_KIFF_API"}
	if !strings.Contains(sh, "# No AGENTS_GATEWAYS or AGENTS_KIFF_API:") {
		t.Error("aws.sh no longer says it leaves AGENTS_GATEWAYS and AGENTS_KIFF_API to their defaults")
	}
	for _, k := range read(t, "../cmd/lambda") {
		if !slices.Contains(written, k) && !slices.Contains(kept, k) && !slices.Contains(defaults, k) {
			t.Errorf("%s is read by the agents function but neither written nor kept by aws.sh: a rerun of Infra would drop it", k)
		}
	}

	alerts := regexp.MustCompile(`\nENV_ALERTS='(.*)'\n`).FindStringSubmatch(sh)
	if alerts == nil {
		t.Fatal("aws.sh's ENV_ALERTS isn't there")
	}
	for _, k := range read(t, "../cmd/kiffalerts") {
		if !slices.Contains(names(alerts[1]), k) {
			t.Errorf("%s is read by the alerts function but not written by aws.sh: a rerun of Infra would drop it", k)
		}
	}
	// The hold is one switch, set on both functions and read back on each.
	if !slices.Contains(kept, "AGENTS_KIFF_HOLD") || !strings.Contains(alerts[1], "$ALERTS_KEPT") ||
		!strings.Contains(sh, `ALERTS_KEPT=',"AGENTS_KIFF_HOLD":"'"$ALERTS_HOLD"'"'`) {
		t.Error("a rerun of Infra must keep AGENTS_KIFF_HOLD on both functions as each has it")
	}
}

// The settings a function's own code names: each "AGENTS_…", "KIFF_…" or
// "PLANQUE_…" in its non-test Go files.
func read(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no Go files in %s: %v", dir, err)
	}
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`"((?:AGENTS|KIFF|PLANQUE)_[A-Z0-9_]+)"`).FindAllStringSubmatch(string(src), -1) {
			if !slices.Contains(out, m[1]) {
				out = append(out, m[1])
			}
		}
	}
	if len(out) < 2 {
		t.Fatalf("read %d settings from %s: %v", len(out), dir, out)
	}
	return out
}

// The keys an environment's JSON names.
func names(env string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`"([A-Z][A-Z0-9_]+)":`).FindAllStringSubmatch(env, -1) {
		out = append(out, m[1])
	}
	return out
}
