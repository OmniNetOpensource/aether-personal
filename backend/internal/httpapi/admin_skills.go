// 本文件实现管理看板的只读 Skills 观测接口：按用户查询内置与个人 Skills 摘要列表，以及读取单个 Skill 的完整详情与正文。

package httpapi

import (
	"errors"
	"net/http"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/skills"
	"github.com/google/uuid"
)

// adminSkillListResponse 返回指定账号视角的全部内置与个人 Skills 摘要。
type adminSkillListResponse struct {
	UserID uuid.UUID        `json:"user_id"`
	Skills []skills.Summary `json:"skills"`
}

// adminSkills 处理 GET /admin/skills?user_id=<uuid>，只读返回该账号全部内置与个人 Skill 摘要（不含正文）。
func (s *server) adminSkills(w http.ResponseWriter, r *http.Request) {
	userID, err := uuid.Parse(r.URL.Query().Get("user_id"))
	if err != nil {
		http.Error(w, "user_id must be a valid UUID", http.StatusBadRequest)
		return
	}
	tx, err := s.beginAdminRead(r.Context())
	if err != nil {
		internalError(w, r, "begin admin skills read", err)
		return
	}
	defer tx.Rollback(r.Context())
	items, err := skills.ListAll(r.Context(), database.New(tx), userID)
	if err != nil {
		internalError(w, r, "list admin skills", err)
		return
	}
	writeAdminJSON(w, adminSkillListResponse{
		UserID: userID,
		Skills: items,
	})
}

// adminSkillDetail 处理 GET /admin/skills/detail?user_id=<uuid>&slug=<slug>，只读返回单个 Skill 完整详情与正文。
func (s *server) adminSkillDetail(w http.ResponseWriter, r *http.Request) {
	userID, err := uuid.Parse(r.URL.Query().Get("user_id"))
	if err != nil {
		http.Error(w, "user_id must be a valid UUID", http.StatusBadRequest)
		return
	}
	tx, err := s.beginAdminRead(r.Context())
	if err != nil {
		internalError(w, r, "begin admin skill detail read", err)
		return
	}
	defer tx.Rollback(r.Context())
	detail, err := skills.Get(r.Context(), database.New(tx), userID, r.URL.Query().Get("slug"))
	if err != nil {
		writeSkillError(w, r, "get admin skill detail", err)
		return
	}
	writeAdminJSON(w, detail)
}

// writeSkillError 将 skills 只读查询的业务错误映射为对应的 HTTP 4xx 状态码，其余内部错误统一走 500 日志记录。
func writeSkillError(w http.ResponseWriter, r *http.Request, action string, err error) {
	var validationErr skills.ValidationError
	if errors.As(err, &validationErr) {
		http.Error(w, validationErr.Message, http.StatusBadRequest)
		return
	}
	var notFoundErr skills.NotFoundError
	if errors.As(err, &notFoundErr) {
		http.Error(w, notFoundErr.Message, http.StatusNotFound)
		return
	}
	internalError(w, r, action, err)
}
