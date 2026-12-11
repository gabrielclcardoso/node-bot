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
	"github.com/gabrielclcardoso/node-bot/internal/config"
	"github.com/gabrielclcardoso/node-bot/internal/model"
	"github.com/gabrielclcardoso/node-bot/internal/nym"
)

const HelpMessage = `🤖 <b>Nym Node Bot</b>

• <code>/add &lt;id...&gt;</code> — Add nodes
• <code>/del &lt;id...&gt;</code> — Remove nodes
• <code>/list</code> — Watchlist summary
• <code>/status [id]</code> — Live check
• <code>/saturation [id]</code> — Stake info
• <code>/mute &lt;id&gt; [dur]</code> — Mute reminders
• <code>/ack &lt;id...&gt;</code> — Mute until recovery
• <code>/unmute &lt;id...&gt;</code> — Resume reminders
• <code>/help</code> — Show commands`

// statusEmoji returns a colorblind-friendly, shape-distinct emoji for a node status.
func statusEmoji(state model.NodeStatus) string {
	switch state {
	case model.NodeStateHealthy:
		return "✅"
	case model.NodeStateDegraded:
		return "⚠️"
	case model.NodeStateUnreachable:
		return "🚨"
	default:
		return "❓"
	}
}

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
		return sendReply(b, ctx.EffectiveChat.Id, "⚠️ <b>Usage:</b> <code>/add &lt;id...&gt;</code>")
	}

	for _, arg := range args {
		trimmed := strings.TrimSpace(arg)
		displayArg := trimmed
		if len(displayArg) > 32 {
			displayArg = displayArg[:32] + "..."
		}

		nodeID64, err := strconv.ParseUint(trimmed, 10, 32)
		if err != nil || nodeID64 == 0 {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Invalid ID <code>%s</code>", html.EscapeString(displayArg)))
			continue
		}
		nodeID := uint32(nodeID64)

		reqCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		annot, err := bot.nymClient.GetNodeAnnotation(reqCtx, nodeID)
		cancel()

		if errors.Is(err, nym.ErrNodeNotFound) || errors.Is(err, nym.ErrNodeUnbonded) {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ <b>#%d</b> not found or unbonded.", nodeID))
			continue
		}
		if err != nil {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ <b>#%d</b> error: %s", nodeID, html.EscapeString(err.Error())))
			continue
		}

		if bot.storage.GetState().HasWatchlist(nodeID) {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("ℹ️ <b>#%d</b> already watched.", nodeID))
			continue
		}

		if err := bot.storage.AddWatchlistNode(nodeID); err != nil {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ <b>#%d</b> save error: %s", nodeID, html.EscapeString(err.Error())))
			continue
		}

		score, scoreErr := annot.RoutingScore()
		_ = bot.storage.UpdateNodeState(nodeID, func(ns *model.NodeState) {
			bot.stateMach.ProcessCheck(ns, score, scoreErr, time.Now().UTC())
		})

		_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("✅ Added <b>#%d</b> (<code>%.4f</code>)", nodeID, score))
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
		return sendReply(b, ctx.EffectiveChat.Id, "⚠️ <b>Usage:</b> <code>/del &lt;id...&gt;</code>")
	}

	for _, arg := range args {
		trimmed := strings.TrimSpace(arg)
		displayArg := trimmed
		if len(displayArg) > 32 {
			displayArg = displayArg[:32] + "..."
		}

		nodeID64, err := strconv.ParseUint(trimmed, 10, 32)
		if err != nil || nodeID64 == 0 {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Invalid ID <code>%s</code>", html.EscapeString(displayArg)))
			continue
		}
		nodeID := uint32(nodeID64)

		if !bot.storage.GetState().HasWatchlist(nodeID) {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("ℹ️ <b>#%d</b> not in watchlist.", nodeID))
			continue
		}

		if err := bot.storage.RemoveWatchlistNode(nodeID); err != nil {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ <b>#%d</b> error: %s", nodeID, html.EscapeString(err.Error())))
			continue
		}

		_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("🗑️ Removed <b>#%d</b>", nodeID))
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
		return sendReply(b, ctx.EffectiveChat.Id, "📋 <b>Watchlist empty.</b>\nUse <code>/add &lt;id&gt;</code>")
	}

	reqCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	now := time.Now().UTC()
	var lines []string
	for _, nodeID := range watchlist {
		ns, hasState := bot.storage.GetNodeState(nodeID)
		satInfo, satErr := bot.nymClient.GetNodeSaturation(reqCtx, nodeID)

		emoji := statusEmoji(ns.State)

		scoreStr := "N/A"
		if hasState && (ns.LastScore > 0 || ns.State != model.NodeStateUnknown) {
			scoreStr = fmt.Sprintf("%.4f", ns.LastScore)
		}

		satStr := "N/A"
		if satErr == nil && satInfo != nil {
			satStr = fmt.Sprintf("%.2f%%", satInfo.SaturationPercent)
		}

		muteBadge := ""
		if hasState && ns.IsMuted(now) {
			muteBadge = " 🔇"
		}

		lines = append(lines, fmt.Sprintf("%s <b>#%d</b>: <code>%s</code> | <code>%s</code>%s", emoji, nodeID, scoreStr, satStr, muteBadge))
	}

	msg := fmt.Sprintf("📋 <b>Nodes (%d)</b> — <i>Score | Sat</i>\n\n%s", len(watchlist), strings.Join(lines, "\n"))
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
			return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Invalid ID <code>%s</code>", html.EscapeString(displayArg)))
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
			return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ <b>#%d</b> error: %s", nodeID, html.EscapeString(annotErr.Error())))
		}

		score, scoreErr := annot.RoutingScore()
		satStr := "N/A"
		if satErr == nil && satInfo != nil {
			satStr = fmt.Sprintf("%.2f%%", satInfo.SaturationPercent)
		}

		var emoji, stateStr, muteBadge string
		if bot.storage.GetState().HasWatchlist(nodeID) {
			_ = bot.storage.UpdateNodeState(nodeID, func(ns *model.NodeState) {
				bot.stateMach.ProcessCheck(ns, score, scoreErr, now)
			})
			ns, _ := bot.storage.GetNodeState(nodeID)
			stateStr = string(ns.State)
			emoji = statusEmoji(ns.State)
			if ns.IsMuted(now) {
				muteBadge = " 🔇"
			}
		} else {
			status := model.NodeStateDegraded
			if score >= bot.cfg.MinRoutingScore {
				status = model.NodeStateHealthy
			}
			stateStr = string(status)
			emoji = statusEmoji(status)
		}

		role := annot.Annotation.CurrentRole
		if role == "" {
			role = "N/A"
		}

		msg := fmt.Sprintf(
			"📊 <b>#%d</b> (%s <b>%s</b>%s)\n"+
				"• Score: <code>%.4f</code> (min %.2f)\n"+
				"• Sat: <code>%s</code> | Role: <code>%s</code>\n"+
				"• Time: %s",
			nodeID, emoji, stateStr, muteBadge, score, bot.cfg.MinRoutingScore, satStr, html.EscapeString(role),
			now.Format("15:04:05 UTC"),
		)
		return sendReply(b, ctx.EffectiveChat.Id, msg)
	}

	// All watchlist nodes live check
	watchlist := bot.storage.GetWatchlist()
	if len(watchlist) == 0 {
		return sendReply(b, ctx.EffectiveChat.Id, "📋 <b>Watchlist empty.</b>\nUse <code>/add &lt;id&gt;</code>")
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

		emoji := statusEmoji(res.ns.State)

		satStr := "N/A"
		if res.satErr == nil && res.satInfo != nil {
			satStr = fmt.Sprintf("%.2f%%", res.satInfo.SaturationPercent)
		}

		scoreStr := fmt.Sprintf("%.4f", res.ns.LastScore)
		if res.checkErr != nil {
			scoreStr = "err"
		}

		muteBadge := ""
		if res.ns.IsMuted(now) {
			muteBadge = " 🔇"
		}

		lines = append(lines, fmt.Sprintf("%s <b>#%d</b>: <code>%s</code> | <code>%s</code>%s", emoji, res.nodeID, scoreStr, satStr, muteBadge))
	}

	_ = bot.storage.UpdateState(func(s *model.State) {
		for _, res := range results {
			s.SetNode(res.ns)
		}
	})

	msg := fmt.Sprintf("📊 <b>Status (%d)</b> — <i>Score | Sat</i>\n\n%s", len(watchlist), strings.Join(lines, "\n"))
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
			return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Invalid ID <code>%s</code>", html.EscapeString(displayArg)))
		}
		nodeID := uint32(nodeID64)

		reqCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		satInfo, err := bot.nymClient.GetNodeSaturation(reqCtx, nodeID)
		if err != nil {
			return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ <b>#%d</b> error: %s", nodeID, html.EscapeString(err.Error())))
		}

		msg := fmt.Sprintf(
			"💰 <b>#%d Saturation: %.2f%%</b>\n"+
				"• Pledge: <code>%s NYM</code>\n"+
				"• Delegated: <code>%s NYM</code>\n"+
				"• Total: <code>%s NYM</code>\n"+
				"• Max Cap: <code>%s NYM</code>",
			satInfo.NodeID,
			satInfo.SaturationPercent,
			formatAmount(satInfo.OperatorStake/1e6),
			formatAmount(satInfo.DelegateStake/1e6),
			formatAmount(satInfo.TotalStakeNYM()),
			formatAmount(satInfo.SaturationPointNYM()),
		)
		return sendReply(b, ctx.EffectiveChat.Id, msg)
	}

	// All watchlist nodes saturation summary
	watchlist := bot.storage.GetWatchlist()
	if len(watchlist) == 0 {
		return sendReply(b, ctx.EffectiveChat.Id, "📋 <b>Watchlist empty.</b>\nUse <code>/add &lt;id&gt;</code>")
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
			lines = append(lines, fmt.Sprintf("• <b>#%d</b>: err", res.nodeID))
			continue
		}
		lines = append(lines, fmt.Sprintf("• <b>#%d</b>: <b>%.2f%%</b> (<code>%s NYM</code>)", res.nodeID, res.satInfo.SaturationPercent, formatAmount(res.satInfo.TotalStakeNYM())))
	}

	msg := fmt.Sprintf("💰 <b>Saturation (%d)</b>\n\n%s", len(watchlist), strings.Join(lines, "\n"))
	return sendReply(b, ctx.EffectiveChat.Id, msg)
}

