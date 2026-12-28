package providers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const (
	// 单次上游网络请求超时与单轮供应商同步总预算。
	accountRequestTimeout = 20 * time.Second
	providerSyncTimeout   = 60 * time.Second
	// 不同供应商并发的有界上限；不作为业务配置暴露。
	maxConcurrentProviders = 4
)

// sessionKey 标识可安全共享认证与目录缓存的查询会话身份（连接配置 + 认证 + 适用出口）。
type sessionKey struct {
	mode, baseURL, method, url, balancePath string
	credential, headers, body               string
	proxyMode, proxyURL                     string
}

// querySession 是一个同步供应商范围内的可复用会话；单供应商内串行使用，批次结束释放传输资源。
type querySession struct {
	http          *accountHTTP
	tokens        map[string]bool
	authAttempted bool
	authErr       error
	catalog       *keyCatalog
	catalogErr    error
	catalogLoaded bool
	catalogNeedG  bool
	catalogNeedR  bool
}

// syncWork 聚合一轮要执行的同步任务，按供应商归并。
type syncWork struct {
	balance map[string]bool
	keys    map[string]map[string]bool // providerID -> keyID 集合；空串占位表示全部 Key
	manual  bool                       // 主动操作（非静默后台）
}

// newSyncWork 创建空的同步任务集合；manual 控制是否记录可见失败状态。
func newSyncWork(manual bool) *syncWork {
	return &syncWork{balance: map[string]bool{}, keys: map[string]map[string]bool{}, manual: manual}
}

// addProviderBalance 将指定供应商余额加入同步范围。
func (w *syncWork) addProviderBalance(pid string) {
	if w.balance == nil {
		w.balance = map[string]bool{}
	}
	w.balance[pid] = true
}

// addProviderKeys 将指定供应商的 Key（keyIDs 为 nil 表示全部）加入同步范围。
func (w *syncWork) addProviderKeys(pid string, keyIDs []string) {
	if w.keys == nil {
		w.keys = map[string]map[string]bool{}
	}
	if w.keys[pid] == nil {
		w.keys[pid] = map[string]bool{}
	}
	if keyIDs == nil {
		w.keys[pid][""] = true
		return
	}
	for _, kid := range keyIDs {
		w.keys[pid][kid] = true
	}
}

// addAll 把给定供应商集合按选定范围并入任务。
func (w *syncWork) addAll(ids []string, balance, keys bool) {
	for _, id := range ids {
		if balance {
			w.addProviderBalance(id)
		}
		if keys {
			w.addProviderKeys(id, nil)
		}
	}
}

// makeSessionKey 计算连接在指定出口下的会话身份；与 getSession 使用同一函数保证分组一致。
func (a *Accounts) makeSessionKey(ctx context.Context, c QueryConfig, proxy ProxyChoice) (sessionKey, error) {
	pMode := proxy.Mode
	if pMode == ProxyProvider || pMode == "" {
		pMode = ProxyGlobal
	}
	pURL := ""
	if pMode == ProxyGlobal && a.globalProxy != nil {
		enabled, raw, err := a.globalProxy(ctx)
		if err != nil {
			return sessionKey{}, errors.New("无法读取全局代理")
		}
		if enabled {
			pURL = raw
		}
	}
	return sessionKey{
		mode: c.Mode, baseURL: c.BaseURL, method: c.Method, url: c.URL, balancePath: c.BalancePath,
		credential: c.RefreshToken + "\x00" + c.APIKey, headers: c.Headers, body: c.Body,
		proxyMode: string(pMode), proxyURL: pURL,
	}, nil
}

// keyTask 保存单个 Key 发起同步时的快照，用于写回前核对世代、调用密钥和来源未变。
type keyTask struct {
	id                 string
	pid                string
	c                  QueryConfig
	keyRev, accountRev string
	sealed             []byte
	plainSecret        string
	proxy              ProxyChoice
	q                  ProviderKeyQuery
	wantName, wantRate bool
	noSecret           bool
}

