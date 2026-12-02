// 本文件把登录用户连接到自己的实时桌面（支持只读查看与人工接管控制），并提供显式手动启动电脑接口；认证先于云端访问。

package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	e2b "github.com/aliyun-fc/e2b-go-sdk"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"
)

const desktopControlTakenCloseCode = websocket.StatusCode(4003)

// errDesktopChanged 表示正常的生命周期切换，前端重新读取状态即可，不属于服务故障。
var errDesktopChanged = errors.New("desktop state changed")

// errDesktopControlTaken 表示同一用户在另一窗口抢占了桌面控制权，旧控制连接应优雅退回只读。
var errDesktopControlTaken = errors.New("desktop control taken by another session")

// startSandboxDesktop 仅在用户主动点击「启动电脑」时唤醒或重建沙箱，绝不由只读监控轮询自动触发。
func (s *server) startSandboxDesktop(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	startCtx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	desktop, err := s.sandbox.StartDesktop(startCtx, userID)
	if err != nil {
		slog.Error("start desktop sandbox failed", "user_id", userID, "error", err)
		http.Error(w, "desktop start failed", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]string{"state": desktop.State})
}

// sandboxDesktop 使用首帧认证与模式声明（默认 view 只读，control 接管控制），避免把登录令牌写入 URL。
func (s *server) sandboxDesktop(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	connection, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer connection.CloseNow()
	connection.SetReadLimit(8 << 10)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	if s.wsCtx != nil {
		stopWS := context.AfterFunc(s.wsCtx, cancel)
		defer stopWS()
	}
	var hello struct {
		Type  string `json:"type"`
		Token string `json:"token"`
		Mode  string `json:"mode"`
	}
	authContext, stopAuth := context.WithTimeout(ctx, 5*time.Second)
	err = wsjson.Read(authContext, connection, &hello)
	stopAuth()
	if err != nil || hello.Type != "hello" || hello.Token == "" || len(hello.Token) > 128 || (hello.Mode != "" && hello.Mode != "view" && hello.Mode != "control") {
		connection.Close(websocket.StatusPolicyViolation, "unauthorized")
		return
	}
	controlling := hello.Mode == "control"
	session, err := s.findSession(ctx, hello.Token)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Error("authenticate desktop viewer", "error", err)
		}
		connection.Close(websocket.StatusPolicyViolation, "unauthorized")
		return
	}
	// 只有最外层记录故障并显示固定错误，供应商地址和凭证不进入客户端消息。
	fail := func(err error) {
		status := websocket.CloseStatus(err)
		if ctx.Err() != nil || status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway {
			connection.Close(websocket.StatusNormalClosure, "desktop disconnected")
			return
		}
		slog.Error("desktop stream failed", "user_id", session.UserID, "error", err)
		connection.Close(websocket.StatusTryAgainLater, "desktop unavailable")
	}
	stateContext, stopState := context.WithTimeout(ctx, 10*time.Second)
	desktop, err := s.sandbox.Desktop(stateContext, session.UserID)
	stopState()
	if err != nil {
		fail(err)
		return
	}
	if desktop.State != "running" {
		if err := wsjson.Write(ctx, connection, map[string]string{"type": "state", "state": desktop.State}); err != nil {
			return
		}
		connection.Close(websocket.StatusNormalClosure, "desktop is not running")
		return
	}

	// 接管控制模式持有一把带 TTL 的 Redis 锁并立刻续期实例；连接结束时原子释锁，保证 Agent 不会被永久阻塞。
	var controlHolder string
	var lastKeepAlive time.Time
	keepAliveInterval := s.sandbox.KeepAliveInterval()
	if controlling {
		lockContext, stopLock := context.WithTimeout(ctx, 5*time.Second)
		controlHolder, err = s.sandbox.AcquireDesktopControl(lockContext, session.UserID)
		stopLock()
		if err != nil {
			fail(err)
			return
		}
		defer func() {
			releaseCtx, stopRelease := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stopRelease()
			if releaseErr := s.sandbox.ReleaseDesktopControl(releaseCtx, session.UserID, controlHolder); releaseErr != nil {
				slog.Error("release desktop control lock failed", "user_id", session.UserID, "error", releaseErr)
			}
		}()
		keepContext, stopKeep := context.WithTimeout(ctx, 10*time.Second)
		err = s.sandbox.KeepAlive(keepContext, desktop.ID)
		stopKeep()
		var missing *e2b.NotFoundError
		if errors.As(err, &missing) {
			if writeErr := wsjson.Write(ctx, connection, map[string]string{"type": "state", "state": "missing"}); writeErr != nil {
				return
			}
			connection.Close(websocket.StatusNormalClosure, "desktop is not running")
			return
		}
		if err != nil {
			fail(err)
			return
		}
		lastKeepAlive = time.Now()
	}

	// 三个并发方向共用取消上下文；任一个结束都会停止其他方向，Wait 收回所有 goroutine。
	group, streamContext := errgroup.WithContext(ctx)
	provider, err := desktop.Open(streamContext)
	if err != nil {
		fail(err)
		return
	}
	defer provider.Close()
	if err := wsjson.Write(ctx, connection, map[string]string{"type": "ready"}); err != nil {
		return
	}
	viewer := websocket.NetConn(streamContext, connection, websocket.MessageBinary)
	connection.SetReadLimit(128 << 10)
	defer viewer.Close()
	if err := errors.Join(provider.SetDeadline(time.Now().Add(10*time.Second)), viewer.SetDeadline(time.Now().Add(10*time.Second))); err != nil {
		fail(err)
		return
	}
	if err := relayDesktopHandshake(provider, viewer); err != nil {
		fail(err)
		return
	}
	if err := errors.Join(provider.SetDeadline(time.Time{}), viewer.SetDeadline(time.Time{})); err != nil {
		fail(err)
		return
	}
	group.Go(func() error { return relayDesktopRequests(provider, viewer, controlling) })
	group.Go(func() error {
		_, err := io.Copy(viewer, provider)
		if err == nil {
			return io.EOF
		}
		return err
	})
	// 会话注销、实例退出或实例 ID 更换均终止旧流；只读路径不续期实例，控制路径续期接管锁并按间隔保活实例。
	group.Go(func() error {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		tokenHash := sha256.Sum256([]byte(hello.Token))
		for {
			select {
			case <-streamContext.Done():
				return streamContext.Err()
			case <-ticker.C:
				checkContext, stopCheck := context.WithTimeout(streamContext, 8*time.Second)
				_, err := s.queries.GetActiveSession(checkContext, tokenHash[:])
				if errors.Is(err, pgx.ErrNoRows) {
					stopCheck()
					return errDesktopChanged
				}
				if err != nil {
					stopCheck()
					return err
				}
				if controlling {
					stillOwner, err := s.sandbox.RenewDesktopControl(checkContext, session.UserID, controlHolder)
					if err != nil {
						stopCheck()
						return err
					}
					if !stillOwner {
						stopCheck()
						return errDesktopControlTaken
					}
				}
				current, err := s.sandbox.Desktop(checkContext, session.UserID)
				if err != nil {
					stopCheck()
					return err
				}
				if current.State != "running" || current.ID != desktop.ID {
					stopCheck()
					return errDesktopChanged
				}
				if controlling && time.Since(lastKeepAlive) >= keepAliveInterval {
					err = s.sandbox.KeepAlive(checkContext, desktop.ID)
					stopCheck()
					var missing *e2b.NotFoundError
					if errors.As(err, &missing) {
						return errDesktopChanged
					}
					if err != nil {
						return err
					}
					lastKeepAlive = time.Now()
					continue
				}
				stopCheck()
			}
		}
	})
	err = group.Wait()
	if errors.Is(err, errDesktopControlTaken) {
		connection.Close(desktopControlTakenCloseCode, "desktop control taken")
		return
	}
	status := websocket.CloseStatus(err)
	if errors.Is(err, errDesktopChanged) || errors.Is(err, io.EOF) || ctx.Err() != nil || errors.Is(err, net.ErrClosed) || status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway {
		connection.Close(websocket.StatusNormalClosure, "desktop disconnected")
		return
	}
	fail(err)
}
