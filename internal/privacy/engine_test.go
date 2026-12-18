package privacy

import (
	"fmt"
	"strings"
	"testing"
)

// testRulesEngine 用固定测试密钥模拟重启。
func testRulesEngine(t testing.TB, c Config) *Engine {
	t.Helper()
	e, err := NewEngine(c, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// TestRevealCurrentSession 验证仅当前会话仍保留映射时可还原，清空后不恢复。
func TestRevealCurrentSession(t *testing.T) {
	e := testRulesEngine(t, Config{Secrets: true})
	turn := e.Begin("dialog")
	const raw = "secret-value-123"
	alias := turn.MaskField("password", raw)
	if got, ok := e.Reveal(alias); !ok || got != raw {
		t.Fatalf("当前会话应可还原: %q %v", got, ok)
	}
	e.Clear()
	if got, ok := e.Reveal(alias); ok || got != "" {
		t.Fatalf("清空后不应还原: %q %v", got, ok)
	}
}

// TestRevealEphemeralScope 验证无会话标识的请求在其临时范围内可查看，清理与下一次请求不复用。
func TestRevealEphemeralScope(t *testing.T) {
	e := testRulesEngine(t, Config{Secrets: true})
	const raw = "secret-value-123"
	first := e.Begin("")
	alias := first.MaskField("password", raw)
	if got, ok := e.Reveal(alias); !ok || got != raw {
		t.Fatalf("临时范围应可还原: %q %v", got, ok)
	}
	if next := e.Begin("").MaskField("password", raw); next == alias {
		t.Fatal("无会话请求不应复用上一个临时范围")
	}
	e.Clear()
	if got, ok := e.Reveal(alias); ok || got != "" {
		t.Fatalf("清空后不应还原临时范围: %q %v", got, ok)
	}
}

// TestSessionCapacityPrefersEphemeral 验证总量上限优先驱逐无会话的临时范围，保留可复用会话。
func TestSessionCapacityPrefersEphemeral(t *testing.T) {
	e := testRulesEngine(t, Config{Secrets: true})
	const raw = "testPassword123"
	persistent := e.Begin("dialog")
	persistentAlias := persistent.MaskField("password", raw)
	ephemeral := e.Begin("")
	ephemeralAlias := ephemeral.MaskField("password", raw)
	for i := range 126 {
		e.Begin(fmt.Sprintf("scope-%03d", i))
	}
	e.Begin("")
	if got, ok := e.Reveal(ephemeralAlias); ok || got != "" {
		t.Fatalf("超出上限后旧临时范围应被驱逐: %q %v", got, ok)
	}
	if got, ok := e.Reveal(persistentAlias); !ok || got != raw {
		t.Fatalf("常规会话不应优先被驱逐: %q %v", got, ok)
	}
	if len(e.sessions) != 128 {
		t.Fatalf("会话数量超过上限: %d", len(e.sessions))
	}
}

// TestRuleCases 覆盖配置、自然语言、环境信息、误报及反向映射。
func TestRuleCases(t *testing.T) {
	e := testRulesEngine(t, Config{Secrets: true, Personal: true, Environment: true})
	cases := []string{
		"DB_PASSWORD=veryFakePassword!",
		"密码是 fakePwd!",
		"令牌：sampletoken",
		"mysql://root:samplePass@10.5.1.8:3306/orders",
		"jdbc:postgresql://root:fakePass@host:5444/app",
		"Authorization: Bearer sampleToken", "Authorization: Basic ZmFrZTpmYWtl",
		"Cookie: abc=xyz; sid=sample",
		"-----BEGIN RSA PRIVATE KEY-----\nexample\n-----END RSA PRIVATE KEY-----",
		"19876543210", "13800138000", "a@mycompany.cn", "11010519491231002X", "4111111111111111",
		"/Users/zhangsan/GolandProjects/payment-service/internal/app/server.go",
		"git@git.acme.cn:foo/project.git", "zh-CN", "Asia/Shanghai", "db.internal", "hostname=dev01",
	}
	for _, s := range cases {
		turn := e.Begin("")
		got := turn.Mask(s)
		if got == s || turn.Restore(got) != s || turn.Mask(got) != got {
			t.Errorf("原文 %q 脱敏 %q 二次 %q", s, got, turn.Mask(got))
		}
	}
	for _, s := range []string{"basic information", "order_id=13800138000", "version=1.2.3.4", "localhost:8080", "127.0.0.1", "user@example.com", "DB_PASSWORD=${DB_PASSWORD}", "api_key=YOUR_API_KEY", "password=********", "110105194912310021", "4111111111111112", "task-abcdefghijklmno"} {
		if got := e.Begin("").Mask(s); got != s {
			t.Errorf("误判 %q", got)
		}
	}
}

// TestRuleContinuity 验证跨轮稳定、清空、隔离与策略优先级。
func TestRuleContinuity(t *testing.T) {
	c := Config{Secrets: true, Words: []string{"Alpha"}, WholeWord: true, IgnoreCase: true, Allow: []string{"allowMe1234"}, Rules: []Rule{{Name: "ORDER", Pattern: "ORD-(\\d+)", Action: "block"}}}
	e := testRulesEngine(t, c)
	first := e.Begin("one")
	const sample = "testPassword123"
	alias := first.MaskField("password", sample)
	next := e.Begin("one")
	if next.Mask("使用"+sample+"连接") != "使用"+alias+"连接" || next.Restore(alias) != sample || first.MaskField("password", sample) != alias {
		t.Fatal("跨轮不稳定")
	}
	if first.Summary().Distinct != 1 || first.Summary().Hits != 2 {
		t.Fatal(first.Summary())
	}
	if e.Begin("two").Restore(alias) != alias {
		t.Fatal("跨会话还原")
	}
	e.Clear()
	if e.Begin("one").Restore(alias) != alias || first.Restore(alias) != sample {
		t.Fatal("清空影响在途请求")
	}
	got := next.Mask("ALPHA Alphabet ORD-123 password=allowMe1234")
	if !next.Summary().Blocked || !strings.Contains(got, "Alphabet ORD-{{ORDER_") || !strings.HasSuffix(got, "password=allowMe1234") {
		t.Fatal(got)
	}
}

// BenchmarkHistory 测量长对话重复发送时的扫描开销。
func BenchmarkHistory(b *testing.B) {
	e := testRulesEngine(b, Config{Secrets: true, Personal: true, Environment: true})
	s := strings.Repeat("func Example() { return }\n", 8000) + "DB_PASSWORD=samplePassword!"
	b.SetBytes(int64(len(s)))
	b.ReportAllocs()
	for b.Loop() {
		e.Begin("one").Mask(s)
	}
}

// TestRepeatedCredentials 同一段文本里配置与描述的密码应完全一致，且不能重复替换占位符。
func TestRepeatedCredentials(t *testing.T) {
	turn := testRulesEngine(t, Config{Secrets: true}).Begin("x")
	s := "DB_PASSWORD=fakeValue123\n请使用fakeValue123连接"
	got := turn.Mask(s)
	if strings.Contains(got, "fakeValue123") || turn.Restore(got) != s || turn.Summary().Hits != 2 || turn.Summary().Distinct != 1 {
		t.Fatal(got)
	}
}

// BenchmarkColdHistory 测量同等长度但没有复用历史缓存的请求。
func BenchmarkColdHistory(b *testing.B) {
	e := testRulesEngine(b, Config{Secrets: true, Personal: true, Environment: true})
	text := strings.Repeat("func Example() { return }\n", 8000) + "DB_PASSWORD=samplePassword!"
	b.SetBytes(int64(len(text)))
	b.ReportAllocs()
	for b.Loop() {
		e.Clear()
		e.Begin("one").Mask(text)
	}
}

// TestConcurrentScopes 并发处理不同会话、相同文本及缓存清理。
func TestConcurrentScopes(t *testing.T) {
	e := testRulesEngine(t, Config{Secrets: true})
	for i := range 16 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			for j := range 20 {
				turn := e.Begin(t.Name())
				alias := turn.Mask("password=privateSample")
				if turn.Restore(alias) != "password=privateSample" {
					t.Fatal("在途映射丢失")
				}
				if j%5 == 0 {
					e.Clear()
				}
			}
		})
	}
}