// syncOneProvider 同步一个供应商的余额与目标 Key；同一供应商内串行调度任务并按会话复用结果。
func (a *Accounts) syncOneProvider(ctx context.Context, pid string, work *syncWork) (int, []ProviderSyncFailure) {
	needBal := work.balance[pid]
	keySet, wantKeys := work.keys[pid]
	wantAllKeys := keySet[""]
	sessions := map[sessionKey]*querySession{}
	defer func() {
		for _, s := range sessions {
			if s.http != nil && s.http.transport != nil {
				s.http.transport.CloseIdleConnections()
			}
		}
	}()

	getSession := func(c QueryConfig, proxy ProxyChoice) (*querySession, error) {
		sk, err := a.makeSessionKey(ctx, c, proxy)
		if err != nil {
			return nil, err
		}
		if s, ok := sessions[sk]; ok {
			return s, nil
		}
		for otherSK, s := range sessions {
			if otherSK.mode == sk.mode && otherSK.baseURL == sk.baseURL && otherSK.headers == sk.headers && otherSK.body == sk.body &&
				otherSK.proxyMode == sk.proxyMode && otherSK.proxyURL == sk.proxyURL && s.tokens[c.RefreshToken] {
				sessions[sk] = s
				return s, nil
			}
		}
		h, err := a.connection(ctx, c, proxy)
		if err != nil {
			return nil, err
		}
		s := &querySession{http: h, tokens: map[string]bool{c.RefreshToken: true}}
		sessions[sk] = s
		return s, nil
	}

	updated := 0
	failures := []ProviderSyncFailure{}

	if needBal {
		c, raw, rev, p, err := a.loadAccountSnapshot(ctx, pid)
		if err == nil && c.Mode != "" {
			var account ProviderAccount
			if e := json.Unmarshal([]byte(raw), &account); e != nil {
				err = e
			} else if s, e := getSession(c, p.Request.Proxy); e != nil {
				err = e
			} else {

				if err = a.authenticateSession(ctx, s, "provider_accounts", pid, rev); err == nil {
					var bal AccountBalance
					bal, err = s.http.balance(ctx, account.Balance, true)
					if err == nil {
						var ok bool
						ok, err = a.writeBalanceResult(ctx, pid, rev, c, bal)
						if err != nil {
							err = errors.New("本地余额保存失败")
						}
						if err == nil && ok {
							updated++
						}
					}
				}
			}
			if err != nil {
				if saveErr := a.recordBalanceFailure(ctx, pid, rev, err); saveErr != nil {
					err = errors.New("本地余额状态保存失败")
				}
				failures = append(failures, ProviderSyncFailure{ProviderID: pid, Label: "账户余额", Error: err.Error()})
			}
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			failures = append(failures, ProviderSyncFailure{ProviderID: pid, Label: "账户余额", Error: "读取账户配置失败"})
		}
	}

	if !wantKeys {
		return updated, failures
	}
	rows, err := a.store.keyRows(ctx, pid)
	if err != nil {
		return updated, append(failures, ProviderSyncFailure{ProviderID: pid, Label: "Key 信息", Error: "读取 Key 列表失败"})
	}
	tasks := make([]keyTask, 0, len(rows))
	var master []byte
	masterLoaded := false
	for _, row := range rows {
		if (!wantAllKeys && !keySet[row.id]) || (wantAllKeys && keyExcluded(keySet, row.id)) {
			continue
		}
		// 一次读取来源、独立连接和世代，避免把旧来源与新世代拼在一起。
		c, raw, keyRev, e := a.accountConfig(ctx, "provider_key_queries", row.id)
		if errors.Is(e, sql.ErrNoRows) {
			continue // 从未设置来源的 Key 默认为全手动。
		}
		q := keyQueryDefaults(row.id)
		if e != nil || json.Unmarshal([]byte(raw), &q) != nil {
			failures = append(failures, ProviderSyncFailure{ProviderID: pid, KeyID: row.id, Label: "Key 同步", Error: "读取查询配置失败"})
			continue
		}
		wantName := q.NameSource != "manual"
		wantRate := q.MultiplierSource == "upstream"
		if !wantName && !wantRate {
			continue
		}
		accountRev := keyRev
		if q.ReuseProvider {
			c, _, accountRev, e = a.accountConfig(ctx, "provider_accounts", pid)
		}
		if e != nil || c.Mode != "sub2api" {
			failures = append(failures, ProviderSyncFailure{ProviderID: pid, KeyID: row.id, Label: "Key 同步", Error: "无法读取有效的 Sub2API 连接"})
			continue
		}
		t := keyTask{
			id: row.id, pid: pid, c: c, keyRev: keyRev, accountRev: accountRev,
			proxy: row.doc.Proxy, q: q, wantName: wantName, wantRate: wantRate,
		}
		if row.sealed == nil {
			t.noSecret = true
			tasks = append(tasks, t)
			continue
		}
		if !masterLoaded {
			master, e = a.store.existingMasterKey()
			if e != nil {
				return updated, append(failures, ProviderSyncFailure{ProviderID: pid, Label: "Key 凭据", Error: "主密钥不可用"})
			}
			masterLoaded = true
		}
		plain, e := open(master, secretBinding(row.id), row.sealed)
		if e != nil {
			failures = append(failures, ProviderSyncFailure{ProviderID: pid, KeyID: row.id, Label: "Key 同步", Error: "读取调用凭据失败"})
			continue
		}
		t.sealed = append([]byte(nil), row.sealed...)
		t.plainSecret = string(plain)
		tasks = append(tasks, t)
	}

	// 用与 getSession 相同的会话键分组，确保不同出口的 Key 不共用会话。
	groups := map[sessionKey][]int{}
	var keysOf []sessionKey
	groupErr := map[sessionKey]error{}
	for i, t := range tasks {
		if t.noSecret {
			n, f := a.writeKeyGroupFailure(ctx, t, errors.New("当前 Key 尚未设置调用密钥"))
			updated += n
			failures = append(failures, f...)
			continue
		}
		sk, serr := a.makeSessionKey(ctx, t.c, t.proxy)
		if serr != nil {
			groupErr[sk] = serr
		}
		if _, exists := groups[sk]; !exists {
			keysOf = append(keysOf, sk)
		}
		groups[sk] = append(groups[sk], i)
	}
	for _, sk := range keysOf {
		if ctx.Err() != nil {
			return updated, failures
		}
		idxs := groups[sk]
		if serr := groupErr[sk]; serr != nil {
			for _, idx := range idxs {
				n, f := a.writeKeyGroupFailure(ctx, tasks[idx], serr)
				updated += n
				failures = append(failures, f...)
			}
			continue
		}
		needG, needR := false, false
		for _, idx := range idxs {
			if tasks[idx].wantName {
				needG = true
			}
			if tasks[idx].wantRate {
				needR = true
			}
		}
		t0 := tasks[idxs[0]]
		s, err := getSession(t0.c, t0.proxy)
		if err == nil {

			table, id := "provider_key_queries", t0.id
			if t0.q.ReuseProvider {
				table, id = "provider_accounts", pid
			}
			err = a.authenticateSession(ctx, s, table, id, t0.revForAuth(t0.q.ReuseProvider))
		}
		if err == nil {
			if !s.catalogLoaded || (needG && !s.catalogNeedG) || (needR && !s.catalogNeedR) {
				s.catalog, s.catalogErr = s.http.fetchCatalog(ctx, needG, needR)
				s.catalogLoaded = true
				s.catalogNeedG = s.catalogNeedG || needG
				s.catalogNeedR = s.catalogNeedR || needR
			}
			err = s.catalogErr
		}
		if err != nil {
			for _, idx := range idxs {
				n, f := a.writeKeyGroupFailure(ctx, tasks[idx], err)
				updated += n
				failures = append(failures, f...)
			}
			continue
		}
		for _, idx := range idxs {
			t := tasks[idx]
			matches := s.catalog.bySecret[t.plainSecret]
			if len(matches) != 1 {
				errMsg := "上游未找到匹配的完整 Key"
				if len(matches) > 1 {
					errMsg = "上游存在重复的完整 Key，无法唯一匹配"
				}
				n, f := a.writeKeyGroupFailure(ctx, t, errors.New(errMsg))
				updated += n
				failures = append(failures, f...)
				continue
			}
			n, f := a.writeKeySuccessResult(ctx, t, matches[0])
			updated += n
			failures = append(failures, f...)
		}
	}
	return updated, failures
}

