package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

var bg = context.Background()

func TestConsiderAsksOnceThroughBothChannels(t *testing.T) {
	s, h := newService(t, nil)
	o := s.Consider(bg, failed503())
	if o == nil || o.State != OfferPending {
		t.Fatalf("offer: %+v", o)
	}
	if len(h.raised) != 1 || len(h.notified) != 1 {
		t.Fatalf("card %d, notification %d; want one each", len(h.raised), len(h.notified))
	}
	n := h.notified[0]
	if n.UI != "handoff" || n.MachineID != "m1" || n.SessionID != "s1" || len(n.Actions) != 1 || n.Actions[0].ID != "take:"+o.ID {
		t.Fatalf("notification: %+v", n)
	}
	rq := h.raised[0]
	if len(rq.Options) != 2 || rq.Options[0].ID != optTakeover || rq.Recommend != optTakeover || rq.Reversible == nil || !*rq.Reversible ||
		rq.AllowDefault == nil || *rq.AllowDefault || rq.Ref == "" || rq.WhyOwner == "" {
		t.Fatalf("card: %+v", rq)
	}
	// Anything that wakes us again for the same round, from events or the scan, asks nothing more.
	for i := 0; i < 5; i++ {
		if s.Consider(bg, failed503()) != nil {
			t.Fatal("offered the same round again")
		}
	}
	if len(h.raised) != 1 || len(h.notified) != 1 {
		t.Fatal("the same round raised more cards or notifications")
	}
}

func TestConsiderConcurrentEventsAskOnce(t *testing.T) {
	s, h := newService(t, nil)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); s.OnAgentChanged(bg, "m1", "s1") }()
	}
	wg.Wait()
	if len(h.notified) != 1 || len(h.raised) != 1 {
		t.Fatalf("%d notifications, %d cards", len(h.notified), len(h.raised))
	}
}

func TestConsiderChannelsAndSwitches(t *testing.T) {
	s, h := newService(t, func(c *Config) { c.ConfirmChannel = ChannelNotify })
	s.Consider(bg, failed503())
	if len(h.raised) != 0 || len(h.notified) != 1 {
		t.Fatalf("notify only: %d cards, %d notifications", len(h.raised), len(h.notified))
	}
	s, h = newService(t, func(c *Config) { c.ConfirmChannel = ChannelDecision })
	s.Consider(bg, failed503())
	if len(h.raised) != 1 || len(h.notified) != 0 {
		t.Fatalf("card only: %d cards, %d notifications", len(h.raised), len(h.notified))
	}
	off := false
	s, h = newService(t, func(c *Config) { c.RemindEnabled = &off })
	s.OnAgentChanged(bg, "m1", "s1")
	s.Scan(bg)
	if len(h.raised)+len(h.notified) != 0 || len(s.store.Offers(OfferPending)) != 0 {
		t.Fatal("reminders off must ask nothing")
	}
}

func TestConsiderIgnoresOldFailuresAndHealthySessions(t *testing.T) {
	s, h := newService(t, nil)
	old := failed503()
	old.UpdatedAt = t0.Add(-24 * time.Hour)
	healthy := failed503()
	healthy.SessionID, healthy.TurnError = "s2", ""
	h.sessions = []Session{old, healthy}
	s.Scan(bg)
	if len(h.notified) != 0 {
		t.Fatal("asked about an old failure or a healthy session")
	}
}

func TestCooldownBetweenRounds(t *testing.T) {
	s, h := newService(t, nil)
	now := t0
	s.now = func() time.Time { return now }
	s.Consider(bg, failed503())
	second := failed503()
	second.TurnError = "API Error: 503 again, another round"
	now = t0.Add(5 * time.Minute)
	second.UpdatedAt = now
	if s.Consider(bg, second) != nil || len(h.notified) != 1 {
		t.Fatal("a second round inside the cool-down must be held back")
	}
	now = t0.Add(40 * time.Minute)
	second.UpdatedAt = now
	if s.Consider(bg, second) == nil || len(h.notified) != 2 {
		t.Fatal("after the cool-down a new round is offered")
	}
}

