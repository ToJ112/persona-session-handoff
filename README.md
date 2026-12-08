# 会话交接 · session-handoff

Persona 扩展。Claude Code 会话在 AsterGate 等上游遇到 **503 / 过载** 或 **额度冷却** 时，**不走 `--resume`**，而是在同一台电脑、同一目录**新开一个干净会话**，让它读取原对话信息继续工作。这样避开跨账号 `--resume` 的签名/风控风险，也不会被脏会话卡死。

## 它做什么

1. **发现**：订阅 `agent.changed`，收到后重新读取该会话的行（`GET /api/v1/sessions`），识别 Claude Code 会话的：
   - `turn_error_kind == usage_limit`、`turn_error_code` 为 `rate_limited` / `upstream_unavailable`、`stop_cause` 为 `usage_limit` / `transient_error`；
   - 或错误文本匹配 `503`、`529`、`overloaded`、`service unavailable`、`no available account`、`429`、`quota`、`rate limit`、`cool-down` 等。
   - 登录失效、Key 错误等「新会话也解决不了」的错误不会触发。
   - 事件只是提示（重启会丢），所以另有一个 `poll_seconds` 间隔的兜底扫描；超过 6 小时的旧错误不会提醒。
2. **确认**：发现后同时发两条（可在设置里改成只发一种）：
   - **通知**，带「新开接管」按钮。按钮会直接调用扩展的 `ui.action`，点一下就开始接管。
   - **待你处理卡片**（`POST /api/v1/decisions`），选项「新开接管 / 忽略」。
3. **接管**：确认后 `POST /api/v1/sessions`（`machine_id`、`cwd`、`launcher`、`prompt`，**不带 `resume_session_id`**）新开会话，并把交接 prompt 作为第一条消息发出。
4. **手动**：侧边栏页面「会话交接」随时可对任意 Claude 会话（报错中或运行中）点「新开接管」，可选目标启动器，并显示最近交接记录。

### 为什么两条确认通道

`decisions.raise` **没有回调**：扩展只能 `GET /api/v1/decisions/{id}` 轮询答案，hub 不会把用户的点击推给扩展。所以：

- 通知按钮走 `ui.action`，是**即时**通道；
- 待你处理卡片靠扩展每 5 秒轮询答案，是**延迟 ≤5 秒**的通道；
- 两条通道和页面按钮共用同一个「待确认」状态，只有最先到的一个会真正开会话，其余得到「已经处理过了」，卡片也会被撤回。
- 即使通知/卡片发送失败，待确认项仍会出现在侧边栏页面里。

### 防重复 / 防抖

- 同一会话**同一报错轮次**（会话 + 错误类型 + 错误文本 + 额度重置时间）只提醒一次，重启后也不会重复（状态存在数据目录的 `state.json`）。
- 同一会话在 `cooldown_minutes`（默认 30）内不再因为新的轮次提醒。
- 并发的 `agent.changed` 事件在同一把锁里原子地检查并登记，不会重复发。

## 交接 prompt

不依赖任何摘要模型，由代码拼装，同样的对话得到同样的文本：

- 原任务标题、工作目录、原会话 ID、**原 transcript 路径**（来自 `GET /api/v1/sessions/{mid}/{sid}/info`，让新会话按需读取细节）、交接原因（503 / 额度冷却 + 错误文本）；
- 最近 `recent_turns` 轮的「用户指令 + 助手回复」（`GET …/items?turns=N`；只取文本，工具调用和思考过程不带；单条用户消息 ≤1500 字、助手回复 ≤1800 字，超长保留头尾；总量不超过 `max_context_chars`，超出时丢最早的轮次）；
- 明确指示：不要重复已完成的工作，先核对 git 状态再从中断处继续；这是新会话，不要 resume；需要细节时只读原记录。

新会话沿用原会话的 `permission_mode`；模型由所选启动器的默认模型决定。

## 设置

