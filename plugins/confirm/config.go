package confirm

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/template"
	"time"

	"github.com/fzxbl/mcp-toolify/selector"
)

// Action 是规则命中后的处置动作。
type Action string

const (
	// ActionDeny 直接拒绝，不发卡、不等人。
	ActionDeny Action = "deny"
	// ActionConfirm 发卡等待人工确认（默认动作）。
	ActionConfirm Action = "confirm"
)

// Config 对应配置文件的 [confirm] 段。
//
// 用具名字段结构体（基座的配置认领制）：用 map 兜底会让段内拼错的键被判为已解码。
type Config struct {
	Confirm Section `toml:"confirm"`
}

// Section 是 [confirm] 段的字段集。所有错误配置都在 normalize 里失败启动，不静默取默认。
type Section struct {
	// InfraOnly disables local Feishu credentials and disallows unsigned tool calls.
	InfraOnly bool `toml:"infra_only"`
	// Confirm 是需要人工确认的工具标签选择器简写列表；按序排在显式 rule 之后。
	// 与 Rule 至少配置一个；两者皆空即不拦任何工具。
	Confirm []string `toml:"confirm"`
	// Rule 是有序规则表：按序匹配，首个命中决定处置，排在所有 confirm 简写之前。
	Rule []Rule `toml:"rule"`
	// OnError 是选择器求值出错时的兜底动作：confirm（默认）| deny。
	OnError string `toml:"on_error"`
	// AppID 是飞书应用 ID（字面量）。与 AppIDEnv 二选一。
	AppID string `toml:"app_id"`
	// AppIDEnv 是存放飞书应用 ID 的环境变量名；与 AppID 二选一，适合不把 app_id 写进配置文件。
	AppIDEnv string `toml:"app_id_env"`
	// AppSecretEnv 是存放 app secret 的环境变量名（密钥不进配置文件）。
	AppSecretEnv string `toml:"app_secret_env"`
	// CardEncryptKeyEnv 是存放卡片回调加密 key 的环境变量名。
	CardEncryptKeyEnv string `toml:"card_encrypt_key_env"`
	// IdentityType 是接收人 ID 类型：open_id（默认）| user_id | union_id。
	IdentityType string `toml:"identity_type"`
	// RecipientMetaKey separates delivery from Subject.ID. Empty preserves the legacy single-ID contract.
	RecipientMetaKey string `toml:"recipient_meta_key"`
	// Timeout 是等待确认的时长（duration 字符串）；省略取 300s。
	Timeout string `toml:"timeout"`
	// Ns 是本实例的命名空间标签，写入卡片回调 value，用于多实例回调路由；省略即旧的单实例行为。
	Ns string `toml:"ns"`
	// Forward 是转发表：回调卡片携带的 ns 属于其它服务时，转发到对应 upstream（转发方式见 ForwardRule.Mode）。
	Forward []ForwardRule `toml:"forward"`
	// AllowRequestersEnv 是存放发起人白名单的环境变量名，值为逗号分隔的 ID（业务 Subject.ID，独立于收卡类型）。
	// 省略即不启用；配了但变量未设置则启动失败；变量为空表示名单为空，走到发卡的调用全部拒绝。
	AllowRequestersEnv string `toml:"allow_requesters_env"`

	// 以下由 normalize 填充。
	rules         []compiledRule
	onError       Action
	selectors     []selector.Selector
	selectorExprs []string
	appID         string
	appSecret     string
	encryptKey    string
	identityType  string
	timeout       time.Duration
	ns            string
	forwards      map[string]forwardTarget // ns -> 转发目标
	// allowlist 为 nil 表示白名单未启用；非 nil（可能为空）表示启用，只有集合内的发起人能走到发卡。
	allowlist map[string]struct{}
}

// Rule 是 [[confirm.rule]] 的一条：匹配 When 的调用按 Action 处置。
type Rule struct {
	// Action 是命中的处置动作：deny | confirm。
	Action Action `toml:"action"`
	// When 是 k8s label selector 表达式，语法见 selector 包。
	When string `toml:"when"`
	// Reason 是命中原因，必填；deny 时回给调用方，confirm 时展示在卡片上。
	Reason string `toml:"reason"`
	// Title 是可选的卡片标题模板，data 为调用 labels；为空取默认标题。
	Title string `toml:"title"`
}

// compiledRule 是 normalize 后的规则：动作已校验、when 已解析、title 已编译。
type compiledRule struct {
	action Action
	sel    selector.Selector
	raw    string // 规则原始表达式，写审计事件用
	reason string
	title  *template.Template // 未配置标题时为 nil
	// origin 是规则来源描述，写审计事件用：显式规则为 rule[序号]，简写为 selector 原文。
	origin string
}

// ForwardRule 是 [[confirm.forward]] 的一条：ns 对应的回调转发到 upstream。
type ForwardRule struct {
	Ns       string `toml:"ns"`
	Upstream string `toml:"upstream"`
	// Mode 是转发方式：raw（默认，原样反代）| plaintext。
	Mode string `toml:"mode"`
}

