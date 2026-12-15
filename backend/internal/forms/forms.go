// 本文件统一校验 OpenUI 和独立抽屉的表单字段与提交值，生成聊天、搜索和分享使用的脱敏摘要。

package forms

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxTitleRunes       = 80
	MaxDescriptionRunes = 300
	MaxSubmitLabelRunes = 24
	MaxFields           = 20
	MaxFieldNameBytes   = 64
	MaxFieldLabelRunes  = 60
	MaxPlaceholderRunes = 120
	MaxFieldDescRunes   = 160
	MaxOptions          = 30
	MaxOptionRunes      = 80
	MaxShortValueRunes  = 500
	MaxPasswordBytes    = 1024
	MaxTextareaRunes    = 4000
)

// Field 让 OpenUI、独立抽屉与后端提交校验共用一份字段约束。
type Field struct {
	Name         string   `json:"name"`
	Label        string   `json:"label"`
	Type         string   `json:"type"`
	Required     bool     `json:"required,omitempty"`
	Secret       bool     `json:"secret,omitempty"`
	Placeholder  string   `json:"placeholder,omitempty"`
	Description  string   `json:"description,omitempty"`
	Options      []string `json:"options,omitempty"`
	DefaultValue any      `json:"default_value,omitempty"`
	MaxSelected  int      `json:"max_selected,omitempty"`
	Unit         string   `json:"unit,omitempty"`
	MinDate      string   `json:"min_date,omitempty"`
	MaxDate      string   `json:"max_date,omitempty"`
}

// isSecret 也覆盖已经创建、未显式标记保密的验证码请求。
func (field Field) isSecret() bool {
	return field.Secret || field.Type == "otp" || field.Type == "password"
}

// isValidFieldName 校验字段键名只包含 ASCII 字母、数字、下划线或连字符，避免前端 ID 或 JSON 键名歧义。
func isValidFieldName(name string) bool {
	if len(name) == 0 || len(name) > MaxFieldNameBytes {
		return false
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		ok := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-'
		if !ok {
			return false
		}
	}
	return true
}

// isValidFieldType 判断字段类型是否在支持的泛化控件集合内。
func isValidFieldType(fieldType string) bool {
	switch fieldType {
	case "text", "otp", "textarea", "number", "select", "multiselect", "checkbox", "date":
		return true
	default:
		return false
	}
}

