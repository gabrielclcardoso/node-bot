package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func clearEnv(t *testing.T) {
	t.Helper()
	keys := []string{
		"TELEGRAM_BOT_TOKEN", "TELEGRAM_TOKEN", "TOKEN",
		"TELEGRAM_CHAT_ID", "CHAT_ID",
		"DATA_PATH", "STATE_FILE_PATH", "STATE_PATH",
		"CHECK_INTERVAL", "INTERVAL",
		"MIN_ROUTING_SCORE", "MIN_SCORE",
		"NYM_API_URL", "API",
		"MAX_WORKERS", "WORKERS",
		"LOG_LEVEL", "LEVEL",
		"REMINDER_INTERVAL", "REMINDER_SCHEDULE",
		"REMINDER_MIN_IMPROVEMENT",
		"URGENT_DROP_DELTA",
	}
	for _, k := range keys {
		_ = os.Unsetenv(k)
	}
}

func TestConfigDefaults(t *testing.T) {
	clearEnv(t)
	t.Setenv("TELEGRAM_BOT_TOKEN", "test-token-123")
	t.Setenv("TELEGRAM_CHAT_ID", "123456789")

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.TelegramToken != "test-token-123" {
		t.Errorf("expected token test-token-123, got %s", cfg.TelegramToken)
	}
	if cfg.TelegramChatID != 123456789 {
		t.Errorf("expected chat id 123456789, got %d", cfg.TelegramChatID)
	}
	if cfg.DataPath != DefaultDataPath {
		t.Errorf("expected default data path %s, got %s", DefaultDataPath, cfg.DataPath)
	}
	if cfg.CheckInterval != DefaultCheckInterval {
		t.Errorf("expected default interval %v, got %v", DefaultCheckInterval, cfg.CheckInterval)
	}
	if cfg.MinRoutingScore != DefaultMinRoutingScore {
		t.Errorf("expected default score %f, got %f", DefaultMinRoutingScore, cfg.MinRoutingScore)
	}
	if cfg.NymAPIURL != DefaultNymAPIURL {
		t.Errorf("expected default api %s, got %s", DefaultNymAPIURL, cfg.NymAPIURL)
	}
	if cfg.MaxWorkers != DefaultMaxWorkers {
		t.Errorf("expected default workers %d, got %d", DefaultMaxWorkers, cfg.MaxWorkers)
	}
	if cfg.LogLevel != DefaultLogLevel {
		t.Errorf("expected default log level %s, got %s", DefaultLogLevel, cfg.LogLevel)
	}
	wantSched := DefaultReminderSchedule()
	if len(cfg.ReminderSchedule) != len(wantSched) {
		t.Fatalf("expected default reminder schedule %v, got %v", wantSched, cfg.ReminderSchedule)
	}
	for i := range wantSched {
		if cfg.ReminderSchedule[i] != wantSched[i] {
			t.Errorf("reminder schedule[%d] = %v, want %v", i, cfg.ReminderSchedule[i], wantSched[i])
		}
	}
	if cfg.ReminderMinImprovement != DefaultReminderMinImprovement {
		t.Errorf("expected default min improvement %f, got %f", DefaultReminderMinImprovement, cfg.ReminderMinImprovement)
	}
	if cfg.UrgentDropDelta != DefaultUrgentDropDelta {
		t.Errorf("expected default urgent drop delta %f, got %f", DefaultUrgentDropDelta, cfg.UrgentDropDelta)
	}
}

func TestConfigEnvOverrides(t *testing.T) {
	clearEnv(t)
	t.Setenv("TOKEN", "legacy-token")
	t.Setenv("CHAT_ID", "-987654321")
	t.Setenv("DATA_PATH", "/tmp/state.json")
	t.Setenv("INTERVAL", "30m")
	t.Setenv("MIN_SCORE", "0.90")
	t.Setenv("API", "https://custom-validator.nym.net/api/v1/nym-nodes/annotation/")
	t.Setenv("WORKERS", "5")
	t.Setenv("LOG_LEVEL", "debug")

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.TelegramToken != "legacy-token" {
		t.Errorf("expected token legacy-token, got %s", cfg.TelegramToken)
	}
	if cfg.TelegramChatID != -987654321 {
		t.Errorf("expected chat id -987654321, got %d", cfg.TelegramChatID)
	}
	if cfg.DataPath != "/tmp/state.json" {
		t.Errorf("expected /tmp/state.json, got %s", cfg.DataPath)
	}
	if cfg.CheckInterval != 30*time.Minute {
		t.Errorf("expected 30m, got %v", cfg.CheckInterval)
	}
	if cfg.MinRoutingScore != 0.90 {
		t.Errorf("expected 0.90, got %f", cfg.MinRoutingScore)
	}
	if cfg.NymAPIURL != "https://custom-validator.nym.net" {
		t.Errorf("expected stripped url https://custom-validator.nym.net, got %s", cfg.NymAPIURL)
	}
	if cfg.MaxWorkers != 5 {
		t.Errorf("expected 5 workers, got %d", cfg.MaxWorkers)
	}
	if cfg.LogLevel != "DEBUG" {
		t.Errorf("expected DEBUG log level, got %s", cfg.LogLevel)
	}
}

