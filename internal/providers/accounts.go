package providers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
	"sync"
)

// accountSchema 在既有供应商数据库中新增从属表；secret 为绑定行身份的完整连接密文，document 只含来源与结果。
const accountSchema = `
CREATE TABLE IF NOT EXISTS provider_accounts (
 provider_id TEXT PRIMARY KEY REFERENCES providers(id) ON DELETE CASCADE, -- 余额所属供应商
 secret BLOB NOT NULL, -- 完整 QueryConfig 密文，含请求头和请求体
 document TEXT NOT NULL, -- 配额、签到与结果，不含认证
 revision TEXT NOT NULL -- 保存配置的世代，拒绝旧请求写回
);
CREATE TABLE IF NOT EXISTS provider_key_queries (
 key_id TEXT PRIMARY KEY REFERENCES provider_keys(id) ON DELETE CASCADE, -- Key 查询归属
 secret BLOB NOT NULL, -- 独立 QueryConfig 密文；复用模式不复制供应商认证
 document TEXT NOT NULL, -- 来源、路径与同步结果
 revision TEXT NOT NULL -- 保存配置的世代
);`

// Accounts 管理余额与 Key 信息查询；网络在 Store 锁和数据库事务外执行，不同供应商有界并发。
type Accounts struct {
	// OnBackgroundRefresh 在启动任务前配置，后台查询结束后通知宿主重读已保存的数据。
	OnBackgroundRefresh func()
	// OnSyncNotice 在主动同步结束后携带汇总结果通知宿主。
	OnSyncNotice func(ProviderRefreshNotice)

	coordInitMu sync.Mutex
	coord       *coordinatorState

	// rotatedDrafts 在 store.mu 保护下暂存「测试余额」草稿已生效的轮换令牌，供紧接着的保存采用。
	rotatedDrafts map[string]rotatedDraftToken

	// store 复用数据库、写锁和凭据库；globalProxy 每次请求读取当前全局出口。
	store       *Store
	globalProxy func(context.Context) (bool, string, error)
}

// NewAccounts 建立外键级联账户表，不改变 Store 结构；调用方负责 Store 生命周期。
func NewAccounts(store *Store, globalProxy func(context.Context) (bool, string, error)) (*Accounts, error) {
	if store == nil {
		return nil, errors.New("供应商数据库尚未初始化")
	}
	if _, err := store.db.Exec(accountSchema); err != nil {
		return nil, fmt.Errorf("初始化账户表: %w", err)
	}
	return &Accounts{store: store, globalProxy: globalProxy}, nil
}

// provider 读取当前供应商文档，余额配置缺省站点与出口均来自它。
func (a *Accounts) provider(ctx context.Context, id string) (providerDocument, error) {
	var raw string
	err := a.store.db.QueryRowContext(ctx, "SELECT document FROM providers WHERE id=?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return providerDocument{}, errProviderMissing
	}
	if err != nil {
		return providerDocument{}, err
	}
	var p providerDocument
	err = a.store.decodeDocument([]byte(raw), &p)
	return p, err
}

// accountConfig 解密指定行的连接；表名只接受模块内部两个固定值。
func (a *Accounts) accountConfig(ctx context.Context, table, id string) (QueryConfig, string, string, error) {
	return accountConfigFrom(ctx, a.store.db, a.store, table, id)
}

// queryRower 抽象数据库或事务读取接口，便于在事务内读取同一连接配置而不另开连接。
type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// accountConfigFrom 在指定查询器（DB 或当前事务）上读取并解密连接配置。
func accountConfigFrom(ctx context.Context, q queryRower, s *Store, table, id string) (QueryConfig, string, string, error) {
	column := "provider_id"
	if table == "provider_key_queries" {
		column = "key_id"
	} else if table != "provider_accounts" {
		return QueryConfig{}, "", "", errors.New("无效账户表")
	}
	var sealed []byte
	var doc, rev string
	err := q.QueryRowContext(ctx, "SELECT secret,document,revision FROM "+table+" WHERE "+column+"=?", id).Scan(&sealed, &doc, &rev)
	if err != nil {
		return QueryConfig{}, "", "", err
	}
	master, err := s.existingMasterKey()
	if err != nil {
		return QueryConfig{}, "", "", err
	}
	raw, err := open(master, secretBinding(table+":"+id), sealed)
	if err != nil {
		return QueryConfig{}, "", "", err
	}
	var c QueryConfig
	err = json.Unmarshal(raw, &c)
	return c, doc, rev, err
}