// NormalizeAndValidate 规范化并校验 Agent 提交的表单字段定义，返回可安全落库的副本。
func NormalizeAndValidate(rawFields []Field) ([]Field, error) {
	if len(rawFields) == 0 || len(rawFields) > MaxFields {
		return nil, fmt.Errorf("fields must contain between 1 and %d items", MaxFields)
	}
	seenNames := make(map[string]struct{}, len(rawFields))
	normalized := make([]Field, 0, len(rawFields))

	for index, raw := range rawFields {
		name := strings.TrimSpace(raw.Name)
		if !isValidFieldName(name) {
			return nil, fmt.Errorf("fields[%d].name must be 1-%d ASCII letters, digits, '_' or '-'", index, MaxFieldNameBytes)
		}
		if _, dup := seenNames[name]; dup {
			return nil, fmt.Errorf("duplicate field name %q", name)
		}
		seenNames[name] = struct{}{}

		label := strings.TrimSpace(raw.Label)
		if label == "" || utf8.RuneCountInString(label) > MaxFieldLabelRunes {
			return nil, fmt.Errorf("fields[%d].label is required and must be at most %d characters", index, MaxFieldLabelRunes)
		}
		raw.Type = strings.TrimSpace(raw.Type)
		// 通用表单的真实答案会进入模型上下文，站点密码只允许走加密凭据接口。
		if raw.Type == "password" {
			return nil, fmt.Errorf("fields[%d]: use OpenUI Credential for site passwords", index)
		}
		if !isValidFieldType(raw.Type) {
			return nil, fmt.Errorf("fields[%d].type %q is not supported", index, raw.Type)
		}
		placeholder := strings.TrimSpace(raw.Placeholder)
		if utf8.RuneCountInString(placeholder) > MaxPlaceholderRunes {
			return nil, fmt.Errorf("fields[%d].placeholder must be at most %d characters", index, MaxPlaceholderRunes)
		}
		description := strings.TrimSpace(raw.Description)
		if utf8.RuneCountInString(description) > MaxFieldDescRunes {
			return nil, fmt.Errorf("fields[%d].description must be at most %d characters", index, MaxFieldDescRunes)
		}

		// 验证码和保密字段只进入独立抽屉，不能预填或出现在聊天摘要中。
		secret := raw.isSecret()
		if secret && (raw.Type == "select" || raw.Type == "multiselect" || raw.Type == "checkbox" || raw.Type == "date") {
			return nil, fmt.Errorf("fields[%d]: secret is only supported on text, otp, textarea, or number fields", index)
		}

		var options []string
		if raw.Type == "select" || raw.Type == "multiselect" {
			if len(raw.Options) < 2 || len(raw.Options) > MaxOptions {
				return nil, fmt.Errorf("fields[%d].options must contain between 2 and %d items", index, MaxOptions)
			}
			seenOpts := make(map[string]struct{}, len(raw.Options))
			options = make([]string, 0, len(raw.Options))
			for optIdx, rawOpt := range raw.Options {
				opt := strings.TrimSpace(rawOpt)
				if opt == "" || utf8.RuneCountInString(opt) > MaxOptionRunes {
					return nil, fmt.Errorf("fields[%d].options[%d] must be non-empty and at most %d characters", index, optIdx, MaxOptionRunes)
				}
				if _, dup := seenOpts[opt]; dup {
					return nil, fmt.Errorf("fields[%d].options contains duplicate option %q", index, opt)
				}
				seenOpts[opt] = struct{}{}
				options = append(options, opt)
			}
		} else if len(raw.Options) > 0 {
			return nil, fmt.Errorf("fields[%d].options is only allowed for select or multiselect fields", index)
		}

		defaultValue, err := normalizeDefaultValue(raw.Type, secret, options, raw.DefaultValue)
		if err != nil {
			return nil, fmt.Errorf("fields[%d].default_value: %w", index, err)
		}

		// 限选数和日期边界既约束模型预填值，也约束后续用户提交。
		if raw.MaxSelected != 0 {
			selected, _ := defaultValue.([]string)
			if raw.Type != "multiselect" || raw.MaxSelected < 1 || raw.MaxSelected > len(options) || len(selected) > raw.MaxSelected {
				return nil, fmt.Errorf("fields[%d].max_selected is invalid", index)
			}
		}
		unit := strings.TrimSpace(raw.Unit)
		if unit != "" && (raw.Type != "number" || utf8.RuneCountInString(unit) > 12) {
			return nil, fmt.Errorf("fields[%d].unit is invalid", index)
		}
		if raw.MinDate != "" || raw.MaxDate != "" {
			for _, bound := range []string{raw.MinDate, raw.MaxDate} {
				if bound != "" {
					if _, err := time.Parse(time.DateOnly, bound); err != nil {
						return nil, fmt.Errorf("fields[%d] date boundary: %w", index, err)
					}
				}
			}
			date, _ := defaultValue.(string)
			if raw.Type != "date" || (raw.MaxDate != "" && raw.MinDate > raw.MaxDate) || !raw.inDateRange(date) {
				return nil, fmt.Errorf("fields[%d] date range is invalid", index)
			}
		}

		normalized = append(normalized, Field{
			Name:         name,
			Label:        label,
			Type:         raw.Type,
			Required:     raw.Required,
			Secret:       secret,
			Placeholder:  placeholder,
			Description:  description,
			Options:      options,
			DefaultValue: defaultValue,
			MaxSelected:  raw.MaxSelected,
			Unit:         unit,
			MinDate:      raw.MinDate,
			MaxDate:      raw.MaxDate,
		})
	}
	return normalized, nil
}

// inDateRange 两端都包含在可选范围内。已验证的 YYYY-MM-DD 可以直接按字典序比较。
func (f Field) inDateRange(date string) bool {
	return date == "" || (date >= f.MinDate && (f.MaxDate == "" || date <= f.MaxDate))
}

