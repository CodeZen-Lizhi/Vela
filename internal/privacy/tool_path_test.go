package privacy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLocalToolPath 验证模型侧只有代号，客户端能用返回的路径打开文件，工具输出再次脱敏。
func TestLocalToolPath(t *testing.T) {
	turn := testRulesEngine(t, Config{Enabled: true, Environment: true, Secrets: true, Personal: true}).Begin("paths")
	root := t.TempDir()
	path := "/Users/" + "localtester/demoProject/file.txt"
	local := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(local), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte(path), 0600); err != nil {
		t.Fatal(err)
	}
	masked := turn.Mask(path)
	if strings.Contains(masked, "localtester") || strings.Contains(masked, "demoProject") {
		t.Fatal("模型侧路径未遮蔽")
	}
	user := strings.Split(masked, "/")[2]
	pass := turn.MaskField("password", "exampleSecret42")
	email := turn.Mask("sample" + "@acme.cn")
	var out bytes.Buffer
	w := turn.Writer(&out, false)
	if _, err := fmt.Fprintf(w, `{"input":{"args":[%q,%q,%q,%q]}}`, masked, user, pass, email); err != nil {
		t.Fatal(err)
	}
	if err := w.Finish(); err != nil {
		t.Fatal(err)
	}
	var data map[string]map[string][]string
	if err := json.Unmarshal(out.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	args := data["input"]["args"]
	if len(args) != 4 || args[0] != path || args[1] != user || args[2] != pass || args[3] != email {
		t.Fatal("路径还原或敏感字段隔离失败")
	}
	content, err := os.ReadFile(filepath.Join(root, args[0]))
	if err != nil || turn.Mask(string(content)) != masked {
		t.Fatal("文件读取或结果再次脱敏失败")
	}
}

// TestStreamToolPath 路径前缀、用户名和目录分散在逐字节的 JSON 参数增量中。
func TestStreamToolPath(t *testing.T) {
	turn := testRulesEngine(t, Config{Enabled: true, Environment: true, Secrets: true}).Begin("stream")
	path := "/home/" + "localtester/demoProject/file.txt"
	pass := turn.MaskField("password", "exampleSecret42")
	masked := turn.Mask(path)
	var out bytes.Buffer
	w := turn.Writer(&out, true)
	for _, ch := range masked + " " + pass {
		if _, err := fmt.Fprintf(w, "data: {\"type\":\"response.function_call_arguments.delta\",\"delta\":%q}\n\n", string(ch)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Finish(); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n\n") {
		var event map[string]string
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
			t.Fatal(err)
		}
		got.WriteString(event["delta"])
	}
	if got.String() != path+" "+pass {
		t.Fatal("分片路径未正确还原")
	}
}

// TestSameValuePolicy 同值的明确凭据字段不能借用目录还原权限。
func TestSameValuePolicy(t *testing.T) {
	turn := testRulesEngine(t, Config{Environment: true, Secrets: true}).Begin("same")
	value := "sampleProject"
	old := turn.Mask("/Users/demo/" + value)
	p := turn.MaskField("password", value)
	if strings.Contains(turn.PreviewTool(old), value) || turn.PreviewTool(p) != p || turn.Restore(p) != value {
		t.Fatal("凭据复用了路径权限")
	}
}
