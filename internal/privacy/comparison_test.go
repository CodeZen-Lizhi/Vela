package privacy

import (
	"strings"
	"testing"
)

// TestFitComparisonPartsBounds 验证超长上下文裁剪后仍保留遮蔽片段，且总长度受上限控制。
func TestFitComparisonPartsBounds(t *testing.T) {
	const alias = "{{TERM_abcdefghijklmnopq}}"
	parts := []ComparisonPart{
		{Text: strings.Repeat("前", 8000)},
		{Kind: "TERM", Masked: "***", Alias: alias},
		{Text: strings.Repeat("后", 8000)},
	}
	got, cut := fitComparisonParts(parts, comparisonItemLimit)
	if !cut || comparisonPartsCost(got) > comparisonItemLimit || len(got) != 3 {
		t.Fatalf("裁剪结果异常: cut=%v parts=%d cost=%d", cut, len(got), comparisonPartsCost(got))
	}
	if got[1].Masked != "***" || got[1].Alias != alias {
		t.Fatalf("命中片段丢失: %+v", got[1])
	}
	for _, part := range got {
		if len(part.Text) > 2*comparisonContextEdge+len("\n…\n") {
			t.Fatalf("普通上下文仍过长: %d", len(part.Text))
		}
	}
}

// TestDescribeCaptureLabels 验证协议角色与工具参数字段能转换为可读位置。
func TestDescribeCaptureLabels(t *testing.T) {
	doc := map[string]any{
		"messages": []any{
			map[string]any{"role": "system"},
			map[string]any{"role": "user"},
			map[string]any{"role": "assistant"},
		},
		"input": []any{
			map[string]any{"role": "user"},
			map[string]any{"type": "function_call"},
		},
		"contents": []any{map[string]any{"role": "model"}},
	}
	cases := []struct {
		path        []string
		role, label string
		field       string
	}{
		{[]string{"messages", "0", "content"}, "system", "系统消息 1", "正文"},
		{[]string{"messages", "1", "content", "0", "text"}, "user", "用户消息 1", "正文"},
		{[]string{"messages", "2", "tool_calls", "0", "function", "arguments", "$json", "password"}, "assistant", "助手消息 1", "工具调用参数"},
		{[]string{"input", "0", "content", "0", "text"}, "user", "用户消息 1", "正文"},
		{[]string{"input", "1", "arguments"}, "assistant", "工具调用 1", "工具调用参数"},
		{[]string{"contents", "0", "parts", "0", "text"}, "assistant", "助手消息 1", "正文"},
		{[]string{"system_instruction", "parts", "0", "text"}, "system", "系统提示", "正文"},
	}
	for _, tc := range cases {
		role, label, field := describeCapture(doc, tc.path)
		if role != tc.role || label != tc.label || field != tc.field {
			t.Errorf("%v: got (%s, %s, %s)", tc.path, role, label, field)
		}
	}
}
