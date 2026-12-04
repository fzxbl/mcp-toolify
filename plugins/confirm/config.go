package confirm

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/fzxbl/mcp-toolify/selector"
)

// Config 对应配置文件的 [confirm] 段。
//
// 用具名字段结构体（基座的配置认领制）：用 map 兜底会让段内拼错的键被判为已解码。
type Config struct {
	Confirm Section `toml:"confirm"`
}

// Section 是 [confirm] 段的字段集。所有错误配置都在 normalize 里失败启动，不静默取默认。
type Section struct {
	// Confirm 是需要人工确认的工具标签选择器列表（任一命中即拦截）；不得为空。
	Confirm []string `toml:"confirm"`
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
	// Timeout 是等待确认的时长（duration 字符串）；省略取 300s。
	Timeout string `toml:"timeout"`
	// Ns 是本实例的命名空间标签，写入卡片回调 value，用于多实例回调路由；省略即旧的单实例行为。
	Ns string `toml:"ns"`
	// Forward 是转发表：回调卡片携带的 ns 属于其它服务时，反代到对应 upstream。
	Forward []ForwardRule `toml:"forward"`

	// 以下由 normalize 填充。
	selectors     []selector.Selector
	selectorExprs []string
	appID         string
	appSecret     string
	encryptKey    string
	identityType  string
	timeout       time.Duration
	ns            string
	forwards      map[string]string // ns -> upstream
}

// ForwardRule 是 [[confirm.forward]] 的一条：ns 对应的回调转发到 upstream。
type ForwardRule struct {
	Ns       string `toml:"ns"`
	Upstream string `toml:"upstream"`
}

const (
	defaultIdentityType = "open_id"
	defaultTimeout      = 300 * time.Second
)

func (s Section) normalize() (Section, error) {
	if len(s.Confirm) == 0 {
		return s, fmt.Errorf("confirm: [confirm] confirm 选择器列表为空，装了插件却不拦任何工具")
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
	s.forwards = make(map[string]string, len(s.Forward))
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
		s.forwards[ns] = r.Upstream
	}
	return s, nil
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
func matchConfirm(s Section, labels map[string]string) (string, bool) {
	for i, sel := range s.selectors {
		if sel.Match(labels) {
			return s.selectorExprs[i], true
		}
	}
	return "", false
}
