// 本文件是 macOS 通知中心只读采集器：读取本地 usernoted SQLite 数据库，按 config.json 过滤并以通知 UUID 去重，经 Bearer 令牌批量幂等上报到 aether-personal 后端，并在服务端确认后原子落盘本地状态。

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"howett.net/plist"
	_ "modernc.org/sqlite"
)

const (
	// appleCoreDataEpochOffset 是 Apple Core Data 时间戳（2001-01-01 UTC）相对 Unix 纪元的秒数差。
	appleCoreDataEpochOffset = 978307200
	defaultPollInterval      = 2 * time.Second
	maxBatchSize             = 100
	// seenUUIDRetention 控制离开系统通知库后的已处理 UUID 在本地 state.json 中的保留时长，防止状态文件无限增长。
	seenUUIDRetention        = 7 * 24 * time.Hour
	initialRetryBackoff      = 2 * time.Second
	maxRetryBackoff          = 60 * time.Second
	authBlockedRetryInterval = 60 * time.Second
	uploadTimeout            = 15 * time.Second
)

var errUnauthorized = errors.New("collector token rejected (401)")

// collectorConfig 描述本机 config.json 的全部可热加载参数。
type collectorConfig struct {
	Endpoint            string   `json:"endpoint"`
	Token               string   `json:"token"`
	DeviceID            string   `json:"device_id"`
	BundleIDs           []string `json:"bundle_ids"`
	ExcludeBundleIDs    []string `json:"exclude_bundle_ids"`
	Groups              []string `json:"groups"`
	PollIntervalSeconds int      `json:"poll_interval_seconds"`
}

// normalizedConfig 保存标准化后的运行时配置，避免热路径重复小写化与空白裁剪。
type normalizedConfig struct {
	endpoint       string
	token          string
	deviceID       string
	allowBundles   map[string]struct{}
	excludeBundles map[string]struct{}
	groups         []string
	pollInterval   time.Duration
	raw            collectorConfig
}

// collectorState 持久化到 state.json，记录已确认处理过的通知 UUID 及首次记录时间戳（Unix 秒）。
type collectorState struct {
	SeenUUIDs map[string]int64 `json:"seen_uuids"`
	UpdatedAt string           `json:"updated_at"`
}

// notificationPayload 对应 macOS 通知中心 record.data 内嵌二进制 plist 的展示字段。
type notificationPayload struct {
	Req struct {
		Title    string `plist:"titl"`
		Subtitle string `plist:"subt"`
		Body     string `plist:"body"`
	} `plist:"req"`
}

// rawNotification 保存从 SQLite 读出的原始通知行。
type rawNotification struct {
	RecID         int64
	UUIDHex       string
	BundleID      string
	DeliveredDate *float64
	RawData       []byte
}

// pendingUpload 将待上报的事件与其系统通知 UUID 绑定，便于按批次确认后写入本地状态。
type pendingUpload struct {
	UUIDHex string
	Event   uploadEvent
}

// uploadEvent 对应后端 POST /api/collector/events 的单条通用事件结构。
type uploadEvent struct {
	Source     string         `json:"source"`
	App        string         `json:"app"`
	Channel    string         `json:"channel"`
	Sender     string         `json:"sender"`
	Body       string         `json:"body"`
	Metadata   map[string]any `json:"metadata,omitempty"`
	ExternalID string         `json:"external_id"`
	OccurredAt string         `json:"occurred_at"`
}

// uploadResponse 对应后端批量上报接口的确认计数。
type uploadResponse struct {
	Received   int `json:"received"`
	Inserted   int `json:"inserted"`
	Duplicates int `json:"duplicates"`
}

// runOptions 汇总命令行传入的文件路径，便于 .app 打包脚本指定固定数据目录。
type runOptions struct {
	configPath string
	statePath  string
	logPath    string
	pidPath    string
}

