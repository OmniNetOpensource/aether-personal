// 本文件是已登录用户的聊天实时推送通道：首帧校验会话、断点游标与初始前台态，之后通过独立读协程接收前台切换帧并借助 Redis 广播跨实例推送增量消息与思考状态。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

// helloFrame 是前端建连后发出的首帧：用令牌鉴权并携带断点游标与初始前台活跃态。
type helloFrame struct {
	Type             string `json:"type"`
	Token            string `json:"token"`
	LastChangeCursor *int64 `json:"last_change_cursor,string"`
	Active           *bool  `json:"active"`
}

// clientFrame 是握手完成后前端发送的轻量上行控制帧，目前仅用于汇报页面前台活跃态切换。
type clientFrame struct {
	Type   string `json:"type"`
	Active *bool  `json:"active"`
}

// chatConnection 保存单条 WebSocket 连接的唤醒与流式推送通道；通道均带缓冲并采用非阻塞投递，防止慢连接阻塞全局订阅协程。
type chatConnection struct {
	wake   chan struct{}
	stream chan agent.StreamEvent
	resync chan struct{}
}

// chatConnections 记录本实例每个用户的 WebSocket 连接；收到该用户的 Redis 推送广播时唤醒这些连接去查表或直接转发流式增量。
type chatConnections struct {
	mutex sync.Mutex
	conns map[uuid.UUID]map[*chatConnection]struct{}
}

// newChatConnections 创建空的连接注册表，供每条新连接登记自己的唤醒与流式通道。
func newChatConnections() *chatConnections {
	return &chatConnections{conns: map[uuid.UUID]map[*chatConnection]struct{}{}}
}

// add 为一条连接登记唤醒与流式通道并返回句柄。
func (c *chatConnections) add(userID uuid.UUID) *chatConnection {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	conn := &chatConnection{
		wake:   make(chan struct{}, 1),
		stream: make(chan agent.StreamEvent, 64),
		resync: make(chan struct{}, 1),
	}
	if c.conns[userID] == nil {
		c.conns[userID] = map[*chatConnection]struct{}{}
	}
	c.conns[userID][conn] = struct{}{}
	return conn
}

// remove 注销一条连接的通道句柄；该用户再无连接时连带删掉其条目，避免注册表只增不减。
func (c *chatConnections) remove(userID uuid.UUID, conn *chatConnection) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	delete(c.conns[userID], conn)
	if len(c.conns[userID]) == 0 {
		delete(c.conns, userID)
	}
}

// wake 唤醒某个用户的全部连接去查表推送；通道已满说明已有待处理的唤醒，非阻塞发送直接跳过即可。
func (c *chatConnections) wake(userID uuid.UUID) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	for conn := range c.conns[userID] {
		select {
		case conn.wake <- struct{}{}:
		default:
		}
	}
}

// pushStream 将一条流式事件非阻塞投递给该用户的全部连接；若某慢连接缓冲已满则触发 resync 改发快照，避免漏字或阻塞全局订阅。
func (c *chatConnections) pushStream(event agent.StreamEvent) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	for conn := range c.conns[event.UserID] {
		select {
		case conn.stream <- event:
		default:
			select {
			case conn.resync <- struct{}{}:
			default:
			}
		}
	}
}

// wakeAll 唤醒全部连接；监听（重）连成功后调用，让各连接补查未监听期间错过的消息与活跃草稿。
func (c *chatConnections) wakeAll() {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	for _, userConns := range c.conns {
		for conn := range userConns {
			select {
			case conn.wake <- struct{}{}:
			default:
			}
			select {
			case conn.resync <- struct{}{}:
			default:
			}
		}
	}
}

// listenForUserMessages 在单条 Redis Pub/Sub 连接上同时订阅聊天落库唤醒与流式文本增量频道，不占用 PostgreSQL 长连接。
func (s *server) listenForUserMessages(ctx context.Context) {
	pubsub := s.redisClient.Subscribe(ctx, agent.ChatNotifyChannel, agent.ChatStreamChannel)
	defer pubsub.Close()
	events := pubsub.ChannelWithSubscriptions()
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			switch item := event.(type) {
			case *redis.Subscription:
				if item.Kind == "subscribe" && item.Channel == agent.ChatNotifyChannel {
					s.connections.wakeAll()
				}
			case *redis.Message:
				switch item.Channel {
				case agent.ChatNotifyChannel:
					if userID, err := uuid.Parse(item.Payload); err == nil {
						s.connections.wake(userID)
					}
				case agent.ChatStreamChannel:
					var streamEvent agent.StreamEvent
					if json.Unmarshal([]byte(item.Payload), &streamEvent) == nil && streamEvent.UserID != uuid.Nil {
						s.connections.pushStream(streamEvent)
					}
				}
			}
		}
	}
}

