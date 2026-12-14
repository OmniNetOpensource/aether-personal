// 本文件提供沙箱 aether sql 的只读个人数据查询接口：支持视图清单、字段说明与受限 SELECT 执行，并输出不含敏感字面量的脱敏审计日志。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agentsql"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/jackc/pgx/v5/pgconn"
)

// handleAgentSQL 处理 aether sql 的 tables、describe 与 query 请求，统一强制当前用户只读视图边界与脱敏审计。
func (s *server) handleAgentSQL(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	rawBody, ok := readAgentBody(w, r, agentBodyMaxBytes)
	if !ok {
		return
	}
	var input struct {
		Action string `json:"action"`
		View   string `json:"view"`
		SQL    string `json:"sql"`
	}
	if err := json.Unmarshal(rawBody, &input); err != nil {
		writeAgentError(w, http.StatusBadRequest, "request body must be valid JSON")
		return
	}

	switch strings.TrimSpace(input.Action) {
	case "tables":
		hasArchived, err := s.agentSQL.HasArchivedHistory(r.Context(), grant.UserID)
		if err != nil {
			slog.Error("agent sql list tables failed", "user_id", grant.UserID, "error", err)
			writeAgentError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		writeAgentJSON(w, http.StatusOK, map[string]any{
			"views": agentsql.AvailableViews(hasArchived),
		})

	case "describe":
		hasArchived, err := s.agentSQL.HasArchivedHistory(r.Context(), grant.UserID)
		if err != nil {
			slog.Error("agent sql describe view failed", "user_id", grant.UserID, "error", err)
			writeAgentError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		view, err := agentsql.DescribeView(input.View, hasArchived)
		if errors.Is(err, agentsql.ErrInvalidQuery) {
			writeAgentError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeAgentJSON(w, http.StatusOK, view)

	case "query":
		startedAt := time.Now()
		res, err := s.agentSQL.Execute(r.Context(), grant.UserID, input.SQL)
		durationMS := time.Since(startedAt).Milliseconds()
		if err != nil {
			// 审计日志只记录用户、耗时、状态与错误分类，严禁打印 SQL 原文、过滤字面量或行内容。
			switch {
			case errors.Is(err, agentsql.ErrInvalidQuery), errors.Is(err, agentsql.ErrResultTooLarge):
				slog.Info("agent sql query rejected", "user_id", grant.UserID, "duration_ms", durationMS, "status", http.StatusBadRequest)
				writeAgentError(w, http.StatusBadRequest, err.Error())
			case errors.Is(err, agentsql.ErrTooManyConcurrent):
				slog.Warn("agent sql query rate limited", "user_id", grant.UserID, "duration_ms", durationMS, "status", http.StatusTooManyRequests)
				writeAgentError(w, http.StatusTooManyRequests, err.Error())
			case errors.Is(err, agentsql.ErrQueryTimeout):
				slog.Warn("agent sql query timed out", "user_id", grant.UserID, "duration_ms", durationMS, "status", http.StatusGatewayTimeout)
				writeAgentError(w, http.StatusGatewayTimeout, err.Error())
			case errors.Is(err, context.Canceled):
				return
			default:
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) {
					slog.Error("agent sql query failed", "user_id", grant.UserID, "duration_ms", durationMS, "pg_code", pgErr.Code)
				} else {
					slog.Error("agent sql query failed", "user_id", grant.UserID, "duration_ms", durationMS, "error", err)
				}
				writeAgentError(w, http.StatusInternalServerError, "internal server error")
			}
			return
		}
		slog.Info("agent sql query",
			"user_id", grant.UserID,
			"view", res.View,
			"rows", len(res.Rows),
			"bytes", res.Bytes,
			"duration_ms", durationMS,
			"status", http.StatusOK,
		)
		writeAgentJSON(w, http.StatusOK, res)

	default:
		writeAgentError(w, http.StatusBadRequest, "action must be tables, describe, or query")
	}
}
