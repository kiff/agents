// Package drafts is a taf's KIFF draft, from the setup agent's submit to
// the claim of its key (kiff/agents#91, agreed on kiff/tafs#50).
//
// The setup agent submits the taf's draft (its agent and Cards) with its own
// KIFF key; KIFF answers with the draft's claim secret, shown once. The
// secret mints the taf's key, so it never reaches the model: it is kept
// sealed under the tenant until the owner's phone has confirmed the draft
// and tafs cloud asks for the claim. The claim takes the key from KIFF,
// checks it is bound to the draft's agent on this tenant, and writes it
// where tafs cloud's definition will name it. The key never passes through
// the model, the phone or tafs cloud.
package drafts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
)

// Draft is a draft as KIFF answers it, without its claim secret.
type Draft struct {
	ID      string   `json:"id"`
	AgentID string   `json:"agent_id"`
	Status  string   `json:"status"`
	CardIDs []string `json:"card_ids,omitempty"`
	// Revision is a draft that revises the Cards of an agent that holds them
	// already (kiff/tafs#107): no key comes out of it, so it has no claim
	// secret.
	Revision bool `json:"revision,omitempty"`
	// Holds is what KIFF says the draft's Cards hold, tool by tool, on one made from rules: the model reads it.
	Holds []Held `json:"holds,omitempty"`
	// AsksAnyway is each tool whose rule says it runs and that KIFF asks about before every call, with KIFF's reason. The model
	// reads it, and nothing is refused by it.
	AsksAnyway []AsksAnyway `json:"asks_anyway,omitempty"`
	// OnNoCard is each rule's figures that KIFF put on no Card, since its tool asks before every call whatever they say. The
	// notice still shows them, so the model hears of them before any approval.
	OnNoCard []OnNoCard `json:"on_no_card,omitempty"`
	// Missing is what KIFF still waits for on one made from rules, from its owner's own session: deliver_to among it where the
	// taf buys and no Card of it says yet where that goes.
	Missing []string `json:"missing,omitempty"`
}

// AsksAnyway is one of them: why KIFF asks, and the figures that would let the tool run, which are none where Needs is empty.
type AsksAnyway struct {
	Tool   string   `json:"tool"`
	On     string   `json:"on,omitempty"`
	Action string   `json:"action"`
	Why    string   `json:"why"`
	Needs  []string `json:"needs"`
}

// OnNoCard is one of them, each figure as KIFF writes it.
type OnNoCard struct {
	Tool   string            `json:"tool"`
	On     string            `json:"on,omitempty"`
	Action string            `json:"action"`
	Limits []json.RawMessage `json:"limits"`
}

// Held is what a draft's Cards do with one tool, by KIFF's name for it: runs, asks, some (KIFF asks about some of its calls)
// or refused.
type Held struct {
	Action   string `json:"action"`
	EachCall string `json:"each_call"`
}

// Preview is KIFF's answer to a change: every rule as it would stand, the digest of the rules it was read over, and what of each
// rule stays as its owner signed it.
type Preview struct {
	Rules []json.RawMessage `json:"rules"`
	From  string            `json:"from"`
	Stays []Stays           `json:"stays"`
}

// Stays says of the rule at its place whether it stays but for its limits, and which of its limits do, by their places.
type Stays struct {
	EachCall bool  `json:"each_call"`
	Limits   []int `json:"limits"`
}

// Refused is a change that can't be made as it was said, in words for the agent.
type Refused string

func (r Refused) Error() string { return string(r) }

// Record is what is kept of one submitted draft: its claim secret until the
// key is claimed, then what the claim did.
type Record struct {
	AgentID string `json:"agent_id"`
	// Secret is the claim secret while the draft is unclaimed; empty after.
	Secret string `json:"secret,omitempty"`
	// Key and KeyID are the key KIFF minted, held here from the moment it
	// is minted until it is stored where tafs cloud asked, so a claim that
	// stops halfway is finished by its retry: KIFF mints a key only once.
	Key   string `json:"key,omitempty"`
	KeyID string `json:"key_id,omitempty"`
	// Mismatch: KIFF's key is not the draft's agent's on this tenant. It is
	// kept, never stored where a definition can name it, for the owner to
	// revoke in KIFF.
	Mismatch bool `json:"mismatch,omitempty"`
	// KeyRef and Claimed say where the key went, once claimed.
	KeyRef  string `json:"key_ref,omitempty"`
	Claimed bool   `json:"claimed,omitempty"`
	// Label and Requester are the draft's name, as the setup gave it, and
	// who the setup ran for, kept at submit so tafs cloud can list a draft
	// no taf has claimed yet (kiff/tafs#1652). A record kept before them has
	// neither.
	Label     string     `json:"label,omitempty"`
	Requester *Requester `json:"requester,omitempty"`
	// Withdrawn: the agent that submitted it took it back in KIFF (Service.Withdraw) before anybody said yes to it. It's
	// never claimed, nor listed as still to be claimed.
	Withdrawn bool `json:"withdrawn,omitempty"`
}

