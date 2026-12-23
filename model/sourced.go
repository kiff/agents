package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Sourced runs each turn where its run belongs: on Primary (the Claude API,
// with KIFF's key) or on Backup (Claude on Amazon Bedrock, in our own AWS
// account). Both are off by default: Source is SourceAnthropic and Fallback
// false unless configured.
//
//   - Source says where a new run goes.
//   - With Fallback, a new run whose first turn Primary refuses for want of
//     credits, or can't serve once its own retries are spent (FallsBack),
//     goes to Backup instead, and stays there. Only before anything of the
//     turn streamed: what someone saw is never said twice.
//   - A run under way never moves (Request.Source): one that started on
//     Primary fails as it would without a backup.
//   - Backup's turns count against a day's cap (Cap), and each account's
//     against its own share of it. Without a cap it refuses, unless Exempt
//     (the Eval, which has its own budget).
type Sourced struct {
	Primary, Backup Model
	Source          string
	Fallback        bool
	// FallsBack says whether Primary's error lets a new run go to Backup.
	FallsBack func(error) bool
	Cap       *DailyCap
	Exempt    bool
	Now       func() time.Time
	// Log, when set, hears of a backup turn that cost more than its worst
	// case: a bound that broke, which the cap then lets through.
	Log func(msg string, err error)
}

// DailyCap bounds what Backup's turns may cost in a UTC day, in millionths
// of a US dollar, counted in Spend under a key of its own. Each turn
// reserves its worst case before it runs (WorstCase, at PriceFactor, the
// backup's price over the list's; 0 is 1), and settles to what it cost
// after: turns that start together can't pass the cap between them.
//
// So that no one account can spend the day for everyone:
//   - AccountMicroUSD, when above 0, is each account's (Request.Tenant's)
//     share of the day: past it, that account's turns are refused
//     (ErrBackupShareSpent) and the others' still run.
//   - ReservedMicroUSD is a slice of MicroUSD kept for the Reserved
//     accounts (the store reviewers'): every other account's turns stop
//     once the day reaches MicroUSD less the slice, so the slice is inside
//     the cap, never on top of it. A Reserved account has no share of its
//     own: it may use the whole cap.
//
// An account's share follows its plan, as KIFF said it at its run's start
// (Request.Plan, Share): KIFF's balance stays what stops a run for credits,
// and the share only bounds a run away.
//   - No plan (the trial): TrialMicroUSD. KIFF stops Coach's runs there long
//     before it.
//   - Solo and Company: what the period's balance can pay for, a tenth more
//     and ShareHeadroomMicroUSD, never below AccountMicroUSD, so an account
//     with credits left is never stopped by its share.
//   - Unbounded (an agreement, or internal): MaxMicroUSD, since nothing in
//     KIFF bounds it.
//   - Unknown (a KIFF that doesn't say): AccountMicroUSD, the flat share.
//
// TenantMicroUSD sets some accounts' shares outright, whatever their plan
// and whether or not they're Reserved: the test pilot's account, internal
// and so unbounded by its plan, is held to a fixed amount a day this way.
//
// No share passes what every other account may take of the day (limit).
type DailyCap struct {
	MicroUSD         int64
	AccountMicroUSD  int64
	TrialMicroUSD    int64
	MaxMicroUSD      int64
	ReservedMicroUSD int64
	Reserved         map[string]bool
	TenantMicroUSD   map[string]int64
	Spend            DaySpend
	PriceFactor      float64
}

// Plan is an account's plan as KIFF says it when a run starts (its
// allowance), for the size of the account's share of the backup's day:
// its Kind, and PeriodMicroUSD, the most its period's balance can pay for
// (included credits, packs and Coach's fair use, at the rate credits are
// charged), in millionths of a US dollar. The zero Plan is unknown.
type Plan struct {
	Kind           string `json:"kind,omitempty"`
	PeriodMicroUSD int64  `json:"period_micro_usd,omitempty"`
	// RunMicroUSD is the most this one run may cost, where KIFF holds that much
	// for it: an account with no plan, whose runs share one allowance. 0: KIFF
	// holds nothing, and the run's own cap stands.
	RunMicroUSD int64 `json:"run_micro_usd,omitempty"`
	// RunLast: that's all the allowance had left, so a run that reaches it has
	// used it up. Without it, the run has only reached its own share.
	RunLast bool `json:"run_last,omitempty"`
	// OthersHold comes with a refusal alone, so no run keeps it: nothing is left
	// for this run only because others hold it, and some may be once they end.
	OthersHold bool `json:"-"`
}

// The plans' kinds, as KIFF names them (its balance's kind).
const (
	PlanNone      = "none"
	PlanSolo      = "solo"
	PlanCompany   = "company"
	PlanUnbounded = "unbounded"
)

// ShareHeadroomMicroUSD is what a paying account's share has beyond its
// period's balance and a tenth: the worst cases of the turns in flight when
// the balance ends, and the free overshoot of the run that ends it. Twenty
// Coach turns (about $0.87 each) fit in it whatever the plan's size: below
// it, the floor (AccountMicroUSD) has more room still.
const ShareHeadroomMicroUSD = 20_000_000

// Full is what a reservation found no room in, if anything.
type Full int

const (
	NotFull   Full = iota // reserved
	DayFull               // the day's total
	ShareFull             // the account's share
)

// DaySpend keeps a day's total and each account's part of it. Reserve adds
// microUSD to both, or to neither: to the account's only while it stays
// within share (0: no share), and to the day's only while it stays within
// limit. Add adds to both, a negative amount to give some back. Each is
// atomic.
type DaySpend interface {
	Reserve(ctx context.Context, day, tenant string, microUSD, limit, share int64) (Full, error)
	Add(ctx context.Context, day, tenant string, microUSD int64) error
}

// MaxOutput is the output a turn is reserved for when its request names no
// MaxTokens: the most a model writes in one turn.
const MaxOutput = 128_000

// What WorstCase allows, in tokens, for what isn't text.
const (
	// ToolPromptAllowance is the API's own instructions for tool use, added
	// to any turn that sends tools.
	ToolPromptAllowance = 1_000
	// ImageAllowance is the least an image is allowed, however small its
	// file: the API bills an image by its pixels, which a plain one
	// compresses far below. Three times the documented ceiling for one image.
	ImageAllowance = 4_800
	// PDFTokensPerByte and PDFFloor are a PDF's allowance: each page is billed
	// as its text and as an image of it, more tokens than a compressed page
	// has bytes.
	PDFTokensPerByte = 8
	PDFFloor         = 10_000
)

// WorstCase is the most req's turn can cost at p, times factor, in
// millionths of a US dollar: what the model reads, counted as tokens at the
// dearest of input and cache writes, plus all of MaxTokens as output.
//   - Text (the system prompt, every tool, deferred ones included, and each
//     block's text, input, result and thinking) counts a token a byte: a
//     token is never shorter than a byte.
//   - Files count their own allowance (fileTokens), and a turn with tools the
//     API's tool-use instructions (ToolPromptAllowance).
//   - window, when known (more than 0), bounds the input: the model refuses,
//     without charge, a turn that reads more than its context window.
//
// So the turn's real cost is below it.
func WorstCase(req Request, p Price, factor float64, window int64) int64 {
	in := int64(len(req.System))
	if len(req.Tools) > 0 {
		in += ToolPromptAllowance
	}
	for _, t := range req.Tools {
		in += int64(len(t.Name) + len(t.Description) + len(t.InputSchema))
	}
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			in += int64(len(b.Text) + len(b.Tool) + len(b.Input) + len(b.Result) + len(b.Data) + len(b.Signature))
			in += fileTokens(b.MediaType, len(b.Bytes))
			for _, img := range b.Images {
				in += max(int64(len(img.Bytes)), ImageAllowance)
			}
			for _, f := range b.Files {
				in += fileTokens(f.MediaType, len(f.Bytes))
			}
		}
	}
	if window > 0 {
		in = min(in, window)
	}
	out := int64(req.MaxTokens)
	if out <= 0 {
		out = MaxOutput
	}
	worst := p.Cost(Usage{InputTokens: in, OutputTokens: out})
	if dearer := max(p.CacheWrite, p.CacheWrite1h); dearer > p.Input {
		worst = (in*dearer + out*p.Output + 999_999) / 1_000_000
	}
	if factor > 1 {
		worst = int64(math.Ceil(float64(worst) * factor))
	}
	return max(worst, 1) // a turn always needs room under the cap
}

