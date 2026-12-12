package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gabrielclcardoso/node-bot/internal/config"
	"github.com/gabrielclcardoso/node-bot/internal/model"
	"github.com/gabrielclcardoso/node-bot/internal/nym"
	"github.com/gabrielclcardoso/node-bot/internal/state"
	"github.com/gabrielclcardoso/node-bot/internal/storage"
	"github.com/gabrielclcardoso/node-bot/internal/telegram"
)

var (
	// Version is populated at build time via -ldflags="-X main.Version=...".
	Version = "1.0.0"
)

// checkResult represents the result of querying a single node.
type checkResult struct {
	nodeID uint32
	score  float64
	err    error
}

// App encapsulates dependencies and lifecycle of the Nym monitoring bot service.
type App struct {
	cfg       *config.Config
	store     *storage.Storage
	nymClient *nym.Client
	stateMach *state.Machine
	tgBot     *telegram.Bot
	nowFn     func() time.Time
}

// AppOption configures optional dependencies for App.
type AppOption func(*App)

// WithStorage overrides the default storage engine.
func WithStorage(store *storage.Storage) AppOption {
	return func(a *App) {
		a.store = store
	}
}

// WithNymClient overrides the default Nym API client.
func WithNymClient(client *nym.Client) AppOption {
	return func(a *App) {
		a.nymClient = client
	}
}

// WithStateMachine overrides the default state machine.
func WithStateMachine(mach *state.Machine) AppOption {
	return func(a *App) {
		a.stateMach = mach
	}
}

// WithTelegramBot overrides the default Telegram bot.
func WithTelegramBot(tgBot *telegram.Bot) AppOption {
	return func(a *App) {
		a.tgBot = tgBot
	}
}

// WithClock overrides the clock function used by monitor cycles (defaults to time.Now().UTC()).
func WithClock(fn func() time.Time) AppOption {
	return func(a *App) {
		if fn != nil {
			a.nowFn = fn
		}
	}
}

// NewApp initializes application components and dependencies.
func NewApp(cfg *config.Config, opts ...AppOption) (*App, error) {
	if cfg == nil {
		return nil, errors.New("config cannot be nil")
	}

	app := &App{
		cfg:   cfg,
		nowFn: func() time.Time { return time.Now().UTC() },
	}

	for _, opt := range opts {
		opt(app)
	}

	if app.store == nil {
		store, err := storage.New(cfg.DataPath)
		if err != nil {
			return nil, fmt.Errorf("initializing storage at %s: %w", cfg.DataPath, err)
		}
		app.store = store
	}

	if app.nymClient == nil {
		app.nymClient = nym.NewClient(cfg.NymAPIURL)
	}

	if app.stateMach == nil {
		app.stateMach = state.NewMachine(
			cfg.MinRoutingScore,
			state.WithReminderConfig(state.ReminderConfig{
				Schedule:        cfg.ReminderSchedule,
				MinImprovement:  cfg.ReminderMinImprovement,
				UrgentDropDelta: cfg.UrgentDropDelta,
			}),
		)
	}

	if app.tgBot == nil {
		tgBot, err := telegram.NewBot(cfg, app.store, app.nymClient, app.stateMach)
		if err != nil {
			return nil, fmt.Errorf("initializing Telegram bot: %w", err)
		}
		app.tgBot = tgBot
	}

	return app, nil
}

// Run starts the Telegram polling and background monitoring loop, blocking until ctx is cancelled.
func (a *App) Run(ctx context.Context) error {
	slog.Info("Starting Nym Node Monitoring Bot service", "version", Version)

	if err := a.tgBot.Start(); err != nil {
		return fmt.Errorf("starting Telegram bot polling: %w", err)
	}
	slog.Info("Telegram bot polling started")

	var monitorWg sync.WaitGroup
	monitorWg.Add(1)
	go func() {
		defer monitorWg.Done()
		runMonitorWithClock(ctx, a.cfg, a.store, a.nymClient, a.stateMach, a.tgBot.Notifier(), a.now)
	}()

	// Wait for shutdown signal
	<-ctx.Done()
	slog.Info("Shutdown signal received, initiating graceful shutdown...")

	// Stop Telegram updater and background monitor concurrently
	var shutdownWg sync.WaitGroup
	shutdownWg.Add(1)
	go func() {
		defer shutdownWg.Done()
		if err := a.tgBot.Stop(); err != nil {
			slog.Warn("Error stopping Telegram updater", "error", err)
		} else {
			slog.Info("Telegram updater stopped cleanly")
		}
	}()

	monitorWg.Wait()
	slog.Info("Background monitor stopped cleanly")

	shutdownWg.Wait()

	return nil
}

