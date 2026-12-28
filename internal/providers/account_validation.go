package providers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// accountDraftSnapshot 在持有 store.mu 时读取旧账户并做本地格式检查；不访问上游。
func (a *Accounts) accountDraftSnapshot(ctx context.Context, id string, d ProviderAccountDraft) (providerDocument, QueryConfig, QueryConfig, ProviderAccount, string, error) {
	p, err := a.provider(ctx, id)
	if err != nil {
		return p, QueryConfig{}, QueryConfig{}, ProviderAccount{}, "", err
	}
	old, raw, revision, err := a.accountConfig(ctx, "provider_accounts", id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, old, QueryConfig{}, ProviderAccount{}, revision, err
	}
	c, err := normalizeQuery(d.Config, old, p.URL, false)
	if err != nil {
		return p, old, c, ProviderAccount{}, revision, err
	}
	if !finite(d.MonthlyQuota) || d.MonthlyQuota < 0 {
		return p, old, c, ProviderAccount{}, revision, errors.New("月配额必须是有限非负金额")
	}
	account := ProviderAccount{ProviderID: id, Balance: AccountBalance{Status: QueryStatus{State: "unknown"}, SubscriptionStatus: QueryStatus{State: "unknown"}, Checkin: QueryStatus{State: "unknown"}}}
	if raw != "" {
		if err = json.Unmarshal([]byte(raw), &account); err != nil {
			return p, old, c, account, revision, err
		}
	}
	return p, old, c, account, revision, nil
}

// ValidateProviderAccount 临时用当前草稿查询余额（测试余额）：不写配置、不更新正式余额、不查 Key。
// 若上游轮换了对已保存连接有效的 Refresh Token，独立保留轮换结果以免原连接失效。
func (a *Accounts) ValidateProviderAccount(ctx context.Context, id string, d ProviderAccountDraft) (ProviderAccountValidation, error) {
	qctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	a.store.mu.Lock()
	p, storedNow, c, _, revision, err := a.accountDraftSnapshot(qctx, id, d)
	a.store.mu.Unlock()
	if err != nil {
		return ProviderAccountValidation{}, err
	}

	result := ProviderAccountValidation{ID: rand.Text(), Balance: AccountBalance{Status: QueryStatus{State: "unknown"}}}
	h, queryErr := a.connection(qctx, c, p.Request.Proxy)
	if queryErr == nil {
		defer h.transport.CloseIdleConnections()
		var draft *rotatedDraftToken
		if c.Mode == "sub2api" {
			draft = &rotatedDraftToken{validationID: result.ID, baseURL: c.BaseURL, fromToken: c.RefreshToken, saved: storedNow.Mode == "sub2api" && storedNow.BaseURL == c.BaseURL && storedNow.RefreshToken == c.RefreshToken, revision: revision}
		}
		queryErr = a.authenticateCurrent(qctx, h, "provider_accounts", id, revision, draft)
		if queryErr == nil {
			result.Balance, queryErr = h.balance(qctx, result.Balance, false)
		}
	}
	if queryErr != nil {
		result.Balance.Status = failedStatus(result.Balance.Status, queryErr)
	}
	return result, nil
}

// rotatedDraftToken 只在原始草稿认证和已保存配置世代仍匹配时复用，测试结果失效时按 ID 清理。
type rotatedDraftToken struct {
	// validationID 标识本次测试，baseURL 和两份令牌绑定同一站点轮换前后的认证，revision 限制保存目标。
	validationID, baseURL, fromToken, toToken, revision string
	// saved 表示测试的是已保存连接，提交草稿时必须沿用库中最新的轮换结果。
	saved bool
}

// SaveProviderAccount 只本地保存配置，不投递上游请求。
func (a *Accounts) SaveProviderAccount(ctx context.Context, id string, d ProviderAccountDraft) (ProviderAccount, error) {
	_, err := a.saveProviderAccountLocal(ctx, id, d, false)
	if err != nil {
		return ProviderAccount{}, err
	}
	return a.ProviderAccount(ctx, id)
}

