// 本文件把登录用户连接到由 Agent 启动的只读实时桌面；认证先于云端访问，不提供用户主动开机或接管控制。

package httpapi

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"
)

// errDesktopChanged 表示正常的生命周期切换，前端重新读取状态即可，不属于服务故障。
var errDesktopChanged = errors.New("desktop state changed")

// isNormalDesktopClose 判定浏览器主动关闭桌面流时的常见关闭码（含无参 close 发出的 1005），避免正常收起预览触发错误日志。
func isNormalDesktopClose(status websocket.StatusCode) bool {
	return status == websocket.StatusNormalClosure ||
		status == websocket.StatusGoingAway ||
		status == websocket.StatusNoStatusRcvd
}

// sandboxDesktop 使用首帧认证建立只读桌面视频流，避免把登录令牌写入 URL。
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
	if err != nil || hello.Type != "hello" || hello.Token == "" || len(hello.Token) > 128 || (hello.Mode != "" && hello.Mode != "view") {
		connection.Close(websocket.StatusPolicyViolation, "unauthorized")
		return
	}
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
		if ctx.Err() != nil || isNormalDesktopClose(status) {
			connection.Close(websocket.StatusNormalClosure, "desktop disconnected")
			return
		}
		slog.Error("desktop stream failed", "user_id", session.UserID, "error", err)
		connection.Close(websocket.StatusTryAgainLater, "desktop unavailable")
	}
	// markInactive 在发现 FC 实例停止或缺失时清除 Redis 活跃标记，促使前端立即收起电脑抽屉。
	markInactive := func(sandboxID string) {
		markCtx, stopMark := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stopMark()
		if markErr := s.sandbox.MarkDesktopInactive(markCtx, session.UserID, sandboxID); markErr != nil {
			slog.Error("mark desktop inactive failed", "user_id", session.UserID, "error", markErr)
		}
	}
	stateContext, stopState := context.WithTimeout(ctx, 10*time.Second)
	desktop, err := s.sandbox.Desktop(stateContext, session.UserID)
	stopState()
	if err != nil {
		fail(err)
		return
	}
	if desktop.State != "running" {
		markInactive(desktop.ID)
		if err := wsjson.Write(ctx, connection, map[string]string{"type": "state", "state": desktop.State}); err != nil {
			return
		}
		connection.Close(websocket.StatusNormalClosure, "desktop is not running")
		return
	}

	// 下行视频（含背压丢帧）、只读上行守卫与 5 秒状态巡检共用取消上下文；任一结束即收回全部 goroutine。
	group, streamContext := errgroup.WithContext(ctx)
	provider, err := desktop.Open(streamContext)
	if err != nil {
		fail(err)
		return
	}
	defer provider.CloseNow()
	if err := wsjson.Write(ctx, connection, map[string]any{
		"type":     "ready",
		"protocol": desktopStreamProtocol,
		"width":    desktopWidth,
		"height":   desktopHeight,
	}); err != nil {
		return
	}
	group.Go(func() error { return rejectDesktopInput(streamContext, connection) })
	group.Go(func() error { return relayDesktopDownstream(streamContext, provider, connection) })
	// 会话注销、实例退出或实例 ID 更换均终止旧流；只读路径不续期实例。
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
				current, err := s.sandbox.Desktop(checkContext, session.UserID)
				stopCheck()
				if err != nil {
					return err
				}
				if current.State != "running" {
					markInactive(desktop.ID)
					return errDesktopChanged
				}
				if current.ID != desktop.ID {
					return errDesktopChanged
				}
			}
		}
	})
	err = group.Wait()
	status := websocket.CloseStatus(err)
	if errors.Is(err, errDesktopChanged) || errors.Is(err, io.EOF) || ctx.Err() != nil || isNormalDesktopClose(status) {
		connection.Close(websocket.StatusNormalClosure, "desktop disconnected")
		return
	}
	fail(err)
}