// Requester is who a run was for, as the run names it: a member by their
// KIFF subject, a door's sender, or an agent.
type Requester struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Submitted is what's kept of a submit beside its claim secret.
type Submitted struct {
	Label     string
	Requester *Requester
}

// Lister lists a tenant's draft records by draft, leaving out any past its
// time. A Store that is one lets the unclaimed drafts be listed.
type Lister interface {
	List(ctx context.Context, tenant string) (map[string]Record, error)
}

// ToClaimLister is a Lister that can list a tenant's records whose key is still to be claimed without opening the others.
// What it gives may still hold some that aren't: the caller keeps only those to claim.
type ToClaimLister interface {
	ListToClaim(ctx context.Context, tenant string) (map[string]Record, error)
}

// Unclaimed is a draft submitted on the tenant whose key no taf has
// claimed: never its secret or key.
type Unclaimed struct {
	ID        string
	AgentID   string
	Label     string
	Requester *Requester
}

// ErrNoList: the store can't list a tenant's drafts.
var ErrNoList = errors.New("drafts: this store can't list a tenant's drafts")

// Store keeps each submitted draft's Record under its tenant. A Store keeps
// one tenant's records out of another's reach.
type Store interface {
	Put(ctx context.Context, tenant, draft string, r Record) error
	Get(ctx context.Context, tenant, draft string) (Record, error)
}

// Keys holds agents' KIFF keys by reference, and writes one only where
// none is: it never replaces another agent's key.
type Keys interface {
	// Key returns the key stored under ref, if any.
	Key(ctx context.Context, tenant, ref string) (key string, found bool, err error)
	// Create stores key under ref; ErrTaken if one is already there.
	Create(ctx context.Context, tenant, ref, key string) error
}

// Claimed is a key KIFF minted for a confirmed draft.
type Claimed struct {
	AgentID string
	Key     string
	KeyID   string
}

// Me is who a key speaks for, as KIFF answers it.
type Me struct {
	TenantID string `json:"tenant_id"`
	AgentID  string `json:"agent_id"`
}

// KIFF is the part of KIFF a draft needs.
type KIFF interface {
	// Submit creates a draft with the submitter's key, and returns it with
	// its claim secret.
	Submit(ctx context.Context, key string, body json.RawMessage) (Draft, string, error)
	// Preview says how an agent's rules would stand with a change, and keeps nothing.
	Preview(ctx context.Context, key string, body json.RawMessage) (Preview, error)
	// Claim takes the key of a confirmed draft with its claim secret, once.
	// ErrNotClaimable while the owner hasn't confirmed it; ErrExpired once
	// it expired.
	Claim(ctx context.Context, draft, secret string) (Claimed, error)
	// Me says who key speaks for.
	Me(ctx context.Context, key string) (Me, error)
	// Discard takes back the draft that key's own agent submitted, while nobody has said yes to it: ErrAnsweredFirst where
	// its person's yes came first, ErrNotWithdrawn where KIFF has no draft of that agent's by that id.
	Discard(ctx context.Context, key, draft string) error
}

var (
	// ErrNotFound: no draft submitted here by that id, for this tenant.
	ErrNotFound = errors.New("drafts: no such draft")
	// ErrGone: the draft had a record, past its time; it is ErrNotFound too.
	ErrGone = fmt.Errorf("%w: its record is past its time", ErrNotFound)
	// ErrNotClaimable: KIFF won't give the draft's key now: the owner hasn't
	// confirmed it yet, or it was already claimed or discarded.
	ErrNotClaimable = errors.New("drafts: KIFF can't give the draft's key now: not confirmed yet, or already claimed or discarded")
	// ErrExpired: the draft expired in KIFF before it was claimed.
	ErrExpired = errors.New("drafts: the draft expired; it must be submitted again")
	// ErrAnsweredFirst means KIFF keeps a draft that its person said yes to, or whose yes is on its way: the yes came first,
	// and the draft stands.
	ErrAnsweredFirst = errors.New("drafts: its person's yes came first, so the draft stands")
	// ErrNotWithdrawn means KIFF has no draft by that id that the asking agent submitted: another agent's, a person's, or one
	// from before KIFF kept who submitted it. Nothing was taken back.
	ErrNotWithdrawn = errors.New("drafts: KIFF has no draft of this agent's by that id to take back")
	// ErrTaken: a key is already stored under that reference.
	ErrTaken = errors.New("drafts: a key is already stored under that reference")
	// ErrOtherRef: the draft was claimed into another reference.
	ErrOtherRef = errors.New("drafts: the draft's key was claimed into another reference")
	// ErrMismatch: KIFF's key is not bound to the draft's agent on this
	// tenant. It is not stored.
	ErrMismatch = errors.New("drafts: the key KIFF minted is not the draft's agent's on this tenant")
)

