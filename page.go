package main

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// The page's actions: a closed set of prefixes, the offer id or "machine|session" after the colon.
const (
	actionDismiss  = "dismiss:"
	actionHand     = "hand:"   // a session picked from the list
	originLauncher = "_origin" // the picker's value for "the session's own launcher"
	maxListed      = 40
)

// Page is the nav_page: pending offers, a manual list of Claude sessions, and recent handoffs.
type Page struct{ svc *Service }

// launcherChoices lists what a new session may start with: Claude Code launchers the hub shows, visible ones only.
func launcherChoices(ls []Launcher, l Lang) []wire.Choice {
	out := []wire.Choice{{Value: originLauncher, Title: TextOriginalLauncher.In(l)}}
	for _, x := range ls {
		if x.Hidden || (x.Agent != "" && x.Agent != "claude") {
			continue
		}
		out = append(out, wire.Choice{Value: x.Name, Title: x.Label()})
	}
	return out
}

func badgeFor(r Reason, l Lang) wire.Badge {
	if r.Kind == ReasonQuota {
		return wire.Badge{Text: TextBadgeQuota.In(l), Tone: wire.ToneCaution}
	}
	return wire.Badge{Text: TextBadgeUpstream.In(l), Tone: wire.ToneDanger}
}

// Render draws the page.
func (p *Page) Render(ctx context.Context, r *ext.UIRequest) (*wire.View, error) {
	l := langOf(r.Locale)
	s := p.svc
	var sections []wire.Section

	// 1. Offers waiting for a confirmation.
	var pending []wire.Component
	for _, o := range s.store.Offers(OfferPending, OfferWorking) {
		pending = append(pending,
			wire.Component{Type: wire.ComponentRow, Title: cut(o.Title, 80), Subtitle: cut(o.Cwd, 80), Icon: "warning",
				Detail: cut(o.Reason.Text, 120), Badge: ptr(badgeFor(o.Reason, l))},
			wire.Component{Type: wire.ComponentButton, Title: TextHandOff.In(l),
				Action: &wire.Action{ID: ActionTake + o.ID, Submit: true, Confirm: TextConfirm.In(l)}},
			wire.Component{Type: wire.ComponentButton, Title: TextIgnore.In(l), Action: &wire.Action{ID: actionDismiss + o.ID}},
		)
	}
	footer := TextPendingFooter.In(l)
	if len(pending) == 0 {
		pending = []wire.Component{{Type: wire.ComponentEmpty, Title: TextNoPending.In(l), Icon: "check"}}
	}
	if !s.cfg().Remind() {
		footer = TextRemindOff.In(l)
	}
	sections = append(sections, wire.Section{Title: TextPending.In(l), Footer: footer, Items: pending})

	// 2. The launcher picker and every Claude session, errored ones first.
	rows, err := s.hub.Sessions(ctx, "")
	if err != nil {
		sections = append(sections, wire.Section{Title: TextSessions.In(l), Items: []wire.Component{
			{Type: wire.ComponentText, Text: TextHubError.In(l) + ": " + cut(err.Error(), 200), Tone: wire.ToneDanger}}})
	} else {
		launchers, _ := s.hub.Launchers(ctx) // without launchers.read the picker keeps its one choice
		sections = append(sections, wire.Section{Title: TextTarget.In(l), Footer: TextTargetFooter.In(l), Items: []wire.Component{
			{Type: wire.ComponentField, Name: "launcher", Label: TextTarget.In(l), Kind: wire.FieldKindChoice,
				Value: originLauncher, Choices: launcherChoices(launchers, l)}}})
		sections = append(sections, wire.Section{Title: TextSessions.In(l), Footer: TextSessionsFooter.In(l), Items: sessionRows(rows, l)})
	}

	// 3. History.
	var hist []wire.Component
	for _, rec := range s.store.Records() {
		c := wire.Component{Type: wire.ComponentRow, Title: cut(rec.Title, 80), Icon: "refresh",
			Subtitle: rec.At.Format("01-02 15:04") + " · " + modeText(rec, l) + " · " + rec.Launcher, Detail: cut(rec.Error, 160)}
		switch {
		case rec.Error != "":
			c.Badge = &wire.Badge{Text: TextFailed.In(l), Tone: wire.ToneDanger}
		default:
			c.Badge = &wire.Badge{Text: TextNewSession.In(l) + " " + cut(rec.NewSession, 8), Tone: wire.TonePositive}
			if rec.NewSession != "" {
				c.Action = &wire.Action{ID: "open", Open: "persona://session/" + rec.MachineID + "/" + rec.NewSession}
			}
		}
		hist = append(hist, c)
	}
	if len(hist) == 0 {
		hist = []wire.Component{{Type: wire.ComponentEmpty, Title: TextNoHistory.In(l), Icon: "clock"}}
	}
	sections = append(sections, wire.Section{Title: TextHistory.In(l), Items: hist})
	return &wire.View{Title: TextTitle.In(l), Sections: sections, RefreshAfter: 20}, nil
}

