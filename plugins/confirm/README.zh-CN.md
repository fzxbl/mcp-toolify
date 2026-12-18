[English](README.md) | 简体中文

[返回中文根 README](../../README.zh-CN.md) ｜ [插件开发文档](../../docs/plugin-development.zh-CN.md)

# confirm —— 人工确认插件（同步、fail-closed）

插件在执行命中 `[confirm]` 选择器的工具和所有受托写操作前**同步等待**。普通调用由本地飞书应用发卡并处理回调。受托调用通过 MCP 请入口应用联系发起人，工具还要向授权决定服务领取一次性凭证。拒绝、超时或校验失败均停止执行。

- 链上位置：安装顺序 `audit → confirm → spill`，confirm 在 spill 之前（更外层）。
  通用的 Registry、安装生命周期和插件顺序契约见[插件开发文档](../../docs/plugin-development.zh-CN.md)。
- 仅处理 token-authz 放行的调用。`deny` 仍是硬拒绝，confirm 不会把它变成可确认。`tools/list` 不受影响。
- 被拒绝的调用带插件名 `confirm` 返回，会被最外层的 audit 记录。

## 由入口 Agent 带外确认

为每个 Runtime 单独发放 HTTP bearer 与独立随机签名密钥。使用 `[tokens.a2a]` 将 token 绑定到固定的 `issuer`、`agent_id`、`service`、`url` 和 `secret_env`。密钥至少 32 字节。`[[tokens.a2a.scopes]]` 逐项列出 `tool`、`skill_id`、`resource`、`effect` 和可选的顶层字符串参数 `bindings`。写工具必须登记 `capability=write`，只读工具登记 `capability=read`。执行前仍须用业务规则核对最终资源、操作和用户权限，尤其是动态工具。禁止让可执行任意子命令的入口沿用只读标签。

受托 token 不信任身份头、固定用户或 `trust_meta_identity`。Runtime 在 `_meta["infra.example.com/confirm"].context` 下发送对本次工具、参数摘要、授权和发起人的签名。基座验证后才向白名单和审计提供用户身份。入口根据经签名验证的工具名和参数展示操作。需要确认时，参数超过 8192 字节直接拒绝。避免为参数含敏感信息的操作配置通用确认。

