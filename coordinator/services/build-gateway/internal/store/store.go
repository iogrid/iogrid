// Package store keeps the builds of the build-gateway, their logs and their
// secrets: in PostgreSQL, and in memory for tests and local development.
package store

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// ErrNotFound is returned when a lookup misses. The HTTP layer maps this to
// 404 — callers MUST treat it as a not-found, not a transient failure.
var ErrNotFound = builds.ErrNotFound

// InMemory is a builds.Store for tests and local development.
type InMemory struct {
	mu      sync.RWMutex
	items   map[string]*builds.Build
	secrets map[string][]byte
	logs    map[string][]builds.LogLine
	logSize map[string]int64
	files   map[string]storedFile
	orders  map[orderKey]order
	closed  map[string]bool
	now     func() time.Time
}

type orderKey struct{ workspaceID, key string }

type order struct {
	builds.OrderedBefore
	at time.Time
}

type storedFile struct {
	builds.StoredFile
	at time.Time
}

var _ builds.Store = (*InMemory)(nil)

// NewInMemory builds an empty in-memory store. now is the clock source —
// pass nil for time.Now.
func NewInMemory(now func() time.Time) *InMemory {
	if now == nil {
		now = time.Now
	}
	return &InMemory{
		items:   make(map[string]*builds.Build),
		secrets: make(map[string][]byte),
		logs:    make(map[string][]builds.LogLine),
		logSize: make(map[string]int64),
		files:   make(map[string]storedFile),
		orders:  make(map[orderKey]order),
		closed:  make(map[string]bool),
		now:     now,
	}
}

// clone returns a copy that shares nothing the store or a caller changes.
func clone(b *builds.Build) *builds.Build {
	c := *b
	c.EnvVars = maps.Clone(b.EnvVars)
	c.Artifacts = slices.Clone(b.Artifacts)
	c.ArtifactPaths = slices.Clone(b.ArtifactPaths)
	c.ArtifactsOnFailure = slices.Clone(b.ArtifactsOnFailure)
	c.ArtifactPathsOnFailure = slices.Clone(b.ArtifactPathsOnFailure)
	c.StoreFailed = maps.Clone(b.StoreFailed)
	c.Errors = slices.Clone(b.Errors)
	if b.Webhook != nil {
		w := *b.Webhook
		c.Webhook = &w
	}
	if b.Hold != nil {
		h := *b.Hold
		c.Hold = &h
	}
	return &c
}

// forList leaves out what can be large.
func forList(b *builds.Build) *builds.Build {
	c := clone(b)
	c.EnvVars, c.Statement, c.Measured, c.Errors = nil, nil, nil, nil
	return c
}

// Create implements Store.
func (s *InMemory) Create(_ context.Context, b *builds.Build, maxOpen int) error {
	if b == nil || b.ID == "" {
		return errors.New("build: id required")
	}
	if b.WorkspaceID == "" {
		return errors.New("build: workspace_id required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.items[b.ID]; exists {
		return errors.New("build: id collision")
	}
	if s.closed[strings.ToLower(b.WorkspaceID)] {
		return builds.ErrWorkspaceClosed
	}
	if b.Order != nil {
		if before := s.ordered(b.WorkspaceID, b.Order.Key); before != nil {
			return before
		}
	}
	open := 0
	for _, o := range s.items {
		if o.WorkspaceID == b.WorkspaceID && !o.Status.Terminal() {
			open++
		}
	}
	if open >= maxOpen {
		return builds.ErrTooManyBuilds
	}
	if b.SubmittedAt.IsZero() {
		b.SubmittedAt = s.now()
	}
	if b.Status == "" {
		b.Status = builds.StatusQueued
	}
	stored := clone(b)
	stored.SealedSecrets, stored.Order = nil, nil
	s.items[b.ID] = stored
	if b.Order != nil {
		s.orders[orderKey{b.WorkspaceID, b.Order.Key}] = order{builds.OrderedBefore{BuildID: b.ID, Fingerprint: b.Order.Fingerprint}, s.now()}
	}
	if b.HasSecrets {
		s.secrets[b.ID] = b.SealedSecrets
	}
	return nil
}

// RemoveUnpaid implements Store.
func (s *InMemory) RemoveUnpaid(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, ok := s.items[id]; ok && b.Status == builds.StatusAwaitingCredit {
		delete(s.items, id)
		delete(s.secrets, id)
		s.freeKey(id)
	}
	return nil
}

func (s *InMemory) freeKey(buildID string) {
	maps.DeleteFunc(s.orders, func(_ orderKey, o order) bool { return o.BuildID == buildID })
}

func (s *InMemory) ordered(workspaceID, key string) *builds.OrderedBefore {
	o, ok := s.orders[orderKey{workspaceID, key}]
	if !ok || s.now().Sub(o.at) >= builds.KeyLife {
		return nil
	}
	return &o.OrderedBefore
}

// Ordered implements Store.
func (s *InMemory) Ordered(_ context.Context, workspaceID, key string) (*builds.OrderedBefore, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ordered(workspaceID, key), nil
}

// ForgetOrders implements Store.
func (s *InMemory) ForgetOrders(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.orders, func(_ orderKey, o order) bool { return s.now().Sub(o.at) >= builds.KeyLife })
	return nil
}

