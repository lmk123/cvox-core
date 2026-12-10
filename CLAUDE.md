# CLAUDE.md

此文件为 Claude Code 在此代码库中工作时提供指导。

## 项目

cvox-core 是 Claude Code 语音提醒插件 cvox 的运行时（Go 单二进制）。插件本身在 cc-plugins 仓库的 `plugins/cvox/`，它的 hook 调用本项目编译出的二进制。本项目只负责：读 hook 事件 → 判断要不要提醒 → 语音播报。不做桌面通知、不安装 hook、不读写 Claude 的 settings。

## 构建与测试

```bash
go test ./...
go build -o cvox-core .
echo '{"hook_event_name":"Stop","cwd":"'"$PWD"'"}' | ./cvox-core notify
goreleaser check
goreleaser release --snapshot --clean --skip=publish   # 产物在 dist/
```

## 源码结构

- `main.go` — 子命令分发：`notify`、`--version`。`notify` 用 `recover` 兜底，永远 `os.Exit(0)`。
- `internal/options/` — 从 `CLAUDE_PLUGIN_OPTION_<KEY>` 读插件选项，布尔值宽松解析。
- `internal/notify/`
  - `notify.go` — `Run`：读 stdin、解码、事件映射、静音判断、debug 日志、拼消息、播报。
  - `mute.go` — PermissionRequest 内置静音名单。
  - `stopmute.go` — Stop 内置静音规则（`stopMuteReason`、`scanTurn`）。
  - `pending.go` — 第 4 条用的会话标记（`$CLAUDE_PLUGIN_DATA/pending-sessions/`）。
  - `tts.go` — TTS 命令构建与执行。
  - `debuglog.go` — debug 日志。
- `internal/locale/` — 内置文案 `Locales`、`ResolveLanguage`、`DetectLanguage`、`Resolve`（auto 探测 + 缓存）。
- `internal/project/` — `{project}` 取值：`.cvox.yml` → git 主仓库目录名 → 目录名。

## 和插件的接口约定（两个仓库共用，改动必须两边同步）

- 二进制名 `cvox-core`（Windows 为 `cvox-core.exe`）。子命令：`notify`（从 stdin 读 hook JSON）、`--version`。
- `notify` 永远以退出码 0 结束，所有错误 fail-open（不响，debug 开启时写日志），不能让 hook 报错。stdin 是终端时直接返回。
- 选项来自环境变量 `CLAUDE_PLUGIN_OPTION_<KEY>`（userConfig 的 key 转大写）：

  | key | 类型 | 默认值 |
  | --- | --- | --- |
  | `language` | string | `"auto"`（auto = 探测系统语言；否则按 en / zh-cn / ja / ko 归一化，不支持的回退 en） |
  | `permission_enabled` | boolean | `true` |
  | `permission_message` | string | `""`（空 = 用 language 对应的内置文案） |
  | `stop_enabled` | boolean | `true` |
  | `stop_message` | string | `""` |
  | `debug` | boolean | `false` |

  环境变量缺失（或为空）时用默认值。布尔值宽松解析（`true`/`false`/`1`/`0`，大小写不敏感，忽略首尾空白），解析不了用默认值。userConfig 的布尔值写进环境变量的具体格式文档没说，由插件那边实测。消息首尾空白会被去掉，只剩空白等同于空。
- 消息支持 `{project}` 占位符。
- 其他环境变量：`CLAUDE_PLUGIN_DATA`（缓存、日志和会话标记目录，可能没有）、`CLAUDE_PROJECT_DIR`（项目根目录，可能没有）、`CLAUDE_CODE_HOST_SESSION_ID`（Claude Desktop 给每个本地会话设的会话 id `local_<uuid>`，不是插件设的，可能没有）。
- 项目级配置：可选的项目根 `.cvox.yml`，只有一个字段 `project`：

  ```yaml
  # cvox: the project name spoken in Claude Code voice notifications.
  project: <名字>
  ```

- Release：推 `vX.Y.Z` tag 后 GitHub Release 里发裸二进制（不打包）和 sha256 的 `checksums.txt`。产物名 `cvox-core_<版本号不带v>_<os>_<arch>`，Windows 加 `.exe`，os 取 darwin/linux/windows，arch 取 amd64/arm64。下载地址 `https://github.com/lmk123/cvox-core/releases/download/v<版本>/<产物名>`。改 `.goreleaser.yaml` 的 `name_template` 就是改接口。

