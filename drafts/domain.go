package drafts

import (
	"context"
	"encoding/json"
)

// DomainDraft is a standard domain's draft as KIFF saved it from its
// catalogue (PUT /v1/me/domain/draft?template=): its digest, who prepared it,
// and KIFF's own lines for what it would hold, or the issues it found.
type DomainDraft struct {
	Digest     string          `json:"digest"`
	PreparedBy string          `json:"prepared_by"`
	Lines      json.RawMessage `json:"lines,omitempty"`
	LinesError string          `json:"lines_error,omitempty"`
	Issues     json.RawMessage `json:"issues,omitempty"`
}

// DomainDrafter saves a standard domain's draft by its slug with Coach's
// key. It grants nothing until the person reads and activates it.
type DomainDrafter interface {
	DomainDraft(ctx context.Context, key, slug string) (DomainDraft, error)
}

// DomainBuilder saves a domain KIFF writes from build-a-domain's walk (the
// person's answers, never YAML) with Coach's key, and answers as
// DomainDrafter does. It grants nothing until the person reads and
// activates it.
type DomainBuilder interface {
	DomainBuilt(ctx context.Context, key string, walk json.RawMessage) (DomainDraft, error)
}
