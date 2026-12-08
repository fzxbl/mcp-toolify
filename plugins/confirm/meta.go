package confirm

import "github.com/fzxbl/mcp-toolify/runtime"

// confirm 写进 Call.Meta 的键：每次决定（同意、拒绝、超时、规则 deny、on_error、白名单、身份为空）
// 都写，供外层 audit 经 Meta 快照记录；未命中规则的放行调用不写。值为空的字段不写。
//
// 「插件名.」前缀避免撞名。读取方可以 import 本包拿常量，也可以按字符串约定读。
// audit 对单值限 256 字节，超长的 reason/title 会在 audit 侧被截断。
const (
	MetaDecision   = "confirm.decision"    // approved | rejected | timeout | denied
	MetaEnforcedBy = "confirm.enforced_by" // config:rule[N] | config:selector "…" | on_error | allowlist
	MetaRule       = "confirm.rule"        // 命中的规则表达式
	MetaReason     = "confirm.reason"      // 命中原因
	MetaTitle      = "confirm.title"       // 渲染后的卡片标题
	MetaOperator   = "confirm.operator"    // 在卡片上操作的人
	MetaToken      = "confirm.token"       // 确认 token，用于和飞书回调对账
	MetaReplica    = "confirm.replica"     // 处理本次确认的副本
)

// writeMeta 把一次决定的事件字段写进 call.Meta；空值不写，落地方据此区分「没有」与「空值」。
func writeMeta(call *runtime.Call, ev confirmEvent) {
	for _, kv := range [...]struct{ k, v string }{
		{MetaDecision, ev.Decision},
		{MetaEnforcedBy, ev.EnforcedBy},
		{MetaRule, ev.Rule},
		{MetaReason, ev.Reason},
		{MetaTitle, ev.Title},
		{MetaOperator, ev.Operator},
		{MetaToken, ev.Token},
		{MetaReplica, ev.Replica},
	} {
		if kv.v != "" {
			call.SetMeta(kv.k, kv.v)
		}
	}
}