## 关键设计结论

### 事件与开关

- `PermissionRequest` → 权限提醒，`Stop` → 任务完成提醒，其他事件忽略。只挂 PermissionRequest 而不挂 Notification：CLI 和 Desktop 的权限框都触发 PermissionRequest，CLI 额外触发 Notification（`permission_prompt`），两个都挂会在 CLI 里双响。
- 子 agent（Agent 工具）结束只触发 `SubagentStop`，不触发 `Stop`，无需处理。
- 解码 stdin 时容忍 `json.UnmarshalTypeError`（Go 仍会填好其他字段），某个字段类型不对只让用到它的规则失效，不丢掉整个事件；语法错误（如截断的 JSON）则整个事件不响。
- 判断顺序：静音规则只在对应提醒开启或 debug 开启时评估（关闭的 Stop 提醒不读 transcript）；debug 日志记录所有收到的事件（含被忽略、被关闭、被静音的）；只有真要播报时才解析语言和项目名（自定义消息不含 `{project}` 时不找项目名，有自定义消息时不探测语言）。

### PermissionRequest 内置静音名单（`mute.go`）

- `PermissionRequest` 在工具进入权限流程时触发，早于对话框出现。Claude Desktop 的 Preview 工具会被自动批准、从不显示对话框，但 hook 仍然触发。hook 输入没有字段能区分「真实确认 vs 自动批准」（只有 `tool_name`/`tool_input`/`permission_suggestions`，且 `permission_suggestions` 是否存在与对话框是否出现不相关，甚至相反），所以只能按 `tool_name` 匹配名单静音。
- 语法：单数组，仅 `*` 通配，`!` 前缀否定，后匹配项胜出（镜像 Claude Code 权限规则）。
- 当前覆盖 `mcp__Claude_Preview__*` 和 `mcp__Claude_Browser__*`（同一套工具在新旧 MCP server 名下的两个命名空间），各自否定 `preview_start`（它确实会弹确认框）。如果发现别的 Preview 工具也弹框，加 `"!mcp__Claude_Browser__preview_xxx"`。
- 已知缺口：Browser 工具操作用户还没允许的站点时会请求用户允许，这个确认也被静音。hook 输入看不出站点是否已允许，按名字取消静音又会让每次自动批准的浏览器操作都响，保留现状。
- 内置、不暴露配置。debug 日志原因 `muted=tool`。

### Stop 内置静音（`stopmute.go`）

Stop 只在会话真正在等用户时才提醒，以下四种情况静音：