// revForAuth 返回认证归属行的配置世代，用于轮换令牌写回核对。
func (t keyTask) revForAuth(reuse bool) string {
	if reuse {
		return t.accountRev
	}
	return t.keyRev
}

// authenticateSession 认证会话并立即保存轮换令牌（携带会话当前配置的凭据）。
func (a *Accounts) authenticateSession(ctx context.Context, s *querySession, table, id, rev string) error {
	// 余额与 Key 共用一次认证结果；认证失败也不在本轮重复请求。
	if s.authAttempted {
		return s.authErr
	}
	s.authAttempted = true
	s.authErr = a.authenticateCurrent(ctx, s.http, table, id, rev, nil)
	if s.authErr != nil {
		return s.authErr
	}
	if s.http.config.Mode == "sub2api" {
		if s.tokens == nil {
			s.tokens = map[string]bool{}
		}
		s.tokens[s.http.config.RefreshToken] = true
		// 轮换令牌已按原快照落库后，会话后续请求沿用新令牌并纳入会话可识别令牌集合。
		if s.http.rotated != "" {

			s.tokens[s.http.rotated] = true
			s.http.config.RefreshToken = s.http.rotated
		}
		return nil
	}
	return nil
}

// loadAccountSnapshot 在同一次加锁内读取余额、配置和供应商出口。
func (a *Accounts) loadAccountSnapshot(ctx context.Context, id string) (QueryConfig, string, string, providerDocument, error) {
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	c, raw, rev, err := a.accountConfig(ctx, "provider_accounts", id)
	if err != nil {
		return QueryConfig{}, "", "", providerDocument{}, err
	}
	p, err := a.provider(ctx, id)
	return c, raw, rev, p, err
}

