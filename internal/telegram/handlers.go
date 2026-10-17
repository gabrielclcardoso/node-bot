package telegram

import (
	"context"
	"errors"
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/gabrielclcardoso/node-bot/internal/model"
	"github.com/gabrielclcardoso/node-bot/internal/nym"
)

const HelpMessage = `🤖 <b>Nym Node Monitoring Bot</b>

<b>Available Commands:</b>
• <code>/add &lt;node_id...&gt;</code> — Add one or more nodes to the watchlist
• <code>/del &lt;node_id...&gt;</code> — Remove one or more nodes from the watchlist
• <code>/list</code> — List all monitored nodes with latest score and saturation %
• <code>/status [node_id]</code> — Run an immediate live health check
• <code>/saturation [node_id]</code> — View stake breakdown and saturation %
• <code>/help</code> — Show this help message`

// sendReply sends an HTML message to chatID, falling back to plain text if needed.
func sendReply(b *gotgbot.Bot, chatID int64, text string) error {
	if b == nil || chatID == 0 {
		return nil
	}
	chunks := splitMessage(text, MaxTelegramMessageLength)
	for _, chunk := range chunks {
		opts := &gotgbot.SendMessageOpts{
			ParseMode: "HTML",
		}
		_, err := b.SendMessage(chatID, chunk, opts)
		if err != nil {
			_, plainErr := b.SendMessage(chatID, chunk, nil)
			if plainErr != nil {
				return plainErr
			}
		}
	}
	return nil
}

// getCommandArgs returns the command arguments, excluding the command itself,
// splitting by both Unicode whitespace and commas.
func getCommandArgs(ctx *ext.Context) []string {
	if ctx == nil || ctx.EffectiveMessage == nil {
		return []string{}
	}
	text := ctx.EffectiveMessage.GetText()
	if ctx.EffectiveMessage.RichMessage != nil {
		text = ctx.EffectiveMessage.RichMessage.PlainText()
	}
	fields := strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || r == ','
	})
	if len(fields) <= 1 {
		return []string{}
	}
	return fields[1:]
}

// HandleAdd processes the /add <node_id...> command.
func (bot *Bot) HandleAdd(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx == nil || ctx.EffectiveChat == nil {
		return nil
	}

	args := getCommandArgs(ctx)
	if len(args) == 0 {
		return sendReply(b, ctx.EffectiveChat.Id, "⚠️ <b>Usage:</b> <code>/add &lt;node_id...&gt;</code>\n<i>Example:</i> <code>/add 3182 4055</code>")
	}

	for _, arg := range args {
		trimmed := strings.TrimSpace(arg)
		displayArg := trimmed
		if len(displayArg) > 32 {
			displayArg = displayArg[:32] + "..."
		}

		nodeID64, err := strconv.ParseUint(trimmed, 10, 32)
		if err != nil || nodeID64 == 0 {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Invalid node ID <code>%s</code>: must be a positive integer.", html.EscapeString(displayArg)))
			continue
		}
		nodeID := uint32(nodeID64)

		reqCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		annot, err := bot.nymClient.GetNodeAnnotation(reqCtx, nodeID)
		cancel()

		if errors.Is(err, nym.ErrNodeNotFound) || errors.Is(err, nym.ErrNodeUnbonded) {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Node <b>%d</b> was not found or is unbonded on the Nym network.", nodeID))
			continue
		}
		if err != nil {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Error validating node <b>%d</b>: %s", nodeID, html.EscapeString(err.Error())))
			continue
		}

		if bot.storage.GetState().HasWatchlist(nodeID) {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("ℹ️ Node <b>%d</b> is already on the watchlist.", nodeID))
			continue
		}

		if err := bot.storage.AddWatchlistNode(nodeID); err != nil {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Failed to add node <b>%d</b> to storage: %s", nodeID, html.EscapeString(err.Error())))
			continue
		}

		score, scoreErr := annot.RoutingScore()
		_ = bot.storage.UpdateNodeState(nodeID, func(ns *model.NodeState) {
			bot.stateMach.ProcessCheck(ns, score, scoreErr, time.Now().UTC())
		})

		_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("✅ Added node <b>%d</b> to watchlist (Routing Score: <code>%.4f</code>).", nodeID, score))
	}

	return nil
}

