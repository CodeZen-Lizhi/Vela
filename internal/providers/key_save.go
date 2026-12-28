package providers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
)

// SaveKey 原子保存 Key 基本信息、调用密钥与来源并立即返回；需要上游同步时在后台异步执行，失败不回滚本地保存。
func (a *Accounts) SaveKey(ctx context.Context, providerID, keyID string, draft ProviderKeyDraft, query ProviderKeyQueryDraft) (ProviderKeyQuery, error) {
	id, refresh, err := a.saveKeyLocal(ctx, providerID, keyID, draft, query)
	if err != nil {
		return ProviderKeyQuery{}, err
	}
	if refresh {
		a.enqueueProviderSync(providerID, false, false, []string{id}, true)
	}
	return a.ProviderKeyQuery(ctx, id)
}

// saveKeyLocal 在 Store 写锁内校验并原子保存，同时判断本次修改是否需要后台同步上游。
func (a *Accounts) saveKeyLocal(ctx context.Context, providerID, keyID string, draft ProviderKeyDraft, query ProviderKeyQueryDraft) (string, bool, error) {
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	provider, err := a.provider(ctx, providerID)
	if err != nil {
		return "", false, err
	}
	creating := keyID == ""
	id := keyID
	var saved keyDocument
	var sealed []byte
	if creating {
		id = rand.Text()
	} else {
		var raw string
		err = a.store.db.QueryRowContext(ctx, "SELECT document,secret FROM provider_keys WHERE id=? AND provider_id=?", id, providerID).Scan(&raw, &sealed)
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, errKeyMissing
		}
		if err != nil {
			return "", false, err
		}
		if err = a.store.decodeDocument([]byte(raw), &saved); err != nil {
			return "", false, err
		}
	}
	config, status, queryChanged, err := a.normalizeCombinedQuery(ctx, id, providerID, provider.URL, query)
	if err != nil {
		return "", false, err
	}
	// 上游倍率不属于手动输入范围，用占位值只校验其他基本字段，随后恢复真实值或未知。
	if status.MultiplierSource == "upstream" {
		placeholder := 0.0
		draft.Multiplier = &placeholder
	}
	doc, secret, err := draft.normalize()
	if err != nil {
		return "", false, err
	}
	if status.MultiplierSource == "upstream" {
		doc.Multiplier = saved.Multiplier
	}
	if !creating && status.NameSource != "manual" {
		doc.Name = saved.Name
	}
	if secret != "" {
		sealed, err = a.store.sealUnique(ctx, providerID, id, keyID, secret)
		if err != nil {
			return "", false, err
		}
	} else if sealed != nil {
		master, e := a.store.existingMasterKey()
		if e != nil {
			return "", false, e
		}
		if _, e = open(master, secretBinding(id), sealed); e != nil {
			return "", false, e
		}
	}
	keyData, err := a.store.encodeDocument(doc)
	if err != nil {
		return "", false, err
	}
	status.KeyID = id
	status.Config = QueryConfig{}
	queryData, err := json.Marshal(status)
	if err != nil {
		return "", false, err
	}
	configData, err := json.Marshal(config)
	if err != nil {
		return "", false, err
	}
	master, err := a.store.sealingMasterKey(ctx)
	if err != nil {
		return "", false, err
	}
	querySealed, err := seal(master, secretBinding("provider_key_queries:"+id), configData)
	if err != nil {
		return "", false, err
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback()
	if creating {
		_, err = tx.ExecContext(ctx, "INSERT INTO provider_keys(id,provider_id,enabled,all_models,secret,document) VALUES(?,?,1,1,?,?)", id, providerID, secretColumn(sealed), string(keyData))
	} else {
		var result sql.Result
		result, err = tx.ExecContext(ctx, "UPDATE provider_keys SET secret=?,document=? WHERE id=? AND provider_id=?", secretColumn(sealed), string(keyData), id, providerID)
		if err == nil {
			err = affected(result, errKeyMissing)
		}
	}
	if err != nil {
		return "", false, err
	}
	// 仅同步输入变化时推进世代，普通编辑保留在途结果的写回资格。
	changed := creating || queryChanged || secret != "" || doc.Proxy.Mode != saved.Proxy.Mode
	_, err = tx.ExecContext(ctx, `INSERT INTO provider_key_queries(key_id,secret,document,revision) VALUES(?,?,?,?)
 ON CONFLICT(key_id) DO UPDATE SET secret=excluded.secret,document=excluded.document,revision=CASE WHEN ? THEN excluded.revision ELSE provider_key_queries.revision END`, id, querySealed, string(queryData), rand.Text(), changed)
	if err != nil {
		return "", false, err
	}
	if err = tx.Commit(); err != nil {
		return "", false, err
	}
	a.noteAuthConfig("provider_key_queries", id, config)
	usesUpstream := status.NameSource != "manual" || status.MultiplierSource != "manual"
	refresh := usesUpstream && changed
	return id, refresh, nil
}

// normalizeCombinedQuery 校验并比较归一化后的连接、来源，保留旧查询状态。
func (a *Accounts) normalizeCombinedQuery(ctx context.Context, id, providerID, base string, d ProviderKeyQueryDraft) (QueryConfig, ProviderKeyQuery, bool, error) {
	old, raw, _, err := a.accountConfig(ctx, "provider_key_queries", id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return QueryConfig{}, ProviderKeyQuery{}, false, err
	}
	previous := keyQueryDefaults(id)
	if raw != "" {
		if err = json.Unmarshal([]byte(raw), &previous); err != nil {
			return QueryConfig{}, ProviderKeyQuery{}, false, err
		}
	}
	var config QueryConfig
	if !d.ReuseProvider {
		oldOwn := QueryConfig{}
		if !previous.ReuseProvider {
			oldOwn = old
		}
		config, err = normalizeQuery(d.Config, oldOwn, base, true)
		if err != nil {
			return QueryConfig{}, ProviderKeyQuery{}, false, err
		}
		if config.Mode != "sub2api" {
			return QueryConfig{}, ProviderKeyQuery{}, false, errors.New("Key 独立查询连接仅支持 Sub2API")
		}
	}
	defaultMode := a.defaultProviderMode(ctx, providerID)
	ownMode := ""
	if !d.ReuseProvider {
		ownMode = config.Mode
	}
	d, err = normalizeKeyQueryDraft(d, defaultMode, ownMode)
	if err != nil {
		return QueryConfig{}, ProviderKeyQuery{}, false, err
	}
	status := previous
	status.KeyID = id
	applyQueryDraft(&status, d)
	return config, status, config != old || status.ReuseProvider != previous.ReuseProvider ||
		status.NameSource != previous.NameSource || status.MultiplierSource != previous.MultiplierSource, nil
}
