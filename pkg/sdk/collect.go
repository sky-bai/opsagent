package sdk

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"regexp"
	"time"

	"github.com/sky-bai/opsagent/internal/app"
	"github.com/sky-bai/opsagent/pkg/provider"
)

var (
	ErrInvalidProvider = errors.New("opsagent: invalid provider name or implementation")
	ErrUnknownProvider = errors.New("opsagent: unknown provider")
	ErrInvalidRequest  = errors.New("opsagent: invalid collection request")
	ErrFetch           = errors.New("opsagent: provider read failed")
	ErrInvalidWindow   = errors.New("opsagent: inconsistent or invalid metric windows")
)

// CollectionRequest selects a source and the most recent complete UTC window
// at At. Minutes must be 1..1440. Entry selects a supported diagnostic tool.
type CollectionRequest struct {
	Provider string
	Service  string
	Entry    string
	Minutes  int
	At       time.Time
}

type sourceSet struct{ byName map[string]provider.Provider }

var sourceName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)

// WithProvider returns a new client with name added or replaced. The receiver
// is unchanged. Names match [a-z][a-z0-9_-]{0,62}. Provider instances are
// shared, not cloned. The caller manages their lifetime.
func (c *Client) WithProvider(name string, p provider.Provider) (*Client, error) {
	if !sourceName.MatchString(name) || nilProvider(p) {
		return nil, ErrInvalidProvider
	}
	var sources map[string]provider.Provider
	if c.sources != nil {
		sources = maps.Clone(c.sources.byName)
	} else {
		sources = make(map[string]provider.Provider)
	}
	sources[name] = p
	configured := *c
	configured.sources = &sourceSet{byName: sources}
	return &configured, nil
}

// An interface may contain a typed nil even when the interface itself is non-nil.
func nilProvider(p provider.Provider) bool {
	v := reflect.ValueOf(p)
	switch v.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}

// Collect reads one window and, only when needed, one baseline from the same
// provider. It returns a validated snapshot or a zero snapshot on any failure.
// Use errors.Is for cancellation, deadlines and the collection errors above.
func (c *Client) Collect(ctx context.Context, req CollectionRequest) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	if c.sources == nil || c.sources.byName[req.Provider] == nil {
		return Snapshot{}, ErrUnknownProvider
	}
	source := safeSource{c.sources.byName[req.Provider]}
	s, err := app.CollectSnapshot(ctx, source, req.Service, req.Entry, req.Minutes, req.At)
	if ctx.Err() != nil {
		return Snapshot{}, ctx.Err()
	}
	switch {
	case errors.Is(err, app.ErrInvalidCollection):
		return Snapshot{}, ErrInvalidRequest
	case errors.Is(err, ErrFetch):
		return Snapshot{}, ErrFetch
	case err != nil:
		return Snapshot{}, ErrInvalidWindow
	}
	return Snapshot{Service: s.Service, Start: s.Start, Minutes: s.Minutes, Entry: s.Entry, Signals: s.Signals}, nil
}

// Provider errors can contain private endpoints or response bodies.
type safeSource struct{ p provider.Provider }

func (s safeSource) Fetch(ctx context.Context, q provider.Query) (provider.Window, error) {
	w, err := s.p.Fetch(ctx, q)
	if err != nil {
		return provider.Window{}, ErrFetch
	}
	return w, nil
}
