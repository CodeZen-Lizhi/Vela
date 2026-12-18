package privacy

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// matcher 按顺序应用编译好的规则，有捕获组时取第一个参与匹配的组。
type matcher struct {
	// kind 和 action 为类型与动作，re 用于文本匹配。
	kind, action string
	re           *regexp.Regexp
}

// match 仅保留原文中的起止字节偏移、类型与策略。
type match struct {
	lo, hi       int
	kind, action string
}

// credentialField 同时用于结构化工具输入和配置文件文本。
const credentialField = `(?i)(?:api key|[\w.-]*(?:password|passwd|pwd|passphrase|_pass|secret(?:[_-]?(?:key|id))?|credential|token|api[_-]?key|access[_-]?key(?:[_-]?id)?|private[_-]?key)|密码|口令|令牌|密钥|authorization|cookie)`

// fieldRE 只匹配完整的凭据字段。
var fieldRE = regexp.MustCompile("^" + credentialField + "$")

// fieldKind 文本和结构化字段共用分类。只有独立目录变量搭配绝对路径才交给环境规则。
func fieldKind(k, value string) string {
	if !fieldRE.MatchString(k) {
		return ""
	}
	shell := k == "PWD" || k == "OLDPWD"
	k = strings.ToLower(k)
	switch {
	case shell && (value == "/" || value == "$HOME" || value == "$PWD"):
		return ""
	case shell && strings.HasPrefix(value, "/") && !strings.Contains(value[1:], "/"):
		return "WORKDIR"
	case (k == "pwd" || k == "oldpwd") && strings.HasPrefix(value, "/") && strings.Contains(value[1:], "/"):
		// 用户主目录由路径规则分别提取用户名、项目名，避免整条路径进入密码映射。
		if strings.HasPrefix(value, "/Users/") || strings.HasPrefix(value, "/home/") {
			return ""
		}
		return "WORKDIR"
	case k == "cookie":
		return "COOKIE"
	case k == "authorization":
		return "AUTH"
	case strings.HasSuffix(k, "token") || k == "令牌":
		return "TOKEN"
	case strings.Contains(k, "pass") || strings.HasSuffix(k, "pwd") || k == "密码" || k == "口令":
		return "PASSWORD"
	default:
		return "API_KEY"
	}
}

// fieldRule 将字段分类与对应的开关、动作一起应用，避免目录继承密码的拦截策略。
func (e *Engine) fieldRule(key, value string) (string, string) {
	kind := fieldKind(key, value)
	enabled := e.config.Secrets
	if kind == "WORKDIR" {
		enabled = e.config.Environment
	}
	if kind == "" || !enabled {
		return "", "off"
	}
	return kind, e.config.Actions[kind]
}

// usageCount 只匹配用量字段中的非负整数字面量。
var usageCount = regexp.MustCompile(`^[0-9]+[};]?$`)

// codeReference 识别环境变量和不带实参的调用，含实参的表达式仍交给凭据规则。
var codeReference = regexp.MustCompile(`^(?:\$[A-Z_][A-Z0-9_]*|process\.env\.[A-Za-z_]\w*|(?:await[ \t]+)?[a-zA-Z_]\w*(?:\.\w+)*\(\)|(?:os\.Getenv|System\.getenv|os\.getenv)\(["'][A-Za-z_]\w*["']\))[;}]?(?:\s|,|$)`)

// nonLiteralField 仅判断文本中未加引号的字段，结构化字符串和带引号的值仍按原规则保护。
func nonLiteralField(key, separator, value, rest string) bool {
	sep := strings.TrimSpace(separator)
	if sep == "是" {
		switch strings.TrimRight(value, "？?！!") {
		case "什么", "什么意思", "用来验证身份的", "用于验证身份的":
			return true
		}
	}
	if sep == "=" && strings.HasPrefix(value, "=") && (value == "=" || value == "==") {
		return true
	}
	switch strings.ToLower(key) {
	case "input_token", "output_token", "total_token", "prompt_token", "completion_token":
		return usageCount.MatchString(value)
	}
	if sep != "=" && !strings.HasSuffix(sep, ":") {
		return false
	}
	switch strings.TrimRight(value, ";}") {
	case "undefined", "null", "nil", "None":
		return true
	case "string", "String":
		return sep == ":"
	}
	return codeReference.MatchString(rest)
}

