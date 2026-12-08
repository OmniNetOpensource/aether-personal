// 本文件实现内置与用户个人 Skills 的核心领域逻辑：合并有效索引、格式化系统提示词片段、事务加锁读写以及面向 Main 的 skill 工具执行。

package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// 字段长度与来源常量，同时约束数据库写入、HTTP API 校验与 Agent 工具调用。
const (
	SourceBuiltin  = "builtin"
	SourcePersonal = "personal"

	MaxSlugLength       = 64
	MaxNameRunes        = 80
	MaxDescriptionRunes = 300
	MaxContentRunes     = 16000
)

// ToolName、ToolDescription 与 InputSchema 定义常驻 skill 工具的协议契约，供 tools 包直接登记。
const (
	ToolName        = "skill"
	ToolDescription = "Read and manage reusable workflow skills (both built-in and the user's personal skills stored in PostgreSQL, outside the sandbox). Commands: read fetches the full Markdown instructions of a skill by slug (always read a matching skill from <available_skills> before following it); list returns all built-in and personal skills including disabled ones; create saves a new personal skill (requires slug, name, description, content; slug must be lowercase kebab-case and cannot collide with built-in slugs); update edits an existing personal skill (slug plus any of name, description, content, enabled); set_enabled enables or disables any built-in or personal skill (requires slug and enabled); delete removes a personal skill by slug. Built-in skills are read-only except for set_enabled."
)

// InputSchema 定义 skill 工具参数的 JSON Schema。
var InputSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"command":{"type":"string","enum":["read","list","create","update","set_enabled","delete"]},"slug":{"type":"string","description":"Lowercase kebab-case skill identifier, e.g. slides or weekly-report"},"name":{"type":"string","description":"Short display title (1-80 chars)"},"description":{"type":"string","description":"Concise trigger description (1-300 chars) explaining when to use this skill"},"content":{"type":"string","description":"Full Markdown workflow instructions (1-16000 chars)"},"enabled":{"type":"boolean","description":"Whether the skill is active and listed in <available_skills>"}},"required":["command"]}`)

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidationError 表示调用方提交的 Skill 参数或操作不符合业务规则（HTTP 对应 400）。
type ValidationError struct {
	Message string
}

func (e ValidationError) Error() string {
	return e.Message
}

// ConflictError 表示目标 slug 已被内置或已有个人 Skill 占用（HTTP 对应 409）。
type ConflictError struct {
	Message string
}

func (e ConflictError) Error() string {
	return e.Message
}

// NotFoundError 表示指定的 Skill 不存在（HTTP 对应 404）。
type NotFoundError struct {
	Message string
}

func (e NotFoundError) Error() string {
	return e.Message
}

// IndexEntry 是注入系统提示词 <available_skills> 的最小元数据条目，不含大段正文。
type IndexEntry struct {
	Slug        string
	Name        string
	Description string
	Source      string
}

// Summary 描述列表展示所需的 Skill 摘要，不含大段 Markdown 正文。
type Summary struct {
	Slug        string     `json:"slug"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Source      string     `json:"source"`
	Enabled     bool       `json:"enabled"`
	CreatedAt   *time.Time `json:"created_at"`
	UpdatedAt   *time.Time `json:"updated_at"`
}

// Detail 在摘要基础上附加完整 Markdown 正文，用于查看、编辑与 Agent read 命令。
type Detail struct {
	Summary
	Content string `json:"content"`
}

// CreateInput 承载新建个人 Skill 的请求字段；Enabled 为 nil 时默认启用。
type CreateInput struct {
	Slug        string
	Name        string
	Description string
	Content     string
	Enabled     *bool
}

// UpdateInput 承载更新个人 Skill 或启停内置 Skill 的增量字段；nil 表示不修改对应列。
type UpdateInput struct {
	Name        *string
	Description *string
	Content     *string
	Enabled     *bool
}

