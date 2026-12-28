package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/outbound"
)

// accountHTTP 持有一次查询使用的出口、认证和连接快照；关闭由创建者负责。
type accountHTTP struct {
	// client 与 transport 为本轮 HTTP 资源；config 是仅后端使用的连接。
	client    *http.Client
	transport *http.Transport
	config    QueryConfig
	// headers 保存本轮查询认证，rotated 供认证成功后立即按配置世代保存。
	headers map[string]string
	rotated string
}

// connection 按当前对象独立选择全局代理或直连，旧 provider 和空模式跟随全局，不读取环境代理或泄露代理认证。
func (a *Accounts) connection(ctx context.Context, c QueryConfig, p ProxyChoice) (*accountHTTP, error) {
	if p.Mode == ProxyProvider || p.Mode == "" {
		p.Mode = ProxyGlobal
	}
	var proxy *url.URL
	if p.Mode == ProxyGlobal {
		if a.globalProxy != nil {
			enabled, raw, e := a.globalProxy(ctx)
			if e != nil {
				return nil, errors.New("无法读取全局代理")
			}
			if enabled {
				var e error
				proxy, e = outbound.ParseProxy(raw)
				if e != nil {
					return nil, errors.New("全局代理地址无效")
				}
			}
		}
	} else if p.Mode != ProxyDirect {
		return nil, errors.New("无效网络代理方式")
	}
	t := outbound.Transport(proxy)
	h := &accountHTTP{transport: t, client: &http.Client{Transport: t, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, config: c, headers: map[string]string{}}
	return h, nil
}

// request 请求 JSON 并消除包含 URL、认证或响应正文的外部错误；内部固定路径可含分页参数。
func (h *accountHTTP) request(ctx context.Context, method, path, body string) (any, error) {
	target := h.config.BaseURL + path
	if path == "" {
		target = h.config.URL
	}
	req, e := http.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if e != nil {
		return nil, errors.New("查询请求配置无效")
	}
	for k, v := range h.headers {
		req.Header.Set(k, v)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, e := h.client.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return nil, errors.New("查询取消或超时")
		}
		return nil, errors.New("网络查询失败，请检查站点和出口")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("上游 HTTP %d（请检查认证、权限或接口支持）", resp.StatusCode)
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024+1))
	if e != nil || len(data) > 4*1024*1024 {
		return nil, errors.New("响应读取失败或超过 4 MiB")
	}
	var result any
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	if dec.Decode(&result) != nil {
		return nil, errors.New("上游未返回有效 JSON")
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return nil, errors.New("上游 JSON 含多余内容")
	}
	// 已签到是幂等正常结果，只识别固定词，不向调用方回显外部消息。
	if path == "/api/user/checkin" {
		message := strings.ToLower(textValue(object(result)["message"]))
		if strings.Contains(message, "已签到") || strings.Contains(message, "already checked") || strings.Contains(message, "already signed") {
			return map[string]any{"success": true}, nil
		}
	}

	for _, flag := range []string{"success", "is_active", "isValid"} {
		if v, ok := object(result)[flag].(bool); ok && !v {
			return nil, errors.New("上游业务失败或凭据失效")
		}
	}
	if code, ok := object(result)["code"]; ok {
		v, valid := number(code)
		if !valid || v != 0 {
			return nil, errors.New("上游业务失败，请检查认证与权限")
		}
	}
	return result, nil
}

// authenticate 交换 Sub2API 令牌或安装自定义请求头；调用方须在后续查询前保存轮换结果。
func (h *accountHTTP) authenticate(ctx context.Context) error {
	c := h.config
	switch c.Mode {
	case "sub2api":
		body, _ := json.Marshal(map[string]string{"refresh_token": c.RefreshToken})
		v, e := h.request(ctx, "POST", "/api/v1/auth/refresh", string(body))
		if e != nil {
			return e
		}
		d := object(unwrap(v))
		token := textValue(d["access_token"])
		if token == "" {
			return errors.New("续期未返回访问令牌，请重新配置")
		}
		h.rotated = textValue(d["refresh_token"])
		h.headers["Authorization"] = "Bearer " + token
	case "custom":
		if c.Headers != "" {
			if json.Unmarshal([]byte(c.Headers), &h.headers) != nil {
				return errors.New("请求头 JSON 无效")
			}
		}
	default:
		return errors.New("不支持该查询接入方式")
	}
	return nil
}

