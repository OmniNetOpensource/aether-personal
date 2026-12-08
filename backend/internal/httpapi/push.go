// 本文件提供浏览器 Web Push 通知配置查询、设备订阅登记/取消与当前设备测试推送四个已登录用户接口。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/google/uuid"
)

// pushConfigResponse 返回服务端 Web Push 启用状态与浏览器订阅所需的 VAPID 公钥。
type pushConfigResponse struct {
	Enabled        bool   `json:"enabled"`
	VAPIDPublicKey string `json:"vapid_public_key,omitempty"`
}

// pushSubscriptionRequest 接收浏览器 PushSubscription.toJSON() 提交的端点与端到端加密密钥。
type pushSubscriptionRequest struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

// pushEndpointRequest 用于取消订阅或对当前设备发送测试通知。
type pushEndpointRequest struct {
	Endpoint string `json:"endpoint"`
}

// getPushConfig 返回当前部署是否启用了 Web Push 以及 VAPID 公钥。
func (s *server) getPushConfig(w http.ResponseWriter, r *http.Request, _ uuid.UUID) {
	if !s.push.Enabled() {
		writeAdminJSON(w, pushConfigResponse{Enabled: false})
		return
	}
	writeAdminJSON(w, pushConfigResponse{
		Enabled:        true,
		VAPIDPublicKey: s.push.PublicKey(),
	})
}

// upsertPushSubscription 校验并保存当前设备的 Web Push 订阅；同一浏览器换号后自动覆盖归属。
func (s *server) upsertPushSubscription(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	if !s.push.Enabled() {
		http.Error(w, "当前服务未启用设备通知", http.StatusServiceUnavailable)
		return
	}
	var body pushSubscriptionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		http.Error(w, "推送订阅请求格式无效", http.StatusBadRequest)
		return
	}
	sub, err := push.ValidateSubscription(push.Subscription{
		Endpoint: body.Endpoint,
		P256dh:   body.Keys.P256dh,
		Auth:     body.Keys.Auth,
	})
	if err != nil {
		http.Error(w, "推送订阅参数无效", http.StatusBadRequest)
		return
	}
	userAgent := strings.TrimSpace(r.UserAgent())
	if len(userAgent) > 512 {
		userAgent = userAgent[:512]
	}
	if err := s.queries.UpsertPushSubscription(r.Context(), database.UpsertPushSubscriptionParams{
		UserID:    userID,
		Endpoint:  sub.Endpoint,
		P256dh:    sub.P256dh,
		Auth:      sub.Auth,
		UserAgent: userAgent,
	}); err != nil {
		internalError(w, r, "upsert push subscription", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deletePushSubscription 删除当前用户在指定设备上的推送订阅（幂等）。
func (s *server) deletePushSubscription(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	var body pushEndpointRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	endpoint := strings.TrimSpace(body.Endpoint)
	if endpoint == "" || len(endpoint) > 2048 {
		http.Error(w, "缺少有效的推送地址", http.StatusBadRequest)
		return
	}
	if err := s.queries.DeleteUserPushSubscriptionByEndpoint(r.Context(), database.DeleteUserPushSubscriptionByEndpointParams{
		UserID:   userID,
		Endpoint: endpoint,
	}); err != nil {
		internalError(w, r, "delete push subscription", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// sendTestPushNotification 向当前设备同步发送一条测试通知，方便用户在开启后立即验证系统弹窗是否可达。
func (s *server) sendTestPushNotification(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	if !s.push.Enabled() {
		http.Error(w, "当前服务未启用设备通知", http.StatusServiceUnavailable)
		return
	}
	var body pushEndpointRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	endpoint := strings.TrimSpace(body.Endpoint)
	if endpoint == "" || len(endpoint) > 2048 {
		http.Error(w, "缺少有效的推送地址", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	err := s.push.SendTestToEndpoint(ctx, userID, endpoint)
	if errors.Is(err, push.ErrSubscriptionNotFound) {
		http.Error(w, "当前设备尚未订阅通知，请先开启通知", http.StatusNotFound)
		return
	}
	if errors.Is(err, push.ErrSubscriptionExpired) {
		http.Error(w, "当前设备的通知订阅已失效，请重新开启", http.StatusGone)
		return
	}
	if err != nil {
		slog.Warn("send test push notification failed", "user_id", userID, "error", err)
		http.Error(w, "测试通知未能送达推送服务，请检查当前网络环境或稍后重试", http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