// masked 隐藏所有可携带认证的字段，不向页面回传任何密钥片段。
func (c QueryConfig) masked() QueryConfig {
	for _, v := range []*string{&c.RefreshToken, &c.AccessToken, &c.APIKey, &c.Headers, &c.Body} {
		if *v != "" {
			*v = "***"
		}
	}
	if u, err := url.Parse(c.URL); err == nil && u.RawQuery != "" {
		query := u.Query()
		for key, values := range query {
			for i := range values {
				values[i] = "***"
			}
			query[key] = values
		}
		u.RawQuery = query.Encode()
		c.URL = u.String()
	}
	return c
}

// normalizeQuery 合并留空秘密并校验请求边界；方式改变不复用旧认证。
// forKey=true 表示 Key 的独立覆盖连接，只允许 sub2api。
func normalizeQuery(c, old QueryConfig, base string, forKey bool) (QueryConfig, error) {
	if c.Mode == old.Mode && c.Mode != "" {
		if c.URL == "" || c.URL == old.masked().URL {
			c.URL = old.URL
		}
		if current, e := url.Parse(c.URL); e == nil {
			if previous, e := url.Parse(old.URL); e == nil {
				values := current.Query()
				for key, entries := range values {
					for i, value := range entries {
						if (value == "***" || value == "") && i < len(previous.Query()[key]) {
							entries[i] = previous.Query()[key][i]
						}
					}
					values[key] = entries
				}
				current.RawQuery = values.Encode()
				c.URL = current.String()
			}
		}
		n := []*string{&c.RefreshToken, &c.Headers, &c.Body}
		o := []string{old.RefreshToken, old.Headers, old.Body}
		for i, ptr := range n {
			if *ptr == "" || *ptr == "***" {
				*ptr = o[i]
			}
		}
	}
	if c.Mode == "" {
		return QueryConfig{}, nil
	}
	if c.BaseURL == "" {
		c.BaseURL = base
	}
	if c.Currency == "" {
		c.Currency = "USD"
	}
	switch c.Mode {
	case "sub2api":
		if c.RefreshToken == "" || c.RefreshToken == "***" {
			return c, errors.New("请填写 Refresh Token")
		}
		if err := accountURL(c.BaseURL); err != nil {
			return c, err
		}
		c.BaseURL = strings.TrimRight(c.BaseURL, "/")
		return c, nil
	case "custom":
		if forKey {
			return c, errors.New("Key 独立查询连接仅支持 Sub2API，不支持自定义 URL 同步 Key")
		}
		if c.Method == "" {
			c.Method = "GET"
		}
		if c.Method != "GET" && c.Method != "POST" {
			return c, errors.New("仅支持 GET 或 POST")
		}
		if err := customAccountURL(c.URL); err != nil {
			return c, err
		}
		if strings.TrimSpace(c.BalancePath) == "" {
			return c, errors.New("请填写余额字段路径")
		}
		if c.Headers != "" {
			var h map[string]string
			if json.Unmarshal([]byte(c.Headers), &h) != nil || h == nil {
				return c, errors.New("请求头必须是 JSON 字符串对象")
			}
			for k, v := range h {
				if strings.ContainsAny(k+v, "\r\n") {
					return c, errors.New("请求头不能包含换行")
				}
			}
		}
		if c.Body != "" && !json.Valid([]byte(c.Body)) {
			return c, errors.New("POST 请求体必须是合法 JSON")
		}
		return c, nil
	default:
		return c, errors.New("接入方式仅支持 Sub2API 或自定义 API")
	}
}