func main() {
	var opts runOptions
	flag.StringVar(&opts.configPath, "config", "config.json", "采集器配置文件路径")
	flag.StringVar(&opts.statePath, "state", "state.json", "本地状态文件路径")
	flag.StringVar(&opts.logPath, "log", "events.log", "运行日志文件路径")
	flag.StringVar(&opts.pidPath, "pid", "collector.pid", "进程 PID 文件路径")
	flag.Parse()

	logFile, err := os.OpenFile(opts.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		fmt.Fprintf(os.Stderr, "打开日志文件失败: %v\n", err)
		os.Exit(1)
	}
	defer logFile.Close()
	logger := log.New(logFile, "", log.LstdFlags)

	if err := os.WriteFile(opts.pidPath, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		logger.Printf("写入 PID 文件失败: %v", err)
		os.Exit(1)
	}
	defer os.Remove(opts.pidPath)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := runCollector(ctx, opts, logger); err != nil {
		logger.Printf("采集器退出（出错）: %v", err)
		os.Exit(1)
	}
	logger.Printf("收到退出信号，采集器已正常停止")
}

// runCollector 串联配置加载、数据库只读打开、状态初始化以及带退避重试的轮询上报循环。
func runCollector(ctx context.Context, opts runOptions, logger *log.Logger) error {
	cfg, cfgModTime, err := loadConfig(opts.configPath)
	if err != nil {
		return err
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("获取用户主目录失败: %w", err)
	}
	dbPath := filepath.Join(homeDir, "Library", "Group Containers", "group.com.apple.usernoted", "db2", "db")

	logger.Printf("=== 启动 aether macOS 通知中心采集器 ===")
	logger.Printf("PID=%d 配置文件=%s 状态文件=%s", os.Getpid(), opts.configPath, opts.statePath)
	logger.Printf("通知数据库=%s", dbPath)
	logActiveConfig(cfg, logger)

	db, err := openReadOnlyDB(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()

	seenUUIDs, err := initState(ctx, db, opts.statePath, logger)
	if err != nil {
		return err
	}

	httpClient := &http.Client{Timeout: uploadTimeout}
	ticker := time.NewTicker(cfg.pollInterval)
	defer ticker.Stop()

	var retryAt time.Time
	backoff := initialRetryBackoff

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			updatedCfg, newModTime, reloaded := reloadConfigIfChanged(opts.configPath, cfg, cfgModTime, logger)
			if reloaded {
				if updatedCfg.pollInterval != cfg.pollInterval {
					ticker.Reset(updatedCfg.pollInterval)
				}
				cfg = updatedCfg
				cfgModTime = newModTime
				// 配置更新（例如换了新令牌或修改了过滤范围）后立刻解除退避，马上重试。
				retryAt = time.Time{}
				backoff = initialRetryBackoff
			}

			if !retryAt.IsZero() && time.Now().Before(retryAt) {
				continue
			}

			if err := syncPendingEvents(ctx, db, httpClient, opts.statePath, seenUUIDs, cfg, logger); err != nil {
				if errors.Is(err, errUnauthorized) {
					logger.Printf("上报鉴权失败（401），请检查 config.json 中的 token；将在 %s 后重试", authBlockedRetryInterval)
					retryAt = time.Now().Add(authBlockedRetryInterval)
					backoff = initialRetryBackoff
					continue
				}
				logger.Printf("同步通知失败（%s 后重试）: %v", backoff, err)
				retryAt = time.Now().Add(backoff)
				backoff = min(backoff*2, maxRetryBackoff)
				continue
			}

			retryAt = time.Time{}
			backoff = initialRetryBackoff
		}
	}
}

