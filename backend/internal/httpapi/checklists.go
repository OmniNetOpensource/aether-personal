// 本文件为登录用户读取清单和设置条目完成状态，不向对话写消息或唤醒 Agent。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// checklist 返回当前快照。PATCH 使用明确的布尔值，同一请求重发不会反向勾选。
func (s *server) checklist(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "清单标识无效", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	key := database.GetChecklistParams{UserID: userID, ID: id}
	var snapshot json.RawMessage
	if r.Method == http.MethodPatch {
		itemID, parseErr := uuid.Parse(r.PathValue("itemID"))
		if parseErr != nil {
			http.Error(w, "条目标识无效", http.StatusBadRequest)
			return
		}
		var input struct {
			Checked *bool `json:"checked"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&input); err != nil || input.Checked == nil {
			http.Error(w, "请指定完成状态", http.StatusBadRequest)
			return
		}
		// 与 Agent 工具使用同一把事务锁，归属及条目匹配由更新语句一起核验。
		err = pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
			q := database.New(tx)
			if err := q.LockUserMessages(ctx, userID); err != nil {
				return err
			}
			n, err := q.UpdateChecklistItem(ctx, database.UpdateChecklistItemParams{UserID: userID, ChecklistID: id, ID: itemID, Checked: input.Checked})
			if err != nil {
				return err
			}
			if n == 0 {
				return pgx.ErrNoRows
			}
			if err := q.AdvanceChecklist(ctx, database.AdvanceChecklistParams{ID: id, ByUser: true}); err != nil {
				return err
			}
			snapshot, err = q.GetChecklist(ctx, key)
			return err
		})
		if err == nil {
			// 提交后才广播。通知失败时，在线端仍可在心跳补查时获取新版本。
			notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if err := agent.NotifyChat(notifyCtx, s.redisClient, userID); err != nil {
				slog.Error("publish checklist change failed", "user_id", userID, "error", err)
			}
		}
	} else {
		snapshot, err = s.queries.GetChecklist(ctx, key)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "清单或条目不存在", http.StatusNotFound)
		return
	}
	if err != nil {
		internalError(w, r, "access checklist", err)
		return
	}
	writeAdminJSON(w, snapshot)
}
