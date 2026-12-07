package exports_test

import (
	"context"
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