// HandleDel processes the /del <node_id...> command.
func (bot *Bot) HandleDel(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx == nil || ctx.EffectiveChat == nil {
		return nil
	}

	args := getCommandArgs(ctx)
	if len(args) == 0 {
		return sendReply(b, ctx.EffectiveChat.Id, "⚠️ <b>Usage:</b> <code>/del &lt;node_id...&gt;</code>\n<i>Example:</i> <code>/del 3182</code>")
	}

	for _, arg := range args {
		trimmed := strings.TrimSpace(arg)
		displayArg := trimmed
		if len(displayArg) > 32 {
			displayArg = displayArg[:32] + "..."
		}

		nodeID64, err := strconv.ParseUint(trimmed, 10, 32)
		if err != nil || nodeID64 == 0 {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Invalid node ID <code>%s</code>: must be a positive integer.", html.EscapeString(displayArg)))
			continue
		}
		nodeID := uint32(nodeID64)

		if !bot.storage.GetState().HasWatchlist(nodeID) {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("ℹ️ Node <b>%d</b> was not in the watchlist.", nodeID))
			continue
		}

		if err := bot.storage.RemoveWatchlistNode(nodeID); err != nil {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Failed to remove node <b>%d</b>: %s", nodeID, html.EscapeString(err.Error())))
			continue
		}

		_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("🗑️ Removed node <b>%d</b> from watchlist.", nodeID))
	}

	return nil
}

// HandleList processes the /list command.
func (bot *Bot) HandleList(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx == nil || ctx.EffectiveChat == nil {
		return nil
	}

	watchlist := bot.storage.GetWatchlist()
	if len(watchlist) == 0 {
		return sendReply(b, ctx.EffectiveChat.Id, "📋 <b>Watchlist is empty.</b>\nUse <code>/add &lt;node_id&gt;</code> to start monitoring nodes.")
	}

	reqCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var lines []string
	for _, nodeID := range watchlist {
		ns, hasState := bot.storage.GetNodeState(nodeID)
		satInfo, satErr := bot.nymClient.GetNodeSaturation(reqCtx, nodeID)

		var emoji string
		switch ns.State {
		case model.NodeStateHealthy:
			emoji = "🟢"
		case model.NodeStateDegraded:
			emoji = "🔴"
		case model.NodeStateUnreachable:
			emoji = "🚨"
		default:
			emoji = "⚪"
		}

		statusText := string(ns.State)
		if statusText == "" {
			statusText = "UNKNOWN"
		}

		scoreStr := "N/A"
		if hasState && (ns.LastScore > 0 || ns.State != model.NodeStateUnknown) {
			scoreStr = fmt.Sprintf("%.4f", ns.LastScore)
		}

		satStr := "N/A"
		if satErr == nil && satInfo != nil {
			satStr = fmt.Sprintf("%.2f%%", satInfo.SaturationPercent)
		}

		lines = append(lines, fmt.Sprintf("%s <b>Node %d</b>: %s | Score: <code>%s</code> | Saturation: <code>%s</code>", emoji, nodeID, statusText, scoreStr, satStr))
	}

	msg := fmt.Sprintf("📋 <b>Monitored Nodes (%d):</b>\n\n%s", len(watchlist), strings.Join(lines, "\n"))
	return sendReply(b, ctx.EffectiveChat.Id, msg)
}

