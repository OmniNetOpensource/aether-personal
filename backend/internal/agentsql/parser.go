// 本文件实现受限单视图 SELECT 子集的纯 Go 词法分析、递归下降语法解析与参数化重建器，确保发往 PostgreSQL 的 SQL 完全由白名单关键字、视图、列与参数占位符组成。

package agentsql

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// MaxRawSQLBytes 限制单次提交的原始 SQL 长度，防止超大载荷消耗解析开销。
	MaxRawSQLBytes = 8192
	// MaxQueryRows 限制单次查询返回的最大行数；未显式写 LIMIT 时多取 1 行用于识别截断。
	MaxQueryRows     = 100
	maxQueryOffset   = 10000
	maxSelectItems   = 20
	maxWhereParams   = 64
	maxInListItems   = 50
	maxExprDepth     = 16
	maxIdentifierLen = 64
)

// CompiledQuery 是重建后的安全参数化 SQL 及其执行元信息。
type CompiledQuery struct {
	ViewName         string
	Columns          []string
	SQL              string
	Args             []any
	Limit            int
	HasExplicitLimit bool
}

// tokenKind 标识 SQL 词法单元类型。
type tokenKind int

const (
	tokEOF tokenKind = iota
	tokIdent
	tokString
	tokNumber
	tokComma
	tokLParen
	tokRParen
	tokStar
	tokSemicolon
	tokOp
)

type token struct {
	kind tokenKind
	text string
}