// fileTokens is a file's allowance in a turn, by its media type: a PDF its
// bytes many times over, an image at least ImageAllowance, and text a token a
// byte. A file whose bytes the turn doesn't carry is a line of text.
func fileTokens(mediaType string, n int) int64 {
	switch {
	case n == 0:
		return 0
	case mediaType == "application/pdf":
		return max(int64(n)*PDFTokensPerByte, PDFFloor)
	case strings.HasPrefix(mediaType, "image/"):
		return max(int64(n), ImageAllowance)
	}
	return int64(n)
}

// ErrBackupOff is a turn Backup refused because it has no daily cap.
var ErrBackupOff = errors.New("model: the Bedrock backup is off: no daily cap is set")

// ErrBackupCapped is a turn Backup refused because the day's cap is spent.
var ErrBackupCapped = errors.New("model: the Bedrock backup has spent today's cap")

// ErrBackupShareSpent is a turn Backup refused because its account's share
// of the day's cap is spent. It is an ErrBackupCapped.
var ErrBackupShareSpent = fmt.Errorf("%w: this account's share of it", ErrBackupCapped)

func (s *Sourced) Turn(ctx context.Context, req Request, onText func(string)) (Reply, error) {
	switch {
	case req.Source == SourceBedrock, req.Source == "" && s.Source == SourceBedrock:
		return s.backup(ctx, req, onText)
	case req.Source != "": // under way on Primary: it stays
		return s.primary(ctx, req, onText)
	}
	streamed := false
	seen := func(f func(string)) func(string) {
		return func(t string) {
			streamed = true
			if f != nil {
				f(t)
			}
		}
	}
	first := req
	first.OnThinking, first.OnUpdate = seen(req.OnThinking), seen(req.OnUpdate)
	r, err := s.primary(ctx, first, seen(onText))
	if err == nil || !s.Fallback || s.Backup == nil || streamed || s.FallsBack == nil || !s.FallsBack(err) {
		return r, err
	}
	b, berr := s.backup(ctx, req, onText)
	if berr != nil {
		return b, errors.Join(err, berr)
	}
	return b, nil
}

