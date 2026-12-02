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

func TestBuildResultCard(t *testing.T) {
	cases := []struct {
		kind         string
		wantTemplate string
		wantText     string
	}{
		{"approved", "green", "已同意"},
		{"rejected", "red", "已拒绝"},
		{"expired", "grey", "已超时"},
	}
	for _, c := range cases {
		t.Run(c.kind, func(t *testing.T) {
			card := buildResultCard(c.kind, "ou_req")
			b, err := json.Marshal(card)
			if err != nil {
				t.Fatal(err)
			}
			s := string(b)
			if !strings.Contains(s, `"template":"`+c.wantTemplate+`"`) {
				t.Fatalf("want template %q in %s", c.wantTemplate, s)
			}
			if !strings.Contains(s, c.wantText) {
				t.Fatalf("want text %q in %s", c.wantText, s)
			}
			if cardHasTag(card, "action") || cardHasTag(card, "button") {
				t.Fatalf("结果卡不应有按钮: %s", s)
			}
		})
	}
	// approved/rejected 展示处理人
	if !strings.Contains(string(mustMarshal(t, buildResultCard("approved", "ou_req"))), "ou_req") {
		t.Fatal("approved 卡应显示处理人 operator")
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
		b, err := cardCallbackResponse(tc.kind, buildResultCard(tc.kind, "ou_req"))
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
