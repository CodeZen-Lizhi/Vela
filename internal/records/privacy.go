package records

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/CodeZen-Lizhi/vela/internal/privacy"
	"time"
)

// PrivacyTrace 是一笔脱敏记录的正文对照读取结果，不携带敏感原值。
type PrivacyTrace struct {
	// ID 为请求稳定身份；State 为 available、none、expired 或 unavailable。
	ID    string `json:"id"`
	State string `json:"state"`
	// Comparisons 按请求出现顺序保存遮蔽前文和实际代号；Truncated 表示快照被截断。
	Comparisons []privacy.Comparison `json:"comparisons"`
	Truncated   bool                 `json:"truncated,omitempty"`
}

// PrivacyTrace 按正文保留期限读取消息对照；过期、未采集或旧记录明确报告缺失。
func (s *Store) PrivacyTrace(ctx context.Context, id string) (PrivacyTrace, error) {
	trace := PrivacyTrace{ID: id, State: "unavailable", Comparisons: []privacy.Comparison{}}
	record, err := s.Get(ctx, id)
	if err != nil {
		return trace, err
	}
	if record.Client == nil {
		return trace, nil
	}
	if snapshot := record.Client.PrivacyComparison; snapshot != nil {
		trace.Comparisons = snapshot.Items
		trace.Truncated = snapshot.Truncated
		if len(trace.Comparisons) > 0 {
			trace.State = "available"
			return trace, nil
		}
	}
	switch record.Client.BodyState {
	case "expired", "cleared":
		trace.State = "expired"
	case "available", "truncated":
		trace.State = "none"
	}
	return trace, nil
}

// PrivacyPage 按命中规则的逻辑请求汇总，重试不重复计数。
type PrivacyPage struct {
	// Requests、Blocked、Total 为替换、拦截和两者合计的请求数。
	Requests int `json:"requests"`
	Blocked  int `json:"blocked"`
	Total    int `json:"total"`
	// CredentialRequests 按逻辑请求计数，包含多个凭据也只计一次。
	CredentialRequests int `json:"credentialRequests"`
	// Hits、Micros 为命中总次数和累计脱敏微秒数。
	Hits   int   `json:"hits"`
	Micros int64 `json:"micros"`
	// Kinds 计位置，Providers 与 Days 分别按最终供应商及本机日期计请求。
	Kinds     map[string]int `json:"kinds"`
	Providers map[string]int `json:"providers"`
	Days      map[string]int `json:"days"`
	// Rows 每页最多返回二十条，不读取正文。
	Rows []Record `json:"rows"`
}

// NotePrivacy 在同步输出结束后记录命中结果，不持有会话映射。
func NotePrivacy(ctx context.Context, p privacy.PrivacySummary) {
	run, _ := ctx.Value(sessionKey{}).(*session)
	if run == nil {
		return
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	run.record.Privacy = &p
}

// PrivacyStats 对已结束请求使用左闭右开的毫秒区间，同一查询同时给出汇总和当前页。
func (s *Store) PrivacyStats(ctx context.Context, from, to int64, page int) (PrivacyPage, error) {
	return s.FilteredPrivacyStats(ctx, from, to, page, "", "")
}

// privacyCategory 识别内置规则所属分组，自定义规则仅在不限类型时展示。
func privacyCategory(kind string) string {
	switch kind {
	case "API_KEY", "TOKEN", "PRIVATE_KEY", "PASSWORD", "AUTH", "COOKIE":
		return "secrets"
	case "PHONE", "EMAIL", "ID_CARD", "BANK_CARD":
		return "personal"
	case "USERNAME", "WORKDIR", "HOSTNAME", "PRIVATE_IP", "PUBLIC_IP", "GIT", "DOMAIN", "TIMEZONE", "LOCALE":
		return "environment"
	default:
		return ""
	}
}

// FilteredPrivacyStats 在汇总和分页前按命中类别及处理结果筛选，空字符串表示不限。
func (s *Store) FilteredPrivacyStats(ctx context.Context, from, to int64, page int, category, result string) (PrivacyPage, error) {
	p := PrivacyPage{Kinds: map[string]int{}, Providers: map[string]int{}, Days: map[string]int{}, Rows: []Record{}}
	if page < 1 || to <= from {
		return p, errors.New("隐私统计时间或页码无效")
	}
	if category != "" && category != "secrets" && category != "personal" && category != "environment" {
		return p, errors.New("未知的脱敏筛选类型")
	}
	if result != "" && result != "blocked" && result != "masked" {
		return p, errors.New("未知的脱敏处理结果")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT started_at,json_extract(document,'$.providerName'),json_extract(document,'$.privacy'),document
 FROM request_records WHERE started_at>=? AND started_at<? AND ended_at>0 AND json_extract(document,'$.privacy.hits')>0 ORDER BY started_at DESC,rowid DESC`, from, to)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		var at int64
		var name *string
		var raw, doc string
		if err = rows.Scan(&at, &name, &raw, &doc); err != nil {
			return p, err
		}
		var info privacy.PrivacySummary
		if err = json.Unmarshal([]byte(raw), &info); err != nil {
			return p, err
		}
		if result != "" && info.Blocked != (result == "blocked") {
			continue
		}
		matched, credential := category == "", false
		for kind, count := range info.Kinds {
			if count > 0 {
				group := privacyCategory(kind)
				matched = matched || category == group
				credential = credential || group == "secrets"
			}
		}
		if !matched {
			continue
		}
		if credential {
			p.CredentialRequests++
		}
		if p.Total/20 == page-1 {
			var r Record
			if err = json.Unmarshal([]byte(doc), &r); err != nil {
				return p, err
			}
			p.Rows = append(p.Rows, r)
		}
		p.Total++
		if info.Blocked {
			p.Blocked++
		} else {
			p.Requests++
		}
		p.Hits += info.Hits
		p.Micros += info.Micros
		for k, n := range info.Kinds {
			p.Kinds[k] += n
		}
		provider := "未发送"
		if name != nil && *name != "" {
			provider = *name
		}
		p.Providers[provider]++
		p.Days[time.UnixMilli(at).Local().Format("2006-01-02")]++
	}
	return p, rows.Err()
}

// clean 只处理记录副本，不修改客户端输出或用量统计。
func (s *session) clean(text string) string {
	if s.scrub != nil {
		return s.scrub(text)
	}
	return text
}