func TestConfigNumericIntervalSeconds(t *testing.T) {
	clearEnv(t)
	t.Setenv("TELEGRAM_BOT_TOKEN", "valid-token")
	t.Setenv("TELEGRAM_CHAT_ID", "100")
	t.Setenv("CHECK_INTERVAL", "600")

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.CheckInterval != 600*time.Second {
		t.Errorf("expected 600s, got %v", cfg.CheckInterval)
	}
}

func TestConfigLoadFromEnvFile(t *testing.T) {
	clearEnv(t)
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, "test.env")

	content := `
# Telegram configuration
export TELEGRAM_BOT_TOKEN="my-secret-token"
TELEGRAM_CHAT_ID='42'
CHECK_INTERVAL=20m
`
	if err := os.WriteFile(envFile, []byte(content), 0600); err != nil {
		t.Fatalf("failed to write test env: %v", err)
	}

	cfg, err := Load(envFile)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.TelegramToken != "my-secret-token" {
		t.Errorf("expected my-secret-token, got %s", cfg.TelegramToken)
	}
	if cfg.TelegramChatID != 42 {
		t.Errorf("expected chat ID 42, got %d", cfg.TelegramChatID)
	}
	if cfg.CheckInterval != 20*time.Minute {
		t.Errorf("expected 20m, got %v", cfg.CheckInterval)
	}
}

func TestConfigEnvFileInlineCommentsAndQuotes(t *testing.T) {
	clearEnv(t)
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, "advanced.env")

	content := `
# Advanced .env test
export	TELEGRAM_BOT_TOKEN="my#secret#token" # comment with hash
TELEGRAM_CHAT_ID='-100123456789' # group chat ID
CHECK_INTERVAL=12m # interval inline comment
MIN_ROUTING_SCORE=0.92 # minimum score
DATA_PATH=/var/lib/nym-bot # directory without trailing slash
`
	if err := os.WriteFile(envFile, []byte(content), 0600); err != nil {
		t.Fatalf("failed to write test env: %v", err)
	}

	cfg, err := Load(envFile)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.TelegramToken != "my#secret#token" {
		t.Errorf("expected my#secret#token, got %s", cfg.TelegramToken)
	}
	if cfg.TelegramChatID != -100123456789 {
		t.Errorf("expected -100123456789, got %d", cfg.TelegramChatID)
	}
	if cfg.CheckInterval != 12*time.Minute {
		t.Errorf("expected 12m, got %v", cfg.CheckInterval)
	}
	if cfg.MinRoutingScore != 0.92 {
		t.Errorf("expected 0.92, got %f", cfg.MinRoutingScore)
	}
	expectedDataPath := filepath.Join("/var/lib/nym-bot", "state.json")
	if cfg.DataPath != expectedDataPath {
		t.Errorf("expected %s, got %s", expectedDataPath, cfg.DataPath)
	}

	// Verify that os.Environ() was NOT mutated by loading the file
	if v, exists := os.LookupEnv("TELEGRAM_BOT_TOKEN"); exists {
		t.Errorf("expected TELEGRAM_BOT_TOKEN to NOT be set in os.Environ, got %s", v)
	}
}

func TestConfigProcessEnvPrecedenceOverEnvFile(t *testing.T) {
	clearEnv(t)
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, "file.env")

	content := `
TELEGRAM_BOT_TOKEN=file-token
TELEGRAM_CHAT_ID=111
CHECK_INTERVAL=5m
`
	if err := os.WriteFile(envFile, []byte(content), 0600); err != nil {
		t.Fatalf("failed to write test env: %v", err)
	}

	// Set process environment to override file
	t.Setenv("TELEGRAM_BOT_TOKEN", "process-token")
	t.Setenv("CHECK_INTERVAL", "30m")

	cfg, err := Load(envFile)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Process env should override file
	if cfg.TelegramToken != "process-token" {
		t.Errorf("expected process-token, got %s", cfg.TelegramToken)
	}
	if cfg.CheckInterval != 30*time.Minute {
		t.Errorf("expected 30m from process env, got %v", cfg.CheckInterval)
	}
	// Chat ID was only in file, should be loaded from file
	if cfg.TelegramChatID != 111 {
		t.Errorf("expected 111 from file, got %d", cfg.TelegramChatID)
	}
}

func TestConfigValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		token   string
		chatID  string
		score   string
		workers string
		url     string
	}{
		{
			name:   "missing token",
			token:  "",
			chatID: "100",
		},
		{
			name:   "missing chat ID",
			token:  "tok",
			chatID: "",
		},
		{
			name:   "zero chat ID",
			token:  "tok",
			chatID: "0",
		},
		{
			name:   "score below 0",
			token:  "tok",
			chatID: "100",
			score:  "-0.1",
		},
		{
			name:   "score above 1",
			token:  "tok",
			chatID: "100",
			score:  "1.5",
		},
		{
			name:    "workers zero",
			token:   "tok",
			chatID:  "100",
			workers: "0",
		},
		{
			name:   "invalid URL",
			token:  "tok",
			chatID: "100",
			url:    "not-a-valid-url",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			if tc.token != "" {
				t.Setenv("TELEGRAM_BOT_TOKEN", tc.token)
			}
			if tc.chatID != "" {
				t.Setenv("TELEGRAM_CHAT_ID", tc.chatID)
			}
			if tc.score != "" {
				t.Setenv("MIN_ROUTING_SCORE", tc.score)
			}
			if tc.workers != "" {
				t.Setenv("MAX_WORKERS", tc.workers)
			}
			if tc.url != "" {
				t.Setenv("NYM_API_URL", tc.url)
			}

			_, err := Load("")
			if err == nil {
				t.Errorf("expected error for case %q, but got nil", tc.name)
			}
		})
	}
}