1. Stop 输入的 `background_tasks` 里有 `type == "subagent"` 且 `status == "running"` 的条目 —— 会话只是暂停，后台 subagent 结束后会自动唤醒它。后台 shell（`type == "shell"`）和未知类型不算：dev server、watch 进程会一直 running 到会话结束，按它们静音会让之后每次 Stop 都没声音。`background_tasks` 在 `hookInput` 里保持 `json.RawMessage` 单独解码，形状不对只让这条规则失效。原因 `background_tasks`。
2. 当前会话是 Claude Desktop 开出的子会话，且本轮不是用户亲手发起的。Desktop 子会话的 Stop 输入没有任何标记（无 `agent_id`），只能读 `transcript_path`：
   - 「真实 user prompt」即发起一轮的条目：`type == "user"`、`message.content` 不含 `tool_result` 块，且非 `isMeta`，或是带 `turnOrigin` / `origin.kind` 的 `isMeta` 条目。subagent hand-back 唤醒的轮由 meta 条目发起（`isMeta: true`、`turnOrigin: "peer"`、`promptSource: "system"`、`origin.kind: "peer"`，origin 里还有 `from`、`handback: true`）；Desktop 在 prompt 旁边写的 system-reminder 等伴随 meta 条目也带同一个 `promptId`，但实测（本机全部 transcript，274 条）都没有 `turnOrigin`/`origin`/`promptSource`、带 `turnCompanion: true`，不能简单去掉 isMeta 过滤。subagent 的 transcript（`agent-*.jsonl`，不触发 Stop）里还见过轮次中途注入的 meta 消息（「…sent a message while you were working」），带 `origin.kind`（`coordinator`、`task-notification`）但没有 `turnOrigin`/`promptSource`；同样形状若出现在会话 transcript 里会被当成带该 `promptId` 的后续 prompt，来源判定不是自动，照常提醒（fail-open，有意不收窄）。不用 `turnPromptId` 判断：hand-back 之后的 task-notification 条目没有它。`[Request interrupted by user]` 是非 meta、三个字段都没有的条目，算真实 prompt，来源未知照常提醒。
   - 第一条真实 user prompt 的 `turnOrigin == "host_synthetic"` 即子会话（正文以 `<system-reminder>` 开头，不可靠，不看正文）。找到它之前遇到含 `"user"` 但解码失败的行，说明分不清哪条才是第一条，照常提醒。
   - 本轮来源：用 Stop 的 `prompt_id` 匹配条目 `promptId` 找到真实 prompt。有 `turnOrigin` 就只看它：只有已知自动来源（`host_synthetic`、`task_notification`、`peer`）静音；`human`、`sdk`（Claude Desktop 里手打的斜杠命令）以及任何未知值都照常提醒。没有 `turnOrigin` 时，只有 `promptSource == "system"` 且 `origin.kind` 是已知自动来源（`task-notification`、`peer`，和 queued_command 共用一张表）才算自动，其余照常提醒。实测 2.1.335 里 hand-back 之后紧跟写入的 task-notification 条目（非 meta）没有 `turnOrigin`，只有 `promptSource: "system"` 和 `origin.kind: "task-notification"`（同版本其他 task-notification 都带 `turnOrigin: "task_notification"`）；手打的 prompt 是 `promptSource: "sdk"`、`origin.kind: "human"`。这种条目实测（本机全部 transcript，2 条）都带 `queueTranscriptOnly: true`，只是写进 transcript 的记录，后面没有 assistant 回复也没有 Stop，通知内容随下一条 prompt 送达，所以还没有 Stop 匹配到过它；这条回退是为它哪天真的发起一轮准备的。`origin` 单独解码，形状不对只让这个回退失效。
   - 同一个 `promptId` 可能被多轮共用：实测 Claude Desktop 里不经过队列（前面没有 `queue-operation` 条目）发出的 prompt 会沿用上一轮的 `promptId`（Stop 输入的 `prompt_id` 是否也沿用未核实，按沿用处理），这时 Stop 属于其中最后一轮。所以匹配后还要看之后带同一 `promptId` 的真实 prompt（跳过 `tool_result` 行和伴随 meta 条目，来源判定同上）：任何一条不是已知自动来源就照常提醒，这样的行解码失败也照常提醒；第 3、4 条只看最后一条及其之后的内容。
   - 轮次中途插入的消息记为 `type == "attachment"`、`attachment.type == "queued_command"` 的条目：`attachment.origin.kind` 是已知自动来源（`task-notification`、`peer`）的不影响判定；用户中途打的字实测为 `origin.kind == "human"`，照常提醒；没有 `origin` 或 kind 没见过也当作用户插话，照常提醒（fail-open）。
   - 原因 `child_session`。
3. 任何会话（主会话也算）里，本轮来源是已知自动来源、中途没插入用户消息（判定同第 2 条），并且本轮成功开出了一个会回头唤醒自己的 Desktop 会话：
   - 本轮有 `type == "assistant"` 条目里的 `tool_use`，`name` 是 `start_session` 或以 `__start_session` 结尾（`restart_session` 不算），`input.wake_when_done == true`。只认 `assistant` 条目：`api-request-blob` 条目也会重复带 tool_use 块。
   - 为什么要求 `wake_when_done == true`：start_session 工具说明写的是本地会话结束一轮后，应用不论是否设置它都会唤醒父会话，但本机真实 transcript 里成功的 start_session 全都带了 `wake_when_done: true`，没有不带也会唤醒的实例。不要求它会扩大静音范围，不符合「宁可多响」，所以不带的启动照常提醒。
   - 只认本项目里的本地启动：`input.target` 缺失或是 `"local"`，且没有 `cwd`/`host`/`preset`。云端会话不会回头唤醒；新会话的目录从没在 Claude Desktop 打开过时应用也不唤醒父会话，开到别的目录、SSH 主机或已保存环境的会话可能就是这样，判断不了，照常提醒；没见过的 `target` 值同样照常提醒。
   - 按 `tool_use_id` 配对的 `tool_result`（`type == "user"` 条目里）不是 `is_error`，且文本（字符串，或数组里第一个 `text` 块）以 `Started session` 开头。
   - 典型场景：主会话被上一轮子会话的回报唤醒（`host_synthetic`；subagent hand-back 是 `peer`），开出下一轮后停下，下一轮结束还会唤醒它。原因 `session_pending`；子会话同时满足第 2、3 条时报 `child_session`。
   - 照常提醒：没开新会话的总结轮、转告子会话提问的轮、应用拒绝开会话改为提卡片的轮（结果不是 `Started session`）、`wake_when_done` 缺失或不是布尔 `true`、`input` 解码失败、云端/别的目录/SSH/已保存环境、结果报错、有 tool_use 没 tool_result（被中断）、用户亲手发起（`human`/`sdk`）的轮。
