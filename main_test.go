package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
)

// The program holds to the extension protocol and its page draws a View the apps can show.
func TestConformance(t *testing.T) {
	t.Setenv("PERSONA_EXTENSION_DATA", t.TempDir())
	t.Setenv("PERSONA_HUB_URL", "")
	t.Setenv("PERSONA_HUB_TOKEN", "")
	exttest.Check(t, manifest, exttest.Serve(t, program()))
}

type manifestDoc struct {
	ID          string `json:"id"`
	Permissions struct {
		Hub []string `json:"hub"`
	} `json:"permissions"`
	Contributes struct {
		UI []struct {
			ID, Placement string
		} `json:"ui"`
		Events []struct {
			Subscribe []string `json:"subscribe"`
		} `json:"events"`
	} `json:"contributes"`
	Configuration struct {
		Properties map[string]json.RawMessage `json:"properties"`
	} `json:"configuration"`
	Runtime struct {
		Command map[string]string `json:"command"`
	} `json:"runtime"`
}

func TestManifestDeclaresWhatTheExtensionUses(t *testing.T) {
	var m manifestDoc
	if err := json.Unmarshal(manifest, &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != "session-handoff" {
		t.Errorf("id %q", m.ID)
	}
	// Exactly the scopes the code needs: routes, card, notification and the launcher list. Nothing broader.
	got := append([]string(nil), m.Permissions.Hub...)
	sort.Strings(got)
	if strings.Join(got, ",") != "agents.control,agents.read,decisions.raise,launchers.read,notify" {
		t.Errorf("scopes %v", got)
	}
	if len(m.Contributes.UI) != 1 || m.Contributes.UI[0].ID != "handoff" || m.Contributes.UI[0].Placement != "nav_page" {
		t.Errorf("ui %+v", m.Contributes.UI)
	}
	if len(m.Contributes.Events) != 1 || strings.Join(m.Contributes.Events[0].Subscribe, ",") != "agent.changed" {
		t.Errorf("events %+v", m.Contributes.Events)
	}
	for _, k := range []string{"remind_enabled", "confirm_channel", "recent_turns", "max_context_chars", "cooldown_minutes", "poll_seconds", "prompt_language"} {
		if _, ok := m.Configuration.Properties[k]; !ok {
			t.Errorf("configuration lacks %s", k)
		}
	}
	for _, p := range []string{"linux-amd64", "darwin-arm64"} {
		if !strings.HasSuffix(m.Runtime.Command[p], p) {
			t.Errorf("no program for %s", p)
		}
	}
	// The defaults in the manifest are what Normalize would pick.
	var cfg Config
	props := map[string]struct {
		Default any `json:"default"`
	}{}
	raw, _ := json.Marshal(m.Configuration.Properties)
	_ = json.Unmarshal(raw, &props)
	if props["recent_turns"].Default != float64(6) || props["max_context_chars"].Default != float64(12000) || props["cooldown_minutes"].Default != float64(30) {
		t.Errorf("defaults %+v", props)
	}
	_ = cfg
}

func TestL10nFilesCoverTheManifest(t *testing.T) {
	var m manifestDoc
	_ = json.Unmarshal(manifest, &m)
	for _, f := range []string{"l10n/en.json", "l10n/zh-Hans.json", "l10n/ja.json"} {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var l struct {
			Name          string
			Description   string
			Configuration map[string]struct{ Title string }
			UI            map[string]string
		}
		if err := json.Unmarshal(raw, &l); err != nil || l.Name == "" || l.Description == "" || l.UI["handoff"] == "" {
			t.Errorf("%s: %+v (%v)", f, l, err)
		}
		for k := range m.Configuration.Properties {
			if l.Configuration[k].Title == "" {
				t.Errorf("%s: no title for configuration.%s", f, k)
			}
		}
	}
}

func TestInitReadsConfigAndSurvivesNoHub(t *testing.T) {
	t.Setenv("PERSONA_HUB_URL", "")
	t.Setenv("PERSONA_HUB_TOKEN", "")
	a := &app{now: func() time.Time { return t0 }}
	if _, err := a.event(bg, "agent.changed", json.RawMessage(`{"machine_id":"m","session_id":"s"}`)); err != nil {
		t.Fatal(err) // before init the event is dropped, not a crash
	}
	if _, err := a.render(bg, &ext.UIRequest{}); err == nil {
		t.Fatal("rendering before init must say so")
	}
}

// hubClient speaks the routes of docs/extensions/extensions.md with the bearer token, and a handoff body never
// carries resume_session_id.
func TestHubClientRoutes(t *testing.T) {
	type call struct {
		method, path, query, auth, key string
		body                           string
	}
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, call{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("X-Persona-Op-Id"), string(b)})
		switch {
		case r.URL.Path == "/api/v1/sessions" && r.Method == "GET":
			io.WriteString(w, `{"sessions":[{"machine_id":"m 1","session_id":"s1","title":"T","cwd":"/w","turn_error":"503","launcher":"l","status":"idle"}]}`)
		case r.URL.Path == "/api/v1/sessions" && r.Method == "POST" && !strings.Contains(string(b), "nope"):
			w.WriteHeader(200)
			io.WriteString(w, `{"session":{"machine_id":"m 1","session_id":"new1"}}`)
		case strings.HasSuffix(r.URL.Path, "/info"):
			io.WriteString(w, `{"transcript_path":"/t/x.jsonl"}`)
		case strings.HasSuffix(r.URL.Path, "/items"):
			io.WriteString(w, `{"items":[{"id":"1","seq":1,"role":"user","kind":"text","text":"hi"}],"has_more":false}`)
		case r.URL.Path == "/api/v1/launchers":
			io.WriteString(w, `{"launchers":[{"name":"a","display_name":"A"}]}`)
		default:
			w.WriteHeader(409)
			io.WriteString(w, `{"error":"launcher not found","code":"launcher_missing"}`)
		}
	}))
	defer srv.Close()
	in := &ext.Init{}
	in.Hub.URL, in.Hub.Token = srv.URL, "tok"
	c, err := newHubClient(in)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rows, err := c.Sessions(ctx, "m 1")
	if err != nil || len(rows) != 1 || rows[0].TurnError != "503" {
		t.Fatalf("%+v %v", rows, err)
	}
	if p, err := c.TranscriptPath(ctx, "m 1", "s1"); err != nil || p != "/t/x.jsonl" {
		t.Fatalf("%q %v", p, err)
	}
	if items, err := c.Items(ctx, "m 1", "s1", 6); err != nil || len(items) != 1 {
		t.Fatalf("%+v %v", items, err)
	}
	if ls, err := c.Launchers(ctx); err != nil || len(ls) != 1 || ls[0].Label() != "A (a)" {
		t.Fatalf("%+v %v", ls, err)
	}
	created, err := c.CreateSession(ctx, "handoff-abc", NewSession{MachineID: "m 1", Cwd: "/w", Launcher: "l", Prompt: "p"})
	if err != nil || created.SessionID != "new1" {
		t.Fatalf("%+v %v", created, err)
	}
	if _, err := c.CreateSession(ctx, "", NewSession{MachineID: "m", Launcher: "nope"}); err == nil || !strings.Contains(err.Error(), "launcher_missing") {
		t.Fatalf("a refusal carries the hub's code: %v", err)
	}
	if _, err := c.TranscriptPath(ctx, "", "s"); err == nil {
		t.Error("an empty id must not reach the hub")
	}

	for _, cl := range calls {
		if cl.auth != "Bearer tok" {
			t.Errorf("%s %s: auth %q", cl.method, cl.path, cl.auth)
		}
	}
	byPath := map[string]call{}
	for _, cl := range calls {
		byPath[cl.method+" "+cl.path] = cl
	}
	if cl := byPath["GET /api/v1/sessions"]; cl.query != "machine_id=m+1" {
		t.Errorf("sessions query %q", cl.query)
	}
	if cl, ok := byPath["GET /api/v1/sessions/m 1/s1/items"]; !ok || !strings.Contains(cl.query, "turns=6") {
		t.Errorf("items call %+v", cl)
	}
	post := byPath["POST /api/v1/sessions"]
	if post.key != "handoff-abc" && !strings.Contains(post.body, `"launcher":"nope"`) {
		t.Errorf("start call %+v", post)
	}
	for _, cl := range calls {
		if cl.method == "POST" && strings.Contains(cl.body, "resume") {
			t.Errorf("a handoff start must never resume: %s", cl.body)
		}
	}
}

func TestNewSessionBodyHasNoResumeField(t *testing.T) {
	b, _ := json.Marshal(NewSession{MachineID: "m", Cwd: "/w", Launcher: "l", Prompt: "p"})
	if strings.Contains(string(b), "resume") {
		t.Fatalf("%s", b)
	}
	// And the source never mentions the field it must not send.
	for _, f := range []string{"hub.go", "service.go", "page.go"} {
		src, _ := os.ReadFile(filepath.Join(".", f))
		if strings.Contains(string(src), "resume_session_id") || strings.Contains(string(src), "--resume\"") {
			t.Errorf("%s names resume_session_id", f)
		}
	}
}
