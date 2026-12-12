package telegram

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/gabrielclcardoso/node-bot/internal/model"
	"github.com/gabrielclcardoso/node-bot/internal/state"
)

type mockNotifierClient struct {
	mu           sync.Mutex
	sentMessages []string
}

func (m *mockNotifierClient) RequestWithContext(ctx context.Context, token string, method string, params map[string]any, opts *gotgbot.RequestOpts) (json.RawMessage, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if method == "sendMessage" {
		if text, ok := params["text"].(string); ok {
			m.sentMessages = append(m.sentMessages, text)
		}
	}
	resp := `{"ok":true,"result":{"message_id":1,"date":123456789,"chat":{"id":12345,"type":"private"}}}`
	return json.RawMessage(resp), nil
}

func (m *mockNotifierClient) GetAPIURL(opts *gotgbot.RequestOpts) string {
	return "http://localhost"
}

func (m *mockNotifierClient) FileURL(token string, tgFilePath string, opts *gotgbot.RequestOpts) string {
	return "http://localhost/file"
}

func TestNotifierEmptyBatch(t *testing.T) {
	mockClient := &mockNotifierClient{}
	tgBot, err := gotgbot.NewBot("123:TOKEN", &gotgbot.BotOpts{
		BotClient:         mockClient,
		DisableTokenCheck: true,
	})
	if err != nil {
		t.Fatalf("failed to create bot: %v", err)
	}

	notifier := NewNotifier(tgBot, 12345)
	if err := notifier.SendBatch(context.Background(), nil); err != nil {
		t.Fatalf("unexpected error for nil batch: %v", err)
	}
	if len(mockClient.sentMessages) != 0 {
		t.Errorf("expected 0 messages sent, got: %d", len(mockClient.sentMessages))
	}
}

func TestNotifierSingleAndMultipleAlerts(t *testing.T) {
	mockClient := &mockNotifierClient{}
	tgBot, err := gotgbot.NewBot("123:TOKEN", &gotgbot.BotOpts{
		BotClient:         mockClient,
		DisableTokenCheck: true,
	})
	if err != nil {
		t.Fatalf("failed to create bot: %v", err)
	}

	notifier := NewNotifier(tgBot, 12345)

	// Single event
	singleEv := state.Event{
		Type:          state.EventDegraded,
		NodeID:        3182,
		PreviousState: model.NodeStateHealthy,
		CurrentState:  model.NodeStateDegraded,
		Score:         0.88,
		Threshold:     0.95,
		Timestamp:     time.Now(),
	}
	if err := notifier.SendBatch(context.Background(), []state.Event{singleEv}); err != nil {
		t.Fatalf("failed to send single alert: %v", err)
	}
	if len(mockClient.sentMessages) != 1 {
		t.Fatalf("expected 1 message, got: %d", len(mockClient.sentMessages))
	}
	if !strings.Contains(mockClient.sentMessages[0], "#3182 DEGRADED") {
		t.Errorf("unexpected message body: %s", mockClient.sentMessages[0])
	}

	// Multiple events batching
	mockClient.sentMessages = nil
	batch := []state.Event{
		singleEv,
		{
			Type:             state.EventRecovered,
			NodeID:           4055,
			PreviousState:    model.NodeStateDegraded,
			CurrentState:     model.NodeStateHealthy,
			Score:            0.9984,
			DowntimeDuration: 45 * time.Minute,
			Timestamp:        time.Now(),
		},
	}

	if err := notifier.SendBatch(context.Background(), batch); err != nil {
		t.Fatalf("failed to send batch: %v", err)
	}
	if len(mockClient.sentMessages) != 1 {
		t.Fatalf("expected batched single message, got %d messages", len(mockClient.sentMessages))
	}
	msg := mockClient.sentMessages[0]
	if !strings.Contains(msg, "Alerts (2)") {
		t.Errorf("missing batch header: %s", msg)
	}
	if !strings.Contains(msg, "#3182 DEGRADED") || !strings.Contains(msg, "#4055 RECOVERED") {
		t.Errorf("missing alert details: %s", msg)
	}
}

func TestNotifierChunking(t *testing.T) {
	mockClient := &mockNotifierClient{}
	tgBot, err := gotgbot.NewBot("123:TOKEN", &gotgbot.BotOpts{
		BotClient:         mockClient,
		DisableTokenCheck: true,
	})
	if err != nil {
		t.Fatalf("failed to create bot: %v", err)
	}

	notifier := NewNotifier(tgBot, 12345)

	// Create a message that exceeds 4000 chars
	line := "Node telemetry line that repeats.\n"
	var sb strings.Builder
	for sb.Len() < 8500 {
		sb.WriteString(line)
	}

	if err := notifier.SendMessage(context.Background(), sb.String()); err != nil {
		t.Fatalf("failed to send long message: %v", err)
	}
	if len(mockClient.sentMessages) < 2 {
		t.Errorf("expected chunked messages, got: %d", len(mockClient.sentMessages))
	}
	for i, chunk := range mockClient.sentMessages {
		if len(chunk) > MaxTelegramMessageLength {
			t.Errorf("chunk %d exceeded limit: %d > %d", i, len(chunk), MaxTelegramMessageLength)
		}
	}
}