func parseNodeIDArg(arg string) (uint32, string, bool) {
	trimmed := strings.TrimSpace(arg)
	displayArg := trimmed
	if len(displayArg) > 32 {
		displayArg = displayArg[:32] + "..."
	}
	nodeID64, err := strconv.ParseUint(trimmed, 10, 32)
	if err != nil || nodeID64 == 0 {
		return 0, displayArg, false
	}
	return uint32(nodeID64), displayArg, true
}

// HandleMute processes the /mute <node_id> [duration] command.
func (bot *Bot) HandleMute(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx == nil || ctx.EffectiveChat == nil {
		return nil
	}

	args := getCommandArgs(ctx)
	if len(args) == 0 {
		return sendReply(b, ctx.EffectiveChat.Id, "⚠️ <b>Usage:</b> <code>/mute &lt;id&gt; [duration]</code>\nExamples: <code>/mute 3182 12h</code> or <code>/mute 3182</code>")
	}

	nodeID, displayArg, ok := parseNodeIDArg(args[0])
	if !ok {
		return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Invalid ID <code>%s</code>", html.EscapeString(displayArg)))
	}

	if !bot.storage.GetState().HasWatchlist(nodeID) {
		return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("ℹ️ <b>#%d</b> not in watchlist.", nodeID))
	}

	if len(args) > 1 {
		durStr := strings.TrimSpace(args[1])
		dur, err := config.ParseDuration(durStr)
		if err != nil || dur <= 0 {
			return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Invalid duration <code>%s</code> (e.g. <code>3h</code>, <code>12h</code>, <code>1d</code>)", html.EscapeString(durStr)))
		}
		until := time.Now().UTC().Add(dur)
		if err := bot.storage.UpdateNodeState(nodeID, func(ns *model.NodeState) {
			ns.MutedUntil = &until
			ns.AckedUntilRecovery = false
		}); err != nil {
			return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ <b>#%d</b> save error: %s", nodeID, html.EscapeString(err.Error())))
		}
		return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("🔇 Muted <b>#%d</b> for <code>%s</code> (until %s, or recovery)", nodeID, html.EscapeString(durStr), until.Format("Jan 2 15:04 UTC")))
	}

	if err := bot.storage.UpdateNodeState(nodeID, func(ns *model.NodeState) {
		ns.AckedUntilRecovery = true
		ns.MutedUntil = nil
	}); err != nil {
		return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ <b>#%d</b> save error: %s", nodeID, html.EscapeString(err.Error())))
	}
	return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("🔇 Acknowledged <b>#%d</b> (reminders muted until recovery)", nodeID))
}

