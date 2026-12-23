# figma-mcp

面向多 Agent（**Codex / Gemini / Antigravity**）并发使用的轻量、高稳定 **Figma MCP** 服务（macOS 优先）。

核心目标：
- **绕过 Figma REST API 免费版限流**：通过本地 Figma Desktop 插件 + WebSocket 桥直接读写画布，零 API Key、零额度限制。
- **多 Agent 并发不冲突**：采用 **单 Hub 守护进程 + 多 stdio Proxy** 架构，三个 Agent 同时开启或重启互不影响，Figma 插件始终保持唯一长连接。
- **专为画 App 原型优化**：精简暴露 **10 个高杠杆工具**，核心写入依赖带自动字体加载、降级与异常回滚的 `figma_execute`。
- **工程级稳定性**：协议版本校验、端口池自动回退、心跳保活与指数退避重连、按 `file_key` 串行队列、硬超时与载荷截断、`stdio` 零日志污染。

> **架构借鉴**：
> - `gethopp/figma-mcp-bridge`：干净的双端解耦结构与 `file_key` 多文件路由
> - `RamenSV/figma-mcp-go`：Go 单二进制零运行时依赖 + 免费本地插件路线
> - `southleft/figma-console-mcp`：端口自动回退、自动重连、`figma_execute` 执行引擎
> - `GLips/Figma-Context-MCP`：上下文压缩裁剪，避免撑爆 Agent 上下文

---

## 一、架构设计

```mermaid
flowchart LR
    C["Codex (MCP stdio)"] --> P1["figma-mcp proxy"]
    G["Gemini (MCP stdio)"] --> P2["figma-mcp proxy"]
    A["Antigravity (MCP stdio)"] --> P3["figma-mcp proxy"]

    P1 & P2 & P3 -- "Unix Socket (~/.figma-mcp/hub.sock)" --> H["figma-mcp hub (Single Daemon)"]
    H -- "WebSocket localhost:19450-19459 (IPv4+IPv6)" --> UI["Figma Plugin UI (hidden iframe)"]
    UI -- "postMessage" --> W["Figma Plugin Main (code.ts)"]
    W --> F["Figma Plugin API (Canvas)"]
```

### 运行角色（单一 Go 二进制）

| 子命令 | 说明 |
| :--- | :--- |
| `figma-mcp`（默认） | `stdio` MCP Proxy。启动时检测 `hub.sock`；若不存在，通过 `flock` 互斥自动在后台拉起 `figma-mcp hub` |
| `figma-mcp hub` | 单例守护进程。监听 Unix Socket（给多个 Proxy 用）与本地 WebSocket 端口池 `19450-19459`（给 Figma 插件用） |
| `figma-mcp hub stop` | 优雅停止正在运行的 Hub |
| `figma-mcp doctor` | 诊断输出：Hub PID/状态、Unix Socket、监听的 WS 端口、已连接文件、最近日志 |
| `figma-mcp version` | 打印版本与协议版本 |

### Hub 生命周期策略（macOS）

- 随首个 Proxy 自动后台拉起（通过 `~/.figma-mcp/hub.lock` 防止并发双启）。
- 只要有任一 Proxy 或 Figma 插件保持连接，Hub 常驻运行。
- 当 **Proxy 连接数 = 0 且插件连接数 = 0** 持续空闲 **10 分钟** 后自动退出并清理 `hub.sock` / `hub.json`，下次 Agent 调用时自动重启。
- 元信息写入 `~/.figma-mcp/hub.json`（含 `pid`、`ws_port`、`socket_path`、`protocol_version`、`started_at`）。
- 所有结构化日志统一写入 `~/.figma-mcp/hub.log`，**绝不向 `stdio` stdout 写入非 MCP 内容**。

---

## 二、技术栈

- **Go 服务端**（`go 1.26`）：
  - MCP 协议：`github.com/mark3labs/mcp-go`
  - WebSocket：`github.com/gorilla/websocket`
  - 本地 IPC：macOS Unix Domain Socket（`~/.figma-mcp/hub.sock`），行分隔 JSON-RPC
  - 并发控制：`syscall.Flock` 单例锁 + 按 `file_key` 串行命令队列
- **Figma Plugin**（TypeScript）：
  - 无重型框架，纯 TS + 极简 `ui.html`
  - 插件 UI (`iframe`) 维护 WebSocket 客户端（Figma 主沙盒无 WebSocket API）
  - 主线程 (`code.ts`) 负责 RPC 分发、压缩序列化、字体缓存、`execute` 事务沙盒与回滚
  - 插件端单测：Node 内置 `node:test` + Mock `figma` API