// abbreviatedAlias 仅跳过整个值为内置代号简写的情况，不能用于还原或豁免相邻内容。
var abbreviatedAlias = regexp.MustCompile(`^\{\{(?:USERNAME|WORKDIR|HOSTNAME|PRIVATE_IP|PUBLIC_IP|GIT|DOMAIN|TIMEZONE|LOCALE|PRIVATE_KEY|API_KEY|TOKEN|AUTH|COOKIE|PASSWORD|EMAIL|PHONE|ID_CARD|BANK_CARD|TERM)_?(?:\.{3}|…)\}\}$`)

// dummy 识别环境变量引用、使用示例与已遮盖字段。
func dummy(v string) bool {
	return strings.Trim(v, "*") == "" || strings.HasPrefix(v, "${") && strings.HasSuffix(v, "}") || strings.HasPrefix(v, "YOUR_") || aliasRE.FindString(v) == v || abbreviatedAlias.MatchString(v)
}

// compile 为此设置版本建立固定扫描顺序，禁止未知规则动作及空匹配。
func (e *Engine) compile(c Config) error {
	kinds := map[string]bool{}
	add := func(enabled bool, k, p string) {
		kinds[k] = true
		if enabled && c.Actions[k] != "off" {
			e.rules = append(e.rules, matcher{k, c.Actions[k], regexp.MustCompile(p)})
		}
	}
	add(c.Secrets, "PRIVATE_KEY", `-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----[\s\S]+?-----END (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`)
	add(c.Secrets, "API_KEY", `\b(?:(?:sk-|rk-|gsk_|xai-|AIza|LTAI|AKID|gh[pousr]_|github_pat_|glpat-|xox[baprs]-|npm_|pypi-|hf_|sk_live_|[a-z]{2,4}_sk_)[\w-]{12,}|(?:AKIA|ASIA)[0-9A-Z]{16})`)
	add(c.Secrets, "TOKEN", `\beyJ[\w-]+\.[\w-]+\.[\w-]+`)
	add(c.Secrets, "AUTH", `(?i)\b(?:bearer|authorization[ \t]*:[ \t]*basic)[ \t]+([^\s"',;]+)`)
	add(c.Secrets, "COOKIE", `(?im)\bcookie\s*:\s*([^\r\n"']+)`)
	add(c.Secrets, "PASSWORD", `://[^\s:/@]*:([^\s/?#]+)@`)
	if c.Secrets || c.Environment {
		e.rules = append(e.rules, matcher{"field", "", regexp.MustCompile(`(` + credentialField + `)["']?[ \t]*(?:[:=：]|是|为)[ \t]*(?:"((?:[^"\\]|\\.)+)"|'([^']+)'|([^\s,;'"，。]+))`)})
	}
	add(c.Personal, "EMAIL", `[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}`)
	add(c.Personal, "PHONE", `(?:\+?86[- ]?)?1[3-9][0-9]{9}`)
	add(c.Personal, "ID_CARD", `[1-9]\d{16}[\dXx]`)
	add(c.Personal, "BANK_CARD", `[3-6](?:[ -]?\d){12,18}`)
	add(c.Environment, "USERNAME", `(?i)(?:[/\\](?:home|users)[/\\]|\b(?:user|username)[:=]\s*)([^\s/\\"'<>]+)`)
	add(c.Environment, "WORKDIR", `(?i)[a-z]:\\+Users\\+[^\\/\s]+\\+([^\\/"'<>\s]+)`)
	add(c.Environment, "WORKDIR", `(?i)(?:/(?:Users|home)/[^/\s]+/(?:projects|[^/\s]+Projects|work|repos|src|code|dev|workspace)/|/(?:Users|home)/[^/\s]+/)([^\s/"'<>]+)`)
	add(c.Environment, "WORKDIR", `(?i)(?:<cwd>|(?:working directory|cwd|workdir)[:=]\s*)/(?:[^/\s]+/)*([^/\s"'<>]+)`)
	add(c.Environment, "HOSTNAME", `(?i)(?:\b(?:host|hostname)\s*[:=]\s*["']?|\b[\w.-]+@)([\w.-]+)`)
	ipPattern := `\b(?:\d{1,3}\.){3}\d{1,3}\b|(?:[0-9A-Fa-f]{0,4}:){2,7}[0-9A-Fa-f]{0,4}`
	add(c.Environment, "PRIVATE_IP", ipPattern)
	add(c.Environment, "PUBLIC_IP", ipPattern)
	add(c.Environment, "GIT", `(?:git@[\w.-]+:|(?:https?|ssh|git)://[^/\s]+/)([\w./-]+\.git)\b`)
	add(c.Environment, "DOMAIN", `(?i)\b[\w.-]+\.(?:internal|local|corp|lan|intranet)\b`)
	add(c.Environment, "TIMEZONE", `\b(?:Asia|Europe|America|Australia|Pacific|Africa)/[A-Za-z_/-]+`)
	add(c.Environment, "LOCALE", `\b(?:zh|en|fr|ja|ko|de|es|ru)[-_](?:[A-Z]{2}|Hans|Hant)\b`)
	kinds["TERM"] = true
	for _, w := range c.Words {
		w = strings.TrimSpace(w)
		if w == "" {
			continue
		}
		if len(w) > 1024 {
			return errors.New("脱敏词不能超过 1024 字节")
		}
		p := regexp.QuoteMeta(w)
		if c.IgnoreCase {
			p = "(?i)" + p
		}
		add(true, "TERM", p)
	}
	for k, a := range c.Actions {
		if !kinds[k] || !validAction(a) {
			return errors.New("未知的脱敏类型或动作")
		}
	}
	nameRE := regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,23}$`)
	for i, r := range c.Rules {
		if len(r.Pattern) > 1024 {
			return fmt.Errorf("第 %d 条正则表达式不能超过 1024 字节", i+1)
		}
		re, err := regexp.Compile(r.Pattern)
		if !validAction(r.Action) || kinds[r.Name] || !nameRE.MatchString(r.Name) || err != nil || re.MatchString("") {
			return fmt.Errorf("第 %d 条正则规则无效，请检查标识、表达式和动作", i+1)
		}
		kinds[r.Name] = true
		if r.Action != "off" {
			e.rules = append(e.rules, matcher{r.Name, r.Action, re})
		}
	}
	return nil
}

// validAction 校验内置与自定义动作，省略时默认替换。
func validAction(a string) bool { return a == "" || a == "mask" || a == "block" || a == "off" }

// scan 缓存规则的命中区间副本，已知值按每轮会话单独处理。
func (e *Engine) scan(s string) []match {
	hash := sha256.Sum256([]byte(s))
	e.mu.Lock()
	cached, ok := e.cache[hash]
	e.mu.Unlock()
	if ok {
		return append([]match(nil), cached...)
	}
	var hits []match
	reserved := aliasRE.FindAllStringIndex(s, -1)
	for _, r := range e.rules {
		if !r.possible(s) {
			continue
		}
		for _, m := range r.re.FindAllStringSubmatchIndex(s, -1) {
			k, a := r.kind, r.action
			j := 0
			if len(m) > 2 {
				j = 2
			}
			if k == "field" {
				j = 4
			}
			for j < len(m) && m[j] < 0 {
				j += 2
			}
			if j >= len(m) {
				j = 0
			}
			lo, hi := m[j], m[j+1]
			if k == "field" {
				key := s[m[2]:m[3]]
				if j == 8 && nonLiteralField(key, s[m[3]:lo], s[lo:hi], s[lo:]) {
					continue
				}
				k, a = e.fieldRule(key, s[lo:hi])
			}
			if a == "off" {
				continue
			}
			if k == "USERNAME" || k == "WORKDIR" {
				hi = lo + len(strings.TrimRight(s[lo:hi], "`"))
			}
			if k == "AUTH" && (strings.EqualFold(s[lo:hi], "Bearer") || strings.EqualFold(s[lo:hi], "Basic")) {
				continue
			}
			if lo == hi || !validHit(k, s, lo, hi, e.config.WholeWord) {
				continue
			}
			inside := false
			for _, p := range reserved {
				if lo < p[1] && hi > p[0] {
					inside = true
					break
				}
			}
			if !inside {
				hits = append(hits, match{lo, hi, k, a})
			}
		}
	}
	if len(hits) < 64 {
		e.mu.Lock()
		if len(e.cache) >= 4096 {
			clear(e.cache)
		}
		e.cache[hash] = append([]match(nil), hits...)
		e.mu.Unlock()
	}
	return hits
}

