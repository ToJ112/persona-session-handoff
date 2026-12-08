package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Offer states.
const (
	OfferPending   = "pending"
	OfferWorking   = "working"
	OfferTaken     = "taken"
	OfferDismissed = "dismissed"
)

// Offer is a handoff the user was asked to confirm.
type Offer struct {
	ID         string    `json:"id"`
	MachineID  string    `json:"machine_id"`
	SessionID  string    `json:"session_id"`
	Title      string    `json:"title"`
	Cwd        string    `json:"cwd"`
	Reason     Reason    `json:"reason"`
	DecisionID string    `json:"decision_id,omitempty"`
	State      string    `json:"state"`
	Created    time.Time `json:"created"`
}

// Record is one finished (or failed) handoff, for the page's history.
type Record struct {
	At         time.Time `json:"at"`
	MachineID  string    `json:"machine_id"`
	OldSession string    `json:"old_session"`
	NewSession string    `json:"new_session,omitempty"`
	Title      string    `json:"title"`
	Launcher   string    `json:"launcher"`
	Reason     Reason    `json:"reason"`
	Manual     bool      `json:"manual"`
	Error      string    `json:"error,omitempty"`
}

type state struct {
	Offers  map[string]*Offer    `json:"offers"`
	Seen    map[string]time.Time `json:"seen"`    // error round key -> when it was first offered
	Last    map[string]time.Time `json:"last"`    // machine/session -> its latest offer, for the cool-down
	Records []Record             `json:"records"` // newest first
}

const (
	maxRecords = 30
	keepFor    = 7 * 24 * time.Hour
)

// Store is the extension's small state file in its data directory: offers, what was already offered (so a restart
// does not ask again) and recent handoffs.
type Store struct {
	mu   sync.Mutex
	path string
	st   state
}

// OpenStore reads dir/state.json; a missing or unreadable file starts empty. An empty dir keeps the state in memory.
func OpenStore(dir string) *Store {
	s := &Store{st: state{Offers: map[string]*Offer{}, Seen: map[string]time.Time{}, Last: map[string]time.Time{}}}
	if dir == "" {
		return s
	}
	s.path = filepath.Join(dir, "state.json")
	if b, err := os.ReadFile(s.path); err == nil {
		var st state
		if json.Unmarshal(b, &st) == nil {
			s.st = st
		}
	}
	if s.st.Offers == nil {
		s.st.Offers = map[string]*Offer{}
	}
	if s.st.Seen == nil {
		s.st.Seen = map[string]time.Time{}
	}
	if s.st.Last == nil {
		s.st.Last = map[string]time.Time{}
	}
	return s
}

func (s *Store) saveLocked() {
	if s.path == "" {
		return
	}
	b, err := json.MarshalIndent(s.st, "", " ")
	if err != nil {
		return
	}
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, s.path)
	}
}

func (s *Store) pruneLocked(now time.Time) {
	for k, t := range s.st.Seen {
		if now.Sub(t) > keepFor {
			delete(s.st.Seen, k)
		}
	}
	for k, t := range s.st.Last {
		if now.Sub(t) > keepFor {
			delete(s.st.Last, k)
		}
	}
	for k, o := range s.st.Offers {
		if o.State != OfferPending && o.State != OfferWorking && now.Sub(o.Created) > keepFor {
			delete(s.st.Offers, k)
		}
	}
}

func sessionKey(mid, sid string) string { return mid + "/" + sid }

// Admit is the debounce: it says whether the error round r of this session may be offered now, and if so records it
// in the same step, so two events for one failure cannot both pass. A round is offered once, ever; a session is
// offered again (for a different round) only after the cool-down.
func (s *Store) Admit(mid, sid string, r Reason, now time.Time, cooldown time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.Seen[r.Key]; ok {
		return false
	}
	if t, ok := s.st.Last[sessionKey(mid, sid)]; ok && now.Sub(t) < cooldown {
		return false
	}
	s.st.Seen[r.Key] = now
	s.st.Last[sessionKey(mid, sid)] = now
	s.pruneLocked(now)
	s.saveLocked()
	return true
}

// PutOffer stores a new offer.
func (s *Store) PutOffer(o Offer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.Offers[o.ID] = &o
	s.saveLocked()
}

// Offer is a copy of the offer id.
func (s *Store) Offer(id string) (Offer, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o, ok := s.st.Offers[id]; ok {
		return *o, true
	}
	return Offer{}, false
}

var errNoOffer = errors.New("no such offer")
var errOfferHandled = errors.New("offer already handled")

// Claim moves a pending offer to working; the second of two answers (the card and the notification button) gets
// errOfferHandled.
func (s *Store) Claim(id string) (Offer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.st.Offers[id]
	if !ok {
		return Offer{}, errNoOffer
	}
	if o.State != OfferPending {
		return *o, errOfferHandled
	}
	o.State = OfferWorking
	s.saveLocked()
	return *o, nil
}

// SetOffer sets an offer's state (and decision id when given).
func (s *Store) SetOffer(id, st string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o, ok := s.st.Offers[id]; ok {
		o.State = st
		s.saveLocked()
	}
}

// SetDecision remembers the card raised for an offer.
func (s *Store) SetDecision(id, decisionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o, ok := s.st.Offers[id]; ok {
		o.DecisionID = decisionID
		s.saveLocked()
	}
}

// Offers returns the offers in a state, newest first.
func (s *Store) Offers(states ...string) []Offer {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Offer
	for _, o := range s.st.Offers {
		for _, st := range states {
			if o.State == st {
				out = append(out, *o)
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// AddRecord puts r first in the history.
func (s *Store) AddRecord(r Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.Records = append([]Record{r}, s.st.Records...)
	if len(s.st.Records) > maxRecords {
		s.st.Records = s.st.Records[:maxRecords]
	}
	s.saveLocked()
}

// Records returns the history, newest first.
func (s *Store) Records() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Record(nil), s.st.Records...)
}
