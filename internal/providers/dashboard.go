package providers

import (
	"context"
	"database/sql"
	"encoding/json"
)

// ProviderDashboard 是列表与总览共用的本地快照，附属数据以所属供应商或 Key 的稳定身份索引。
type ProviderDashboard struct {
	// Snapshot 保持与简版供应商概览相同的顺序、健康及首选 Key 规则。
	Snapshot ProviderSnapshot `json:"snapshot"`
	// Accounts 只返回余额展示信息和接入方式，未配置时缺省。
	Accounts map[string]DashboardAccount `json:"accounts"`
	// AccountErrors 单项读取失败时按供应商记录，列表仍可保留前次余额。
	AccountErrors map[string]string `json:"accountErrors"`
	// Models 包含启用和停用的关联模型，未关联时缺省。
	Models map[string][]DashboardModel `json:"models"`
	// Keys 包含各供应商下启用且已配置凭据的 Key，不含凭据或掩码。
	Keys map[string][]DashboardKey `json:"keys"`
	// Permissions 仅记录指定权限模式的模型身份，指定空集合不等于全部模型。
	Permissions map[string][]string `json:"permissions"`
	// Queries 按 Key 返回已配置的倍率同步来源与状态，缺省时为手动。
	Queries map[string]DashboardQuery `json:"queries"`
}

// DashboardAccount 只保留列表所需的余额和查询方式，不返回账户连接信息。
type DashboardAccount struct {
	// Mode 为空表示未配置；Amount 为原币种余额，nil 表示未知。
	Mode   string   `json:"mode"`
	Amount *float64 `json:"amount"`
	// Currency 原币种；Status 为最近余额查询状态。
	Currency string      `json:"currency"`
	Status   QueryStatus `json:"status"`
}

// DashboardModel 提供筛选、搜索及关注事项展示所需的关联模型字段。
type DashboardModel struct {
	// ModelID、ModelName、Name 分别为稳定身份、请求名和显示名；Enabled 为关联启停状态。
	ModelID   string `json:"modelId"`
	ModelName string `json:"modelName"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
}

// DashboardKey 提供计算关注事项所需的 Key 身份和倍率。
type DashboardKey struct {
	// ID、Name 为 Key 身份及名称；Multiplier 为空时未知，AllModels 为全部模型模式。
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Multiplier *float64 `json:"multiplier"`
	AllModels  bool     `json:"allModels"`
}

// DashboardQuery 只展示倍率来源与同步状态，不读取 Key 的查询凭据。
type DashboardQuery struct {
	// MultiplierSource 为手动或上游；MultiplierStatus 为最近倍率同步状态。
	MultiplierSource string      `json:"multiplierSource"`
	MultiplierStatus QueryStatus `json:"multiplierStatus"`
}

// Dashboard 在单个本地只读事务内批量读取展示数据，查询次数不随供应商或 Key 数增长。
func (a *Accounts) Dashboard(ctx context.Context) (ProviderDashboard, error) {
	d := ProviderDashboard{
		Accounts: map[string]DashboardAccount{}, AccountErrors: map[string]string{},
		Models: map[string][]DashboardModel{}, Keys: map[string][]DashboardKey{},
		Permissions: map[string][]string{}, Queries: map[string]DashboardQuery{},
	}
	tx, err := a.store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return d, err
	}
	defer tx.Rollback()
	if d.Snapshot, err = a.store.snapshot(ctx, tx, &d); err != nil {
		return d, err
	}
	if err = d.readModels(ctx, tx); err != nil {
		return d, err
	}
	if err = d.readAccounts(ctx, tx, a.store); err != nil {
		return d, err
	}
	return d, tx.Commit()
}

// readModels 分开读取关联和指定权限，避免全部模式展开成 Key 与模型的笛卡尔积。
func (d *ProviderDashboard) readModels(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT p.provider_id,m.id,m.model_id,COALESCE(json_extract(m.document,'$.name'),''),p.enabled
      FROM provider_models p JOIN models m ON m.id=p.model_id ORDER BY p.provider_id,4,m.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var m DashboardModel
		if err = rows.Scan(&id, &m.ModelID, &m.ModelName, &m.Name, &m.Enabled); err != nil {
			return err
		}
		d.Models[id] = append(d.Models[id], m)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	permissions, err := tx.QueryContext(ctx, "SELECT key_id,model_id FROM provider_key_models")
	if err != nil {
		return err
	}
	defer permissions.Close()
	for permissions.Next() {
		var key, model string
		if err = permissions.Scan(&key, &model); err != nil {
			return err
		}
		d.Permissions[key] = append(d.Permissions[key], model)
	}
	return permissions.Err()
}

// readAccounts 只解密供应商连接以读取接入方式，倍率状态从不含凭据的同步文档批量获取。
func (d *ProviderDashboard) readAccounts(ctx context.Context, tx *sql.Tx, s *Store) error {
	rows, err := tx.QueryContext(ctx, "SELECT provider_id,secret,document FROM provider_accounts")
	if err != nil {
		return err
	}
	defer rows.Close()
	var master []byte
	var masterErr error
	for rows.Next() {
		var id, doc string
		var sealed []byte
		if err = rows.Scan(&id, &sealed, &doc); err != nil {
			return err
		}
		if master == nil && masterErr == nil {
			master, masterErr = s.existingMasterKey()
		}
		if masterErr != nil {
			d.AccountErrors[id] = masterErr.Error()
			continue
		}
		raw, e := open(master, secretBinding("provider_accounts:"+id), sealed)
		var config QueryConfig
		var account ProviderAccount
		if e != nil || json.Unmarshal(raw, &config) != nil || json.Unmarshal([]byte(doc), &account) != nil {
			d.AccountErrors[id] = "无法读取供应商账户配置或余额"
			continue
		}
		d.Accounts[id] = DashboardAccount{Mode: config.Mode, Amount: account.Balance.Amount, Currency: account.Balance.Currency, Status: account.Balance.Status}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	queries, err := tx.QueryContext(ctx, "SELECT key_id,document FROM provider_key_queries")
	if err != nil {
		return err
	}
	defer queries.Close()
	for queries.Next() {
		var id, doc string
		if err = queries.Scan(&id, &doc); err != nil {
			return err
		}
		var q DashboardQuery
		if err = json.Unmarshal([]byte(doc), &q); err != nil {
			// 单把 Key 配置损坏时不阻断其他供应商刷新，也不将其误报成手动倍率。
			q = DashboardQuery{MultiplierStatus: QueryStatus{State: "failed", Error: "无法读取本地倍率同步状态"}}
		}
		d.Queries[id] = q
	}
	return queries.Err()
}
