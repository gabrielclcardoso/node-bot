package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/gabrielclcardoso/node-bot/internal/config"
	"github.com/gabrielclcardoso/node-bot/internal/model"
	"github.com/gabrielclcardoso/node-bot/internal/nym"
	"github.com/gabrielclcardoso/node-bot/internal/state"
	"github.com/gabrielclcardoso/node-bot/internal/storage"
	"github.com/gabrielclcardoso/node-bot/internal/telegram"
)

type mockTgClient struct {
	mu       sync.Mutex
	messages []string
	sendErr  error
}

func (m *mockTgClient) RequestWithContext(ctx context.Context, token string, method string, params map[string]any, opts *gotgbot.RequestOpts) (json.RawMessage, error) {
	m.mu.Lock()
	if method == "sendMessage" {
		if m.sendErr != nil {
			err := m.sendErr
			m.mu.Unlock()
			return nil, err
		}
		if text, ok := params["text"].(string); ok {
			m.messages = append(m.messages, text)
		}
		m.mu.Unlock()
		return json.RawMessage(`{"message_id":1,"date":123456789,"chat":{"id":12345,"type":"private"}}`), nil
	}
	if method == "deleteWebhook" {
		m.mu.Unlock()
		return json.RawMessage(`true`), nil
	}
	if method == "getUpdates" {
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(15 * time.Millisecond):
			return json.RawMessage(`[]`), nil
		}
	}
	m.mu.Unlock()
	return json.RawMessage(`{}`), nil
}

func (m *mockTgClient) GetAPIURL(opts *gotgbot.RequestOpts) string {
	return "http://localhost"
}

func (m *mockTgClient) FileURL(token string, tgFilePath string, opts *gotgbot.RequestOpts) string {
	return "http://localhost/file"
}

func (m *mockTgClient) setSendError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sendErr = err
}

func (m *mockTgClient) getMessages() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	copied := make([]string, len(m.messages))
	copy(copied, m.messages)
	return copied
}

func setupTestApp(t *testing.T, nymHandler http.Handler) (*App, *mockTgClient, *httptest.Server) {
	t.Helper()

	server := httptest.NewServer(nymHandler)
	tmpDir := t.TempDir()
	stateFile := filepath.Join(tmpDir, "state.json")

	cfg := &config.Config{
		TelegramToken:   "dummy_token",
		TelegramChatID:  12345,
		DataPath:        stateFile,
		CheckInterval:   50 * time.Millisecond,
		MinRoutingScore: 0.95,
		NymAPIURL:       server.URL,
		MaxWorkers:      2,
	}

	store, err := storage.New(cfg.DataPath)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	client := nym.NewClient(server.URL)
	mach := state.NewMachine(cfg.MinRoutingScore)

	mockClient := &mockTgClient{}
	tgBotAPI := &gotgbot.Bot{
		BotClient: mockClient,
		User: gotgbot.User{
			Id:        12345,
			IsBot:     true,
			FirstName: "TestBot",
			Username:  "test_bot",
		},
	}

	dispatcher := ext.NewDispatcher(&ext.DispatcherOpts{})
	updater := ext.NewUpdater(dispatcher, nil)

	tgBot, err := telegram.NewBot(cfg, store, client, mach,
		telegram.WithTgBot(tgBotAPI),
		telegram.WithDispatcher(dispatcher),
		telegram.WithUpdater(updater),
	)
	if err != nil {
		t.Fatalf("failed to create telegram bot: %v", err)
	}

	app, err := NewApp(cfg,
		WithStorage(store),
		WithNymClient(client),
		WithStateMachine(mach),
		WithTelegramBot(tgBot),
	)
	if err != nil {
		t.Fatalf("failed to create app: %v", err)
	}

	return app, mockClient, server
}

func TestRunCheckCycleEmptyWatchlist(t *testing.T) {
	mux := http.NewServeMux()
	app, mockTg, server := setupTestApp(t, mux)
	defer server.Close()

	ctx := context.Background()
	events, err := runCheckCycle(ctx, app.cfg, app.store, app.nymClient, app.stateMach, app.tgBot.Notifier())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("expected 0 events, got %d", len(events))
	}
	if len(mockTg.getMessages()) != 0 {
		t.Fatalf("expected no messages sent for empty watchlist")
	}
}

