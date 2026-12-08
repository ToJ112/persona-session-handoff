package main

import (
	"context"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func newPage(t *testing.T) (*Page, *Service, *fakeHub) {
	s, h := newService(t, nil)
	h.launchers = []Launcher{{Name: "claude-a"}, {Name: "claude-b", DisplayName: "Claude B"}, {Name: "codex-x", Agent: "codex"}, {Name: "hid", Hidden: true}}
	return &Page{svc: s}, s, h
}

func req(action string, values map[string]string, locale string) *ext.UIRequest {
	r := &ext.UIRequest{}
	r.Action, r.Values, r.Locale, r.UIVersion = action, values, locale, 3
	return r
}

func flatten(v *wire.View) []wire.Component {
	var out []wire.Component
	for _, s := range v.Sections {
		out = append(out, s.Items...)
	}
	return out
}

func TestRenderListsPendingSessionsLaunchersAndHistory(t *testing.T) {
	p, s, h := newPage(t)
	h.sessions = append(h.sessions,
		Session{MachineID: "m1", SessionID: "s2", Title: "Running one", Status: "working", Launcher: "claude-a", UpdatedAt: t0},
		Session{MachineID: "m1", SessionID: "s3", Title: "A Codex chat", Agent: "codex"})
	s.Consider(bg, failed503())
	if _, err := s.Takeover(bg, TakeoverRequest{MachineID: "m1", SessionID: "s2"}); err != nil {
		t.Fatal(err)
	}
	v, err := p.Render(bg, req("", nil, "en"))
	if err != nil {
		t.Fatal(err)
	}
	if v.Title != "Session handoff" || len(v.Sections) != 4 {
		t.Fatalf("view: %q, %d sections", v.Title, len(v.Sections))
	}
	var take, dismiss, launcher *wire.Component
	titles := map[string]bool{}
	for _, c := range flatten(v) {
		c := c
		titles[c.Title] = true
		switch {
		case c.Action != nil && strings.HasPrefix(c.Action.ID, "take:"):
			take = &c
		case c.Action != nil && strings.HasPrefix(c.Action.ID, "dismiss:"):
			dismiss = &c
		case c.Type == wire.ComponentField:
			launcher = &c
		}
	}
	if take == nil || !take.Action.Submit || take.Action.Confirm == "" || dismiss == nil {
		t.Fatalf("pending offer buttons: %+v %+v", take, dismiss)
	}
	if launcher == nil || launcher.Name != "launcher" || launcher.Kind != wire.FieldKindChoice {
		t.Fatalf("launcher picker: %+v", launcher)
	}
	var vals []string
	for _, c := range launcher.Choices {
		vals = append(vals, c.Value)
	}
	if strings.Join(vals, ",") != "_origin,claude-a,claude-b" {
		t.Errorf("choices %v: want the original plus Claude Code launchers, no codex, no hidden", vals)
	}
	if !titles["Running one"] || titles["A Codex chat"] {
		t.Errorf("session rows: %v", titles)
	}
	rows := v.Sections[2].Items
	if rows[0].Badge == nil || rows[0].Badge.Text != "503 / overload" {
		t.Errorf("failed sessions come first with a badge: %+v", rows[0])
	}
	if hist := v.Sections[3].Items; len(hist) != 1 || hist[0].Action == nil || !strings.HasPrefix(hist[0].Action.Open, "persona://session/m1/new-") {
		t.Errorf("history: %+v", hist)
	}
}

func TestRenderEmptyAndHubError(t *testing.T) {
	p, _, h := newPage(t)
	h.sessions = nil
	v, err := p.Render(bg, req("", nil, "zh-Hans"))
	if err != nil {
		t.Fatal(err)
	}
	if v.Title != "会话交接" || v.Sections[0].Items[0].Type != wire.ComponentEmpty || v.Sections[0].Items[0].Title != "没有待确认的交接" {
		t.Errorf("%+v", v.Sections[0])
	}
	h.listErr = errNoHub
	v, err = p.Render(bg, req("", nil, "ja"))
	if err != nil || !strings.Contains(flatten(v)[1].Text, "hub") {
		t.Errorf("a hub error is drawn, not returned: %v %+v", err, v)
	}
}

func TestActionTakeFromNotificationButton(t *testing.T) {
	p, s, h := newPage(t)
	o := s.Consider(bg, failed503())
	// The notification button calls ui.action with the id and no page values.
	res, err := p.Action(bg, req(h.notified[0].Actions[0].ID, nil, "en"))
	if err != nil || !strings.HasPrefix(res.Toast, "New session started") {
		t.Fatalf("%v %+v", err, res)
	}
	if len(h.created) != 1 || h.created[0].Launcher != "claude-a" {
		t.Fatalf("created %+v", h.created)
	}
	// A second tap (the card, a second device) is told it is done, not an error.
	res, err = p.Action(bg, req("take:"+o.ID, nil, "en"))
	if err != nil || res.Toast != "Already handled" || len(h.created) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestActionTakeWithChosenLauncher(t *testing.T) {
	p, s, h := newPage(t)
	o := s.Consider(bg, failed503())
	if _, err := p.Action(bg, req("take:"+o.ID, map[string]string{"launcher": "claude-b"}, "zh")); err != nil {
		t.Fatal(err)
	}
	if h.created[0].Launcher != "claude-b" {
		t.Fatalf("launcher %q", h.created[0].Launcher)
	}
}

func TestActionHandOffAnySessionKeepsOriginalByDefault(t *testing.T) {
	p, _, h := newPage(t)
	if _, err := p.Action(bg, req("hand:m1|s1", map[string]string{"launcher": "_origin"}, "en")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Action(bg, req("hand:m1|s1", map[string]string{"launcher": "claude-b"}, "en")); err != nil {
		t.Fatal(err)
	}
	if len(h.created) != 2 || h.created[0].Launcher != "claude-a" || h.created[1].Launcher != "claude-b" {
		t.Fatalf("%+v", h.created)
	}
}

func TestActionDismissAndErrors(t *testing.T) {
	p, s, h := newPage(t)
	o := s.Consider(bg, failed503())
	if res, err := p.Action(bg, req("dismiss:"+o.ID, nil, "en")); err != nil || res.Toast != "Dismissed" {
		t.Fatalf("%v %+v", err, res)
	}
	if res, _ := p.Action(bg, req("dismiss:"+o.ID, nil, "en")); res.Toast != "Already handled" {
		t.Fatalf("%+v", res)
	}
	for _, bad := range []string{"", "drop", "hand:", "hand:m1", "hand:|s", "nonsense:1"} {
		_, err := p.Action(bg, req(bad, nil, "ja"))
		if ee, ok := err.(*ext.Error); !ok || ee.Code != "invalid" || ee.Message == "" {
			t.Errorf("%q: %v", bad, err)
		}
	}
	h.createErr = context.DeadlineExceeded
	_, err := p.Action(bg, req("hand:m1|s1", nil, "en"))
	if ee, ok := err.(*ext.Error); !ok || ee.Code != "failed" || !strings.Contains(ee.Message, "start the new session") {
		t.Fatalf("a refused start is shown to the user: %v", err)
	}
}

func TestEveryTextIsTranslated(t *testing.T) {
	for i := Text(0); i < textCount; i++ {
		for _, l := range []Lang{LangEN, LangZhHans, LangJA} {
			if i.In(l) == "" {
				t.Errorf("text %d has no words in language %d", i, l)
			}
		}
	}
	for locale, want := range map[string]Lang{"": LangEN, "en-US": LangEN, "zh-Hans": LangZhHans, "zh-TW": LangZhHans, "ja-JP": LangJA, "fr": LangEN} {
		if langOf(locale) != want {
			t.Errorf("locale %q", locale)
		}
	}
}
