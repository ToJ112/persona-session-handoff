package main

import (
	"regexp"
	"strings"
	"time"
)

// Session is the part of a row of GET /api/v1/sessions this extension reads.
type Session struct {
	MachineID      string `json:"machine_id"`
	SessionID      string `json:"session_id"`
	Title          string `json:"title"`
	Cwd            string `json:"cwd"`
	Status         string `json:"status"`
	Agent          string `json:"agent"`
	Launcher       string `json:"launcher"`
	Model          string `json:"model"`
	PermissionMode string `json:"permission_mode"`
	IsSubagent     bool   `json:"is_subagent"`
	Assistant      bool   `json:"assistant"`
	Archived       bool   `json:"archived"`
	Origin         string `json:"origin"`

	UpdatedAt         time.Time  `json:"updated_at"`
	TurnError         string     `json:"turn_error"`
	TurnErrorKind     string     `json:"turn_error_kind"`
	TurnErrorCode     string     `json:"turn_error_code"`
	TurnErrorResetsAt *time.Time `json:"turn_error_resets_at"`
	Capabilities      *struct {
		StopCause string `json:"stop_cause"`
	} `json:"capabilities"`
}

// IsClaude: only Claude Code sessions are handed off; an empty agent is Claude Code (proto.Session.Agent).
func (s Session) IsClaude() bool {
	return (s.Agent == "" || s.Agent == "claude") && !s.IsSubagent && !s.Assistant
}

func (s Session) stopCause() string {
	if s.Capabilities == nil {
		return ""
	}
	return s.Capabilities.StopCause
}

// Reason kinds.
const (
	ReasonUpstream = "upstream" // 503 / overloaded / no capacity
	ReasonQuota    = "quota"    // usage limit, rate limit, account cool-down
	ReasonManual   = "manual"   // the user asked on the page
)

// Reason says why a session is offered a handoff. Key is the same for the same error round of one session and changes
// when the session fails differently (or after the limit's reset moved), which is what the debounce keys on.
type Reason struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	Key  string `json:"key"`
}

var (
	upstreamRe = regexp.MustCompile(`(?i)\b503\b|\b529\b|service[ _-]?unavailable|overloaded|upstream[ _-]?(unavailable|error|timeout)|no available (account|channel|upstream)|temporarily unavailable|capacity`)
	quotaRe    = regexp.MustCompile(`(?i)\b429\b|quota|rate[ _-]?limit|usage[ _-]?limit|too many requests|cool[ -]?down|cooling|resource[ _-]?exhausted|limit reached|credit`)
)

// Classify decides whether s stopped on a 503 / upstream overload or on a quota cool-down. ok is false for a healthy
// session, a session still working, and for failures a new session would not cure (sign-in, wrong key).
func Classify(s Session) (Reason, bool) {
	if !s.IsClaude() || s.Archived || s.Status == "working" {
		return Reason{}, false
	}
	switch s.TurnErrorCode {
	case "not_logged_in", "auth_failed", "model_route", "images_too_large":
		return Reason{}, false
	}
	text := strings.TrimSpace(s.TurnError)
	kind := ""
	switch {
	case s.TurnErrorKind == "usage_limit", s.stopCause() == "usage_limit", s.TurnErrorCode == "rate_limited":
		kind = ReasonQuota
	case s.TurnErrorCode == "upstream_unavailable", s.stopCause() == "transient_error":
		kind = ReasonUpstream
	case text != "":
		switch {
		case upstreamRe.MatchString(text):
			kind = ReasonUpstream
		case quotaRe.MatchString(text):
			kind = ReasonQuota
		}
	}
	if kind == "" {
		return Reason{}, false
	}
	if text == "" {
		text = kind
	}
	reset := ""
	if s.TurnErrorResetsAt != nil {
		reset = s.TurnErrorResetsAt.UTC().Format(time.RFC3339)
	}
	return Reason{Kind: kind, Text: cut(text, 400), Key: hashKey(s.MachineID, s.SessionID, kind, text, reset)}, true
}
