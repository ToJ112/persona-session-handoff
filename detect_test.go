package main

import (
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	reset := t0.Add(time.Hour)
	for _, c := range []struct {
		name string
		mut  func(*Session)
		want string // "" = not offered
	}{
		{"503 text", func(s *Session) {}, ReasonUpstream},
		{"overloaded", func(s *Session) { s.TurnError = "API Error: overloaded_error" }, ReasonUpstream},
		{"529", func(s *Session) { s.TurnError = "API Error: 529" }, ReasonUpstream},
		{"no available account", func(s *Session) { s.TurnError = "no available account in the pool" }, ReasonUpstream},
		{"code upstream_unavailable", func(s *Session) { s.TurnError = "x"; s.TurnErrorCode = "upstream_unavailable" }, ReasonUpstream},
		{"usage_limit kind", func(s *Session) {
			s.TurnError = "5-hour limit reached"
			s.TurnErrorKind = "usage_limit"
			s.TurnErrorResetsAt = &reset
		}, ReasonQuota},
		{"rate_limited code", func(s *Session) { s.TurnError = "x"; s.TurnErrorCode = "rate_limited" }, ReasonQuota},
		{"429 text", func(s *Session) { s.TurnError = "429 Too Many Requests" }, ReasonQuota},
		{"quota text", func(s *Session) { s.TurnError = "quota exceeded, cooling down" }, ReasonQuota},
		{"stop cause usage_limit", func(s *Session) {
			s.TurnError = ""
			s.Capabilities = &struct {
				StopCause string `json:"stop_cause"`
			}{"usage_limit"}
		}, ReasonQuota},
		{"healthy", func(s *Session) { s.TurnError = "" }, ""},
		{"unrelated error", func(s *Session) { s.TurnError = "Connection lost mid-response" }, ""},
		{"not logged in", func(s *Session) { s.TurnErrorCode = "not_logged_in" }, ""},
		{"auth failed mentions 503", func(s *Session) { s.TurnErrorCode = "auth_failed" }, ""},
		{"still working", func(s *Session) { s.Status = "working" }, ""},
		{"codex", func(s *Session) { s.Agent = "codex" }, ""},
		{"subagent", func(s *Session) { s.IsSubagent = true }, ""},
		{"assistant chat", func(s *Session) { s.Assistant = true }, ""},
		{"archived", func(s *Session) { s.Archived = true }, ""},
		{"explicit claude agent", func(s *Session) { s.Agent = "claude" }, ReasonUpstream},
	} {
		s := failed503()
		c.mut(&s)
		r, ok := Classify(s)
		if c.want == "" {
			if ok {
				t.Errorf("%s: offered as %+v", c.name, r)
			}
			continue
		}
		if !ok || r.Kind != c.want || r.Key == "" {
			t.Errorf("%s: got %+v ok=%v, want %s", c.name, r, ok, c.want)
		}
	}
}

func TestReasonKeyIsStablePerRound(t *testing.T) {
	a, _ := Classify(failed503())
	b, _ := Classify(failed503())
	if a.Key != b.Key {
		t.Fatal("the same failure must give the same key")
	}
	other := failed503()
	other.TurnError = "API Error: 503 a different body"
	if c, _ := Classify(other); c.Key == a.Key {
		t.Fatal("a different error must give a new round key")
	}
	other = failed503()
	other.SessionID = "s2"
	if c, _ := Classify(other); c.Key == a.Key {
		t.Fatal("another session must not share a key")
	}
}

func TestAdmitDebounce(t *testing.T) {
	dir := t.TempDir()
	st := OpenStore(dir)
	r, _ := Classify(failed503())
	cool := 30 * time.Minute
	if !st.Admit("m1", "s1", r, t0, cool) {
		t.Fatal("the first failure must be admitted")
	}
	if st.Admit("m1", "s1", r, t0.Add(time.Second), cool) {
		t.Fatal("the same round must not be admitted twice")
	}
	if st.Admit("m1", "s1", r, t0.Add(48*time.Hour), cool) {
		t.Fatal("the same round stays admitted-once even after the cool-down")
	}
	next := r
	next.Key = "another-round"
	if st.Admit("m1", "s1", next, t0.Add(10*time.Minute), cool) {
		t.Fatal("a new round inside the cool-down must be held back")
	}
	if !st.Admit("m1", "s1", next, t0.Add(31*time.Minute), cool) {
		t.Fatal("a new round after the cool-down must be admitted")
	}
	if !st.Admit("m1", "s2", Reason{Key: "k3"}, t0, cool) {
		t.Fatal("the cool-down is per session")
	}
	// A restart keeps what was offered.
	again := OpenStore(dir)
	if again.Admit("m1", "s1", r, t0.Add(time.Hour), cool) {
		t.Fatal("a restart must not offer the same round again")
	}
}

func TestConfigNormalize(t *testing.T) {
	c := Config{RecentTurns: 500, MaxContextChars: 5, CooldownMinutes: -3, ConfirmChannel: "x", PromptLanguage: "fr"}.Normalize()
	if c.RecentTurns != 30 || c.MaxContextChars != 2000 || c.CooldownMinutes != 1 || c.ConfirmChannel != ChannelBoth || c.PromptLanguage != "zh" || !c.Remind() {
		t.Fatalf("%+v", c)
	}
	off := false
	if (Config{RemindEnabled: &off}.Normalize()).Remind() {
		t.Fatal("remind_enabled=false must stay off")
	}
	if d := (Config{}).Normalize(); d.RecentTurns != 6 || d.MaxContextChars != 12000 || d.CooldownMinutes != 30 {
		t.Fatalf("defaults: %+v", d)
	}
}