在 `[confirm]` 中设置 `infra_only = true`，即可省去工具端的飞书密钥与卡片回调。混合部署时，普通令牌保留原来的无状态传输和本地回调。受托令牌使用 [MCP 2025-11-25 Streamable HTTP](https://modelcontextprotocol.io/specification/2025-11-25/basic/transports) 和 [Elicitation](https://modelcontextprotocol.io/specification/2025-11-25/client/elicitation)。

1. 客户端在初始化时声明 `elicitation.form`，云登录还需 `elicitation.url`。每次受托调用使用独立会话。后续请求携带相同的 Bearer 和 `Mcp-Session-Id`，发往同一副本。Go SDK 在空闲 5 分钟后回收会话。
2. 插件在当前 `tools/call` 内发起 `elicitation/create`。只有表单返回 `{"action":"accept","content":{"approve":true}}` 才尝试领取决定。客户端缺少能力、用户取消、回答内容错误均终止调用。云登录使用带独立 `elicitationId` 的 URL 模式，接受打开链接后仍需云端换证，操作确认单独进行。
3. 领取是本服务的授权检查，位于 MCP 协议之外。插件向末跳 Runtime 的 `POST /v1/confirmations/{operationId}/claim` 提交 `operationId` 和 `digest`，附上原始签名委托 `X-Confirm-Context` 与服务凭据 `Bearer base64url(HMAC-SHA256(secret, "confirm-service-v1"))`，base64url 无填充。使用 HTTPS 或服务网格双向 TLS。
4. 只有匹配本次操作号及摘要、状态为 `CONFIRMED`、用途为 `EXECUTE` 且仍有效的回执能放行。领取失败或结果不明时停止执行，禁止重试领取或更换操作号重放。

### 异步业务审批

工具处理器通过 `runtime.OperationID(ctx)` 获取本次已验证的操作号，非受托调用返回空串。先在业务端按操作号幂等建单，持久化操作号、申请人、单号及递增版本。建单后在 `structuredContent.a2aProgress` 返回如下对象。

```json
{"operationId":"<原操作号>","revision":1,"ticketId":"T-123","approval":"pending","execution":"pending"}
```

业务端有进展时向预配置的同一 Runtime `POST /v1/operations/{operationId}/progress`，正文为相同结构的对象，使用上述派生服务凭据。每次变更增加 `revision`，重试沿用原版本。`approval` 取 `pending/approved/rejected`，`execution` 取 `pending/succeeded/failed`。用户确认和业务审批分开记录，结果不明时先查单。业务团队负责执行业务变更并回报状态，插件不推断结果。

## 配置

受托专用实例在完成 `[tokens.a2a]` 配置后使用以下确认策略。插件会拒绝无签名的工具调用。启用 `infra_only` 时，不可同时配置本地飞书凭据、接收人元数据或回调转发。

```toml
[confirm]
infra_only = true
confirm = ["capability=write"]
on_error = "deny"
```

普通或混合部署使用本地飞书配置。

```toml
[confirm]
confirm              = ["risk=high"]          # 需要人工确认的标签选择器；任一命中即拦截；不得为空
app_id               = "cli_xxx"              # 飞书应用 ID
app_secret_env       = "FEISHU_APP_SECRET"    # 存放 app secret 的环境变量名
card_encrypt_key_env = "FEISHU_CARD_KEY"      # 存放卡片回调 Encrypt Key 的环境变量名
identity_type        = "open_id"              # open_id（默认）| user_id | union_id
timeout              = "300s"                 # 等待确认的时长；省略取 300s
allow_requesters_env = "CONFIRM_ALLOW_REQUESTERS" # 可选：存放发起人白名单的环境变量名
```

### 字段

- `confirm`：选择器列表，语法同其他插件的选择器。空列表、含空白条目、语法错误都会让启动失败
  （装了插件却不拦任何工具没有意义）。
- `app_id`：飞书应用 ID。
- `app_secret_env` / `card_encrypt_key_env`：只填**环境变量名**，密钥不进配置文件。未配置名字、
  或环境变量未设置/为空，启动失败。
- `identity_type`（默认 `open_id`）：接收人 ID 类型，只能是 `open_id`、`user_id`、`union_id`。
- `timeout`（默认 `300s`）：duration 字符串，必须大于 0。
- `allow_requesters_env`（可选）：存放发起人白名单的**环境变量名**。变量值是逗号分隔的发起人 ID，
  使用业务 Subject.ID，例如 `alice,bob`；每项去掉首尾空白，空项跳过，区分大小写。
  - 不配（或配成空串）：不启用白名单，行为与以前一致。
  - 配了但变量未设置：启动失败，防止名字拼错导致白名单悄悄失效。
  - 变量设置为空：名单为空，所有要发卡的调用一律拒绝，启动时打一条 Warn。
  - 只作用于需要确认的调用，包括未命中规则的受托写入：不在名单内直接拒绝、不发卡，
    审计事件 `enforced_by = allowlist`。`deny` 规则仍会拒绝。名单内的人仍要本人点「同意」。
  - 放在 ConfigMap 里时，改完需重启 Pod 才生效（环境变量只在进程启动时读取）。

写错任何一项都让启动失败，不会静默取默认值。

### 本地飞书回调转发（`[[confirm.forward]]`）

多个服务可以共用同一个飞书卡片回调地址。由按钮 `value.ns` 决定谁来处理：命中某条 `[[confirm.forward]]`（且不等于本插件自己的 `ns`）就转发，否则本地决策。只有通过验签和解密的回调才会被转发；未鉴权或解不开的回调会先被拒绝。

```toml
[[confirm.forward]]
ns = "vecli"
upstream = "http://127.0.0.1:8888/vecli/feishu/callback"   # mode 省略即 raw

[[confirm.forward]]
ns = "dsh"
upstream = "http://agent-runtime.ai-ops.svc.cluster.local:3090/feishu/card-callback"
mode = "plaintext"
```

- `ns`：按钮 `value.ns` 里的命名空间。不能重复，也不能与本插件自己的 `ns` 相同。
- `upstream`：完整的 `http(s)` URL，含路径。
- `mode`（默认 `raw`）：
  - `raw`：原样反代加密 body 与 `X-Lark-*` 签名头，接收方需持同一 encrypt_key 复验。失败回 502。
  - `plaintext`：转发解密后的**未签名**明文 JSON，不带 `X-Lark-*` 头，带 `X-Confirm-Forwarded: 1`。超时 2.5 秒，不跟随重定向。失败（不可达、超时、非 2xx）回 200 加错误 toast（`操作未送达，请稍后重试`），卡片保持不变。接收方无法验证请求来源，只应用于网络路径可信、只做低风险操作的内部服务。
- 转发请求带 `X-Confirm-Forwarded: 1`；已带该头的回调不会再转发，防止环路。

## 本地飞书确认注意事项

1. **fail-closed**：超时、任何异常（发卡失败、回调验签失败等）、取不到发起人身份，一律按
   **拒绝**处理，工具不会执行。
2. **`identity_type = user_id` 需要飞书应用开通 user_id 权限**，否则回调里的操作人 ID 为空，
   每次确认都会被拒绝。`open_id` 不需要额外权限。
3. **进程重启会丢失在途审批**：重启时未决的请求以拒绝结束，需调用方重新发起。
4. **同一工具「读放行、写仅白名单」**：用投影器把入参投影成事实（如 `k8s.op`），让规则只对写操作
   命中 confirm（如 `when = "k8s.op in (create,update,delete)"`），再配 `allow_requesters_env`。
   读操作不命中规则直接放行；写操作只有白名单内的人能收到卡片并确认执行。

## 审计字段

每次确认决定（同意、卡片拒绝、超时、`deny` 规则、`on_error`、白名单拒绝、身份为空）都会
写进 `Call.Meta`，外层的 audit 插件会把它们记进 `Event.Meta`。未命中任何规则的放行调用不写。
值为空的字段不写（例如 `deny` 规则没有 `confirm.operator`、`confirm.token`）。

| 键 | 内容 |
|----|------|
| `confirm.decision` | `approved` / `rejected` / `timeout` / `denied` |
| `confirm.enforced_by` | `config:rule[N]`、`config:selector "…"`、`on_error`、`allowlist`、`delegation:write` |
| `confirm.rule` | 命中的规则表达式 |
| `confirm.reason` / `confirm.title` | 命中原因、渲染后的卡片标题 |
| `confirm.operator` | 在卡片上操作的人 |
| `confirm.token` / `confirm.replica` | 受托调用记录决定服务返回的凭证 ID。普通调用记录确认 token 和处理副本 |

- audit 必须装在 confirm 之前（更外层）才能读到这些键。
- audit 对单个值限 256 字节，超长的 reason/title 会被截断。
- confirm 自己仍会输出一行 JSON 审计日志（`[mcp] confirm: {...}`），不装 audit 的部署也有记录。
- 普通调用的客户端在 `_meta.purpose` 里给了调用目的时，卡片在参数行之前多一行 `plain_text` 的「调用目的（模型自述）」
  （≤ 300 字节，随按钮 value 回传，点击后的结果卡保留），JSON 审计日志带 `purpose` 字段，
  audit 的 `Event.Purpose` 同样记录。它由模型填写，只供审批人参考。
- Go 代码里可以用导出常量读取，例如 `confirm.MetaDecision`。

## 本地飞书回调配置

- **回调配置为「明文 + 签名」**：飞书后台的卡片回调不要开启加密。`card_encrypt_key_env`
  只用于签名校验，回调体本身不加密。
- **回调地址**：在飞书开放平台后台登记
  `<公网地址>/<挂载前缀>/plugin/confirm/callback`，例如 `/mcp/plugin/confirm/callback`。
  该路由是公开路由，靠签名校验保护。
- **发起人身份必须来自可信身份通道**（请求头，或请求 `_meta`），未配置独立接收人时内容必须是 `identity_type`
  对应类型的 ID，这样 `Subject.ID` 才有值。没有身份就无从推送卡片，该调用被拒绝。

配置 `recipient_meta_key = "feishu_{identity_type}"` 开启独立接收人，例如 `identity_type = "open_id"` 读取 `feishu_open_id`。只有基座从可信 token 的同一请求元数据解析出业务身份时才允许使用，网关必须覆盖两个身份。白名单、审计仍使用 Subject.ID，回调使用接收人。省略配置保持原行为。
