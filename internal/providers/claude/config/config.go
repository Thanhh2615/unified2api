package config

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// Settings 是运行时配置。
type Settings struct {
	Proxy                      string `json:"proxy" yaml:"proxy"`
	WebHost                    string `json:"web_host" yaml:"web_host"`
	WebPort                    int    `json:"web_port" yaml:"web_port"`
	WebUCHost                  string `json:"-" yaml:"web_uc_host"`
	AdminPassword              string `json:"-" yaml:"admin_password"`
	StatusCheckIntervalSeconds int    `json:"status_check_interval_seconds" yaml:"status_check_seconds"`
	RetryCount                 int    `json:"retry_count" yaml:"retry_count"`
	ChatDelete                 bool   `json:"chat_delete" yaml:"delete_chat"`
	MaxChatHistoryLength       int    `json:"max_chat_history_length" yaml:"max_history_length"`
	RemoveInvalidAccount       bool   `json:"remove_invalid_account" yaml:"remove_invalid_account"`
	DetailedAPILog             bool   `json:"detailed_api_log" yaml:"detailed_api_log"`
}

var (
	baseDir      string
	configPath   string
	embedded     bool
	dataPath     string
	database     string
	saveSettings func(Settings) error

	current   Settings
	currentMu sync.RWMutex
)

// Load 加载配置。
func Load() {
	currentMu.Lock()
	defer currentMu.Unlock()
	embedded, dataPath, database, saveSettings = false, "", "", nil

	exe, err := os.Executable()
	if err == nil {
		baseDir = filepath.Dir(exe)
	} else {
		baseDir, _ = os.Getwd()
	}
	// 开发运行时优先使用当前目录的配置。
	if wd, err := os.Getwd(); err == nil {
		_, e1 := os.Stat(filepath.Join(wd, "config.yaml"))
		_, e2 := os.Stat(filepath.Join(wd, "config.example.yaml"))
		if e1 == nil || e2 == nil {
			baseDir = wd
		}
	}
	configPath = filepath.Join(baseDir, "config.yaml")
	ensureConfig(configPath)
	current = Settings{WebHost: "127.0.0.1", WebPort: 8787, WebUCHost: "localhost", StatusCheckIntervalSeconds: 21600, RetryCount: 3, ChatDelete: true, MaxChatHistoryLength: 12000}
	data, _ := os.ReadFile(configPath)
	_ = yaml.Unmarshal(data, &current)
	current.Proxy = strings.TrimSpace(current.Proxy)
	current.AdminPassword = strings.TrimSpace(current.AdminPassword)
	current.WebHost = strings.TrimSpace(current.WebHost)
	if current.WebHost == "" {
		current.WebHost = "127.0.0.1"
	}
	current.WebUCHost = strings.TrimSpace(current.WebUCHost)
	if current.WebUCHost == "" {
		current.WebUCHost = "localhost"
	}
	if current.StatusCheckIntervalSeconds < 21600 {
		current.StatusCheckIntervalSeconds = 21600
	}
	current.RetryCount = clampRetryCount(current.RetryCount)
	if current.MaxChatHistoryLength <= 0 {
		current.MaxChatHistoryLength = 12000
	} else {
		current.MaxChatHistoryLength = clampMaxChatHistoryLength(current.MaxChatHistoryLength)
	}
}

// LoadEmbedded installs Hub-owned settings and paths without touching config.yaml.
// onSave is called under the settings lock and must not call this package's accessors.
func LoadEmbedded(dataDir, dbPath string, s Settings, onSave func(Settings) error) {
	currentMu.Lock()
	defer currentMu.Unlock()
	embedded, dataPath, database, saveSettings = true, dataDir, dbPath, onSave
	configPath = ""
	current = s
}

func Get() Settings {
	currentMu.RLock()
	defer currentMu.RUnlock()
	return current
}