func TestReminderConfigParsingAndValidation(t *testing.T) {
	t.Run("escalating schedule and custom thresholds", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("TELEGRAM_BOT_TOKEN", "tok")
		t.Setenv("TELEGRAM_CHAT_ID", "100")
		t.Setenv("REMINDER_INTERVAL", "30m, 2h, 1d")
		t.Setenv("REMINDER_MIN_IMPROVEMENT", "0.02")
		t.Setenv("URGENT_DROP_DELTA", "0.20")

		cfg, err := Load("")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []time.Duration{30 * time.Minute, 2 * time.Hour, 24 * time.Hour}
		if len(cfg.ReminderSchedule) != len(want) {
			t.Fatalf("got schedule %v, want %v", cfg.ReminderSchedule, want)
		}
		for i := range want {
			if cfg.ReminderSchedule[i] != want[i] {
				t.Errorf("schedule[%d] = %v, want %v", i, cfg.ReminderSchedule[i], want[i])
			}
		}
		if cfg.ReminderMinImprovement != 0.02 {
			t.Errorf("ReminderMinImprovement = %f, want 0.02", cfg.ReminderMinImprovement)
		}
		if cfg.UrgentDropDelta != 0.20 {
			t.Errorf("UrgentDropDelta = %f, want 0.20", cfg.UrgentDropDelta)
		}
	})

	t.Run("fixed interval via REMINDER_SCHEDULE alias", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("TELEGRAM_BOT_TOKEN", "tok")
		t.Setenv("TELEGRAM_CHAT_ID", "100")
		t.Setenv("REMINDER_SCHEDULE", "3h")

		cfg, err := Load("")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(cfg.ReminderSchedule) != 1 || cfg.ReminderSchedule[0] != 3*time.Hour {
			t.Errorf("got schedule %v, want [3h]", cfg.ReminderSchedule)
		}
	})

	for _, disableVal := range []string{"0", "off", "OFF", "false", "disabled"} {
		t.Run("disable_"+disableVal, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("TELEGRAM_BOT_TOKEN", "tok")
			t.Setenv("TELEGRAM_CHAT_ID", "100")
			t.Setenv("REMINDER_INTERVAL", disableVal)

			cfg, err := Load("")
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", disableVal, err)
			}
			if len(cfg.ReminderSchedule) != 0 {
				t.Errorf("expected empty schedule for %q, got %v", disableVal, cfg.ReminderSchedule)
			}
		})
	}

	invalidCases := []struct {
		name string
		env  map[string]string
	}{
		{"invalid duration", map[string]string{"REMINDER_INTERVAL": "abc"}},
		{"negative interval", map[string]string{"REMINDER_INTERVAL": "-1h"}},
		{"zero entry in list", map[string]string{"REMINDER_INTERVAL": "1h,0"}},
		{"trailing comma", map[string]string{"REMINDER_INTERVAL": "1h,"}},
		{"min improvement negative", map[string]string{"REMINDER_MIN_IMPROVEMENT": "-0.01"}},
		{"min improvement > 1", map[string]string{"REMINDER_MIN_IMPROVEMENT": "1.2"}},
		{"min improvement NaN", map[string]string{"REMINDER_MIN_IMPROVEMENT": "NaN"}},
		{"min improvement Inf", map[string]string{"REMINDER_MIN_IMPROVEMENT": "+Inf"}},
		{"urgent drop negative", map[string]string{"URGENT_DROP_DELTA": "-0.1"}},
		{"urgent drop > 1", map[string]string{"URGENT_DROP_DELTA": "1.5"}},
		{"urgent drop NaN", map[string]string{"URGENT_DROP_DELTA": "NaN"}},
		{"urgent drop Inf", map[string]string{"URGENT_DROP_DELTA": "-Inf"}},
		{"min score NaN", map[string]string{"MIN_ROUTING_SCORE": "NaN"}},
		{"min score Inf", map[string]string{"MIN_ROUTING_SCORE": "+Inf"}},
		{"check interval overflow", map[string]string{"CHECK_INTERVAL": "20000000000"}},
		{"reminder interval overflow", map[string]string{"REMINDER_INTERVAL": "106752d"}},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("TELEGRAM_BOT_TOKEN", "tok")
			t.Setenv("TELEGRAM_CHAT_ID", "100")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if _, err := Load(""); err == nil {
				t.Errorf("expected error for %s, got nil", tc.name)
			}
		})
	}

	t.Run("explicit zero boundaries allowed", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("TELEGRAM_BOT_TOKEN", "tok")
		t.Setenv("TELEGRAM_CHAT_ID", "100")
		t.Setenv("REMINDER_MIN_IMPROVEMENT", "0")
		t.Setenv("URGENT_DROP_DELTA", "0")

		cfg, err := Load("")
		if err != nil {
			t.Fatalf("unexpected error for zero bounds: %v", err)
		}
		if cfg.ReminderMinImprovement != 0 || cfg.UrgentDropDelta != 0 {
			t.Errorf("expected zero values, got minImp=%f drop=%f", cfg.ReminderMinImprovement, cfg.UrgentDropDelta)
		}
	})
}

func TestParseDurationAndWithUnit(t *testing.T) {
	validWithUnit := []struct {
		in   string
		want time.Duration
	}{
		{"0.5d", 12 * time.Hour},
		{"1D", 24 * time.Hour},
		{"3h", 3 * time.Hour},
		{"45m", 45 * time.Minute},
	}
	for _, tc := range validWithUnit {
		got, err := ParseDurationWithUnit(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseDurationWithUnit(%q) = (%v, %v), want (%v, nil)", tc.in, got, err, tc.want)
		}
		got2, err2 := ParseDuration(tc.in)
		if err2 != nil || got2 != tc.want {
			t.Errorf("ParseDuration(%q) = (%v, %v), want (%v, nil)", tc.in, got2, err2, tc.want)
		}
	}

	// Bare seconds work in ParseDuration, rejected in ParseDurationWithUnit
	if got, err := ParseDuration("900"); err != nil || got != 900*time.Second {
		t.Errorf("ParseDuration(\"900\") = (%v, %v), want 900s", got, err)
	}
	if _, err := ParseDurationWithUnit("900"); err == nil {
		t.Errorf("expected ParseDurationWithUnit(\"900\") to fail")
	}
	if _, err := ParseDurationWithUnit("0"); err == nil {
		t.Errorf("expected ParseDurationWithUnit(\"0\") to fail")
	}

	bad := []string{"", "   ", "NaNd", "+Infd", "-Infd", "106752d", "20000000000", "-20000000000"}
	for _, in := range bad {
		if _, err := ParseDuration(in); err == nil {
			t.Errorf("expected ParseDuration(%q) to fail", in)
		}
		if _, err := ParseDurationWithUnit(in); err == nil {
			t.Errorf("expected ParseDurationWithUnit(%q) to fail", in)
		}
	}
}