// HandleStatus processes the /status [node_id] command.
func (bot *Bot) HandleStatus(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx == nil || ctx.EffectiveChat == nil {
		return nil
	}

	args := getCommandArgs(ctx)

	// Single node live check
	if len(args) > 0 {
		trimmed := strings.TrimSpace(args[0])
		displayArg := trimmed
		if len(displayArg) > 32 {
			displayArg = displayArg[:32] + "..."
		}

		nodeID64, err := strconv.ParseUint(trimmed, 10, 32)
		if err != nil || nodeID64 == 0 {
			return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Invalid node ID <code>%s</code>. Usage: <code>/status [node_id]</code>", html.EscapeString(displayArg)))
		}
		nodeID := uint32(nodeID64)

		reqCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		now := time.Now().UTC()
		annot, annotErr := bot.nymClient.GetNodeAnnotation(reqCtx, nodeID)
		satInfo, satErr := bot.nymClient.GetNodeSaturation(reqCtx, nodeID)

		if annotErr != nil {
			if bot.storage.GetState().HasWatchlist(nodeID) {
				_ = bot.storage.UpdateNodeState(nodeID, func(ns *model.NodeState) {
					bot.stateMach.ProcessCheck(ns, 0, annotErr, now)
				})
			}
			return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Error querying node <b>%d</b>: %s", nodeID, html.EscapeString(annotErr.Error())))
		}

		score, scoreErr := annot.RoutingScore()
		satStr := "N/A"
		if satErr == nil && satInfo != nil {
			satStr = fmt.Sprintf("%.2f%%", satInfo.SaturationPercent)
		}

		var emoji, stateStr string
		if bot.storage.GetState().HasWatchlist(nodeID) {
			_ = bot.storage.UpdateNodeState(nodeID, func(ns *model.NodeState) {
				bot.stateMach.ProcessCheck(ns, score, scoreErr, now)
			})
			ns, _ := bot.storage.GetNodeState(nodeID)
			stateStr = string(ns.State)
			switch ns.State {
			case model.NodeStateHealthy:
				emoji = "🟢"
			case model.NodeStateDegraded:
				emoji = "🔴"
			case model.NodeStateUnreachable:
				emoji = "🚨"
			default:
				emoji = "⚪"
			}
		} else {
			if score >= bot.cfg.MinRoutingScore {
				emoji = "🟢"
				stateStr = "HEALTHY"
			} else {
				emoji = "🔴"
				stateStr = "DEGRADED"
			}
		}

		role := annot.Annotation.CurrentRole
		if role == "" {
			role = "N/A"
		}

		msg := fmt.Sprintf(
			"📊 <b>Node %d Live Status:</b>\n"+
				"• State: %s <b>%s</b>\n"+
				"• Routing Score: <code>%.4f</code> (min: %.2f)\n"+
				"• Saturation: <code>%s</code>\n"+
				"• Role: <code>%s</code>\n"+
				"• Checked: %s",
			nodeID, emoji, stateStr, score, bot.cfg.MinRoutingScore, satStr, html.EscapeString(role),
			now.Format("2006-01-02 15:04:05 UTC"),
		)
		return sendReply(b, ctx.EffectiveChat.Id, msg)
	}

	// All watchlist nodes live check
	watchlist := bot.storage.GetWatchlist()
	if len(watchlist) == 0 {
		return sendReply(b, ctx.EffectiveChat.Id, "📋 <b>Watchlist is empty.</b>\nUse <code>/add &lt;node_id&gt;</code> to start monitoring nodes.")
	}

	reqCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	type statusResult struct {
		nodeID   uint32
		ns       model.NodeState
		score    float64
		checkErr error
		satInfo  *model.SaturationInfo
		satErr   error
	}

	results := make([]statusResult, len(watchlist))
	workers := bot.cfg.MaxWorkers
	if workers <= 0 {
		workers = 3
	}
	if workers > len(watchlist) {
		workers = len(watchlist)
	}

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
				id := watchlist[idx]
				st, _ := bot.storage.GetNodeState(id)
				annot, aErr := bot.nymClient.GetNodeAnnotation(reqCtx, id)
				sat, sErr := bot.nymClient.GetNodeSaturation(reqCtx, id)

				var score float64
				checkErr := aErr
				if checkErr == nil && annot != nil {
					var sErr2 error
					score, sErr2 = annot.RoutingScore()
					if sErr2 != nil {
						checkErr = sErr2
					}
				}

				results[idx] = statusResult{
					nodeID:   id,
					ns:       st,
					score:    score,
					checkErr: checkErr,
					satInfo:  sat,
					satErr:   sErr,
				}
			}
		}()
	}
	wg.Wait()

	now := time.Now().UTC()
	var lines []string

	for i := range results {
		res := &results[i]
		bot.stateMach.ProcessCheck(&res.ns, res.score, res.checkErr, now)

		var emoji string
		switch res.ns.State {
		case model.NodeStateHealthy:
			emoji = "🟢"
		case model.NodeStateDegraded:
			emoji = "🔴"
		case model.NodeStateUnreachable:
			emoji = "🚨"
		default:
			emoji = "⚪"
		}

		satStr := "N/A"
		if res.satErr == nil && res.satInfo != nil {
			satStr = fmt.Sprintf("%.2f%%", res.satInfo.SaturationPercent)
		}

		scoreStr := fmt.Sprintf("%.4f", res.ns.LastScore)
		if res.checkErr != nil {
			scoreStr = "error"
		}

		lines = append(lines, fmt.Sprintf("%s <b>Node %d</b>: %s | Score: <code>%s</code> | Sat: <code>%s</code>", emoji, res.nodeID, res.ns.State, scoreStr, satStr))
	}

	_ = bot.storage.UpdateState(func(s *model.State) {
		for _, res := range results {
			s.SetNode(res.ns)
		}
	})

	msg := fmt.Sprintf("📊 <b>Live Status Report (%d nodes):</b>\n\n%s", len(watchlist), strings.Join(lines, "\n"))
	return sendReply(b, ctx.EffectiveChat.Id, msg)
}

