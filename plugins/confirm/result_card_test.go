package confirm

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"text/template"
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
			// 标题退回「工具 / 命中规则」，不是空标题也不是「高危操作确认」。
			if !strings.Contains(s, "siflow.pod_open / capability=write") || strings.Contains(s, "高危操作确认") {
				t.Fatalf("标题应为工具/命中规则: %s", s)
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

func TestCardTitleUsesRenderedTitle(t *testing.T) {
	if got := cardTitle(Operation{Title: "[PROD] 删除 pods/foo"}); got != "[PROD] 删除 pods/foo" {
		t.Fatalf("got %q", got)
	}
	// 渲染失败为空 → 退回「工具名 / 命中规则原文」，两者都 trim，空的部分跳过。
	op := Operation{Tool: "ecs_delete", Rule: "ecs_*"}
	if got := cardTitle(op); got != "ecs_delete / ecs_*" {
		t.Fatalf("fallback got %q", got)
	}
	// 纯空白标题视同空串，走同一退回。
	op.Title = "   "
	if got := cardTitle(op); got != "ecs_delete / ecs_*" {
		t.Fatalf("blank title fallback got %q", got)
	}
	if got := cardTitle(Operation{Rule: " ecs_* "}); got != "ecs_*" {
		t.Fatalf("rule-only fallback got %q", got)
	}
	// Tool/Rule 也没有才退常量。
	if got := cardTitle(Operation{}); got != confirmCardTitle {
		t.Fatalf("constant fallback got %q", got)
	}
}

// TestConfirmCardTemplateFailureFallsBack 覆盖运行期渲染失败：title 模板取不到 label，
// renderTitle 返回空串，发卡不阻断且标题退回「工具 / 规则」。
func TestConfirmCardTemplateFailureFallsBack(t *testing.T) {
	r := compiledRule{title: template.Must(template.New("").Parse(`{{index . "k8s.level" 99}}`))}
	op := testOp()
	op.Rule = "ecs_*"
	op.Title = r.renderTitle(map[string]string{"k8s.level": "write"})
	if op.Title != "" {
		t.Fatalf("want render failure, got %q", op.Title)
	}
	card := buildConfirmCard("tok", op, "")
	header, _ := card["header"].(map[string]interface{})
	title, _ := header["title"].(map[string]interface{})
	if got := title["content"]; got != "ecs_delete / ecs_*" {
		t.Fatalf("fallback title = %v", got)
	}
	cardButtonValues(t, card) // 两个按钮仍在，发卡未被阻断
}

func TestBodyCarriesReason(t *testing.T) {
	els := confirmBodyElements("k8s.kubectl", "k8s.level=write", "ou_x", `{}`, "", "写操作", "")
	if !strings.Contains(fmt.Sprint(els), "写操作") {
		t.Fatal("reason missing")
	}
	// 理由为空（含纯空白）时不留空行。
	for _, reason := range []string{"", "  "} {
		noReason := fmt.Sprint(confirmBodyElements("t", "r", "ou_x", `{}`, "", reason, ""))
		if strings.Contains(noReason, "理由") {
			t.Fatalf("empty reason should be omitted: %s", noReason)
		}
	}
}

func TestConfirmCardCarriesTitleAndReason(t *testing.T) {
	op := testOp()
	op.MatchedSelector, op.Reason, op.Title = "k8s.level=write", "写操作", "[PROD] 删除 pods/foo"
	card := buildConfirmCard("tok", op, "")
	s := string(mustMarshal(t, card))
	if !strings.Contains(s, "[PROD] 删除 pods/foo") {
		t.Fatalf("title missing: %s", s)
	}
	for _, v := range cardButtonValues(t, card) {
		// 按钮 value 必须带 rule/reason/title，点击后重建结果卡才不会丢上下文；rule 与 title 各归各。
		if v["rule"] != "k8s.level=write" || v["reason"] != "写操作" || v["title"] != "[PROD] 删除 pods/foo" {
			t.Fatalf("bad value: %v", v)
		}
	}
}

func TestConfirmCardValueTrimmedAndTruncated(t *testing.T) {
	op := testOp()
	op.Title = "  " + strings.Repeat("标", 200) + "  " // 600+ 字节
	op.Reason = "  写操作  "
	for _, v := range cardButtonValues(t, buildConfirmCard("tok", op, "")) {
		title := v["title"].(string)
		if title != strings.TrimSpace(title) || len(title) > confirmTitleMax+len("…") {
			t.Fatalf("title not clipped: %d %q", len(title), title)
		}
		if v["reason"] != "写操作" {
			t.Fatalf("reason not trimmed: %v", v["reason"])
		}
	}
}

func TestConfirmCardFallsBackTitle(t *testing.T) {
	// 渲染失败返回空串：标题退回工具 + 命中规则，发卡不受影响。
	op := testOp()
	op.Rule = "ecs_*"
	card := buildConfirmCard("tok", op, "")
	header, _ := card["header"].(map[string]interface{})
	title, _ := header["title"].(map[string]interface{})
	content, _ := title["content"].(string)
	if !strings.Contains(content, op.Tool) || !strings.Contains(content, op.Rule) {
		t.Fatalf("fallback title lost tool/rule: %v", content)
	}
	if content == confirmCardTitle {
		t.Fatalf("should not use bare constant when tool/rule present")
	}
}

func TestDecidedCardKeepsTitleAndReason(t *testing.T) {
	card := buildDecidedCard("approved", callbackValue{Tool: "t", Reason: "写操作", Title: "删除 pods/foo"})
	s := string(mustMarshal(t, card))
	if !strings.Contains(s, "删除 pods/foo") || !strings.Contains(s, "写操作") {
		t.Fatalf("decided card lost context: %s", s)
	}
	// 只带回理由时正文也要渲染，不能丢。
	onlyReason := string(mustMarshal(t, buildDecidedCard("approved", callbackValue{Reason: "写操作"})))
	if !strings.Contains(onlyReason, "写操作") {
		t.Fatalf("decided card dropped reason-only body: %s", onlyReason)
	}
	// Title 缺失时结果卡同样退回工具/规则；都没有才用常量。
	fallback := string(mustMarshal(t, buildDecidedCard("approved", callbackValue{Tool: "t", Rule: "r"})))
	if !strings.Contains(fallback, "t / r") {
		t.Fatalf("decided card should fall back tool/rule: %s", fallback)
	}
	bare := string(mustMarshal(t, buildDecidedCard("approved", callbackValue{})))
	if !strings.Contains(bare, confirmCardTitle) {
		t.Fatalf("decided card should fall back constant: %s", bare)
	}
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

// 投影 Summary 非空时替换「参数」行，按钮 value 携带同一份 summary，params 仍保留兼容旧副本。
func TestConfirmCardShowsSummary(t *testing.T) {
	op := testOp()
	op.Summary = "集群: bj（dev）\nkubectl delete pod x"
	card := buildConfirmCard("tok", op, "")
	s := string(mustMarshal(t, card))
	if !strings.Contains(s, `"操作: 集群: bj（dev）\nkubectl delete pod x"`) || strings.Contains(s, `"参数: `) {
		t.Fatalf("summary not shown: %s", s)
	}
	for _, v := range cardButtonValues(t, card) {
		if v["summary"] != op.Summary || v["params"] == nil {
			t.Fatalf("bad value: %v", v)
		}
	}
}

func TestConfirmCardWithoutSummaryShowsParams(t *testing.T) {
	card := buildConfirmCard("tok", testOp(), "")
	if s := string(mustMarshal(t, card)); !strings.Contains(s, `"参数: `) || strings.Contains(s, `"操作: `) {
		t.Fatalf("want params row: %s", s)
	}
	for _, v := range cardButtonValues(t, card) {
		if _, ok := v["summary"]; ok {
			t.Fatalf("summary key must be absent: %v", v)
		}
	}
}

// Summary 原样展示：不走 paramsSummary 的脱敏。
func TestConfirmCardSummaryNotRedacted(t *testing.T) {
	op := testOp()
	op.Summary = "kubectl create secret generic s --from-literal=password=AKLTabcdefgh1234"
	s := string(mustMarshal(t, buildConfirmCard("tok", op, "")))
	if !strings.Contains(s, "password=AKLTabcdefgh1234") || strings.Contains(s, redactedMask) {
		t.Fatalf("summary must not be redacted: %s", s)
	}
}

func TestConfirmCardSummaryTruncated(t *testing.T) {
	op := testOp()
	op.Summary = strings.Repeat("a", 2500)
	want := strings.Repeat("a", feishuSummaryMax) + "…"
	card := buildConfirmCard("tok", op, "")
	if s := string(mustMarshal(t, card)); !strings.Contains(s, `"操作: `+want+`"`) {
		t.Fatalf("summary not truncated to %d", feishuSummaryMax)
	}
	for _, v := range cardButtonValues(t, card) {
		if v["summary"] != want {
			t.Fatalf("value summary len=%d", len(v["summary"].(string)))
		}
	}
}

func TestDecidedCardKeepsSummary(t *testing.T) {
	v := callbackValue{Tool: "t", Params: "{}", Summary: "kubectl get pods"}
	if s := string(mustMarshal(t, buildDecidedCard("approved", v))); !strings.Contains(s, `"操作: kubectl get pods"`) {
		t.Fatalf("summary lost: %s", s)
	}
}

// 旧卡（value 无 summary）回调时仍按 params 重建。
func TestDecidedCardWithoutSummaryUsesParams(t *testing.T) {
	v := callbackValue{Tool: "t", Params: "{}"}
	if s := string(mustMarshal(t, buildDecidedCard("approved", v))); !strings.Contains(s, `"参数: {}"`) {
		t.Fatalf("want params row: %s", s)
	}
}

func TestCallbackValueParsesSummary(t *testing.T) {
	a := callbackAction{Value: json.RawMessage(`{"action":"approve","token":"t","summary":"s"}`)}
	if v := a.parse(); v.Summary != "s" {
		t.Fatalf("summary = %q", v.Summary)
	}
}

// 调用目的以 plain_text 单独成行，并随按钮 value 回传；结果卡原样保留。
func TestConfirmCardShowsPurpose(t *testing.T) {
	op := Operation{Tool: "t", MatchedSelector: "r", Requester: "ou_x", Params: []byte(`{}`), Purpose: " **删除** @all "}
	card := buildConfirmCard("tok", op, "")
	s := string(mustMarshal(t, card))
	want := `{"content":"调用目的（模型自述）: **删除** @all","tag":"plain_text"}`
	if !strings.Contains(s, want) {
		t.Fatalf("purpose row missing or not plain_text: %s", s)
	}
	if !strings.Contains(s, `"purpose":"**删除** @all"`) {
		t.Fatalf("purpose not in button value: %s", s)
	}
	v := callbackValue{Tool: "t", Params: "{}", Purpose: "**删除** @all"}
	if d := string(mustMarshal(t, buildDecidedCard("approved", v))); !strings.Contains(d, want) {
		t.Fatalf("decided card lost purpose: %s", d)
	}
}

func TestConfirmCardWithoutPurposeHasNoRow(t *testing.T) {
	s := string(mustMarshal(t, buildConfirmCard("tok", Operation{Tool: "t", Params: []byte(`{}`)}, "")))
	if strings.Contains(s, "调用目的") || strings.Contains(s, `"purpose"`) {
		t.Fatalf("unexpected purpose: %s", s)
	}
}

func TestConfirmCardPurposeTruncated(t *testing.T) {
	op := Operation{Tool: "t", Params: []byte(`{}`), Purpose: strings.Repeat("目", 400)}
	card := buildConfirmCard("tok", op, "")
	els := card["elements"].([]interface{})
	row := els[1].(map[string]interface{})["text"].(map[string]interface{})["content"].(string)
	if p := strings.TrimPrefix(row, "调用目的（模型自述）: "); len(p) > confirmPurposeMax+len("…") {
		t.Fatalf("purpose not truncated: %d bytes", len(p))
	}
}

func TestCallbackValueParsesPurpose(t *testing.T) {
	a := callbackAction{Value: json.RawMessage(`{"action":"approve","token":"t","purpose":"p"}`)}
	if v := a.parse(); v.Purpose != "p" {
		t.Fatalf("purpose = %q", v.Purpose)
	}
}
