// 本文件实现管理看板的基础只读接口：解析筛选条件，返回账号与模型配置、步骤用量汇总和选中用户的 Main 运行状态。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// adminFilters 是快照与运行时间线共用的查询条件。
type adminFilters struct {
	From, To time.Time
	UserID   *uuid.UUID
}

// adminUser 提供账号和当前配置。主模型为空表示缺少整条配置，只有备用模型为空表示未启用备用。
type adminUser struct {
	ID          uuid.UUID `json:"id"`
	Username    string    `json:"username"`
	CreatedAt   time.Time `json:"created_at"`
	MainModel   *string   `json:"main_model"`
	BackupModel *string   `json:"backup_model"`
}

// adminAgentStatus 是选中用户 Main 的当前运行状态。
type adminAgentStatus struct {
	UserID   uuid.UUID `json:"user_id"`
	Username string    `json:"username"`
	Status   string    `json:"status"`
}

// adminStepUsage 是当前筛选窗口内的步骤用量汇总，供看板顶部指标卡展示。
type adminStepUsage struct {
	StepsCount                int64            `json:"steps_count"`
	CompactSteps              int64            `json:"compact_steps"`
	FailedSteps               int64            `json:"failed_steps"`
	InputTokens               int64            `json:"input_tokens"`
	CachedInputTokens         int64            `json:"cached_input_tokens"`
	CachedMeasuredInputTokens int64            `json:"cached_measured_input_tokens"`
	CachedSteps               int64            `json:"cached_steps"`
	OutputTokens              int64            `json:"output_tokens"`
	Cost                      *decimal.Decimal `json:"cost"`
	CostSteps                 int64            `json:"cost_steps"`
}

// buildAdminStepUsage 将数据库聚合行转换为响应结构，仅在存在计费步骤时填充费用指针。
func buildAdminStepUsage(row database.GetAdminStepUsageRow) adminStepUsage {
	usage := adminStepUsage{
		StepsCount:                row.StepsCount,
		CompactSteps:              row.CompactSteps,
		FailedSteps:               row.FailedSteps,
		InputTokens:               row.InputTokens,
		CachedInputTokens:         row.CachedInputTokens,
		CachedMeasuredInputTokens: row.CachedMeasuredInputTokens,
		CachedSteps:               row.CachedSteps,
		OutputTokens:              row.OutputTokens,
		CostSteps:                 row.CostSteps,
	}
	if row.CostSteps > 0 {
		cost := row.Cost
		usage.Cost = &cost
	}
	return usage
}

// parseAdminFilters 校验看板提交的时间窗口与用户筛选参数。
func parseAdminFilters(r *http.Request) (adminFilters, error) {
	values := r.URL.Query()
	filter := adminFilters{To: time.Now().UTC()}
	var err error
	if value := values.Get("to"); value != "" {
		filter.To, err = time.Parse(time.RFC3339, value)
		if err != nil || filter.To.After(time.Now().Add(time.Minute)) {
			return filter, fmt.Errorf("to must be a valid RFC3339 time no later than now")
		}
	}
	filter.From = filter.To.Add(-24 * time.Hour)
	if value := values.Get("from"); value != "" {
		filter.From, err = time.Parse(time.RFC3339, value)
		if err != nil {
			return filter, fmt.Errorf("from must be a valid RFC3339 time")
		}
	}
	filter.From, filter.To = filter.From.UTC(), filter.To.UTC()
	if filter.From.Year() < 1 || filter.To.Year() < 1 || !filter.From.Before(filter.To) || filter.To.Sub(filter.From) > 31*24*time.Hour {
		return filter, fmt.Errorf("range must be positive and no longer than 31 days")
	}
	if value := values.Get("user_id"); value != "" {
		id, err := uuid.Parse(value)
		if err != nil {
			return filter, fmt.Errorf("invalid user_id")
		}
		filter.UserID = &id
	}
	return filter, nil
}

// beginAdminRead 开启带语句超时的只读事务，确保同一次看板快照里的查询观察到一致的时间点。
func (s *server) beginAdminRead(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.databasePool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = '4s'"); err != nil {
		tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

// writeAdminJSON 统一以禁止缓存的 JSON 响应写出数据。
func writeAdminJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(value)
}

// adminSnapshot 返回账号及其当前模型配置、筛选窗口内的步骤用量汇总，以及当前选中用户的 Main 状态。
func (s *server) adminSnapshot(w http.ResponseWriter, r *http.Request) {
	filter, err := parseAdminFilters(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	tx, err := s.beginAdminRead(ctx)
	if err != nil {
		internalError(w, r, "begin admin snapshot failed", err)
		return
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)

	// 账号配置独立于统计窗口，随用户一起读取，不从历史步骤推断。
	userRows, err := queries.ListAdminUsers(ctx, filter.UserID)
	if err != nil {
		internalError(w, r, "read admin users failed", err)
		return
	}
	users := make([]adminUser, 0, len(userRows))
	for _, row := range userRows {
		users = append(users, adminUser{
			ID:          row.ID,
			Username:    row.Username,
			CreatedAt:   row.CreatedAt,
			MainModel:   row.MainModel,
			BackupModel: row.BackupModel,
		})
	}

	// 仅单账号视图需要额外读取 Main 的运行状态。
	agents := []adminAgentStatus{}
	if filter.UserID != nil {
		agent, err := queries.GetAdminAgentStatus(ctx, *filter.UserID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			internalError(w, r, "read admin agent status failed", err)
			return
		}
		if err == nil {
			agents = append(agents, adminAgentStatus{UserID: agent.UserID, Username: agent.Username, Status: agent.Status})
		}
	}
	usageRow, err := queries.GetAdminStepUsage(ctx, database.GetAdminStepUsageParams{
		FromAt: filter.From,
		ToAt:   filter.To,
		UserID: filter.UserID,
	})
	if err != nil {
		internalError(w, r, "read admin step usage failed", err)
		return
	}
	usage := buildAdminStepUsage(usageRow)
	if err := tx.Commit(ctx); err != nil {
		internalError(w, r, "commit admin snapshot failed", err)
		return
	}
	writeAdminJSON(w, map[string]any{
		"generated_at": time.Now().UTC(),
		"users":        map[string]any{"items": users},
		"agents":       map[string]any{"items": agents},
		"usage":        usage,
	})
}
