package providers

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// authRow 指向一份独立保存的认证，跟随供应商连接的 Key 不另存凭据。
type authRow struct {
	// table、id 分别为配置表及其供应商或独立 Key 主键。
	table, id string
}

// authIdentity 认证互斥和索引共用同一站点及凭据摘要，内存索引不保留令牌原文。
func authIdentity(c QueryConfig) [32]byte {
	return sha256.Sum256([]byte(c.BaseURL + "\x00" + c.RefreshToken))
}

// noteAuthConfig 在持有 store.mu 且配置成功提交后更新索引；未初始化时由首次认证统一加载。
func (a *Accounts) noteAuthConfig(table, id string, c QueryConfig) {
	idx := a.store.authIndex
	if idx == nil {
		return
	}
	key := authRow{table, id}
	if c.Mode == "sub2api" {
		idx[key] = authIdentity(c)
	} else {
		delete(idx, key)
	}
}

// loadAuthIndexLocked 首次使用或整包导入后批量读取可能共享凭据的配置，后续轮换无需全库解密。
func (a *Accounts) loadAuthIndexLocked(ctx context.Context) error {
	if a.store.authIndex != nil {
		return nil
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT 'provider_accounts',provider_id,secret FROM provider_accounts
 UNION ALL SELECT 'provider_key_queries',key_id,secret FROM provider_key_queries WHERE CASE WHEN json_valid(document) THEN json_extract(document,'$.reuseProvider')=0 ELSE 0 END`)
	if err != nil {
		return err
	}
	defer rows.Close()
	idx := make(map[authRow][32]byte)
	var master []byte
	for rows.Next() {
		var r authRow
		var sealed []byte
		if err = rows.Scan(&r.table, &r.id, &sealed); err != nil {
			return err
		}
		if master == nil {
			master, err = a.store.existingMasterKey()
			if err != nil {
				return err
			}
		}
		raw, e := open(master, secretBinding(r.table+":"+r.id), sealed)
		var c QueryConfig
		// 损坏的其他连接由其自身读取时报告，不能阻止本次可用账户续期。
		if e == nil && json.Unmarshal(raw, &c) == nil && c.Mode == "sub2api" {
			idx[r] = authIdentity(c)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	a.store.authIndex = idx
	return nil
}

// authenticateCurrent 让正式同步与临时测试共用可取消的认证等待；醒来后重读轮换结果再选互斥身份。
func (a *Accounts) authenticateCurrent(ctx context.Context, h *accountHTTP, table, id, rev string, draft *rotatedDraftToken) error {
	if h.config.Mode != "sub2api" {
		return h.authenticate(ctx)
	}
	s := a.store
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.mu.Lock()
		if draft == nil || draft.saved {
			current, _, generation, err := a.accountConfig(ctx, table, id)
			if err != nil || generation != rev || current.BaseURL != h.config.BaseURL || current.Mode != "sub2api" {
				s.mu.Unlock()
				if err != nil {
					return err
				}
				return errors.New("查询连接已经变更")
			}
			h.config = current
		} else if previous, ok := a.rotatedDrafts[id]; ok && previous.revision == rev && previous.baseURL == draft.baseURL && previous.fromToken == draft.fromToken {
			h.config.RefreshToken = previous.toToken
		}
		if err := a.loadAuthIndexLocked(ctx); err != nil {
			s.mu.Unlock()
			return err
		}
		authID := authIdentity(h.config)
		if wait := s.authBusy[authID]; wait != nil {
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-wait:
				continue
			}
		}
		if s.authBusy == nil {
			s.authBusy = make(map[[32]byte]chan struct{})
		}
		done := make(chan struct{})
		s.authBusy[authID] = done
		s.mu.Unlock()
		err := h.authenticate(ctx)
		if err == nil {
			err = a.saveRotation(ctx, h, table, id, rev)
		}
		s.mu.Lock()
		if draft != nil && err == nil && h.rotated != "" {
			if a.rotatedDrafts == nil {
				a.rotatedDrafts = map[string]rotatedDraftToken{}
			}
			draft.toToken = h.rotated
			a.rotatedDrafts[id] = *draft
		}
		delete(s.authBusy, authID)
		close(done)
		s.mu.Unlock()
		return err
	}
}

// saveRotation 认证成功后独立提交同站点且仍用旧令牌的连接，查询取消不撤销上游已生效的轮换。
func (a *Accounts) saveRotation(ctx context.Context, h *accountHTTP, table, id, revision string) error {
	if h.rotated == "" || h.rotated == h.config.RefreshToken {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	s := a.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := a.loadAuthIndexLocked(ctx); err != nil {
		return err
	}
	key := authIdentity(h.config)
	rows := []authRow{}
	for r, digest := range s.authIndex {
		if digest == key {
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	master, err := s.existingMasterKey()
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changed := []authRow{}
	for _, r := range rows {
		c, raw, rev, e := accountConfigFrom(ctx, tx, s, r.table, r.id)
		if errors.Is(e, sql.ErrNoRows) {
			delete(s.authIndex, r)
			continue
		}
		if e != nil {
			return e
		}
		if r.table == table && r.id == id && rev != revision {
			continue
		}
		if c.Mode != "sub2api" || c.BaseURL != h.config.BaseURL || c.RefreshToken != h.config.RefreshToken {
			continue
		}
		c.RefreshToken = h.rotated
		if e = writeAccountTx(ctx, tx, r.table, r.id, c, json.RawMessage(raw), master, rev); e != nil {
			return e
		}
		changed = append(changed, r)
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	next := h.config
	next.RefreshToken = h.rotated
	for _, r := range changed {
		a.noteAuthConfig(r.table, r.id, next)
	}
	return nil
}