// Service submits drafts and claims their keys.
type Service struct {
	Store Store
	Keys  Keys
	KIFF  KIFF
	// Planque, when set, connects the apps a claimed draft's approval names.
	Planque Planque
	// Log, when set, records a minted key that isn't the draft's agent's,
	// with what the owner needs to revoke it.
	Log *slog.Logger
}

// Submit creates the draft with the submitting agent's key and keeps its
// claim secret. The draft it returns carries no secret.
func (s *Service) Submit(ctx context.Context, tenant, key string, body json.RawMessage, by Submitted) (Draft, error) {
	d, secret, err := s.KIFF.Submit(ctx, key, body)
	if err != nil {
		return Draft{}, err
	}
	if d.ID == "" {
		return Draft{}, errors.New("drafts: KIFF's answer has no draft id")
	}
	// A revision draft has no key to claim (kiff/tafs#107): there is nothing to
	// keep, and its agent already has its key.
	if d.Revision {
		if secret != "" {
			return Draft{}, errors.New("drafts: KIFF gave a claim secret for a revision draft")
		}
		return d, nil
	}
	if !strings.HasPrefix(secret, "kiff_claim_") {
		return Draft{}, errors.New("drafts: KIFF's answer has no claim secret")
	}
	if err := s.Store.Put(ctx, tenant, d.ID, Record{AgentID: d.AgentID, Secret: secret, Label: by.Label, Requester: by.Requester}); err != nil {
		return Draft{}, fmt.Errorf("drafts: keeping the claim secret: %w", err)
	}
	return d, nil
}

// Claim claims the key of the tenant's draft into keyRef and returns the
// draft's agent. Asking again with the same keyRef answers the same; with
// another, ErrOtherRef.
//
// KIFF mints the key once, so everything that can refuse is checked first:
// the draft is this tenant's and unclaimed, and keyRef is free. The minted
// key is then held in the draft's record before anything else can fail, so
// a retry finishes the claim from there: it is checked to be the draft's
// agent's on this tenant, created under keyRef, and dropped from the record.
// Withdraw takes back draft, submitted with key, while nobody has said yes to it (KIFF.Discard), and marks what's kept of
// it here as withdrawn, its claim secret dropped. It only takes away: a draft grants nothing until it's confirmed. A
// record that can't be marked leaves the draft withdrawn in KIFF all the same, which refuses its claim.
func (s *Service) Withdraw(ctx context.Context, tenant, key, draft string) error {
	if err := s.KIFF.Discard(ctx, key, draft); err != nil {
		return err
	}
	rec, err := s.Store.Get(ctx, tenant, draft)
	if errors.Is(err, ErrNotFound) {
		return nil // a revision, or a draft not submitted here: nothing kept of it
	}
	if err != nil {
		return fmt.Errorf("drafts: %s is withdrawn in KIFF, and what's kept of it here couldn't be read: %w", draft, err)
	}
	rec.Withdrawn, rec.Secret = true, ""
	if err := s.Store.Put(ctx, tenant, draft, rec); err != nil {
		return fmt.Errorf("drafts: %s is withdrawn in KIFF, and couldn't be marked so here: %w", draft, err)
	}
	return nil
}

