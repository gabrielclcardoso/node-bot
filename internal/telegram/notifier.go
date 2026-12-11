package telegram

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/gabrielclcardoso/node-bot/internal/state"
)

const (
	MaxTelegramMessageLength = 4000 // Keep margin below 4096 to prevent rejected payloads
)

// Notifier handles rate-limited and batched alert dispatches to Telegram.
type Notifier struct {
	b      *gotgbot.Bot
	chatID int64
	mu     sync.Mutex
}

// NewNotifier creates a new Notifier bound to the specified Bot and target chat ID.
func NewNotifier(b *gotgbot.Bot, chatID int64) *Notifier {
	return &Notifier{
		b:      b,
		chatID: chatID,
	}
}

// SendBatch buffers multi-node alerts triggered during the same polling cycle into a single batched message.
func (n *Notifier) SendBatch(ctx context.Context, events []state.Event) error {
	if len(events) == 0 {
		return nil
	}

	allRecovered := true
	allReminders := true
	for _, ev := range events {
		if ev.Type != state.EventRecovered {
			allRecovered = false
		}
		if ev.Type != state.EventStillDegraded && ev.Type != state.EventStillUnreachable {
			allReminders = false
		}
	}

	var sb strings.Builder
	if len(events) == 1 {
		sb.WriteString(events[0].Message())
	} else {
		switch {
		case allRecovered:
			sb.WriteString(fmt.Sprintf("✅ <b>Recovered (%d):</b>\n", len(events)))
		case allReminders:
			sb.WriteString(fmt.Sprintf("🔁 <b>Reminders (%d):</b>\n", len(events)))
		default:
			sb.WriteString(fmt.Sprintf("🚨 <b>Alerts (%d):</b>\n", len(events)))
		}
		for i, ev := range events {
			if i > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(ev.Message())
		}
	}

	return n.SendMessage(ctx, sb.String())
}

// SendMessage sends a text message to the configured Telegram chat ID, chunking if length exceeds limits.
func (n *Notifier) SendMessage(ctx context.Context, text string) error {
	if n.b == nil || n.chatID == 0 {
		return nil
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	chunks := splitMessage(text, MaxTelegramMessageLength)
	for _, chunk := range chunks {
		opts := &gotgbot.SendMessageOpts{
			ParseMode: "HTML",
		}
		_, err := n.b.SendMessageWithContext(ctx, n.chatID, chunk, opts)
		if err != nil {
			// Fallback to plain text if HTML rendering encounters issues
			_, plainErr := n.b.SendMessageWithContext(ctx, n.chatID, chunk, nil)
			if plainErr != nil {
				return fmt.Errorf("sending telegram message: %w (fallback failed: %v)", err, plainErr)
			}
		}
	}

	return nil
}

// splitMessage splits text into chunks of at most maxLen characters, respecting line breaks where possible.
func splitMessage(text string, maxLen int) []string {
	if maxLen <= 0 {
		maxLen = MaxTelegramMessageLength
	}
	if len(text) <= maxLen {
		return []string{text}
	}

	var chunks []string
	remaining := text

	for len(remaining) > maxLen {
		// Look for last newline within maxLen
		idx := strings.LastIndex(remaining[:maxLen], "\n")
		if idx <= 0 {
			// No suitable newline found; split directly at maxLen
			idx = maxLen
		}
		chunks = append(chunks, strings.TrimRight(remaining[:idx], "\r\n"))
		remaining = strings.TrimLeft(remaining[idx:], "\r\n")
	}

	if len(remaining) > 0 {
		chunks = append(chunks, remaining)
	}

	return chunks
}
