// 本文件实现管理看板的只读系统提示词接口：按账号（或默认基础视角）拼装 Main 系统提示词、模块分区与运行时辅助提示词。

package httpapi

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/scheduler"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/skills"
	"github.com/google/uuid"
)

// adminPromptSection 描述返回给看板的单条提示词分区或辅助提示词正文与体量统计。
type adminPromptSection struct {
	Key         string `json:"key"`
	Group       string `json:"group"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Meta        string `json:"meta"`
	Active      bool   `json:"active"`
	Text        string `json:"text"`
	Chars       int    `json:"chars"`
	Bytes       int    `json:"bytes"`
	Lines       int    `json:"lines"`
}

// adminSystemPromptResponse 是 GET /admin/system-prompt 的完整只读响应。
type adminSystemPromptResponse struct {
	UserID              *uuid.UUID           `json:"user_id"`
	Username            string               `json:"username"`
	HasCollector        bool                 `json:"has_collector"`
	HasArchivedHistory  bool                 `json:"has_archived_history"`
	BuiltinSkillsCount  int                  `json:"builtin_skills_count"`
	PersonalSkillsCount int                  `json:"personal_skills_count"`
	FullText            string               `json:"full_text"`
	FullChars           int                  `json:"full_chars"`
	FullBytes           int                  `json:"full_bytes"`
	FullLines           int                  `json:"full_lines"`
	Sections            []adminPromptSection `json:"sections"`
	Auxiliary           []adminPromptSection `json:"auxiliary"`
}

// countTextLines 统计非空文本的行数，空字符串返回 0。
func countTextLines(text string) int {
	if text == "" {
		return 0
	}
	return strings.Count(text, "\n") + 1
}

// defaultBuiltinSkillEntries 将随二进制内嵌的全部内置 Skill 转为默认提示词索引，供未选账号的基础视角展示。
func defaultBuiltinSkillEntries() []skills.IndexEntry {
	builtin := skills.BuiltinList()
	entries := make([]skills.IndexEntry, 0, len(builtin))
	for _, item := range builtin {
		entries = append(entries, skills.IndexEntry{
			Slug:        item.Slug,
			Name:        item.Name,
			Description: item.Description,
			Source:      skills.SourceBuiltin,
		})
	}
	return entries
}

// adminSystemPrompt 处理 GET /admin/system-prompt（可选 user_id=<uuid>），返回账号实时生效版或默认基础版的系统提示词与辅助提示词。
func (s *server) adminSystemPrompt(w http.ResponseWriter, r *http.Request) {
	var (
		userID             *uuid.UUID
		username           string
		hasCollector       bool
		hasArchivedHistory bool
		skillEntries       []skills.IndexEntry
	)

	if rawUserID := strings.TrimSpace(r.URL.Query().Get("user_id")); rawUserID != "" {
		parsedID, err := uuid.Parse(rawUserID)
		if err != nil {
			http.Error(w, "user_id must be a valid UUID", http.StatusBadRequest)
			return
		}
		userID = &parsedID

		tx, err := s.beginAdminRead(r.Context())
		if err != nil {
			internalError(w, r, "begin admin system prompt read", err)
			return
		}
		defer tx.Rollback(r.Context())
		queries := database.New(tx)

		users, err := queries.ListAdminUsers(r.Context(), userID)
		if err != nil {
			internalError(w, r, "lookup admin system prompt user", err)
			return
		}
		if len(users) == 0 {
			http.Error(w, "user not found", http.StatusNotFound)
			return
		}
		username = users[0].Username

		hasCollector, err = queries.HasCollectorAccess(r.Context(), parsedID)
		if err != nil {
			internalError(w, r, "check collector access for admin system prompt", err)
			return
		}
		hasArchivedHistory, err = queries.HasArchivedHistory(r.Context(), parsedID)
		if err != nil {
			internalError(w, r, "check archived history for admin system prompt", err)
			return
		}
		skillEntries, err = skills.ListEffectiveIndex(r.Context(), queries, parsedID)
		if err != nil {
			internalError(w, r, "list skills for admin system prompt", err)
			return
		}
		if err := tx.Commit(r.Context()); err != nil {
			internalError(w, r, "commit admin system prompt read", err)
			return
		}
	} else {
		skillEntries = defaultBuiltinSkillEntries()
	}

	builtinCount, personalCount := 0, 0
	for _, entry := range skillEntries {
		if entry.Source == skills.SourcePersonal {
			personalCount++
		} else {
			builtinCount++
		}
	}

	fullText, mainSections := agent.MainPromptSections(hasCollector, hasArchivedHistory, skillEntries)
	sections := make([]adminPromptSection, 0, len(mainSections))
	for _, section := range mainSections {
		sections = append(sections, adminPromptSection{
			Key:         section.Key,
			Group:       "main",
			Title:       section.Title,
			Description: section.Description,
			Meta:        section.Meta,
			Active:      section.Active,
			Text:        section.Text,
			Chars:       utf8.RuneCountInString(section.Text),
			Bytes:       len(section.Text),
			Lines:       countTextLines(section.Text),
		})
	}

	rawAux := agent.AuxiliaryPrompts()
	triageText := scheduler.CollectorTriagePrompt()
	auxiliary := make([]adminPromptSection, 0, len(rawAux)+1)
	for _, item := range rawAux {
		auxiliary = append(auxiliary, adminPromptSection{
			Key:         item.Key,
			Group:       "aux",
			Title:       item.Title,
			Description: item.Description,
			Meta:        item.Meta,
			Active:      true,
			Text:        item.Text,
			Chars:       utf8.RuneCountInString(item.Text),
			Bytes:       len(item.Text),
			Lines:       countTextLines(item.Text),
		})
	}
	auxiliary = append(auxiliary, adminPromptSection{
		Key:         "collector_triage",
		Group:       "aux",
		Title:       "采集分流决策",
		Description: "Collector 队列满 1 分钟窗口后送入 OpenRouter 决策模型的紧急唤醒判断与事件分类指令。",
		Meta:        "OpenRouter Decisions",
		Active:      true,
		Text:        triageText,
		Chars:       utf8.RuneCountInString(triageText),
		Bytes:       len(triageText),
		Lines:       countTextLines(triageText),
	})

	writeAdminJSON(w, adminSystemPromptResponse{
		UserID:              userID,
		Username:            username,
		HasCollector:        hasCollector,
		HasArchivedHistory:  hasArchivedHistory,
		BuiltinSkillsCount:  builtinCount,
		PersonalSkillsCount: personalCount,
		FullText:            fullText,
		FullChars:           utf8.RuneCountInString(fullText),
		FullBytes:           len(fullText),
		FullLines:           countTextLines(fullText),
		Sections:            sections,
		Auxiliary:           auxiliary,
	})
}
