// Package exports is a person's own data export: one .zip tafs cloud builds
// when they tap "Download my data", kept 24 hours for them alone to download.
// Unlike an attachment (package attach), it is never part of a chat and never
// reaches a model; unlike a delivered file (package files), it isn't the
// account's: only the person it was made for reads it, by their subject.
//
// It arrives in two steps. Create records the export, its size and its
// SHA-256, and returns a short-lived upload URL for exactly that: tafs cloud's
// job writes the bytes straight to the blob store, never through the API.
// Download hands out a one-minute URL once the bytes are there and start as a
// zip does. A person has at most one export: a new one removes the one before.
//
// Its record is in the agents table and its bytes in the attachments bucket,
// under their own prefix (Prefix), whose lifecycle rule removes anything the
// sweep left a day after its 24 hours.
package exports

import (
	"context"
	"errors"
	"time"

	"github.com/kiff/agents/attach"
)

// ErrNotFound: no such export for the tenant, or not the caller's.
var ErrNotFound = errors.New("exports: not found")

// ErrInvalid: what was declared can't be kept, saying why.
var ErrInvalid = errors.New("exports: invalid")

// ErrNotReady: the export's bytes aren't uploaded yet, or aren't a zip.
var ErrNotReady = errors.New("exports: not ready")

// MediaType is the one type an export is: a zip.
const MediaType = "application/zip"

// MaxSize is the most an export may weigh, in bytes.
const MaxSize = 1 << 30

// Kept is how long an export is kept, from when the person asked for it
// (Declared.Asked), or from its creation when that isn't said.
const Kept = 24 * time.Hour

// MaxAskedAge is the longest between a person asking for an export and its
// job declaring it: tafs cloud's job starts within 10 minutes of the tap and
// runs at most 15. An export declared later than that is refused. AskedSkew is
// how far the caller's clock may run ahead of this one.
const (
	MaxAskedAge = time.Hour
	AskedSkew   = time.Minute
)

// UploadTTL is how long an upload URL works; ReadTTL, a download URL.
const (
	UploadTTL = 15 * time.Minute
	ReadTTL   = time.Minute
)

// Prefix is where exports' bytes are: apart from attachments and delivered
// files, so the bucket's lifecycle rule for them is their own.
const Prefix = "exports/"

// Export is one export, as stored. Its bytes are in the blob store under Key.
type Export struct {
	ID     string `json:"id"`
	Tenant string `json:"tenant"`
	// Subject is the person it was made for, the only one who reads it.
	Subject string    `json:"subject"`
	Size    int64     `json:"size"`
	SHA256  string    `json:"sha256"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
}

// TenantPrefix is where a tenant's exports are.
func TenantPrefix(tenant string) string { return Prefix + tenant + "/" }

// Key is where its bytes are.
func (e Export) Key() string { return TenantPrefix(e.Tenant) + e.ID }

// Name is the name it downloads under: the day it was made, by UTC.
func (e Export) Name() string { return "tafs-data-" + e.Created.UTC().Format("2006-01-02") + ".zip" }

// Store keeps exports' records. Every read is by tenant, so one account never
// reaches another's export, even by a guessed id.
type Store interface {
	// Create stores a new export, due at its Expires.
	Create(ctx context.Context, e Export) error
	// Get reads one; ErrNotFound when the tenant has none by that id.
	Get(ctx context.Context, tenant, id string) (Export, error)
	// List lists the tenant's exports, in no order.
	List(ctx context.Context, tenant string) ([]Export, error)
	// Due lists exports due by now, oldest first, at most limit.
	Due(ctx context.Context, now time.Time, limit int) ([]Export, error)
	// Delete removes one record; a missing one is not an error.
	Delete(ctx context.Context, tenant, id string) error
}

// Blobs keeps exports' bytes.
type Blobs interface {
	// PresignPut is a URL that writes exactly size bytes of mediaType, with
	// that SHA-256 (hex), at key, until ttl passes.
	PresignPut(ctx context.Context, key, mediaType string, size int64, sha256 string, ttl time.Duration) (attach.Upload, error)
	// GetStart reads at most the first n bytes of key.
	GetStart(ctx context.Context, key string, n int64) ([]byte, error)
	// PresignGetAs is a URL that reads key as a download named name, served
	// as served, until ttl passes.
	PresignGetAs(ctx context.Context, key, name, served string, ttl time.Duration) (string, error)
	// Delete removes keys; missing ones are not an error.
	Delete(ctx context.Context, keys ...string) error
	// DeletePrefix removes every key under prefix.
	DeletePrefix(ctx context.Context, prefix string) error
}
