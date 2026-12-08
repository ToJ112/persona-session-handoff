// Session handoff: when a Claude Code session stops on an upstream 503 or a quota cool-down, start a brand-new clean
// session in the same directory that reads the old conversation and carries on, instead of `--resume`, which carries
// the old session's signed state to another account and can wedge on a dirty session.
//
// It follows agent.changed (with a slow scan as the fallback), asks the owner through a notification button and a
// Needs-you card, and always has a nav_page to hand off any Claude session by hand.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

//go:embed persona-extension.json
var manifest []byte

func main() { ext.Main(program()) }

func program() ext.Program {
	a := &app{now: time.Now}
	var m struct{ ID, Version string }
	_ = json.Unmarshal(manifest, &m)
	return ext.Program{
		ID: m.ID, Version: m.Version, Manifest: manifest,
		Init: a.init,
		// "event" carries what the hub tells of its events: event.agent.changed arrives as method "agent.changed".
		Namespaces: map[string]ext.Handler{"event": a.event},
		UI:         map[string]ext.Page{"handoff": {Render: a.render, Action: a.act}},
	}
}

type app struct {
	svc  *Service
	page *Page
	now  func() time.Time
}

// unavailable is the Hub of a program the hub gave no credentials (the conformance run): every call says so.
type unavailable struct{ Hub }

var errNoHub = errors.New("the hub gave this extension no API credentials")

func (unavailable) Sessions(context.Context, string) ([]Session, error) { return nil, errNoHub }
func (unavailable) Launchers(context.Context) ([]Launcher, error)       { return nil, errNoHub }

func (a *app) init(ctx context.Context, in *ext.Init, hub *ext.Hub) (map[string]any, error) {
	var cfg Config
	if err := in.Config(&cfg); err != nil {
		return nil, err
	}
	cfg = cfg.Normalize()
	dir := in.Info().DataDir
	if dir == "" {
		dir = ext.Env().Data
	}
	var h Hub = unavailable{}
	if c, err := newHubClient(in); err == nil {
		h = c
	} else {
		log.Printf("no hub API client: %v", err)
	}
	a.svc = &Service{hub: h, store: OpenStore(dir), cfg: func() Config { return cfg }, now: a.now,
		changed: func() { _ = hub.Invalidate("handoff") }}
	a.page = &Page{svc: a.svc}
	if _, none := h.(unavailable); !none {
		go a.loop(ctx)
	}
	return nil, nil
}

// loop is the part that runs by itself: the card answers (decisions.raise has no callback, so they are polled) and
// the slow scan that covers events lost to a restart.
func (a *app) loop(ctx context.Context) {
	decisions := time.NewTicker(5 * time.Second)
	defer decisions.Stop()
	scan := time.NewTimer(10 * time.Second)
	defer scan.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-decisions.C:
			a.svc.PollDecisions(ctx)
		case <-scan.C:
			a.svc.Scan(ctx)
			scan.Reset(a.svc.cfg().Poll())
		}
	}
}

func (a *app) event(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if method != "agent.changed" || a.svc == nil {
		return nil, nil
	}
	var p struct {
		MachineID string `json:"machine_id"`
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, nil
	}
	a.svc.OnAgentChanged(ctx, p.MachineID, p.SessionID)
	return nil, nil
}

func (a *app) render(ctx context.Context, r *ext.UIRequest) (*wire.View, error) {
	if a.page == nil {
		return nil, errors.New("not started")
	}
	return a.page.Render(ctx, r)
}

func (a *app) act(ctx context.Context, r *ext.UIRequest) (*wire.ActionResult, error) {
	if a.page == nil {
		return nil, errors.New("not started")
	}
	return a.page.Action(ctx, r)
}
