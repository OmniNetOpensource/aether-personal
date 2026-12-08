// 本文件实现用户端 Skills 管理 HTTP 接口：提供内置与个人 Skills 列表、详情查看、个人 Skill 增删改以及启停切换，写操作均在事务咨询锁下串行化。

package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/skills"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const skillMaxBodyBytes = 128 << 10

// createSkillPayload 接收新建个人 Skill 的请求体。
type createSkillPayload struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Content     string `json:"content"`
	Enabled     *bool  `json:"enabled"`
}

// updateSkillPayload 接收编辑个人 Skill 或启停内置 Skill 的增量请求体。
type updateSkillPayload struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Content     *string `json:"content"`
	Enabled     *bool   `json:"enabled"`
}

// listSkills 处理 GET /api/skills，返回当前用户全部内置与个人 Skill 摘要（不含正文）。
func (s *server) listSkills(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	items, err := skills.ListAll(r.Context(), s.queries, userID)
	if err != nil {
		internalError(w, r, "list skills", err)
		return
	}
	writeAdminJSON(w, struct {
		Skills []skills.Summary `json:"skills"`
	}{
		Skills: items,
	})
}

// getSkill 处理 GET /api/skills/{slug}，返回单个内置或个人 Skill 的完整详情与 Markdown 正文。
func (s *server) getSkill(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	detail, err := skills.Get(r.Context(), s.queries, userID, r.PathValue("slug"))
	if err != nil {
		writeSkillError(w, r, "get skill", err)
		return
	}
	writeAdminJSON(w, detail)
}

// createSkill 处理 POST /api/skills，在事务咨询锁内为当前用户新建个人 Skill。
func (s *server) createSkill(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	var payload createSkillPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, skillMaxBodyBytes)).Decode(&payload); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	var created skills.Detail
	err := pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		var createErr error
		created, createErr = skills.CreatePersonal(ctx, database.New(tx), userID, skills.CreateInput{
			Slug:        payload.Slug,
			Name:        payload.Name,
			Description: payload.Description,
			Content:     payload.Content,
			Enabled:     payload.Enabled,
		})
		return createErr
	})
	if err != nil {
		writeSkillError(w, r, "create skill", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(created)
}

// updateSkill 处理 PATCH /api/skills/{slug}，在事务咨询锁内更新个人 Skill 或切换内置 Skill 启停状态。
func (s *server) updateSkill(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	var payload updateSkillPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, skillMaxBodyBytes)).Decode(&payload); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	slug := r.PathValue("slug")
	var updated skills.Detail
	err := pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		var updateErr error
		updated, updateErr = skills.Update(ctx, database.New(tx), userID, slug, skills.UpdateInput{
			Name:        payload.Name,
			Description: payload.Description,
			Content:     payload.Content,
			Enabled:     payload.Enabled,
		})
		return updateErr
	})
	if err != nil {
		writeSkillError(w, r, "update skill", err)
		return
	}
	writeAdminJSON(w, updated)
}

// deleteSkill 处理 DELETE /api/skills/{slug}，在事务咨询锁内删除当前用户的指定个人 Skill。
func (s *server) deleteSkill(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	ctx := r.Context()
	slug := r.PathValue("slug")
	err := pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		return skills.DeletePersonal(ctx, database.New(tx), userID, slug)
	})
	if err != nil {
		writeSkillError(w, r, "delete skill", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeSkillError 将 skills 领域的业务错误映射为对应的 HTTP 4xx 状态码，其余内部错误统一走 500 日志记录。
func writeSkillError(w http.ResponseWriter, r *http.Request, action string, err error) {
	var validationErr skills.ValidationError
	if errors.As(err, &validationErr) {
		http.Error(w, validationErr.Message, http.StatusBadRequest)
		return
	}
	var conflictErr skills.ConflictError
	if errors.As(err, &conflictErr) {
		http.Error(w, conflictErr.Message, http.StatusConflict)
		return
	}
	var notFoundErr skills.NotFoundError
	if errors.As(err, &notFoundErr) {
		http.Error(w, notFoundErr.Message, http.StatusNotFound)
		return
	}
	internalError(w, r, action, err)
}