// saveProviderAccountLocal 本地原子保存配置；切到非 Sub2API 时把跟随默认连接的自动项切回手动并保留当前值。
func (a *Accounts) saveProviderAccountLocal(ctx context.Context, id string, d ProviderAccountDraft, syncAfter bool) ([]string, error) {
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	_, old, c, account, rev, err := a.accountDraftSnapshot(ctx, id, d)
	if err != nil {
		return nil, err
	}
	if r, ok := a.rotatedDrafts[id]; ok && r.revision == rev && c.Mode == "sub2api" && r.baseURL == c.BaseURL && c.RefreshToken == r.fromToken {
		if r.saved {
			c.RefreshToken = old.RefreshToken
		} else {
			c.RefreshToken = r.toToken
		}
	}
	// 在一个事务中保存供应商连接并规范化跟随它的 Key 来源，避免切换模式时出现半更新。
	account.Config = QueryConfig{}
	account.MonthlyQuota = d.MonthlyQuota
	account.Checkin = d.Checkin
	if c != old || rev == "" {
		rev = rand.Text()
	}
	master, err := a.store.sealingMasterKey(ctx)
	if err != nil {
		return nil, err
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = writeAccountTx(ctx, tx, "provider_accounts", id, c, account, master, rev); err != nil {
		return nil, err
	}
	if c.Mode != "sub2api" {
		// 仅修改跟随连接的来源和世代，不重写调用密钥、倍率、名称或独立查询配置。
		_, err = tx.ExecContext(ctx, `UPDATE provider_key_queries
            SET document=json_set(document,'$.nameSource','manual','$.multiplierSource','manual'),revision=?
            WHERE key_id IN (SELECT id FROM provider_keys WHERE provider_id=?)
            AND json_extract(document,'$.reuseProvider')=1
            AND (json_extract(document,'$.nameSource')!='manual' OR json_extract(document,'$.multiplierSource')!='manual')`, rand.Text(), id)
		if err != nil {
			return nil, err
		}
	}
	// 在提交前一次读取跟随该默认连接且开启自动项的 Key。读取失败整笔回滚，不将空集合解释成全量。
	var ids []string
	if syncAfter && c.Mode == "sub2api" && affectedKeysForAccountChange(old, c) {
		rows, readErr := tx.QueryContext(ctx, `SELECT q.key_id FROM provider_key_queries q JOIN provider_keys k ON k.id=q.key_id
      WHERE k.provider_id=? AND json_extract(q.document,'$.reuseProvider')=1
      AND (json_extract(q.document,'$.nameSource')!='manual' OR json_extract(q.document,'$.multiplierSource')='upstream')`, id)
		if readErr != nil {
			return nil, readErr
		}
		defer rows.Close()
		for rows.Next() {
			var keyID string
			if err = rows.Scan(&keyID); err != nil {
				return nil, err
			}
			ids = append(ids, keyID)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	delete(a.rotatedDrafts, id)
	a.noteAuthConfig("provider_accounts", id, c)
	if old != c {
		a.invalidateProviderSync(id)
	}
	return ids, nil
}

// SaveProviderAccountAndSync 先本地保存成功，再按连接变化影响范围异步同步余额与受影响的 Key。
func (a *Accounts) SaveProviderAccountAndSync(ctx context.Context, id string, d ProviderAccountDraft) (ProviderAccount, error) {
	ids, err := a.saveProviderAccountLocal(ctx, id, d, true)
	if err != nil {
		return ProviderAccount{}, err
	}
	work := newSyncWork(true)
	work.addProviderBalance(id)
	if len(ids) > 0 {
		work.addProviderKeys(id, ids)
	}
	a.submitProviderWork(work)
	return a.ProviderAccount(ctx, id)
}

// DiscardProviderAccountValidation 清理临时测试的缓存引用；不触碰已保存的配置和余额。
func (a *Accounts) DiscardProviderAccountValidation(id, validationID string) {
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	if r, ok := a.rotatedDrafts[id]; ok && r.validationID == validationID {
		delete(a.rotatedDrafts, id)
	}
}