// recordBalanceFailure 在配置世代未变且非静默刷新时写入失败状态，保留旧余额和最后成功时间。
func (a *Accounts) recordBalanceFailure(ctx context.Context, id, rev string, queryErr error) error {
	if isSilentRefresh(ctx) {
		return nil // 后台静默失败不改可见状态与最后成功时间
	}
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	c, raw, currentRev, err := a.accountConfig(ctx, "provider_accounts", id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && currentRev != rev) {
		return nil
	}
	var account ProviderAccount
	if err != nil {
		return err
	}
	if err = json.Unmarshal([]byte(raw), &account); err != nil {
		return err
	}
	account.Balance.Status = failedStatus(account.Balance.Status, queryErr)
	account.Config = QueryConfig{}
	return a.writeAccount(ctx, "provider_accounts", id, c, account, rev)
}

// writeBalanceResult 核对配置世代和连接快照未变后写入余额；provider 名称等无关修改不影响余额写回。
func (a *Accounts) writeBalanceResult(ctx context.Context, id, rev string, expectedC QueryConfig, balance AccountBalance) (bool, error) {
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	c, raw, currentRev, err := a.accountConfig(ctx, "provider_accounts", id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if currentRev != rev || c.Mode != expectedC.Mode || c.BaseURL != expectedC.BaseURL || c.Method != expectedC.Method || c.URL != expectedC.URL || c.Headers != expectedC.Headers || c.Body != expectedC.Body {
		return false, nil
	}
	var account ProviderAccount
	if err = json.Unmarshal([]byte(raw), &account); err != nil {
		return false, err
	}
	account.Balance = balance
	account.Config = QueryConfig{}
	if err = a.writeAccount(ctx, "provider_accounts", id, c, account, rev); err != nil {
		return false, err
	}
	return true, nil
}

// sameKeyConnection 比较影响 Key 同步的连接字段；币种、余额路径等无关修改不使在途 Key 结果失效。
func sameKeyConnection(a, b QueryConfig) bool {
	return a.Mode == b.Mode && a.BaseURL == b.BaseURL &&
		a.Method == b.Method && a.URL == b.URL && a.Headers == b.Headers && a.Body == b.Body
}

// keyTaskStillValid 在事务内核对 Key 仍存在、有效连接和调用密钥未变；名称/倍率来源由逐字段判断核对。
func (a *Accounts) keyTaskStillValid(ctx context.Context, tx *sql.Tx, t keyTask) (bool, string, ProviderKeyQuery, error) {
	var keyRaw string
	var sealed []byte
	err := tx.QueryRowContext(ctx, "SELECT secret,document FROM provider_keys WHERE id=?", t.id).Scan(&sealed, &keyRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", ProviderKeyQuery{}, nil
	}
	if err != nil {
		return false, "", ProviderKeyQuery{}, err
	}
	if !bytes.Equal(sealed, t.sealed) {
		return false, "", ProviderKeyQuery{}, nil
	}
	_, raw, curKeyRev, err := accountConfigFrom(ctx, tx, a.store, "provider_key_queries", t.id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, "", ProviderKeyQuery{}, err
	}
	if err != nil || (t.keyRev != "" && curKeyRev != t.keyRev) {
		return false, "", ProviderKeyQuery{}, nil
	}
	table, rowID := "provider_key_queries", t.id
	if t.q.ReuseProvider {
		table, rowID = "provider_accounts", t.pid
	}
	curC, _, curConnRev, err := accountConfigFrom(ctx, tx, a.store, table, rowID)
	connRevBefore := t.keyRev
	if t.q.ReuseProvider {
		connRevBefore = t.accountRev
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, "", ProviderKeyQuery{}, err
	}
	if err != nil || (connRevBefore != "" && curConnRev != connRevBefore) || !sameKeyConnection(curC, t.c) {
		return false, "", ProviderKeyQuery{}, nil
	}
	var q ProviderKeyQuery
	if err := json.Unmarshal([]byte(raw), &q); err != nil {
		return false, "", ProviderKeyQuery{}, err
	}
	if q.ReuseProvider != t.q.ReuseProvider {
		return false, "", ProviderKeyQuery{}, nil
	}
	return true, keyRaw, q, nil
}

// keyWriteFailure 将本地存储异常与已过期的结果区分，避免暴露数据库错误中的敏感内容。
func keyWriteFailure(t keyTask, failures []ProviderSyncFailure) (int, []ProviderSyncFailure) {
	return 0, append(failures, ProviderSyncFailure{ProviderID: t.pid, KeyID: t.id, Label: "Key 同步", Error: "本地读写失败，未保存本次同步结果"})
}

// writeKeyGroupFailure 记录连接、认证或匹配级失败；只写仍为自动的对应字段，手动项绝不触碰。
func (a *Accounts) writeKeyGroupFailure(ctx context.Context, t keyTask, cause error) (int, []ProviderSyncFailure) {
	fails := []ProviderSyncFailure{}
	if isSilentRefresh(ctx, t.id) {
		return 0, fails
	}
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return keyWriteFailure(t, fails)
	}
	defer tx.Rollback()
	ok, _, q, err := a.keyTaskStillValid(ctx, tx, t)
	if err != nil {
		return keyWriteFailure(t, fails)
	}
	if !ok {
		return 0, fails
	}
	if t.wantName && q.NameSource == t.q.NameSource && q.NameSource != "manual" {
		q.NameStatus = failedStatus(q.NameStatus, cause)
		fails = append(fails, ProviderSyncFailure{ProviderID: t.pid, KeyID: t.id, Label: "Key 名称", Error: cause.Error()})
	}
	if t.wantRate && q.MultiplierSource == "upstream" {
		q.MultiplierStatus = failedStatus(q.MultiplierStatus, cause)
		fails = append(fails, ProviderSyncFailure{ProviderID: t.pid, KeyID: t.id, Label: "Key 倍率", Error: cause.Error()})
	}
	if len(fails) == 0 {
		return 0, fails
	}
	qdoc, err := json.Marshal(q)
	if err != nil {
		return keyWriteFailure(t, fails)
	}
	if result, err := tx.ExecContext(ctx, "UPDATE provider_key_queries SET document=? WHERE key_id=?", string(qdoc), t.id); err != nil || affected(result, errKeyMissing) != nil {
		return keyWriteFailure(t, fails)
	}
	if err = tx.Commit(); err != nil {
		return keyWriteFailure(t, fails)
	}
	return 0, fails
}

