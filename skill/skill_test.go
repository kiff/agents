package skill_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/kiff/agents/skill"
	"github.com/kiff/agents/tool"
)

const kiffMD = "---\nname: kiff\ndescription: \"Work with KIFF: what a held, refused or unknown result means.\"\nlicense: MIT\n---\n\n# KIFF\n\nNever route around the Card.\n"

func TestParseReadsTheFrontmatterAndBody(t *testing.T) {
	name, desc, body, err := skill.Parse(kiffMD)
	if err != nil {
		t.Fatal(err)
	}
	if name != "kiff" || desc != "Work with KIFF: what a held, refused or unknown result means." || body != "# KIFF\n\nNever route around the Card.\n" {
		t.Fatalf("parsed %q, %q, %q", name, desc, body)
	}
	if _, _, _, err := skill.Parse(strings.ReplaceAll(kiffMD, "\n", "\r\n")); err != nil {
		t.Fatalf("CRLF: %v", err)
	}
	// A YAML block's text is on the lines after its indicator, which this reader
	// doesn't take: refused, rather than stored as the description ">".
	for _, block := range []string{">", "|", ">-", "|+", ">2"} {
		md := "---\nname: kiff\ndescription: " + block + "\n  Work with KIFF.\n---\nbody"
		if _, _, _, err := skill.Parse(md); err == nil || !strings.Contains(err.Error(), "write it on one line") {
			t.Errorf("description %q: %v", block, err)
		}
	}
	for _, bad := range []string{"# no frontmatter", "---\nname: kiff\n", "---\nname: kiff\n---\nbody", "---\ndescription: d\n---\nbody"} {
		if _, _, _, err := skill.Parse(bad); err == nil {
			t.Errorf("parsed %q", bad)
		}
	}
}

func TestCheckBoundsAPackage(t *testing.T) {
	ok := skill.Package{Tenant: "t1", Name: "kiff", Version: "abc123", Description: "d", Body: "b", Files: map[string]string{"reference/a.md": "a"}}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*skill.Package){
		"no tenant":          func(p *skill.Package) { p.Tenant = "" },
		"an uppercase name":  func(p *skill.Package) { p.Name = "Kiff" },
		"a version with '/'": func(p *skill.Package) { p.Version = "a/b" },
		"a long description": func(p *skill.Package) { p.Description = strings.Repeat("d", skill.MaxDescription+1) },
		"an empty body":      func(p *skill.Package) { p.Body = " \n" },
		"a path out":         func(p *skill.Package) { p.Files = map[string]string{"../x": "x"} },
		"an absolute path":   func(p *skill.Package) { p.Files = map[string]string{"/etc/x": "x"} },
		"a second SKILL.md":  func(p *skill.Package) { p.Files = map[string]string{"SKILL.md": "x"} },
		"too large, stored":  func(p *skill.Package) { p.Body = strings.Repeat(`"`, skill.MaxSize/2+1) }, // '"' is two bytes stored
		"a file not UTF-8":   func(p *skill.Package) { p.Files = map[string]string{"a.bin": "\xff"} },
	} {
		p := ok
		change(&p)
		if err := p.Check(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if err := skill.CheckRefs([]skill.Ref{{Name: "kiff", Version: "v1"}, {Name: "kiff", Version: "v2"}}); err == nil {
		t.Error("one skill named twice")
	}
	// Coach's eleven (kiff/tafs#525, #535) fit.
	eleven := make([]skill.Ref, 11)
	for i := range eleven {
		eleven[i] = skill.Ref{Name: fmt.Sprintf("skill-%d", i), Version: "1"}
	}
	if err := skill.CheckRefs(eleven); err != nil {
		t.Fatalf("eleven skills: %v", err)
	}
	// The cap itself, with refs that pass every other check: one over it is refused for its count
	// alone (#316: empty refs would fail on the name first).
	over := make([]skill.Ref, skill.MaxPerAgent+1)
	for i := range over {
		over[i] = skill.Ref{Name: fmt.Sprintf("skill-%d", i), Version: "1"}
	}
	if err := skill.CheckRefs(over[:skill.MaxPerAgent]); err != nil {
		t.Fatalf("%d valid skills: %v", skill.MaxPerAgent, err)
	}
	if err := skill.CheckRefs(over); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("at most %d skills", skill.MaxPerAgent)) {
		t.Fatalf("%d valid skills: %v", skill.MaxPerAgent+1, err)
	}
	if err := skill.CheckRefs(make([]skill.Ref, skill.MaxPerAgent+1)); err == nil {
		t.Error("too many skills")
	}
}