// boundary 只允许整词边界，保留摘要、标识符和更长数字。
func boundary(s string, lo, hi int) bool {
	l, _ := utf8.DecodeLastRuneInString(s[:lo])
	r, _ := utf8.DecodeRuneInString(s[hi:])
	for _, v := range []rune{l, r} {
		if unicode.IsLetter(v) || unicode.IsDigit(v) || v == '_' {
			return false
		}
	}
	return true
}

// validHit 结合号码校验、示例域和编程上下文过滤误报。
func validHit(k, s string, lo, hi int, whole bool) bool {
	v := s[lo:hi]
	switch k {
	case "USERNAME", "WORKDIR":
		return !abbreviatedAlias.MatchString(v)
	case "TERM":
		return !whole || boundary(s, lo, hi)
	case "PRIVATE_IP", "PUBLIC_IP", "HOSTNAME":
		if versionPrefix.MatchString(s[max(0, lo-32):lo]) {
			return false
		}
		ip, err := netip.ParseAddr(v)
		if err != nil {
			return k == "HOSTNAME" && v != "localhost" && !strings.Contains(v, ".")
		}
		return k != "HOSTNAME" && !ip.IsLoopback() && !ip.IsUnspecified() && ip.IsPrivate() == (k == "PRIVATE_IP")
	case "PHONE", "ID_CARD", "BANK_CARD":
		if lo > 0 && isASCIIWord(s[lo-1]) || hi < len(s) && isASCIIWord(s[hi]) {
			return false
		}
		if orderPrefix.MatchString(s[max(0, lo-32):lo]) && (k == "PHONE" || k == "BANK_CARD") {
			return false
		}
		if k == "PHONE" {
			return true
		}
		if k == "ID_CARD" {
			if _, err := time.Parse("20060102", v[6:14]); err != nil {
				return false
			}
			sum := 0
			for i, w := range []int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2} {
				sum += int(v[i]-'0') * w
			}
			return strings.ToUpper(v)[17] == "10X98765432"[sum%11]
		}
		sum, n := 0, 0
		for i := len(v) - 1; i >= 0; i-- {
			if v[i] < '0' {
				continue
			}
			x := int(v[i] - '0')
			if n%2 == 1 {
				x *= 2
				if x > 9 {
					x -= 9
				}
			}
			sum += x
			n++
		}
		return sum%10 == 0
	case "EMAIL":
		if hi < len(s) && s[hi] == ':' && strings.HasPrefix(v, "git@") {
			return false
		}
		if lo > 0 && s[lo-1] == ':' && strings.Contains(s[:lo], "://") {
			return false
		}
		return !strings.HasSuffix(strings.ToLower(v), "@example.com") && !strings.HasSuffix(v, ".invalid") && !strings.HasSuffix(v, ".test")
	case "API_KEY", "TOKEN", "PASSWORD", "COOKIE", "AUTH":
		return !dummy(v)
	}
	return true
}