func TestRunCheckCycleTransitionsAndAlerts(t *testing.T) {
	var nodeScore atomic.Value
	nodeScore.Store(0.99) // Initially healthy

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/nym-nodes/annotation/100", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{
			"node_id": 100,
			"annotation": {
				"detailed_performance": {
					"routing_score": {
						"score": %f
					}
				}
			}
		}`, nodeScore.Load().(float64))
	})

	app, mockTg, server := setupTestApp(t, mux)
	defer server.Close()

	// Add node 100 to watchlist
	if err := app.store.AddWatchlistNode(100); err != nil {
		t.Fatalf("failed to add node to watchlist: %v", err)
	}

	ctx := context.Background()

	// Cycle 1: Score 0.99 -> Initial transition UNKNOWN -> HEALTHY (no alert)
	events, err := runCheckCycle(ctx, app.cfg, app.store, app.nymClient, app.stateMach, app.tgBot.Notifier())
	if err != nil {
		t.Fatalf("cycle 1 failed: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("cycle 1: expected 0 events, got %d", len(events))
	}
	ns, exists := app.store.GetNodeState(100)
	if !exists || ns.State != model.NodeStateHealthy {
		t.Fatalf("expected node to be HEALTHY, got %+v", ns)
	}

	// Degrade score: 0.80 (< 0.95)
	nodeScore.Store(0.80)

	// Cycle 2: 1st degraded check (hysteresis requires 2 checks) -> no alert yet
	events, err = runCheckCycle(ctx, app.cfg, app.store, app.nymClient, app.stateMach, app.tgBot.Notifier())
	if err != nil {
		t.Fatalf("cycle 2 failed: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("cycle 2: expected 0 events (hysteresis pending), got %d", len(events))
	}

	// Cycle 3: 2nd degraded check -> transitions to DEGRADED and triggers ALERT_DEGRADED
	events, err = runCheckCycle(ctx, app.cfg, app.store, app.nymClient, app.stateMach, app.tgBot.Notifier())
	if err != nil {
		t.Fatalf("cycle 3 failed: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("cycle 3: expected 1 event, got %d", len(events))
	}
	if events[0].Type != state.EventDegraded {
		t.Fatalf("expected EventDegraded, got %s", events[0].Type)
	}

	// Verify alert was dispatched to Telegram
	msgs := mockTg.getMessages()
	if len(msgs) != 1 {
		t.Fatalf("expected 1 telegram alert dispatched, got %d", len(msgs))
	}
	if !strings.Contains(msgs[0], "DEGRADED") || !strings.Contains(msgs[0], "100") {
		t.Fatalf("expected alert message to mention node 100 DEGRADED, got: %s", msgs[0])
	}

	// Recover score: 0.98 (>= 0.95)
	nodeScore.Store(0.98)

	// Cycle 4: 1st healthy check -> still waiting for hysteresis recovery
	events, err = runCheckCycle(ctx, app.cfg, app.store, app.nymClient, app.stateMach, app.tgBot.Notifier())
	if err != nil {
		t.Fatalf("cycle 4 failed: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("cycle 4: expected 0 events on first healthy recovery check, got %d", len(events))
	}

	// Cycle 5: 2nd healthy check -> transitions to HEALTHY and triggers ALERT_RECOVERED
	events, err = runCheckCycle(ctx, app.cfg, app.store, app.nymClient, app.stateMach, app.tgBot.Notifier())
	if err != nil {
		t.Fatalf("cycle 5 failed: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("cycle 5: expected 1 recovery event, got %d", len(events))
	}
	if events[0].Type != state.EventRecovered {
		t.Fatalf("expected EventRecovered, got %s", events[0].Type)
	}

	msgs = mockTg.getMessages()
	if len(msgs) != 2 {
		t.Fatalf("expected 2 telegram alerts total, got %d", len(msgs))
	}
	if !strings.Contains(msgs[1], "RECOVERED") || !strings.Contains(msgs[1], "100") {
		t.Fatalf("expected recovery alert message, got: %s", msgs[1])
	}
}

func TestRunCheckCycleDeletedNodeNotResurrected(t *testing.T) {
	var (
		app      *App
		removeMu sync.Mutex
	)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/nym-nodes/annotation/200", func(w http.ResponseWriter, r *http.Request) {
		removeMu.Lock()
		if app != nil {
			_ = app.store.RemoveWatchlistNode(200)
		}
		removeMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"node_id":200,"annotation":{"detailed_performance":{"routing_score":{"score":0.99}}}}`)
	})
	mux.HandleFunc("/api/v1/nym-nodes/annotation/201", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"node_id":201,"annotation":{"detailed_performance":{"routing_score":{"score":0.99}}}}`)
	})

	var server *httptest.Server
	app, _, server = setupTestApp(t, mux)
	defer server.Close()

	if err := app.store.AddWatchlistNode(200); err != nil {
		t.Fatalf("failed to add node 200: %v", err)
	}
	if err := app.store.AddWatchlistNode(201); err != nil {
		t.Fatalf("failed to add node 201: %v", err)
	}

	// runCheckCycle starts with [200, 201]. While node 200 is being fetched,
	// it gets removed from the watchlist. runCheckCycle should not re-add node 200 to nodes map.
	_, err := runCheckCycle(context.Background(), app.cfg, app.store, app.nymClient, app.stateMach, app.tgBot.Notifier())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	st := app.store.GetState()
	if _, exists := st.GetNode(200); exists {
		t.Fatalf("node 200 was resurrected into state after being removed from watchlist")
	}
	if _, exists := st.GetNode(201); !exists {
		t.Fatalf("expected node 201 to be present in state")
	}
}

func TestAppRunGracefulShutdown(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/nym-nodes/annotation/700", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"node_id":700,"annotation":{"detailed_performance":{"routing_score":{"score":0.99}}}}`)
	})

	app, _, server := setupTestApp(t, mux)
	defer server.Close()

	if err := app.store.AddWatchlistNode(700); err != nil {
		t.Fatalf("failed to add node 700: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)
	go func() {
		errCh <- app.Run(ctx)
	}()

	// Allow app.Run to initialize polling and run initial check cycle
	time.Sleep(100 * time.Millisecond)

	// Initiate graceful shutdown
	cancel()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("app.Run returned unexpected error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("app.Run did not cleanly terminate within 3 seconds")
	}

	// Verify node 700 state was processed and saved
	ns, exists := app.store.GetNodeState(700)
	if !exists || ns.State != model.NodeStateHealthy {
		t.Fatalf("expected node 700 to be HEALTHY after app.Run startup, got %+v", ns)
	}
}

func TestRunCheckCycleContextCancellation(t *testing.T) {
	// Slow handler that blocks until context is cancelled
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/nym-nodes/annotation/300", func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})

	app, _, server := setupTestApp(t, mux)
	defer server.Close()

	_ = app.store.AddWatchlistNode(300)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	_, err := runCheckCycle(ctx, app.cfg, app.store, app.nymClient, app.stateMach, app.tgBot.Notifier())
	if err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("expected context canceled error, got: %v", err)
	}
}