---

## 三、通信协议信封

Proxy ↔ Hub 与 Hub ↔ Plugin 共用同一套请求/响应信封：

```json
// Request
{
  "id": "req_01J...",
  "protocol_version": "1",
  "file_key": "abc123",
  "op": "get_context",
  "args": { "depth": 3 },
  "timeout_ms": 10000
}

// Response
{
  "id": "req_01J...",
  "protocol_version": "1",
  "ok": true,
  "data": { ... },
  "error": {
    "code": "PLUGIN_DISCONNECTED",
    "message": "No Figma plugin connected. Open Figma Desktop and run the figma-mcp plugin.",
    "hint": "Check `figma-mcp doctor` for Hub/WS port status."
  }
}
```

### 握手消息（Plugin → Hub）

插件连接 WebSocket 后立即发送 `hello`：

```json
{
  "type": "hello",
  "protocol_version": "1",
  "file_key": "abc123",
  "file_name": "My App Prototype",
  "page_name": "iOS Screens"
}
```

- Hub 校验 `protocol_version`，不匹配时立即返回明确错误并关闭连接，避免静默不兼容。
- 相同 `file_key` 重连时自动顶替旧连接并清理旧句柄。
- 心跳：每 `10s` 发送 `ping` / `pong`；插件端断线后按 `500ms → 1s → 2s → 5s` 指数退避自动重连，并自动扫描 `19450-19459` 端口范围发现 Hub。

### 标准错误码

| 错误码 | 含义 |
| :--- | :--- |
| `PROTOCOL_MISMATCH` | 插件或 Proxy 与 Hub 的协议版本不一致 |
| `PLUGIN_DISCONNECTED` | 当前无任何已连接的 Figma 插件 |
| `FILE_NOT_FOUND` | 指定的 `file_key` 未连接 |
| `TIMEOUT` | 单次请求超过 `timeout_ms`（不阻塞 Hub） |
| `PAYLOAD_TOO_LARGE` | 载荷超过上限 |
| `SCRIPT_ERROR` | `figma_execute` 脚本执行失败（已触发逆序回滚并返回结构化报告） |
| `STALE_REVISION` | 写操作传入的 `expected_revision` 与当前文件 `revision` 不一致（拒绝执行，未触碰画布） |
| `INVALID_PARAMS` | 参数缺失或非法 |
| `INTERNAL_ERROR` | 服务端内部异常（已 recover，不影响进程存活） |

---

## 四、10 个核心 MCP 工具

所有工具在返回前均经过体积保护；未连接插件时返回清晰可操作的指引，不抛出未捕获异常。

| # | 工具名 | 用途 | 关键参数 | 默认超时 |
| :--- | :--- | :--- | :--- | :--- |
| 1 | `figma_status` | 返回 Hub 状态、已连接文件列表、默认活动文件、当前页与选中概览 | 无 | 5s |
| 2 | `figma_set_active_file` | 切换默认目标 `file_key`（后续工具可省略 `file_key`） | `file_key` (必填) | 5s |
| 3 | `figma_get_context` | 读取指定节点或当前页的**精简压缩设计树**（保留布局/尺寸/Auto Layout/填充/描边/圆角/字体/文本） | `node_id?`, `depth?` (默认 3), `file_key?` | 10s |
| 4 | `figma_get_selection` | 获取用户当前在 Figma 中框选节点的精简结构 | `depth?` (默认 3), `file_key?` | 10s |
| 5 | `figma_get_tokens` | 读取本地 Paint / Text / Effect 样式及 Variables（含 collections 与 modes） | `file_key?` | 10s |
| 6 | `figma_screenshot` | 导出 PNG 截图并**默认存盘**到 `~/.figma-mcp/screenshots/`；同时返回本地路径与 MCP `image` base64 内容 | `node_id?`, `scale?` (默认 2), `output_path?`, `return_image?` (默认 true), `file_key?` | 30s |
| 7 | `figma_execute` | **主力画图工具**：在插件沙盒执行 `async function(figma, helpers)`，支持语法预检、轻量 `helpers`（含 `snapshot`）、自动字体加载/降级、失败逆序回滚 | `code` (必填), `expected_revision?`, `file_key?` | 30s |
| 8 | `figma_update_nodes` | 批量修改节点的常用属性（文本、位置、宽高、显隐、名称、纯色填充、圆角） | `updates` (必填数组), `expected_revision?`, `file_key?` | 15s |
| 9 | `figma_delete_nodes` | 按 `node_id` 列表安全删除节点 | `node_ids` (必填数组), `expected_revision?`, `file_key?` | 15s |
| 10 | `figma_export_assets` | 批量导出 PNG/SVG/JPG/PDF 资源到本地目录 | `node_ids` (必填), `format?` (默认 `svg`), `scale?` (默认 2), `output_dir?`, `file_key?` | 30s |

