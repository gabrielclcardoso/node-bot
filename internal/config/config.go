package config

import (
	"bufio"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	DefaultDataPath               = "data/state.json"
	DefaultCheckInterval          = 15 * time.Minute
	DefaultMinRoutingScore        = 0.95
	DefaultNymAPIURL              = "https://validator.nymtech.net"
	DefaultMaxWorkers             = 3
	DefaultLogLevel               = "INFO"
	DefaultReminderMinImprovement = 0.01
	DefaultUrgentDropDelta        = 0.15
)

// DefaultReminderSchedule returns the default escalating backoff schedule (1h -> 3h -> 6h).
func DefaultReminderSchedule() []time.Duration {
	return []time.Duration{1 * time.Hour, 3 * time.Hour, 6 * time.Hour}
}

// Config holds the application configuration loaded from environment variables and .env files.
type Config struct {
	TelegramToken          string          `json:"telegram_token"`
	TelegramChatID         int64           `json:"telegram_chat_id"`
	DataPath               string          `json:"data_path"`
	CheckInterval          time.Duration   `json:"check_interval"`
	MinRoutingScore        float64         `json:"min_routing_score"`
	NymAPIURL              string          `json:"nym_api_url"`
	MaxWorkers             int             `json:"max_workers"`
	LogLevel               string          `json:"log_level"`
	ReminderSchedule       []time.Duration `json:"reminder_schedule"`
	ReminderMinImprovement float64         `json:"reminder_min_improvement"`
	UrgentDropDelta        float64         `json:"urgent_drop_delta"`
}

