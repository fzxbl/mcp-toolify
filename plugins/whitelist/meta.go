package whitelist

import "github.com/fzxbl/mcp-toolify/runtime"

// whitelist 写进 Call.Meta 的键：只在拒绝时写，供外层 audit 经 Meta 快照记录；
// 名单内放行与未命中 selector 的调用不写。拒绝方与原因另由 runtime.DenyResult 写进
// denied_by / deny_reason（audit 记为 Event.DeniedBy / Event.DenyReason）。
//
// 「插件名.」前缀避免撞名。读取方可以 import 本包拿常量，也可以按字符串约定读。
// audit 对单值限 256 字节，超长的 selector 原文（whitelist.matched）会在 audit 侧被截断。
const (
	MetaDecision = "whitelist.decision" // 固定 denied
	MetaMatched  = "whitelist.matched"  // 首个命中的 selector 原文
	MetaCause    = "whitelist.cause"    // no_identity | not_in_list
)

// 拒绝原因分类，写进 MetaCause。
const (
	CauseNoIdentity = "no_identity" // 取不到调用人身份
	CauseNotInList  = "not_in_list" // 调用人不在名单内
)

// writeDenyMeta 把一次拒绝的判据写进 call.Meta；SetMeta 在 Meta 为 nil 时自动初始化，不碰其他键。
func writeDenyMeta(call *runtime.Call, matched, cause string) {
	call.SetMeta(MetaDecision, "denied")
	call.SetMeta(MetaMatched, matched)
	call.SetMeta(MetaCause, cause)
}