// AwayBefore implements Store.
func (s *InMemory) AwayBefore(_ context.Context, workspaceID string, from, to time.Time) (sum time.Duration, _ error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, b := range s.items {
		if b.WorkspaceID == workspaceID && b.FinishedAt != nil && b.FinishedAt.After(from) && !b.FinishedAt.After(to) && b.Hold != nil && b.Hold.AwaySeconds != nil && b.Hold.End != builds.EndOwn {
			sum += time.Duration(*b.Hold.AwaySeconds) * time.Second
		}
	}
	return sum, nil
}

// PhoneHolds implements Store.
func (s *InMemory) PhoneHolds(_ context.Context, workspaceID string, since time.Time) (map[string]*builds.Hold, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string]*builds.Hold{}
	for id, b := range s.items {
		if b.WorkspaceID == workspaceID && b.OpensPhone() && !b.Hold.Open && b.Hold.CountsUntil != nil && b.Hold.CountsUntil.After(since) {
			out[id] = clone(b).Hold
		}
	}
	return out, nil
}

// CountOpen implements Store.
func (s *InMemory) CountOpen(_ context.Context, workspaceID string) (n int, _ error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, b := range s.items {
		if b.WorkspaceID == workspaceID && !b.Status.Terminal() && b.Returns() {
			n++
		}
	}
	return n, nil
}

// Get implements Store.
func (s *InMemory) Get(_ context.Context, workspaceID, id string) (*builds.Build, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.items[id]
	if !ok || b.WorkspaceID != workspaceID {
		return nil, ErrNotFound
	}
	return clone(b), nil
}

// GetByIDInternal implements Store.
func (s *InMemory) GetByIDInternal(_ context.Context, id string) (*builds.Build, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.items[id]
	if !ok {
		return nil, ErrNotFound
	}
	return clone(b), nil
}

// Update implements Store.
func (s *InMemory) Update(_ context.Context, id string, mutator func(*builds.Build) error) (*builds.Build, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.items[id]
	if !ok {
		return nil, ErrNotFound
	}
	next := clone(b)
	if err := mutator(next); err != nil {
		return nil, err
	}
	s.items[id] = next
	if next.Status.Terminal() {
		delete(s.secrets, id)
	}
	if neverOrdered(b.Status, next.Status) {
		s.freeKey(id)
	}
	return clone(next), nil
}

// neverOrdered says that an order ended before its credit was reserved: its Idempotency-Key
// may order anew.
func neverOrdered(before, after builds.Status) bool {
	return before == builds.StatusAwaitingCredit && after == builds.StatusRejected
}

// List implements Store.
func (s *InMemory) List(_ context.Context, workspaceID string, status builds.Status, limit int) ([]*builds.Build, error) {
	return s.list(workspaceID, status, limit, func(b *builds.Build) bool { return b.Source != builds.SourceDevice }), nil
}

