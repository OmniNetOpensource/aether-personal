// 本文件负责在降权只读事务中执行受限 SQL 查询：控制单用户并发、绑定当前用户身份并切换至 aether_agent_reader 角色、强制行数与字节上限。

package agentsql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// MaxResultBytes 限制单次 SQL 查询返回的 JSON 行数组总字节数（512 KiB）。
	MaxResultBytes        = 512 << 10
	maxConcurrentPerUser  = 2
	sqlStatementTimeoutMS = 5000
	sqlLockTimeoutMS      = 2000
	sqlRollbackTimeout    = 3 * time.Second
)

// QueryResult 保存单次只读 SQL 查询的视图名、列序、行数组与体量统计，供响应输出与脱敏审计共用。
type QueryResult struct {
	View    string           `json:"view"`
	Columns []string         `json:"columns"`
	Rows    []map[string]any `json:"rows"`
	Bytes   int              `json:"-"`
}

// Executor 持有共享数据库连接池与单用户并发配额表，确保查询不挤占正常聊天业务连接。
type Executor struct {
	pool     *pgxpool.Pool
	queries  *database.Queries
	mu       sync.Mutex
	inFlight map[uuid.UUID]int
}

// NewExecutor 创建沙箱只读 SQL 执行器。
func NewExecutor(pool *pgxpool.Pool) *Executor {
	return &Executor{
		pool:     pool,
		queries:  database.New(pool),
		inFlight: make(map[uuid.UUID]int),
	}
}

// HasArchivedHistory 查询指定用户是否已存在归档摘要，用于决定是否开放 history 视图。
func (e *Executor) HasArchivedHistory(ctx context.Context, userID uuid.UUID) (bool, error) {
	return e.queries.HasArchivedHistory(ctx, userID)
}

// acquireUserSlot 为单用户抢占一个并发查询槽位，超过上限返回 ErrTooManyConcurrent。
func (e *Executor) acquireUserSlot(userID uuid.UUID) (func(), error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inFlight[userID] >= maxConcurrentPerUser {
		return nil, ErrTooManyConcurrent
	}
	e.inFlight[userID]++
	return func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.inFlight[userID]--
		if e.inFlight[userID] <= 0 {
			delete(e.inFlight, userID)
		}
	}, nil
}

// Execute 编译受限 SELECT 并在只读降权事务内执行，严禁把超限截断结果伪装成完整结果返回。
func (e *Executor) Execute(ctx context.Context, userID uuid.UUID, rawSQL string) (QueryResult, error) {
	release, err := e.acquireUserSlot(userID)
	if err != nil {
		return QueryResult{}, err
	}
	defer release()

	hasArchived, err := e.queries.HasArchivedHistory(ctx, userID)
	if err != nil {
		return QueryResult{}, fmt.Errorf("check archived history: %w", err)
	}

	compiled, err := Compile(rawSQL, hasArchived)
	if err != nil {
		return QueryResult{}, err
	}

	tx, err := e.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return QueryResult{}, fmt.Errorf("begin readonly sql tx: %w", err)
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sqlRollbackTimeout)
		defer cancel()
		_ = tx.Rollback(rollbackCtx)
	}()

	// 事务级超时、锁等待上限与当前用户上下文全部随事务结束自动复位，不污染连接池复用。
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = '%dms'", sqlStatementTimeoutMS)); err != nil {
		return QueryResult{}, fmt.Errorf("set statement_timeout: %w", err)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL lock_timeout = '%dms'", sqlLockTimeoutMS)); err != nil {
		return QueryResult{}, fmt.Errorf("set lock_timeout: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.current_user_id', $1, true)", userID.String()); err != nil {
		return QueryResult{}, fmt.Errorf("set current_user_id: %w", err)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE aether_agent_reader"); err != nil {
		return QueryResult{}, fmt.Errorf("switch to aether_agent_reader: %w", err)
	}

	pgRows, err := tx.Query(ctx, compiled.SQL, compiled.Args...)
	if err != nil {
		return QueryResult{}, mapPGQueryError(err)
	}
	defer pgRows.Close()

	rows := make([]map[string]any, 0)
	totalBytes := 2 // "[]"
	for pgRows.Next() {
		if !compiled.HasExplicitLimit && len(rows) >= compiled.Limit {
			return QueryResult{}, fmt.Errorf("%w: matched more than %d rows; narrow your WHERE filter or add LIMIT <= %d", ErrResultTooLarge, compiled.Limit, MaxQueryRows)
		}
		values, err := pgRows.Values()
		if err != nil {
			return QueryResult{}, mapPGQueryError(err)
		}
		record := make(map[string]any, len(compiled.Columns))
		for idx, colName := range compiled.Columns {
			record[colName] = normalizePGValue(values[idx])
		}
		encodedRow, err := json.Marshal(record)
		if err != nil {
			return QueryResult{}, fmt.Errorf("encode sql row: %w", err)
		}
		if len(rows) > 0 {
			totalBytes++
		}
		totalBytes += len(encodedRow)
		if totalBytes > MaxResultBytes {
			return QueryResult{}, fmt.Errorf("%w: result exceeds %d KiB; narrow your filter, add a smaller LIMIT, or select fewer columns", ErrResultTooLarge, MaxResultBytes>>10)
		}
		rows = append(rows, record)
	}
	if err := pgRows.Err(); err != nil {
		return QueryResult{}, mapPGQueryError(err)
	}

	return QueryResult{
		View:    compiled.ViewName,
		Columns: compiled.Columns,
		Rows:    rows,
		Bytes:   totalBytes,
	}, nil
}

// normalizePGValue 将 pgx DecodeValue 返回的 [16]byte UUID 与 time.Time 规整为稳定的 JSON 字符串表示。
func normalizePGValue(v any) any {
	switch val := v.(type) {
	case [16]byte:
		return uuid.UUID(val).String()
	case time.Time:
		return val.UTC().Format(time.RFC3339Nano)
	default:
		return val
	}
}

// mapPGQueryError 将 PostgreSQL 语句超时/锁超时（SQLSTATE 57014 / 55P03）映射为 ErrQueryTimeout。
func mapPGQueryError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "57014" || pgErr.Code == "55P03") {
		return ErrQueryTimeout
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrQueryTimeout
	}
	return err
}