// CheckOnce runs a single on-demand check cycle over the current watchlist without starting long polling.
func (a *App) CheckOnce(ctx context.Context) ([]state.Event, error) {
	return runCheckCycleAt(ctx, a.cfg, a.store, a.nymClient, a.stateMach, a.tgBot.Notifier(), a.now())
}

func (a *App) now() time.Time {
	if a.nowFn != nil {
		return a.nowFn().UTC()
	}
	return time.Now().UTC()
}

// runMonitor runs the background monitoring loop with initial run and periodic ticker.
func runMonitor(
	ctx context.Context,
	cfg *config.Config,
	store *storage.Storage,
	client *nym.Client,
	mach *state.Machine,
	notifier *telegram.Notifier,
) {
	runMonitorWithClock(ctx, cfg, store, client, mach, notifier, func() time.Time { return time.Now().UTC() })
}

func runMonitorWithClock(
	ctx context.Context,
	cfg *config.Config,
	store *storage.Storage,
	client *nym.Client,
	mach *state.Machine,
	notifier *telegram.Notifier,
	nowFn func() time.Time,
) {
	slog.Info("Background monitor loop started", "interval", cfg.CheckInterval)

	// Execute initial check cycle
	slog.Info("Executing initial health check cycle...")
	if _, err := runCheckCycleAt(ctx, cfg, store, client, mach, notifier, nowFn()); err != nil && !errors.Is(err, context.Canceled) {
		slog.Warn("Initial health check cycle encountered error", "error", err)
	}

	ticker := time.NewTicker(cfg.CheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			slog.Debug("Background monitor received cancellation signal")
			return
		case <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			slog.Debug("Executing periodic health check cycle...")
			if _, err := runCheckCycleAt(ctx, cfg, store, client, mach, notifier, nowFn()); err != nil && !errors.Is(err, context.Canceled) {
				slog.Warn("Periodic health check cycle encountered error", "error", err)
			}
		}
	}
}

type reminderSnapshot struct {
	lastAlertAt    *time.Time
	lastAlertScore float64
	reminderCount  int
}

// runCheckCycle performs one concurrent polling cycle over all nodes in the watchlist,
// updates node states in storage, and dispatches batched alerts for any triggered state events.
func runCheckCycle(
	ctx context.Context,
	cfg *config.Config,
	store *storage.Storage,
	client *nym.Client,
	mach *state.Machine,
	notifier *telegram.Notifier,
) ([]state.Event, error) {
	return runCheckCycleAt(ctx, cfg, store, client, mach, notifier, time.Now().UTC())
}

