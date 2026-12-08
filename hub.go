package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
)

// Launcher is one entry of GET /api/v1/launchers as the launchers.read scope shows it (a redacted selector view: no
// machine topology, so which computer has it cannot be told).
type Launcher struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Agent       string `json:"agent"`
	Kind        string `json:"kind"`
	Hidden      bool   `json:"hidden"`
}

// Label is the launcher as the picker shows it.
func (l Launcher) Label() string {
	if l.DisplayName != "" && l.DisplayName != l.Name {
		return l.DisplayName + " (" + l.Name + ")"
	}
	return l.Name
}

// NewSession is the body of POST /api/v1/sessions. It has no resume field by construction: a handoff always
// starts a clean session.
type NewSession struct {
	MachineID      string `json:"machine_id"`
	Cwd            string `json:"cwd"`
	Launcher       string `json:"launcher,omitempty"`
	Prompt         string `json:"prompt"`
	PermissionMode string `json:"permission_mode,omitempty"`
	NameHint       string `json:"name_hint,omitempty"`
}

// Hub is what the extension needs of the hub's HTTP API; the program uses hubClient, the tests a fake.
type Hub interface {
	Sessions(ctx context.Context, machineID string) ([]Session, error)
	TranscriptPath(ctx context.Context, machineID, sessionID string) (string, error)
	Items(ctx context.Context, machineID, sessionID string, turns int) ([]Item, error)
	Launchers(ctx context.Context) ([]Launcher, error)
	CreateSession(ctx context.Context, opID string, req NewSession) (Session, error)
	Notify(ctx context.Context, req ext.NotifyRequest) error
	RaiseDecision(ctx context.Context, req ext.RaiseDecisionRequest) (ext.OutsideDecision, error)
	GetDecision(ctx context.Context, id string) (ext.OutsideDecision, error)
	WithdrawDecision(ctx context.Context, id string) error
}

// hubClient is Hub over the hub's HTTP API: the SDK's client for decisions and notifications, a small one for the
// session and launcher routes the SDK has no wrapper for.
type hubClient struct {
	*ext.HubHTTPClient
	base, token string
	http        *http.Client
}

func newHubClient(in *ext.Init) (*hubClient, error) {
	sdk, err := in.HubHTTPClient()
	if err != nil {
		return nil, err
	}
	base, token := in.Hub.URL, in.Hub.Token
	if base == "" || token == "" {
		env := ext.Env()
		base, token = env.HubURL, env.HubToken
	}
	return &hubClient{HubHTTPClient: sdk, base: strings.TrimRight(strings.TrimSpace(base), "/"), token: strings.TrimSpace(token),
		http: &http.Client{Timeout: 60 * time.Second}}, nil
}

func (c *hubClient) do(ctx context.Context, method, path string, q url.Values, header map[string]string, body, out any) error {
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return httpError(method, path, resp.StatusCode, data)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// HTTPError is a refusal of the hub, with its words.
type HTTPError struct {
	Status  int
	Code    string
	Message string
	Where   string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("hub %s: %d %s %s", e.Where, e.Status, e.Code, e.Message)
}

func httpError(method, path string, status int, body []byte) error {
	var e struct{ Error, Code, Message, Detail string }
	_ = json.Unmarshal(body, &e)
	msg := e.Error
	if msg == "" {
		msg = e.Message
	}
	if msg == "" {
		msg = e.Detail
	}
	return &HTTPError{Status: status, Code: e.Code, Message: cut(msg, 300), Where: method + " " + path}
}

func (c *hubClient) Sessions(ctx context.Context, machineID string) ([]Session, error) {
	q := url.Values{}
	if machineID != "" {
		q.Set("machine_id", machineID)
	}
	var out struct {
		Sessions []Session `json:"sessions"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/sessions", q, nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

func sessionPath(mid, sid, tail string) (string, error) {
	if mid == "" || sid == "" {
		return "", errors.New("machine and session ids are required")
	}
	return "/api/v1/sessions/" + url.PathEscape(mid) + "/" + url.PathEscape(sid) + tail, nil
}

func (c *hubClient) TranscriptPath(ctx context.Context, mid, sid string) (string, error) {
	p, err := sessionPath(mid, sid, "/info")
	if err != nil {
		return "", err
	}
	var out struct {
		TranscriptPath string `json:"transcript_path"`
	}
	if err := c.do(ctx, http.MethodGet, p, nil, nil, nil, &out); err != nil {
		return "", err
	}
	return out.TranscriptPath, nil
}

func (c *hubClient) Items(ctx context.Context, mid, sid string, turns int) ([]Item, error) {
	p, err := sessionPath(mid, sid, "/items")
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []Item `json:"items"`
	}
	q := url.Values{"turns": {strconv.Itoa(turns)}, "lazy_images": {"1"}}
	if err := c.do(ctx, http.MethodGet, p, q, nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (c *hubClient) Launchers(ctx context.Context) ([]Launcher, error) {
	var out struct {
		Launchers []Launcher `json:"launchers"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/launchers", nil, nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Launchers, nil
}

func (c *hubClient) CreateSession(ctx context.Context, opID string, req NewSession) (Session, error) {
	var out struct {
		Session Session `json:"session"`
	}
	h := map[string]string{}
	if opID != "" {
		h["X-Persona-Op-Id"] = opID
	}
	if err := c.do(ctx, http.MethodPost, "/api/v1/sessions", nil, h, req, &out); err != nil {
		return Session{}, err
	}
	return out.Session, nil
}

func (c *hubClient) Notify(ctx context.Context, req ext.NotifyRequest) error {
	_, err := c.SendNotify(ctx, req)
	return err
}

func (c *hubClient) RaiseDecision(ctx context.Context, req ext.RaiseDecisionRequest) (ext.OutsideDecision, error) {
	r, err := c.HubHTTPClient.RaiseDecision(ctx, req)
	return r.Decision, err
}

func (c *hubClient) GetDecision(ctx context.Context, id string) (ext.OutsideDecision, error) {
	return c.HubHTTPClient.GetDecision(ctx, id)
}

func (c *hubClient) WithdrawDecision(ctx context.Context, id string) error {
	_, err := c.HubHTTPClient.WithdrawDecision(ctx, id)
	return err
}