func TestTakeoverStartsCleanSessionOnSameLauncher(t *testing.T) {
	s, h := newService(t, nil)
	o := s.Consider(bg, failed503())
	rec, err := s.Takeover(bg, TakeoverRequest{OfferID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.created) != 1 {
		t.Fatalf("%d sessions created", len(h.created))
	}
	c := h.created[0]
	if c.MachineID != "m1" || c.Cwd != "/work/parser" || c.Launcher != "claude-a" || c.PermissionMode != "acceptEdits" {
		t.Fatalf("new session: %+v", c)
	}
	for _, want := range []string{"fix the parser", "/home/u/.claude/projects/x/old.jsonl", "s1", "503"} {
		if !strings.Contains(c.Prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if !strings.HasPrefix(h.createKeys[0], "handoff-") {
		t.Errorf("receipt key %q", h.createKeys[0])
	}
	if rec.NewSession == "" || rec.Launcher != "claude-a" || rec.Manual || rec.Error != "" {
		t.Fatalf("record: %+v", rec)
	}
	if got, _ := s.store.Offer(o.ID); got.State != OfferTaken {
		t.Fatalf("offer state %s", got.State)
	}
	if len(h.withdrawn) != 1 {
		t.Fatal("the card is withdrawn once the notification (or page) did the handoff")
	}
	if recs := s.store.Records(); len(recs) != 1 || recs[0].NewSession != rec.NewSession {
		t.Fatalf("history: %+v", recs)
	}
}

// The card, the notification button and the page may all answer; only the first starts a session.
func TestTakeoverRunsOnce(t *testing.T) {
	s, h := newService(t, nil)
	o := s.Consider(bg, failed503())
	var wg sync.WaitGroup
	var mu sync.Mutex
	handled, started := 0, 0
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Takeover(bg, TakeoverRequest{OfferID: o.ID})
			mu.Lock()
			defer mu.Unlock()
			if errors.Is(err, errOfferHandled) {
				handled++
			} else if err == nil {
				started++
			}
		}()
	}
	wg.Wait()
	if started != 1 || handled != 5 || len(h.created) != 1 {
		t.Fatalf("started %d, refused %d, created %d", started, handled, len(h.created))
	}
}

func TestTakeoverWithAnotherLauncher(t *testing.T) {
	s, h := newService(t, nil)
	rec, err := s.Takeover(bg, TakeoverRequest{MachineID: "m1", SessionID: "s1", Launcher: "claude-b"})
	if err != nil {
		t.Fatal(err)
	}
	if h.created[0].Launcher != "claude-b" || rec.Launcher != "claude-b" || !rec.Manual {
		t.Fatalf("%+v %+v", h.created[0], rec)
	}
}

func TestManualTakeoverOfRunningSession(t *testing.T) {
	s, h := newService(t, nil)
	run := failed503()
	run.Status, run.TurnError = "working", ""
	h.sessions = []Session{run}
	rec, err := s.Takeover(bg, TakeoverRequest{MachineID: "m1", SessionID: "s1"})
	if err != nil || len(h.created) != 1 {
		t.Fatalf("%v, created %d", err, len(h.created))
	}
	if rec.Reason.Kind != ReasonManual || !strings.Contains(h.created[0].Prompt, "手动接管") {
		t.Fatalf("reason %+v", rec.Reason)
	}
	// Two manual taps are two sessions (there is no offer to claim), under different receipt keys.
	s.now = func() time.Time { return t0.Add(time.Second) }
	if _, err := s.Takeover(bg, TakeoverRequest{MachineID: "m1", SessionID: "s1"}); err != nil || h.createKeys[0] == h.createKeys[1] {
		t.Fatalf("%v %v", err, h.createKeys)
	}
}

func TestTakeoverRefusals(t *testing.T) {
	s, h := newService(t, nil)
	if _, err := s.Takeover(bg, TakeoverRequest{MachineID: "m1", SessionID: "gone"}); err == nil {
		t.Error("an unlisted session")
	}
	cx := failed503()
	cx.Agent = "codex"
	h.sessions = []Session{cx}
	if _, err := s.Takeover(bg, TakeoverRequest{MachineID: "m1", SessionID: "s1"}); err == nil {
		t.Error("a Codex session")
	}
	if _, err := s.Takeover(bg, TakeoverRequest{OfferID: "nope"}); !errors.Is(err, errNoOffer) {
		t.Errorf("unknown offer: %v", err)
	}
	if len(h.created) != 0 {
		t.Fatal("a refused handoff started a session")
	}
}

func TestFailedTakeoverCanBeRetried(t *testing.T) {
	s, h := newService(t, nil)
	o := s.Consider(bg, failed503())
	h.createErr = errors.New("409 launcher_missing")
	if _, err := s.Takeover(bg, TakeoverRequest{OfferID: o.ID, Launcher: "nope"}); err == nil {
		t.Fatal("want the hub's refusal")
	}
	if got, _ := s.store.Offer(o.ID); got.State != OfferPending {
		t.Fatalf("offer is %s after a failure; it must stay answerable", got.State)
	}
	recs := s.store.Records()
	if len(recs) != 1 || !strings.Contains(recs[0].Error, "launcher_missing") {
		t.Fatalf("history: %+v", recs)
	}
	if len(h.withdrawn) != 0 {
		t.Fatal("the card must stay while the offer is open")
	}
	h.createErr = nil
	if _, err := s.Takeover(bg, TakeoverRequest{OfferID: o.ID}); err != nil || len(h.created) != 1 {
		t.Fatalf("retry: %v", err)
	}
}

func cardOf(t *testing.T, s *Service, o *Offer) string {
	t.Helper()
	got, _ := s.store.Offer(o.ID)
	if got.DecisionID == "" {
		t.Fatal("no card id kept")
	}
	return got.DecisionID
}

func TestPollDecisions(t *testing.T) {
	s, h := newService(t, nil)
	o := s.Consider(bg, failed503())
	s.PollDecisions(bg)
	if len(h.created) != 0 {
		t.Fatal("a pending card must do nothing")
	}
	h.answer(cardOf(t, s, o), optTakeover)
	s.PollDecisions(bg)
	s.PollDecisions(bg)
	if len(h.created) != 1 {
		t.Fatalf("%d sessions after the owner said yes", len(h.created))
	}
	if got, _ := s.store.Offer(o.ID); got.State != OfferTaken {
		t.Fatalf("state %s", got.State)
	}

	s, h = newService(t, nil)
	o = s.Consider(bg, failed503())
	h.answer(cardOf(t, s, o), optIgnore)
	s.PollDecisions(bg)
	if got, _ := s.store.Offer(o.ID); got.State != OfferDismissed || len(h.created) != 0 {
		t.Fatalf("ignore: %s, created %d", got.State, len(h.created))
	}
}

func TestDismissWithdrawsCard(t *testing.T) {
	s, h := newService(t, nil)
	o := s.Consider(bg, failed503())
	if err := s.Dismiss(bg, o.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.store.Offer(o.ID); got.State != OfferDismissed || len(h.withdrawn) != 1 {
		t.Fatalf("%s, withdrawn %v", got.State, h.withdrawn)
	}
	if err := s.Dismiss(bg, o.ID); !errors.Is(err, errOfferHandled) {
		t.Fatalf("second dismiss: %v", err)
	}
}

func TestOnAgentChangedReadsTheNamedChat(t *testing.T) {
	s, h := newService(t, nil)
	s.OnAgentChanged(bg, "m1", "other")
	s.OnAgentChanged(bg, "", "s1")
	if len(h.notified) != 0 {
		t.Fatal("an event for another chat must not offer s1")
	}
	s.OnAgentChanged(bg, "m1", "s1")
	if len(h.notified) != 1 {
		t.Fatal("agent.changed of the failed chat must offer a handoff")
	}
	h.listErr = errors.New("hub down")
	s.OnAgentChanged(bg, "m1", "s1") // must not panic
}