// TestAbbreviatedAlias 简写只代表展示占位符，不能吞掉相邻或形似占位符的真实值。
func TestAbbreviatedAlias(t *testing.T) {
	turn := testRulesEngine(t, Config{Environment: true, Secrets: true}).Begin("example")
	path := "/Users/" + "{{USERNAME...}}/{{WORKDIR_…}}/skills"
	if turn.Mask(path) != path || turn.MaskField("password", "{{PASSWORD_...}}") != "{{PASSWORD_...}}" || turn.Summary().Hits != 0 {
		t.Fatal("简写占位符被再次脱敏")
	}
	mixed := "/Users/" + "{{USERNAME...}}/privateProject/skills"
	if got := turn.Mask(mixed); strings.Contains(got, "privateProject") || turn.Restore(got) != mixed || turn.Summary().Hits != 1 {
		t.Fatal("简写旁的真实工作目录应独立脱敏")
	}
	for _, value := range []string{"{{USERNAME_exampleValue}}", "{{other...}}", "{{PASSWORD_...}}suffix"} {
		got := turn.MaskField("password", value)
		if got == value || turn.Restore(got) != value {
			t.Fatal("真实字段应正常替换和还原")
		}
	}
}

// TestShellDirectory 区分目录变量与密码，检查格式边界和同一会话的后续匹配。
func TestShellDirectory(t *testing.T) {
	e := testRulesEngine(t, Config{Environment: true, Secrets: true})
	home := "/Users/" + "sampleuser"
	for _, field := range []string{"PWD", "OLDPWD", "pwd"} {
		turn := e.Begin(field)
		path := home + "/sampleproject"
		src := "`" + field + "=" + path + "`"
		got := turn.Mask(src)
		if turn.Summary().Kinds["PASSWORD"] != 0 || turn.Summary().Kinds["USERNAME"] != 1 || turn.Summary().Kinds["WORKDIR"] != 1 || !strings.HasSuffix(got, "`") || turn.Restore(got) != src {
			t.Errorf("%s 路径分类或边界错误", field)
		}
		next := e.Begin(field)
		plain := next.MaskField(field, home)
		if next.Mask("`"+home+"`") != "`"+plain+"`" || next.Summary().Kinds["USERNAME"] != 2 || next.Summary().Kinds["PASSWORD"] != 0 {
			t.Errorf("%s 路径被误记为密码或包含反引号", field)
		}
	}
	for _, field := range []string{"DB_PWD", "password", "pwd"} {
		turn := e.Begin("config-" + field)
		value := "exampleOnly42"
		if field != "pwd" {
			value = home
		}
		if turn.MaskField(field, value) == value || turn.Summary().Kinds["PASSWORD"] != 1 {
			t.Errorf("%s 密码漏检", field)
		}
	}
}

// TestDirectoryPolicy 目录遵循环境开关，普通密码仍按凭据策略处理。
func TestDirectoryPolicy(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		e := testRulesEngine(t, Config{Secrets: true, Environment: enabled, Actions: map[string]string{"PASSWORD": "block"}})
		turn := e.Begin("shell")
		path := "/opt/app"
		got := turn.MaskField("OLDPWD", path)
		if turn.Summary().Blocked || (got != path) != enabled || turn.Restore(got) != path {
			t.Fatal("目录未遵循环境开关")
		}
		turn.MaskField("pwd", "/exampleOnly42")
		if !turn.Summary().Blocked {
			t.Fatal("单个斜杠开头的密码不应被跳过")
		}
	}
}
