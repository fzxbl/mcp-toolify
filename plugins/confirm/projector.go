package confirm

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// ErrDanglingProjector 表示某条 projector 注册在一个并不存在的工具上。
// 只在 build 期（OnBuild）判：Install 期还不知道宿主注册了哪些工具。
var ErrDanglingProjector = errors.New("confirm: projector 指向未注册的工具")

// Projection 是一次调用的投影结果。
type Projection struct {
	// Labels 是调用期 label：与工具静态 label 合并（同名时调用期覆盖静态），
	// 参与规则匹配与标题模板。nil 视为投影失败，按 on_error 处置。
	Labels map[string]string
	// Summary 是确认卡的展示文本：非空时替换卡片「参数」行，为空回落入参 JSON 摘要。
	// 原样展示（不脱敏），只去首尾空白并截断。
	Summary string
}

// Projector 是调用期投影器：把调用入参投影成调用期 label 与卡片展示文本，
// 让规则能按入参内容（而不是只看工具静态 label）选择处置动作，也让审批人看到可读的操作描述。
//
// 入参是已通过 MCP schema 校验的 JSON；实现不得修改入参，返回的 Labels 由调用方接管。
//
// 两条硬性规矩：
//   - Labels 的键必须带 `k8s.` 前缀：调用期 label 与工具静态 label（含内置 name/pkg）
//     混在一张表里匹配，前缀隔开两个来源，避免调用期 label 意外覆盖静态 label。
//   - 必须在首次 Handlers()/Start() 之前注册：悬空校验只在 build 期跑一次，
//     build 之后再注册既不校验工具是否存在，也不会让已经完成的启动失败。
type Projector func(args json.RawMessage) Projection

var (
	projectorsMu sync.RWMutex
	projectors   = map[string]Projector{}
)

// RegisterProjector 为工具登记投影器；同名重复注册以后者为准。
// 通常在 init 或 Install 期调用，供生成代码挂上具体的投影逻辑。
func RegisterProjector(tool string, p Projector) {
	projectorsMu.Lock()
	defer projectorsMu.Unlock()
	projectors[tool] = p
}

// LookupProjector 查工具的投影器。
func LookupProjector(tool string) (Projector, bool) {
	projectorsMu.RLock()
	defer projectorsMu.RUnlock()
	p, ok := projectors[tool]
	return p, ok
}

// projectorNames 返回当前登记的全部工具名（排序后，便于稳定地报错与打日志）。
func projectorNames() []string {
	projectorsMu.RLock()
	defer projectorsMu.RUnlock()
	names := make([]string, 0, len(projectors))
	for name := range projectors {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ResetProjectorsForTest 清空注册表，仅测试使用。
func ResetProjectorsForTest() {
	projectorsMu.Lock()
	defer projectorsMu.Unlock()
	projectors = map[string]Projector{}
}