// writeKeySuccessResult 在单个事务内按当前来源逐字段核对写入名称与倍率；只改优先级/RPM 不影响有效结果写回。
func (a *Accounts) writeKeySuccessResult(ctx context.Context, t keyTask, info keyInformation) (int, []ProviderSyncFailure) {
	fails := []ProviderSyncFailure{}
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return keyWriteFailure(t, fails)
	}
	defer tx.Rollback()
	ok, keyRaw, q, err := a.keyTaskStillValid(ctx, tx, t)
	if err != nil {
		return keyWriteFailure(t, fails)
	}
	if !ok {
		return 0, fails
	}
	var kd keyDocument
	if err = a.store.decodeDocument([]byte(keyRaw), &kd); err != nil {
		return keyWriteFailure(t, fails)
	}

	changed, updated := false, 0
	if t.wantName && q.NameSource == t.q.NameSource && q.NameSource != "manual" {
		name := info.name
		if q.NameSource == "upstream_group" {
			name = info.group
			if info.groupError != nil {
				err = info.groupError
			} else if name == "" {
				err = errors.New("上游未返回有效分组名称")
			}
		} else if name == "" {
			err = errors.New("上游 Key 名称缺失")
		}
		if err != nil {
			if !isSilentRefresh(ctx, t.id) {
				q.NameStatus = failedStatus(q.NameStatus, err)
				changed = true
				fails = append(fails, ProviderSyncFailure{ProviderID: t.pid, KeyID: t.id, Label: "Key 名称", Error: err.Error()})
			}
			err = nil
		} else {
			kd.Name = name
			q.NameStatus = successStatus()
			changed = true
			updated++
		}
	}
	if t.wantRate && q.MultiplierSource == "upstream" {
		rateErr := info.rateError
		if rateErr == nil && (info.rate == nil || *info.rate < 0 || !finite(*info.rate)) {
			rateErr = errors.New("上游倍率字段缺失或不是有限非负数值")
		}
		if rateErr != nil {
			if !isSilentRefresh(ctx, t.id) {
				q.MultiplierStatus = failedStatus(q.MultiplierStatus, rateErr)
				changed = true
				fails = append(fails, ProviderSyncFailure{ProviderID: t.pid, KeyID: t.id, Label: "Key 倍率", Error: rateErr.Error()})
			}
		} else {
			v := *info.rate
			kd.Multiplier = &v
			q.MultiplierStatus = successStatus()
			changed = true
			updated++
		}
	}
	if info.group != "" && info.groupError == nil {
		q.GroupName = info.group
		changed = true
	}
	if !changed {
		return 0, fails
	}
	docData, err := a.store.encodeDocument(kd)
	if err != nil {
		return keyWriteFailure(t, fails)
	}
	qdoc, err := json.Marshal(q)
	if err != nil {
		return keyWriteFailure(t, fails)
	}
	if result, err := tx.ExecContext(ctx, "UPDATE provider_keys SET document=? WHERE id=? AND secret IS ?", string(docData), t.id, t.sealed); err != nil || affected(result, errKeyMissing) != nil {
		return keyWriteFailure(t, fails)
	}
	// 只更新不含密钥的非密文 document，保留既有查询 secret 与 revision。
	if result, err := tx.ExecContext(ctx, "UPDATE provider_key_queries SET document=? WHERE key_id=?", string(qdoc), t.id); err != nil || affected(result, errKeyMissing) != nil {
		return keyWriteFailure(t, fails)
	}
	if err = tx.Commit(); err != nil {
		return keyWriteFailure(t, fails)
	}
	return updated, fails
}

