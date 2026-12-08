// 本文件通过 go:embed 在编译期加载内置 Skills 文档并在启动期一次性解析校验为只读内存清单。

package skills

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

//go:embed builtin
var builtinFS embed.FS

// BuiltinSkill 描述一个随服务端二进制发布的只读内置 Skill。
type BuiltinSkill struct {
	Slug        string
	Name        string
	Description string
	Content     string
}

var (
	builtinSkills []BuiltinSkill
	builtinBySlug map[string]BuiltinSkill
)

// init 在程序启动时解析全部内嵌的 builtin/<slug>/SKILL.md；格式非法直接 panic 以便在开发期立即暴露。
func init() {
	entries, err := fs.ReadDir(builtinFS, "builtin")
	if err != nil {
		panic(fmt.Errorf("read embedded builtin skills: %w", err))
	}
	parsed := make([]BuiltinSkill, 0, len(entries))
	bySlug := make(map[string]BuiltinSkill, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		slug := entry.Name()
		if err := validateSlug(slug); err != nil {
			panic(fmt.Errorf("invalid builtin skill directory %q: %w", slug, err))
		}
		raw, err := fs.ReadFile(builtinFS, path.Join("builtin", slug, "SKILL.md"))
		if err != nil {
			panic(fmt.Errorf("read builtin skill %q SKILL.md: %w", slug, err))
		}
		name, description, body, err := parseSkillDocument(string(raw))
		if err != nil {
			panic(fmt.Errorf("parse builtin skill %q SKILL.md: %w", slug, err))
		}
		if err := validateFields(name, description, body); err != nil {
			panic(fmt.Errorf("validate builtin skill %q: %w", slug, err))
		}
		item := BuiltinSkill{
			Slug:        slug,
			Name:        name,
			Description: description,
			Content:     body,
		}
		parsed = append(parsed, item)
		bySlug[slug] = item
	}
	slices.SortFunc(parsed, func(a, b BuiltinSkill) int {
		return strings.Compare(a.Slug, b.Slug)
	})
	builtinSkills = parsed
	builtinBySlug = bySlug
}

// BuiltinList 返回按 slug 字典序排列的全部内置 Skill 只读副本。
func BuiltinList() []BuiltinSkill {
	return slices.Clone(builtinSkills)
}

// BuiltinBySlug 按 slug 查找内置 Skill。
func BuiltinBySlug(slug string) (BuiltinSkill, bool) {
	item, ok := builtinBySlug[slug]
	return item, ok
}

// parseSkillDocument 解析顶部 --- 分隔的极简 YAML frontmatter（name 与 description）以及正文。
func parseSkillDocument(raw string) (string, string, string, error) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return "", "", "", fmt.Errorf("missing leading --- frontmatter delimiter")
	}
	rest := normalized[len("---\n"):]
	frontmatter, body, found := strings.Cut(rest, "\n---\n")
	if !found {
		return "", "", "", fmt.Errorf("missing closing --- frontmatter delimiter")
	}
	var name, description string
	for _, line := range strings.Split(frontmatter, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, value, ok := strings.Cut(trimmed, ":")
		if !ok {
			return "", "", "", fmt.Errorf("invalid frontmatter line: %q", line)
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'')) {
			value = value[1 : len(value)-1]
		}
		switch key {
		case "name":
			name = value
		case "description":
			description = value
		}
	}
	return strings.TrimSpace(name), strings.TrimSpace(description), strings.TrimSpace(body), nil
}
