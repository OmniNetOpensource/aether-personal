// 本文件实现用户端 Skills 只读查看 HTTP 接口：返回当前账号可见的内置与个人 Skills 列表及单个详情正文。

package httpapi

import (
	"errors"
	"net/http"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/skills"
	"github.com/google/uuid"
)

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