const (
	forwardModeRaw       = "raw"
	forwardModePlaintext = "plaintext"
)

// forwardTarget 是 normalize 后的转发目标；mode 只会是 forwardModeRaw 或 forwardModePlaintext。
type forwardTarget struct {
	upstream string
	mode     string
}

const (
	defaultIdentityType = "open_id"
	defaultTimeout      = 300 * time.Second
)

func (s Section) normalize() (Section, error) {
	if len(s.Confirm) == 0 && len(s.Rule) == 0 {
		return s, fmt.Errorf("confirm: [confirm] confirm 与 rule 规则皆为空，装了插件却不拦任何工具")
	}

	switch strings.TrimSpace(s.OnError) {
	case "":
		s.onError = ActionConfirm
	case string(ActionConfirm):
		s.onError = ActionConfirm
	case string(ActionDeny):
		s.onError = ActionDeny
	default:
		return s, fmt.Errorf("confirm: on_error %q 非法，须为 confirm/deny", s.OnError)
	}

	// 显式规则先入表，confirm 简写后入；首个命中优先，故显式规则优先于简写。
	s.rules = make([]compiledRule, 0, len(s.Rule)+len(s.Confirm))
	for i, r := range s.Rule {
		// 序号对外按 1 基，对应配置里第几条 [[confirm.rule]]。
		n := i + 1
		when := strings.TrimSpace(r.When)
		var action Action
		switch Action(strings.TrimSpace(string(r.Action))) {
		case ActionDeny:
			action = ActionDeny
		case ActionConfirm:
			action = ActionConfirm
		default:
			return s, fmt.Errorf("confirm: rule[%d] when %q action %q 非法，须为 confirm/deny", n, when, r.Action)
		}
		// when 为空是有意的 catch-all：selector.Parse("") 按 k8s 语义匹配一切，用作兜底规则。
		sel, err := selector.Parse(when)
		if err != nil {
			return s, fmt.Errorf("confirm: rule[%d] when %q 语法错误: %w", n, when, err)
		}
		reason := strings.TrimSpace(r.Reason)
		if reason == "" {
			return s, fmt.Errorf("confirm: rule[%d] when %q reason 为空，命中后无法向操作人说明原因", n, when)
		}
		cr := compiledRule{action: action, sel: sel, raw: when, reason: reason, origin: fmt.Sprintf("rule[%d]", n)}
		if title := strings.TrimSpace(r.Title); title != "" {
			tmpl, err := template.New("").Parse(title)
			if err != nil {
				return s, fmt.Errorf("confirm: rule[%d] when %q title 编译失败: %w", n, when, err)
			}
			cr.title = tmpl
		}
		s.rules = append(s.rules, cr)
	}

	s.selectors = make([]selector.Selector, 0, len(s.Confirm))
	s.selectorExprs = make([]string, 0, len(s.Confirm))
	for _, expr := range s.Confirm {
		if strings.TrimSpace(expr) == "" {
			return s, fmt.Errorf("confirm: confirm 选择器含空白条目，会匹配所有工具")
		}
		sel, err := selector.Parse(expr)
		if err != nil {
			return s, fmt.Errorf("confirm: selector %q 语法错误: %w", expr, err)
		}
		s.selectors = append(s.selectors, sel)
		s.selectorExprs = append(s.selectorExprs, expr)
		// 简写固定为 confirm，原因由表达式生成，无标题。
		s.rules = append(s.rules, compiledRule{action: ActionConfirm, sel: sel, raw: expr, reason: "命中规则 " + expr, origin: fmt.Sprintf("selector %q", expr)})
	}

	if s.RecipientMetaKey != strings.TrimSpace(s.RecipientMetaKey) {
		return s, fmt.Errorf("confirm: invalid recipient_meta_key")
	}
	switch s.IdentityType {
	case "":
		s.identityType = defaultIdentityType
	case "open_id", "user_id", "union_id":
		s.identityType = s.IdentityType
	default:
		return s, fmt.Errorf("confirm: identity_type %q 非法，须为 open_id/user_id/union_id", s.IdentityType)
	}

	if s.Timeout == "" {
		s.timeout = defaultTimeout
	} else {
		d, err := time.ParseDuration(s.Timeout)
		if err != nil {
			return s, fmt.Errorf("confirm: timeout %q 无法解析: %w", s.Timeout, err)
		}
		if d <= 0 {
			return s, fmt.Errorf("confirm: timeout %q 必须大于 0", s.Timeout)
		}
		s.timeout = d
	}

	// 白名单要区分「变量未设置」（多半是名字拼错，启动失败）与「设置为空」（名单为空，全部拒绝），
	// 所以用 LookupEnv，不复用把两者都当错误的 readEnv。
	if name := strings.TrimSpace(s.AllowRequestersEnv); name != "" {
		v, ok := os.LookupEnv(name)
		if !ok {
			return s, fmt.Errorf("confirm: allow_requesters_env 指向的环境变量 %s 未设置", name)
		}
		s.allowlist = parseAllowlist(v)
	}
	if s.InfraOnly {
		if s.AppID != "" || s.AppIDEnv != "" || s.AppSecretEnv != "" || s.CardEncryptKeyEnv != "" || s.RecipientMetaKey != "" || len(s.Forward) > 0 {
			return s, fmt.Errorf("confirm: infra_only 不能同时配置本地飞书发卡或回调")
		}
		return s, nil
	}
	var err error
	switch appID := strings.TrimSpace(s.AppID); {
	case appID != "" && s.AppIDEnv != "":
		return s, fmt.Errorf("confirm: app_id 与 app_id_env 只能二选一")
	case s.AppIDEnv != "":
		if s.appID, err = readEnv("app_id_env", s.AppIDEnv); err != nil {
			return s, err
		}
	case appID != "":
		s.appID = appID
	default:
		return s, fmt.Errorf("confirm: app_id 或 app_id_env 至少配置一个")
	}
	if s.appSecret, err = readEnv("app_secret_env", s.AppSecretEnv); err != nil {
		return s, err
	}
	if s.encryptKey, err = readEnv("card_encrypt_key_env", s.CardEncryptKeyEnv); err != nil {
		return s, err
	}

	s.ns = strings.TrimSpace(s.Ns)
	s.forwards = make(map[string]forwardTarget, len(s.Forward))
	for i, r := range s.Forward {
		ns := strings.TrimSpace(r.Ns)
		if ns == "" {
			return s, fmt.Errorf("confirm: forward[%d] ns 为空", i)
		}
		if ns == s.ns {
			return s, fmt.Errorf("confirm: forward[%d] ns %q 与自身 ns 相同，会转发给自己", i, ns)
		}
		if _, dup := s.forwards[ns]; dup {
			return s, fmt.Errorf("confirm: forward ns %q 重复", ns)
		}
		u, err := url.Parse(r.Upstream)
		if err != nil {
			return s, fmt.Errorf("confirm: forward ns %q 的 upstream %q 无法解析: %w", ns, r.Upstream, err)
		}
		if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return s, fmt.Errorf("confirm: forward ns %q 的 upstream %q 非法，须为带主机的 http(s) URL", ns, r.Upstream)
		}
		mode := strings.TrimSpace(r.Mode)
		if mode == "" {
			mode = forwardModeRaw
		}
		if mode != forwardModeRaw && mode != forwardModePlaintext {
			return s, fmt.Errorf("confirm: forward ns %q 的 mode %q 非法，须为 raw 或 plaintext", ns, r.Mode)
		}
		s.forwards[ns] = forwardTarget{upstream: r.Upstream, mode: mode}
	}
	return s, nil
}