// HandleAck processes the /ack <node_id...> command, muting reminders until recovery.
func (bot *Bot) HandleAck(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx == nil || ctx.EffectiveChat == nil {
		return nil
	}

	args := getCommandArgs(ctx)
	if len(args) == 0 {
		return sendReply(b, ctx.EffectiveChat.Id, "⚠️ <b>Usage:</b> <code>/ack &lt;id...&gt;</code>")
	}

	for _, arg := range args {
		nodeID, displayArg, ok := parseNodeIDArg(arg)
		if !ok {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Invalid ID <code>%s</code>", html.EscapeString(displayArg)))
			continue
		}

		if !bot.storage.GetState().HasWatchlist(nodeID) {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("ℹ️ <b>#%d</b> not in watchlist.", nodeID))
			continue
		}

		if err := bot.storage.UpdateNodeState(nodeID, func(ns *model.NodeState) {
			ns.AckedUntilRecovery = true
			ns.MutedUntil = nil
		}); err != nil {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ <b>#%d</b> save error: %s", nodeID, html.EscapeString(err.Error())))
			continue
		}

		_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("🔇 Acknowledged <b>#%d</b> (reminders muted until recovery)", nodeID))
	}

	return nil
}

// HandleUnmute processes the /unmute <node_id...> command, clearing any active mute or acknowledgement.
func (bot *Bot) HandleUnmute(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx == nil || ctx.EffectiveChat == nil {
		return nil
	}

	args := getCommandArgs(ctx)
	if len(args) == 0 {
		return sendReply(b, ctx.EffectiveChat.Id, "⚠️ <b>Usage:</b> <code>/unmute &lt;id...&gt;</code>")
	}

	for _, arg := range args {
		nodeID, displayArg, ok := parseNodeIDArg(arg)
		if !ok {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Invalid ID <code>%s</code>", html.EscapeString(displayArg)))
			continue
		}

		if !bot.storage.GetState().HasWatchlist(nodeID) {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("ℹ️ <b>#%d</b> not in watchlist.", nodeID))
			continue
		}

		if err := bot.storage.UpdateNodeState(nodeID, func(ns *model.NodeState) {
			ns.MutedUntil = nil
			ns.AckedUntilRecovery = false
		}); err != nil {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ <b>#%d</b> save error: %s", nodeID, html.EscapeString(err.Error())))
			continue
		}

		_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("🔔 Unmuted <b>#%d</b>", nodeID))
	}

	return nil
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