func runCheckCycleAt(
	ctx context.Context,
	cfg *config.Config,
	store *storage.Storage,
	client *nym.Client,
	mach *state.Machine,
	notifier *telegram.Notifier,
	now time.Time,
) ([]state.Event, error) {
	watchlist := store.GetWatchlist()
	if len(watchlist) == 0 {
		slog.Debug("Watchlist is empty, skipping check cycle")
		return nil, nil
	}

	workers := cfg.MaxWorkers
	if workers <= 0 {
		workers = config.DefaultMaxWorkers
	}
	if workers > len(watchlist) {
		workers = len(watchlist)
	}

	batches := (len(watchlist) + workers - 1) / workers
	minRequiredTime := time.Duration(batches)*10*time.Second + 15*time.Second
	cycleTimeout := cfg.CheckInterval
	if cycleTimeout < minRequiredTime {
		cycleTimeout = minRequiredTime
	}

	cycleCtx, cancel := context.WithTimeout(ctx, cycleTimeout)
	defer cancel()

	results := make([]checkResult, len(watchlist))
	jobs := make(chan int, len(watchlist))
	for i := range watchlist {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if cycleCtx.Err() != nil {
					return
				}
				nodeID := watchlist[idx]
				reqCtx, reqCancel := context.WithTimeout(cycleCtx, 10*time.Second)
				annot, err := client.GetNodeAnnotation(reqCtx, nodeID)
				var score float64
				if err == nil {
					score, err = annot.RoutingScore()
				}
				reqCancel()

				results[idx] = checkResult{
					nodeID: nodeID,
					score:  score,
					err:    err,
				}
			}
		}()
	}
	wg.Wait()

	if cycleCtx.Err() != nil {
		return nil, cycleCtx.Err()
	}

	var events []state.Event
	rollbacks := make(map[uint32]reminderSnapshot)

	err := store.UpdateState(func(s *model.State) {
		for _, res := range results {
			if res.nodeID == 0 {
				continue
			}
			// If node was removed from watchlist while checks were running, do not re-add to nodes map
			if !s.HasWatchlist(res.nodeID) {
				continue
			}

			ns, exists := s.GetNode(res.nodeID)
			if !exists {
				ns = model.NodeState{
					NodeID: res.nodeID,
					State:  model.NodeStateUnknown,
				}
			}
			ev := mach.ProcessCheck(&ns, res.score, res.err, now)
			if ev.Type == state.EventNone {
				var prevAlertAt *time.Time
				if ns.LastAlertAt != nil {
					t := *ns.LastAlertAt
					prevAlertAt = &t
				}
				prevSnap := reminderSnapshot{
					lastAlertAt:    prevAlertAt,
					lastAlertScore: ns.LastAlertScore,
					reminderCount:  ns.ReminderCount,
				}
				ev = mach.EvaluateReminder(&ns, now)
				if ev.Type != state.EventNone {
					rollbacks[res.nodeID] = prevSnap
				}
			}
			s.SetNode(ns)
			if ev.Type != state.EventNone {
				events = append(events, ev)
			}
		}
	})
	if err != nil {
		return events, fmt.Errorf("persisting state after check cycle: %w", err)
	}

	if len(events) > 0 && notifier != nil {
		for _, ev := range events {
			slog.Info("State transition detected",
				"event", ev.Type,
				"node_id", ev.NodeID,
				"score", ev.Score,
				"prev_state", ev.PreviousState,
				"curr_state", ev.CurrentState,
			)
		}
		sendCtx, sendCancel := context.WithTimeout(ctx, 30*time.Second)
		defer sendCancel()
		if err := notifier.SendBatch(sendCtx, events); err != nil {
			slog.Error("Failed to dispatch alert batch", "count", len(events), "error", err)
			if len(rollbacks) > 0 {
				if rbErr := store.UpdateState(func(s *model.State) {
					for nodeID, snap := range rollbacks {
						if !s.HasWatchlist(nodeID) {
							continue
						}
						ns, exists := s.GetNode(nodeID)
						if !exists || (ns.State != model.NodeStateDegraded && ns.State != model.NodeStateUnreachable) {
							continue
						}
						if snap.lastAlertAt != nil {
							t := *snap.lastAlertAt
							ns.LastAlertAt = &t
						} else {
							ns.LastAlertAt = nil
						}
						ns.LastAlertScore = snap.lastAlertScore
						ns.ReminderCount = snap.reminderCount
						s.SetNode(ns)
					}
				}); rbErr != nil {
					slog.Warn("Failed to roll back reminder baseline after dispatch error", "error", rbErr)
				}
			}
		} else {
			slog.Info("Alert batch dispatched successfully", "count", len(events))
		}
	}

	return events, nil
}

func initLogger(lvlStr string) {
	logLevel := slog.LevelInfo
	if lvlStr != "" {
		switch strings.ToUpper(strings.TrimSpace(lvlStr)) {
		case "DEBUG":
			logLevel = slog.LevelDebug
		case "WARN", "WARNING":
			logLevel = slog.LevelWarn
		case "ERROR":
			logLevel = slog.LevelError
		}
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: logLevel,
	}))
	slog.SetDefault(logger)
}

func main() {
	envPath := flag.String("env", "", "Path to custom .env configuration file")
	showVersion := flag.Bool("version", false, "Print binary version and exit")
	checkOnce := flag.Bool("check-once", false, "Run single check cycle over watchlist and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("nym-node-bot version %s\n", Version)
		return
	}

	initLogger(os.Getenv("LOG_LEVEL"))

	var cfg *config.Config
	var err error
	if *envPath != "" {
		cfg, err = config.Load(*envPath)
	} else {
		cfg, err = config.Load()
	}
	if err != nil {
		slog.Error("Failed to load configuration", "error", err)
		os.Exit(1)
	}

	initLogger(cfg.LogLevel)

	slog.Info("Configuration loaded successfully",
		"chat_id", cfg.TelegramChatID,
		"data_path", cfg.DataPath,
		"check_interval", cfg.CheckInterval,
		"min_routing_score", cfg.MinRoutingScore,
		"max_workers", cfg.MaxWorkers,
		"nym_api_url", cfg.NymAPIURL,
		"log_level", cfg.LogLevel,
		"reminder_schedule", cfg.ReminderSchedule,
		"reminder_min_improvement", cfg.ReminderMinImprovement,
		"urgent_drop_delta", cfg.UrgentDropDelta,
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	app, err := NewApp(cfg)
	if err != nil {
		slog.Error("Failed to initialize application", "error", err)
		os.Exit(1)
	}

	if *checkOnce {
		slog.Info("Running single check cycle...")
		events, err := app.CheckOnce(ctx)
		if err != nil {
			slog.Error("Check-once failed", "error", err)
			os.Exit(1)
		}
		slog.Info("Check-once completed successfully", "events_triggered", len(events))
		return
	}

	if err := app.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("Service terminated with error", "error", err)
		os.Exit(1)
	}

	slog.Info("Nym Node Monitoring Bot shut down cleanly")
}
