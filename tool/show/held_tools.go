package show

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/tool"
	draftstool "github.com/kiff/agents/tool/drafts"
)

// heldTools is each tool the Cards of draft hold, by KIFF's name for it, as KIFF's answer to the draft lists them in this
// chat. known is false where that answer isn't here or doesn't say it: then nobody can tell a name that's right from one
// that isn't.
func heldTools(ctx context.Context, draft string) (names []string, known bool) {
	for _, said := range tool.EarlierFrom(ctx, draftstool.Name) {
		var d drafts.Draft
		if json.NewDecoder(strings.NewReader(said)).Decode(&d) != nil || d.ID != draft || d.Holds == nil {
			continue
		}
		names, known = nil, true
		for _, h := range d.Holds {
			names = append(names, h.Action)
		}
	}
	return names, known
}

// namesItsOwn says what's wrong with the tools a new taf's result names: each that its Cards don't hold, all at once, with
// the ones they do. A tool has more than one name, and planque gives one that's taken another: a name the taf doesn't have
// finds no title for the card its owner reads, and no tool for its first look, which then says that the taf wasn't tried.
func namesItsOwn(ctx context.Context, c Component) error {
	said := c.Type
	if c.Type == "approval" && c.Taf != nil {
		c = c.whole()
	}
	if c.Type != "result" || c.Taf == nil || c.Taf.Improves != "" || c.Taf.Draft == "" {
		return nil
	}
	held, known := heldTools(ctx, c.Taf.Draft)
	if !known {
		return nil
	}
	named := slices.Clone(c.Tools)
	if c.Taf.Look != nil && c.Taf.Look.Tool != "" {
		named = append(named, c.Taf.Look.Tool)
	}
	for _, k := range c.Taf.lists() {
		named = append(named, k.Tool)
	}
	var not []string
	for _, n := range named {
		if !slices.Contains(held, n) && !slices.Contains(not, n) {
			not = append(not, n)
		}
	}
	if len(not) == 0 {
		return nil
	}
	if len(held) == 0 {
		return fmt.Errorf("%s %s names %s, and draft %s has no Card, so this taf has no tool: leave tools, taf.look and %s out", said, c.ID, strings.Join(not, ", "), c.Taf.Draft, c.Taf.listsField())
	}
	return fmt.Errorf("%s %s names %s, which the Cards of draft %s don't hold. The taf's tools, as KIFF names them, are %s. "+
		"Show it again with those names, in tools and in taf.look or %s", said, c.ID, strings.Join(not, ", "), c.Taf.Draft, strings.Join(held, ", "), c.Taf.listsField())
}
