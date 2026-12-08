package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
)

var t0 = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

// fakeHub is the hub's HTTP API in memory.
type fakeHub struct {
	mu         sync.Mutex
	sessions   []Session
	items      []Item
	path       string
	launchers  []Launcher
	created    []NewSession
	createKeys []string
	createErr  error
	notified   []ext.NotifyRequest
	raised     []ext.RaiseDecisionRequest
	decisions  map[string]*ext.OutsideDecision
	withdrawn  []string
	listErr    error
}

func newFakeHub() *fakeHub {
	return &fakeHub{decisions: map[string]*ext.OutsideDecision{}, path: "/home/u/.claude/projects/x/old.jsonl"}
}

func (f *fakeHub) Sessions(context.Context, string) ([]Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Session(nil), f.sessions...), f.listErr
}
func (f *fakeHub) TranscriptPath(context.Context, string, string) (string, error) { return f.path, nil }
func (f *fakeHub) Items(_ context.Context, _, _ string, turns int) ([]Item, error) {
	return f.items, nil
}
func (f *fakeHub) Launchers(context.Context) ([]Launcher, error) { return f.launchers, nil }
func (f *fakeHub) CreateSession(_ context.Context, key string, r NewSession) (Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createErr != nil {
		return Session{}, f.createErr
	}
	f.created = append(f.created, r)
	f.createKeys = append(f.createKeys, key)
	return Session{MachineID: r.MachineID, SessionID: "new-" + string(rune('0'+len(f.created)))}, nil
}
func (f *fakeHub) Notify(_ context.Context, r ext.NotifyRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notified = append(f.notified, r)
	return nil
}
func (f *fakeHub) RaiseDecision(_ context.Context, r ext.RaiseDecisionRequest) (ext.OutsideDecision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.raised = append(f.raised, r)
	d := &ext.OutsideDecision{ID: "d" + string(rune('0'+len(f.raised))), State: ext.OutsideDecisionPending}
	f.decisions[d.ID] = d
	return *d, nil
}
func (f *fakeHub) GetDecision(_ context.Context, id string) (ext.OutsideDecision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d, ok := f.decisions[id]; ok {
		return *d, nil
	}
	return ext.OutsideDecision{}, errors.New("404")
}
func (f *fakeHub) WithdrawDecision(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.withdrawn = append(f.withdrawn, id)
	return nil
}

func (f *fakeHub) answer(id, optionID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decisions[id].State = ext.OutsideDecisionAnswered
	f.decisions[id].Answer = &ext.OutsideDecisionAnswer{OptionID: optionID, Option: optionID, AnsweredBy: "owner"}
}

func failed503() Session {
	return Session{MachineID: "m1", SessionID: "s1", Title: "Fix the parser", Cwd: "/work/parser", Status: "idle",
		Launcher: "claude-a", PermissionMode: "acceptEdits", UpdatedAt: t0.Add(-time.Minute),
		TurnError: "API Error: 503 upstream service unavailable"}
}

func newService(t *testing.T, mutate func(*Config)) (*Service, *fakeHub) {
	t.Helper()
	h := newFakeHub()
	h.sessions = []Session{failed503()}
	h.items = []Item{
		{Role: "user", Kind: "text", Text: "fix the parser"},
		{Role: "assistant", Kind: "text", Text: "working on it"},
	}
	cfg := Config{}.Normalize()
	if mutate != nil {
		mutate(&cfg)
	}
	return &Service{hub: h, store: OpenStore(t.TempDir()), cfg: func() Config { return cfg }, now: func() time.Time { return t0 }}, h
}