func TestRunMonitorGracefulCancellation(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/nym-nodes/annotation/400", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"node_id":400,"annotation":{"detailed_performance":{"routing_score":{"score":0.99}}}}`)
	})

	app, _, server := setupTestApp(t, mux)
	defer server.Close()

	_ = app.store.AddWatchlistNode(400)

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()

	done := make(chan struct{})
	go func() {
		runMonitor(ctx, app.cfg, app.store, app.nymClient, app.stateMach, app.tgBot.Notifier())
		close(done)
	}()

	select {
	case <-done:
		// Succeeded in exiting cleanly
	case <-time.After(1 * time.Second):
		t.Fatal("runMonitor did not stop within timeout upon context cancellation")
	}
}

func TestCheckOnce(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/nym-nodes/annotation/500", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"node_id":500,"annotation":{"detailed_performance":{"routing_score":{"score":0.99}}}}`)
	})

	app, _, server := setupTestApp(t, mux)
	defer server.Close()

	_ = app.store.AddWatchlistNode(500)

	events, err := app.CheckOnce(context.Background())
	if err != nil {
		t.Fatalf("CheckOnce failed: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("expected 0 events, got %d", len(events))
	}

	ns, ok := app.store.GetNodeState(500)
	if !ok || ns.State != model.NodeStateHealthy {
		t.Fatalf("expected node 500 to be HEALTHY after CheckOnce, got %+v", ns)
	}
}

