// 本文件是 macOS 通知中心只读采集器：增量读取本地 usernoted SQLite 数据库，按 config.json 过滤后以 Bearer 令牌批量幂等上报到 aether-personal 后端，并在服务端确认后原子推进本地断点。

package main

import (
	"bytes"
	"context"
	"database/sql"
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

// collectorState 持久化到 state.json，记录服务端已确认接收的最新 rec_id 断点。
type collectorState struct {
	LastAckedRecID int64  `json:"last_acked_rec_id"`
	UpdatedAt      string `json:"updated_at"`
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
	BundleID      string
	DeliveredDate *float64
	RawData       []byte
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
	flag.StringVar(&opts.statePath, "state", "state.json", "本地断点文件路径")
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

// runCollector 串联配置加载、数据库只读打开、断点初始化以及带退避重试的轮询上报循环。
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
	logger.Printf("PID=%d 配置文件=%s 断点文件=%s", os.Getpid(), opts.configPath, opts.statePath)
	logger.Printf("通知数据库=%s", dbPath)
	logActiveConfig(cfg, logger)

	db, err := openReadOnlyDB(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()

	lastAckedRecID, err := initCursor(ctx, db, opts.statePath, logger)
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

			nextRecID, err := syncNextBatch(ctx, db, httpClient, lastAckedRecID, cfg, logger)
			if err != nil {
				if errors.Is(err, errUnauthorized) {
					logger.Printf("上报鉴权失败（401），请检查 config.json 中的 token；将在 %s 后重试", authBlockedRetryInterval)
					retryAt = time.Now().Add(authBlockedRetryInterval)
					backoff = initialRetryBackoff
					continue
				}
				logger.Printf("上报批次失败（断点保持 rec_id=%d，%s 后重试）: %v", lastAckedRecID, backoff, err)
				retryAt = time.Now().Add(backoff)
				backoff = min(backoff*2, maxRetryBackoff)
				continue
			}

			retryAt = time.Time{}
			backoff = initialRetryBackoff
			if nextRecID != lastAckedRecID {
				if err := saveState(opts.statePath, nextRecID); err != nil {
					return err
				}
				lastAckedRecID = nextRecID
			}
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

// initCursor 从 state.json 恢复断点；首次运行或系统通知库重建导致 rec_id 回退时对齐到当前最大值。
func initCursor(ctx context.Context, db *sql.DB, statePath string, logger *log.Logger) (int64, error) {
	var maxRecID int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(rec_id), 0) FROM record`).Scan(&maxRecID); err != nil {
		return 0, fmt.Errorf("读取当前最新 rec_id 失败: %w", err)
	}

	data, err := os.ReadFile(statePath)
	if errors.Is(err, os.ErrNotExist) {
		if err := saveState(statePath, maxRecID); err != nil {
			return 0, err
		}
		logger.Printf("首次运行，已从当前最新断点 rec_id=%d 开始监听新通知", maxRecID)
		return maxRecID, nil
	}
	if err != nil {
		return 0, fmt.Errorf("读取断点文件失败: %w", err)
	}

	var saved collectorState
	if err := json.Unmarshal(data, &saved); err != nil {
		return 0, fmt.Errorf("解析断点文件失败: %w", err)
	}
	if saved.LastAckedRecID > maxRecID {
		logger.Printf("检测到通知库 rec_id 回退（断点=%d > 库最大值=%d），重置断点为 %d", saved.LastAckedRecID, maxRecID, maxRecID)
		if err := saveState(statePath, maxRecID); err != nil {
			return 0, err
		}
		return maxRecID, nil
	}
	logger.Printf("已从 state.json 恢复断点 rec_id=%d（当前库最大值=%d）", saved.LastAckedRecID, maxRecID)
	return saved.LastAckedRecID, nil
}

// saveState 通过写临时文件再原子替换更新 state.json，避免进程意外退出把断点文件写残。
func saveState(statePath string, recID int64) error {
	payload, err := json.MarshalIndent(collectorState{
		LastAckedRecID: recID,
		UpdatedAt:      time.Now().Format(time.RFC3339),
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化断点失败: %w", err)
	}
	tmpPath := statePath + ".tmp"
	if err := os.WriteFile(tmpPath, append(payload, '\n'), 0o600); err != nil {
		return fmt.Errorf("写入临时断点文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, statePath); err != nil {
		return fmt.Errorf("原子替换断点文件失败: %w", err)
	}
	return nil
}

// syncNextBatch 扫描最多 maxBatchSize 条新通知；命中过滤规则的事件批量 POST 上报，全部确认后才返回新断点。
func syncNextBatch(
	ctx context.Context,
	db *sql.DB,
	httpClient *http.Client,
	lastAckedRecID int64,
	cfg normalizedConfig,
	logger *log.Logger,
) (int64, error) {
	rows, err := db.QueryContext(
		ctx,
		`SELECT r.rec_id, a.identifier, r.delivered_date, r.data
		 FROM record r
		 JOIN app a ON r.app_id = a.app_id
		 WHERE r.rec_id > ?
		 ORDER BY r.rec_id ASC
		 LIMIT ?`,
		lastAckedRecID,
		maxBatchSize,
	)
	if err != nil {
		return lastAckedRecID, fmt.Errorf("查询新增通知失败: %w", err)
	}
	defer rows.Close()

	batchMaxRecID := lastAckedRecID
	events := make([]uploadEvent, 0)
	for rows.Next() {
		var rec rawNotification
		if err := rows.Scan(&rec.RecID, &rec.BundleID, &rec.DeliveredDate, &rec.RawData); err != nil {
			return lastAckedRecID, fmt.Errorf("扫描通知行失败: %w", err)
		}
		if rec.RecID > batchMaxRecID {
			batchMaxRecID = rec.RecID
		}
		if !cfg.allowsBundle(rec.BundleID) {
			continue
		}
		event, ok, err := decodeNotification(rec, cfg)
		if err != nil {
			logger.Printf("跳过无法解析的 rec_id=%d: %v", rec.RecID, err)
			continue
		}
		if ok {
			events = append(events, event)
		}
	}
	if err := rows.Err(); err != nil {
		return lastAckedRecID, fmt.Errorf("遍历通知结果失败: %w", err)
	}

	if batchMaxRecID == lastAckedRecID {
		return lastAckedRecID, nil
	}
	// 这批全是不监听的应用或未命中群白名单：直接推进游标，不发空请求。
	if len(events) == 0 {
		return batchMaxRecID, nil
	}

	resp, err := postEvents(ctx, httpClient, cfg.endpoint, cfg.token, events)
	if err != nil {
		return lastAckedRecID, err
	}
	logger.Printf("上报成功：rec_id=%d..%d | 发送=%d 新增=%d 重复跳过=%d",
		lastAckedRecID+1,
		batchMaxRecID,
		resp.Received,
		resp.Inserted,
		resp.Duplicates,
	)
	return batchMaxRecID, nil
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

	metadata := map[string]any{"rec_id": rec.RecID}
	if subtitle != "" {
		metadata["subtitle"] = subtitle
	}

	return uploadEvent{
		Source:     "macos_notification",
		App:        strings.ToLower(strings.TrimSpace(rec.BundleID)),
		Channel:    title,
		Body:       body,
		Metadata:   metadata,
		ExternalID: fmt.Sprintf("%s:%d", cfg.deviceID, rec.RecID),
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