### `figma_execute` 内置 `helpers` 与回滚契约

脚本运行环境提供 `(figma, helpers)`：
- `helpers.ensureFonts(families)`：加载字体并做内存缓存；目标字体缺失时自动降级到 `Inter` / `PingFang SC` 并记录 warning。
- `helpers.createFrame(opts)`：创建 Frame 并自动调用 `track(node)`。
- `helpers.createText(opts)`：自动预加载字体后创建 TextNode 并调用 `track(node)`。
- `helpers.applyAutoLayout(frame, opts)`：设置 `layoutMode`、`padding`、`itemSpacing`、主/交叉轴对齐。
- `helpers.track(node)`：手动登记新建节点以便失败回滚与结果汇总。
- `helpers.snapshot(node)`：轻量备份已有节点的常用属性（位置/尺寸/可见性/填充/描边/Auto Layout/文本等），脚本抛错时按 LIFO 逆序还原。
- `helpers.hexToRgb(hex)`：`#RRGGBB` 转 Figma `{ r, g, b }`（0–1）。

**事务边界与回滚保证**：
- **语法预检**：执行前先编译 `AsyncFunction`；若存在语法错误，零写入直接返回 `SCRIPT_ERROR` 与语法修复指引。
- **L1 新建节点逆序回滚（LIFO）**：通过 `helpers.createFrame` / `createText` / `track` 或 `figma.currentPage.children` 新增的节点，在异常时按逆序逐个 `try/catch` 调用 `remove()`；单个节点删除失败不会中断后续回滚，失败 ID 收集在 `failed_node_ids`。
- **L2 已有节点保护（`snapshot` / clone-on-write）**：修改已有节点前推荐调用 `helpers.snapshot(node)`（或先 `clone()` 新建副本改完再替换旧节点）。
- **结构化返回**：
  ```json
  {
    "ok": false,
    "rolled_back_count": 2,
    "rollback": {
      "status": "complete",
      "removed_nodes": 2,
      "failed_node_ids": [],
      "untracked_mutation_warning": false
    },
    "next_action": "All newly created nodes were rolled back in LIFO order. Fix the script error and retry figma_execute."
  }
  ```
  当出现 `status: "partial"`、语法错误或字体缺失时，`next_action` 会给出对应场景的明确下一步操作建议。

---

## 五、稳定性与边界保障

1. **串行写队列 + per-file `revision` 乐观锁**：
   - Hub 按 `file_key` 维护 `cmdMu` 串行队列，保证同一时间只有一个命令进入 Figma 插件线程。
   - 每个已连接文件维护递增 `uint64 revision`（初始为 `1`），仅在写操作（`figma_execute` / `figma_update_nodes` / `figma_delete_nodes`）**成功**后 `+1`；失败回滚不递增。
   - 所有读工具（`figma_get_context` / `figma_get_selection` / `figma_get_tokens` / `figma_status` 的 `connected_files`）返回当前 `revision`。
   - 写工具可选传 `expected_revision`（类似 Redis `WATCH`）：不传保持兼容；传入且与当前值不一致时直接拒绝、不碰画布，并返回 `STALE_REVISION` 与重新读取再重试的指引。
   - **多 Agent 协作建议**：尽量采用 **“单主写、多辅读”**（例如由一个主 Agent 负责写入画布，其余 Agent 只读上下文与截图做评审），避免频繁触发重试。
2. **硬超时保护**：每个请求携带独立 `context.WithTimeout`；超时仅返回 `TIMEOUT`，不阻塞队列后续请求，也不影响其他文件。
3. **载荷大小上限**：
   - `figma_get_context` / `figma_get_selection` 默认最大返回 **64KB** JSON，超限自动截断并附带 `truncated: true` 与下钻提示。
   - WebSocket 单条消息上限 **16MB**（预留高清截图 base64）。
4. **Panic 恢复**：Hub IPC handler、WS reader、MCP tool handler 均包裹 `recover()`，单次异常记录堆栈到 `hub.log` 并返回 `INTERNAL_ERROR`。
5. **路径安全**：`figma_screenshot` 与 `figma_export_assets` 自动创建父目录，拒绝空路径，并对导出文件名做非法字符清理（防路径穿越）。

