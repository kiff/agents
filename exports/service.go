package exports

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"regexp"
	"time"

	"github.com/kiff/agents/attach"
)

// Service is exports over their records and their bytes.
type Service struct {
	Store Store
	Blobs Blobs
	Now   func() time.Time // time.Now when nil
	// Log records each create, download and delete by the export's id, never
	// what it holds; nil logs nothing.
	Log *slog.Logger
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log(msg string, args ...any) {
	if s.Log != nil {
		s.Log.Info(msg, args...)
	}
}

// Declared is what tafs cloud says it will upload, and when the person asked
// for it: their tap, which the export's 24 hours run from. Zero is now.
type Declared struct {
	Size   int64     `json:"size"`
	SHA256 string    `json:"sha256"`
	Asked  time.Time `json:"asked,omitzero"`
}

var hexSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// zipStart is the first bytes of a zip: a local file header.
var zipStart = []byte("PK\x03\x04")

// Create records a new export for subject on tenant's account, removing the
// one they had before, and returns an upload for exactly what d declares.
func (s *Service) Create(ctx context.Context, tenant, subject string, d Declared) (Export, attach.Upload, error) {
	switch {
	case tenant == "" || subject == "":
		return Export{}, attach.Upload{}, fmt.Errorf("%w: an export is one person's", ErrInvalid)
	case d.Size < int64(len(zipStart)):
		return Export{}, attach.Upload{}, fmt.Errorf("%w: size must be at least %d bytes", ErrInvalid, len(zipStart))
	case d.Size > MaxSize:
		return Export{}, attach.Upload{}, fmt.Errorf("%w: the export is %d bytes; the most is %d", ErrInvalid, d.Size, MaxSize)
	case !hexSHA256.MatchString(d.SHA256):
		return Export{}, attach.Upload{}, fmt.Errorf("%w: sha256 must be 64 lowercase hex characters", ErrInvalid)
	}
	now := s.now()
	asked := d.Asked
	switch {
	case asked.IsZero():
		asked = now
	case asked.After(now.Add(AskedSkew)):
		return Export{}, attach.Upload{}, fmt.Errorf("%w: asked is in the future", ErrInvalid)
	case asked.Before(now.Add(-MaxAskedAge)):
		return Export{}, attach.Upload{}, fmt.Errorf("%w: asked is more than %v ago: ask again", ErrInvalid, MaxAskedAge)
	}
	all, err := s.Store.List(ctx, tenant)
	if err != nil {
		return Export{}, attach.Upload{}, err
	}
	for _, old := range all {
		if old.Subject == subject {
			if err := s.remove(ctx, old); err != nil {
				return Export{}, attach.Upload{}, err
			}
			s.log("export replaced", "tenant", tenant, "export", old.ID)
		}
	}
	e := Export{ID: newID(), Tenant: tenant, Subject: subject, Size: d.Size, SHA256: d.SHA256, Created: now, Expires: asked.Add(Kept)}
	if err := s.Store.Create(ctx, e); err != nil {
		return Export{}, attach.Upload{}, err
	}
	up, err := s.Blobs.PresignPut(ctx, e.Key(), MediaType, e.Size, e.SHA256, UploadTTL)
	if err != nil {
		_ = s.Store.Delete(ctx, tenant, e.ID)
		return Export{}, attach.Upload{}, err
	}
	s.log("export created", "tenant", tenant, "export", e.ID, "size", e.Size)
	return e, up, nil
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "exp_" + hex.EncodeToString(b)
}

// get is subject's export on tenant's account: ErrNotFound for another
// account's id, another person's, or one past its Expires, alike.
func (s *Service) get(ctx context.Context, tenant, subject, id string) (Export, error) {
	e, err := s.Store.Get(ctx, tenant, id)
	if err != nil {
		return Export{}, err
	}
	if e.Tenant != tenant || subject == "" || e.Subject != subject || !e.Expires.After(s.now()) {
		return Export{}, ErrNotFound
	}
	return e, nil
}

// Get is subject's export by id, without its bytes.
func (s *Service) Get(ctx context.Context, tenant, subject, id string) (Export, error) {
	return s.get(ctx, tenant, subject, id)
}

// DownloadUntil is a URL to subject's export for ReadTTL, as a zip under its
// Name, and when it stops working by the service's clock. ErrNotReady until
// the bytes are uploaded and start as a zip does: S3 itself holds the upload
// to the declared size and SHA-256.
func (s *Service) DownloadUntil(ctx context.Context, tenant, subject, id string) (Export, string, time.Time, error) {
	e, err := s.get(ctx, tenant, subject, id)
	if err != nil {
		return Export{}, "", time.Time{}, err
	}
	start, err := s.Blobs.GetStart(ctx, e.Key(), int64(len(zipStart)))
	if err != nil || !bytes.Equal(start, zipStart) {
		return Export{}, "", time.Time{}, ErrNotReady
	}
	url, err := s.Blobs.PresignGetAs(ctx, e.Key(), e.Name(), MediaType, ReadTTL)
	if err != nil {
		return Export{}, "", time.Time{}, err
	}
	s.log("export downloaded", "tenant", tenant, "export", id)
	return e, url, s.now().Add(ReadTTL), nil
}

// Delete removes subject's export, its bytes and its record, at once.
func (s *Service) Delete(ctx context.Context, tenant, subject, id string) error {
	e, err := s.get(ctx, tenant, subject, id)
	if err != nil {
		return err
	}
	if err := s.remove(ctx, e); err != nil {
		return err
	}
	s.log("export deleted", "tenant", tenant, "export", id)
	return nil
}

// EraseTenant removes every export on the tenant's account, records and bytes.
func (s *Service) EraseTenant(ctx context.Context, tenant string) error {
	all, err := s.Store.List(ctx, tenant)
	if err != nil {
		return err
	}
	for _, e := range all {
		if err := s.Store.Delete(ctx, tenant, e.ID); err != nil {
			return err
		}
	}
	return s.Blobs.DeletePrefix(ctx, TenantPrefix(tenant))
}

// Sweep removes exports past their Expires, and returns how many.
func (s *Service) Sweep(ctx context.Context, limit int) (int, error) {
	due, err := s.Store.Due(ctx, s.now(), limit)
	if err != nil {
		return 0, err
	}
	for i, e := range due {
		if err := s.remove(ctx, e); err != nil {
			return i, err
		}
	}
	return len(due), nil
}

// remove deletes e's bytes, then its record: a removal cut short is finished
// by the sweep, since the record is still due.
func (s *Service) remove(ctx context.Context, e Export) error {
	if err := s.Blobs.Delete(ctx, e.Key()); err != nil {
		return err
	}
	return s.Store.Delete(ctx, e.Tenant, e.ID)
}
