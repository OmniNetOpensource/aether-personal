// 本文件负责在降权只读事务中执行受限 SQL 查询：通过进程内信号量限制每容器并发、统一超时保护、绑定当前用户身份并切换至 aether_agent_reader 角色、强制行数与完整响应字节上限。

package agentsql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// MaxResultBytes 限制单次 SQL 查询完整 JSON 响应体总字节数（512 KiB）。
	MaxResultBytes = 512 << 10
	// maxConcurrentQueries 限制单个 API 容器同时执行的沙箱 SQL 数量（双容器整站最多 4 条），防止占满单台 PostgreSQL 连接池。
	maxConcurrentQueries  = 2
	sqlStatementTimeoutMS = 5000
	sqlLockTimeoutMS      = 2000
	sqlQueryTimeout       = 6 * time.Second
	sqlRollbackTimeout    = 3 * time.Second
)

// QueryResult 保存单次只读 SQL 查询的视图名、列序、预编码行数组与完整 JSON 响应字节数，避免 HTTP 层二次序列化。
type QueryResult struct {
	View    string            `json:"view"`
	Columns []string          `json:"columns"`
	Rows    []json.RawMessage `json:"rows"`
	Bytes   int               `json:"-"`
}

// Executor 持有共享数据库连接池与容器级并发信号量，确保沙箱只读查询不挤占正常聊天连接。
type Executor struct {
	pool    *pgxpool.Pool
	queries *database.Queries
	sem     chan struct{}
}

// NewExecutor 创建沙箱只读 SQL 执行器。
func NewExecutor(pool *pgxpool.Pool) *Executor {
	return &Executor{
		pool:    pool,
		queries: database.New(pool),
		sem:     make(chan struct{}, maxConcurrentQueries),
	}
}

// HasArchivedHistory 在统一超时上下文内查询指定用户是否已存在归档摘要，用于决定是否开放 history 视图。
func (e *Executor) HasArchivedHistory(ctx context.Context, userID uuid.UUID) (bool, error) {
	queryCtx, cancel := context.WithTimeout(ctx, sqlQueryTimeout)
	defer cancel()
	hasArchived, err := e.queries.HasArchivedHistory(queryCtx, userID)
	if err != nil {
		return false, mapPGQueryError(err)
	}
	return hasArchived, nil
}

// Execute 编译受限 SELECT 并在只读降权事务内执行，严禁把超限截断结果伪装成完整结果返回。
func (e *Executor) Execute(ctx context.Context, userID uuid.UUID, rawSQL string) (res QueryResult, retErr error) {
	select {
	case e.sem <- struct{}{}:
		defer func() { <-e.sem }()
	default:
		return QueryResult{}, ErrTooManyConcurrent
	}

	queryCtx, cancel := context.WithTimeout(ctx, sqlQueryTimeout)
	defer cancel()

	hasArchived, err := e.queries.HasArchivedHistory(queryCtx, userID)
	if err != nil {
		return QueryResult{}, mapPGQueryError(fmt.Errorf("check archived history: %w", err))
	}

	compiled, err := Compile(rawSQL, hasArchived)
	if err != nil {
		return QueryResult{}, err
	}

	tx, err := e.pool.BeginTx(queryCtx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return QueryResult{}, mapPGQueryError(fmt.Errorf("begin readonly sql tx: %w", err))
	}
	defer func() {
		rollbackCtx, rollbackCancel := context.WithTimeout(context.WithoutCancel(ctx), sqlRollbackTimeout)
		defer rollbackCancel()
		if rbErr := tx.Rollback(rollbackCtx); rbErr != nil && !errors.Is(rbErr, pgx.ErrTxClosed) {
			res = QueryResult{}
			retErr = errors.Join(retErr, fmt.Errorf("rollback readonly sql tx: %w", rbErr))
		}
	}()

	// 事务级超时、锁等待上限与当前用户上下文全部随事务结束自动复位，不污染连接池复用。
	if _, err := tx.Exec(queryCtx, fmt.Sprintf("SET LOCAL statement_timeout = '%dms'", sqlStatementTimeoutMS)); err != nil {
		return QueryResult{}, mapPGQueryError(fmt.Errorf("set statement_timeout: %w", err))
	}
	if _, err := tx.Exec(queryCtx, fmt.Sprintf("SET LOCAL lock_timeout = '%dms'", sqlLockTimeoutMS)); err != nil {
		return QueryResult{}, mapPGQueryError(fmt.Errorf("set lock_timeout: %w", err))
	}
	if _, err := tx.Exec(queryCtx, "SELECT set_config('app.current_user_id', $1, true)", userID.String()); err != nil {
		return QueryResult{}, mapPGQueryError(fmt.Errorf("set current_user_id: %w", err))
	}
	if _, err := tx.Exec(queryCtx, "SET LOCAL ROLE aether_agent_reader"); err != nil {
		return QueryResult{}, mapPGQueryError(fmt.Errorf("switch to aether_agent_reader: %w", err))
	}

	pgRows, err := tx.Query(queryCtx, compiled.SQL, compiled.Args...)
	if err != nil {
		return QueryResult{}, mapPGQueryError(err)
	}
	defer pgRows.Close()

	// 先计量空响应壳字节数，逐行累加预编码 JSON 字节，使 512 KiB 上限精确覆盖完整 JSON 响应体。
	envelopeStub, err := json.Marshal(QueryResult{
		View:    compiled.ViewName,
		Columns: compiled.Columns,
		Rows:    []json.RawMessage{},
	})
	if err != nil {
		return QueryResult{}, fmt.Errorf("encode sql envelope: %w", err)
	}
	totalBytes := len(envelopeStub)

	rows := make([]json.RawMessage, 0)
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
		rows = append(rows, json.RawMessage(encodedRow))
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

// mapPGQueryError 将连接超时及本受限查询下触发的 PostgreSQL query_canceled(57014) / lock_not_available(55P03) 映射为 ErrQueryTimeout。
func mapPGQueryError(err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "57014" || pgErr.Code == "55P03") {
		return ErrQueryTimeout
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrQueryTimeout
	}
	return err
}
