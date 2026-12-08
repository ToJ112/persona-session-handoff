package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Service is the handoff logic: noticing a failed session, asking the owner, and starting the clean session.
type Service struct {
	hub     Hub
	store   *Store
	cfg     func() Config
	now     func() time.Time
	changed func() // tells the page's clients to draw again; may be nil
}

// staleAfter: a session that failed longer ago than this is not offered.
const staleAfter = 6 * time.Hour

// Option ids of the Needs-you card.
const (
	optTakeover = "takeover"
	optIgnore   = "ignore"
)

// ActionTake is the id of the notification button and the page button; the offer id follows.
const ActionTake = "take:"

func (s *Service) invalidate() {
	if s.changed != nil {
		s.changed()
	}
}

// OnAgentChanged is the agent.changed wake-up: it names a chat and nothing of what changed, so the chat's row is read
// again.
func (s *Service) OnAgentChanged(ctx context.Context, machineID, sessionID string) {
	if !s.cfg().Remind() || machineID == "" || sessionID == "" {
		return
	}
	rows, err := s.hub.Sessions(ctx, machineID)
	if err != nil {
		log.Printf("agent.changed: reading sessions: %v", err)
		return
	}
	for _, row := range rows {
		if row.SessionID == sessionID {
			s.Consider(ctx, row)
			return
		}
	}
}

// Scan is the slow fallback: events are hints, not a log (a restart loses them).
func (s *Service) Scan(ctx context.Context) {
	if !s.cfg().Remind() {
		return
	}
	rows, err := s.hub.Sessions(ctx, "")
	if err != nil {
		log.Printf("scan: reading sessions: %v", err)
		return
	}
	for _, row := range rows {
		s.Consider(ctx, row)
	}
}

// Consider offers a handoff for row when it stopped on a 503 or a quota cool-down and was not offered for that
// failure already.
func (s *Service) Consider(ctx context.Context, row Session) *Offer {
	cfg := s.cfg()
	reason, ok := Classify(row)
	if !ok || !cfg.Remind() {
		return nil
	}
	now := s.now()
	if !row.UpdatedAt.IsZero() && now.Sub(row.UpdatedAt) > staleAfter {
		return nil // an old failure, found by the scan after an install or a restart: nobody is waiting on it
	}
	if !s.store.Admit(row.MachineID, row.SessionID, reason, now, cfg.Cooldown()) {
		return nil
	}
	o := Offer{ID: "o" + reason.Key, MachineID: row.MachineID, SessionID: row.SessionID, Title: row.Title, Cwd: row.Cwd,
		Reason: reason, State: OfferPending, Created: now}
	s.store.PutOffer(o)
	lang := cfg.PromptLanguage
	if cfg.ConfirmChannel != ChannelNotify {
		d, err := s.hub.RaiseDecision(ctx, decisionFor(o, lang))
		if err != nil {
			log.Printf("offer %s: raising the card: %v", o.ID, err)
		} else {
			o.DecisionID = d.ID
			s.store.SetDecision(o.ID, d.ID)
		}
	}
	if cfg.ConfirmChannel != ChannelDecision {
		if err := s.hub.Notify(ctx, notifyFor(o, lang)); err != nil {
			log.Printf("offer %s: notifying: %v", o.ID, err)
		}
	}
	s.invalidate()
	return &o
}

func reasonTitle(k, lang string) string {
	if k == ReasonQuota {
		return L(lang, "额度冷却 / 限流", "quota cool-down / rate limit")
	}
	return L(lang, "上游 503 / 过载", "upstream 503 / overload")
}

func notifyFor(o Offer, lang string) ext.NotifyRequest {
	return ext.NotifyRequest{
		Title:     L(lang, "Claude 会话中断：", "Claude session stopped: ") + reasonTitle(o.Reason.Kind, lang),
		Body:      cut(o.Title, 80) + L(lang, " — 可新开干净会话接管", " — hand it off to a clean session"),
		MachineID: o.MachineID, SessionID: o.SessionID,
		ID:    "handoff-" + o.Reason.Key,
		Level: ext.NotifyLevelActive,
		UI:    "handoff",
		Actions: []wire.NotifyAction{
			{ID: ActionTake + o.ID, Title: L(lang, "新开接管", "Hand off")},
		},
	}
}

func decisionFor(o Offer, lang string) ext.RaiseDecisionRequest {
	yes, no := true, false
	return ext.RaiseDecisionRequest{
		Ref:   "handoff-" + o.Reason.Key,
		Title: L(lang, "新开一个干净会话接管「", "Hand off \"") + cut(o.Title, 60) + L(lang, "」？", "\" to a clean session?"),
		Background: fmt.Sprintf("%s: %s\n%s: %s\n%s", L(lang, "原因", "Reason"), reasonTitle(o.Reason.Kind, lang),
			L(lang, "目录", "Directory"), o.Cwd, cut(o.Reason.Text, 300)),
		WhyOwner: "priority",
		Options: []ext.OutsideDecisionOption{
			{ID: optTakeover, Label: L(lang, "新开接管", "Hand off"),
				LeadsTo: L(lang, "在同一台电脑、同一目录新开会话，读取原对话继续（不用 --resume）", "A new session starts in the same directory and reads the old conversation (no --resume)")},
			{ID: optIgnore, Label: L(lang, "忽略", "Ignore"), LeadsTo: L(lang, "不做任何事", "Nothing happens")},
		},
		Recommend:     optTakeover,
		CostOfWaiting: L(lang, "会话保持中断，直到有人处理", "The session stays stopped until someone acts"),
		Reversible:    &yes,
		AllowDefault:  &no,
	}
}