// accountURL 限制查询地址为不含 URL 认证和查询秘密的 HTTP(S) 地址。
func accountURL(raw string) error {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("查询地址必须是有效 HTTP(S) 地址，不含账号密码、查询参数或片段；认证请放请求头或 JSON 体")
	}
	return nil
}

// customAccountURL 支持自定义 GET/POST 查询参数；参数随完整连接加密，读取时全部掩码。
func customAccountURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("查询地址格式无效")
	}
	if _, err = url.ParseQuery(u.RawQuery); err != nil {
		return errors.New("URL 查询参数格式无效")
	}
	u.RawQuery = ""
	return accountURL(u.String())
}

// finite 区分可用数值与 NaN、无穷值。
func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// writeAccount 加密配置并原子保存记录；调用方持有 Store.mu。
func (a *Accounts) writeAccount(ctx context.Context, table, id string, c QueryConfig, doc any, revision string) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	master, err := a.store.sealingMasterKey(ctx)
	if err != nil {
		return err
	}
	sealed, err := seal(master, secretBinding(table+":"+id), raw)
	if err != nil {
		return err
	}
	col := "provider_id"
	if table == "provider_key_queries" {
		col = "key_id"
	} else if table != "provider_accounts" {
		return errors.New("无效账户表")
	}
	_, err = a.store.db.ExecContext(ctx, "INSERT INTO "+table+"("+col+",secret,document,revision) VALUES(?,?,?,?) ON CONFLICT("+col+") DO UPDATE SET secret=excluded.secret,document=excluded.document,revision=excluded.revision", id, sealed, string(data), revision)
	if err == nil {
		a.noteAuthConfig(table, id, c)
	}
	return err
}

// ProviderAccount 读取本地余额连接与状态；缺省未配置，不进行网络查询。
func (a *Accounts) ProviderAccount(ctx context.Context, id string) (ProviderAccount, error) {
	if _, err := a.provider(ctx, id); err != nil {
		return ProviderAccount{}, err
	}
	c, raw, _, err := a.accountConfig(ctx, "provider_accounts", id)
	r := ProviderAccount{ProviderID: id, Balance: AccountBalance{Status: QueryStatus{State: "unknown"}, SubscriptionStatus: QueryStatus{State: "unknown"}, Checkin: QueryStatus{State: "unknown"}}}
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if err = json.Unmarshal([]byte(raw), &r); err != nil {
		return r, err
	}
	r.Config = c.masked()
	return r, nil
}

// ProviderKeyQuery 读取本地来源；尚未保存时默认跟随供应商、名称和倍率手动。
func (a *Accounts) ProviderKeyQuery(ctx context.Context, id string) (ProviderKeyQuery, error) {
	var exists bool
	if err := a.store.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM provider_keys WHERE id=?)", id).Scan(&exists); err != nil {
		return ProviderKeyQuery{}, err
	}
	if !exists {
		return ProviderKeyQuery{}, errKeyMissing
	}
	c, raw, _, err := a.accountConfig(ctx, "provider_key_queries", id)
	r := ProviderKeyQuery{KeyID: id, ReuseProvider: true, NameSource: "manual", MultiplierSource: "manual", NameStatus: QueryStatus{State: "unknown"}, MultiplierStatus: QueryStatus{State: "unknown"}}
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if err = json.Unmarshal([]byte(raw), &r); err != nil {
		return r, err
	}
	r.Config = c.masked()
	return r, nil
}

// keyQueryDefaults 返回未保存查询行时的默认文档。
func keyQueryDefaults(id string) ProviderKeyQuery {
	return ProviderKeyQuery{KeyID: id, ReuseProvider: true, NameSource: "manual", MultiplierSource: "manual", NameStatus: QueryStatus{State: "unknown"}, MultiplierStatus: QueryStatus{State: "unknown"}}
}

// defaultProviderMode 读取供应商默认连接方式；未配置返回空串。
func (a *Accounts) defaultProviderMode(ctx context.Context, providerID string) string {
	c, _, _, err := a.accountConfig(ctx, "provider_accounts", providerID)
	if err != nil {
		return ""
	}
	return c.Mode
}