// ListForKeys implements Store.
func (s *InMemory) ListForKeys(_ context.Context, workspaceID string, status builds.Status, limit int) ([]*builds.Build, error) {
	return s.list(workspaceID, status, limit, func(b *builds.Build) bool { return b.Source != builds.SourceDevice && !b.OpensPhone() }), nil
}

func (s *InMemory) list(workspaceID string, status builds.Status, limit int, want func(*builds.Build) bool) []*builds.Build {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*builds.Build, 0)
	for _, b := range s.items {
		if workspaceID != "" && b.WorkspaceID != workspaceID {
			continue
		}
		if status != "" && b.Status != status || !want(b) {
			continue
		}
		out = append(out, forList(b))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].SubmittedAt.After(out[j].SubmittedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// ListReturned implements Store.
func (s *InMemory) ListReturned(_ context.Context, workspaceID string, limit int) ([]*builds.Build, error) {
	return s.list(workspaceID, builds.StatusSucceeded, limit, func(b *builds.Build) bool {
		return b.DemoID == "" && len(b.Artifacts) > 0 && !b.Purging && b.PurgedAt == nil
	}), nil
}

// ListOrdered implements Store.
func (s *InMemory) ListOrdered(_ context.Context, workspaceID string, limit int) ([]*builds.Build, error) {
	return s.list(workspaceID, "", limit, func(b *builds.Build) bool { return b.DemoID == "" && b.Source != builds.SourceDevice }), nil
}

// Holds implements Store.
func (s *InMemory) Holds(_ context.Context, workspaceID string, ids []string) (map[string]*builds.Hold, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]*builds.Hold)
	for _, id := range ids {
		if b := s.items[id]; b != nil && b.WorkspaceID == workspaceID && b.Hold != nil {
			out[id] = clone(b).Hold
		}
	}
	return out, nil
}

// ListRunningOn implements Store.
func (s *InMemory) ListRunningOn(_ context.Context, providerIDs []string) ([]*builds.Build, error) {
	return s.list("", builds.StatusRunning, 0, func(b *builds.Build) bool { return slices.Contains(providerIDs, b.ProviderID) }), nil
}

// ListLiveOf implements Store.
func (s *InMemory) ListLiveOf(_ context.Context, person string) ([]*builds.Build, error) {
	return s.list("", "", 0, func(b *builds.Build) bool {
		return b.SubmittedByUserID == person && !b.Status.Terminal() && b.DemoID == ""
	}), nil
}

// ListOpen implements Store — every build across all workspaces the reaper has
// work with, oldest-first so it handles the longest-stuck rows first.
func (s *InMemory) ListOpen(_ context.Context) ([]*builds.Build, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*builds.Build, 0)
	for _, b := range s.items {
		if b.Status.Terminal() && b.SettleDue == nil && !b.WithdrawDue && b.SourceKey == "" && !b.HoldsCredit() {
			continue
		}
		out = append(out, forList(b))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].SubmittedAt.Before(out[j].SubmittedAt)
	})
	return out, nil
}

// ListExpired implements Store.
func (s *InMemory) ListExpired(_ context.Context, before time.Time, limit int) ([]*builds.Build, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*builds.Build
	for _, b := range s.items {
		kept := b.KeepUntil != nil && b.KeepUntil.After(s.now())
		due := b.OwnerGone || !kept && b.FinishedAt != nil && b.FinishedAt.Before(before)
		if b.Status.Terminal() && b.PurgedAt == nil && !b.HoldsCredit() && due && len(out) < limit {
			out = append(out, forList(b))
		}
	}
	return out, nil
}

// Close implements Store.
func (s *InMemory) Close(_ context.Context, workspaceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed[strings.ToLower(workspaceID)] = true
	maps.DeleteFunc(s.orders, func(k orderKey, _ order) bool { return k.workspaceID == workspaceID })
	return nil
}

// Closed implements Store.
func (s *InMemory) Closed(_ context.Context, workspaceID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.closed[strings.ToLower(workspaceID)], nil
}