// normalizeDefaultValue 校验字段预填默认值：保密字段禁止预填，其余类型按控件契约归一化。
func normalizeDefaultValue(fieldType string, secret bool, options []string, raw any) (any, error) {
	if raw == nil {
		return nil, nil
	}
	if secret {
		return nil, errors.New("default_value is not allowed on secret fields")
	}
	switch fieldType {
	case "checkbox":
		val, ok := raw.(bool)
		if !ok {
			return nil, errors.New("must be a boolean for checkbox")
		}
		return val, nil
	case "multiselect":
		items, ok := toStringSlice(raw)
		if !ok {
			return nil, errors.New("must be an array of option strings for multiselect")
		}
		cleaned := make([]string, 0, len(items))
		for _, item := range items {
			if !slices.Contains(options, item) {
				return nil, fmt.Errorf("option %q is not in options", item)
			}
			if !slices.Contains(cleaned, item) {
				cleaned = append(cleaned, item)
			}
		}
		return cleaned, nil
	case "select":
		val, ok := raw.(string)
		if !ok {
			return nil, errors.New("must be a string for select")
		}
		val = strings.TrimSpace(val)
		if val == "" {
			return nil, nil
		}
		if !slices.Contains(options, val) {
			return nil, fmt.Errorf("option %q is not in options", val)
		}
		return val, nil
	case "number":
		str, ok := parseNumberString(raw)
		if !ok {
			return nil, errors.New("must be a valid number")
		}
		return str, nil
	case "date":
		val, ok := raw.(string)
		if !ok {
			return nil, errors.New("must be a YYYY-MM-DD date string")
		}
		val = strings.TrimSpace(val)
		if val == "" {
			return nil, nil
		}
		if _, err := time.Parse("2006-01-02", val); err != nil {
			return nil, errors.New("must be a valid YYYY-MM-DD date")
		}
		return val, nil
	default:
		val, ok := raw.(string)
		if !ok {
			return nil, errors.New("must be a string")
		}
		limit := MaxShortValueRunes
		if fieldType == "textarea" {
			limit = MaxTextareaRunes
		}
		if utf8.RuneCountInString(val) > limit {
			return nil, fmt.Errorf("must be at most %d characters", limit)
		}
		return val, nil
	}
}

// ValidateSubmission 对用户提交的表单值做权威类型、必填与选项校验，并返回归一化结果与保密字段名清单。
func ValidateSubmission(fields []Field, rawValues map[string]any) (map[string]any, []string, error) {
	cleaned := make(map[string]any, len(fields))
	secretFields := []string{}

	for _, field := range fields {
		if field.isSecret() {
			secretFields = append(secretFields, field.Name)
		}
		raw := rawValues[field.Name]
		switch field.Type {
		case "checkbox":
			checked := false
			if raw != nil {
				val, ok := raw.(bool)
				if !ok {
					return nil, nil, fmt.Errorf("「%s」格式无效", field.Label)
				}
				checked = val
			}
			if field.Required && !checked {
				return nil, nil, fmt.Errorf("请勾选「%s」", field.Label)
			}
			cleaned[field.Name] = checked

		case "multiselect":
			var selected []string
			if raw != nil {
				items, ok := toStringSlice(raw)
				if !ok {
					return nil, nil, fmt.Errorf("「%s」格式无效", field.Label)
				}
				for _, item := range items {
					if !slices.Contains(field.Options, item) {
						return nil, nil, fmt.Errorf("「%s」包含无效选项", field.Label)
					}
					if !slices.Contains(selected, item) {
						selected = append(selected, item)
					}
				}
			}
			if selected == nil {
				selected = []string{}
			}
			if field.Required && len(selected) == 0 {
				return nil, nil, fmt.Errorf("请至少选择一项「%s」", field.Label)
			}
			if field.MaxSelected > 0 && len(selected) > field.MaxSelected {
				return nil, nil, fmt.Errorf("「%s」最多选 %d 项", field.Label, field.MaxSelected)
			}
			cleaned[field.Name] = selected

		case "select":
			var value string
			if raw != nil {
				str, ok := raw.(string)
				if !ok {
					return nil, nil, fmt.Errorf("「%s」格式无效", field.Label)
				}
				value = strings.TrimSpace(str)
			}
			if value == "" {
				if field.Required {
					return nil, nil, fmt.Errorf("请选择「%s」", field.Label)
				}
				cleaned[field.Name] = ""
				continue
			}
			if !slices.Contains(field.Options, value) {
				return nil, nil, fmt.Errorf("「%s」包含无效选项", field.Label)
			}
			cleaned[field.Name] = value

		case "number":
			if raw == nil {
				if field.Required {
					return nil, nil, fmt.Errorf("请填写「%s」", field.Label)
				}
				cleaned[field.Name] = ""
				continue
			}
			str, ok := parseNumberString(raw)
			if !ok {
				return nil, nil, fmt.Errorf("「%s」必须是有效数字", field.Label)
			}
			if str == "" && field.Required {
				return nil, nil, fmt.Errorf("请填写「%s」", field.Label)
			}
			cleaned[field.Name] = str

		case "date":
			var value string
			if raw != nil {
				str, ok := raw.(string)
				if !ok {
					return nil, nil, fmt.Errorf("「%s」格式无效", field.Label)
				}
				value = strings.TrimSpace(str)
			}
			if value == "" {
				if field.Required {
					return nil, nil, fmt.Errorf("请选择「%s」", field.Label)
				}
				cleaned[field.Name] = ""
				continue
			}
			if _, err := time.Parse("2006-01-02", value); err != nil {
				return nil, nil, fmt.Errorf("「%s」日期格式无效", field.Label)
			}
			if !field.inDateRange(value) {
				return nil, nil, fmt.Errorf("「%s」超出可选日期范围", field.Label)
			}
			cleaned[field.Name] = value

		case "password":
			var value string
			if raw != nil {
				str, ok := raw.(string)
				if !ok {
					return nil, nil, fmt.Errorf("「%s」格式无效", field.Label)
				}
				value = str
			}
			if value == "" {
				if field.Required {
					return nil, nil, fmt.Errorf("请填写「%s」", field.Label)
				}
				cleaned[field.Name] = ""
				continue
			}
			if len(value) > MaxPasswordBytes {
				return nil, nil, fmt.Errorf("「%s」长度超出限制", field.Label)
			}
			cleaned[field.Name] = value

		default:
			var value string
			if raw != nil {
				str, ok := raw.(string)
				if !ok {
					return nil, nil, fmt.Errorf("「%s」格式无效", field.Label)
				}
				value = strings.TrimSpace(str)
			}
			if value == "" {
				if field.Required {
					return nil, nil, fmt.Errorf("请填写「%s」", field.Label)
				}
				cleaned[field.Name] = ""
				continue
			}
			limit := MaxShortValueRunes
			if field.Type == "textarea" {
				limit = MaxTextareaRunes
			}
			if utf8.RuneCountInString(value) > limit {
				return nil, nil, fmt.Errorf("「%s」不能超过 %d 个字符", field.Label, limit)
			}
			cleaned[field.Name] = value
		}
	}
	return cleaned, secretFields, nil
}

