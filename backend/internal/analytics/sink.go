// 本文件实现产品使用埋点的白名单校验与异步批量落库：HTTP 接口将事件非阻塞投入有界通道，后台单协程按批次或定时间隔经 PostgreSQL COPY 写入，停机时排空。

package analytics

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	queueCapacity = 512
	batchSize     = 50
	flushInterval = 2 * time.Second
	writeTimeout  = 3 * time.Second
	drainTimeout  = 3 * time.Second
)

// allowedEvents 声明服务端放行的全部产品功能埋点名称，拒绝未知事件名防止脏数据污染统计表。
var allowedEvents = map[string]struct{}{
	"app_open":                   {},
	"send_message":               {},
	"add_attachment":             {},
	"play_speech":                {},
	"copy_message":               {},
	"quote_message":              {},
	"open_shared_files":          {},
	"open_history_search":        {},
	"open_schedules":             {},
	"open_memories":              {},
	"open_skills":                {},
	"open_collector":             {},
	"open_credentials":           {},
	"open_notifications":         {},
	"open_account_settings":      {},
	"open_desktop_viewer":        {},
	"resolve_form_request":       {},
	"resolve_credential_request": {},
}

// AllowedEvent 判断事件名是否在已登记的埋点白名单中。
func AllowedEvent(name string) bool {
	_, ok := allowedEvents[name]
	return ok
}

// Event 描述单条已校验、待落库的用户行为埋点记录。
type Event struct {
	UserID     uuid.UUID
	SessionID  string
	EventName  string
	Surface    string
	Device     string
	Properties []byte
	OccurredAt time.Time
}

// Sink 持有有界事件通道与后台单消费者协程，负责异步攒批写入 analytics_events 并在停机时排空。
type Sink struct {
	databasePool *pgxpool.Pool
	events       chan Event
	stopCh       chan struct{}
	done         chan struct{}
	closeOnce    sync.Once
}

// NewSink 创建并启动埋点批写器；调用方应在 databasePool.Close 之后 defer Sink.Close 以保证停机排空期间连接池仍可用。
func NewSink(databasePool *pgxpool.Pool) *Sink {
	sink := &Sink{
		databasePool: databasePool,
		events:       make(chan Event, queueCapacity),
		stopCh:       make(chan struct{}),
		done:         make(chan struct{}),
	}
	go sink.run()
	return sink
}

// Enqueue 将一批已校验事件非阻塞投入缓冲队列；通道已满或正在停机时直接丢弃剩余事件，不阻塞业务请求。
func (s *Sink) Enqueue(items []Event) int {
	if len(items) == 0 {
		return 0
	}
	select {
	case <-s.stopCh:
		return 0
	default:
	}

	accepted := 0
	for _, item := range items {
		select {
		case <-s.stopCh:
			return accepted
		case s.events <- item:
			accepted++
		default:
			slog.Warn("analytics event queue full, dropping batch tail", "dropped", len(items)-accepted)
			return accepted
		}
	}
	return accepted
}

// Close 通知后台协程在有限时间内刷完已缓冲事件并退出；可安全重复调用。
func (s *Sink) Close() {
	s.closeOnce.Do(func() {
		close(s.stopCh)
		<-s.done
	})
}

// run 在后台单协程中攒批落库：达到批次上限或定时间隔即写库，收到停机信号后排空队列退出。
func (s *Sink) run() {
	defer close(s.done)

	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	batch := make([]Event, 0, batchSize)
	flush := func(ctx context.Context) {
		if len(batch) == 0 {
			return
		}
		s.writeBatch(ctx, batch)
		clear(batch)
		batch = batch[:0]
	}

	for {
		select {
		case item := <-s.events:
			batch = append(batch, item)
			if len(batch) >= batchSize {
				ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
				flush(ctx)
				cancel()
			}
		case <-ticker.C:
			if len(batch) > 0 {
				ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
				flush(ctx)
				cancel()
			}
		case <-s.stopCh:
			drainCtx, cancel := context.WithTimeout(context.Background(), drainTimeout)
			defer cancel()
			for {
				select {
				case item := <-s.events:
					batch = append(batch, item)
					if len(batch) >= batchSize {
						flush(drainCtx)
					}
				default:
					flush(drainCtx)
					return
				}
			}
		}
	}
}

// writeBatch 使用 PostgreSQL COPY 协议一次性写入整批埋点记录，减少单行 INSERT 的往返开销。
func (s *Sink) writeBatch(ctx context.Context, batch []Event) {
	columns := []string{
		"user_id",
		"session_id",
		"event_name",
		"surface",
		"device",
		"properties",
		"occurred_at",
	}
	_, err := s.databasePool.CopyFrom(
		ctx,
		pgx.Identifier{"analytics_events"},
		columns,
		pgx.CopyFromSlice(len(batch), func(i int) ([]any, error) {
			item := batch[i]
			props := item.Properties
			if len(props) == 0 {
				props = []byte("{}")
			}
			return []any{
				item.UserID,
				item.SessionID,
				item.EventName,
				item.Surface,
				item.Device,
				props,
				item.OccurredAt,
			}, nil
		}),
	)
	if err != nil {
		slog.Error("flush analytics events failed", "count", len(batch), "error", err)
	}
}