// Load reads configuration from process environment variables, with fallback to values in .env files.
// Process environment variables always take precedence over .env file entries.
// If no envFiles are passed, it checks for ".env" in the current working directory.
func Load(envFiles ...string) (*Config, error) {
	fileEnv := make(map[string]string)

	if len(envFiles) == 0 {
		if _, err := os.Stat(".env"); err == nil {
			entries, err := parseEnvFile(".env")
			if err != nil {
				return nil, fmt.Errorf("loading .env: %w", err)
			}
			for k, v := range entries {
				fileEnv[k] = v
			}
		}
	} else {
		for _, f := range envFiles {
			if f == "" {
				continue
			}
			entries, err := parseEnvFile(f)
			if err != nil {
				return nil, fmt.Errorf("loading env file %s: %w", f, err)
			}
			for k, v := range entries {
				fileEnv[k] = v
			}
		}
	}

	getEnv := func(keys ...string) string {
		// Process environment takes highest precedence
		for _, k := range keys {
			if v, ok := os.LookupEnv(k); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		// Fallback to loaded env file(s)
		for _, k := range keys {
			if v, ok := fileEnv[k]; ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}

	cfg := &Config{
		DataPath:               DefaultDataPath,
		CheckInterval:          DefaultCheckInterval,
		MinRoutingScore:        DefaultMinRoutingScore,
		NymAPIURL:              DefaultNymAPIURL,
		MaxWorkers:             DefaultMaxWorkers,
		ReminderSchedule:       DefaultReminderSchedule(),
		ReminderMinImprovement: DefaultReminderMinImprovement,
		UrgentDropDelta:        DefaultUrgentDropDelta,
	}

	// Telegram Token
	if token := getEnv("TELEGRAM_BOT_TOKEN", "TELEGRAM_TOKEN", "TOKEN"); token != "" {
		cfg.TelegramToken = token
	}

	// Telegram Chat ID
	if chatIDStr := getEnv("TELEGRAM_CHAT_ID", "CHAT_ID"); chatIDStr != "" {
		chatID, err := strconv.ParseInt(chatIDStr, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid TELEGRAM_CHAT_ID '%s': %w", chatIDStr, err)
		}
		cfg.TelegramChatID = chatID
	}

	// Data Path
	if dataPath := getEnv("DATA_PATH", "STATE_FILE_PATH", "STATE_PATH"); dataPath != "" {
		cfg.DataPath = ResolveDataPath(dataPath)
	}

	// Check Interval
	if intervalStr := getEnv("CHECK_INTERVAL", "INTERVAL"); intervalStr != "" {
		dur, err := ParseDuration(intervalStr)
		if err != nil {
			return nil, fmt.Errorf("invalid CHECK_INTERVAL '%s': must be a valid duration (e.g. 15m) or seconds integer: %w", intervalStr, err)
		}
		cfg.CheckInterval = dur
	}

	// Min Routing Score
	if scoreStr := getEnv("MIN_ROUTING_SCORE", "MIN_SCORE"); scoreStr != "" {
		score, err := strconv.ParseFloat(scoreStr, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid MIN_ROUTING_SCORE '%s': %w", scoreStr, err)
		}
		cfg.MinRoutingScore = score
	}

	// Nym API URL
	if apiURL := getEnv("NYM_API_URL", "API"); apiURL != "" {
		cfg.NymAPIURL = normalizeAPIURL(apiURL)
	}

	// Max Workers
	if workersStr := getEnv("MAX_WORKERS", "WORKERS"); workersStr != "" {
		workers, err := strconv.Atoi(workersStr)
		if err != nil {
			return nil, fmt.Errorf("invalid MAX_WORKERS '%s': %w", workersStr, err)
		}
		cfg.MaxWorkers = workers
	}

	// Log Level
	cfg.LogLevel = DefaultLogLevel
	if lvl := getEnv("LOG_LEVEL", "LEVEL"); lvl != "" {
		cfg.LogLevel = strings.ToUpper(strings.TrimSpace(lvl))
	}

	// Reminder Schedule / Interval
	if remStr := getEnv("REMINDER_INTERVAL", "REMINDER_SCHEDULE"); remStr != "" {
		schedule, err := parseReminderSchedule(remStr)
		if err != nil {
			return nil, fmt.Errorf("invalid REMINDER_INTERVAL '%s': %w", remStr, err)
		}
		cfg.ReminderSchedule = schedule
	}

	// Reminder Min Improvement
	if impStr := getEnv("REMINDER_MIN_IMPROVEMENT"); impStr != "" {
		imp, err := strconv.ParseFloat(impStr, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid REMINDER_MIN_IMPROVEMENT '%s': %w", impStr, err)
		}
		cfg.ReminderMinImprovement = imp
	}

	// Urgent Drop Delta
	if dropStr := getEnv("URGENT_DROP_DELTA"); dropStr != "" {
		drop, err := strconv.ParseFloat(dropStr, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid URGENT_DROP_DELTA '%s': %w", dropStr, err)
		}
		cfg.UrgentDropDelta = drop
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// ParseDurationWithUnit parses a duration string that includes an explicit unit suffix
// (e.g. "30m", "3h", "0.5d", "1d"). Bare numbers without units (including "0") are rejected.
func ParseDurationWithUnit(raw string) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("duration cannot be empty")
	}
	if strings.IndexFunc(s, unicode.IsLetter) == -1 {
		return 0, fmt.Errorf("duration %q requires a unit (e.g. 30m, 12h, 1d)", raw)
	}
	if strings.HasSuffix(s, "d") || strings.HasSuffix(s, "D") {
		numStr := strings.TrimSpace(s[:len(s)-1])
		days, err := strconv.ParseFloat(numStr, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid day duration %q: %w", raw, err)
		}
		ns := days * float64(24*time.Hour)
		if math.IsNaN(ns) || math.IsInf(ns, 0) || ns >= float64(math.MaxInt64) || ns <= float64(math.MinInt64) {
			return 0, fmt.Errorf("day duration %q is out of range", raw)
		}
		return time.Duration(ns), nil
	}
	dur, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: %w", raw, err)
	}
	return dur, nil
}

// ParseDuration parses a Go duration (e.g. "3h", "30m"), day duration (e.g. "1d", "2d"),
// or bare integer seconds (e.g. "900") with overflow protection.
func ParseDuration(raw string) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("duration cannot be empty")
	}
	if dur, err := ParseDurationWithUnit(s); err == nil {
		return dur, nil
	}
	if sec, err := strconv.ParseInt(s, 10, 64); err == nil {
		if sec > math.MaxInt64/int64(time.Second) || sec < math.MinInt64/int64(time.Second) {
			return 0, fmt.Errorf("duration %q overflows", raw)
		}
		return time.Duration(sec) * time.Second, nil
	}
	return 0, fmt.Errorf("invalid duration %q", raw)
}

func parseReminderSchedule(raw string) ([]time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	switch strings.ToLower(trimmed) {
	case "0", "off", "false", "disabled":
		return []time.Duration{}, nil
	}

	parts := strings.Split(trimmed, ",")
	schedule := make([]time.Duration, 0, len(parts))
	for _, p := range parts {
		token := strings.TrimSpace(p)
		if token == "" {
			return nil, errors.New("empty entry in reminder schedule")
		}
		dur, err := ParseDuration(token)
		if err != nil {
			return nil, err
		}
		if dur <= 0 {
			return nil, fmt.Errorf("reminder interval must be positive, got %v", dur)
		}
		schedule = append(schedule, dur)
	}
	if len(schedule) == 0 {
		return nil, errors.New("reminder schedule cannot be empty")
	}
	return schedule, nil
}