func TestDeployFilesVerification(t *testing.T) {
	// 1. Verify deploy/nym-bot.service
	serviceContent, err := os.ReadFile("../../deploy/nym-bot.service")
	if err != nil {
		t.Fatalf("failed to read deploy/nym-bot.service: %v", err)
	}
	svcStr := string(serviceContent)

	requiredServiceDirectives := []string{
		"[Unit]",
		"Description=Nym Node Monitoring Telegram Bot (Go)",
		"After=network-online.target",
		"[Service]",
		"User=nymbot",
		"Group=nymbot",
		"EnvironmentFile=/etc/nym-bot/nym-bot.env",
		"ExecStart=/usr/local/bin/nym-node-bot",
		"MemoryMax=28M",
		"MemoryHigh=22M",
		"CPUQuota=15%",
		`Environment="GOMEMLIMIT=16MiB"`,
		`Environment="GOGC=50"`,
		"Restart=on-failure",
		"StateDirectory=nym-bot",
		"WorkingDirectory=/var/lib/nym-bot",
		"[Install]",
		"WantedBy=multi-user.target",
	}

	for _, dir := range requiredServiceDirectives {
		if !strings.Contains(svcStr, dir) {
			t.Errorf("deploy/nym-bot.service missing directive: %s", dir)
		}
	}

	// 2. Verify deploy/nym-bot.env.example
	envContent, err := os.ReadFile("../../deploy/nym-bot.env.example")
	if err != nil {
		t.Fatalf("failed to read deploy/nym-bot.env.example: %v", err)
	}
	envStr := string(envContent)

	requiredEnvKeys := []string{
		"TELEGRAM_BOT_TOKEN",
		"TELEGRAM_CHAT_ID",
		"DATA_PATH",
		"CHECK_INTERVAL",
		"MIN_ROUTING_SCORE",
		"REMINDER_INTERVAL",
		"REMINDER_MIN_IMPROVEMENT",
		"URGENT_DROP_DELTA",
		"NYM_API_URL",
		"MAX_WORKERS",
		"LOG_LEVEL",
	}

	for _, k := range requiredEnvKeys {
		if !strings.Contains(envStr, k) {
			t.Errorf("deploy/nym-bot.env.example missing key: %s", k)
		}
	}

	// 3. Verify deploy/nym-bot.env.example can be loaded via config.Load
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	t.Setenv("TELEGRAM_CHAT_ID", "")
	t.Setenv("DATA_PATH", "")
	t.Setenv("CHECK_INTERVAL", "")
	t.Setenv("MIN_ROUTING_SCORE", "")
	t.Setenv("REMINDER_INTERVAL", "")
	t.Setenv("REMINDER_SCHEDULE", "")
	t.Setenv("REMINDER_MIN_IMPROVEMENT", "")
	t.Setenv("URGENT_DROP_DELTA", "")
	t.Setenv("NYM_API_URL", "")
	t.Setenv("MAX_WORKERS", "")
	t.Setenv("LOG_LEVEL", "")

	cfg, err := config.Load("../../deploy/nym-bot.env.example")
	if err != nil {
		t.Fatalf("config.Load failed to parse deploy/nym-bot.env.example: %v", err)
	}
	if cfg.TelegramChatID != 123456789 {
		t.Errorf("expected parsed chat ID 123456789, got %d", cfg.TelegramChatID)
	}
	if cfg.MinRoutingScore != 0.95 {
		t.Errorf("expected min routing score 0.95, got %f", cfg.MinRoutingScore)
	}
	if cfg.CheckInterval != 15*time.Minute {
		t.Errorf("expected check interval 15m, got %v", cfg.CheckInterval)
	}
	if cfg.LogLevel != "INFO" {
		t.Errorf("expected log level INFO, got %s", cfg.LogLevel)
	}
}

func TestBinaryCLIExecution(t *testing.T) {
	binPath := filepath.Join("..", "..", "nym-node-bot")
	if _, err := os.Stat(binPath); os.IsNotExist(err) {
		tmpBin := filepath.Join(t.TempDir(), "nym-node-bot-test")
		buildCmd := exec.Command("go", "build", "-trimpath", "-o", tmpBin, ".")
		buildOut, buildErr := buildCmd.CombinedOutput()
		if buildErr != nil {
			t.Fatalf("failed to build test binary: %v, out: %s", buildErr, string(buildOut))
		}
		binPath = tmpBin
	}

	// 1. Test -version
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath, "-version")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("running -version failed: %v, out: %s", err, string(out))
	}
	if !strings.Contains(string(out), "nym-node-bot version") {
		t.Fatalf("expected version output, got: %s", string(out))
	}

	// 2. Test execution without required config fails with exit code 1
	cmd = exec.CommandContext(ctx, binPath)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")} // isolated env without TELEGRAM_*
	out, err = cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected failure when running without required env, got success: %s", string(out))
	}
	if !strings.Contains(string(out), "TELEGRAM_BOT_TOKEN is required") {
		t.Fatalf("expected TELEGRAM_BOT_TOKEN error, got: %s", string(out))
	}
}