// ensureConfig 缺配置时复制示例文件。
func ensureConfig(path string) {
	if _, err := os.Stat(path); err == nil {
		return
	}
	example := filepath.Join(filepath.Dir(path), "config.example.yaml")
	data, err := os.ReadFile(example)
	if err != nil {
		slog.Warn("[claude-config] config.yaml and config.example.yaml missing; using built-in defaults", "err", err)
		return
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		slog.Warn("[claude-config] failed copying config.example.yaml; using built-in defaults", "err", err)
		return
	}
	slog.Info("[claude-config] generated config.yaml from config.example.yaml", "path", path)
}

// DataDir 返回数据目录。
func DataDir() string {
	currentMu.RLock()
	defer currentMu.RUnlock()
	if embedded {
		return dataPath
	}
	return filepath.Join(baseDir, "data")
}

// DBPath 返回数据库路径。
func DBPath() string {
	currentMu.RLock()
	defer currentMu.RUnlock()
	if embedded {
		return database
	}
	return filepath.Join(baseDir, "data", "app.db")
}

func writeConfig() {
	data, _ := yaml.Marshal(&current)
	_ = os.WriteFile(configPath, data, 0o644)
}

func Update(patch map[string]any) Settings {
	currentMu.Lock()
	defer currentMu.Unlock()
	previous := current
	for k, v := range patch {
		switch k {
		case "proxy":
			if v != nil {
				current.Proxy = strings.TrimSpace(fmt.Sprint(v))
			}
		case "admin_password":
			if v != nil {
				current.AdminPassword = strings.TrimSpace(fmt.Sprint(v))
			}
		case "status_check_interval_seconds":
			if n, ok := mustAtoi(v); ok {
				current.StatusCheckIntervalSeconds = clampStatusCheckInterval(n)
			}
		case "retry_count":
			if n, ok := mustAtoi(v); ok {
				current.RetryCount = clampRetryCount(n)
			}
		case "chat_delete":
			if b, ok := mustBool(v); ok {
				current.ChatDelete = b
			}
		case "max_chat_history_length":
			if n, ok := mustAtoi(v); ok {
				current.MaxChatHistoryLength = clampMaxChatHistoryLength(n)
			}
		case "remove_invalid_account":
			if b, ok := mustBool(v); ok {
				current.RemoveInvalidAccount = b
			}
		case "detailed_api_log":
			if b, ok := mustBool(v); ok {
				current.DetailedAPILog = b
			}
		}
	}
	if !embedded {
		writeConfig()
	} else if saveSettings != nil {
		if err := saveSettings(current); err != nil {
			current = previous
			slog.Warn("embedded Claude settings could not be saved")
		}
	}
	return current
}

const (
	minMaxChatHistoryLength = 1000
	maxMaxChatHistoryLength = 1000000
)

func mustAtoi(v any) (int, bool) {
	switch x := v.(type) {
	case nil:
		return 0, false
	case int:
		return x, true
	case int64:
		if x < math.MinInt || x > math.MaxInt {
			return 0, false
		}
		return int(x), true
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Trunc(x) != x || x < float64(math.MinInt) || x > float64(math.MaxInt) {
			return 0, false
		}
		return int(x), true
	case json.Number:
		n, err := strconv.Atoi(strings.TrimSpace(x.String()))
		return n, err == nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		return n, err == nil
	default:
		n, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(v)))
		return n, err == nil
	}
}

func mustBool(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(x))
		return b, err == nil
	default:
		return false, false
	}
}

func clampRetryCount(n int) int {
	if n < 0 {
		return 0
	}
	if n > 8 {
		return 8
	}
	return n
}

func clampStatusCheckInterval(n int) int {
	if n < 21600 {
		return 21600
	}
	return n
}

func clampMaxChatHistoryLength(n int) int {
	if n < minMaxChatHistoryLength {
		return minMaxChatHistoryLength
	}
	if n > maxMaxChatHistoryLength {
		return maxMaxChatHistoryLength
	}
	return n
}
