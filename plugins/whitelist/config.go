package whitelist

import (
	"fmt"
	"os"
	"strings"

	"github.com/fzxbl/mcp-toolify/selector"
)

// Name 是插件名：参与 required_plugins 检查，也是拒绝时写入的 denied_by。
const Name = "whitelist"

// Config 对应配置文件的 [whitelist] 段。
//
// 用具名字段结构体（基座的配置认领制）：用 map 兜底会让段内拼错的键被判为已解码。
type Config struct {
	Whitelist Section `toml:"whitelist"`
}

// Section 是 [whitelist] 段的字段集。所有错误配置都在 normalize 里失败启动，不静默取默认。
type Section struct {
	// Tools 是受控工具的标签选择器列表，多条之间是 OR；不得为空、不得含空白条目。
	Tools []string `toml:"tools"`
	// UsersEnv 是存放名单的环境变量名，值为逗号分隔的调用人 ID（与 Subject.ID 精确比较）。
	UsersEnv string `toml:"users_env"`

	// 以下由 normalize 填充。
	selectors []selector.Selector
	exprs     []string            // 与 selectors 一一对应的原文（已 TrimSpace），写审计与启动日志用
	users     map[string]struct{} // 总是非 nil；为空表示受控工具对所有人拒绝
}

func (s Section) normalize() (Section, error) {
	// 配置文件里没有 [whitelist] 段时 Section 是零值，也落在这里；文案点明两种可能，
	// 免得运维去找一个本不存在的 tools 行。
	if len(s.Tools) == 0 {
		return s, fmt.Errorf("whitelist: tools 为空（或缺少 [whitelist] 段），装了插件却不拦任何工具")
	}
	s.selectors = make([]selector.Selector, 0, len(s.Tools))
	s.exprs = make([]string, 0, len(s.Tools))
	for i, raw := range s.Tools {
		expr := strings.TrimSpace(raw)
		// 空串按 k8s 语义匹配一切；简写列表里出现空白条目多半是笔误，不当作 catch-all。
		if expr == "" {
			return s, fmt.Errorf("whitelist: tools[%d] 为空白条目", i)
		}
		sel, err := selector.Parse(expr)
		if err != nil {
			return s, fmt.Errorf("whitelist: tools[%d] %q 语法错误: %w", i, expr, err)
		}
		s.selectors = append(s.selectors, sel)
		s.exprs = append(s.exprs, expr)
	}

	name := strings.TrimSpace(s.UsersEnv)
	if name == "" {
		return s, fmt.Errorf("whitelist: users_env 未配置")
	}
	// 区分「变量未设置」（多半是名字拼错或 ConfigMap 漏注入，启动失败）与「设置为空」
	// （名单为空，受控工具全拒），所以用 LookupEnv。规则与 confirm 的 allow_requesters_env 一致。
	v, ok := os.LookupEnv(name)
	if !ok {
		return s, fmt.Errorf("whitelist: users_env 指向的环境变量 %s 未设置", name)
	}
	s.users = parseUsers(v)
	return s, nil
}

// parseUsers 把逗号分隔的 ID 解析成集合：去掉首尾空白、跳过空项、去重。总是返回非 nil。
//
// 与 confirm 的 parseAllowlist 规则相同；插件之间不得互相依赖，所以在这里单独实现一份。
func parseUsers(raw string) map[string]struct{} {
	m := map[string]struct{}{}
	for _, id := range strings.Split(raw, ",") {
		if id = strings.TrimSpace(id); id != "" {
			m[id] = struct{}{}
		}
	}
	return m
}

// allowed 判断调用人是否在名单内（精确匹配，大小写敏感）。空 ID 永远不在名单内。
func (s Section) allowed(id string) bool {
	if id == "" {
		return false
	}
	_, ok := s.users[id]
	return ok
}

// firstMatch 按 Tools 的配置顺序返回首个命中的 selector 原文。
func (s Section) firstMatch(labels map[string]string) (string, bool) {
	for i, sel := range s.selectors {
		if sel.Match(labels) {
			return s.exprs[i], true
		}
	}
	return "", false
}