// ResolveDataPath normalizes data paths, appending state.json if a directory or extensionless path is given.
func ResolveDataPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return DefaultDataPath
	}
	if strings.HasSuffix(path, "/") || strings.HasSuffix(path, string(os.PathSeparator)) {
		return filepath.Join(path, "state.json")
	}
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		return filepath.Join(path, "state.json")
	}
	if filepath.Ext(path) == "" {
		return filepath.Join(path, "state.json")
	}
	return path
}

// Validate checks that all required configuration fields are set and within acceptable bounds.
func (c *Config) Validate() error {
	if c.TelegramToken == "" {
		return errors.New("TELEGRAM_BOT_TOKEN is required")
	}
	if c.TelegramChatID == 0 {
		return errors.New("TELEGRAM_CHAT_ID is required and cannot be 0")
	}
	if c.DataPath == "" {
		return errors.New("DATA_PATH cannot be empty")
	}
	if c.CheckInterval <= 0 {
		return errors.New("CHECK_INTERVAL must be greater than 0")
	}
	if !(c.MinRoutingScore >= 0.0 && c.MinRoutingScore <= 1.0) {
		return fmt.Errorf("MIN_ROUTING_SCORE must be between 0.0 and 1.0, got %f", c.MinRoutingScore)
	}
	if c.MaxWorkers <= 0 {
		return fmt.Errorf("MAX_WORKERS must be greater than 0, got %d", c.MaxWorkers)
	}
	for i, d := range c.ReminderSchedule {
		if d <= 0 {
			return fmt.Errorf("REMINDER_INTERVAL entry %d must be greater than 0, got %v", i, d)
		}
	}
	if !(c.ReminderMinImprovement >= 0.0 && c.ReminderMinImprovement <= 1.0) {
		return fmt.Errorf("REMINDER_MIN_IMPROVEMENT must be between 0.0 and 1.0, got %f", c.ReminderMinImprovement)
	}
	if !(c.UrgentDropDelta >= 0.0 && c.UrgentDropDelta <= 1.0) {
		return fmt.Errorf("URGENT_DROP_DELTA must be between 0.0 and 1.0, got %f", c.UrgentDropDelta)
	}

	parsedURL, err := url.ParseRequestURI(c.NymAPIURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return fmt.Errorf("NYM_API_URL must be a valid HTTP or HTTPS URL, got '%s'", c.NymAPIURL)
	}

	return nil
}

func normalizeAPIURL(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimSuffix(s, "/")
	if idx := strings.Index(s, "/api/v1"); idx != -1 {
		s = s[:idx]
	}
	return s
}

// parseEnvFile reads a .env key-value file into a map without mutating the process environment.
func parseEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	env := make(map[string]string)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		k, v, ok := ParseEnvLine(scanner.Text())
		if ok {
			env[k] = v
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return env, nil
}

// ParseEnvLine parses a single line of a .env file, supporting inline comments, single/double quotes, and export prefix.
func ParseEnvLine(line string) (key string, val string, ok bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}

	// Handle optional "export " or "export\t" prefix
	if strings.HasPrefix(line, "export") && len(line) > 6 && (line[6] == ' ' || line[6] == '\t') {
		line = strings.TrimSpace(line[6:])
	}

	parts := strings.SplitN(line, "=", 2)
	if len(parts) != 2 {
		return "", "", false
	}

	key = strings.TrimSpace(parts[0])
	if key == "" {
		return "", "", false
	}

	rawVal := strings.TrimSpace(parts[1])
	if rawVal == "" {
		return key, "", true
	}

	// Quoted with double quotes
	if strings.HasPrefix(rawVal, "\"") {
		var sb strings.Builder
		escaped := false
		closed := false
		for i := 1; i < len(rawVal); i++ {
			c := rawVal[i]
			if escaped {
				switch c {
				case 'n':
					sb.WriteByte('\n')
				case 't':
					sb.WriteByte('\t')
				case 'r':
					sb.WriteByte('\r')
				case '\\':
					sb.WriteByte('\\')
				case '"':
					sb.WriteByte('"')
				default:
					sb.WriteByte('\\')
					sb.WriteByte(c)
				}
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				closed = true
				break
			} else {
				sb.WriteByte(c)
			}
		}
		if closed {
			return key, sb.String(), true
		}
		return key, strings.TrimPrefix(rawVal, "\""), true
	}

	// Quoted with single quotes (literal)
	if strings.HasPrefix(rawVal, "'") {
		idx := strings.Index(rawVal[1:], "'")
		if idx != -1 {
			return key, rawVal[1 : 1+idx], true
		}
		return key, strings.TrimPrefix(rawVal, "'"), true
	}

	// Unquoted: strip inline comments starting with '#'
	if idx := strings.Index(rawVal, "#"); idx != -1 {
		rawVal = strings.TrimSpace(rawVal[:idx])
	}

	return key, rawVal, true
}