// HandleSaturation processes the /saturation [node_id] command.
func (bot *Bot) HandleSaturation(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx == nil || ctx.EffectiveChat == nil {
		return nil
	}

	args := getCommandArgs(ctx)

	// Single node detailed saturation breakdown
	if len(args) > 0 {
		trimmed := strings.TrimSpace(args[0])
		displayArg := trimmed
		if len(displayArg) > 32 {
			displayArg = displayArg[:32] + "..."
		}

		nodeID64, err := strconv.ParseUint(trimmed, 10, 32)
		if err != nil || nodeID64 == 0 {
			return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Invalid node ID <code>%s</code>. Usage: <code>/saturation [node_id]</code>", html.EscapeString(displayArg)))
		}
		nodeID := uint32(nodeID64)

		reqCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		satInfo, err := bot.nymClient.GetNodeSaturation(reqCtx, nodeID)
		if err != nil {
			return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Failed to get saturation for node <b>%d</b>: %s", nodeID, html.EscapeString(err.Error())))
		}

		msg := fmt.Sprintf(
			"💰 <b>Node %d Stake Saturation:</b>\n"+
				"• Operator Pledge: <code>%s NYM</code>\n"+
				"• Delegated Stake: <code>%s NYM</code>\n"+
				"• Total Stake: <code>%s NYM</code>\n"+
				"• Saturation Point: <code>%s NYM</code>\n"+
				"• Saturation: <b>%.2f%%</b>",
			satInfo.NodeID,
			formatAmount(satInfo.OperatorStake/1e6),
			formatAmount(satInfo.DelegateStake/1e6),
			formatAmount(satInfo.TotalStakeNYM()),
			formatAmount(satInfo.SaturationPointNYM()),
			satInfo.SaturationPercent,
		)
		return sendReply(b, ctx.EffectiveChat.Id, msg)
	}

	// All watchlist nodes saturation summary
	watchlist := bot.storage.GetWatchlist()
	if len(watchlist) == 0 {
		return sendReply(b, ctx.EffectiveChat.Id, "📋 <b>Watchlist is empty.</b>\nUse <code>/saturation &lt;node_id&gt;</code> or add nodes with <code>/add &lt;node_id&gt;</code>.")
	}

	reqCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	type satResult struct {
		nodeID  uint32
		satInfo *model.SaturationInfo
		err     error
	}

	results := make([]satResult, len(watchlist))
	workers := bot.cfg.MaxWorkers
	if workers <= 0 {
		workers = 3
	}
	if workers > len(watchlist) {
		workers = len(watchlist)
	}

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
				id := watchlist[idx]
				satInfo, err := bot.nymClient.GetNodeSaturation(reqCtx, id)
				results[idx] = satResult{nodeID: id, satInfo: satInfo, err: err}
			}
		}()
	}
	wg.Wait()

	var lines []string
	for _, res := range results {
		if res.err != nil {
			lines = append(lines, fmt.Sprintf("• <b>Node %d</b>: error (%s)", res.nodeID, html.EscapeString(res.err.Error())))
			continue
		}
		lines = append(lines, fmt.Sprintf("• <b>Node %d</b>: <b>%.2f%%</b> | Total: <code>%s NYM</code>", res.nodeID, res.satInfo.SaturationPercent, formatAmount(res.satInfo.TotalStakeNYM())))
	}

	msg := fmt.Sprintf("💰 <b>Watchlist Saturation (%d nodes):</b>\n\n%s", len(watchlist), strings.Join(lines, "\n"))
	return sendReply(b, ctx.EffectiveChat.Id, msg)
}

// HandleHelp processes the /help and /start commands.
func (bot *Bot) HandleHelp(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx == nil || ctx.EffectiveChat == nil {
		return nil
	}
	return sendReply(b, ctx.EffectiveChat.Id, HelpMessage)
}

// formatAmount formats a float with thousands separators and two decimal places.
func formatAmount(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "N/A"
	}
	if v == 0 || (v > -0.005 && v < 0.005) {
		return "0.00"
	}

	formatted := fmt.Sprintf("%.2f", v)
	parts := strings.Split(formatted, ".")
	if len(parts) < 2 {
		return formatted
	}
	intPart := parts[0]
	decPart := parts[1]

	negative := false
	if strings.HasPrefix(intPart, "-") {
		negative = true
		intPart = intPart[1:]
	}

	var sb strings.Builder
	n := len(intPart)
	for i, c := range intPart {
		if i > 0 && (n-i)%3 == 0 {
			sb.WriteRune(',')
		}
		sb.WriteRune(c)
	}

	res := sb.String() + "." + decPart
	if res == "0.00" {
		return "0.00"
	}
	if negative {
		return "-" + res
	}
	return res
}