| 项 | 默认 | 说明 |
| --- | --- | --- |
| `remind_enabled` | 开 | 遇到 503 / 额度冷却时主动提醒。关闭后手动页面仍可用 |
| `confirm_channel` | `both` | `both` 卡片+通知 / `decision` 仅卡片 / `notify` 仅通知 |
| `recent_turns` | 6 | 带过去的最近轮数（1–30） |
| `max_context_chars` | 12000 | 交接 prompt 中对话摘录的字符上限（2000–60000） |
| `cooldown_minutes` | 30 | 同一会话多久内不再提醒（1–1440） |
| `poll_seconds` | 90 | 兜底扫描间隔（30–3600） |
| `prompt_language` | `zh` | 通知与交接 prompt 的语言（`zh` / `en`） |

## 权限

`permissions.hub`：`agents.read`（读会话、消息、transcript 路径，并接收 `agent.changed`）、`agents.control`（创建会话）、`decisions.raise`（确认卡）、`notify`（通知）、`launchers.read`（手选启动器）。安装时 hub 会让你确认。

> `launchers.read` 的视图不含机器信息，所以「手选启动器」列出的是 hub 上所有可见的 Claude Code 启动器，**无法按机器过滤**。若选了该电脑上不存在的启动器，hub 会拒绝创建（`launcher_missing`），页面会提示错误，原会话不受影响。默认「沿用原会话的启动器」一定在原电脑上存在。

## 构建与打包

需要 Go ≥ 1.24。Persona Go SDK 已随仓库放在 `sdk/go`（和 `personad extension new` 的布局一致，`go.mod` 用 `replace` 指向它），**无需外网、无需改动 Persona Core**。

```bash
go test ./...                 # 单元测试 + 扩展 conformance 测试
./scripts/build.sh            # 产出 bin/session-handoff-<os>-<arch>（静态，Mac 上可交叉编译 Linux）
PLATFORMS="linux-amd64 darwin-arm64" ./scripts/build.sh   # 只编译指定平台
./scripts/package.sh          # 产出 dist/ 下的安装包并打印 sha256
```

`package.sh` 产出：

- `dist/session-handoff-<version>.tar.gz`：四个平台（linux-amd64/arm64、darwin-amd64/arm64）；
- `dist/session-handoff-<version>-linux-amd64.tar.gz`：仅 Ubuntu hub 用的 linux-amd64；
- `dist/session-handoff-<version>-darwin-arm64.tar.gz`：仅 Apple Silicon Mac。

包内含 `persona-extension.json`、`persona-plugin.json`（旧版 hub 读的名字）、`l10n/`、`bin/`。如果装有 `personad`，`personad extension pack . --platforms linux-amd64,darwin-arm64` 也能打出等价的包。

## 安装（在 hub 所在机器上）

```bash
# 1. 把包放到 hub 机器上（例如 Ubuntu hub）
scp dist/session-handoff-0.1.0-linux-amd64.tar.gz hub:/tmp/

# 2. 在 hub 机器上安装（会预览权限并请你确认）
personad extension install file:/tmp/session-handoff-0.1.0-linux-amd64.tar.gz

# 3. 确认已启用、程序在运行
personad extension list
```

之后在 App 的 设置 › 扩展 › 会话交接 里按需调整设置；侧边栏出现「会话交接」页面。升级：安装更高版本号的包即可；卸载：`personad extension uninstall session-handoff`。

开发时可以 `personad extension dev .` 直接挂到本机 hub 上试用，或 `personad extension test .` 用 hub 的检查跑一遍。

## 代码结构

| 文件 | 作用 |
| --- | --- |
| `detect.go` | 报错识别（`Classify`）与报错轮次 key |
| `store.go` | 防抖（`Admit`）、待确认项、交接记录，存于数据目录 `state.json` |
| `prompt.go` | 交接 prompt 拼装与截断（`BuildPrompt`） |
| `service.go` | 提醒、轮询确认卡、接管流程（`Takeover`） |
| `hub.go` | hub HTTP API 客户端（会话、items、info、launchers、创建会话） |
| `page.go` / `text.go` | 侧边栏页面与 UI 动作、中英日文案 |
| `main.go` | 扩展入口：事件、页面、兜底循环 |
| `l10n/` | 中英日翻译（名称、说明、设置项、页面标题） |