// versionPrefix 标识四段版本号而非 IP。
var versionPrefix = regexp.MustCompile(`(?i)(?:\b(?:version|ver|build)|版本号?)["' :=：]*$`)

// orderPrefix 排除订单号等明确的业务编号。
var orderPrefix = regexp.MustCompile(`(?i)(?:order[_-]?id|trace[_-]?id|订单号|编号)["' :=：]*$`)

// isASCIIWord 判断编号是否嵌在标识符中。
func isASCIIWord(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
}

// possible 用必要的字面特征跳过无关规则，尤其是长代码文本。
func (r matcher) possible(s string) bool {
	switch r.kind {
	case "AUTH":
		return strings.ContainsAny(s, "Bb") && strings.ContainsAny(s, " \t")
	case "API_KEY":
		return strings.ContainsAny(s, "-_A") || strings.Contains(s, "LTAI")
	case "USERNAME", "WORKDIR":
		return strings.ContainsAny(s, "/\\:=")
	case "HOSTNAME":
		return strings.ContainsAny(s, "@:=")
	case "EMAIL", "PASSWORD":
		return strings.Contains(s, "@")
	case "PUBLIC_IP", "PRIVATE_IP":
		return strings.ContainsAny(s, ".:")
	case "DOMAIN":
		return strings.Contains(s, ".")
	case "PRIVATE_KEY":
		return strings.Contains(s, "PRIVATE KEY")
	case "GIT":
		return strings.Contains(s, ".git")
	case "field":
		return strings.ContainsAny(s, "=:：是为")
	case "TIMEZONE":
		return strings.Contains(s, "/")
	case "LOCALE":
		return strings.ContainsAny(s, "-_")
	case "TOKEN":
		return strings.Contains(s, "eyJ")
	case "COOKIE":
		return strings.Contains(s, ":")
	case "PHONE", "ID_CARD", "BANK_CARD":
		return strings.ContainsAny(s, "0123456789")
	}
	return true
}
