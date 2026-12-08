package main

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func turnsOf(n int) []Item {
	var items []Item
	for i := 1; i <= n; i++ {
		items = append(items,
			Item{Role: "user", Kind: "text", Text: fmt.Sprintf("instruction-%d", i)},
			Item{Role: "assistant", Kind: "thinking", Text: "secret thoughts"},
			Item{Role: "assistant", Kind: "tool_use", Text: "rm -rf /tmp/x"},
			Item{Role: "assistant", Kind: "text", Text: fmt.Sprintf("answer-%d", i)})
	}
	return items
}

func TestBuildPromptStructure(t *testing.T) {
	p := BuildPrompt(HandoffInput{Session: failed503(), Reason: Reason{Kind: ReasonUpstream, Text: "API Error: 503"},
		Items: turnsOf(2), TranscriptPath: "/home/u/old.jsonl", Turns: 6, MaxChars: 10000, Lang: "zh"})
	for _, want := range []string{"Fix the parser", "/work/parser", "s1", "/home/u/old.jsonl", "503",
		"instruction-1", "answer-1", "instruction-2", "answer-2", "不要重复已经完成的工作", "不是恢复旧会话"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "secret thoughts") || strings.Contains(p, "rm -rf") {
		t.Error("thoughts and tool calls must not enter the prompt")
	}
	if strings.Index(p, "instruction-1") > strings.Index(p, "instruction-2") {
		t.Error("turns must be oldest first")
	}
	en := BuildPrompt(HandoffInput{Session: failed503(), Reason: Reason{Kind: ReasonQuota, Text: "limit"}, Items: turnsOf(1), Turns: 3, MaxChars: 5000, Lang: "en"})
	if !strings.Contains(en, "Do not redo finished work") || !strings.Contains(en, "quota cool-down") || strings.Contains(en, "原会话") {
		t.Errorf("english prompt:\n%s", en)
	}
}

func TestBuildPromptKeepsOnlyRecentTurns(t *testing.T) {
	p := BuildPrompt(HandoffInput{Session: failed503(), Items: turnsOf(10), Turns: 3, MaxChars: 10000, Lang: "zh"})
	if strings.Contains(p, "instruction-7") || !strings.Contains(p, "instruction-8") || !strings.Contains(p, "instruction-10") {
		t.Errorf("want turns 8..10 only:\n%s", p)
	}
	if !strings.Contains(p, "最近 3 轮") {
		t.Error("the heading must say how many turns were kept")
	}
}

func TestBuildPromptTruncates(t *testing.T) {
	long := strings.Repeat("长", 5000)
	items := []Item{{Role: "user", Kind: "text", Text: "HEAD" + long + "TAIL"}, {Role: "assistant", Kind: "text", Text: "HEAD" + long + "TAIL"}}
	p := BuildPrompt(HandoffInput{Session: failed503(), Items: items, Turns: 6, MaxChars: 60000, Lang: "zh"})
	if utf8.RuneCountInString(p) > 6000 {
		t.Errorf("per-message caps not applied: %d runes", utf8.RuneCountInString(p))
	}
	if !strings.Contains(p, "HEAD") || !strings.Contains(p, "TAIL") || !strings.Contains(p, "[cut]") {
		t.Error("a cut message keeps its head and tail")
	}
}

func TestBuildPromptBudget(t *testing.T) {
	// 20 turns of ~400 runes each against a 2000 rune budget: the newest turns win and the total stays bounded.
	var items []Item
	for i := 1; i <= 20; i++ {
		items = append(items, Item{Role: "user", Kind: "text", Text: fmt.Sprintf("U%02d", i) + strings.Repeat("x", 200)},
			Item{Role: "assistant", Kind: "text", Text: fmt.Sprintf("A%02d", i) + strings.Repeat("y", 200)})
	}
	body, kept := excerpt(groupTurns(items), 20, 2000, "zh")
	if utf8.RuneCountInString(body) > 2100 {
		t.Errorf("excerpt is %d runes for a 2000 budget", utf8.RuneCountInString(body))
	}
	if kept == 0 || kept >= 20 || !strings.Contains(body, "U20") || strings.Contains(body, "U01") {
		t.Errorf("kept %d turns; want the newest only:\n%s", kept, body)
	}
	// One huge newest turn alone is cut to the budget instead of dropping everything.
	big := []Item{{Role: "user", Kind: "text", Text: strings.Repeat("z", 1400)}, {Role: "assistant", Kind: "text", Text: strings.Repeat("w", 1700)}}
	body, kept = excerpt(groupTurns(big), 6, 1000, "zh")
	if kept != 1 || utf8.RuneCountInString(body) > 1100 {
		t.Errorf("kept %d, %d runes", kept, utf8.RuneCountInString(body))
	}
}

func TestBuildPromptWithoutText(t *testing.T) {
	p := BuildPrompt(HandoffInput{Session: failed503(), Turns: 6, MaxChars: 5000, TranscriptPath: "/t.jsonl", Lang: "en"})
	if !strings.Contains(p, "No readable conversation text") || !strings.Contains(p, "/t.jsonl") {
		t.Errorf("empty history:\n%s", p)
	}
	if strings.Contains(BuildPrompt(HandoffInput{Session: failed503(), Turns: 6, MaxChars: 5000, Lang: "en"}), "transcript (") {
		t.Error("no transcript line without a path")
	}
}

func TestBuildPromptIsDeterministic(t *testing.T) {
	in := HandoffInput{Session: failed503(), Items: turnsOf(4), Turns: 3, MaxChars: 3000, Lang: "zh", TranscriptPath: "/t"}
	if BuildPrompt(in) != BuildPrompt(in) {
		t.Fatal("same conversation, different prompt")
	}
}