// normalizeKeyQueryDraft 校验并归一化来源选择；仅 Sub2API 有效连接允许非手动来源。
func normalizeKeyQueryDraft(d ProviderKeyQueryDraft, defaultMode, ownMode string) (ProviderKeyQueryDraft, error) {
	if d.NameSource == "" {
		d.NameSource = "manual"
	}
	if d.MultiplierSource == "" {
		d.MultiplierSource = "manual"
	}
	if d.NameSource != "manual" && d.NameSource != "upstream_key" && d.NameSource != "upstream_group" {
		return d, errors.New("无效名称来源")
	}
	if d.MultiplierSource != "manual" && d.MultiplierSource != "upstream" {
		return d, errors.New("无效倍率来源")
	}
	effectiveMode := ownMode
	if d.ReuseProvider {
		effectiveMode = defaultMode
	}
	if effectiveMode != "sub2api" && (d.NameSource != "manual" || d.MultiplierSource != "manual") {
		return d, errors.New("当前查询连接仅支持手动名称与手动倍率；上游 Key 同步需要 Sub2API 连接")
	}
	return d, nil
}

// applyQueryDraft 将来源草稿写入状态结构，保留既有状态与只读分组。
func applyQueryDraft(q *ProviderKeyQuery, d ProviderKeyQueryDraft) {
	q.ReuseProvider = d.ReuseProvider
	q.Config = QueryConfig{}
	q.NameSource = d.NameSource
	q.MultiplierSource = d.MultiplierSource
	q.NamePath, q.GroupPath, q.MultiplierPath, q.KeyPath = "", "", "", ""
}

// SaveProviderKeyQuery 本地保存来源与独立连接并立即返回；需要同步时在后台异步执行。
func (a *Accounts) SaveProviderKeyQuery(ctx context.Context, id string, d ProviderKeyQueryDraft) (ProviderKeyQuery, error) {
	_, refresh, providerID, err := a.saveProviderKeyQueryLocal(ctx, id, d)
	if err != nil {
		return ProviderKeyQuery{}, err
	}
	if refresh {
		a.enqueueProviderSync(providerID, false, false, []string{id}, true)
	}
	return a.ProviderKeyQuery(ctx, id)
}

func (a *Accounts) saveProviderKeyQueryLocal(ctx context.Context, id string, d ProviderKeyQueryDraft) (ProviderKeyQuery, bool, string, error) {
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	var pid, doc string
	if e := a.store.db.QueryRowContext(ctx, "SELECT provider_id,document FROM provider_keys WHERE id=?", id).Scan(&pid, &doc); e != nil {
		return ProviderKeyQuery{}, false, "", e
	}
	p, e := a.provider(ctx, pid)
	if e != nil {
		return ProviderKeyQuery{}, false, "", e
	}
	old, raw, rev, e := a.accountConfig(ctx, "provider_key_queries", id)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return ProviderKeyQuery{}, false, "", e
	}
	oldQ := keyQueryDefaults(id)
	if raw != "" {
		if e = json.Unmarshal([]byte(raw), &oldQ); e != nil {
			return ProviderKeyQuery{}, false, "", e
		}
	}
	ownConfig := QueryConfig{}
	if !d.ReuseProvider {
		oldOwn := QueryConfig{}
		if !oldQ.ReuseProvider {
			oldOwn = old
		}
		ownConfig, e = normalizeQuery(d.Config, oldOwn, p.URL, true)
		if e != nil {
			return ProviderKeyQuery{}, false, "", e
		}
		if ownConfig.Mode != "sub2api" {
			return ProviderKeyQuery{}, false, "", errors.New("Key 独立查询连接仅支持 Sub2API")
		}
	}
	defaultMode := a.defaultProviderMode(ctx, pid)
	ownMode := ownConfig.Mode
	d, e = normalizeKeyQueryDraft(d, defaultMode, ownMode)
	if e != nil {
		return ProviderKeyQuery{}, false, "", e
	}
	q := oldQ
	q.KeyID = id
	applyQueryDraft(&q, d)
	// 连接、来源或密钥未变时，普通保存不重复触发同步；切到自动或新设独立来源时异步补查。
	changed := (q.ReuseProvider != oldQ.ReuseProvider || q.NameSource != oldQ.NameSource ||
		q.MultiplierSource != oldQ.MultiplierSource || (!d.ReuseProvider && ownConfig != old))
	refresh := changed && (q.NameSource != "manual" || q.MultiplierSource == "upstream")
	if changed || rev == "" {
		rev = rand.Text()
	}
	if err := a.writeKeyQuery(ctx, id, ownConfig, q, rev, []byte(doc)); err != nil {
		return ProviderKeyQuery{}, false, "", err
	}
	return q, refresh, pid, nil
}