// chatWebSocket 处理已登录用户的聊天实时推送连接：首帧 hello 认证并登记初始前台态，之后读协程维护控制帧与前台态切换，主循环响应唤醒、流式增量与心跳。
func (s *server) chatWebSocket(w http.ResponseWriter, r *http.Request) {
	// 鉴权靠 hello 中的令牌而非 Cookie，跨站页面无法冒用身份，因此不校验 Origin（Web 客户端可能部署在其他域名）。
	connection, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer connection.CloseNow()
	connection.SetReadLimit(64 << 10)
	relay := newEventRelay(connection)

	ctx := r.Context()
	// 浏览器无法给 WebSocket 握手附带 Authorization 头，也避免将令牌放在 URL 中进入访问日志，故由首帧 hello 携带。
	helloContext, cancelHello := context.WithTimeout(ctx, 5*time.Second)
	var hello helloFrame
	err = wsjson.Read(helloContext, connection, &hello)
	cancelHello()
	if err != nil || hello.Type != "hello" || (hello.LastChangeCursor != nil && *hello.LastChangeCursor < 0) {
		connection.Close(websocket.StatusPolicyViolation, "hello required")
		return
	}
	if hello.Token == "" {
		connection.Close(websocket.StatusPolicyViolation, "unauthorized")
		return
	}

	session, err := s.findSession(ctx, hello.Token)
	if errors.Is(err, pgx.ErrNoRows) {
		connection.Close(websocket.StatusPolicyViolation, "unauthorized")
		return
	}
	if err != nil {
		slog.Error("find session for websocket failed", "error", err)
		connection.Close(websocket.StatusInternalError, "internal server error")
		return
	}

	var changeCursor int64
	if hello.LastChangeCursor != nil {
		changeCursor = *hello.LastChangeCursor
	} else {
		changeCursor, err = s.queries.GetLatestChatChange(ctx, session.UserID)
		if err != nil {
			slog.Error("load chat cursor failed", "user_id", session.UserID, "error", err)
			connection.Close(websocket.StatusInternalError, "internal server error")
			return
		}
	}

	conn := s.connections.add(session.UserID)
	defer s.connections.remove(session.UserID, conn)
	connID := uuid.NewString()
	active := hello.Active == nil || *hello.Active
	if active {
		s.push.MarkActive(ctx, session.UserID, connID)
	}
	defer s.push.MarkInactive(session.UserID, connID)

	if err := relay.send(ctx, readyEvent{Type: "ready", ChangeCursor: changeCursor}); err != nil {
		return
	}
	if err := s.pushChatMessages(ctx, relay, session.UserID, &changeCursor); err != nil {
		return
	}
	if err := s.pushStreamSnapshot(ctx, relay, session.UserID); err != nil {
		return
	}

	// 独立读协程持续消费控制帧（Ping/Pong/Close）与前台切换帧，只更新原子态并做非阻塞通知，绝不阻塞 Pong 读取。
	var desiredActive atomic.Bool
	desiredActive.Store(active)
	presenceChanged := make(chan struct{}, 1)
	readCtx, cancelRead := context.WithCancel(ctx)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer cancelRead()
		for {
			var frame clientFrame
			if err := wsjson.Read(readCtx, connection, &frame); err != nil {
				return
			}
			if frame.Type != "presence" || frame.Active == nil {
				connection.Close(websocket.StatusPolicyViolation, "invalid client frame")
				return
			}
			desiredActive.Store(*frame.Active)
			select {
			case presenceChanged <- struct{}{}:
			default:
			}
		}
	}()
	defer func() {
		cancelRead()
		connection.CloseNow()
		<-readDone
	}()

	// syncPresence 仅在主循环协程内把最新前台活跃态同步到 Redis，避免读协程与心跳续期并发踩踏。
	syncPresence := func(renewActive bool) {
		nextActive := desiredActive.Load()
		if nextActive != active {
			active = nextActive
			if active {
				s.push.MarkActive(readCtx, session.UserID, connID)
			} else {
				s.push.MarkInactive(session.UserID, connID)
			}
			return
		}
		if renewActive && active {
			s.push.MarkActive(readCtx, session.UserID, connID)
		}
	}

	heartbeat := time.NewTicker(30 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-readCtx.Done():
			return
		case <-s.wsCtx.Done():
			connection.Close(websocket.StatusGoingAway, "server shutting down")
			return
		case <-presenceChanged:
			syncPresence(false)
		case <-conn.wake:
			if err := s.pushChatMessages(readCtx, relay, session.UserID, &changeCursor); err != nil {
				return
			}
		case streamEvent := <-conn.stream:
			if err := s.pushStreamEvent(readCtx, relay, streamEvent); err != nil {
				return
			}
		case <-conn.resync:
			if err := s.pushStreamSnapshot(readCtx, relay, session.UserID); err != nil {
				return
			}
		case <-heartbeat.C:
			pingContext, cancelPing := context.WithTimeout(readCtx, 10*time.Second)
			err := connection.Ping(pingContext)
			cancelPing()
			if err != nil {
				return
			}
			syncPresence(true)
			if err := s.pushChatMessages(readCtx, relay, session.UserID, &changeCursor); err != nil {
				return
			}
		}
	}
}

