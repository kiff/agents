package drafts

import (
	"context"
	"errors"
	"log/slog"

	"github.com/kiff/agents/logsafe"
)

// What became of the apps a draft's one approval names, once planque was
// asked to connect them.
const (
	// ConnectAnswered: planque said what became of each.
	ConnectAnswered = "answered"
	// ConnectNone: planque holds no approval of the draft that names an app.
	ConnectNone = "none"
	// ConnectRefused: the approval doesn't check, or is too old to connect
	// by. Asking again changes nothing; only a new approval does.
	ConnectRefused = "refused"
	// ConnectUnread: nobody could say. Nothing is known of any app, and
	// asking again is safe.
	ConnectUnread = "unread"
)

// Connection is an app a draft's approval names, and what became of it:
// "connected", "changed" (it isn't as its person read it, and only a new
// approval opens it) or "failed" (ask again).
type Connection struct {
	Grant  string `json:"grant"`
	App    string `json:"app"`
	Status string `json:"status"`
}

// Connected is planque's answer for a draft: one of the four words above,
// and each app where it answered.
type Connected struct {
	Outcome string
	Apps    []Connection
}

// Planque connects what a draft's approval names. It checks the approval in
// KIFF itself: the key only says which account and agent is asking.
type Planque interface {
	ConnectDraft(ctx context.Context, tenant, draft, key string) (Connected, error)
}

var (
	errNoPlanque   = errors.New("drafts: no planque to connect a draft's apps with")
	errNotItsClaim = errors.New("drafts: the draft's key isn't claimed under that reference")
	errNoKey       = errors.New("drafts: the claimed key isn't there")
)

// Connect asks planque for the apps that the draft's approval names, with
// the key its claim stored under keyRef: the taf's own, which nobody sees.
// It is for a claim alone; no tool a model calls reaches it. The claim stands
// whatever comes of it, so what couldn't be read is an outcome and no error.
func (s *Service) Connect(ctx context.Context, tenant, draft, keyRef string) Connected {
	out, err := s.connect(ctx, tenant, draft, keyRef)
	if err != nil {
		if s.Log != nil {
			s.Log.WarnContext(ctx, "drafts: a claimed draft's apps weren't connected: ask again", "tenant", tenant, "draft", draft, logsafe.Attr(err))
		}
		return Connected{Outcome: ConnectUnread}
	}
	if s.Log != nil {
		s.Log.LogAttrs(ctx, slog.LevelInfo, "drafts: a claimed draft's apps", slog.String("tenant", tenant), slog.String("draft", draft),
			slog.String("outcome", out.Outcome), slog.Int("apps", len(out.Apps)))
	}
	return out
}

func (s *Service) connect(ctx context.Context, tenant, draft, keyRef string) (Connected, error) {
	if s.Planque == nil {
		return Connected{}, errNoPlanque
	}
	rec, err := s.Store.Get(ctx, tenant, draft)
	if err != nil {
		return Connected{}, err
	}
	// Only the claim's own key asks: it was checked to be the draft's agent's before it was stored.
	if !rec.Claimed || rec.KeyRef != keyRef {
		return Connected{}, errNotItsClaim
	}
	key, found, err := s.Keys.Key(ctx, tenant, keyRef)
	if err != nil {
		return Connected{}, err
	}
	if !found {
		return Connected{}, errNoKey
	}
	return s.Planque.ConnectDraft(ctx, tenant, draft, key)
}