func (s *Service) Claim(ctx context.Context, tenant, draft, keyRef string) (string, error) {
	rec, err := s.Store.Get(ctx, tenant, draft)
	if err != nil {
		return "", err
	}
	switch {
	case rec.Claimed && rec.KeyRef != keyRef:
		return "", ErrOtherRef
	case rec.Claimed:
		return rec.AgentID, nil
	case rec.Mismatch:
		return "", ErrMismatch
	}
	if held, found, err := s.Keys.Key(ctx, tenant, keyRef); err != nil {
		return "", err
	} else if found {
		// A claim that stored the key and stopped before recording itself
		// left this draft's own key here: finish it. Anything else is
		// another agent's key, and stays.
		ours := held == rec.Key && held != ""
		if !ours {
			if ours, err = s.isDraftsAgent(ctx, tenant, rec, held); err != nil {
				return "", err
			}
		}
		if ours {
			return rec.AgentID, s.Store.Put(ctx, tenant, draft, Record{AgentID: rec.AgentID, KeyRef: keyRef, Claimed: true})
		}
		return "", ErrTaken
	}
	if rec.Key == "" {
		c, err := s.KIFF.Claim(ctx, draft, rec.Secret)
		if err != nil {
			return "", err
		}
		rec = Record{AgentID: rec.AgentID, Key: c.Key, KeyID: c.KeyID}
		if c.AgentID != rec.AgentID {
			rec.Mismatch = true
		}
		if err := s.Store.Put(ctx, tenant, draft, rec); err != nil {
			return "", fmt.Errorf("drafts: holding the minted key: %w", err)
		}
	}
	if !rec.Mismatch {
		// KIFF couldn't be asked: the key stays held, and the retry asks
		// again. Only KIFF naming another tenant or agent is a mismatch.
		ours, err := s.isDraftsAgent(ctx, tenant, rec, rec.Key)
		if err != nil {
			return "", err
		}
		rec.Mismatch = !ours
	}
	if rec.Mismatch {
		_ = s.Store.Put(ctx, tenant, draft, rec)
		if s.Log != nil {
			s.Log.ErrorContext(ctx, "drafts: KIFF minted a key that isn't the draft's agent's; revoke it in KIFF",
				"tenant", tenant, "draft", draft, "key_id", rec.KeyID, "agent", rec.AgentID)
		}
		return "", ErrMismatch
	}
	if err := s.Keys.Create(ctx, tenant, keyRef, rec.Key); err != nil {
		return "", fmt.Errorf("drafts: storing the key: %w", err)
	}
	if err := s.Store.Put(ctx, tenant, draft, Record{AgentID: rec.AgentID, KeyRef: keyRef, Claimed: true}); err != nil {
		return "", fmt.Errorf("drafts: recording the claim: %w", err)
	}
	return rec.AgentID, nil
}

// Agent answers the agent a draft submitted here names, and whether its key
// is claimed, from the same record Claim reads: what tafs cloud checks a
// setup's word against before showing a taf as being set up. ErrNotFound when
// no draft by that id was submitted for tenant.
func (s *Service) Agent(ctx context.Context, tenant, draft string) (string, bool, error) {
	rec, err := s.Store.Get(ctx, tenant, draft)
	if err != nil {
		return "", false, err
	}
	return rec.AgentID, rec.Claimed, nil
}

// Withdrawn says whether the agent that submitted draft took it back in KIFF (Withdraw): such a draft is never claimed.
func (s *Service) Withdrawn(ctx context.Context, tenant, draft string) (bool, error) {
	rec, err := s.Store.Get(ctx, tenant, draft)
	if err != nil {
		return false, err
	}
	return rec.Withdrawn, nil
}

// Unclaimed are the tenant's drafts whose key no taf has claimed, by draft
// id: neither claimed nor held back as a mismatch. ErrNoList when the store
// can't list.
func (s *Service) Unclaimed(ctx context.Context, tenant string) ([]Unclaimed, error) {
	var recs map[string]Record
	var err error
	if l, ok := s.Store.(ToClaimLister); ok {
		recs, err = l.ListToClaim(ctx, tenant)
	} else if l, ok := s.Store.(Lister); ok {
		recs, err = l.List(ctx, tenant)
	} else {
		return nil, ErrNoList
	}
	if err != nil {
		return nil, err
	}
	out := []Unclaimed{}
	for id, r := range recs {
		if r.Claimed || r.Mismatch || r.Withdrawn || r.AgentID == "" {
			continue
		}
		out = append(out, Unclaimed{ID: id, AgentID: r.AgentID, Label: r.Label, Requester: r.Requester})
	}
	slices.SortFunc(out, func(a, b Unclaimed) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// isDraftsAgent reports whether KIFF says key speaks for the draft's agent
// on tenant. An error means KIFF couldn't be asked, not that it said no.
func (s *Service) isDraftsAgent(ctx context.Context, tenant string, rec Record, key string) (bool, error) {
	me, err := s.KIFF.Me(ctx, key)
	if err != nil {
		return false, fmt.Errorf("drafts: asking KIFF who the key is: %w", err)
	}
	return me.TenantID == tenant && me.AgentID != "" && me.AgentID == rec.AgentID, nil
}