// object 安全访问上游 JSON 对象，其他类型作为字段缺失处理。
func object(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// unwrap 兼容带 data 包裹和无包裹响应。
func unwrap(v any) any {
	if d, ok := object(v)["data"]; ok {
		return d
	}
	return v
}

// field 只遍历点分隔对象成员，不执行 JSONPath 或数组脚本。
func field(v any, path string) any {
	if path == "" {
		return nil
	}
	for _, part := range strings.Split(path, ".") {
		if part == "" {
			return nil
		}
		v = object(v)[part]
	}
	return v
}

// number 只接受有限 JSON 数值或可解析数值字符串，拒绝 null、布尔值和空串。
func number(v any) (float64, bool) {
	var s string
	switch n := v.(type) {
	case json.Number:
		s = string(n)
	case string:
		s = strings.TrimSpace(n)
	case float64:
		return n, finite(n)
	default:
		return 0, false
	}
	f, e := strconv.ParseFloat(s, 64)
	return f, e == nil && finite(f)
}

// amount 在字段真实存在且为有效数值时返回指针，零值不视为空。
func amount(v any) *float64 {
	n, ok := number(v)
	if !ok {
		return nil
	}
	return &n
}

// textValue 只接受非空字符串名称，不将其他字段类型转换为名称。
func textValue(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// successStatus 生成带本次成功时间的字段状态。
func successStatus() QueryStatus { return QueryStatus{State: "success", LastSuccess: time.Now().UTC()} }

// failedStatus 标记失败但保留最后成功时间。
func failedStatus(old QueryStatus, e error) QueryStatus {
	old.State = "failed"
	old.Error = e.Error()
	return old
}

// balance 查询账户余额；后台刷新可附带订阅查询，测试余额不附带订阅。
func (h *accountHTTP) balance(ctx context.Context, old AccountBalance, subscriptions bool) (AccountBalance, error) {
	c := h.config
	r := old
	var v any
	var e error
	switch c.Mode {
	case "sub2api":
		v, e = h.request(ctx, "GET", "/api/v1/auth/me?timezone=Asia/Shanghai", "")
	case "custom":
		body := ""
		if c.Method == "POST" {
			body = c.Body
		}
		v, e = h.request(ctx, c.Method, "", body)
	default:
		e = errors.New("不支持该余额查询方式")
	}
	if e != nil {
		return r, e
	}
	var n *float64
	currency := c.Currency
	if currency == "" {
		currency = "USD"
	}
	switch c.Mode {
	case "sub2api":
		d := unwrap(v)
		cash := amount(field(d, "balance"))
		points := amount(field(d, "points"))
		if cash != nil || points != nil {
			total := 0.0
			if cash != nil {
				total += *cash
			}
			if points != nil {
				total += *points
			}
			if finite(total) {
				n = &total
				r.Cash = cash
				r.Points = points
			}
		}
		r.Used = nil
		currency = "USD"
	case "custom":
		n = amount(field(v, c.BalancePath))
		r.Cash, r.Points, r.Used = nil, nil, nil
	}
	if n == nil {
		return r, errors.New("余额字段缺失或不是有限数值")
	}
	r.Amount = n
	r.Currency = currency
	r.Status = successStatus()
	if c.Mode == "sub2api" && subscriptions {
		sub, e := h.request(ctx, "GET", "/api/v1/subscriptions/summary", "")
		if e != nil {
			r.SubscriptionStatus = failedStatus(r.SubscriptionStatus, e)
		} else {
			safe := subscriptionFields(unwrap(sub))
			data, e := json.Marshal(safe)
			if e != nil {
				return r, errors.New("订阅结果格式无效")
			}
			r.Subscription = string(data)
			r.SubscriptionStatus = successStatus()
		}
	}
	return r, nil
}

// subscriptionFields 只保留订阅的额度、周期、到期和展示身份，防止意外返回认证字段。
func subscriptionFields(v any) any {
	switch x := v.(type) {
	case []any:
		r := make([]any, 0, len(x))
		for _, item := range x {
			r = append(r, subscriptionFields(item))
		}
		return r
	case map[string]any:
		r := map[string]any{}
		for k, item := range x {
			switch k {
			case "active_count", "total_used_usd", "group_name", "daily_used_usd", "weekly_used_usd", "monthly_used_usd", "subscriptions", "active_subscriptions", "subscription", "group", "id", "name", "group_id", "status", "expires_at", "start_at", "end_at", "daily_limit_usd", "weekly_limit_usd", "monthly_limit_usd", "daily_usage_usd", "weekly_usage_usd", "monthly_usage_usd", "daily_limit", "weekly_limit", "monthly_limit", "daily_usage", "weekly_usage", "monthly_usage", "daily_reset_at", "weekly_reset_at", "monthly_reset_at":
				r[k] = subscriptionFields(item)
			}
		}
		return r
	default:
		return v
	}
}

// keyInformation 是已可靠归属当前 Key 的上游字段；名称、分组、倍率错误独立记录。
type keyInformation struct {
	// name、group、rate 分别对应上游 Key 名、分组名与有效倍率。
	name  string
	group string
	rate  *float64
	// groupError、rateError 分别记录分组名称和分组倍率接口失败，不妨碍有效字段同步。
	groupError error
	rateError  error
}

// keyCatalog 在单次请求会话中一次性拉取完整 Key 目录、可用分组和分组倍率表，并建立内存索引。
type keyCatalog struct {
	bySecret   map[string][]keyInformation
	groupError error
	rateError  error
}

// fetchCatalog 只执行一次目录分页和至多一次分组/倍率查询；任何分页不完整或掩码缺失均整体报错，不猜测归属。
func (h *accountHTTP) fetchCatalog(ctx context.Context, needGroupName, needRate bool) (*keyCatalog, error) {
	records := make([]map[string]any, 0)
	total, pages := -1, -1
	complete := false
	for page := 1; page <= 100; page++ {
		path := fmt.Sprintf("/api/v1/keys?page=%d&page_size=100", page)
		v, e := h.request(ctx, "GET", path, "")
		if e != nil {
			return nil, e
		}
		d := unwrap(v)
		items, ok := d.([]any)
		if !ok {
			items, ok = object(d)["items"].([]any)
		}
		if !ok {
			return nil, errors.New("上游 Key 列表格式无效")
		}
		for _, item := range items {
			record := object(item)
			full, _ := record["key"].(string)
			if full == "" || strings.Contains(full, "*") {
				return nil, errors.New("上游未返回完整 Key，无法可靠匹配")
			}
			records = append(records, record)
		}
		// 跨页保留总数和总页数；任一元数据变化或两个结束条件冲突都不能证明唯一归属。
		meta := object(d)
		for field, expected := range map[string]*int{"total": &total, "pages": &pages} {
			if raw, present := meta[field]; present {
				n, valid := number(raw)
				if !valid || n < 0 || float64(int(n)) != n || (*expected >= 0 && *expected != int(n)) {
					return nil, errors.New("上游 Key 分页总数无效或发生变化")
				}
				*expected = int(n)
			}
		}
		seen := len(records)
		if (total >= 0 && seen > total) || (pages == 0 && seen > 0) ||
			(total >= 0 && pages >= 0 && (seen == total) != (page >= pages)) {
			return nil, errors.New("上游 Key 分页数量不一致")
		}
		if seen == total || (pages >= 0 && page >= pages) || (total < 0 && pages < 0 && len(items) < 100) {
			complete = true
			break
		}
		if len(items) == 0 {
			return nil, errors.New("上游 Key 分页不完整")
		}
	}
	if !complete {
		return nil, errors.New("上游 Key 分页不完整或超过 100 页")
	}

	cat := &keyCatalog{bySecret: make(map[string][]keyInformation, len(records))}
	// 分组名称和倍率各至多请求一次，按需要拉取。
	groupsByID := map[string]map[string]any{}
	var availableErr error
	if needGroupName || needRate {
		v, e := h.request(ctx, "GET", "/api/v1/groups/available", "")
		if e != nil {
			availableErr = e
		} else if groups, ok := unwrap(v).([]any); ok {
			for _, item := range groups {
				m := object(item)
				if id, ok := number(m["id"]); ok {
					groupsByID[strconv.FormatFloat(id, 'f', -1, 64)] = m
				}
			}
		}
	}
	var rates map[string]any
	var ratesErr error
	if needRate {
		v, e := h.request(ctx, "GET", "/api/v1/groups/rates", "")
		if e != nil {
			ratesErr = e
		} else {
			rates = object(unwrap(v))
		}
	}

	for _, record := range records {
		full, _ := record["key"].(string)
		info := keyInformation{name: textValue(record["name"])}
		groupID, hasGroup := number(record["group_id"])
		groupKey := ""
		group := object(record["group"])
		if hasGroup && groupID > 0 {
			groupKey = strconv.FormatFloat(groupID, 'f', -1, 64)
			if group == nil {
				group = groupsByID[groupKey]
			}
			if group != nil {
				info.group = textValue(group["name"])
			}
			if info.group == "" && groupsByID[groupKey] != nil {
				info.group = textValue(groupsByID[groupKey]["name"])
			}
		}
		if needGroupName && availableErr != nil {
			info.groupError = availableErr
		} else if needGroupName && info.group == "" {
			info.groupError = errors.New("上游未返回有效分组名称")
		}
		if needRate {
			if !hasGroup || groupID <= 0 {
				info.rateError = errors.New("上游未返回有效分组")
			} else if ratesErr != nil {
				info.rateError = ratesErr
			} else if rates != nil && rates[groupKey] != nil {
				info.rate = amount(rates[groupKey])
			} else if group != nil {
				info.rate = amount(group["rate_multiplier"])
			}
			if info.rateError == nil && (info.rate == nil || *info.rate < 0) {
				info.rateError = errors.New("上游倍率字段缺失或不是有限非负数值")
			}
		}
		cat.bySecret[full] = append(cat.bySecret[full], info)
	}
	return cat, nil
}