// ListEffectiveIndex 返回当前用户全部已启用的内置与个人 Skill 轻量索引，按 slug 字典序排列以保证提示词前缀稳定。
func ListEffectiveIndex(ctx context.Context, queries *database.Queries, userID uuid.UUID) ([]IndexEntry, error) {
	disabledSlugs, err := queries.ListDisabledBuiltinSkills(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list disabled builtin skills: %w", err)
	}
	disabled := make(map[string]bool, len(disabledSlugs))
	for _, slug := range disabledSlugs {
		disabled[slug] = true
	}
	personalRows, err := queries.ListEnabledUserSkillIndex(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list enabled user skills: %w", err)
	}
	entries := make([]IndexEntry, 0, len(builtinSkills)+len(personalRows))
	for _, item := range builtinSkills {
		if disabled[item.Slug] {
			continue
		}
		entries = append(entries, IndexEntry{
			Slug:        item.Slug,
			Name:        item.Name,
			Description: item.Description,
			Source:      SourceBuiltin,
		})
	}
	for _, row := range personalRows {
		if _, isBuiltin := builtinBySlug[row.Slug]; isBuiltin {
			continue
		}
		entries = append(entries, IndexEntry{
			Slug:        row.Slug,
			Name:        row.Name,
			Description: row.Description,
			Source:      SourcePersonal,
		})
	}
	slices.SortFunc(entries, func(a, b IndexEntry) int {
		return strings.Compare(a.Slug, b.Slug)
	})
	return entries, nil
}

// FormatPromptIndex 把有效 Skill 索引拼装为稳定的文本块供系统指令追加；无可用 Skill 时返回空串。
func FormatPromptIndex(entries []IndexEntry) string {
	if len(entries) == 0 {
		return ""
	}
	var builder strings.Builder
	builder.WriteString("<available_skills>\n")
	for _, entry := range entries {
		desc := strings.Join(strings.Fields(entry.Description), " ")
		fmt.Fprintf(&builder, "- %s (%s): %s\n", entry.Slug, entry.Name, desc)
	}
	builder.WriteString("</available_skills>")
	return builder.String()
}

// ListAll 返回当前用户可见的全部内置与个人 Skill 摘要（含已停用项），按 slug 字典序排列。
func ListAll(ctx context.Context, queries *database.Queries, userID uuid.UUID) ([]Summary, error) {
	disabledSlugs, err := queries.ListDisabledBuiltinSkills(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list disabled builtin skills: %w", err)
	}
	disabled := make(map[string]bool, len(disabledSlugs))
	for _, slug := range disabledSlugs {
		disabled[slug] = true
	}
	personalRows, err := queries.ListUserSkillSummaries(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list user skill summaries: %w", err)
	}
	items := make([]Summary, 0, len(builtinSkills)+len(personalRows))
	for _, item := range builtinSkills {
		items = append(items, Summary{
			Slug:        item.Slug,
			Name:        item.Name,
			Description: item.Description,
			Source:      SourceBuiltin,
			Enabled:     !disabled[item.Slug],
		})
	}
	for _, row := range personalRows {
		if _, isBuiltin := builtinBySlug[row.Slug]; isBuiltin {
			continue
		}
		createdAt := row.CreatedAt
		updatedAt := row.UpdatedAt
		items = append(items, Summary{
			Slug:        row.Slug,
			Name:        row.Name,
			Description: row.Description,
			Source:      SourcePersonal,
			Enabled:     row.Enabled,
			CreatedAt:   &createdAt,
			UpdatedAt:   &updatedAt,
		})
	}
	slices.SortFunc(items, func(a, b Summary) int {
		return strings.Compare(a.Slug, b.Slug)
	})
	return items, nil
}

// Get 按 slug 读取单个内置或个人 Skill 的完整详情与当前启用状态。
func Get(ctx context.Context, queries *database.Queries, userID uuid.UUID, rawSlug string) (Detail, error) {
	slug := normalizeSlug(rawSlug)
	if err := validateSlug(slug); err != nil {
		return Detail{}, err
	}
	if item, ok := BuiltinBySlug(slug); ok {
		disabledSlugs, err := queries.ListDisabledBuiltinSkills(ctx, userID)
		if err != nil {
			return Detail{}, fmt.Errorf("check disabled builtin skill: %w", err)
		}
		enabled := !slices.Contains(disabledSlugs, slug)
		return Detail{
			Summary: Summary{
				Slug:        item.Slug,
				Name:        item.Name,
				Description: item.Description,
				Source:      SourceBuiltin,
				Enabled:     enabled,
			},
			Content: item.Content,
		}, nil
	}
	row, err := queries.GetUserSkill(ctx, database.GetUserSkillParams{UserID: userID, Slug: slug})
	if errors.Is(err, pgx.ErrNoRows) {
		return Detail{}, NotFoundError{Message: fmt.Sprintf("找不到标识为 %q 的 Skill", slug)}
	}
	if err != nil {
		return Detail{}, fmt.Errorf("get user skill: %w", err)
	}
	return detailFromUserSkill(row), nil
}