func TestSplitMessageEdgeCases(t *testing.T) {
	// Empty string
	if chunks := splitMessage("", 100); len(chunks) != 1 || chunks[0] != "" {
		t.Errorf("unexpected empty split: %v", chunks)
	}

	// Short string
	if chunks := splitMessage("hello world", 100); len(chunks) != 1 || chunks[0] != "hello world" {
		t.Errorf("unexpected short split: %v", chunks)
	}

	// Split with no newlines
	longWord := strings.Repeat("A", 50)
	chunks := splitMessage(longWord, 20)
	if len(chunks) != 3 {
		t.Errorf("expected 3 chunks, got: %d", len(chunks))
	}
	if chunks[0] != strings.Repeat("A", 20) || chunks[1] != strings.Repeat("A", 20) || chunks[2] != strings.Repeat("A", 10) {
		t.Errorf("unexpected chunks: %v", chunks)
	}
}

func TestNotifierRecoveryHeaders(t *testing.T) {
	mockClient := &mockNotifierClient{}
	tgBot, err := gotgbot.NewBot("123:TOKEN", &gotgbot.BotOpts{
		BotClient:         mockClient,
		DisableTokenCheck: true,
	})
	if err != nil {
		t.Fatalf("failed to create bot: %v", err)
	}

	notifier := NewNotifier(tgBot, 12345)

	// Single recovery
	recEv := state.Event{
		Type:             state.EventRecovered,
		NodeID:           3182,
		PreviousState:    model.NodeStateDegraded,
		CurrentState:     model.NodeStateHealthy,
		Score:            0.9984,
		DowntimeDuration: 30 * time.Minute,
		Timestamp:        time.Now(),
	}
	if err := notifier.SendBatch(context.Background(), []state.Event{recEv}); err != nil {
		t.Fatalf("failed to send recovery: %v", err)
	}
	if len(mockClient.sentMessages) != 1 {
		t.Fatalf("expected 1 message, got: %d", len(mockClient.sentMessages))
	}
	if !strings.Contains(mockClient.sentMessages[0], "✅ <b>#3182 RECOVERED</b>") {
		t.Errorf("expected recovery message for single recovery, got: %s", mockClient.sentMessages[0])
	}

	// Multiple recoveries batch
	mockClient.sentMessages = nil
	batch := []state.Event{
		recEv,
		{
			Type:             state.EventRecovered,
			NodeID:           4055,
			PreviousState:    model.NodeStateDegraded,
			CurrentState:     model.NodeStateHealthy,
			Score:            0.9950,
			DowntimeDuration: 15 * time.Minute,
			Timestamp:        time.Now(),
		},
	}
	if err := notifier.SendBatch(context.Background(), batch); err != nil {
		t.Fatalf("failed to send batch: %v", err)
	}
	if len(mockClient.sentMessages) != 1 {
		t.Fatalf("expected 1 message, got: %d", len(mockClient.sentMessages))
	}
	if !strings.Contains(mockClient.sentMessages[0], "Recovered (2)") {
		t.Errorf("expected recovery report header for all-recovered batch, got: %s", mockClient.sentMessages[0])
	}

	// Multiple reminders batch
	mockClient.sentMessages = nil
	remBatch := []state.Event{
		{
			Type:             state.EventStillDegraded,
			NodeID:           3182,
			Score:            0.80,
			PreviousScore:    0.85,
			DowntimeDuration: 3 * time.Hour,
			Timestamp:        time.Now(),
		},
		{
			Type:             state.EventStillUnreachable,
			NodeID:           4055,
			DowntimeDuration: 3 * time.Hour,
			Timestamp:        time.Now(),
		},
	}
	if err := notifier.SendBatch(context.Background(), remBatch); err != nil {
		t.Fatalf("failed to send reminder batch: %v", err)
	}
	if len(mockClient.sentMessages) != 1 || !strings.Contains(mockClient.sentMessages[0], "Reminders (2)") {
		t.Errorf("expected Reminders (2) batch header, got: %v", mockClient.sentMessages)
	}

	// Mixed batches must use Alerts header
	mixedBatches := [][]state.Event{
		{
			{Type: state.EventUrgentDrop, NodeID: 3182, Score: 0.60, PreviousScore: 0.85, Timestamp: time.Now()},
			{Type: state.EventStillDegraded, NodeID: 4055, Score: 0.80, PreviousScore: 0.80, Timestamp: time.Now()},
		},
		{
			{Type: state.EventUrgentDrop, NodeID: 3182, Score: 0.60, PreviousScore: 0.85, Timestamp: time.Now()},
			{Type: state.EventUrgentDrop, NodeID: 4055, Score: 0.50, PreviousScore: 0.80, Timestamp: time.Now()},
		},
		{
			{Type: state.EventRecovered, NodeID: 3182, Score: 0.99, Timestamp: time.Now()},
			{Type: state.EventStillDegraded, NodeID: 4055, Score: 0.80, PreviousScore: 0.80, Timestamp: time.Now()},
		},
	}
	for i, b := range mixedBatches {
		mockClient.sentMessages = nil
		if err := notifier.SendBatch(context.Background(), b); err != nil {
			t.Fatalf("mixed batch %d failed: %v", i, err)
		}
		if len(mockClient.sentMessages) != 1 || !strings.Contains(mockClient.sentMessages[0], "Alerts (2)") {
			t.Errorf("mixed batch %d expected Alerts (2) header, got: %v", i, mockClient.sentMessages)
		}
	}
}

func TestNotifierContextCancellation(t *testing.T) {
	mockClient := &mockNotifierClient{}
	tgBot, err := gotgbot.NewBot("123:TOKEN", &gotgbot.BotOpts{
		BotClient:         mockClient,
		DisableTokenCheck: true,
	})
	if err != nil {
		t.Fatalf("failed to create bot: %v", err)
	}

	notifier := NewNotifier(tgBot, 12345)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	err = notifier.SendMessage(ctx, "hello cancelled")
	if err == nil {
		t.Fatalf("expected error sending message with cancelled context")
	}
}

