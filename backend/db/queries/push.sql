-- 本文件提供 Web Push 设备订阅的读写与失效清理查询。

-- name: UpsertPushSubscription :exec
-- 新增或覆盖同一浏览器设备的推送订阅，换号登录后自动将 endpoint 归属迁移至当前用户。
INSERT INTO push_subscriptions (user_id, endpoint, p256dh, auth, user_agent)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (endpoint) DO UPDATE
SET user_id = EXCLUDED.user_id,
    p256dh = EXCLUDED.p256dh,
    auth = EXCLUDED.auth,
    user_agent = EXCLUDED.user_agent,
    updated_at = now();

-- name: ListUserPushSubscriptions :many
-- 列出指定用户的全部已订阅设备，按最近活跃时间倒序排列供并发投递。
SELECT id, endpoint, p256dh, auth
FROM push_subscriptions
WHERE user_id = $1
ORDER BY updated_at DESC, id DESC;

-- name: GetUserPushSubscriptionByEndpoint :one
-- 按用户与 endpoint 精确读取单条订阅，供当前设备发送测试通知时校验归属。
SELECT id, endpoint, p256dh, auth
FROM push_subscriptions
WHERE user_id = $1 AND endpoint = $2;

-- name: DeleteUserPushSubscriptionByEndpoint :exec
-- 删除当前用户指定设备的推送订阅，用于用户主动关闭通知或退出登录解绑。
DELETE FROM push_subscriptions
WHERE user_id = $1 AND endpoint = $2;

-- name: DeletePushSubscriptionByEndpoint :exec
-- 推送上游返回 404/410 永久失效时按 endpoint 清理僵尸订阅。
DELETE FROM push_subscriptions
WHERE endpoint = $1;