// pushStreamEvent 将 Redis 广播来的单条流式事件转为对应的 WebSocket 协议帧写出。
func (s *server) pushStreamEvent(ctx context.Context, relay *eventRelay, event agent.StreamEvent) error {
	switch event.Type {
	case agent.StreamEventDelta:
		return relay.send(ctx, streamDeltaEvent{
			Type:    agent.StreamEventDelta,
			ReplyID: event.ReplyID.String(),
			Seq:     event.Seq,
			Delta:   event.Delta,
		})
	case agent.StreamEventReset:
		replyID := ""
		if event.ReplyID != uuid.Nil {
			replyID = event.ReplyID.String()
		}
		return relay.send(ctx, streamResetEvent{
			Type:    agent.StreamEventReset,
			ReplyID: replyID,
		})
	default:
		return nil
	}
}

// pushStreamSnapshot 读取 Redis 中可能正在进行的流式草稿并下发整份快照，供首连、断线重连或慢连接补齐。
func (s *server) pushStreamSnapshot(ctx context.Context, relay *eventRelay, userID uuid.UUID) error {
	draft, err := agent.LoadStreamDraft(ctx, s.redisClient, userID)
	if err != nil {
		slog.Warn("load chat stream draft failed", "user_id", userID, "error", err)
		return nil
	}
	if draft == nil {
		return nil
	}
	return relay.send(ctx, streamSnapshotEvent{
		Type:    "stream_snapshot",
		ReplyID: draft.ReplyID.String(),
		Seq:     draft.Seq,
		Text:    draft.Text,
	})
}

// pushChatMessages 按变更序号补发消息，并把本次读到的游标交给连接用于重连；同一事件还附带 Main 状态，供前端一次更新列表与运行指示。
func (s *server) pushChatMessages(ctx context.Context, relay *eventRelay, userID uuid.UUID, changeCursor *int64) error {
	// 单页查询上限 100 行，循环取到不满页为止，避免积压较多时漏掉后面的消息。
	var rows []database.ListChatRowsAfterRow
	for {
		page, err := s.queries.ListChatRowsAfter(ctx, database.ListChatRowsAfterParams{UserID: userID, AfterCursor: *changeCursor})
		if err != nil {
			slog.Error("list chat rows failed", "user_id", userID, "error", err)
			return err
		}
		rows = append(rows, page...)
		if len(page) > 0 {
			*changeCursor = page[len(page)-1].ChangeCursor
		}
		if len(page) < 100 {
			break
		}
	}

	thinking, currentStatus, failed, err := s.loadMainStatus(ctx, userID)
	if err != nil {
		slog.Error("get Main activity failed", "user_id", userID, "error", err)
		return err
	}
	pendingCredential, err := s.loadPendingCredentialRequest(ctx, userID)
	if err != nil {
		slog.Error("load pending credential request failed", "user_id", userID, "error", err)
		return err
	}
	pendingForm, err := s.loadPendingFormRequest(ctx, userID)
	if err != nil {
		slog.Error("load pending form request failed", "user_id", userID, "error", err)
		return err
	}
	desktopRunning, err := s.sandbox.IsDesktopRunning(ctx, userID)
	if err != nil {
		slog.Error("load desktop running state failed", "user_id", userID, "error", err)
		return err
	}
	return relay.send(ctx, messagesEvent{
		Type: "messages", MainThinking: thinking, CurrentStatus: currentStatus, MainFailed: failed, DesktopRunning: desktopRunning, ChangeCursor: *changeCursor,
		PendingCredentialRequest: pendingCredential,
		PendingFormRequest:       pendingForm,
		chatMessages:             chatMessages{Messages: s.chatMessagesWithPreviews(ctx, rows)},
	})
}