---

## 六、目录结构

```text
figma-mcp/
├── cmd/figma-mcp/main.go          # 单一 CLI 入口（proxy / hub / hub stop / doctor / version）
├── internal/
│   ├── protocol/                  # 信封、错误码、协议版本、Hello/Heartbeat 类型
│   ├── config/                    # ~/.figma-mcp 路径、端口范围、超时与默认配置
│   ├── hub/                       # 单例 flock、Unix Socket 服务、WS 桥、file_key 队列、空闲退出
│   ├── proxy/                     # Auto-spawn Hub、Unix Socket 客户端
│   ├── mcpserver/                 # 10 个 MCP 工具注册与参数/返回值映射（含 screenshot 落盘）
│   └── doctor/                    # 诊断报告收集
├── plugin/
│   ├── manifest.json              # Figma Desktop 本地插件清单
│   ├── package.json               # TS 构建与 node:test 单测脚本
│   ├── tsconfig.json
│   ├── ui.html                    # 隐藏 iframe WS 客户端、端口扫描、指数退避重连
│   └── src/
│       ├── types.ts               # 插件端类型定义
│       ├── serializer.ts          # 节点树压缩序列化与 64KB 截断
│       ├── execute.ts             # helpers、字体缓存/降级、事务回滚执行器
│       ├── handlers.ts            # 10 个工具对应的 RPC 命令分发器
│       └── code.ts                # Figma 插件主入口（visible: false 静默运行）
├── skills/
│   └── figma-prototype/
│       └── SKILL.md               # Agent 画原型最佳工作流与并发约定（可软链全局安装）
├── Makefile                       # build / test / clean
├── go.mod
└── README.md
```

---

## 七、测试策略（TDD）

所有功能先写失败测试（RED），再写最小实现（GREEN），最后重构：

1. **Go 单元与集成测试（`go test -race ./...`）**
   - `internal/protocol`：信封编解码、错误构造、版本校验
   - `internal/config`：路径解析、默认值、端口范围
   - `internal/hub`：
     - `flock` 单例互斥与端口自动回退（模拟首端口被占用）
     - 插件握手（正常、版本不匹配拒连、同 `file_key` 顶替旧连接）
     - 活动文件切换（默认选首个、`set_active_file`、断开回退）
     - 按 `file_key` 串行队列（并发请求有序执行不交错、不同文件可并行）
     - 请求超时返回 `TIMEOUT` 且不堵塞后续请求
     - 空闲自动退出机制
   - `internal/proxy`：自动连接、错误透传、Hub 不可用时的启动/重试行为
   - `internal/mcpserver`：全部 10 个工具的 schema 注册、参数校验、`figma_screenshot` 存盘与 `return_image` 开关、`figma_export_assets` 落盘与文件名安全清理、未连接插件时的友好错误返回
   - `internal/doctor`：离线/在线状态诊断输出
2. **Plugin TS 单测（`npm --prefix plugin test`）**
   - `serializer.test.ts`：字段裁剪、深度限制、64KB 截断提示
   - `execute.test.ts`：字体缓存与缺失降级、`createFrame`/`createText`/`applyAutoLayout`、异常时新建顶层节点自动 `remove()` 回滚、正常返回新建节点摘要
   - `handlers.test.ts`：全部 RPC 命令路由、未知命令报错、`update_nodes`、`delete_nodes`、`get_tokens`、`screenshot`、`export_assets`

---

## 八、多 Agent 接入配置（macOS）

编译安装：

```bash
make build
sudo cp bin/figma-mcp /usr/local/bin/figma-mcp
```

在 Figma Desktop 中加载插件：`Plugins → Development → Import plugin from manifest...` → 选择 `plugin/manifest.json`。

### Codex（`~/.codex/config.toml`）

```toml
[mcp_servers.figma]
command = "/usr/local/bin/figma-mcp"
```

### Gemini CLI（`~/.gemini/settings.json`）

```json
{
  "mcpServers": {
    "figma": {
      "command": "/usr/local/bin/figma-mcp",
      "args": []
    }
  }
}
```

### Antigravity

在 MCP 配置中新增 `figma`，命令指向 `/usr/local/bin/figma-mcp`（无需参数）。