// The catalog names each skill and what it is for; the tool reads a skill's
// body or one of its files, and only the agent's own skills. It is read-only
// and off the gateway: a skill widens nothing.
func TestTheCatalogAndTheToolReadOnlyTheAgentsSkills(t *testing.T) {
	ps := []skill.Package{
		{Name: "kiff", Version: "v1", Description: "What KIFF's\n results mean.", Body: "# KIFF", Files: map[string]string{"reference/results.md": "held: wait"}},
		{Name: "refunds", Version: "v2", Description: "How to refund.", Body: "# Refunds"},
	}
	cat := skill.Catalog(ps)
	for _, want := range []string{"# Skills", "- kiff: What KIFF's results mean.", "- refunds: How to refund.", "widens no Card"} {
		if !strings.Contains(cat, want) {
			t.Errorf("catalog lacks %q:\n%s", want, cat)
		}
	}
	if skill.Catalog(nil) != "" {
		t.Error("a catalog with no skills")
	}

	tl := skill.NewTool(ps)
	if tl.Access() != tool.Read || tl.Gateway() {
		t.Fatalf("access %v, gateway %v", tl.Access(), tl.Gateway())
	}
	if err := tool.Check([]tool.Tool{tl}); err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct{ Name struct{ Enum []string } }
	}
	if err := json.Unmarshal(tl.Spec().InputSchema, &schema); err != nil || strings.Join(schema.Properties.Name.Enum, ",") != "kiff,refunds" {
		t.Fatalf("schema %s: %v", tl.Spec().InputSchema, err)
	}
	ctx := context.Background()
	for in, want := range map[string]string{
		`{"name":"kiff"}`:                                 "# KIFF",
		`{"name":"kiff","file":"SKILL.md"}`:               "# KIFF",
		`{"name":"kiff","file":"reference/results.md"}`:   "held: wait",
		`{"name":"kiff","file":"./reference/results.md"}`: "held: wait",
		`{"name":"refunds"}`:                              "# Refunds",
	} {
		r, err := tl.Call(ctx, json.RawMessage(in))
		if err != nil || r.IsError || r.Text != want {
			t.Errorf("%s: %+v, %v", in, r, err)
		}
	}
	for _, in := range []string{`{"name":"other"}`, `{"name":"kiff","file":"../secrets"}`, `not json`} {
		r, err := tl.Call(ctx, json.RawMessage(in))
		if err != nil || !r.IsError {
			t.Errorf("%s: %+v, %v; want a result the model can correct", in, r, err)
		}
	}
}

func TestInstructionsThatMapEverySkillAreMapped(t *testing.T) {
	ps := []skill.Package{{Name: "kiff"}, {Name: "draft-the-card"}}
	core := "Your know-how is in skills. Each says when it applies:\n  - kiff: What KIFF's results mean.\n  - draft-the-card: When a taf's Card is drafted.\n- Ask each thing once."
	if !skill.Mapped(core, ps) {
		t.Fatal("a core that maps every skill isn't mapped")
	}
	for _, instr := range []string{
		"  - kiff: What KIFF's results mean.",   // one missing
		"Read kiff: it says what results mean.", // named, not a map line
		"  - kiffy: x\n  - draft-the-card-2: y", // other names
		"",
	} {
		if skill.Mapped(instr, ps) {
			t.Errorf("skill.Mapped(%q) = true", instr)
		}
	}
	if skill.Mapped(core, nil) {
		t.Error("no skills: nothing to map")
	}
}

// A definition may name 32 skills: Coach adds one per domain, so the cap
// bounds only a runaway definition. 32 valid refs are taken; 33 are refused.
func TestADefinitionNamesUpTo32Skills(t *testing.T) {
	refs := make([]skill.Ref, 33)
	for i := range refs {
		refs[i] = skill.Ref{Name: fmt.Sprintf("skill-%d", i), Version: "1"}
	}
	if err := skill.CheckRefs(refs[:32]); err != nil {
		t.Fatalf("32 skills: %v", err)
	}
	if err := skill.CheckRefs(refs); err == nil {
		t.Fatal("33 skills taken")
	}
}