4. 任何会话（主会话也算）里，本轮来源是已知自动来源、中途没插入用户消息（判定同第 2 条），本轮是被它开出的 Desktop 会话的回报唤醒的，并且回报里的每个会话都还会自己再跑一轮：
   - 场景：子会话一轮结束时还有后台命令在跑（`run_in_background` 的 lint、build、同步等），应用照样回报「finished a turn」并唤醒父会话，父会话只说一句「它还在跑，等它结束」就停下。子会话的后台命令结束后会自己接着跑一轮，那一轮结束时应用会再唤醒父会话。实测（本机 transcript）17 个这样的父会话轮次里，16 个之后被同一个子会话再次唤醒（另 1 个是用户直接在子会话里打字）；所有回报里，子会话刚结束那一轮的来源有 `host_synthetic` 370 次、`task_notification` 19 次、`peer` 1 次，即后台任务唤醒子会话的那一轮结束后，应用同样会唤醒父会话。
   - 父会话的唤醒 prompt（`host_synthetic`，正文是字符串）里没有结构化字段说明子会话还有后台任务；`Linked sessions now` 里的状态（`idle`/`done`）也区分不了，做完的子会话也常是 `idle`。所以由子会话自己的 Stop 记下：Claude Desktop 给每个本地会话的 CLI 进程设了环境变量 `CLAUDE_CODE_HOST_SESSION_ID=local_<uuid>`，正是父会话回报里的 id；官方 hooks 文档写明 hook 进程继承父进程环境。
   - 标记（`pending.go`）：每次 Stop 评估规则时算出本会话是否 pending，pending 就写 `$CLAUDE_PLUGIN_DATA/pending-sessions/<id>`（空文件，看 mtime），否则删掉。pending 指以下任一：`background_tasks` 里有 running 的 subagent；本轮是已知自动来源（判定同第 2 条），且本轮满足第 3 条；本轮是已知自动来源，`background_tasks` 里有 running 的 shell，且本轮没调用 wrap_up 工具。wrap_up 的判定：`assistant` 条目里 tool_use 的 `name` 是 `wrap_up` 或以 `__wrap_up` 结尾（Claude Desktop 的 `mcp__ccd_turn__wrap_up`），只看最后一个带该 prompt_id 的真实 prompt 之后。没有 `CLAUDE_PLUGIN_DATA`、没有 id、id 不匹配 `^local_[0-9A-Za-z-]+$`（防路径穿越）时不读不写；写、删失败记 `error=`。
   - 为什么 shell 要加 wrap_up 条件：单看 running shell，会把「做完了但留着 dev server」当成没做完（第 1 条不认 shell 也是这个原因）。Claude Desktop 让做完一轮工作的会话调用 wrap_up 收尾。实测子会话的自动轮里，之后再没自己醒来的 363 轮有 357 轮调了 wrap_up；之后被自己的后台任务唤醒接着干的 25 轮一轮都没调。不要求是本轮启动的 shell：实测有子会话第一次停下时开着 3 条后台命令，两条跑完后它醒来又停下，剩下那条是上一轮开的，父会话第二次被唤醒时也应静音。
   - 父会话一侧：在本轮 prompt（最后一个带该 prompt_id 的真实 prompt）的正文（字符串或 text 块）里找每个 `you started (<id>) ` 后面的措辞。每一条都是 `finished a turn.` 或 `finished a turn (…).`（括号里是 branch、PR，第一个 `)` 后紧跟句号），并且每个 id 的标记都存在、mtime 在 24 小时内且不在未来，就静音，原因 `child_pending`。以下都照常提醒：有一条是别的措辞（实测还有 `finished a turn and then reported that it was waiting on the user`，有 branch 时这句接在括号后面，所以不能只看 `finished a turn (` 前缀；还有 `was stopped before its turn …`）、id 不合法、任一会话没有新鲜标记。这里要求「全部」而不是「任一」：有会话做完了或在等用户时宁可多响。
   - 时序：插件的 Stop hook 是 `async: true`，子会话写标记和应用唤醒父会话同时进行；父会话这一轮至少要一次模型调用（实测 Stop 比唤醒晚 3 秒以上），而写标记只要几毫秒，赶不上时只是照常响。子会话的后台命令很快跑完，又结束一轮删掉了标记，父会话那次 Stop 才到 → 照常响，之后再被唤醒时还会再响（多响）。
   - 会话在 pending 状态下被关掉会留下标记文件。只有收到这个 id 的回报时才读它，而回报之前那个会话的 Stop 一定会重写它，所以无害；24 小时上限兜底。
   - 同时满足第 2 或第 3 条时报 `child_session` / `session_pending`。照常提醒：没有回报的轮（task-notification 等）、回报附在用户消息上的轮（`human`）、中途有用户插话的轮。

