[English](README.md) · [插件开发](../../docs/plugin-development.zh-CN.md)

# MCP 人工确认

普通和受托调用都在原始 `tools/call` 会话中发起 `elicitation/create`。客户端向本次调用的真实用户展示操作。只接受 `{"action":"accept","content":{"approve":true}}`。取消、超时、连接中断、能力缺失和无效答复都会阻止执行。插件没有 HTTP 确认接口，也不管理聊天应用的密钥。

## 配置

按 `audit → whitelist → confirm → spill` 的顺序安装需要的插件。令牌准入先于插件。普通模式下插件自带 `request_authorization` 工具。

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

发起人必须有可信身份。可选的 `allow_requesters_env` 指向逗号分隔的业务 ID 列表。指定的环境变量缺失时启动失败，值为空时拒绝所有需要确认的调用。普通请求会展示投影摘要或脱敏参数，模型提供的 `_meta.purpose` 仅供参考。

## 限时免确认

用户明确要求自主执行时，模型可立即调用 `request_authorization`，一次提交多个工具原名和各自的用途。

```json
{"scope":"tools","tools":[{"name":"scale","purpose":"调整副本数"},{"name":"notify","purpose":"通知负责人"}]}
```

`{"scope":"global"}` 覆盖本服务当前及将来的全部工具。`{"scope":"revoke"}` 撤销授权。每次变更均独立询问本人。服务端通过 MCP 表单要求本人填写正整数 `authorization_hours`。飞书提供 1h、6h、12h、24h、3d、7d 及自定义小时数，确认后开始计时。最长一个月，按北京时间计算，月末取下月最后一天。申请全局授权时会提示可以只授权部分工具。新授权替换原范围，使用不会续期。拒绝、超时或无效选择保持原状。

范围按令牌配置名和可信发起人 ID 隔离，覆盖不同会话、参数和写操作。授权汇聚入口会覆盖它的全部成员。仅跳过命中规则的人工确认，审计标记为 `confirm.enforced_by=authorization`。准入、白名单和禁止规则仍逐次检查。投影失败与受托调用不复用授权。`infra_only` 模式不注册此工具。

默认授权只在当前进程内有效。多副本或需要重启保留时，在 `[confirm]` 下配置 `authorization_dir`，指向此服务各副本共享且支持原子重命名的专用目录。提前创建目录，同一运行用户读写，建议权限 `0700`。读取失败时恢复逐次确认。授权文件只含范围和起止时间，过期即失效，重新授权时覆盖，撤销时删除。

也可以为各副本设置 `MCP_AUTHORIZATION_REDIS_ADDR` 和服务独占的 `MCP_AUTHORIZATION_REDIS_PREFIX`，通过 `MCP_AUTHORIZATION_REDIS_USERNAME` 和 `MCP_AUTHORIZATION_REDIS_PASSWORD` 认证。只使用可信且限制键访问权限的 Redis。Redis 与 `authorization_dir` 互斥。授权键设置固定有效期，读取失败时恢复逐次确认，写入失败时报错。

## 客户端和受托调用

建议使用 MCP 2025-11-25 有状态 Streamable HTTP。客户端声明 `elicitation.form`，转发 SSE 和 `Mcp-Session-Id`，在同一会话中回答必填的布尔字段 `approve`。仅给可信客户端发放令牌，客户端负责核实操作者。无会话的独立读取可继续使用。多副本需配置属主路由或会话亲和。

受托令牌通过 `[tokens.a2a]` 绑定 `issuer`、`agent_id`、`service`、`secret_env` 和授权范围。签名密钥和 Bearer 分开配置，均至少 32 字节。服务核验 `_meta["infra.example.com/confirm"].context` 中的身份、受众、期限和参数摘要。受托写操作即使没有命中规则也需要确认。入口 Agent 展示已绑定参数，返回前核验权限并消费一次性授权。专用实例设置 `infra_only = true` 可拒绝未签名调用。旧配置的 `url` 仅用于兼容解析。

## 审计

插件记录决定、摘要哈希、执行结果和副本。外层 audit 可读取 `confirm.decision`、`confirm.enforced_by`、`confirm.rule`、`confirm.reason`、`confirm.title`、`confirm.operator` 和 `confirm.replica`。受托操作的 `confirm.token` 为操作 ID。未命中且无需确认的调用跳过这些字段。

用 `InstallWithGrant(r, func(id, tool string) bool { ... })` 为具体身份和解析后的工具名单独授权。whitelist 和 confirm 应使用同一个并发安全的回调。即使全局名单为空，单独授权仍有效。调用仍须通过 token 鉴权、身份检查、拒绝规则及所需的本人确认。
