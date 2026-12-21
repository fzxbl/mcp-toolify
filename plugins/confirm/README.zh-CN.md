[English](README.md) · [插件开发](../../docs/plugin-development.zh-CN.md)

# MCP 人工确认

普通和受托调用都在原始 `tools/call` 会话中发起 `elicitation/create`。客户端向本次调用的真实用户展示操作。只接受 `{"action":"accept","content":{"approve":true}}`。取消、超时、连接中断、能力缺失和无效答复都会阻止执行。插件没有 HTTP 确认接口，也不管理聊天应用的密钥。

## 配置

按 `audit → whitelist → confirm → spill` 的顺序安装需要的插件。令牌准入先于插件。确认只拦截工具调用，工具列表保持不变。

```toml
[confirm]
confirm = ["capability=write"]
allow_requesters_env = "MCP_ALLOWED_USERS"
timeout = "300s"
on_error = "confirm"

[[confirm.rule]]
when = "risk=forbidden"
action = "deny"
reason = "此环境禁止该操作"

[[confirm.rule]]
when = "risk=high"
action = "confirm"
reason = "高风险操作"
title = '{{index . "name"}}'
```

显式规则优先于简写，按声明顺序取首个匹配项。空 `when` 匹配所有工具。规则的 `reason` 必填，`title` 可以使用 Go 文本模板。投影失败时默认请求确认，设置 `on_error="deny"` 可直接拒绝。受托调用投影失败一律拒绝。

发起人必须有可信身份。可选的 `allow_requesters_env` 指向逗号分隔的业务 ID 列表。指定的环境变量缺失时启动失败，值为空时拒绝所有需要确认的调用。名单内用户仍须逐次确认。普通请求会展示投影摘要或脱敏参数，模型提供的 `_meta.purpose` 仅供参考。

## 客户端和受托调用

建议使用 MCP 2025-11-25 有状态 Streamable HTTP。客户端声明 `elicitation.form`，转发 SSE 和 `Mcp-Session-Id`，在同一会话中回答必填的布尔字段 `approve`。仅给可信客户端发放令牌，客户端负责核实操作者。无会话的独立读取可继续使用。多副本需配置属主路由或会话亲和。

受托令牌通过 `[tokens.a2a]` 绑定 `issuer`、`agent_id`、`service`、`secret_env` 和授权范围。签名密钥和 Bearer 分开配置，均至少 32 字节。服务核验 `_meta["infra.example.com/confirm"].context` 中的身份、受众、期限和参数摘要。受托写操作即使没有命中规则也需要确认。入口 Agent 展示已绑定参数，返回前核验权限并消费一次性授权。专用实例设置 `infra_only = true` 可拒绝未签名调用。旧配置的 `url` 仅用于兼容解析。

## 审计

插件记录决定、摘要哈希、执行结果和副本。外层 audit 可读取 `confirm.decision`、`confirm.enforced_by`、`confirm.rule`、`confirm.reason`、`confirm.title`、`confirm.operator` 和 `confirm.replica`。受托操作的 `confirm.token` 为操作 ID。未命中且无需确认的调用跳过这些字段。

用 `InstallWithGrant(r, func(id, tool string) bool { ... })` 为具体身份和解析后的工具名单独授权。whitelist 和 confirm 应使用同一个并发安全的回调。即使全局名单为空，单独授权仍有效。调用仍须通过 token 鉴权、身份检查、拒绝规则及所需的本人确认。