// RefreshProviderKey 主动同步指定 Key 的上游字段并返回最新状态；全手动或不可同步连接不访问网络。
func (a *Accounts) RefreshProviderKey(ctx context.Context, id string) (ProviderKeyQuery, error) {
	work := newSyncWork(true)
	// 查出所属供应商后只针对当前 Key 执行
	var providerID string
	if err := a.store.db.QueryRowContext(ctx, "SELECT provider_id FROM provider_keys WHERE id=?", id).Scan(&providerID); err != nil {
		return ProviderKeyQuery{}, errKeyMissing
	}
	work.addProviderKeys(providerID, []string{id})
	a.syncNowWork(ctx, work, true)
	q, err := a.ProviderKeyQuery(context.Background(), id)
	if ctx.Err() != nil {
		return q, ctx.Err()
	}
	return q, err
}

// RefreshProviderAccounts 主动同步指定或全部供应商；有界并发执行并在完成后返回汇总，不阻塞本地配置保存。
func (a *Accounts) RefreshProviderAccounts(ctx context.Context, id string) (ProviderAccountRefresh, error) {
	if id != "" {
		if _, err := a.provider(ctx, id); err != nil {
			return ProviderAccountRefresh{}, err
		}
	}
	rep := a.syncNow(ctx, id, true, true, true)
	return a.buildRefreshSnapshot(ctx, id, rep)
}

// buildRefreshSnapshot 汇总本轮失败及刷新后的本地状态，已删除的对象不再返回。
func (a *Accounts) buildRefreshSnapshot(ctx context.Context, id string, rep ProviderSyncReport) (ProviderAccountRefresh, error) {
	result := ProviderAccountRefresh{Accounts: []ProviderAccount{}, Keys: []ProviderKeyQuery{}, Failures: rep.Failures}
	if result.Failures == nil {
		result.Failures = []ProviderSyncFailure{}
	}
	ids := []string{}
	if id != "" {
		ids = append(ids, id)
	} else {
		var err error
		ids, err = a.allProviderIDs(ctx)
		if err != nil {
			return result, errors.New("读取供应商列表失败")
		}
	}
	for _, pid := range ids {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		account, err := a.ProviderAccount(ctx, pid)
		if err != nil {
			if accountObjectMissing(err) {
				continue
			}
			return result, err
		}
		rows, err := a.store.keyRows(ctx, pid)
		if err != nil {
			continue
		}
		for _, row := range rows {
			q, qerr := a.ProviderKeyQuery(ctx, row.id)
			if qerr == nil {
				result.Keys = append(result.Keys, q)
			}
		}
		result.Accounts = append(result.Accounts, account)
	}
	return result, nil
}

// SyncProviderAccounts 同步执行指定或全部供应商查询，供内部测试与定时任务直接使用。
func (a *Accounts) SyncProviderAccounts(ctx context.Context, id string, balance, keyInfo bool) ProviderSyncReport {
	return a.syncNow(ctx, id, balance, keyInfo, true)
}

// accountObjectMissing 识别批次快照在正常删除后失效的错误；不把数据库或凭据故障当成删除。
func accountObjectMissing(err error) bool {
	return errors.Is(err, errKeyMissing) || errors.Is(err, errProviderMissing) || errors.Is(err, sql.ErrNoRows)
}
