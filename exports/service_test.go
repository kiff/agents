package exports_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/attach"
	"github.com/kiff/agents/exports"
	"github.com/kiff/agents/store/memory"
)

// signed records what each upload was signed for. The memory store signs
// nothing, so a test on it alone can't tell an upload bound to the declared
// bytes from one that isn't.
type signed struct {
	*memory.Blobs
	key, mediaType, sha string
	size                int64
	ttl                 time.Duration
}

func (s *signed) PresignPut(ctx context.Context, key, mediaType string, size int64, sha string, ttl time.Duration) (attach.Upload, error) {
	s.key, s.mediaType, s.size, s.sha, s.ttl = key, mediaType, size, sha, ttl
	return s.Blobs.PresignPut(ctx, key, mediaType, size, sha, ttl)
}

// The upload is signed for exactly what was declared: a zip, its size, its
// SHA-256, at the export's own key, for UploadTTL. On S3 that is what makes it
// refuse any other bytes.
func TestAnUploadIsSignedForWhatWasDeclared(t *testing.T) {
	blobs := &signed{Blobs: memory.NewBlobs()}
	svc := &exports.Service{Store: memory.NewExports(), Blobs: blobs}
	d := exports.Declared{Size: 44, SHA256: strings.Repeat("ab", 32)}
	e, _, err := svc.Create(context.Background(), "t1", "ana", d)
	if err != nil {
		t.Fatal(err)
	}
	if blobs.key != e.Key() || blobs.mediaType != exports.MediaType || blobs.size != d.Size || blobs.sha != d.SHA256 || blobs.ttl != exports.UploadTTL {
		t.Errorf("signed for key %q, %q, %d bytes, sha %q, for %v; want %q, %q, %d bytes, sha %q, for %v",
			blobs.key, blobs.mediaType, blobs.size, blobs.sha, blobs.ttl, e.Key(), exports.MediaType, d.Size, d.SHA256, exports.UploadTTL)
	}
}

// An export's 24 hours run from when the person asked, not from when tafs
// cloud's job declared it some minutes later: tafs Privacy says "24 hours from
// when you asked". The time asked is the job's own record of the tap; a time
// in the future, or older than a job can take, is refused, and an export
// declared without one counts from its declaring, as before.
func TestAnExportIsKeptFromWhenItWasAsked(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)
	svc := &exports.Service{Store: memory.NewExports(), Blobs: memory.NewBlobs(), Now: func() time.Time { return at }}
	sha := strings.Repeat("ab", 32)

	asked := at.Add(-25 * time.Minute) // a job started 10 minutes after the tap, and a long build
	e, _, err := svc.Create(ctx, "t1", "ana", exports.Declared{Size: 44, SHA256: sha, Asked: asked})
	if err != nil {
		t.Fatal(err)
	}
	first := e
	if !e.Expires.Equal(asked.Add(exports.Kept)) {
		t.Errorf("kept until %v; want 24 hours from when it was asked, %v", e.Expires, asked.Add(exports.Kept))
	}
	if !e.Created.Equal(at) {
		t.Errorf("created %v; want when it was declared, %v", e.Created, at)
	}

	e, _, err = svc.Create(ctx, "t1", "bob", exports.Declared{Size: 44, SHA256: sha})
	if err != nil || !e.Expires.Equal(at.Add(exports.Kept)) {
		t.Errorf("declared without asked: %v, kept until %v; want %v", err, e.Expires, at.Add(exports.Kept))
	}

	for name, when := range map[string]time.Time{
		"asked in the future":          at.Add(exports.AskedSkew + time.Second),
		"asked longer ago than a job":  at.Add(-exports.MaxAskedAge - time.Second),
		"asked before the day it ends": at.Add(-exports.Kept),
	} {
		// ana asks again: a refused declare keeps the download they have.
		if _, _, err := svc.Create(ctx, "t1", "ana", exports.Declared{Size: 44, SHA256: sha, Asked: when}); !errors.Is(err, exports.ErrInvalid) {
			t.Errorf("%s: %v; want ErrInvalid", name, err)
		}
		if got, err := svc.Get(ctx, "t1", "ana", first.ID); err != nil || got.ID != first.ID {
			t.Errorf("%s: the earlier export is gone after a refused declare: %v", name, err)
		}
	}
	if left, _ := svc.Store.List(ctx, "t1"); len(left) != 2 {
		t.Errorf("a refused export was kept: %d exports", len(left))
	}
	// A clock a little ahead at the caller is taken, as the time asked.
	if e, _, err := svc.Create(ctx, "t1", "di", exports.Declared{Size: 44, SHA256: sha, Asked: at.Add(exports.AskedSkew)}); err != nil || !e.Expires.Equal(at.Add(exports.AskedSkew+exports.Kept)) {
		t.Errorf("asked within the clocks' skew: %v, %v", err, e.Expires)
	}
}