func (s *Sourced) primary(ctx context.Context, req Request, onText func(string)) (Reply, error) {
	r, err := s.Primary.Turn(ctx, req, onText)
	if r.Source == "" {
		r.Source = SourceAnthropic
	}
	return r, err
}

func (s *Sourced) backup(ctx context.Context, req Request, onText func(string)) (Reply, error) {
	if s.Backup == nil {
		return Reply{}, ErrBackupOff
	}
	day := s.now().UTC().Format(time.DateOnly)
	var reserved int64
	capped := !s.Exempt
	if capped {
		if s.Cap == nil || s.Cap.MicroUSD <= 0 || s.Cap.Spend == nil {
			return Reply{}, ErrBackupOff
		}
		var window int64 // unknown: the bytes alone bound it
		if w, ok := s.Backup.(Windower); ok {
			window, _ = w.Window(ctx, req.Model)
		}
		reserved = WorstCase(req, req.Price, s.Cap.PriceFactor, window)
		full, err := s.Cap.Spend.Reserve(ctx, day, req.Tenant, reserved, s.Cap.limit(req.Tenant), s.Cap.Share(req.Tenant, req.Plan))
		switch {
		case err != nil:
			return Reply{}, fmt.Errorf("model: reserving the Bedrock backup's turn: %w", err)
		case full == ShareFull:
			return Reply{}, ErrBackupShareSpent
		case full != NotFull:
			return Reply{}, ErrBackupCapped
		}
	}
	r, err := s.Backup.Turn(ctx, req, onText)
	if r.Source == "" {
		r.Source = SourceBedrock
	}
	if capped {
		// Settled to what it cost; a turn that failed gives its reservation
		// back. A settle that fails leaves the worst case counted, the safe
		// side. A turn that cost more than its worst case is a bound that
		// broke: said, and its settle's failure kept with the turn's error.
		cost := r.Cost(req.Price)
		serr := s.Cap.Spend.Add(ctx, day, req.Tenant, cost-reserved)
		if cost > reserved {
			if s.Log != nil {
				s.Log("model: a Bedrock turn cost more than its worst case", fmt.Errorf("reserved %d micro-USD, cost %d", reserved, cost))
			}
			if serr != nil {
				err = errors.Join(err, fmt.Errorf("model: counting the Bedrock backup's spend: %w", serr))
			}
		}
	}
	return r, err
}

