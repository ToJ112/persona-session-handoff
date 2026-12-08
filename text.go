package main

import "strings"

// Lang is a language the page is written in: the hub's three (docs/protocol/i18n.md).
type Lang uint8

const (
	LangEN Lang = iota
	LangZhHans
	LangJA
)

// langOf reads the app's locale ("zh-Hans", "ja-JP", "en"…); anything else is English.
func langOf(locale string) Lang {
	l := strings.ToLower(locale)
	switch {
	case strings.HasPrefix(l, "zh"):
		return LangZhHans
	case strings.HasPrefix(l, "ja"):
		return LangJA
	}
	return LangEN
}

// Text is one string the page shows: a closed set, each in every language (TestEveryTextIsTranslated).
type Text uint8

const (
	TextTitle Text = iota
	TextPending
	TextPendingFooter
	TextNoPending
	TextHandOff
	TextIgnore
	TextTarget
	TextOriginalLauncher
	TextTargetFooter
	TextSessions
	TextSessionsFooter
	TextNoSessions
	TextHistory
	TextNoHistory
	TextNewSession
	TextFailed
	TextBadgeUpstream
	TextBadgeQuota
	TextBadgeRunning
	TextConfirm
	TextStarted
	TextDismissed
	TextAlreadyHandled
	TextUnknownAction
	TextHubError
	TextRemindOff
	TextManual
	TextAuto
	textCount
)

var texts = [textCount][3]string{
	TextTitle:            {"Session handoff", "会话交接", "セッション引き継ぎ"},
	TextPending:          {"Waiting for your confirmation", "等待你确认", "確認待ち"},
	TextPendingFooter:    {"These Claude sessions stopped on a 503 or a quota cool-down.", "这些 Claude 会话因 503 或额度冷却中断。", "これらの Claude セッションは 503 またはクォータのクールダウンで停止しました。"},
	TextNoPending:        {"Nothing waiting", "没有待确认的交接", "確認待ちはありません"},
	TextHandOff:          {"Hand off to a new session", "新开接管", "新しいセッションで引き継ぐ"},
	TextIgnore:           {"Ignore", "忽略", "無視"},
	TextTarget:           {"Launcher for the new session", "新会话的启动器", "新しいセッションのランチャー"},
	TextOriginalLauncher: {"Same as the original session", "沿用原会话的启动器", "元のセッションと同じ"},
	TextTargetFooter:     {"The launcher must exist on the session's computer, or the hub refuses the start.", "所选启动器必须在该会话所在的电脑上存在，否则 hub 会拒绝启动。", "選んだランチャーはそのセッションのコンピューターに存在する必要があります。"},
	TextSessions:         {"Hand off any Claude session", "手动接管任意 Claude 会话", "任意の Claude セッションを引き継ぐ"},
	TextSessionsFooter:   {"Starts a clean session in the same directory; the old one is left untouched. Never uses --resume.", "在同一目录新开干净会话；原会话保持不动，绝不使用 --resume。", "同じディレクトリで新しいセッションを開始します。元のセッションはそのままで、--resume は使いません。"},
	TextNoSessions:       {"No Claude sessions", "没有 Claude 会话", "Claude セッションはありません"},
	TextHistory:          {"Recent handoffs", "最近的交接记录", "最近の引き継ぎ"},
	TextNoHistory:        {"No handoffs yet", "还没有交接记录", "引き継ぎはまだありません"},
	TextNewSession:       {"new session", "新会话", "新セッション"},
	TextFailed:           {"failed", "失败", "失敗"},
	TextBadgeUpstream:    {"503 / overload", "503 / 过载", "503 / 過負荷"},
	TextBadgeQuota:       {"Quota cool-down", "额度冷却", "クォータ制限"},
	TextBadgeRunning:     {"Running", "运行中", "実行中"},
	TextConfirm:          {"Start a clean session that continues this work?", "新开一个干净会话继续这项工作？", "この作業を続ける新しいセッションを開始しますか？"},
	TextStarted:          {"New session started", "已新开接管会话", "新しいセッションを開始しました"},
	TextDismissed:        {"Dismissed", "已忽略", "無視しました"},
	TextAlreadyHandled:   {"Already handled", "已经处理过了", "処理済みです"},
	TextUnknownAction:    {"This action is not available.", "这个操作不可用。", "この操作は利用できません。"},
	TextHubError:         {"Could not read sessions from the hub", "无法从 hub 读取会话", "hub からセッションを読み取れません"},
	TextRemindOff:        {"Automatic offers are off in the settings; the manual list below still works.", "设置里已关闭自动提醒；下面的手动列表仍可使用。", "設定で自動通知はオフです。下の手動リストは使えます。"},
	TextManual:           {"manual", "手动", "手動"},
	TextAuto:             {"auto", "自动", "自動"},
}

func (t Text) In(l Lang) string { return texts[t][l] }