// loadConfig 读取并校验 config.json，未填写 device_id 时默认使用本机主机名。
func loadConfig(configPath string) (normalizedConfig, time.Time, error) {
	info, err := os.Stat(configPath)
	if err != nil {
		return normalizedConfig{}, time.Time{}, fmt.Errorf("读取配置文件状态失败: %w", err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return normalizedConfig{}, time.Time{}, fmt.Errorf("读取配置文件失败: %w", err)
	}
	var raw collectorConfig
	if err := json.Unmarshal(data, &raw); err != nil {
		return normalizedConfig{}, time.Time{}, fmt.Errorf("解析 config.json 失败: %w", err)
	}
	normalized, err := buildNormalizedConfig(raw)
	if err != nil {
		return normalizedConfig{}, time.Time{}, err
	}
	return normalized, info.ModTime(), nil
}

// reloadConfigIfChanged 检测 config.json 修改时间并在变更时热更新配置；新配置无效时保留旧配置继续运行。
func reloadConfigIfChanged(
	configPath string,
	current normalizedConfig,
	lastModTime time.Time,
	logger *log.Logger,
) (normalizedConfig, time.Time, bool) {
	info, err := os.Stat(configPath)
	if err != nil || !info.ModTime().After(lastModTime) {
		return current, lastModTime, false
	}
	updated, newModTime, err := loadConfig(configPath)
	if err != nil {
		logger.Printf("热加载失败（保留上一份有效配置）: %v", err)
		return current, info.ModTime(), false
	}
	logger.Printf("检测到 config.json 更新，已热加载新配置")
	logActiveConfig(updated, logger)
	return updated, newModTime, true
}

// buildNormalizedConfig 校验必填项并预处理大小写不敏感的应用过滤集合。
func buildNormalizedConfig(raw collectorConfig) (normalizedConfig, error) {
	endpoint := strings.TrimSpace(raw.Endpoint)
	token := strings.TrimSpace(raw.Token)
	if endpoint == "" {
		return normalizedConfig{}, errors.New("config.json 缺少 endpoint")
	}
	if token == "" {
		return normalizedConfig{}, errors.New("config.json 缺少 token")
	}
	deviceID := strings.TrimSpace(raw.DeviceID)
	if deviceID == "" {
		hostname, err := os.Hostname()
		if err != nil || strings.TrimSpace(hostname) == "" {
			deviceID = "mac"
		} else {
			deviceID = strings.TrimSpace(hostname)
		}
	}

	allow := make(map[string]struct{}, len(raw.BundleIDs))
	for _, id := range raw.BundleIDs {
		if trimmed := strings.ToLower(strings.TrimSpace(id)); trimmed != "" {
			allow[trimmed] = struct{}{}
		}
	}
	exclude := make(map[string]struct{}, len(raw.ExcludeBundleIDs))
	for _, id := range raw.ExcludeBundleIDs {
		if trimmed := strings.ToLower(strings.TrimSpace(id)); trimmed != "" {
			exclude[trimmed] = struct{}{}
		}
	}
	groups := make([]string, 0, len(raw.Groups))
	for _, group := range raw.Groups {
		if trimmed := strings.TrimSpace(group); trimmed != "" {
			groups = append(groups, trimmed)
		}
	}

	pollInterval := defaultPollInterval
	if raw.PollIntervalSeconds > 0 {
		pollInterval = time.Duration(raw.PollIntervalSeconds) * time.Second
	}
	return normalizedConfig{
		endpoint:       endpoint,
		token:          token,
		deviceID:       deviceID,
		allowBundles:   allow,
		excludeBundles: exclude,
		groups:         groups,
		pollInterval:   pollInterval,
		raw:            raw,
	}, nil
}

// logActiveConfig 打印非敏感的生效配置摘要，绝不输出令牌明文。
func logActiveConfig(cfg normalizedConfig, logger *log.Logger) {
	appDesc := "全部应用"
	if len(cfg.raw.BundleIDs) > 0 {
		appDesc = strings.Join(cfg.raw.BundleIDs, ", ")
	}
	groupDesc := "全部消息"
	if len(cfg.groups) > 0 {
		groupDesc = strings.Join(cfg.groups, ", ")
	}
	logger.Printf("上报地址=%s | 设备=%s | 轮询=%s | 应用=[%s] | 排除=[%s] | 群过滤=[%s]",
		cfg.endpoint,
		cfg.deviceID,
		cfg.pollInterval,
		appDesc,
		strings.Join(cfg.raw.ExcludeBundleIDs, ", "),
		groupDesc,
	)
}

// openReadOnlyDB 以 SQLite 只读 URI 打开系统通知库，避免对系统进程造成写锁干扰。
func openReadOnlyDB(dbPath string) (*sql.DB, error) {
	dbURL := url.URL{Scheme: "file", Path: dbPath}
	query := url.Values{}
	query.Set("mode", "ro")
	query.Add("_pragma", "busy_timeout(2000)")
	dbURL.RawQuery = query.Encode()

	db, err := sql.Open("sqlite", dbURL.String())
	if err != nil {
		return nil, fmt.Errorf("打开通知中心数据库失败: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("无法访问通知中心数据库（请在系统设置授予本 App 完全磁盘访问权限）: %w", err)
	}
	return db, nil
}

// initState 从 state.json 恢复已处理 UUID 集合；首次运行或遇到旧版断点格式时以当前通知库全部 UUID 为基线。
func initState(ctx context.Context, db *sql.DB, statePath string, logger *log.Logger) (map[string]int64, error) {
	data, err := os.ReadFile(statePath)
	if errors.Is(err, os.ErrNotExist) {
		seen, err := snapshotCurrentUUIDs(ctx, db)
		if err != nil {
			return nil, err
		}
		if err := saveState(statePath, seen); err != nil {
			return nil, err
		}
		logger.Printf("首次运行，已记录当前 %d 条既有通知为基线，开始监听新通知", len(seen))
		return seen, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取状态文件失败: %w", err)
	}

	var saved collectorState
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("解析状态文件失败: %w", err)
	}
	if saved.SeenUUIDs == nil {
		seen, err := snapshotCurrentUUIDs(ctx, db)
		if err != nil {
			return nil, err
		}
		if err := saveState(statePath, seen); err != nil {
			return nil, err
		}
		logger.Printf("检测到旧版断点文件，已按当前 %d 条既有通知初始化 UUID 基线", len(seen))
		return seen, nil
	}
	logger.Printf("已从 state.json 恢复 %d 条已处理通知记录", len(saved.SeenUUIDs))
	return saved.SeenUUIDs, nil
}

// snapshotCurrentUUIDs 读取当前通知库中所有已有记录的 UUID，用于首次启动或格式升级时建立基线而不补发历史消息。
func snapshotCurrentUUIDs(ctx context.Context, db *sql.DB) (map[string]int64, error) {
	rows, err := db.QueryContext(ctx, `SELECT uuid FROM record WHERE uuid IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("读取当前通知 UUID 基线失败: %w", err)
	}
	defer rows.Close()

	nowUnix := time.Now().Unix()
	seen := make(map[string]int64)
	for rows.Next() {
		var rawUUID []byte
		if err := rows.Scan(&rawUUID); err != nil {
			return nil, fmt.Errorf("扫描通知 UUID 失败: %w", err)
		}
		if len(rawUUID) > 0 {
			seen[hex.EncodeToString(rawUUID)] = nowUnix
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历通知 UUID 失败: %w", err)
	}
	return seen, nil
}

// saveState 通过写临时文件再原子替换更新 state.json，避免进程意外退出把状态文件写残。
func saveState(statePath string, seenUUIDs map[string]int64) error {
	payload, err := json.MarshalIndent(collectorState{
		SeenUUIDs: seenUUIDs,
		UpdatedAt: time.Now().Format(time.RFC3339),
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化状态失败: %w", err)
	}
	tmpPath := statePath + ".tmp"
	if err := os.WriteFile(tmpPath, append(payload, '\n'), 0o600); err != nil {
		return fmt.Errorf("写入临时状态文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, statePath); err != nil {
		return fmt.Errorf("原子替换状态文件失败: %w", err)
	}
	return nil
}

// syncPendingEvents 扫描通知库中全部未处理的白名单通知并按批次上报；每批获服务端确认后才写入本地状态并顺手裁剪过期 UUID。
func syncPendingEvents(
	ctx context.Context,
	db *sql.DB,
	httpClient *http.Client,
	statePath string,
	seenUUIDs map[string]int64,
	cfg normalizedConfig,
	logger *log.Logger,
) error {
	// usernoted 的 record 表由系统自动修剪，常年仅百来行，全表按送达时间扫描避免 rec_id 复用或乱序漏采。
	rows, err := db.QueryContext(
		ctx,
		`SELECT r.rec_id, r.uuid, a.identifier, r.delivered_date, r.data
		 FROM record r
		 JOIN app a ON r.app_id = a.app_id
		 WHERE r.uuid IS NOT NULL
		 ORDER BY COALESCE(r.delivered_date, 0) ASC, r.rec_id ASC`,
	)
	if err != nil {
		return fmt.Errorf("查询通知记录失败: %w", err)
	}
	defer rows.Close()

	activeUUIDs := make(map[string]struct{})
	pending := make([]pendingUpload, 0)
	skippedUUIDs := make([]string, 0)

	for rows.Next() {
		var rec rawNotification
		var rawUUID []byte
		if err := rows.Scan(&rec.RecID, &rawUUID, &rec.BundleID, &rec.DeliveredDate, &rec.RawData); err != nil {
			return fmt.Errorf("扫描通知行失败: %w", err)
		}
		if len(rawUUID) == 0 {
			continue
		}
		rec.UUIDHex = hex.EncodeToString(rawUUID)
		activeUUIDs[rec.UUIDHex] = struct{}{}

		if _, seen := seenUUIDs[rec.UUIDHex]; seen {
			continue
		}
		if !cfg.allowsBundle(rec.BundleID) {
			continue
		}
		event, ok, err := decodeNotification(rec, cfg)
		if err != nil {
			logger.Printf("跳过无法解析的通知 rec_id=%d uuid=%s: %v", rec.RecID, rec.UUIDHex, err)
			skippedUUIDs = append(skippedUUIDs, rec.UUIDHex)
			continue
		}
		if !ok {
			skippedUUIDs = append(skippedUUIDs, rec.UUIDHex)
			continue
		}
		pending = append(pending, pendingUpload{UUIDHex: rec.UUIDHex, Event: event})
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("遍历通知结果失败: %w", err)
	}

	nowUnix := time.Now().Unix()

	// 按每批最多 maxBatchSize 条依次上报；每批确认后立刻落盘，确保中途失败时已成功的批次不会重发。
	for start := 0; start < len(pending); start += maxBatchSize {
		end := min(start+maxBatchSize, len(pending))
		chunk := pending[start:end]
		batchEvents := make([]uploadEvent, len(chunk))
		for i, item := range chunk {
			batchEvents[i] = item.Event
		}

		resp, err := postEvents(ctx, httpClient, cfg.endpoint, cfg.token, batchEvents)
		if err != nil {
			return err
		}

		for _, item := range chunk {
			seenUUIDs[item.UUIDHex] = nowUnix
		}
		pruneExpiredUUIDs(seenUUIDs, activeUUIDs, nowUnix)
		if err := saveState(statePath, seenUUIDs); err != nil {
			return err
		}
		logger.Printf("上报成功：发送=%d 新增=%d 重复跳过=%d", resp.Received, resp.Inserted, resp.Duplicates)
	}

	stateDirty := false
	for _, id := range skippedUUIDs {
		seenUUIDs[id] = nowUnix
		stateDirty = true
	}
	if pruneExpiredUUIDs(seenUUIDs, activeUUIDs, nowUnix) {
		stateDirty = true
	}
	if stateDirty {
		if err := saveState(statePath, seenUUIDs); err != nil {
			return err
		}
	}
	return nil
}

// pruneExpiredUUIDs 清理既已离开系统通知库又超过保留期的 UUID，控制 state.json 体积。
func pruneExpiredUUIDs(seenUUIDs map[string]int64, activeUUIDs map[string]struct{}, nowUnix int64) bool {
	cutoff := nowUnix - int64(seenUUIDRetention.Seconds())
	pruned := false
	for id, seenAt := range seenUUIDs {
		if _, active := activeUUIDs[id]; active {
			continue
		}
		if seenAt < cutoff {
			delete(seenUUIDs, id)
			pruned = true
		}
	}
	return pruned
}

// postEvents 将一批采集事件以 JSON POST 发往后端，401 返回专门错误以便外层进入长退避。
func postEvents(ctx context.Context, client *http.Client, endpoint, token string, events []uploadEvent) (uploadResponse, error) {
	body, err := json.Marshal(struct {
		Events []uploadEvent `json:"events"`
	}{Events: events})
	if err != nil {
		return uploadResponse{}, fmt.Errorf("序列化上报批次失败: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return uploadResponse{}, fmt.Errorf("构造上报请求失败: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return uploadResponse{}, fmt.Errorf("发送上报请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return uploadResponse{}, errUnauthorized
	}
	if resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return uploadResponse{}, fmt.Errorf("后端返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var parsed uploadResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return uploadResponse{}, fmt.Errorf("解析后端响应失败: %w", err)
	}
	return parsed, nil
}

// allowsBundle 判断某条通知所属的 Bundle ID 是否满足白名单与黑名单。
func (c normalizedConfig) allowsBundle(bundleID string) bool {
	lower := strings.ToLower(strings.TrimSpace(bundleID))
	if _, excluded := c.excludeBundles[lower]; excluded {
		return false
	}
	if len(c.allowBundles) == 0 {
		return true
	}
	_, allowed := c.allowBundles[lower]
	return allowed
}

// matchesGroups 判断通知的标题、副标题或正文是否命中群关键词白名单；白名单为空时全部放行。
func (c normalizedConfig) matchesGroups(title, subtitle, body string) bool {
	if len(c.groups) == 0 {
		return true
	}
	for _, group := range c.groups {
		if strings.Contains(title, group) || strings.Contains(subtitle, group) || strings.Contains(body, group) {
			return true
		}
	}
	return false
}

// decodeNotification 解析单条通知的二进制 plist 并转换为后端通用的 uploadEvent。
func decodeNotification(rec rawNotification, cfg normalizedConfig) (uploadEvent, bool, error) {
	if len(rec.RawData) == 0 {
		return uploadEvent{}, false, nil
	}
	var payload notificationPayload
	if _, err := plist.Unmarshal(rec.RawData, &payload); err != nil {
		return uploadEvent{}, false, err
	}

	title := strings.TrimSpace(payload.Req.Title)
	subtitle := strings.TrimSpace(payload.Req.Subtitle)
	body := strings.TrimSpace(payload.Req.Body)
	if title == "" && subtitle == "" && body == "" {
		return uploadEvent{}, false, nil
	}
	if !cfg.matchesGroups(title, subtitle, body) {
		return uploadEvent{}, false, nil
	}
	if body == "" && subtitle != "" {
		body = subtitle
	}

	metadata := map[string]any{"rec_id": rec.RecID, "uuid": rec.UUIDHex}
	if subtitle != "" {
		metadata["subtitle"] = subtitle
	}

	return uploadEvent{
		Source:     "macos_notification",
		App:        strings.ToLower(strings.TrimSpace(rec.BundleID)),
		Channel:    title,
		Body:       body,
		Metadata:   metadata,
		ExternalID: fmt.Sprintf("%s:%s", cfg.deviceID, rec.UUIDHex),
		OccurredAt: convertAppleTime(rec.DeliveredDate).UTC().Format(time.RFC3339),
	}, true, nil
}

// convertAppleTime 将 macOS Core Data 秒数（2001 起算）转换为 Go time.Time。
func convertAppleTime(deliveredDate *float64) time.Time {
	if deliveredDate == nil {
		return time.Now().UTC()
	}
	sec, frac := math.Modf(*deliveredDate)
	return time.Unix(int64(sec)+appleCoreDataEpochOffset, int64(frac*1e9)).UTC()
}