// tokenize 将受限 SELECT 语句切分为词法流，显式拒绝注释、美元引号与非法字符以阻断解析歧义。
func tokenize(input string) ([]token, error) {
	if len(input) > MaxRawSQLBytes {
		return nil, fmt.Errorf("%w: SQL exceeds %d bytes", ErrInvalidQuery, MaxRawSQLBytes)
	}
	var tokens []token
	i := 0
	n := len(input)
	for i < n {
		ch := input[i]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			i++
			continue
		}
		if ch == '-' && i+1 < n && input[i+1] == '-' {
			return nil, fmt.Errorf("%w: SQL comments are not allowed", ErrInvalidQuery)
		}
		if ch == '/' && i+1 < n && input[i+1] == '*' {
			return nil, fmt.Errorf("%w: SQL comments are not allowed", ErrInvalidQuery)
		}
		switch ch {
		case ',':
			tokens = append(tokens, token{kind: tokComma, text: ","})
			i++
			continue
		case '(':
			tokens = append(tokens, token{kind: tokLParen, text: "("})
			i++
			continue
		case ')':
			tokens = append(tokens, token{kind: tokRParen, text: ")"})
			i++
			continue
		case '*':
			tokens = append(tokens, token{kind: tokStar, text: "*"})
			i++
			continue
		case ';':
			tokens = append(tokens, token{kind: tokSemicolon, text: ";"})
			i++
			continue
		case '=', '!', '<', '>':
			if i+1 < n {
				pair := input[i : i+2]
				if pair == "!=" || pair == "<>" || pair == "<=" || pair == ">=" {
					tokens = append(tokens, token{kind: tokOp, text: pair})
					i += 2
					continue
				}
			}
			if ch == '!' {
				return nil, fmt.Errorf("%w: unexpected character '!'", ErrInvalidQuery)
			}
			tokens = append(tokens, token{kind: tokOp, text: string(ch)})
			i++
			continue
		case '\'':
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				if input[i] == '\'' {
					if i+1 < n && input[i+1] == '\'' {
						sb.WriteByte('\'')
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				sb.WriteByte(input[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("%w: unterminated string literal", ErrInvalidQuery)
			}
			tokens = append(tokens, token{kind: tokString, text: sb.String()})
			continue
		}

		// 有符号或无符号整数（如 LIMIT 10、sequence >= -5）。
		if (ch >= '0' && ch <= '9') || (ch == '-' && i+1 < n && input[i+1] >= '0' && input[i+1] <= '9') {
			start := i
			if ch == '-' {
				i++
			}
			for i < n && input[i] >= '0' && input[i] <= '9' {
				i++
			}
			if i < n && input[i] == '.' {
				return nil, fmt.Errorf("%w: decimal literals are not supported", ErrInvalidQuery)
			}
			tokens = append(tokens, token{kind: tokNumber, text: input[start:i]})
			continue
		}

		// ASCII 标识符与关键字，拦截 E'...' 转义串与非 ASCII 混淆字符。
		if isIdentStart(ch) {
			start := i
			i++
			for i < n && isIdentPart(input[i]) {
				i++
			}
			word := input[start:i]
			if i < n && input[i] == '\'' {
				return nil, fmt.Errorf("%w: typed or escaped string literals are not allowed", ErrInvalidQuery)
			}
			if len(word) > maxIdentifierLen {
				return nil, fmt.Errorf("%w: identifier too long", ErrInvalidQuery)
			}
			tokens = append(tokens, token{kind: tokIdent, text: word})
			continue
		}

		return nil, fmt.Errorf("%w: unsupported character %q", ErrInvalidQuery, ch)
	}
	tokens = append(tokens, token{kind: tokEOF})
	return tokens, nil
}

func isIdentStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_'
}

func isIdentPart(ch byte) bool {
	return isIdentStart(ch) || (ch >= '0' && ch <= '9')
}

// reservedKeywords 阻止将 SQL 保留字用作列别名。
var reservedKeywords = map[string]struct{}{
	"select": {}, "from": {}, "where": {}, "group": {}, "by": {}, "order": {},
	"limit": {}, "offset": {}, "and": {}, "or": {}, "not": {}, "in": {},
	"is": {}, "null": {}, "like": {}, "ilike": {}, "as": {}, "asc": {},
	"desc": {}, "join": {}, "union": {}, "having": {}, "distinct": {},
	"true": {}, "false": {}, "for": {}, "with": {},
}

type selectItem struct {
	isStar  bool
	aggFunc string // "", "COUNT", "MIN", "MAX"
	aggStar bool
	colName string
	alias   string
}

type orderItem struct {
	target string
	desc   bool
}

type parser struct {
	tokens []token
	pos    int
	view   ViewSpec
	args   []any
}

func (p *parser) cur() token {
	return p.tokens[p.pos]
}

func (p *parser) advance() token {
	t := p.tokens[p.pos]
	if p.pos < len(p.tokens)-1 {
		p.pos++
	}
	return t
}

func (p *parser) matchKeyword(kw string) bool {
	if p.cur().kind == tokIdent && strings.EqualFold(p.cur().text, kw) {
		p.advance()
		return true
	}
	return false
}

func (p *parser) expectKeyword(kw string) error {
	if !p.matchKeyword(kw) {
		return fmt.Errorf("%w: expected %s", ErrInvalidQuery, kw)
	}
	return nil
}

// Compile 解析受限单视图 SELECT 并重建参数化 SQL；不合法的语法、视图、列或表达式全部在触库前拒绝。
func Compile(rawSQL string, hasArchivedHistory bool) (CompiledQuery, error) {
	trimmed := strings.TrimSpace(rawSQL)
	if trimmed == "" {
		return CompiledQuery{}, fmt.Errorf("%w: empty SQL query", ErrInvalidQuery)
	}
	tokens, err := tokenize(trimmed)
	if err != nil {
		return CompiledQuery{}, err
	}
	p := &parser{tokens: tokens}
	if err := p.expectKeyword("SELECT"); err != nil {
		return CompiledQuery{}, fmt.Errorf("%w: only single SELECT statements are allowed", ErrInvalidQuery)
	}

	rawSelect, err := p.parseSelectList()
	if err != nil {
		return CompiledQuery{}, err
	}
	if err := p.expectKeyword("FROM"); err != nil {
		return CompiledQuery{}, err
	}
	if p.cur().kind != tokIdent {
		return CompiledQuery{}, fmt.Errorf("%w: expected authorized view name after FROM", ErrInvalidQuery)
	}
	viewName := strings.ToLower(p.advance().text)
	view, err := DescribeView(viewName, hasArchivedHistory)
	if err != nil {
		return CompiledQuery{}, err
	}
	p.view = view

	// 解析可选 WHERE / GROUP BY / ORDER BY / LIMIT / OFFSET，并禁止任何尾部多余语句或锁子句。
	var whereSQL string
	if p.matchKeyword("WHERE") {
		whereSQL, err = p.parseOrExpr(0)
		if err != nil {
			return CompiledQuery{}, err
		}
	}

	var groupCols []string
	if p.matchKeyword("GROUP") {
		if err := p.expectKeyword("BY"); err != nil {
			return CompiledQuery{}, err
		}
		groupCols, err = p.parseGroupBy()
		if err != nil {
			return CompiledQuery{}, err
		}
	}

	var orderItems []orderItem
	if p.matchKeyword("ORDER") {
		if err := p.expectKeyword("BY"); err != nil {
			return CompiledQuery{}, err
		}
		orderItems, err = p.parseOrderBy()
		if err != nil {
			return CompiledQuery{}, err
		}
	}

	limit := MaxQueryRows
	hasExplicitLimit := false
	if p.matchKeyword("LIMIT") {
		val, err := p.parseNonNegativeInt("LIMIT")
		if err != nil {
			return CompiledQuery{}, err
		}
		if val < 1 || val > MaxQueryRows {
			return CompiledQuery{}, fmt.Errorf("%w: LIMIT must be between 1 and %d", ErrInvalidQuery, MaxQueryRows)
		}
		limit = val
		hasExplicitLimit = true
	}

	offset := 0
	if p.matchKeyword("OFFSET") {
		val, err := p.parseNonNegativeInt("OFFSET")
		if err != nil {
			return CompiledQuery{}, err
		}
		if val > maxQueryOffset {
			return CompiledQuery{}, fmt.Errorf("%w: OFFSET cannot exceed %d", ErrInvalidQuery, maxQueryOffset)
		}
		offset = val
	}

	if p.cur().kind == tokSemicolon {
		p.advance()
	}
	if p.cur().kind != tokEOF {
		return CompiledQuery{}, fmt.Errorf("%w: unexpected token %q; only single-view SELECT without JOIN/subquery/locks is allowed", ErrInvalidQuery, p.cur().text)
	}

	// 核对 SELECT 列与聚合语义，展开 SELECT * 并校验 GROUP BY / ORDER BY 引用合法性。
	selectExprs, outCols, sortableAliases, hasGrouping, groupSet, err := resolveSelectItems(view, rawSelect, groupCols)
	if err != nil {
		return CompiledQuery{}, err
	}
	orderSQL, err := resolveOrderBy(view, orderItems, hasGrouping, groupSet, sortableAliases)
	if err != nil {
		return CompiledQuery{}, err
	}

	// 逐段使用白名单标识重建最终 SQL；未显式写 LIMIT 时多取 1 行以检测是否超出上限。
	fetchLimit := limit
	if !hasExplicitLimit {
		fetchLimit = MaxQueryRows + 1
	}

	var sqlBuf strings.Builder
	sqlBuf.WriteString("SELECT ")
	sqlBuf.WriteString(strings.Join(selectExprs, ", "))
	sqlBuf.WriteString(" FROM ")
	sqlBuf.WriteString(view.SQLView)
	if whereSQL != "" {
		sqlBuf.WriteString(" WHERE ")
		sqlBuf.WriteString(whereSQL)
	}
	if len(groupCols) > 0 {
		sqlBuf.WriteString(" GROUP BY ")
		sqlBuf.WriteString(strings.Join(groupCols, ", "))
	}
	if orderSQL != "" {
		sqlBuf.WriteString(" ORDER BY ")
		sqlBuf.WriteString(orderSQL)
	}
	sqlBuf.WriteString(" LIMIT ")
	sqlBuf.WriteString(strconv.Itoa(fetchLimit))
	if offset > 0 {
		sqlBuf.WriteString(" OFFSET ")
		sqlBuf.WriteString(strconv.Itoa(offset))
	}

	return CompiledQuery{
		ViewName:         view.Name,
		Columns:          outCols,
		SQL:              sqlBuf.String(),
		Args:             p.args,
		Limit:            limit,
		HasExplicitLimit: hasExplicitLimit,
	}, nil
}

// parseSelectList 解析 SELECT 后的列或白名单聚合列表。
func (p *parser) parseSelectList() ([]selectItem, error) {
	if p.cur().kind == tokStar {
		p.advance()
		return []selectItem{{isStar: true}}, nil
	}
	var items []selectItem
	for {
		if len(items) >= maxSelectItems {
			return nil, fmt.Errorf("%w: too many SELECT items (max %d)", ErrInvalidQuery, maxSelectItems)
		}
		if p.cur().kind != tokIdent {
			return nil, fmt.Errorf("%w: expected column name or aggregate function in SELECT", ErrInvalidQuery)
		}
		name := p.advance().text
		var item selectItem
		if p.cur().kind == tokLParen {
			fn := strings.ToUpper(name)
			if fn != "COUNT" && fn != "MIN" && fn != "MAX" {
				return nil, fmt.Errorf("%w: function %q is not allowed; only COUNT, MIN, MAX are supported", ErrInvalidQuery, name)
			}
			p.advance() // '('
			item.aggFunc = fn
			if p.cur().kind == tokStar {
				if fn != "COUNT" {
					return nil, fmt.Errorf("%w: %s(*) is not allowed", ErrInvalidQuery, fn)
				}
				p.advance()
				item.aggStar = true
			} else if p.cur().kind == tokIdent {
				item.colName = strings.ToLower(p.advance().text)
			} else {
				return nil, fmt.Errorf("%w: expected column name inside %s(...)", ErrInvalidQuery, fn)
			}
			if p.cur().kind != tokRParen {
				return nil, fmt.Errorf("%w: expected ')' after %s argument", ErrInvalidQuery, fn)
			}
			p.advance()
		} else {
			item.colName = strings.ToLower(name)
		}

		if p.matchKeyword("AS") {
			if p.cur().kind != tokIdent {
				return nil, fmt.Errorf("%w: expected alias identifier after AS", ErrInvalidQuery)
			}
			alias := strings.ToLower(p.advance().text)
			if _, reserved := reservedKeywords[alias]; reserved {
				return nil, fmt.Errorf("%w: alias %q is a reserved keyword", ErrInvalidQuery, alias)
			}
			item.alias = alias
		}
		items = append(items, item)
		if p.cur().kind != tokComma {
			break
		}
		p.advance()
	}
	return items, nil
}

// parseOrExpr 按标准优先级（OR < AND < NOT < 括号/谓词）解析 WHERE 布尔表达式。
func (p *parser) parseOrExpr(depth int) (string, error) {
	if depth > maxExprDepth {
		return "", fmt.Errorf("%w: WHERE expression nesting too deep", ErrInvalidQuery)
	}
	left, err := p.parseAndExpr(depth + 1)
	if err != nil {
		return "", err
	}
	parts := []string{left}
	for p.matchKeyword("OR") {
		right, err := p.parseAndExpr(depth + 1)
		if err != nil {
			return "", err
		}
		parts = append(parts, right)
	}
	if len(parts) == 1 {
		return left, nil
	}
	return "(" + strings.Join(parts, " OR ") + ")", nil
}

func (p *parser) parseAndExpr(depth int) (string, error) {
	if depth > maxExprDepth {
		return "", fmt.Errorf("%w: WHERE expression nesting too deep", ErrInvalidQuery)
	}
	left, err := p.parseUnaryExpr(depth + 1)
	if err != nil {
		return "", err
	}
	parts := []string{left}
	for p.matchKeyword("AND") {
		right, err := p.parseUnaryExpr(depth + 1)
		if err != nil {
			return "", err
		}
		parts = append(parts, right)
	}
	if len(parts) == 1 {
		return left, nil
	}
	return "(" + strings.Join(parts, " AND ") + ")", nil
}

func (p *parser) parseUnaryExpr(depth int) (string, error) {
	if depth > maxExprDepth {
		return "", fmt.Errorf("%w: WHERE expression nesting too deep", ErrInvalidQuery)
	}
	if p.matchKeyword("NOT") {
		inner, err := p.parseUnaryExpr(depth + 1)
		if err != nil {
			return "", err
		}
		return "(NOT " + inner + ")", nil
	}
	if p.cur().kind == tokLParen {
		p.advance()
		inner, err := p.parseOrExpr(depth + 1)
		if err != nil {
			return "", err
		}
		if p.cur().kind != tokRParen {
			return "", fmt.Errorf("%w: expected ')' in WHERE expression", ErrInvalidQuery)
		}
		p.advance()
		return "(" + inner + ")", nil
	}
	return p.parsePredicate()
}

// parsePredicate 解析单列过滤条件并将右侧字面量全部转为带类型的参数占位符。
func (p *parser) parsePredicate() (string, error) {
	if p.cur().kind != tokIdent {
		return "", fmt.Errorf("%w: expected column name in WHERE predicate", ErrInvalidQuery)
	}
	colName := strings.ToLower(p.advance().text)
	col, ok := p.view.findColumn(colName)
	if !ok {
		return "", fmt.Errorf("%w: unknown column %q in view %q", ErrInvalidQuery, colName, p.view.Name)
	}
	if !col.Filterable {
		return "", fmt.Errorf("%w: column %q in view %q cannot be filtered directly", ErrInvalidQuery, col.Name, p.view.Name)
	}

	// IS [NOT] NULL
	if p.matchKeyword("IS") {
		if p.matchKeyword("NOT") {
			if err := p.expectKeyword("NULL"); err != nil {
				return "", err
			}
			return col.Name + " IS NOT NULL", nil
		}
		if err := p.expectKeyword("NULL"); err != nil {
			return "", err
		}
		return col.Name + " IS NULL", nil
	}

	// [NOT] IN (...) / [NOT] LIKE / [NOT] ILIKE
	negated := p.matchKeyword("NOT")
	if p.matchKeyword("IN") {
		if p.cur().kind != tokLParen {
			return "", fmt.Errorf("%w: expected '(' after IN", ErrInvalidQuery)
		}
		p.advance()
		var placeholders []string
		for {
			if len(placeholders) >= maxInListItems {
				return "", fmt.Errorf("%w: IN list exceeds %d items", ErrInvalidQuery, maxInListItems)
			}
			ph, err := p.parseTypedLiteral(col)
			if err != nil {
				return "", err
			}
			placeholders = append(placeholders, ph)
			if p.cur().kind != tokComma {
				break
			}
			p.advance()
		}
		if p.cur().kind != tokRParen {
			return "", fmt.Errorf("%w: expected ')' to close IN list", ErrInvalidQuery)
		}
		p.advance()
		op := "IN"
		if negated {
			op = "NOT IN"
		}
		return fmt.Sprintf("%s %s (%s)", col.Name, op, strings.Join(placeholders, ", ")), nil
	}
	if p.matchKeyword("LIKE") {
		return p.parseLikePredicate(col, negated, "LIKE")
	}
	if p.matchKeyword("ILIKE") {
		return p.parseLikePredicate(col, negated, "ILIKE")
	}
	if negated {
		return "", fmt.Errorf("%w: expected IN, LIKE, or ILIKE after NOT", ErrInvalidQuery)
	}

	if p.cur().kind != tokOp {
		return "", fmt.Errorf("%w: expected comparison operator after column %q", ErrInvalidQuery, col.Name)
	}
	op := p.advance().text
	if op == "!=" {
		op = "<>"
	}
	if col.Type == TypeUUID && op != "=" && op != "<>" {
		return "", fmt.Errorf("%w: operator %q is not supported on uuid column %q", ErrInvalidQuery, op, col.Name)
	}
	ph, err := p.parseTypedLiteral(col)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s %s %s", col.Name, op, ph), nil
}

func (p *parser) parseLikePredicate(col ColumnSpec, negated bool, op string) (string, error) {
	if col.Type != TypeText {
		return "", fmt.Errorf("%w: %s is only allowed on text columns", ErrInvalidQuery, op)
	}
	if p.cur().kind != tokString {
		return "", fmt.Errorf("%w: expected string pattern after %s", ErrInvalidQuery, op)
	}
	ph, err := p.bindParam(p.advance().text, "text")
	if err != nil {
		return "", err
	}
	if negated {
		return fmt.Sprintf("%s NOT %s %s", col.Name, op, ph), nil
	}
	return fmt.Sprintf("%s %s %s", col.Name, op, ph), nil
}

// parseTypedLiteral 按目标列类型校验字面量并绑定为参数占位符，杜绝隐式类型混淆。
func (p *parser) parseTypedLiteral(col ColumnSpec) (string, error) {
	tok := p.cur()
	switch col.Type {
	case TypeText:
		if tok.kind != tokString {
			return "", fmt.Errorf("%w: column %q expects a single-quoted string literal", ErrInvalidQuery, col.Name)
		}
		p.advance()
		return p.bindParam(tok.text, "text")
	case TypeBigInt:
		if tok.kind != tokNumber {
			return "", fmt.Errorf("%w: column %q expects an integer literal", ErrInvalidQuery, col.Name)
		}
		p.advance()
		val, err := strconv.ParseInt(tok.text, 10, 64)
		if err != nil {
			return "", fmt.Errorf("%w: invalid integer literal %q", ErrInvalidQuery, tok.text)
		}
		return p.bindParam(val, "bigint")
	case TypeUUID:
		if tok.kind != tokString {
			return "", fmt.Errorf("%w: column %q expects a UUID string literal", ErrInvalidQuery, col.Name)
		}
		p.advance()
		parsed, err := uuid.Parse(strings.TrimSpace(tok.text))
		if err != nil {
			return "", fmt.Errorf("%w: invalid UUID literal %q", ErrInvalidQuery, tok.text)
		}
		return p.bindParam(parsed, "uuid")
	case TypeTimestamptz:
		if tok.kind != tokString {
			return "", fmt.Errorf("%w: column %q expects an RFC3339 or YYYY-MM-DD timestamp string", ErrInvalidQuery, col.Name)
		}
		p.advance()
		parsed, err := parseTimestampLiteral(tok.text)
		if err != nil {
			return "", err
		}
		return p.bindParam(parsed, "timestamptz")
	default:
		return "", fmt.Errorf("%w: column %q cannot be filtered", ErrInvalidQuery, col.Name)
	}
}

func parseTimestampLiteral(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed, nil
	}
	if parsed, err := time.Parse("2006-01-02", trimmed); err == nil {
		return parsed.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("%w: timestamp %q must be RFC3339 or YYYY-MM-DD", ErrInvalidQuery, raw)
}

func (p *parser) bindParam(value any, pgType string) (string, error) {
	if len(p.args) >= maxWhereParams {
		return "", fmt.Errorf("%w: too many filter parameters (max %d)", ErrInvalidQuery, maxWhereParams)
	}
	p.args = append(p.args, value)
	return fmt.Sprintf("$%d::%s", len(p.args), pgType), nil
}

func (p *parser) parseGroupBy() ([]string, error) {
	var cols []string
	seen := make(map[string]bool)
	for {
		if p.cur().kind != tokIdent {
			return nil, fmt.Errorf("%w: expected column name in GROUP BY", ErrInvalidQuery)
		}
		name := strings.ToLower(p.advance().text)
		col, ok := p.view.findColumn(name)
		if !ok {
			return nil, fmt.Errorf("%w: unknown column %q in GROUP BY", ErrInvalidQuery, name)
		}
		if !col.Groupable {
			return nil, fmt.Errorf("%w: column %q cannot be used in GROUP BY", ErrInvalidQuery, col.Name)
		}
		if !seen[col.Name] {
			seen[col.Name] = true
			cols = append(cols, col.Name)
		}
		if p.cur().kind != tokComma {
			break
		}
		p.advance()
	}
	return cols, nil
}

func (p *parser) parseOrderBy() ([]orderItem, error) {
	var items []orderItem
	for {
		if len(items) >= maxSelectItems {
			return nil, fmt.Errorf("%w: too many ORDER BY items (max %d)", ErrInvalidQuery, maxSelectItems)
		}
		if p.cur().kind != tokIdent {
			return nil, fmt.Errorf("%w: expected column or alias in ORDER BY", ErrInvalidQuery)
		}
		target := strings.ToLower(p.advance().text)
		desc := false
		if p.matchKeyword("DESC") {
			desc = true
		} else {
			p.matchKeyword("ASC")
		}
		items = append(items, orderItem{target: target, desc: desc})
		if p.cur().kind != tokComma {
			break
		}
		p.advance()
	}
	return items, nil
}

func (p *parser) parseNonNegativeInt(clause string) (int, error) {
	if p.cur().kind != tokNumber {
		return 0, fmt.Errorf("%w: %s expects an integer", ErrInvalidQuery, clause)
	}
	raw := p.advance().text
	val, err := strconv.Atoi(raw)
	if err != nil || val < 0 {
		return 0, fmt.Errorf("%w: %s expects a non-negative integer", ErrInvalidQuery, clause)
	}
	return val, nil
}

// resolveSelectItems 校验 SELECT 列表与 GROUP BY 一致性，返回重建后的 SQL 表达式、输出列名与可供 ORDER BY 引用的安全别名。
func resolveSelectItems(view ViewSpec, rawItems []selectItem, groupCols []string) ([]string, []string, map[string]bool, bool, map[string]bool, error) {
	if len(rawItems) == 1 && rawItems[0].isStar {
		if len(groupCols) > 0 {
			return nil, nil, nil, false, nil, fmt.Errorf("%w: SELECT * cannot be combined with GROUP BY", ErrInvalidQuery)
		}
		exprs := make([]string, 0, len(view.Columns))
		outCols := make([]string, 0, len(view.Columns))
		for _, col := range view.Columns {
			exprs = append(exprs, col.Name)
			outCols = append(outCols, col.Name)
		}
		return exprs, outCols, map[string]bool{}, false, map[string]bool{}, nil
	}

	groupSet := make(map[string]bool, len(groupCols))
	for _, col := range groupCols {
		groupSet[col] = true
	}

	hasAggregate := false
	for _, item := range rawItems {
		if item.aggFunc != "" {
			hasAggregate = true
			break
		}
	}
	hasGrouping := hasAggregate || len(groupCols) > 0

	exprs := make([]string, 0, len(rawItems))
	outCols := make([]string, 0, len(rawItems))
	seenOut := make(map[string]bool, len(rawItems))
	sortableAliases := make(map[string]bool)

	for _, item := range rawItems {
		if item.aggFunc != "" {
			var expr string
			var defaultLabel string
			if item.aggStar {
				expr = "COUNT(*)"
				defaultLabel = "count"
			} else {
				col, ok := view.findColumn(item.colName)
				if !ok {
					return nil, nil, nil, false, nil, fmt.Errorf("%w: unknown column %q in %s", ErrInvalidQuery, item.colName, item.aggFunc)
				}
				if (item.aggFunc == "MIN" || item.aggFunc == "MAX") && (!col.Sortable || col.Type == TypeUUID) {
					return nil, nil, nil, false, nil, fmt.Errorf("%w: %s(%s) is not allowed on type %s", ErrInvalidQuery, item.aggFunc, col.Name, col.Type)
				}
				expr = fmt.Sprintf("%s(%s)", item.aggFunc, col.Name)
				defaultLabel = strings.ToLower(item.aggFunc) + "_" + col.Name
			}
			label := defaultLabel
			if item.alias != "" {
				if _, collides := view.findColumn(item.alias); collides {
					return nil, nil, nil, false, nil, fmt.Errorf("%w: alias %q conflicts with view column name", ErrInvalidQuery, item.alias)
				}
				label = item.alias
			}
			if seenOut[label] {
				return nil, nil, nil, false, nil, fmt.Errorf("%w: duplicate output column %q; use AS to assign unique aliases", ErrInvalidQuery, label)
			}
			seenOut[label] = true
			sortableAliases[label] = true
			exprs = append(exprs, fmt.Sprintf("%s AS %s", expr, label))
			outCols = append(outCols, label)
			continue
		}

		col, ok := view.findColumn(item.colName)
		if !ok {
			return nil, nil, nil, false, nil, fmt.Errorf("%w: unknown column %q in view %q", ErrInvalidQuery, item.colName, view.Name)
		}
		if hasGrouping && !groupSet[col.Name] {
			return nil, nil, nil, false, nil, fmt.Errorf("%w: column %q must appear in GROUP BY when using aggregates or GROUP BY", ErrInvalidQuery, col.Name)
		}
		label := col.Name
		expr := col.Name
		if item.alias != "" {
			if item.alias != col.Name {
				if _, collides := view.findColumn(item.alias); collides {
					return nil, nil, nil, false, nil, fmt.Errorf("%w: alias %q conflicts with view column name", ErrInvalidQuery, item.alias)
				}
			}
			label = item.alias
			expr = fmt.Sprintf("%s AS %s", col.Name, label)
			if col.Sortable {
				sortableAliases[label] = true
			}
		}
		if seenOut[label] {
			return nil, nil, nil, false, nil, fmt.Errorf("%w: duplicate output column %q", ErrInvalidQuery, label)
		}
		seenOut[label] = true
		exprs = append(exprs, expr)
		outCols = append(outCols, label)
	}
	return exprs, outCols, sortableAliases, hasGrouping, groupSet, nil
}

// resolveOrderBy 仅允许按视图可排序列或 SELECT 中声明的可排序别名排序，并在聚合/分组查询中拦截未分组列。
func resolveOrderBy(view ViewSpec, items []orderItem, hasGrouping bool, groupSet, sortableAliases map[string]bool) (string, error) {
	if len(items) == 0 {
		return "", nil
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		if !sortableAliases[item.target] {
			col, ok := view.findColumn(item.target)
			if !ok {
				return "", fmt.Errorf("%w: unknown ORDER BY target %q", ErrInvalidQuery, item.target)
			}
			if !col.Sortable {
				return "", fmt.Errorf("%w: column %q cannot be used in ORDER BY", ErrInvalidQuery, col.Name)
			}
			if hasGrouping && !groupSet[col.Name] {
				return "", fmt.Errorf("%w: ORDER BY column %q must appear in GROUP BY when using aggregates or GROUP BY", ErrInvalidQuery, col.Name)
			}
		}
		dir := "ASC"
		if item.desc {
			dir = "DESC"
		}
		parts = append(parts, item.target+" "+dir)
	}
	return strings.Join(parts, ", "), nil
}
