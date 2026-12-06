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

// Projector 是调用期事实投影器：把调用入参投影成额外的匹配 label，
// 让规则能按入参内容（而不是只看工具静态 label）选择处置动作。
//
// 入参是已通过 MCP schema 校验的 JSON；实现不得修改入参，返回的 map 由调用方接管。
//
// 两条硬性规矩：
//   - 返回的键必须带 `k8s.` 前缀：投影结果与工具静态 label（含内置 name/pkg）
//     混在一张表里匹配，前缀隔开两个来源，避免投影键意外覆盖静态 label。
//   - 必须在首次 Handlers()/Start() 之前注册：悬空校验只在 build 期跑一次，
//     build 之后再注册既不校验工具是否存在，也不会让已经完成的启动失败。
type Projector func(args json.RawMessage) map[string]string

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