> **上下文占用与后续演进备注（2026-12-23）**：10 个工具常驻 Schema 实测仅 `~1,359` tokens（占 128k–200k 窗口 < 1%），当前阶段保持常开即可；若后续使用频率降低、希望进一步压缩常驻上下文，可按需临时关闭（如 Codex 设 `enabled = false`），或演进为 **CLI 子命令 + Skill 按需触发** 模式。

---

## 九、开发与构建命令

```bash
make test          # 运行 Go (-race) 与 Plugin TS 全部测试
make build         # 编译 bin/figma-mcp 与 plugin/dist/code.js
./bin/figma-mcp doctor
```

---

## 十、方案对比与 Token 消耗实测

### 1. 与参考项目 / 官方方案的定位对比

| 项目 | 底层架构 | 免费版限流 | 读 / 写能力 | 工具规模 / 技术栈 | 特点 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **`figma-mcp`（本项目）** | Desktop 插件 + 单例 Go Hub + Unix Socket | **无限制**（零 Token） | **全读写**（含 `execute` 事务回滚） | **10 工具** / Go + TS 插件 | 专为多 Agent 并发（Codex / Gemini / Antigravity）与画原型稳定性设计 |
| `GLips/Figma-Context-MCP` | 官方 REST API | 受限（需 Token） | 仅只读 | ~2 工具 / Node.js | 擅长 Design-to-Code 上下文压缩 |
| `figma/mcp-server-guide`（官方） | Remote MCP / Desktop MCP | 免费版读调用约 20 次/月；Desktop 需付费席位 | Remote 可写（Beta）；Desktop 只读 | 官方托管 | 读写不对等，免费版读额度易打满 |
| `gethopp/figma-mcp-bridge` | Desktop 插件 + 本地 WS (`18765`) | 无限制 | 读为主 + 可选基础写 | 精简 / TS | 双端解耦干净，无端口池回退与并发 Hub |
| `RamenSV/figma-mcp-go` | Desktop 插件 + 本地 WS (`1994`) | 无限制 | 全读写 | ~73 工具 / Go | 单文件轻量，但工具偏多且固定端口 |
| `southleft/figma-console-mcp` | Desktop 插件 + 本地 WS (`9223–9232`) | 无限制 | 最强全读写（含 `figma_execute`） | 158+ 工具 / TS | 设计系统全能武器，但全量 Schema 较重 |

### 2. Token 消耗实测（本机真实文件）

> 注：本项目的数字为直接对 `/usr/local/bin/figma-mcp` 与真实连接文件（`DBX 数据库工作台 · UI 与交互原型`）的实测值（按 `~4 chars/token` 估算）；其余方案因未接入官方付费 OAuth，属于基于其公开工具数量与返回结构的**估算参考**。

**本项目实测数据：**
- **常驻 Tool Schema（10 工具 `tools/list`）**：**`5,437` bytes ≈ `1,359` tokens**（单工具 `280`–`794` chars）
- **画布读取（`figma_get_context`）**：
  - `depth=1`：`6,586` bytes（≈ **`1,504` tokens**，`truncated: false`）
  - `depth=2` / `depth=3`：`6,691` bytes（≈ **`1,530` tokens**，`truncated: true`，触发 64KB 保护自动降回 `depth=1`）
- **批量写入（`figma_execute` 创建 4 节点卡片）**：**1 轮调用**完成，返回摘要仅 `~100` tokens

**横向对比：**

| 维度 | `figma-mcp`（**实测**） | 官方 Figma MCP（估算） | `figma-console-mcp`（估算） | `figma-mcp-go`（估算） |
| :--- | :--- | :--- | :--- | :--- |
| Tool Schema 常驻开销 | **~1.4k tokens（10 工具）** | ~1.5k–3k tokens | ~20k–40k+ tokens（158+ 工具） | ~10k–15k tokens（73 工具） |
| 单页/画布读取 | **~1.5k–16k tokens**（裁剪 + 64KB 截断） | ~5k–50k+ tokens（大页面含完整元数据） | 视工具而定（未统一硬截断） | 中等偏高 |
| 画一个复杂卡片/页面 | **1 轮 `execute`** | 远端 `use_figma` 1 轮（卡读额度） | 1 轮 `figma_execute` | 多轮原子调用（**3×–8×** 累计消耗） |
| 免费版读额度限制 | **无限制（0 额度消耗）** | 免费版约 **20 次读/月** | 无限制 | 无限制 |

> **省 Token 小贴士**：`figma_screenshot` 默认 `return_image: true`，单张 2x PNG 视觉输入约 **1k–2k tokens**。仅需确认文件已生成或留作后续引用时，传 `return_image: false` 只返回本地路径即可。