- 主会话被 task-notification / 子会话消息 / subagent hand-back 唤醒后停下的那一轮照常提醒（用户在等；主会话首条 prompt 是 `human`，不适用第 2 条），除非满足第 3 或第 4 条。
- **全部 fail-open**：`turnOrigin`、回报措辞、`CLAUDE_CODE_HOST_SESSION_ID` 都是未文档化的内部细节，transcript 读不到、字段缺失、JSON 坏、找不到对应条目、`turnOrigin` 是没见过的值、回报措辞没见过、标记缺失或过期，都照常提醒。宁可多响，不可漏响。
- **性能**：`bufio.Reader.ReadBytes` 流式读（不用 `bufio.Scanner`，含图片的超长行会超出 token 上限）；第 2、3、4 条共用 `scanTurn` 一次扫描；不含 `"user"` 字节的行在匹配前不做 JSON 解码；首条真实 prompt 之后、匹配到 `prompt_id` 之前只解码含该 prompt_id 的行；本轮 prompt 不是已知自动来源就立即返回；匹配后读完文件尾（Stop 属于最新一轮），只解码含 `"queued_command"`、`start_session`、`wrap_up"` 字节的行、含待配对 `tool_use_id` 的行，以及含该 prompt_id 和 `"user"` 但不含 `"tool_use_id"` 的行；回报只在匹配到的 prompt 行含 `you started (` 字节时才解析。约 6 MB transcript 最坏情况约 2 ms（`BenchmarkTurnScan`）。
- 未核实：Desktop 本地子会话运行时是否出现在父会话的 `background_tasks` 里。
- 未核实：以 fork 方式开出的子会话，transcript 是否复制父会话历史。如果会，第一条真实 prompt 是父会话的 `human`，子会话会被当成主会话照常提醒（只是多响）。
- 已知缺口（第 3 条）：Claude Desktop 在连续很多次子会话回报都没有用户消息后不再自动唤醒会话。若这正好发生在一次被 `session_pending` 静音的 Stop 之后，整条链停下时不会有任何提醒。上限值在 transcript 里看不到，无法据此判断，不处理。
- 已知缺口（第 4 条）：子会话没调 wrap_up 就停下、又留着永不结束的 shell（如 dev server），之后也不会自己醒来 → 父会话这次被 `child_pending` 静音，之后也不会再被唤醒，整条链不响。实测子会话自动轮里不调 wrap_up 又不再自己醒来的只有 6 轮，还要同时有 running shell 才会出现。第 3 条的唤醒上限缺口同样适用于第 4 条。
- 已知缺口（第 2 条）：应用不会被开到别的目录（从没在 Claude Desktop 打开过）、SSH 主机或已保存环境的子会话唤醒父会话（第 3 条因此对这类启动照常提醒），也不会被用户自己启动的子会话（比如点开父会话提的任务卡片）唤醒，但这类子会话自己的自动轮仍按第 2 条静音，子会话做完时不会有任何提醒。子会话的 transcript 里看不出自己是怎么开出来的，无法判断，不处理。

### TTS（`tts.go`）

- macOS `say` / Linux `espeak` / Windows SAPI（PowerShell `System.Speech`）。Linux 上 PATH 里没有 `espeak` 而有 `espeak-ng` 时改用 `espeak-ng`（Debian/Ubuntu 的 `/usr/bin/espeak` 在单独的兼容包里，只装 espeak-ng 没有它；两者参数相同）。
- Windows 的消息通过环境变量 `CVOX_MSG` 传入脚本：PowerShell 的 `-Command` 不会把后续参数绑定到 `$args`，而且这样消息不经过 PowerShell 解析。
- `say`/`espeak`/`espeak-ng` 在消息前加 `--`，防止以 `-` 开头的自定义消息被当成选项。
- 单次播报 30 秒超时；同步等待播报结束。

