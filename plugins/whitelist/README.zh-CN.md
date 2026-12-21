[English](README.md) | 简体中文

[返回中文根 README](../../README.zh-CN.md) ｜ [插件开发文档](../../docs/plugin-development.zh-CN.md)

# whitelist —— 按人放行插件（同步、fail-closed）

对标签命中 `[whitelist].tools` 选择器的 `tools/call`，只有调用人（`Subject.ID`）在名单内才执行；
名单外或取不到身份的调用直接拒绝，不调用下游。

- 链上位置：安装顺序 `audit → whitelist → confirm → spill`。whitelist 只做判断、没有副作用，
  放在等待类策略 confirm 之前：名单外的人不会收到确认卡片，名单内的人仍走 confirm。
  通用的 Registry、安装生命周期和插件顺序契约见[插件开发文档](../../docs/plugin-development.zh-CN.md)。
- 只拦已被 token 准入放行、且命中本插件选择器的调用；未命中的工具对所有人放行。
- `tools/list` 不过滤：调用人身份可能来自 `tools/call` 请求的 `_meta`，列表阶段无法按人判断。
  名单外的人能看到受控工具，调用时收到拒绝。

## 配置

```toml
[whitelist]
tools     = ["risk=high", "pkg=billing"]   # 受控工具选择器，多条之间 OR；不得为空
users_env = "MCP_WHITELIST_USERS"          # 存放名单的环境变量名
```

环境变量的值是逗号分隔的调用人 ID，例如：

```text
MCP_WHITELIST_USERS=ou_aaa,ou_bbb,svc-robot
```

### 字段

- `tools`：选择器列表，语法同其他插件的选择器（`= != in(...) notin(...) key !key`，单条内逗号为 AND）。
  空列表、含空白条目、语法错误都会让启动失败。
- `users_env`：只填**环境变量名**，名单不进配置文件。未配置名字，或环境变量**未设置**，启动失败。
  - 每项去掉首尾空白后与 `Subject.ID` 精确比较（大小写敏感）；空项跳过，重复项去重。
  - 环境变量**设置为空串**表示名单为空：受控工具对所有人拒绝，启动时打一条 Warn。
  - 用 `[[tokens]].identity = "fixed:<id>"` 绑定的服务账号，把 `<id>` 写进名单即可。

写错任何一项都让启动失败，不会静默取默认值。

## 处置

| 情形 | 处置 |
| --- | --- |
| 非 `tools/call` | 透传 |
| `tools/call` 未命中任何选择器 | 透传 |
| 命中，取不到调用人身份 | 拒绝：`该工具仅限白名单用户调用，但无法确定调用人身份` |
| 命中，调用人不在名单内 | 拒绝：`该工具仅限白名单用户调用` |
| 命中，调用人在名单内 | 继续执行 |

调用方看到的拒绝文本带 `permission denied: ` 前缀。

## 审计字段

拒绝经 `runtime.DenyResult` 返回，`denied_by` 为 `whitelist`、`deny_reason` 为上表的原因，
audit 插件记进 `Event.DeniedBy` / `Event.DenyReason`。另外以下键写进 `Call.Meta`，audit 记进
`Event.Meta`。只在拒绝时写；名单内放行和未命中的调用不写。

| 键 | 内容 |
|----|------|
| `whitelist.decision` | 固定 `denied` |
| `whitelist.matched` | 首个命中的选择器原文（按 `tools` 配置顺序） |
| `whitelist.cause` | `no_identity`（取不到身份）/ `not_in_list`（不在名单） |

- audit 必须装在 whitelist 之前（更外层）才能读到这些键。
- audit 对单个值限 256 字节，超长的选择器原文（`whitelist.matched`）会被截断。
- Go 代码里可以用导出常量读取，例如 `whitelist.MetaCause`。
- 请求路径不逐条打日志；启动日志只打选择器和名单人数，不打名单内容。

## 与 confirm `allow_requesters_env` 的区别

两者并存，各管各的：

- confirm 的 `allow_requesters_env` 只对「要发卡确认」的调用生效，离不开飞书配置。
- whitelist 用自己的选择器圈定工具，不依赖 confirm，命中即按名单放行或拒绝。

## 部署前提

- **调用人身份必须来自可信身份通道**（可信网关覆写的请求头、请求 `_meta`，或 token 绑定的固定身份），
  `Subject.ID` 才有值。没有身份的受控调用一律拒绝。
- **改名单需重启**：名单在启动时读一次。ConfigMap 注入的环境变量在 Pod 运行期间不会更新，
  修改 ConfigMap 后需滚动重启。

用 `InstallWithGrant(r, func(id, tool string) bool { ... })` 为具体身份和解析后的工具名单独授权。whitelist 和 confirm 应使用同一个并发安全的回调。即使全局名单为空，单独授权仍有效。调用仍须通过 token 鉴权、身份检查、拒绝规则及所需的本人确认。
