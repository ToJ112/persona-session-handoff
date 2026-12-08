package main

import "time"

// Config is the extension's settings form (persona-extension.json "configuration"). The hub fills the schema's
// defaults in; Normalize also holds a hand-edited or older value to the schema's bounds.
type Config struct {
	RemindEnabled   *bool  `json:"remind_enabled"`
	ConfirmChannel  string `json:"confirm_channel"`
	RecentTurns     int    `json:"recent_turns"`
	MaxContextChars int    `json:"max_context_chars"`
	CooldownMinutes int    `json:"cooldown_minutes"`
	PollSeconds     int    `json:"poll_seconds"`
	PromptLanguage  string `json:"prompt_language"`
}

// Confirmation channels.
const (
	ChannelBoth     = "both"
	ChannelDecision = "decision"
	ChannelNotify   = "notify"
)

func clamp(v, def, lo, hi int) int {
	if v == 0 {
		return def
	}
	return min(max(v, lo), hi)
}

// Normalize returns c with defaults and bounds applied.
func (c Config) Normalize() Config {
	if c.RemindEnabled == nil {
		t := true
		c.RemindEnabled = &t
	}
	switch c.ConfirmChannel {
	case ChannelBoth, ChannelDecision, ChannelNotify:
	default:
		c.ConfirmChannel = ChannelBoth
	}
	c.RecentTurns = clamp(c.RecentTurns, 6, 1, 30)
	c.MaxContextChars = clamp(c.MaxContextChars, 12000, 2000, 60000)
	c.CooldownMinutes = clamp(c.CooldownMinutes, 30, 1, 1440)
	c.PollSeconds = clamp(c.PollSeconds, 90, 30, 3600)
	if c.PromptLanguage != "en" {
		c.PromptLanguage = "zh"
	}
	return c
}

func (c Config) Remind() bool            { return c.RemindEnabled == nil || *c.RemindEnabled }
func (c Config) Cooldown() time.Duration { return time.Duration(c.CooldownMinutes) * time.Minute }
func (c Config) Poll() time.Duration     { return time.Duration(c.PollSeconds) * time.Second }