### 语言（`internal/locale`）

- `ResolveLanguage` 归一化：小写、`_`→`-`、去掉 `.UTF-8`/`@xxx` 后缀，先精确匹配再按主语言匹配，所有中文变体 → `zh-cn`，不支持的回退 `en`。
- `DetectLanguage`：macOS 读 `defaults read -g AppleLanguages` 取第一个受支持项，Windows 读 `(Get-UICulture).Name`，都失败时按 `LC_ALL` → `LC_MESSAGES` → `LANG` 取第一个已设置的值（跳过 `C`/`POSIX`；第一个已设置的值即生效 locale，不支持也不再往后找）。先看系统 UI 语言，因为 Claude Desktop 这类 GUI 应用常常没有 `LANG`，终端的 `LANG` 也可能与系统语言无关。
- `auto` 的探测结果缓存在 `$CLAUDE_PLUGIN_DATA/detected-language`，24 小时过期（按 mtime；mtime 在未来也算过期），原子写入（临时文件 + rename）。没有 `CLAUDE_PLUGIN_DATA` 就每次探测；缓存内容不是受支持的语言代码就重新探测。探测命令失败（报错或 5 秒超时）时靠环境变量回退得到的结果只用于本次、不写缓存，否则一次 PowerShell 慢启动就会把回退语言（GUI 应用没有 `LANG` 时是 `en`）记一整天。Linux 等没有探测命令的系统同理：环境变量每次现读、不写缓存（读它几乎不花时间，不同 `LANG` 的进程也不会互相覆盖）。

### 项目名（`internal/project`）

- 取值顺序：`.cvox.yml` 的 `project` → 从 git 推断的主仓库目录名 → 目录名。不能直接用 cwd 的目录名，否则 Desktop worktree（目录名形如 `frosty-burnell-ed71e8`）会念错。
- 候选目录依次是 `CLAUDE_PROJECT_DIR`、stdin 的 `cwd`（缺失时用进程 cwd），去空去重；三个来源各自按这个顺序找，所以最后的回退是 `CLAUDE_PROJECT_DIR` 的目录名（没有才用 cwd 的）。
- `.cvox.yml` 用 `gopkg.in/yaml.v3` 解析，只读 `project`（首尾空白去掉），其他字段忽略；文件不存在、解析失败或 `project` 为空都静默回退。
- git 推断纯读文件，不起子进程：从目录往上找最近的 `.git`。`.git` 是目录 → 所在目录就是主仓库；`.git` 是文件 → 读 `gitdir:`（相对路径按 `.git` 文件所在目录解析），再读 gitdir 下的 `commondir`（相对路径按 gitdir 解析）得到主仓库的 git 目录：名为 `.git` 取其父目录名，裸仓库 `<name>.git` 取 `<name>`，其他隐藏目录（如 `.bare`）取父目录名。没有 `commondir`（submodule、`--separate-git-dir`）说明这个检出本身就是主检出，取它自己的目录名。`.git` 文件读不了或格式不对 → 回退到目录名。

### debug 日志（`debuglog.go`）

- 写到 `$CLAUDE_PLUGIN_DATA/debug.log`（目录不存在会创建；没有这个环境变量或写不了就写 stderr），不写进项目目录。
- 每行：RFC3339 时间、`event=<hook_event_name>`、`tool=<tool_name>`、`cwd=<解析后的 cwd>`，被静音规则拦下的行尾带 `muted=<reason>`（`tool`/`background_tasks`/`child_session`/`session_pending`/`child_pending`）。被吞掉的错误（含 `notify.Run` 里 recover 到的 panic）记为 `error="..."`。只记这几个已解析字段，不记 `tool_input`、prompt 等内容。
- 超过 1 MiB 时改名为 `debug.log.1`（覆盖旧的）再新建。

## 规范

- 用户可见内容（CLI 输出、README.md）用英文；CLAUDE.md 用中文。
- 修改代码后确认 CLAUDE.md 和 README.md 是否需要更新；改接口约定要同步 cc-plugins 的 `plugins/cvox/`。
