package telegram

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers"
	"github.com/gabrielclcardoso/node-bot/internal/config"
	"github.com/gabrielclcardoso/node-bot/internal/nym"
	"github.com/gabrielclcardoso/node-bot/internal/state"
	"github.com/gabrielclcardoso/node-bot/internal/storage"
)

// Option configures optional parameters for the Bot instance.
type Option func(*Bot)

// WithTgBot allows injecting a pre-configured or mock gotgbot.Bot instance.
func WithTgBot(b *gotgbot.Bot) Option {
	return func(bot *Bot) {
		bot.tgBot = b
	}
}

// WithDispatcher allows injecting a custom or mock ext.Dispatcher instance.
func WithDispatcher(d *ext.Dispatcher) Option {
	return func(bot *Bot) {
		bot.dispatcher = d
	}
}

// WithUpdater allows injecting a custom or mock ext.Updater instance.
func WithUpdater(u *ext.Updater) Option {
	return func(bot *Bot) {
		bot.updater = u
	}
}

// WithClock overrides the clock function used by handlers (defaults to time.Now().UTC()).
func WithClock(fn func() time.Time) Option {
	return func(bot *Bot) {
		if fn != nil {
			bot.nowFn = fn
		}
	}
}

// Bot encapsulates Telegram communication, gotgbot dispatcher lifecycle, and command handlers.
type Bot struct {
	cfg          *config.Config
	storage      *storage.Storage
	nymClient    *nym.Client
	stateMach    *state.Machine
	tgBot        *gotgbot.Bot
	updater      *ext.Updater
	dispatcher   *ext.Dispatcher
	notifier     *Notifier
	nowFn        func() time.Time
	handlersOnce sync.Once
}

// NewBot initializes the gotgbot telegram integration and registers all command handlers.
func NewBot(cfg *config.Config, store *storage.Storage, client *nym.Client, mach *state.Machine, opts ...Option) (*Bot, error) {
	if cfg == nil {
		return nil, errors.New("config cannot be nil")
	}
	if store == nil {
		return nil, errors.New("storage cannot be nil")
	}
	if client == nil {
		return nil, errors.New("nymClient cannot be nil")
	}
	if mach == nil {
		mach = state.NewMachine(
			cfg.MinRoutingScore,
			state.WithReminderConfig(state.ReminderConfig{
				Schedule:        cfg.ReminderSchedule,
				MinImprovement:  cfg.ReminderMinImprovement,
				UrgentDropDelta: cfg.UrgentDropDelta,
			}),
		)
	}

	bot := &Bot{
		cfg:       cfg,
		storage:   store,
		nymClient: client,
		stateMach: mach,
		nowFn:     func() time.Time { return time.Now().UTC() },
	}

	for _, opt := range opts {
		opt(bot)
	}

	if bot.tgBot == nil {
		tgBot, err := gotgbot.NewBot(cfg.TelegramToken, &gotgbot.BotOpts{})
		if err != nil {
			return nil, fmt.Errorf("initializing gotgbot client: %w", err)
		}
		bot.tgBot = tgBot
	}

	if bot.dispatcher == nil {
		bot.dispatcher = ext.NewDispatcher(&ext.DispatcherOpts{})
	}

	if bot.updater == nil {
		bot.updater = ext.NewUpdater(bot.dispatcher, nil)
	}

	bot.notifier = NewNotifier(bot.tgBot, cfg.TelegramChatID)
	bot.RegisterHandlers()

	return bot, nil
}

// RegisterHandlers registers silent authentication middleware and all bot command routes idempotently.
func (b *Bot) RegisterHandlers() {
	if b.dispatcher == nil {
		return
	}

	b.handlersOnce.Do(func() {
		// 1. Silent Auth Handler at Group -1: drops all unauthorized chat updates silently
		b.dispatcher.AddHandlerToGroup(SilentAuthHandler{AuthorizedChatID: b.cfg.TelegramChatID}, -1)

		// 2. Command routes at Group 0: wrapped with SilentAuthMiddleware
		auth := func(resp handlers.Response) handlers.Response {
			return SilentAuthMiddleware(b.cfg.TelegramChatID, resp)
		}

		b.dispatcher.AddHandler(handlers.NewCommand("add", auth(b.HandleAdd)))
		b.dispatcher.AddHandler(handlers.NewCommand("del", auth(b.HandleDel)))
		b.dispatcher.AddHandler(handlers.NewCommand("list", auth(b.HandleList)))
		b.dispatcher.AddHandler(handlers.NewCommand("status", auth(b.HandleStatus)))
		b.dispatcher.AddHandler(handlers.NewCommand("saturation", auth(b.HandleSaturation)))
		b.dispatcher.AddHandler(handlers.NewCommand("mute", auth(b.HandleMute)))
		b.dispatcher.AddHandler(handlers.NewCommand("ack", auth(b.HandleAck)))
		b.dispatcher.AddHandler(handlers.NewCommand("unmute", auth(b.HandleUnmute)))
		b.dispatcher.AddHandler(handlers.NewCommand("help", auth(b.HandleHelp)))
		b.dispatcher.AddHandler(handlers.NewCommand("start", auth(b.HandleHelp)))
	})
}

// Start initiates update long-polling on the Telegram bot updater.
func (b *Bot) Start() error {
	if b.updater == nil || b.tgBot == nil {
		return errors.New("updater or telegram bot not initialized")
	}
	opts := &ext.PollingOpts{
		DropPendingUpdates:    true,
		EnableWebhookDeletion: true,
		GetUpdatesOpts: &gotgbot.GetUpdatesOpts{
			Timeout:        10,
			AllowedUpdates: []string{"message"},
			RequestOpts: &gotgbot.RequestOpts{
				Timeout: 12 * time.Second,
			},
		},
	}
	return b.updater.StartPolling(b.tgBot, opts)
}

// Stop cleanly terminates updater polling.
func (b *Bot) Stop() error {
	if b.updater == nil {
		return nil
	}
	return b.updater.Stop()
}

// Notifier returns the notification aggregator for alert dispatch.
func (b *Bot) Notifier() *Notifier {
	return b.notifier
}

// Dispatcher returns the underlying gotgbot Dispatcher.
func (b *Bot) Dispatcher() *ext.Dispatcher {
	return b.dispatcher
}

// Updater returns the underlying gotgbot Updater.
func (b *Bot) Updater() *ext.Updater {
	return b.updater
}

// TgBot returns the underlying gotgbot Bot.
func (b *Bot) TgBot() *gotgbot.Bot {
	return b.tgBot
}

// Storage returns the storage reference.
func (b *Bot) Storage() *storage.Storage {
	return b.storage
}

// NymClient returns the Nym client reference.
func (b *Bot) NymClient() *nym.Client {
	return b.nymClient
}

// StateMachine returns the state machine reference.
func (b *Bot) StateMachine() *state.Machine {
	return b.stateMach
}

// Config returns the configuration reference.
func (b *Bot) Config() *config.Config {
	return b.cfg
}

func (b *Bot) now() time.Time {
	if b.nowFn != nil {
		return b.nowFn().UTC()
	}
	return time.Now().UTC()
}
