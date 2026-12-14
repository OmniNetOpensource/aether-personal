// 本文件定义沙箱只读 SQL 允许访问的逻辑视图目录（memories 与 history）及字段类型、过滤/排序/分组白名单。

package agentsql

import (
	"errors"
	"fmt"
	"strings"
)

// ColumnType 描述受限 SQL 解析器支持校验与类型化绑定的字段类型。
type ColumnType string

const (
	TypeText        ColumnType = "text"
	TypeBigInt      ColumnType = "bigint"
	TypeUUID        ColumnType = "uuid"
	TypeTimestamptz ColumnType = "timestamptz"
	TypeJSONB       ColumnType = "jsonb"
)

// 查询校验与执行阶段对外暴露的语义错误，供 HTTP 层映射为 400/429/504。
var (
	ErrInvalidQuery      = errors.New("invalid sql query")
	ErrResultTooLarge    = errors.New("query result exceeds limit")
	ErrTooManyConcurrent = errors.New("too many concurrent sql queries")
	ErrQueryTimeout      = errors.New("sql query timed out")
)

// ColumnSpec 描述逻辑视图中单个只读字段的类型、业务说明及允许参与的 SQL 子句。
type ColumnSpec struct {
	Name        string     `json:"name"`
	Type        ColumnType `json:"type"`
	Description string     `json:"description"`
	Filterable  bool       `json:"filterable"`
	Sortable    bool       `json:"sortable"`
	Groupable   bool       `json:"groupable"`
}

// ViewSpec 描述单个授权逻辑视图及其底层 PostgreSQL 隔离视图名。
type ViewSpec struct {
	Name                    string       `json:"name"`
	SQLView                 string       `json:"-"`
	Description             string       `json:"description"`
	RequiresArchivedHistory bool         `json:"-"`
	Columns                 []ColumnSpec `json:"columns"`
}

// ViewSummary 是 --tables 输出的精简视图目录项。
type ViewSummary struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// views 固定注册首批开放的两个逻辑视图，严禁暴露凭据、会话令牌、隐藏推理或平台日志。
var views = []ViewSpec{
	{
		Name:        "memories",
		SQLView:     "agent_memories",
		Description: "Read-only personal memory files under /memories maintained by offline distillation.",
		Columns: []ColumnSpec{
			{Name: "path", Type: TypeText, Description: "Virtual memory file path (e.g. /memories/memory.md).", Filterable: true, Sortable: true, Groupable: true},
			{Name: "content", Type: TypeText, Description: "Markdown body of the memory file.", Filterable: true, Sortable: true, Groupable: false},
		},
	},
	{
		Name:                    "history",
		SQLView:                 "agent_history",
		Description:             "Archived visible conversation messages at or before the latest summary boundary.",
		RequiresArchivedHistory: true,
		Columns: []ColumnSpec{
			{Name: "id", Type: TypeUUID, Description: "Message UUID.", Filterable: true, Sortable: true, Groupable: false},
			{Name: "sequence", Type: TypeBigInt, Description: "Monotonic message sequence number for ordering and context windows.", Filterable: true, Sortable: true, Groupable: false},
			{Name: "speaker", Type: TypeText, Description: "Message speaker: 'user' or 'main'.", Filterable: true, Sortable: true, Groupable: true},
			{Name: "content", Type: TypeText, Description: "Visible message text including quotes, comments, and attachment filenames. Escape % and _ in ILIKE for literal matches.", Filterable: true, Sortable: true, Groupable: false},
			{Name: "created_at", Type: TypeTimestamptz, Description: "Message creation timestamp (RFC3339).", Filterable: true, Sortable: true, Groupable: false},
			{Name: "attachments", Type: TypeJSONB, Description: "Array of attachment metadata objects {source, name, size}.", Filterable: false, Sortable: false, Groupable: false},
		},
	},
}

// findView 按小写视图名查找白名单视图定义。
func findView(name string) (ViewSpec, bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, view := range views {
		if view.Name == lower {
			return view, true
		}
	}
	return ViewSpec{}, false
}

// findColumn 在指定视图内按小写列名查找字段定义。
func (v ViewSpec) findColumn(name string) (ColumnSpec, bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, col := range v.Columns {
		if col.Name == lower {
			return col, true
		}
	}
	return ColumnSpec{}, false
}

// AvailableViews 返回当前用户已获授权的可查询逻辑视图列表；尚无归档历史时隐藏 history。
func AvailableViews(hasArchivedHistory bool) []ViewSummary {
	out := make([]ViewSummary, 0, len(views))
	for _, view := range views {
		if view.RequiresArchivedHistory && !hasArchivedHistory {
			continue
		}
		out = append(out, ViewSummary{Name: view.Name, Description: view.Description})
	}
	return out
}

// DescribeView 返回指定授权视图的字段类型与业务含义；未授权或未知视图返回 ErrInvalidQuery。
func DescribeView(name string, hasArchivedHistory bool) (ViewSpec, error) {
	view, ok := findView(name)
	if !ok {
		return ViewSpec{}, fmt.Errorf("%w: unknown view %q; run --tables to list available views", ErrInvalidQuery, strings.TrimSpace(name))
	}
	if view.RequiresArchivedHistory && !hasArchivedHistory {
		return ViewSpec{}, fmt.Errorf("%w: view %q is not available because no archived history exists yet", ErrInvalidQuery, view.Name)
	}
	return view, nil
}
