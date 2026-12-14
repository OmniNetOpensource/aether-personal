// 本文件提供沙箱 aether sql 的只读个人数据查询接口：支持视图清单、字段说明与受限 SELECT 执行，并输出不含原始驱动错误与敏感字面量的脱敏审计日志。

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
	"github.com/google/uuid"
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

	startedAt := time.Now()
	switch strings.TrimSpace(input.Action) {
	case "tables":
		hasArchived, err := s.agentSQL.HasArchivedHistory(r.Context(), grant.UserID)
		if err != nil {
			s.writeAgentSQLSystemError(w, "tables", grant.UserID, time.Since(startedAt).Milliseconds(), err)
			return
		}
		writeAgentJSON(w, http.StatusOK, map[string]any{
			"views": agentsql.AvailableViews(hasArchived),
		})

	case "describe":
		hasArchived, err := s.agentSQL.HasArchivedHistory(r.Context(), grant.UserID)
		if err != nil {
			s.writeAgentSQLSystemError(w, "describe", grant.UserID, time.Since(startedAt).Milliseconds(), err)
			return
		}
		view, err := agentsql.DescribeView(input.View, hasArchived)
		if errors.Is(err, agentsql.ErrInvalidQuery) {
			writeAgentError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeAgentJSON(w, http.StatusOK, view)

	case "query":
		res, err := s.agentSQL.Execute(r.Context(), grant.UserID, input.SQL)
		durationMS := time.Since(startedAt).Milliseconds()
		if err != nil {
			// 应用审计日志只输出受控元信息与错误分类，绝不记录 SQL 原文、参数、行内容或原始驱动错误文本。
			switch {
			case errors.Is(err, agentsql.ErrInvalidQuery), errors.Is(err, agentsql.ErrResultTooLarge):
				slog.Info("agent sql query rejected", "user_id", grant.UserID, "duration_ms", durationMS, "status", http.StatusBadRequest)
				writeAgentError(w, http.StatusBadRequest, err.Error())
			case errors.Is(err, agentsql.ErrTooManyConcurrent):
				slog.Warn("agent sql query rate limited", "user_id", grant.UserID, "duration_ms", durationMS, "status", http.StatusTooManyRequests)
				writeAgentError(w, http.StatusTooManyRequests, err.Error())
			default:
				s.writeAgentSQLSystemError(w, "query", grant.UserID, durationMS, err)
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

// writeAgentSQLSystemError 统一映射取消、超时与其他后端故障，日志仅输出受控分类和 SQLSTATE，不输出原始驱动错误文本。
func (s *server) writeAgentSQLSystemError(w http.ResponseWriter, action string, userID uuid.UUID, durationMS int64, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	if errors.Is(err, agentsql.ErrQueryTimeout) {
		slog.Warn("agent sql timed out", "action", action, "user_id", userID, "duration_ms", durationMS, "status", http.StatusGatewayTimeout)
		writeAgentError(w, http.StatusGatewayTimeout, err.Error())
		return
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		slog.Error("agent sql failed", "action", action, "user_id", userID, "duration_ms", durationMS, "status", http.StatusInternalServerError, "pg_code", pgErr.Code)
	} else {
		slog.Error("agent sql failed", "action", action, "user_id", userID, "duration_ms", durationMS, "status", http.StatusInternalServerError, "error_kind", "internal")
	}
	writeAgentError(w, http.StatusInternalServerError, "internal server error")
}
