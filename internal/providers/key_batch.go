package providers

import (
	"context"
	"encoding/json"
)

// ProviderKeyDetailsBatch 是一次读取供应商详情页所需的全部 Key 来源与权限，避免逐 Key 发起 RPC。
type ProviderKeyDetailsBatch struct {
	// Queries 以 KeyID 为键的查询来源与同步状态。
	Queries map[string]ProviderKeyQuery `json:"queries"`
	// Permissions 以 KeyID 为键的模型权限。
	Permissions map[string]ProviderModelPermissions `json:"permissions"`
}

// KeyDetailsBatch 在单次只读事务中批量读取指定供应商所有 Key 的来源、状态与模型权限。
func (a *Accounts) KeyDetailsBatch(ctx context.Context, providerID string) (ProviderKeyDetailsBatch, error) {
	res := ProviderKeyDetailsBatch{
		Queries:     map[string]ProviderKeyQuery{},
		Permissions: map[string]ProviderModelPermissions{},
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()

	type keyInfo struct {
		id        string
		allModels bool
	}
	rows, err := tx.QueryContext(ctx, `SELECT k.id, k.all_models, q.document, q.secret
		FROM provider_keys k LEFT JOIN provider_key_queries q ON q.key_id=k.id
		WHERE k.provider_id=? ORDER BY k.seq`, providerID)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var info keyInfo
		var raw *string
		var sealed []byte
		if err := rows.Scan(&info.id, &info.allModels, &raw, &sealed); err != nil {
			rows.Close()
			return res, err
		}
		q := keyQueryDefaults(info.id)
		if raw != nil && *raw != "" {
			if err := json.Unmarshal([]byte(*raw), &q); err != nil {
				q = keyQueryDefaults(info.id)
			}
		}
		q.KeyID = info.id
		q.Config = QueryConfig{}
		if !q.ReuseProvider && len(sealed) > 0 {
			if master, merr := a.store.existingMasterKey(); merr == nil {
				if plain, oerr := open(master, secretBinding("provider_key_queries:"+info.id), sealed); oerr == nil {
					var qc QueryConfig
					if json.Unmarshal(plain, &qc) == nil {
						q.Config = qc.masked()
					}
				}
			}
		}
		res.Queries[info.id] = q
		res.Permissions[info.id] = ProviderModelPermissions{AllModels: info.allModels, ModelIDs: []string{}}
	}
	if err := finishConfigurationRows(rows, rows.Err()); err != nil {
		return res, err
	}
	var hasKeyModels bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='provider_key_models')").Scan(&hasKeyModels); err != nil {
		return res, err
	}
	if !hasKeyModels {
		return res, tx.Commit()
	}
	mrows, err := tx.QueryContext(ctx, `SELECT km.key_id, km.model_id FROM provider_key_models km
		INNER JOIN provider_keys k ON k.id=km.key_id WHERE k.provider_id=? ORDER BY km.key_id, km.model_id`, providerID)
	if err != nil {
		return res, err
	}
	for mrows.Next() {
		var kid, mid string
		if err := mrows.Scan(&kid, &mid); err != nil {
			mrows.Close()
			return res, err
		}
		p := res.Permissions[kid]
		p.ModelIDs = append(p.ModelIDs, mid)
		res.Permissions[kid] = p
	}
	mrows.Close()
	if err := mrows.Err(); err != nil {
		return res, err
	}
	return res, tx.Commit()
}