// Share is tenant's share of the day, on plan (DailyCap says how); 0 is
// none: a Reserved account's, or with no AccountMicroUSD. An account with
// its own amount (TenantMicroUSD) has that, whatever else holds.
func (c *DailyCap) Share(tenant string, plan Plan) int64 {
	if v := c.TenantMicroUSD[tenant]; tenant != "" && v > 0 {
		return min(v, c.limit(tenant))
	}
	if c.reserved(tenant) || c.AccountMicroUSD <= 0 {
		return 0
	}
	share := c.AccountMicroUSD
	switch plan.Kind {
	case PlanNone:
		if c.TrialMicroUSD > 0 {
			share = c.TrialMicroUSD
		}
	case PlanSolo, PlanCompany:
		if p := plan.PeriodMicroUSD; p > 0 {
			share = max(share, p+p/10+ShareHeadroomMicroUSD)
		}
	case PlanUnbounded:
		if c.MaxMicroUSD > 0 {
			share = c.MaxMicroUSD
		}
	}
	return min(share, c.limit(tenant))
}

// reserved is whether tenant is one the slice is kept for. A turn for no
// account never is.
func (c *DailyCap) reserved(tenant string) bool { return tenant != "" && c.Reserved[tenant] }

// limit is how far tenant's turns may take the day: the whole cap for a
// Reserved account, short of the reserved slice for any other.
func (c *DailyCap) limit(tenant string) int64 {
	if c.ReservedMicroUSD <= 0 || c.reserved(tenant) {
		return c.MicroUSD
	}
	return c.MicroUSD - c.ReservedMicroUSD
}

func (s *Sourced) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Cost is what the reply's usage costs at p, times its PriceFactor, rounded
// up: what the turn costs where it ran.
func (r Reply) Cost(p Price) int64 {
	c := p.Cost(r.Usage)
	if r.PriceFactor > 0 && r.PriceFactor != 1 {
		c = int64(math.Ceil(float64(c) * r.PriceFactor))
	}
	return c
}

// Window is the context window from wherever knows it: Primary first, then
// Backup (a model without the Models API knows its own).
func (s *Sourced) Window(ctx context.Context, id string) (int64, error) {
	var errs []error
	for _, m := range []Model{s.Primary, s.Backup} {
		if w, ok := m.(Windower); ok && m != nil {
			n, err := w.Window(ctx, id)
			if err == nil {
				return n, nil
			}
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		return 0, errors.New("model: no source knows the context window")
	}
	return 0, errors.Join(errs...)
}
