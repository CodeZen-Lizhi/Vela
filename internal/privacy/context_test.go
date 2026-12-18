package privacy

import "testing"

// TestCodeContext 普通语法不产生映射，也不能污染后续消息。
func TestCodeContext(t *testing.T) {
	e := testRulesEngine(t, Config{Secrets: true, Environment: true, Personal: true})
	for i, s := range []string{
		"if token == nil {", "password === null", "token: string", "interface Config { password: string; }",
		"password = undefined", "token = null", "token = await getToken()", "const token = process.env.API_TOKEN",
		`password = os.Getenv("DB_PASSWORD")`, "password = $DB_PASSWORD", "PWD=$HOME", "OLDPWD=/",
		"input_token: 4096", `{"output_token":128}`, "next_page_token: null",
		"密码是什么意思？", "密码是用来验证身份的。", "build=1.2.3.4", "order_id=4111111111111111",
	} {
		turn := e.Begin("code")
		if turn.Mask(s) != s || turn.Summary().Hits != 0 {
			t.Errorf("示例 %d 产生误判", i)
		}
	}
	if e.Begin("code").Mask("return undefined") != "return undefined" {
		t.Error("空值污染下一轮")
	}
}

// TestCredentialContext 引号内的字面值、工具字段和独立凭据仍须脱敏。
func TestCredentialContext(t *testing.T) {
	e := testRulesEngine(t, Config{Secrets: true, Environment: true, Personal: true})
	for i, s := range []string{`password="undefined"`, `{"token":"string"}`, "DB_PASSWORD=Example123", "access_token: 4096", "next_page_token: opaqueCursor42", "密码是Example123", "server=1.2.3.4", "card=4111111111111111", "password = getSecret(\"sk-abcdefghijklmnop\")"} {
		turn := e.Begin("")
		if got := turn.Mask(s); got == s || turn.Restore(got) != s {
			t.Errorf("示例 %d 未保护或还原失败", i)
		}
	}
	for _, value := range []string{"null", "string", "undefined"} {
		if e.Begin("").MaskField("password", value) == value {
			t.Error("工具字符串被当成语法")
		}
	}
	turn := e.Begin("")
	if turn.Mask("PWD=/tmp") == "PWD=/tmp" || turn.Summary().Kinds["WORKDIR"] != 1 {
		t.Error("单级路径应按目录处理")
	}
}
