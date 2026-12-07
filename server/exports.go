package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/kiff/agents/attach"
	"github.com/kiff/agents/exports"
)

// exportView is a data export as the API shows it: never its bytes, which a
// download URL reads, and never whose it is, which only the caller asked.
type exportView struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
}

func viewExport(e exports.Export) exportView {
	return exportView{ID: e.ID, Name: e.Name(), Size: e.Size, Created: e.Created, Expires: e.Expires}
}

// exportOwner is the by parameter's subject: the person the export is for,
// as tafs cloud checked them. Only they read it: any other subject, like
// another account, finds nothing.
func exportOwner(r *http.Request) (string, error) {
	by, err := member(r)
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(by, "member:"), nil
}

// createExport is POST /exports?by=member:<subject>: tafs cloud declares the
// person's export it will upload ({size, sha256}) and gets an upload for
// exactly that, a zip of that size and SHA-256, working for UploadTTL. The
// person's earlier export, if any, goes.
func (s *Server) createExport(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	if s.Exports == nil {
		return 0, nil, unavailable("this server keeps no data exports")
	}
	subject, err := exportOwner(r)
	if err != nil {
		return 0, nil, err
	}
	var d exports.Declared
	if err := decode(r, &d); err != nil {
		return 0, nil, err
	}
	e, up, err := s.Exports.Create(ctx, c.Tenant, subject, d)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, struct {
		Export exportView    `json:"export"`
		Upload attach.Upload `json:"upload"`
	}{viewExport(e), up}, nil
}

// readExport is GET /exports/{export}?by=member:<subject>: the person's
// export, without its bytes.
func (s *Server) readExport(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	if s.Exports == nil {
		return 0, nil, unavailable("this server keeps no data exports")
	}
	subject, err := exportOwner(r)
	if err != nil {
		return 0, nil, err
	}
	e, err := s.Exports.Get(ctx, c.Tenant, subject, r.PathValue("export"))
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, viewExport(e), nil
}

// downloadExport is GET /exports/{export}/download?by=member:<subject>: a URL
// to the person's export that works for a minute, served as a zip under its
// name; not_ready until it's uploaded.
func (s *Server) downloadExport(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	if s.Exports == nil {
		return 0, nil, unavailable("this server keeps no data exports")
	}
	subject, err := exportOwner(r)
	if err != nil {
		return 0, nil, err
	}
	e, url, until, err := s.Exports.DownloadUntil(ctx, c.Tenant, subject, r.PathValue("export"))
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, struct {
		exportView
		URL     string    `json:"url"`
		Expires time.Time `json:"url_expires"`
	}{viewExport(e), url, until}, nil
}

// deleteExport is DELETE /exports/{export}?by=member:<subject>: the person's
// export goes, its bytes at once.
func (s *Server) deleteExport(ctx context.Context, c Caller, r *http.Request) (int, any, error) {
	if s.Exports == nil {
		return 0, nil, unavailable("this server keeps no data exports")
	}
	subject, err := exportOwner(r)
	if err != nil {
		return 0, nil, err
	}
	if err := s.Exports.Delete(ctx, c.Tenant, subject, r.PathValue("export")); err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, nil
}