// ListUnclosed implements Store.
func (s *InMemory) ListUnclosed(_ context.Context, workspaceID string, limit int) ([]*builds.Build, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*builds.Build
	for _, b := range s.items {
		if b.WorkspaceID == workspaceID && !b.OwnerGone && len(out) < limit {
			out = append(out, forList(b))
		}
	}
	return out, nil
}

// Secrets implements Store.
func (s *InMemory) Secrets(_ context.Context, id string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.secrets[id], nil
}

// AppendLogs implements Store.
func (s *InMemory) AppendLogs(_ context.Context, id string, lines []builds.LogLine) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := s.logSize[id]
	for _, l := range lines {
		if !l.Fit(&total) {
			break
		}
		l.Seq = uint64(len(s.logs[id])) + 1
		s.logs[id] = append(s.logs[id], l)
	}
	s.logSize[id] = total
	return uint64(len(s.logs[id])), nil
}

// Logs implements Store.
func (s *InMemory) Logs(_ context.Context, id string, after uint64) ([]builds.LogLine, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	all := s.logs[id]
	if after >= uint64(len(all)) {
		return nil, nil
	}
	all = all[after:]
	n, bytes := 0, int64(0)
	for n < min(builds.LogPage, len(all)) {
		if bytes += all[n].Cost(); n > 0 && bytes > builds.LogPageBytes {
			break
		}
		n++
	}
	return slices.Clone(all[:n]), nil
}

// LogTail implements Store.
func (s *InMemory) LogTail(_ context.Context, id string, n int) ([]builds.LogLine, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	all := s.logs[id]
	from, after := len(all), int64(0)
	for from > max(0, len(all)-n) && after < builds.LogTailBytes {
		from--
		after += all[from].Cost()
	}
	return slices.Clone(all[from:]), nil
}

// DeleteLogs implements Store.
func (s *InMemory) DeleteLogs(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.logs, id)
	delete(s.logSize, id)
	return nil
}

// Reserve implements Store.
func (s *InMemory) Reserve(_ context.Context, f builds.StoredFile, may func(builds.Usage) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	with := s.usage(f.WorkspaceID, f)
	with.Add(f)
	if err := may(with); err != nil {
		return err
	}
	s.files[f.Key] = storedFile{f, s.now()}
	return nil
}

func (s *InMemory) usage(workspaceID string, except builds.StoredFile) (u builds.Usage) {
	type file struct{ build, place string }
	largest := map[file]builds.StoredFile{}
	for _, f := range s.files {
		if at := (file{f.BuildID, f.Place}); f.Bytes > largest[at].Bytes {
			largest[at] = f.StoredFile
		}
	}
	delete(largest, file{except.BuildID, except.Place})
	for _, f := range largest {
		if f.WorkspaceID == workspaceID {
			u.Add(f)
			continue
		}
		var others builds.Usage
		others.Add(f)
		u.All, u.AllApps = u.All+others.All, u.AllApps+others.AllApps
	}
	return u
}

// Touch implements Store.
func (s *InMemory) Touch(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.files[key]; ok {
		f.at = s.now()
		s.files[key] = f
	}
	return nil
}

// Release implements Store.
func (s *InMemory) Release(_ context.Context, prefix string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.files, func(key string, _ storedFile) bool { return strings.HasPrefix(key, prefix) })
	return nil
}

// Usage implements Store.
func (s *InMemory) Usage(_ context.Context, workspaceID string) (builds.Usage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.usage(workspaceID, builds.StoredFile{}), nil
}

// Unclaimed implements Store.
func (s *InMemory) Unclaimed(_ context.Context, before time.Time, limit int) (keys []string, _ error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for key, f := range s.files {
		b := s.items[f.BuildID]
		claimed := b != nil && (b.SourceKey == key ||
			slices.ContainsFunc(slices.Concat(b.Artifacts, b.ArtifactsOnFailure), func(a builds.Artifact) bool { return a.Key == key }))
		if !claimed && f.at.Before(before) && len(keys) < limit {
			keys = append(keys, key)
		}
	}
	return keys, nil
}
