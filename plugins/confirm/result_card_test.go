package confirm

import (
	"encoding/json"
	"strings"
	"testing"
)

// cardHasTag 递归查卡片结构里是否出现某个 tag（用于断言结果卡没有按钮）。
func cardHasTag(v interface{}, tag string) bool {
	switch x := v.(type) {
	case map[string]interface{}:
		if t, _ := x["tag"].(string); t == tag {
			return true
		}
		for _, vv := range x {
			if cardHasTag(vv, tag) {
				return true
			}
		}
	case []interface{}:
		for _, vv := range x {
			if cardHasTag(vv, tag) {
				return true
			}
		}
	}
	return false
}

func TestBuildDecidedCard(t *testing.T) {
	v := callbackValue{Tool: "siflow.pod_open", Rule: "capability=write", Requester: "ou_req", Params: "{...}"}
	cases := []struct {
		kind, wantTemplate, wantLabel string
	}{
		{"approved", "green", "已同意"},
		{"rejected", "red", "已拒绝"},
		{"expired", "grey", "已超时，未执行"},
	}
	for _, c := range cases {
		t.Run(c.kind, func(t *testing.T) {
			card := buildDecidedCard(c.kind, v)
			s := string(mustMarshal(t, card))
			// 标题是「操作确认」（不是「高危操作确认」）
			if !strings.Contains(s, "操作确认") || strings.Contains(s, "高危操作确认") {
				t.Fatalf("标题应为「操作确认」: %s", s)
			}
			if !strings.Contains(s, `"template":"`+c.wantTemplate+`"`) {
				t.Fatalf("want template %q: %s", c.wantTemplate, s)
			}
			if !strings.Contains(s, c.wantLabel) {
				t.Fatalf("want 状态文字 %q: %s", c.wantLabel, s)
			}
			// 原卡内容保留（工具/发起人）
			if !strings.Contains(s, "siflow.pod_open") || !strings.Contains(s, "ou_req") {
				t.Fatalf("应保留原卡的工具/发起人: %s", s)
			}
			// 状态是禁用按钮（不可点），且不带可再次触发的 approve/reject value
			if !strings.Contains(s, `"disabled":true`) {
				t.Fatalf("状态应为禁用按钮: %s", s)
			}
			if strings.Contains(s, `"action":"approve"`) || strings.Contains(s, `"action":"reject"`) {
				t.Fatalf("结果卡不应保留可点的 approve/reject value: %s", s)
			}
		})
	}
	// value 为空（如超时未命中）→ 只渲染标题 + 状态，不含空字段 body
	empty := string(mustMarshal(t, buildDecidedCard("expired", callbackValue{})))
	if !strings.Contains(empty, "已超时，未执行") {
		t.Fatalf("空 value 的 expired 卡应含状态: %s", empty)
	}
}

func mustMarshal(t *testing.T, v interface{}) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCardCallbackResponse(t *testing.T) {
	// 响应含 raw card + data；且 toast 文案随 kind 变化，超时不能显示「已处理」。
	for _, tc := range []struct{ kind, wantToast string }{
		{"approved", "已同意"},
		{"rejected", "已拒绝"},
		{"expired", "未执行"},
	} {
		b, err := cardCallbackResponse(tc.kind, buildDecidedCard(tc.kind, callbackValue{}))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]interface{}
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		card, ok := m["card"].(map[string]interface{})
		if !ok || card["type"] != "raw" {
			t.Fatalf("响应缺 raw card: %s", b)
		}
		if _, ok := card["data"].(map[string]interface{}); !ok {
			t.Fatalf("响应缺 card.data: %s", b)
		}
		toast, ok := m["toast"].(map[string]interface{})
		if !ok {
			t.Fatalf("响应缺 toast: %s", b)
		}
		content, _ := toast["content"].(string)
		if tc.kind == "expired" && strings.Contains(content, "已处理") {
			t.Fatalf("expired 的 toast 不应为「已处理」: %s", b)
		}
		if !strings.Contains(content, tc.wantToast) {
			t.Fatalf("toast 应含 %q: %s", tc.wantToast, b)
		}
	}
}