// accountAuthentication 保存同一次认证的访问头和轮换令牌。
type accountAuthentication struct {
	authorization string
	rotated       string
}

// authenticate 认证 Sub2API 会话（custom 安装自定义请求头）；认证结果只保存在当前会话对象内，不跨批次全局共享。
func (a *Accounts) authenticate(ctx context.Context, h *accountHTTP) error {
	return h.authenticate(ctx)
}

// writeKeyQuery 把 Key 文档和查询来源/状态作为一次事务保存；调用方持有 Store.mu。
func (a *Accounts) writeKeyQuery(ctx context.Context, id string, c QueryConfig, q ProviderKeyQuery, rev string, keyData []byte) error {
	q.Config = QueryConfig{}
	qdoc, err := json.Marshal(q)
	if err != nil {
		return err
	}
	configRaw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	master, err := a.store.sealingMasterKey(ctx)
	if err != nil {
		return err
	}
	sealed, err := seal(master, secretBinding("provider_key_queries:"+id), configRaw)
	if err != nil {
		return err
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE provider_keys SET document=? WHERE id=?", string(keyData), id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO provider_key_queries(key_id,secret,document,revision) VALUES(?,?,?,?)
        ON CONFLICT(key_id) DO UPDATE SET secret=excluded.secret,document=excluded.document,revision=excluded.revision`, id, sealed, string(qdoc), rev)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	a.noteAuthConfig("provider_key_queries", id, c)
	return nil
}