// parseAllowlist 把逗号分隔的 ID 解析成集合：去掉首尾空白、跳过空项、去重。总是返回非 nil。
func parseAllowlist(raw string) map[string]struct{} {
	m := map[string]struct{}{}
	for _, id := range strings.Split(raw, ",") {
		if id = strings.TrimSpace(id); id != "" {
			m[id] = struct{}{}
		}
	}
	return m
}

// requesterAllowed 判断发起人能否走到发卡：白名单未启用时一律允许，否则须在集合内（精确匹配）。
func (s Section) requesterAllowed(id string) bool {
	if s.allowlist == nil {
		return true
	}
	_, ok := s.allowlist[id]
	return ok
}

func readEnv(field, name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("confirm: %s 未配置", field)
	}
	v := os.Getenv(name)
	if v == "" {
		return "", fmt.Errorf("confirm: %s 指向的环境变量 %s 未设置或为空", field, name)
	}
	return v, nil
}

// matchConfirm 按登记顺序返回首个命中 labels 的 selector 原文。
// 仅供历史用例，新代码用 matchRules（含显式规则与简写）。
func matchConfirm(s Section, labels map[string]string) (string, bool) {
	for i, sel := range s.selectors {
		if sel.Match(labels) {
			return s.selectorExprs[i], true
		}
	}
	return "", false
}

// matchRules 按表序返回首个命中 labels 的规则；命中不到返回 nil。
func (s Section) matchRules(labels map[string]string) (*compiledRule, bool) {
	for i := range s.rules {
		if s.rules[i].sel.Match(labels) {
			return &s.rules[i], true
		}
	}
	return nil, false
}

// renderTitle 以 labels 为模板 data 渲染卡片标题；无标题或渲染失败返回空串，由调用方回落默认标题。
func (r compiledRule) renderTitle(labels map[string]string) string {
	if r.title == nil {
		return ""
	}
	var b strings.Builder
	if err := r.title.Execute(&b, labels); err != nil {
		return ""
	}
	return b.String()
}