// PollDecisions reads the answer of every card still open: decisions.raise has no callback, the caller polls.
func (s *Service) PollDecisions(ctx context.Context) {
	for _, o := range s.store.Offers(OfferPending) {
		if o.DecisionID == "" {
			continue
		}
		d, err := s.hub.GetDecision(ctx, o.DecisionID)
		if err != nil {
			log.Printf("offer %s: reading the card: %v", o.ID, err)
			continue
		}
		switch d.State {
		case ext.OutsideDecisionWithdrawn:
			s.store.SetOffer(o.ID, OfferDismissed)
			s.invalidate()
		case ext.OutsideDecisionAnswered:
			if d.Answer == nil || (d.Answer.Option == "" && d.Answer.OptionID == "") {
				continue // "explain first" and the like leave it pending
			}
			if d.Answer.OptionID == optTakeover || (d.Answer.OptionID == "" && d.Answer.Option != "" && d.Answer.Option != decisionFor(o, "zh").Options[1].Label && d.Answer.Option != decisionFor(o, "en").Options[1].Label) {
				if _, err := s.Takeover(ctx, TakeoverRequest{OfferID: o.ID}); err != nil && !errors.Is(err, errOfferHandled) {
					log.Printf("offer %s: handoff: %v", o.ID, err)
				}
			} else {
				s.store.SetOffer(o.ID, OfferDismissed)
				s.invalidate()
			}
		}
	}
}

// Dismiss closes an offer without a handoff and withdraws its card.
func (s *Service) Dismiss(ctx context.Context, offerID string) error {
	o, err := s.store.Claim(offerID)
	if err != nil {
		return err
	}
	s.store.SetOffer(offerID, OfferDismissed)
	if o.DecisionID != "" {
		_ = s.hub.WithdrawDecision(ctx, o.DecisionID)
	}
	s.invalidate()
	return nil
}

// TakeoverRequest names what to hand off: an offer, or a session the user picked on the page.
type TakeoverRequest struct {
	OfferID   string
	MachineID string
	SessionID string
	Launcher  string // "" keeps the original session's launcher
}

// Takeover starts a new, clean session next to the failed one and gives it the handoff prompt. It never resumes.
func (s *Service) Takeover(ctx context.Context, req TakeoverRequest) (rec Record, err error) {
	cfg := s.cfg()
	manual := req.OfferID == ""
	var offer Offer
	if !manual {
		if offer, err = s.store.Claim(req.OfferID); err != nil {
			return Record{}, err
		}
		req.MachineID, req.SessionID = offer.MachineID, offer.SessionID
		defer func() {
			if err != nil {
				s.store.SetOffer(offer.ID, OfferPending) // the owner may try again
			} else {
				s.store.SetOffer(offer.ID, OfferTaken)
				if offer.DecisionID != "" {
					_ = s.hub.WithdrawDecision(ctx, offer.DecisionID)
				}
			}
			s.invalidate()
		}()
	}
	rec = Record{At: s.now(), MachineID: req.MachineID, OldSession: req.SessionID, Manual: manual}
	defer func() {
		if err != nil {
			rec.Error = err.Error()
		}
		s.store.AddRecord(rec)
		s.invalidate()
	}()

	rows, err := s.hub.Sessions(ctx, req.MachineID)
	if err != nil {
		return rec, fmt.Errorf("read sessions: %w", err)
	}
	var src *Session
	for i := range rows {
		if rows[i].SessionID == req.SessionID {
			src = &rows[i]
		}
	}
	if src == nil {
		return rec, errors.New("the original session is no longer listed")
	}
	if !src.IsClaude() {
		return rec, errors.New("only Claude Code sessions can be handed off")
	}
	reason, ok := Classify(*src)
	switch {
	case !manual:
		reason = offer.Reason
	case !ok:
		reason = Reason{Kind: ReasonManual, Text: src.TurnError}
	}
	rec.Title, rec.Reason = src.Title, reason

	items, err := s.hub.Items(ctx, req.MachineID, req.SessionID, cfg.RecentTurns)
	if err != nil {
		return rec, fmt.Errorf("read the conversation: %w", err)
	}
	path, perr := s.hub.TranscriptPath(ctx, req.MachineID, req.SessionID)
	if perr != nil {
		path = "" // the prompt still names the session; the path is a convenience
		log.Printf("transcript path of %s: %v", req.SessionID, perr)
	}
	launcher := req.Launcher
	if launcher == "" {
		launcher = src.Launcher
	}
	rec.Launcher = launcher
	prompt := BuildPrompt(HandoffInput{Session: *src, Reason: reason, Items: items, TranscriptPath: path,
		Turns: cfg.RecentTurns, MaxChars: cfg.MaxContextChars, Lang: cfg.PromptLanguage})
	opID := "handoff-" + hashKey(req.MachineID, req.SessionID, reason.Key, launcher)
	if manual {
		opID = "handoff-" + hashKey(req.MachineID, req.SessionID, launcher, s.now().Format(time.RFC3339Nano))
	}
	created, err := s.hub.CreateSession(ctx, opID, NewSession{
		MachineID: req.MachineID, Cwd: src.Cwd, Launcher: launcher, Prompt: prompt,
		PermissionMode: src.PermissionMode, NameHint: L(cfg.PromptLanguage, "接管：", "Handoff: ") + cut(src.Title, 60),
	})
	if err != nil {
		return rec, fmt.Errorf("start the new session: %w", err)
	}
	rec.NewSession = created.SessionID
	return rec, nil
}
