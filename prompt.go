package main

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Item is one entry of GET /api/v1/sessions/{mid}/{sid}/items.
type Item struct {
	ID     string `json:"id"`
	Seq    int    `json:"seq"`
	Role   string `json:"role"`
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Queued bool   `json:"queued"`
}

// Per-message caps: a user instruction is usually short and exact, an assistant reply long and mostly narration.
const (
	userCap      = 1500
	assistantCap = 1800
)

// turn is one user instruction with what the assistant answered to it.
type turn struct {
	user      string
	assistant []string
}

// HandoffInput is everything the prompt is made of; BuildPrompt is a pure function of it, so the same conversation
// always gives the same text and no model is asked.
type HandoffInput struct {
	Session        Session
	Reason         Reason
	Items          []Item
	TranscriptPath string
	Turns          int // recent turns to keep
	MaxChars       int // budget for the conversation excerpt
	Lang           string
}

// groupTurns folds visible text items into user turns; tool calls, thoughts and notices are left out.
func groupTurns(items []Item) []turn {
	var turns []turn
	for _, it := range items {
		if it.Kind != "" && it.Kind != "text" {
			continue
		}
		text := strings.TrimSpace(it.Text)
		if text == "" {
			continue
		}
		switch it.Role {
		case "user":
			turns = append(turns, turn{user: text})
		case "assistant":
			if len(turns) == 0 {
				turns = append(turns, turn{})
			}
			t := &turns[len(turns)-1]
			t.assistant = append(t.assistant, text)
		}
	}
	return turns
}

// excerpt renders the newest turns that fit the budget, oldest first, noting how many were dropped.
func excerpt(turns []turn, keep, budget int, lang string) (string, int) {
	if len(turns) > keep {
		turns = turns[len(turns)-keep:]
	}
	blocks := make([]string, len(turns))
	for i, t := range turns {
		var b strings.Builder
		if t.user != "" {
			fmt.Fprintf(&b, "[%s] %s\n", L(lang, "用户", "User"), cutMiddle(t.user, userCap))
		}
		if len(t.assistant) > 0 {
			fmt.Fprintf(&b, "[%s] %s\n", L(lang, "助手", "Assistant"), cutMiddle(strings.Join(t.assistant, "\n"), assistantCap))
		}
		blocks[i] = b.String()
	}
	used, first := 0, len(blocks)
	for i := len(blocks) - 1; i >= 0; i-- {
		n := utf8.RuneCountInString(blocks[i])
		if used+n > budget && first < len(blocks) {
			break
		}
		if used+n > budget { // the newest turn alone is over: keep its tail
			blocks[i] = cutMiddle(blocks[i], budget)
			n = budget
		}
		used += n
		first = i
	}
	return strings.Join(blocks[first:], "\n"), len(blocks) - first
}

// L picks the text for lang ("zh" or "en").
func L(lang, zh, en string) string {
	if lang == "en" {
		return en
	}
	return zh
}

// BuildPrompt writes the first message of the new session.
func BuildPrompt(in HandoffInput) string {
	lang := in.Lang
	s := in.Session
	body, kept := excerpt(groupTurns(in.Items), max(in.Turns, 1), max(in.MaxChars, 500), lang)
	if body == "" {
		body = L(lang, "（没有读到可用的对话文本，请直接读取下面的原记录。）", "(No readable conversation text was found; read the original record below.)")
	}
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	w("%s", L(lang,
		"# 会话交接：你是一个全新的干净会话，接手一个因上游故障而中断的任务",
		"# Session handoff: you are a fresh, clean session taking over a task that was cut off by an upstream failure"))
	w("")
	w("## %s", L(lang, "原会话", "Original session"))
	if s.Title != "" {
		w("- %s: %s", L(lang, "任务标题", "Task"), cut(s.Title, 300))
	}
	if s.Cwd != "" {
		w("- %s: %s", L(lang, "工作目录", "Working directory"), s.Cwd)
	}
	w("- %s: %s", L(lang, "原会话 ID", "Original session ID"), s.SessionID)
	if in.TranscriptPath != "" {
		w("- %s: %s", L(lang, "原对话记录（本机 transcript，按需读取细节）", "Original transcript (on this machine; read it for details when needed)"), in.TranscriptPath)
	}
	w("- %s: %s", L(lang, "交接原因", "Why it was handed off"), reasonLine(in.Reason, lang))
	w("")
	w("## %s", L(lang, fmt.Sprintf("最近 %d 轮对话（较早的内容已省略）", kept), fmt.Sprintf("Last %d turns (earlier turns omitted)", kept)))
	w("%s", body)
	w("")
	w("## %s", L(lang, "你要做的", "What to do"))
	w("%s", L(lang,
		"1. 不要重复已经完成的工作；先用 git status / git diff 和文件现状核对进度，再从中断处继续。\n"+
			"2. 上面只是摘录；需要更多细节时，读取原对话记录文件（只读，不要修改它）。\n"+
			"3. 这是一个全新会话，不是恢复旧会话；不要尝试 resume 或接管原会话的进程。\n"+
			"4. 直接继续工作，不必向我复述这份交接。",
		"1. Do not redo finished work; check progress with git status / git diff and the files as they are, then continue from where it stopped.\n"+
			"2. The above is only an excerpt; read the original transcript file for more detail (read-only, do not modify it).\n"+
			"3. This is a brand-new session, not a resume; do not try to resume or take over the original session's process.\n"+
			"4. Carry on with the work directly; there is no need to recite this handoff back to me."))
	return b.String()
}

func reasonLine(r Reason, lang string) string {
	label := map[string][2]string{
		ReasonUpstream: {"上游 503 / 过载", "upstream 503 / overload"},
		ReasonQuota:    {"额度冷却 / 限流", "quota cool-down / rate limit"},
		ReasonManual:   {"用户手动接管", "manual takeover"},
	}[r.Kind]
	out := L(lang, label[0], label[1])
	if r.Text != "" && r.Kind != ReasonManual {
		out += ": " + cut(strings.Join(strings.Fields(r.Text), " "), 300)
	}
	return out
}