// FormatUserSummary 生成聊天界面、历史搜索与公开分享共用的精简用户气泡文本，保密字段统一脱敏为 ••••••。
func FormatUserSummary(component, title, submitLabel string, fields []Field, values map[string]any) string {
	// 单个回答在对话中读起来应当像用户自己说的话，不附加字段名和表单回执。
	switch component {
	case "Question", "Choice", "QuickReply":
		return values["answer"].(string)
	case "MultiChoice":
		return strings.Join(values["answer"].([]string), "、")
	case "Confirm":
		return submitLabel
	}
	lines := make([]string, 0, len(fields)+1)
	lines = append(lines, fmt.Sprintf("已提交表单「%s」", title))
	for _, field := range fields {
		raw, exists := values[field.Name]
		if !exists || raw == nil {
			continue
		}
		switch field.Type {
		case "checkbox":
			checked, _ := raw.(bool)
			if checked {
				lines = append(lines, fmt.Sprintf("%s：是", field.Label))
			} else {
				lines = append(lines, fmt.Sprintf("%s：否", field.Label))
			}
		case "multiselect":
			items, _ := raw.([]string)
			if len(items) == 0 {
				continue
			}
			lines = append(lines, fmt.Sprintf("%s：%s", field.Label, strings.Join(items, "、")))
		default:
			str, _ := raw.(string)
			if str == "" {
				continue
			}
			if field.isSecret() {
				lines = append(lines, fmt.Sprintf("%s：••••••", field.Label))
			} else {
				lines = append(lines, fmt.Sprintf("%s：%s%s", field.Label, str, field.Unit))
			}
		}
	}
	return strings.Join(lines, "\n")
}

// toStringSlice 兼容 JSON 解码产生的 []any 与 Go 原生 []string。
func toStringSlice(raw any) ([]string, bool) {
	switch list := raw.(type) {
	case []string:
		out := make([]string, len(list))
		for i, item := range list {
			out[i] = strings.TrimSpace(item)
		}
		return out, true
	case []any:
		out := make([]string, len(list))
		for i, item := range list {
			str, ok := item.(string)
			if !ok {
				return nil, false
			}
			out[i] = strings.TrimSpace(str)
		}
		return out, true
	default:
		return nil, false
	}
}

// parseNumberString 解析 JSON 数字或数字字符串，拒绝 NaN/Inf 及超长文本；空字符串代表选填留空。
func parseNumberString(raw any) (string, bool) {
	switch value := raw.(type) {
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return "", false
		}
		return strconv.FormatFloat(value, 'f', -1, 64), true
	case string:
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return "", true
		}
		if len(trimmed) > 64 {
			return "", false
		}
		parsed, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return "", false
		}
		return trimmed, true
	default:
		return "", false
	}
}