func TestRunCheckCycleRemindersMuteAndRecovery(t *testing.T) {
	var nodeScore atomic.Value
	nodeScore.Store(0.80)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/nym-nodes/annotation/100", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"node_id": 100,
			"annotation": {
				"last_24h_performance": "%.2f",
				"current_role": "entry"
			}
		}`, nodeScore.Load().(float64))
	})

	app, mockTg, server := setupTestApp(t, mux)
	defer server.Close()

	if err := app.store.AddWatchlistNode(100); err != nil {
		t.Fatalf("failed to add node: %v", err)
	}

	// Seed node in DEGRADED state with an expired LastAlertAt so next check cycle fires a reminder
	past := time.Now().UTC().Add(-2 * time.Hour)
	if err := app.store.UpdateNodeState(100, func(ns *model.NodeState) {
		ns.State = model.NodeStateDegraded
		ns.LastScore = 0.80
		ns.ConsecutiveDegraded = 2
		ns.DegradedSince = &past
		ns.LastAlertAt = &past
		ns.LastAlertScore = 0.80
	}); err != nil {
		t.Fatalf("failed to seed degraded node: %v", err)
	}

	ctx := context.Background()

	// 1. Cycle dispatches STILL DEGRADED reminder
	events, err := runCheckCycle(ctx, app.cfg, app.store, app.nymClient, app.stateMach, app.tgBot.Notifier())
	if err != nil {
		t.Fatalf("reminder cycle failed: %v", err)
	}
	if len(events) != 1 || events[0].Type != state.EventStillDegraded {
		t.Fatalf("expected 1 EventStillDegraded, got %+v", events)
	}
	if msgs := mockTg.getMessages(); len(msgs) != 1 || !strings.Contains(msgs[0], "STILL DEGRADED") {
		t.Fatalf("expected STILL DEGRADED message, got %v", msgs)
	}

	// 2. Mute node and backdate LastAlertAt: cycle must suppress reminder
	expired := time.Now().UTC().Add(-10 * time.Hour)
	futureMute := time.Now().UTC().Add(4 * time.Hour)
	_ = app.store.UpdateNodeState(100, func(ns *model.NodeState) {
		ns.LastAlertAt = &expired
		ns.MutedUntil = &futureMute
	})
	events, err = runCheckCycle(ctx, app.cfg, app.store, app.nymClient, app.stateMach, app.tgBot.Notifier())
	if err != nil {
		t.Fatalf("muted cycle failed: %v", err)
	}
	if len(events) != 0 || len(mockTg.getMessages()) != 1 {
		t.Fatalf("expected muted node to suppress reminder, events=%+v msgs=%d", events, len(mockTg.getMessages()))
	}

	// 3. Two healthy checks recover node and clear MutedUntil
	nodeScore.Store(0.99)
	_, _ = runCheckCycle(ctx, app.cfg, app.store, app.nymClient, app.stateMach, app.tgBot.Notifier())
	events, err = runCheckCycle(ctx, app.cfg, app.store, app.nymClient, app.stateMach, app.tgBot.Notifier())
	if err != nil {
		t.Fatalf("recovery cycle failed: %v", err)
	}
	if len(events) != 1 || events[0].Type != state.EventRecovered {
		t.Fatalf("expected EventRecovered, got %+v", events)
	}
	ns, _ := app.store.GetNodeState(100)
	if ns.MutedUntil != nil || ns.AckedUntilRecovery || ns.LastAlertAt != nil || ns.ReminderCount != 0 {
		t.Fatalf("expected recovery to clear mute and reminder metadata, got %+v", ns)
	}
}

func TestNewAppDefaultStateMachineWiring(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := &config.Config{
		TelegramToken:          "123:TEST",
		TelegramChatID:         12345,
		DataPath:               filepath.Join(tmpDir, "state.json"),
		CheckInterval:          15 * time.Minute,
		MinRoutingScore:        0.92,
		NymAPIURL:              "http://localhost",
		MaxWorkers:             2,
		ReminderSchedule:       []time.Duration{2 * time.Hour, 4 * time.Hour},
		ReminderMinImprovement: 0.03,
		UrgentDropDelta:        0.20,
	}

	mockClient := &mockTgClient{}
	tgBotAPI := &gotgbot.Bot{
		BotClient: mockClient,
		User:      gotgbot.User{Id: 12345, IsBot: true, Username: "test_bot"},
	}
	tgBot, err := telegram.NewBot(cfg, mustNewStorage(t, cfg.DataPath), nym.NewClient(cfg.NymAPIURL), nil, telegram.WithTgBot(tgBotAPI))
	if err != nil {
		t.Fatalf("failed to create telegram bot: %v", err)
	}

	app, err := NewApp(cfg, WithStorage(tgBot.Storage()), WithNymClient(tgBot.NymClient()), WithTelegramBot(tgBot))
	if err != nil {
		t.Fatalf("NewApp failed: %v", err)
	}

	if app.stateMach.MinRoutingScore != 0.92 ||
		app.stateMach.ReminderMinImprovement != 0.03 ||
		app.stateMach.UrgentDropDelta != 0.20 ||
		len(app.stateMach.ReminderSchedule) != 2 ||
		app.stateMach.ReminderSchedule[0] != 2*time.Hour {
		t.Fatalf("NewApp did not propagate config to default state machine: %+v", app.stateMach)
	}
}

func mustNewStorage(t *testing.T, path string) *storage.Storage {
	t.Helper()
	st, err := storage.New(path)
	if err != nil {
		t.Fatalf("storage.New failed: %v", err)
	}
	return st
}

func TestRunCheckCycleRollbackAndUrgentAndUnreachableReminders(t *testing.T) {
	var mode atomic.Value
	mode.Store("degraded_85")

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/nym-nodes/annotation/100", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch mode.Load().(string) {
		case "degraded_85":
			_, _ = fmt.Fprint(w, `{"node_id": 100, "annotation": {"last_24h_performance": "0.85", "current_role": "entry"}}`)
		case "urgent_60":
			_, _ = fmt.Fprint(w, `{"node_id": 100, "annotation": {"last_24h_performance": "0.60", "current_role": "entry"}}`)
		case "error":
			http.Error(w, "unavailable", http.StatusNotFound)
		}
	})
	mux.HandleFunc("/api/v1/nym-nodes/annotation/200", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "timeout", http.StatusServiceUnavailable)
	})

	app, mockTg, server := setupTestApp(t, mux)
	defer server.Close()

	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	app.nowFn = func() time.Time { return now }

	_ = app.store.AddWatchlistNode(100)
	_ = app.store.AddWatchlistNode(200)

	ctx := context.Background()

	// Seed node 100 DEGRADED at 0.85 and node 200 UNREACHABLE
	_ = app.store.UpdateNodeState(100, func(ns *model.NodeState) {
		ns.State = model.NodeStateDegraded
		ns.LastScore = 0.85
		ns.ConsecutiveDegraded = 2
		ns.DegradedSince = &now
		ns.LastAlertAt = &now
		ns.LastAlertScore = 0.85
	})
	_ = app.store.UpdateNodeState(200, func(ns *model.NodeState) {
		ns.State = model.NodeStateUnreachable
		ns.ConsecutiveUnreachable = 3
		ns.DegradedSince = &now
		ns.LastAlertAt = &now
	})

	// 1. Advance 1h with failing Telegram SendBatch: reminders should roll back
	now = now.Add(1 * time.Hour)
	mockTg.setSendError(errors.New("telegram 429"))
	_, _ = app.CheckOnce(ctx)

	ns100, _ := app.store.GetNodeState(100)
	ns200, _ := app.store.GetNodeState(200)
	if ns100.ReminderCount != 0 || ns200.ReminderCount != 0 {
		t.Fatalf("expected rollback of ReminderCount on SendBatch failure, got 100=%d 200=%d", ns100.ReminderCount, ns200.ReminderCount)
	}

	// 2. Telegram recovers on next check: node 100 urgent drop (0.85 -> 0.60) + node 200 STILL UNREACHABLE retry
	mockTg.setSendError(nil)
	mode.Store("urgent_60")
	now = now.Add(15 * time.Minute)
	events, err := app.CheckOnce(ctx)
	if err != nil {
		t.Fatalf("CheckOnce failed: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 events (urgent drop + unreachable reminder), got %+v", events)
	}
	msgs := mockTg.getMessages()
	if len(msgs) != 1 || !strings.Contains(msgs[0], "SCORE DROP") || !strings.Contains(msgs[0], "STILL UNREACHABLE") {
		t.Fatalf("expected batched SCORE DROP + STILL UNREACHABLE alert, got: %v", msgs)
	}
}