func modeText(rec Record, l Lang) string {
	if rec.Manual {
		return TextManual.In(l)
	}
	return TextAuto.In(l)
}

func ptr[T any](v T) *T { return &v }

// sessionRows lists Claude sessions, failed ones first, then running, then the newest.
func sessionRows(rows []Session, l Lang) []wire.Component {
	type entry struct {
		s      Session
		reason Reason
		bad    bool
	}
	var es []entry
	for _, x := range rows {
		if !x.IsClaude() || x.Archived || x.SessionID == "" {
			continue
		}
		reason, bad := Classify(x)
		es = append(es, entry{x, reason, bad})
	}
	rank := func(e entry) int {
		switch {
		case e.bad:
			return 0
		case e.s.Status == "working":
			return 1
		}
		return 2
	}
	sort.SliceStable(es, func(i, j int) bool {
		if ri, rj := rank(es[i]), rank(es[j]); ri != rj {
			return ri < rj
		}
		return es[i].s.UpdatedAt.After(es[j].s.UpdatedAt)
	})
	if len(es) > maxListed {
		es = es[:maxListed]
	}
	if len(es) == 0 {
		return []wire.Component{{Type: wire.ComponentEmpty, Title: TextNoSessions.In(l), Icon: "chat"}}
	}
	out := make([]wire.Component, 0, len(es))
	for _, e := range es {
		c := wire.Component{Type: wire.ComponentRow, Title: cut(e.s.Title, 80), Subtitle: cut(e.s.Cwd, 60) + " · " + e.s.Launcher,
			Icon: "chat", Action: &wire.Action{ID: actionHand + e.s.MachineID + "|" + e.s.SessionID, Submit: true, Confirm: TextConfirm.In(l)}}
		switch {
		case e.bad:
			c.Badge, c.Icon = ptr(badgeFor(e.reason, l)), "warning"
		case e.s.Status == "working":
			c.Badge = &wire.Badge{Text: TextBadgeRunning.In(l), Tone: wire.TonePositive}
		}
		out = append(out, c)
	}
	return out
}

func extErr(code, msg string) error { return &ext.Error{Code: code, Message: msg} }

// Action answers a tap. A nil result draws the page again; the notification button arrives here too, with no values.
func (p *Page) Action(ctx context.Context, r *ext.UIRequest) (*wire.ActionResult, error) {
	l := langOf(r.Locale)
	s := p.svc
	launcher := r.Values["launcher"]
	if launcher == originLauncher {
		launcher = ""
	}
	var req TakeoverRequest
	switch {
	case strings.HasPrefix(r.Action, ActionTake):
		req = TakeoverRequest{OfferID: strings.TrimPrefix(r.Action, ActionTake), Launcher: launcher}
	case strings.HasPrefix(r.Action, actionHand):
		mid, sid, ok := strings.Cut(strings.TrimPrefix(r.Action, actionHand), "|")
		if !ok || mid == "" || sid == "" {
			return nil, extErr("invalid", TextUnknownAction.In(l))
		}
		req = TakeoverRequest{MachineID: mid, SessionID: sid, Launcher: launcher}
	case strings.HasPrefix(r.Action, actionDismiss):
		switch err := s.Dismiss(ctx, strings.TrimPrefix(r.Action, actionDismiss)); {
		case errors.Is(err, errNoOffer), errors.Is(err, errOfferHandled):
			return &wire.ActionResult{Toast: TextAlreadyHandled.In(l)}, nil
		case err != nil:
			return nil, err
		}
		return &wire.ActionResult{Toast: TextDismissed.In(l)}, nil
	default:
		return nil, extErr("invalid", TextUnknownAction.In(l))
	}
	rec, err := s.Takeover(ctx, req)
	switch {
	case errors.Is(err, errOfferHandled), errors.Is(err, errNoOffer):
		return &wire.ActionResult{Toast: TextAlreadyHandled.In(l)}, nil
	case err != nil:
		return nil, extErr("failed", cut(err.Error(), 300))
	}
	return &wire.ActionResult{Toast: TextStarted.In(l) + ": " + cut(rec.NewSession, 12)}, nil
}