// CreatePersonal 在用户 Skills 咨询锁保护下新建个人 Skill；禁止占用内置标识或重复标识。
func CreatePersonal(ctx context.Context, queries *database.Queries, userID uuid.UUID, input CreateInput) (Detail, error) {
	slug := normalizeSlug(input.Slug)
	if err := validateSlug(slug); err != nil {
		return Detail{}, err
	}
	name := strings.TrimSpace(input.Name)
	description := strings.TrimSpace(input.Description)
	content := strings.TrimSpace(input.Content)
	if err := validateFields(name, description, content); err != nil {
		return Detail{}, err
	}
	if _, isBuiltin := BuiltinBySlug(slug); isBuiltin {
		return Detail{}, ConflictError{Message: fmt.Sprintf("标识 %q 为内置 Skill 保留名，请更换其他标识", slug)}
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	if err := queries.LockUserSkills(ctx, userID); err != nil {
		return Detail{}, fmt.Errorf("lock user skills: %w", err)
	}
	row, err := queries.CreateUserSkill(ctx, database.CreateUserSkillParams{
		UserID:      userID,
		Slug:        slug,
		Name:        name,
		Description: description,
		Content:     content,
		Enabled:     enabled,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return Detail{}, ConflictError{Message: fmt.Sprintf("标识 %q 已存在，请更换其他标识", slug)}
		}
		return Detail{}, fmt.Errorf("create user skill: %w", err)
	}
	return detailFromUserSkill(row), nil
}

// Update 在用户 Skills 咨询锁保护下更新个人 Skill 或启停内置 Skill；内置 Skill 拒绝修改名称、描述或正文。
func Update(ctx context.Context, queries *database.Queries, userID uuid.UUID, rawSlug string, input UpdateInput) (Detail, error) {
	slug := normalizeSlug(rawSlug)
	if err := validateSlug(slug); err != nil {
		return Detail{}, err
	}
	if input.Name == nil && input.Description == nil && input.Content == nil && input.Enabled == nil {
		return Detail{}, ValidationError{Message: "请至少提供一个要修改的字段"}
	}
	if err := queries.LockUserSkills(ctx, userID); err != nil {
		return Detail{}, fmt.Errorf("lock user skills: %w", err)
	}
	if item, isBuiltin := BuiltinBySlug(slug); isBuiltin {
		if input.Name != nil || input.Description != nil || input.Content != nil {
			return Detail{}, ValidationError{Message: "内置 Skill 正文不可直接修改，仅支持启用/停用或复制为个人 Skill"}
		}
		if *input.Enabled {
			if err := queries.EnableBuiltinSkill(ctx, database.EnableBuiltinSkillParams{UserID: userID, Slug: slug}); err != nil {
				return Detail{}, fmt.Errorf("enable builtin skill: %w", err)
			}
		} else {
			if err := queries.DisableBuiltinSkill(ctx, database.DisableBuiltinSkillParams{UserID: userID, Slug: slug}); err != nil {
				return Detail{}, fmt.Errorf("disable builtin skill: %w", err)
			}
		}
		return Detail{
			Summary: Summary{
				Slug:        item.Slug,
				Name:        item.Name,
				Description: item.Description,
				Source:      SourceBuiltin,
				Enabled:     *input.Enabled,
			},
			Content: item.Content,
		}, nil
	}

	existing, err := queries.GetUserSkill(ctx, database.GetUserSkillParams{UserID: userID, Slug: slug})
	if errors.Is(err, pgx.ErrNoRows) {
		return Detail{}, NotFoundError{Message: fmt.Sprintf("找不到标识为 %q 的 Skill", slug)}
	}
	if err != nil {
		return Detail{}, fmt.Errorf("get user skill for update: %w", err)
	}
	name := existing.Name
	description := existing.Description
	content := existing.Content
	enabled := existing.Enabled
	if input.Name != nil {
		name = strings.TrimSpace(*input.Name)
	}
	if input.Description != nil {
		description = strings.TrimSpace(*input.Description)
	}
	if input.Content != nil {
		content = strings.TrimSpace(*input.Content)
	}
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	if err := validateFields(name, description, content); err != nil {
		return Detail{}, err
	}
	row, err := queries.UpdateUserSkill(ctx, database.UpdateUserSkillParams{
		UserID:      userID,
		Slug:        slug,
		Name:        name,
		Description: description,
		Content:     content,
		Enabled:     enabled,
	})
	if err != nil {
		return Detail{}, fmt.Errorf("update user skill: %w", err)
	}
	return detailFromUserSkill(row), nil
}

// DeletePersonal 在用户 Skills 咨询锁保护下删除个人 Skill；内置 Skill 拒绝删除。
func DeletePersonal(ctx context.Context, queries *database.Queries, userID uuid.UUID, rawSlug string) error {
	slug := normalizeSlug(rawSlug)
	if err := validateSlug(slug); err != nil {
		return err
	}
	if _, isBuiltin := BuiltinBySlug(slug); isBuiltin {
		return ValidationError{Message: "内置 Skill 不可删除，如不需要请将其停用"}
	}
	if err := queries.LockUserSkills(ctx, userID); err != nil {
		return fmt.Errorf("lock user skills: %w", err)
	}
	affected, err := queries.DeleteUserSkill(ctx, database.DeleteUserSkillParams{UserID: userID, Slug: slug})
	if err != nil {
		return fmt.Errorf("delete user skill: %w", err)
	}
	if affected == 0 {
		return NotFoundError{Message: fmt.Sprintf("找不到标识为 %q 的个人 Skill", slug)}
	}
	return nil
}

// toolCommandInput 承载 Main 调用 skill 工具时的 JSON 参数，指针字段用于区分未传与空值。
type toolCommandInput struct {
	Command     string  `json:"command"`
	Slug        string  `json:"slug"`
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Content     *string `json:"content"`
	Enabled     *bool   `json:"enabled"`
}

// ExecuteInTx 沿用 Agent Runner 的数据库事务执行 skill 工具命令，业务校验错误直接转为模型可读文本返回，数据库故障向上抛。
func ExecuteInTx(ctx context.Context, queries *database.Queries, userID uuid.UUID, arguments string) (string, error) {
	var input toolCommandInput
	if err := json.Unmarshal([]byte(arguments), &input); err != nil {
		return "Error: skill arguments must be valid JSON", nil
	}
	switch input.Command {
	case "list":
		items, err := ListAll(ctx, queries, userID)
		if err != nil {
			return "", err
		}
		if len(items) == 0 {
			return "No skills available.", nil
		}
		var builder strings.Builder
		builder.WriteString("Skills (slug | source | status | name | description):\n")
		for _, item := range items {
			status := "enabled"
			if !item.Enabled {
				status = "disabled"
			}
			fmt.Fprintf(&builder, "- %s | %s | %s | %s | %s\n", item.Slug, item.Source, status, item.Name, item.Description)
		}
		return builder.String(), nil

	case "read":
		detail, err := Get(ctx, queries, userID, input.Slug)
		if err != nil {
			return formatToolError(err)
		}
		status := "enabled"
		if !detail.Enabled {
			status = "disabled"
		}
		return fmt.Sprintf("# Skill: %s (%s)\nSource: %s | Status: %s\nDescription: %s\n\n%s",
			detail.Name, detail.Slug, detail.Source, status, detail.Description, detail.Content), nil

	case "create":
		if input.Name == nil || input.Description == nil || input.Content == nil {
			return "Error: create requires slug, name, description, and content", nil
		}
		detail, err := CreatePersonal(ctx, queries, userID, CreateInput{
			Slug:        input.Slug,
			Name:        *input.Name,
			Description: *input.Description,
			Content:     *input.Content,
			Enabled:     input.Enabled,
		})
		if err != nil {
			return formatToolError(err)
		}
		return fmt.Sprintf("Created personal skill %q (%s).", detail.Slug, detail.Name), nil

	case "update":
		detail, err := Update(ctx, queries, userID, input.Slug, UpdateInput{
			Name:        input.Name,
			Description: input.Description,
			Content:     input.Content,
			Enabled:     input.Enabled,
		})
		if err != nil {
			return formatToolError(err)
		}
		return fmt.Sprintf("Updated personal skill %q (%s).", detail.Slug, detail.Name), nil

	case "set_enabled":
		if input.Enabled == nil {
			return "Error: set_enabled requires slug and enabled (boolean)", nil
		}
		detail, err := Update(ctx, queries, userID, input.Slug, UpdateInput{Enabled: input.Enabled})
		if err != nil {
			return formatToolError(err)
		}
		state := "disabled"
		if detail.Enabled {
			state = "enabled"
		}
		return fmt.Sprintf("Skill %q (%s) is now %s.", detail.Slug, detail.Source, state), nil

	case "delete":
		if err := DeletePersonal(ctx, queries, userID, input.Slug); err != nil {
			return formatToolError(err)
		}
		return fmt.Sprintf("Deleted personal skill %q.", normalizeSlug(input.Slug)), nil

	default:
		return "Error: unknown skill command; expected one of read, list, create, update, set_enabled, delete", nil
	}
}

// formatToolError 将领域校验、冲突与未找到错误转为工具回执文本，其余底层错误原样向上返回。
func formatToolError(err error) (string, error) {
	var validationErr ValidationError
	var conflictErr ConflictError
	var notFoundErr NotFoundError
	if errors.As(err, &validationErr) || errors.As(err, &conflictErr) || errors.As(err, &notFoundErr) {
		return "Error: " + err.Error(), nil
	}
	return "", err
}

// detailFromUserSkill 将数据库个人 Skill 行转换为对外详情结构。
func detailFromUserSkill(row database.UserSkill) Detail {
	createdAt := row.CreatedAt
	updatedAt := row.UpdatedAt
	return Detail{
		Summary: Summary{
			Slug:        row.Slug,
			Name:        row.Name,
			Description: row.Description,
			Source:      SourcePersonal,
			Enabled:     row.Enabled,
			CreatedAt:   &createdAt,
			UpdatedAt:   &updatedAt,
		},
		Content: row.Content,
	}
}

// normalizeSlug 统一去除首尾空白并转为小写，兼容调用方传入大写或带空白的标识。
func normalizeSlug(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// validateSlug 校验 Skill 唯一标识格式与长度，禁止空字符和非法路径字符。
func validateSlug(slug string) error {
	if slug == "" || len(slug) > MaxSlugLength || !slugPattern.MatchString(slug) {
		return ValidationError{Message: fmt.Sprintf("Skill 标识仅支持小写字母、数字和短横线（如 weekly-report），长度不超过 %d 字符", MaxSlugLength)}
	}
	return nil
}

// validateFields 校验名称、触发描述与正文长度及非法空字符，防止超长内容撑爆上下文或索引。
func validateFields(name, description, content string) error {
	if strings.ContainsRune(name, 0) || strings.ContainsRune(description, 0) || strings.ContainsRune(content, 0) {
		return ValidationError{Message: "名称、触发描述与正文不能包含空字符"}
	}
	if n := utf8.RuneCountInString(name); n < 1 || n > MaxNameRunes {
		return ValidationError{Message: fmt.Sprintf("Skill 名称不能为空且不超过 %d 字", MaxNameRunes)}
	}
	if n := utf8.RuneCountInString(description); n < 1 || n > MaxDescriptionRunes {
		return ValidationError{Message: fmt.Sprintf("触发描述不能为空且不超过 %d 字", MaxDescriptionRunes)}
	}
	if n := utf8.RuneCountInString(content); n < 1 || n > MaxContentRunes {
		return ValidationError{Message: fmt.Sprintf("Skill 正文不能为空且不超过 %d 字", MaxContentRunes)}
	}
	return nil
}

// isUniqueViolation 判断 PostgreSQL 错误是否为唯一约束冲突（错误码 23505）。
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
