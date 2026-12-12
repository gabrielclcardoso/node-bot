package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/gabrielclcardoso/node-bot/internal/config"
	"github.com/gabrielclcardoso/node-bot/internal/model"
	"github.com/gabrielclcardoso/node-bot/internal/nym"
	"github.com/gabrielclcardoso/node-bot/internal/state"
	"github.com/gabrielclcardoso/node-bot/internal/storage"
)

type mockClient struct {
	mu           sync.Mutex
	sentMessages []string
}

func (m *mockClient) RequestWithContext(ctx context.Context, token string, method string, params map[string]any, opts *gotgbot.RequestOpts) (json.RawMessage, error) {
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

func (m *mockClient) GetAPIURL(opts *gotgbot.RequestOpts) string {
	return "http://localhost"
}

func (m *mockClient) FileURL(token string, tgFilePath string, opts *gotgbot.RequestOpts) string {
	return "http://localhost/file"
}

func setupTestBot(t *testing.T, authorizedChatID int64) (*Bot, *mockClient, *httptest.Server) {
	t.Helper()

	// Mock Nym API server
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/nym-nodes/annotation/3182", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{
			"node_id": 3182,
			"annotation": {
				"last_24h_performance": "0.9984",
				"current_role": "mixnode",
				"detailed_performance": {
					"performance_score": 0.9984,
					"routing_score": {"score": 0.9984},
					"config_score": {"score": 1.0}
				}
			}
		}`)
	})
	mux.HandleFunc("/api/v1/nym-nodes/annotation/4055", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{
			"node_id": 4055,
			"annotation": {
				"last_24h_performance": "0.8500",
				"current_role": "gateway",
				"detailed_performance": {
					"performance_score": 0.8500,
					"routing_score": {"score": 0.8500},
					"config_score": {"score": 1.0}
				}
			}
		}`)
	})
	mux.HandleFunc("/api/v1/nym-nodes/annotation/9999", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"node_id": 9999, "annotation": null}`)
	})
	mux.HandleFunc("/api/v1/nym-nodes/annotation/9998", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/api/v1/epoch/reward_params", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{
			"interval": {
				"stake_saturation_point": "500000000000"
			}
		}`)
	})
	mux.HandleFunc("/api/v1/nym-nodes/bonded", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{
			"data": [
				{
					"bond_information": {
						"node_id": 3182,
						"owner": "n1owner3182"
					},
					"rewarding_details": {
						"operator": "1500000000",
						"delegates": "450230500000"
					}
				},
				{
					"bond_information": {
						"node_id": 4055,
						"owner": "n1owner4055"
					},
					"rewarding_details": {
						"operator": "2000000000",
						"delegates": "100000000000"
					}
				}
			]
		}`)
	})

	server := httptest.NewServer(mux)

	tmpDir := t.TempDir()
	store, err := storage.New(filepath.Join(tmpDir, "state.json"))
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	cfg := &config.Config{
		TelegramToken:   "123456:TEST_TOKEN",
		TelegramChatID:  authorizedChatID,
		DataPath:        filepath.Join(tmpDir, "state.json"),
		CheckInterval:   15 * time.Minute,
		MinRoutingScore: 0.95,
		NymAPIURL:       server.URL,
		MaxWorkers:      3,
	}

	nymClient := nym.NewClient(server.URL, nym.WithRewardCacheTTL(0), nym.WithBondedCacheTTL(0))
	mach := state.NewMachine(cfg.MinRoutingScore)

	mockCl := &mockClient{}
	tgBot, err := gotgbot.NewBot(cfg.TelegramToken, &gotgbot.BotOpts{
		BotClient:         mockCl,
		DisableTokenCheck: true,
	})
	if err != nil {
		t.Fatalf("failed to create gotgbot: %v", err)
	}

	bot, err := NewBot(cfg, store, nymClient, mach, WithTgBot(tgBot))
	if err != nil {
		t.Fatalf("failed to create bot: %v", err)
	}

	return bot, mockCl, server
}

func newCommandContext(chatID int64, text string) *ext.Context {
	return &ext.Context{
		EffectiveChat: &gotgbot.Chat{Id: chatID, Type: "private"},
		EffectiveMessage: &gotgbot.Message{
			MessageId: 1,
			Text:      text,
			Chat:      gotgbot.Chat{Id: chatID},
		},
		Data: map[string]any{},
	}
}

func newUpdate(chatID int64, text string) *gotgbot.Update {
	return &gotgbot.Update{
		UpdateId: 100,
		Message: &gotgbot.Message{
			MessageId: 1,
			Text:      text,
			Chat:      gotgbot.Chat{Id: chatID, Type: "private"},
		},
	}
}

func TestSilentAuth(t *testing.T) {
	const authChatID = int64(12345)
	const unauthChatID = int64(99999)

	bot, mockCl, server := setupTestBot(t, authChatID)
	defer server.Close()

	// 1. Test SilentAuthMiddleware directly
	dummyHandler := func(b *gotgbot.Bot, ctx *ext.Context) error {
		return sendReply(b, ctx.EffectiveChat.Id, "Hello authorized!")
	}
	wrapped := SilentAuthMiddleware(authChatID, dummyHandler)

	// Authorized call
	authCtx := newCommandContext(authChatID, "/test")
	if err := wrapped(bot.tgBot, authCtx); err != nil {
		t.Fatalf("expected nil error for authorized call, got: %v", err)
	}
	if len(mockCl.sentMessages) != 1 || mockCl.sentMessages[0] != "Hello authorized!" {
		t.Errorf("expected message sent to authorized chat, got: %v", mockCl.sentMessages)
	}

	// Unauthorized call
	mockCl.sentMessages = nil
	unauthCtx := newCommandContext(unauthChatID, "/test")
	err := wrapped(bot.tgBot, unauthCtx)
	if !errors.Is(err, ext.EndGroups) {
		t.Errorf("expected ext.EndGroups error for unauthorized chat, got: %v", err)
	}
	if len(mockCl.sentMessages) != 0 {
		t.Errorf("expected 0 messages sent to unauthorized chat, got: %d", len(mockCl.sentMessages))
	}

	// 2. Test End-to-End through Dispatcher.ProcessUpdate
	mockCl.sentMessages = nil
	unauthUpdate := newUpdate(unauthChatID, "/help")
	_ = bot.dispatcher.ProcessUpdate(bot.tgBot, unauthUpdate, nil)
	if len(mockCl.sentMessages) != 0 {
		t.Errorf("expected dispatcher to drop unauthorized update silently, got: %v", mockCl.sentMessages)
	}

	authUpdate := newUpdate(authChatID, "/help")
	_ = bot.dispatcher.ProcessUpdate(bot.tgBot, authUpdate, nil)
	if len(mockCl.sentMessages) == 0 {
		t.Errorf("expected dispatcher to execute handler for authorized update")
	}
}

func TestHandleHelp(t *testing.T) {
	const authChatID = int64(12345)
	bot, mockCl, server := setupTestBot(t, authChatID)
	defer server.Close()

	ctx := newCommandContext(authChatID, "/help")
	if err := bot.HandleHelp(bot.tgBot, ctx); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mockCl.sentMessages) != 1 {
		t.Fatalf("expected 1 message, got: %d", len(mockCl.sentMessages))
	}
	msg := mockCl.sentMessages[0]
	if !strings.Contains(msg, "/add") || !strings.Contains(msg, "/del") || !strings.Contains(msg, "/list") ||
		!strings.Contains(msg, "/status") || !strings.Contains(msg, "/saturation") ||
		!strings.Contains(msg, "/mute") || !strings.Contains(msg, "/ack") || !strings.Contains(msg, "/unmute") {
		t.Errorf("help message missing commands: %s", msg)
	}
}

func TestHandleAdd(t *testing.T) {
	const authChatID = int64(12345)
	bot, mockCl, server := setupTestBot(t, authChatID)
	defer server.Close()

	// 1. No arguments: usage message
	ctx := newCommandContext(authChatID, "/add")
	if err := bot.HandleAdd(bot.tgBot, ctx); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Usage") {
		t.Errorf("expected usage message, got: %v", mockCl.sentMessages)
	}

	// 2. Invalid non-numeric node ID
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/add abc")
	_ = bot.HandleAdd(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Invalid ID") {
		t.Errorf("expected invalid ID error, got: %v", mockCl.sentMessages)
	}

	// 3. Node unbonded (9999)
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/add 9999")
	_ = bot.HandleAdd(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "unbonded") {
		t.Errorf("expected unbonded error, got: %v", mockCl.sentMessages)
	}

	// 4. Node 404 (9998)
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/add 9998")
	_ = bot.HandleAdd(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "unbonded") {
		t.Errorf("expected not found/unbonded error, got: %v", mockCl.sentMessages)
	}

	// 5. Valid node (3182)
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/add 3182")
	_ = bot.HandleAdd(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Added <b>#3182</b>") {
		t.Errorf("expected success message, got: %v", mockCl.sentMessages)
	}
	if !bot.storage.GetState().HasWatchlist(3182) {
		t.Fatalf("expected node 3182 to be in storage watchlist")
	}
	ns, exists := bot.storage.GetNodeState(3182)
	if !exists || ns.LastScore != 0.9984 || ns.State != model.NodeStateHealthy {
		t.Errorf("unexpected initial node state: %+v", ns)
	}

	// 6. Duplicate add
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/add 3182")
	_ = bot.HandleAdd(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "already watched") {
		t.Errorf("expected already in watchlist message, got: %v", mockCl.sentMessages)
	}

	// 7. Multiple nodes in one command
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/add 4055")
	_ = bot.HandleAdd(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Added <b>#4055</b>") {
		t.Errorf("expected success message for 4055, got: %v", mockCl.sentMessages)
	}
	if !bot.storage.GetState().HasWatchlist(4055) {
		t.Fatalf("expected node 4055 to be in storage watchlist")
	}
}

func TestHandleDel(t *testing.T) {
	const authChatID = int64(12345)
	bot, mockCl, server := setupTestBot(t, authChatID)
	defer server.Close()

	_ = bot.storage.AddWatchlistNode(3182)
	_ = bot.storage.AddWatchlistNode(4055)

	// 1. No arguments: usage message
	ctx := newCommandContext(authChatID, "/del")
	_ = bot.HandleDel(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Usage") {
		t.Errorf("expected usage message, got: %v", mockCl.sentMessages)
	}

	// 2. Invalid non-numeric node ID
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/del foo")
	_ = bot.HandleDel(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Invalid ID") {
		t.Errorf("expected invalid ID message, got: %v", mockCl.sentMessages)
	}

	// 3. Node not in watchlist
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/del 7777")
	_ = bot.HandleDel(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "not in watchlist") {
		t.Errorf("expected not in watchlist message, got: %v", mockCl.sentMessages)
	}

	// 4. Valid deletion
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/del 3182")
	_ = bot.HandleDel(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Removed <b>#3182</b>") {
		t.Errorf("expected removed message, got: %v", mockCl.sentMessages)
	}
	if bot.storage.GetState().HasWatchlist(3182) {
		t.Errorf("expected node 3182 removed from watchlist")
	}
}

func TestHandleList(t *testing.T) {
	const authChatID = int64(12345)
	bot, mockCl, server := setupTestBot(t, authChatID)
	defer server.Close()

	// 1. Empty watchlist
	ctx := newCommandContext(authChatID, "/list")
	_ = bot.HandleList(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "empty") {
		t.Errorf("expected empty watchlist message, got: %v", mockCl.sentMessages)
	}

	// 2. Populated watchlist
	_ = bot.storage.AddWatchlistNode(3182)
	_ = bot.storage.UpdateNodeState(3182, func(ns *model.NodeState) {
		ns.State = model.NodeStateHealthy
		ns.LastScore = 0.9984
	})

	_ = bot.storage.AddWatchlistNode(4055)
	_ = bot.storage.UpdateNodeState(4055, func(ns *model.NodeState) {
		ns.State = model.NodeStateDegraded
		ns.LastScore = 0.8500
	})

	mockCl.sentMessages = nil
	_ = bot.HandleList(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 {
		t.Fatalf("expected 1 message, got: %d", len(mockCl.sentMessages))
	}
	msg := mockCl.sentMessages[0]
	if !strings.Contains(msg, "Nodes (2)") {
		t.Errorf("missing header in list: %s", msg)
	}
	if !strings.Contains(msg, "✅ <b>#3182</b>") || !strings.Contains(msg, "⚠️ <b>#4055</b>") {
		t.Errorf("missing status lines: %s", msg)
	}
	if !strings.Contains(msg, "<code>0.9984</code>") || !strings.Contains(msg, "<code>90.35%</code>") {
		t.Errorf("missing score or saturation in list: %s", msg)
	}
}

func TestHandleStatus(t *testing.T) {
	const authChatID = int64(12345)
	bot, mockCl, server := setupTestBot(t, authChatID)
	defer server.Close()

	// 1. No args with empty watchlist
	ctx := newCommandContext(authChatID, "/status")
	_ = bot.HandleStatus(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "empty") {
		t.Errorf("expected empty watchlist message, got: %v", mockCl.sentMessages)
	}

	// 2. Specific node ID valid
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/status 3182")
	_ = bot.HandleStatus(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 {
		t.Fatalf("expected 1 message, got: %d", len(mockCl.sentMessages))
	}
	msg := mockCl.sentMessages[0]
	if !strings.Contains(msg, "<b>#3182</b>") || !strings.Contains(msg, "✅ <b>HEALTHY</b>") || !strings.Contains(msg, "0.9984") || !strings.Contains(msg, "90.35%") {
		t.Errorf("unexpected status message: %s", msg)
	}

	// 3. Specific node ID invalid
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/status 9999")
	_ = bot.HandleStatus(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "<b>#9999</b> error") {
		t.Errorf("expected error querying node, got: %v", mockCl.sentMessages)
	}

	// 4. All watchlist nodes
	_ = bot.storage.AddWatchlistNode(3182)
	_ = bot.storage.AddWatchlistNode(4055)
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/status")
	_ = bot.HandleStatus(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 {
		t.Fatalf("expected 1 message, got: %d", len(mockCl.sentMessages))
	}
	allMsg := mockCl.sentMessages[0]
	if !strings.Contains(allMsg, "Status (2)") || !strings.Contains(allMsg, "#3182") || !strings.Contains(allMsg, "#4055") {
		t.Errorf("unexpected all-nodes status report: %s", allMsg)
	}
}

func TestHandleSaturation(t *testing.T) {
	const authChatID = int64(12345)
	bot, mockCl, server := setupTestBot(t, authChatID)
	defer server.Close()

	// 1. No args with empty watchlist
	ctx := newCommandContext(authChatID, "/saturation")
	_ = bot.HandleSaturation(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "empty") {
		t.Errorf("expected empty watchlist message, got: %v", mockCl.sentMessages)
	}

	// 2. Specific node ID valid
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/saturation 3182")
	_ = bot.HandleSaturation(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 {
		t.Fatalf("expected 1 message, got: %d", len(mockCl.sentMessages))
	}
	msg := mockCl.sentMessages[0]
	if !strings.Contains(msg, "#3182 Saturation: 90.35%") ||
		!strings.Contains(msg, "Pledge:") ||
		!strings.Contains(msg, "Delegated:") ||
		!strings.Contains(msg, "Total:") ||
		!strings.Contains(msg, "Max Cap:") {
		t.Errorf("unexpected saturation breakdown: %s", msg)
	}

	// 3. Specific node ID not found
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/saturation 9998")
	_ = bot.HandleSaturation(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "<b>#9998</b> error") {
		t.Errorf("expected error message, got: %v", mockCl.sentMessages)
	}

	// 4. All watchlist nodes
	_ = bot.storage.AddWatchlistNode(3182)
	_ = bot.storage.AddWatchlistNode(4055)
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/saturation")
	_ = bot.HandleSaturation(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 {
		t.Fatalf("expected 1 message, got: %d", len(mockCl.sentMessages))
	}
	allMsg := mockCl.sentMessages[0]
	if !strings.Contains(allMsg, "Saturation (2)") || !strings.Contains(allMsg, "#3182") || !strings.Contains(allMsg, "#4055") {
		t.Errorf("unexpected all-nodes saturation: %s", allMsg)
	}
}

func TestFormatAmount(t *testing.T) {
	cases := []struct {
		val      float64
		expected string
	}{
		{0.0, "0.00"},
		{12.34, "12.34"},
		{1234.56, "1,234.56"},
		{1234567.89, "1,234,567.89"},
		{500000.0, "500,000.00"},
		{-1234.50, "-1,234.50"},
		{-0.0, "0.00"},
		{-0.0001, "0.00"},
		{math.NaN(), "N/A"},
		{math.Inf(1), "N/A"},
		{math.Inf(-1), "N/A"},
	}

	for _, tc := range cases {
		res := formatAmount(tc.val)
		if res != tc.expected {
			t.Errorf("formatAmount(%f) = %s, expected %s", tc.val, res, tc.expected)
		}
	}
}

func TestHandleAddAndDelWithCommasAndWhitespace(t *testing.T) {
	const authChatID = int64(12345)
	bot, mockCl, server := setupTestBot(t, authChatID)
	defer server.Close()

	// 1. /add with comma separated arguments: /add 3182, 4055
	ctx := newCommandContext(authChatID, "/add 3182, 4055")
	_ = bot.HandleAdd(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 2 {
		t.Fatalf("expected 2 messages for 2 nodes, got: %d (%v)", len(mockCl.sentMessages), mockCl.sentMessages)
	}
	if !bot.storage.GetState().HasWatchlist(3182) || !bot.storage.GetState().HasWatchlist(4055) {
		t.Errorf("expected both nodes 3182 and 4055 in watchlist")
	}

	// Verify node 4055 (which had score 0.8500 < 0.95) was evaluated properly and not falsely marked HEALTHY
	ns4055, exists := bot.storage.GetNodeState(4055)
	if !exists || ns4055.State == model.NodeStateHealthy {
		t.Errorf("expected node 4055 to NOT be marked HEALTHY upon addition with score 0.85, got: %+v", ns4055)
	}

	// 2. /del with comma separated arguments: /del 3182, 4055
	mockCl.sentMessages = nil
	ctx = newCommandContext(authChatID, "/del 3182, 4055")
	_ = bot.HandleDel(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 2 {
		t.Fatalf("expected 2 deletion messages, got: %d", len(mockCl.sentMessages))
	}
	if bot.storage.GetState().HasWatchlist(3182) || bot.storage.GetState().HasWatchlist(4055) {
		t.Errorf("expected both nodes removed from watchlist")
	}

	// 3. Overly long argument truncation
	mockCl.sentMessages = nil
	longArg := strings.Repeat("9", 100)
	ctx = newCommandContext(authChatID, "/add "+longArg)
	_ = bot.HandleAdd(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 {
		t.Fatalf("expected 1 message, got: %d", len(mockCl.sentMessages))
	}
	if !strings.Contains(mockCl.sentMessages[0], "...") {
		t.Errorf("expected truncated error message with ellipses, got: %s", mockCl.sentMessages[0])
	}
}

func TestHandleStatusHysteresisPreserved(t *testing.T) {
	const authChatID = int64(12345)
	bot, mockCl, server := setupTestBot(t, authChatID)
	defer server.Close()

	// Add node 4055 (score 0.85 in mock API) and mark it HEALTHY explicitly in storage
	_ = bot.storage.AddWatchlistNode(4055)
	_ = bot.storage.UpdateNodeState(4055, func(ns *model.NodeState) {
		ns.State = model.NodeStateHealthy
		ns.LastScore = 0.98
		ns.ConsecutiveHealthy = 5
	})

	// Run /status 4055: The mock API returns score 0.8500 (< 0.95).
	// Because of hysteresis, the 1st check below threshold MUST keep state as HEALTHY!
	mockCl.sentMessages = nil
	ctx := newCommandContext(authChatID, "/status 4055")
	_ = bot.HandleStatus(bot.tgBot, ctx)
	if len(mockCl.sentMessages) != 1 {
		t.Fatalf("expected 1 status message, got: %d", len(mockCl.sentMessages))
	}

	msg := mockCl.sentMessages[0]
	if !strings.Contains(msg, "✅ <b>HEALTHY</b>") {
		t.Errorf("expected status message to maintain ✅ HEALTHY state on single dip, got: %s", msg)
	}

	// Verify storage reflects ConsecutiveDegraded = 1 and State = HEALTHY
	ns, _ := bot.storage.GetNodeState(4055)
	if ns.State != model.NodeStateHealthy || ns.ConsecutiveDegraded != 1 {
		t.Errorf("expected node to remain HEALTHY with ConsecutiveDegraded=1, got: %+v", ns)
	}
}

func TestHandlersNilContextSafety(t *testing.T) {
	const authChatID = int64(12345)
	bot, _, server := setupTestBot(t, authChatID)
	defer server.Close()

	// Test nil ctx and nil EffectiveChat on all handlers to ensure zero crashes
	nilCtx := (*ext.Context)(nil)
	emptyCtx := &ext.Context{}

	for _, c := range []*ext.Context{nilCtx, emptyCtx} {
		if err := bot.HandleAdd(bot.tgBot, c); err != nil {
			t.Errorf("unexpected error on nil ctx: %v", err)
		}
		if err := bot.HandleDel(bot.tgBot, c); err != nil {
			t.Errorf("unexpected error on nil ctx: %v", err)
		}
		if err := bot.HandleList(bot.tgBot, c); err != nil {
			t.Errorf("unexpected error on nil ctx: %v", err)
		}
		if err := bot.HandleStatus(bot.tgBot, c); err != nil {
			t.Errorf("unexpected error on nil ctx: %v", err)
		}
		if err := bot.HandleSaturation(bot.tgBot, c); err != nil {
			t.Errorf("unexpected error on nil ctx: %v", err)
		}
		if err := bot.HandleMute(bot.tgBot, c); err != nil {
			t.Errorf("unexpected error on nil ctx: %v", err)
		}
		if err := bot.HandleAck(bot.tgBot, c); err != nil {
			t.Errorf("unexpected error on nil ctx: %v", err)
		}
		if err := bot.HandleUnmute(bot.tgBot, c); err != nil {
			t.Errorf("unexpected error on nil ctx: %v", err)
		}
		if err := bot.HandleHelp(bot.tgBot, c); err != nil {
			t.Errorf("unexpected error on nil ctx: %v", err)
		}
	}
}

func TestBotLifecycleAndGetters(t *testing.T) {
	const authChatID = int64(12345)
	bot, _, server := setupTestBot(t, authChatID)
	defer server.Close()

	if bot.Config() == nil {
		t.Errorf("expected Config to be non-nil")
	}
	if bot.Storage() == nil {
		t.Errorf("expected Storage to be non-nil")
	}
	if bot.NymClient() == nil {
		t.Errorf("expected NymClient to be non-nil")
	}
	if bot.StateMachine() == nil {
		t.Errorf("expected StateMachine to be non-nil")
	}
	if bot.TgBot() == nil {
		t.Errorf("expected TgBot to be non-nil")
	}
	if bot.Dispatcher() == nil {
		t.Errorf("expected Dispatcher to be non-nil")
	}
	if bot.Notifier() == nil {
		t.Errorf("expected Notifier to be non-nil")
	}
	if bot.Updater() == nil {
		t.Errorf("expected Updater to be non-nil")
	}

	// Repeated RegisterHandlers should be idempotent
	bot.RegisterHandlers()
	bot.RegisterHandlers()

	// Stop without start should be harmless
	if err := bot.Stop(); err != nil {
		t.Errorf("unexpected error stopping bot: %v", err)
	}
}

func TestStatusEmoji(t *testing.T) {
	tests := []struct {
		state model.NodeStatus
		want  string
	}{
		{model.NodeStateHealthy, "✅"},
		{model.NodeStateDegraded, "⚠️"},
		{model.NodeStateUnreachable, "🚨"},
		{model.NodeStateUnknown, "❓"},
	}

	for _, tt := range tests {
		if got := statusEmoji(tt.state); got != tt.want {
			t.Errorf("statusEmoji(%q) = %q, want %q", tt.state, got, tt.want)
		}
	}
}

func TestHandleMuteAckUnmuteAndStatusSafety(t *testing.T) {
	const authChatID = int64(12345)
	bot, mockCl, server := setupTestBot(t, authChatID)
	defer server.Close()

	// Usage messages when no args
	for _, tc := range []struct {
		cmd string
		fn  func(*gotgbot.Bot, *ext.Context) error
	}{
		{"/mute", bot.HandleMute},
		{"/ack", bot.HandleAck},
		{"/unmute", bot.HandleUnmute},
	} {
		mockCl.sentMessages = nil
		_ = tc.fn(bot.tgBot, newCommandContext(authChatID, tc.cmd))
		if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Usage:") {
			t.Errorf("%s without args expected Usage message, got: %v", tc.cmd, mockCl.sentMessages)
		}
	}

	// Invalid ID & not in watchlist
	mockCl.sentMessages = nil
	_ = bot.HandleMute(bot.tgBot, newCommandContext(authChatID, "/mute abc 1h"))
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Invalid ID") {
		t.Errorf("expected Invalid ID, got: %v", mockCl.sentMessages)
	}

	mockCl.sentMessages = nil
	_ = bot.HandleMute(bot.tgBot, newCommandContext(authChatID, "/mute 3182 1h"))
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "not in watchlist") {
		t.Errorf("expected not in watchlist, got: %v", mockCl.sentMessages)
	}

	// Watchlist node 4055 (degraded in mock API)
	_ = bot.storage.AddWatchlistNode(4055)
	oldAlert := time.Now().UTC().Add(-4 * time.Hour)
	_ = bot.storage.UpdateNodeState(4055, func(ns *model.NodeState) {
		ns.State = model.NodeStateDegraded
		ns.LastScore = 0.85
		ns.DegradedSince = &oldAlert
		ns.LastAlertAt = &oldAlert
		ns.LastAlertScore = 0.85
		ns.ReminderCount = 1
	})

	// Invalid duration
	mockCl.sentMessages = nil
	_ = bot.HandleMute(bot.tgBot, newCommandContext(authChatID, "/mute 4055 bogus"))
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Invalid duration") {
		t.Errorf("expected Invalid duration, got: %v", mockCl.sentMessages)
	}

	// Timed mute with day suffix
	mockCl.sentMessages = nil
	_ = bot.HandleMute(bot.tgBot, newCommandContext(authChatID, "/mute 4055 1d"))
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Muted <b>#4055</b>") {
		t.Errorf("expected Muted confirmation, got: %v", mockCl.sentMessages)
	}
	ns, _ := bot.storage.GetNodeState(4055)
	if ns.MutedUntil == nil || ns.AckedUntilRecovery {
		t.Fatalf("expected timed mute state, got: %+v", ns)
	}

	// /list and /status should display 🔇 badge, and /status must NOT advance LastAlertAt or ReminderCount
	mockCl.sentMessages = nil
	_ = bot.HandleList(bot.tgBot, newCommandContext(authChatID, "/list"))
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "🔇") {
		t.Errorf("expected 🔇 badge in /list output, got: %v", mockCl.sentMessages)
	}

	mockCl.sentMessages = nil
	_ = bot.HandleStatus(bot.tgBot, newCommandContext(authChatID, "/status 4055"))
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "🔇") {
		t.Errorf("expected 🔇 badge in /status <id> output, got: %v", mockCl.sentMessages)
	}

	mockCl.sentMessages = nil
	_ = bot.HandleStatus(bot.tgBot, newCommandContext(authChatID, "/status"))
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "🔇") {
		t.Errorf("expected 🔇 badge in /status all output, got: %v", mockCl.sentMessages)
	}

	afterStatus, _ := bot.storage.GetNodeState(4055)
	if afterStatus.ReminderCount != 1 || afterStatus.LastAlertAt == nil || !afterStatus.LastAlertAt.Equal(oldAlert) {
		t.Errorf("/status must not advance LastAlertAt or ReminderCount; got %+v", afterStatus)
	}

	// /mute without duration -> ack until recovery
	mockCl.sentMessages = nil
	_ = bot.HandleMute(bot.tgBot, newCommandContext(authChatID, "/mute 4055"))
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Acknowledged <b>#4055</b>") {
		t.Errorf("expected Acknowledged message, got: %v", mockCl.sentMessages)
	}
	ns, _ = bot.storage.GetNodeState(4055)
	if !ns.AckedUntilRecovery || ns.MutedUntil != nil {
		t.Fatalf("expected AckedUntilRecovery=true and MutedUntil=nil, got: %+v", ns)
	}

	// /unmute clears mute/ack
	mockCl.sentMessages = nil
	_ = bot.HandleUnmute(bot.tgBot, newCommandContext(authChatID, "/unmute 4055"))
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Unmuted <b>#4055</b>") {
		t.Errorf("expected Unmuted message, got: %v", mockCl.sentMessages)
	}
	ns, _ = bot.storage.GetNodeState(4055)
	if ns.IsMuted(time.Now().UTC()) {
		t.Fatalf("expected node 4055 to be unmuted, got: %+v", ns)
	}

	// /ack sets AckedUntilRecovery
	mockCl.sentMessages = nil
	_ = bot.HandleAck(bot.tgBot, newCommandContext(authChatID, "/ack 4055"))
	if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Acknowledged <b>#4055</b>") {
		t.Errorf("expected Acknowledged message from /ack, got: %v", mockCl.sentMessages)
	}
	ns, _ = bot.storage.GetNodeState(4055)
	if !ns.AckedUntilRecovery {
		t.Fatalf("expected AckedUntilRecovery=true after /ack")
	}
}

func TestHandleMuteMultiIDAndEdgeCases(t *testing.T) {
	const authChatID = int64(12345)
	const unauthChatID = int64(99999)
	bot, mockCl, server := setupTestBot(t, authChatID)
	defer server.Close()

	now := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	bot.nowFn = func() time.Time { return now }

	_ = bot.storage.AddWatchlistNode(3182)
	_ = bot.storage.AddWatchlistNode(4055)

	// 1. /mute 3182 4055 must mute BOTH until recovery (not parse 4055 as seconds!)
	mockCl.sentMessages = nil
	_ = bot.HandleMute(bot.tgBot, newCommandContext(authChatID, "/mute 3182 4055"))
	if len(mockCl.sentMessages) != 2 {
		t.Fatalf("expected 2 ack replies for /mute 3182 4055, got %v", mockCl.sentMessages)
	}
	ns1, _ := bot.storage.GetNodeState(3182)
	ns2, _ := bot.storage.GetNodeState(4055)
	if !ns1.AckedUntilRecovery || ns1.MutedUntil != nil || !ns2.AckedUntilRecovery || ns2.MutedUntil != nil {
		t.Fatalf("expected both nodes acked until recovery, got ns1=%+v ns2=%+v", ns1, ns2)
	}

	// 2. /mute 3182 4055 12h mutes both for 12h
	mockCl.sentMessages = nil
	_ = bot.HandleMute(bot.tgBot, newCommandContext(authChatID, "/mute 3182 4055 12h"))
	if len(mockCl.sentMessages) != 2 || !strings.Contains(mockCl.sentMessages[0], "Muted <b>#3182</b>") || !strings.Contains(mockCl.sentMessages[1], "Muted <b>#4055</b>") {
		t.Fatalf("expected 2 timed mute confirmations, got %v", mockCl.sentMessages)
	}
	ns1, _ = bot.storage.GetNodeState(3182)
	if ns1.MutedUntil == nil || !ns1.MutedUntil.Equal(now.Add(12*time.Hour)) {
		t.Fatalf("expected MutedUntil = now+12h, got %v", ns1.MutedUntil)
	}

	// 3. /mute 3182 12h extra, /mute 3182 0, /mute 3182 -1h all reject invalid duration
	for _, cmd := range []string{"/mute 3182 12h extra", "/mute 3182 0", "/mute 3182 -1h"} {
		mockCl.sentMessages = nil
		_ = bot.HandleMute(bot.tgBot, newCommandContext(authChatID, cmd))
		if len(mockCl.sentMessages) != 1 || !strings.Contains(mockCl.sentMessages[0], "Invalid duration") {
			t.Errorf("%q expected Invalid duration, got: %v", cmd, mockCl.sentMessages)
		}
	}

	// 4. Advance clock past MutedUntil: 🔇 badge must NOT appear in /list or /status
	now = now.Add(13 * time.Hour)
	mockCl.sentMessages = nil
	_ = bot.HandleList(bot.tgBot, newCommandContext(authChatID, "/list"))
	if len(mockCl.sentMessages) != 1 || strings.Contains(mockCl.sentMessages[0], "🔇") {
		t.Errorf("expired mute should not display 🔇 in /list: %v", mockCl.sentMessages)
	}
	mockCl.sentMessages = nil
	_ = bot.HandleStatus(bot.tgBot, newCommandContext(authChatID, "/status 3182"))
	if len(mockCl.sentMessages) != 1 || strings.Contains(mockCl.sentMessages[0], "🔇") {
		t.Errorf("expired mute should not display 🔇 in /status: %v", mockCl.sentMessages)
	}

	// 5. Multi-ID /ack and /unmute with invalid & unwatched IDs
	mockCl.sentMessages = nil
	_ = bot.HandleAck(bot.tgBot, newCommandContext(authChatID, "/ack 3182 bad 9999"))
	if len(mockCl.sentMessages) != 3 ||
		!strings.Contains(mockCl.sentMessages[0], "Acknowledged <b>#3182</b>") ||
		!strings.Contains(mockCl.sentMessages[1], "Invalid ID") ||
		!strings.Contains(mockCl.sentMessages[2], "not in watchlist") {
		t.Errorf("unexpected multi-arg /ack replies: %v", mockCl.sentMessages)
	}

	mockCl.sentMessages = nil
	_ = bot.HandleUnmute(bot.tgBot, newCommandContext(authChatID, "/unmute 3182 bad 9999"))
	if len(mockCl.sentMessages) != 3 ||
		!strings.Contains(mockCl.sentMessages[0], "Unmuted <b>#3182</b>") ||
		!strings.Contains(mockCl.sentMessages[1], "Invalid ID") ||
		!strings.Contains(mockCl.sentMessages[2], "not in watchlist") {
		t.Errorf("unexpected multi-arg /unmute replies: %v", mockCl.sentMessages)
	}

	// 6. Dispatcher routing & unauthorized chat silent drop for /mute, /ack, /unmute
	for _, cmd := range []string{"/mute 3182 1h", "/ack 3182", "/unmute 3182"} {
		mockCl.sentMessages = nil
		_ = bot.dispatcher.ProcessUpdate(bot.tgBot, newUpdate(unauthChatID, cmd), nil)
		if len(mockCl.sentMessages) != 0 {
			t.Errorf("expected unauthorized %q to be silently dropped, got: %v", cmd, mockCl.sentMessages)
		}
		_ = bot.dispatcher.ProcessUpdate(bot.tgBot, newUpdate(authChatID, cmd), nil)
		if len(mockCl.sentMessages) != 1 {
			t.Errorf("expected authorized %q to be routed via dispatcher, got: %v", cmd, mockCl.sentMessages)
		}
	}
}

func TestHandleStatusAllPreservesConcurrentMuteAndDel(t *testing.T) {
	const authChatID = int64(12345)
	bot, mockCl, _ := setupTestBot(t, authChatID)

	_ = bot.storage.AddWatchlistNode(3182)
	_ = bot.storage.AddWatchlistNode(4055)

	// Replace nymClient with a slow server that mutates storage mid-flight (simulating concurrent /ack and /del)
	var mutated sync.Once
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutated.Do(func() {
			_ = bot.storage.UpdateNodeState(3182, func(ns *model.NodeState) {
				ns.AckedUntilRecovery = true
			})
			_ = bot.storage.RemoveWatchlistNode(4055)
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"node_id": 3182, "annotation": {"last_24h_performance": "0.99", "current_role": "entry"}}`)
	}))
	defer slowSrv.Close()
	bot.nymClient = nym.NewClient(slowSrv.URL, nym.WithRewardCacheTTL(0), nym.WithBondedCacheTTL(0))

	mockCl.sentMessages = nil
	_ = bot.HandleStatus(bot.tgBot, newCommandContext(authChatID, "/status"))
	if len(mockCl.sentMessages) != 1 {
		t.Fatalf("expected 1 message, got %v", mockCl.sentMessages)
	}
	if !strings.Contains(mockCl.sentMessages[0], "Status (1)") || !strings.Contains(mockCl.sentMessages[0], "🔇") {
		t.Errorf("expected Status (1) with 🔇 preserved for 3182, got: %s", mockCl.sentMessages[0])
	}
	if _, exists := bot.storage.GetNodeState(4055); exists {
		t.Errorf("deleted node 4055 must not be resurrected by in-flight /status")
	}
}
