package records

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// settlementRepairMarker 保证历史转移结算修复只执行一次，后续启动直接跳过。
// v2 修正 200 前奏断流/失败误连坐及 Anthropic 前奏占位数用量被计入总账的问题。
const settlementRepairMarker = "records-settlement-repair-v2"

// repairTransferSettlements 一次性修复旧版把前序未交付失败计入总账、以及用错误响应冒充逻辑首字的历史记录。
// 用量与费用按已知尝试重算；request_totals 与 request_key_totals 按差量调整，概览在同事务标记重建，重复执行不会重复累加。
func (s *Store) repairTransferSettlements(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var marker string
	err = tx.QueryRowContext(ctx, `SELECT document FROM settings WHERE name=?`, settlementRepairMarker).Scan(&marker)
	if err == nil {
		return tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	last := ""
	for {
		rows, err := tx.QueryContext(ctx, `SELECT id,document FROM request_records WHERE ended_at>0 AND state NOT IN('active','local') AND id>? ORDER BY id LIMIT 256`, last)
		if err != nil {
			return err
		}
		batch := []Record{}
		for rows.Next() {
			var id, raw string
			if err = rows.Scan(&id, &raw); err != nil {
				break
			}
			var r Record
			if err = json.Unmarshal([]byte(raw), &r); err != nil {
				break
			}
			if r.ID != id || r.EndedAt <= 0 || r.State == "active" {
				err = errors.New("历史请求正文与结算状态不一致")
				break
			}
			last = id
			batch = append(batch, r)
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			return fmt.Errorf("扫描待修复转移结算: %w", err)
		}
		for i := range batch {
			r := &batch[i]
			beforeTokens, beforeUsageUnknown, beforeCost, beforeCostUnknown := recordTotalsBefore(*r)
			beforeFirstByte := r.FirstByteMillis

			// 成功逻辑记录的最终一次尝试即客户端实际收到结果的尝试；失败逻辑记录不回填成功首字。
			delivered := 0
			if r.State == "success" && len(r.Attempts) > 0 {
				delivered = r.Attempts[len(r.Attempts)-1].Number
			}
			probe := &session{record: *r, deliveredAttempt: delivered}
			probe.reconcileSettlement()
			next := probe.record
			next.refreshOutputRate()
			afterTokens, afterUsageUnknown, afterCost, afterCostUnknown := recordTotalsBefore(next)
			if beforeTokens == afterTokens && beforeUsageUnknown == afterUsageUnknown && beforeCost == afterCost &&
				beforeCostUnknown == afterCostUnknown && sameInt64Pointer(beforeFirstByte, next.FirstByteMillis) &&
				sameFloatPointer(r.OutputRate, next.OutputRate) && equalCharges(r.Charges, next.Charges) {
				continue
			}
			if err := applyTransferSettlementDelta(ctx, tx, s, *r, next, beforeTokens, beforeUsageUnknown, beforeCost, beforeCostUnknown); err != nil {
				return err
			}
			data, err := json.Marshal(next)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE request_records SET document=?,input_context=?,output_tokens=?,cache_read=?,cost=?,usage_known=? WHERE id=?`,
				string(data), contextTokens(next), outputTokens(next), cacheTokens(next), next.Cost, next.Usage != nil, next.ID); err != nil {
				return fmt.Errorf("保存修复后的转移结算: %w", err)
			}
		}
		if len(batch) < 256 {
			break
		}
	}
	// 概览从修复后的明细完整重建，避免单独维护逻辑行与 Key 行的差量造成漂移。
	if _, err = tx.ExecContext(ctx, `DELETE FROM settings WHERE name='records-overview-v2'`); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO settings(name,document) VALUES(?,'done')`, settlementRepairMarker); err != nil {
		return err
	}
	return tx.Commit()
}

// recordTotalsBefore 读取修复前逻辑请求在 request_totals 中的对应贡献。
func recordTotalsBefore(r Record) (tokens int64, usageUnknown int, cost float64, costUnknown int) {
	if r.Usage != nil {
		tokens = r.Usage.Context + r.Usage.Output
	} else if r.State != "local" {
		usageUnknown = 1
	}
	if r.Cost != nil {
		cost = *r.Cost
	} else if r.State != "local" {
		costUnknown = 1
	}
	return
}

// applyTransferSettlementDelta 按单条修复前后的差量更新 request_totals；Key 累计仍按逐次尝试口径保留。
func applyTransferSettlementDelta(ctx context.Context, tx *sql.Tx, s *Store, before Record, after Record, beforeTokens int64, beforeUsageUnknown int, beforeCost float64, beforeCostUnknown int) error {
	afterTokens, afterUsageUnknown, afterCost, afterCostUnknown := recordTotalsBefore(after)
	day := timeDay(s, before.StartedAt)
	result, err := tx.ExecContext(ctx, `UPDATE request_totals SET tokens=tokens+?,cost=cost+?,unknown_usage=MAX(0,unknown_usage+?),unknown_cost=MAX(0,unknown_cost+?) WHERE day=? AND provider_id=? AND model_id=? AND protocol=?`,
		afterTokens-beforeTokens, afterCost-beforeCost, afterUsageUnknown-beforeUsageUnknown, afterCostUnknown-beforeCostUnknown, day, before.ProviderID, before.ModelID, before.Protocol)
	if err != nil {
		return fmt.Errorf("修正请求累计: %w", err)
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return errors.New("请求累计缺失，已取消转移结算修复")
	}
	return nil
}

// sameInt64Pointer 比较两个可空整数指针的值与存在性。
func sameInt64Pointer(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// sameFloatPointer 比较两个可空浮点指针的值与存在性。
func sameFloatPointer(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// equalCharges 比较两次结算的费用明细列表是否一致。
func equalCharges(a, b []Charge) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
