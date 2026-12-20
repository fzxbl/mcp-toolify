package confirm

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

const redactedMask = "***"

func (e confirmEvent) prompt(args json.RawMessage, summary string) string {
	lines := []string{"请确认是否执行 " + e.Tool}
	for _, field := range []string{e.Title, e.Reason} {
		if field != "" {
			lines = append(lines, truncateBytes(field, 300))
		}
	}
	if e.Purpose != "" {
		lines = append(lines, "调用目的（模型自述） "+truncateBytes(e.Purpose, 300))
	}
	if strings.TrimSpace(summary) == "" {
		summary = paramsSummary(args)
	}
	return strings.Join(append(lines, truncateBytes(summary, 2000)), "\n")
}

var (
	sensitiveKeyRe = regexp.MustCompile(`(?i)(password|passwd|pwd|secret|token|credential|private[_-]?key|api[_-]?key|access[_-]?key|\bsk\b|\bak\b|_sk$|_ak$|authorization)`)
	// 火山/阿里/AWS 风格 AK，以及 Bearer/长 base64 形态的值。
	sensitiveValueRe = regexp.MustCompile(`(?:AKLT|AKIA|LTAI|AKID)[A-Za-z0-9+/=_-]{8,}|(?i:bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
)

func redactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if sensitiveKeyRe.MatchString(k) {
				t[k] = redactedMask
			} else {
				t[k] = redactValue(val)
			}
		}
		return t
	case []any:
		for i := range t {
			t[i] = redactValue(t[i])
		}
		return t
	case string:
		return sensitiveValueRe.ReplaceAllString(t, redactedMask)
	}
	return v
}

// truncateBytes 按字节上限截断并保持 UTF-8 完整，超限时追加省略号。
func truncateBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// paramsSummary 返回脱敏并截断后的参数摘要；空参数返回占位符。
func paramsSummary(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" || string(trimmed) == "{}" {
		return "(无)"
	}
	var v any
	var text string
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return "(无法展示)"
	} else {
		b, err := json.Marshal(redactValue(v))
		if err != nil {
			return "(无法展示)"
		}
		text = string(b)
	}
	return truncateBytes(text, 500)
}
