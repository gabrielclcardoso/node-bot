package telegram

import (
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/gabrielclcardoso/node-bot/internal/config"
	"github.com/gabrielclcardoso/node-bot/internal/model"
)

// applyWatchlistNodeUpdate atomically verifies watchlist membership and mutates a node's state.
func (bot *Bot) applyWatchlistNodeUpdate(nodeID uint32, mutate func(*model.NodeState)) (bool, error) {
	watched := false
	err := bot.storage.UpdateState(func(s *model.State) {
		if !s.HasWatchlist(nodeID) {
			return
		}
		watched = true
		ns, exists := s.GetNode(nodeID)
		if !exists {
			ns = model.NodeState{
				NodeID: nodeID,
				State:  model.NodeStateUnknown,
			}
		}
		mutate(&ns)
		s.SetNode(ns)
	})
	return watched, err
}

func (bot *Bot) applyMuteArgs(b *gotgbot.Bot, chatID int64, idArgs []string, until *time.Time, durLabel string) {
	for _, arg := range idArgs {
		nodeID, displayArg, ok := parseNodeIDArg(arg)
		if !ok {
			_ = sendReply(b, chatID, fmt.Sprintf("❌ Invalid ID <code>%s</code>", html.EscapeString(displayArg)))
			continue
		}

		watched, err := bot.applyWatchlistNodeUpdate(nodeID, func(ns *model.NodeState) {
			if until != nil {
				t := *until
				ns.MutedUntil = &t
				ns.AckedUntilRecovery = false
			} else {
				ns.AckedUntilRecovery = true
				ns.MutedUntil = nil
			}
		})
		if err != nil {
			_ = sendReply(b, chatID, fmt.Sprintf("❌ <b>#%d</b> save error: %s", nodeID, html.EscapeString(err.Error())))
			continue
		}
		if !watched {
			_ = sendReply(b, chatID, fmt.Sprintf("ℹ️ <b>#%d</b> not in watchlist.", nodeID))
			continue
		}

		if until != nil {
			_ = sendReply(b, chatID, fmt.Sprintf("🔇 Muted <b>#%d</b> for <code>%s</code> (until %s, or recovery)", nodeID, html.EscapeString(durLabel), until.Format("Jan 2 15:04 UTC")))
		} else {
			_ = sendReply(b, chatID, fmt.Sprintf("🔇 Acknowledged <b>#%d</b> (reminders muted until recovery)", nodeID))
		}
	}
}

// HandleMute processes the /mute <node_id...> [duration] command.
func (bot *Bot) HandleMute(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx == nil || ctx.EffectiveChat == nil {
		return nil
	}

	args := getCommandArgs(ctx)
	if len(args) == 0 {
		return sendReply(b, ctx.EffectiveChat.Id, "⚠️ <b>Usage:</b> <code>/mute &lt;id...&gt; [duration]</code>\nExamples: <code>/mute 3182 12h</code> or <code>/mute 3182</code>")
	}

	if len(args) >= 2 {
		last := strings.TrimSpace(args[len(args)-1])
		if _, _, isID := parseNodeIDArg(last); !isID {
			dur, err := config.ParseDurationWithUnit(last)
			if err != nil || dur <= 0 {
				return sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ Invalid duration <code>%s</code> (use a unit like <code>30m</code>, <code>12h</code>, <code>1d</code>)", html.EscapeString(truncateDisplay(last, 32))))
			}
			until := bot.now().Add(dur)
			bot.applyMuteArgs(b, ctx.EffectiveChat.Id, args[:len(args)-1], &until, truncateDisplay(last, 32))
			return nil
		}
	}

	bot.applyMuteArgs(b, ctx.EffectiveChat.Id, args, nil, "")
	return nil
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

	bot.applyMuteArgs(b, ctx.EffectiveChat.Id, args, nil, "")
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

		watched, err := bot.applyWatchlistNodeUpdate(nodeID, func(ns *model.NodeState) {
			ns.MutedUntil = nil
			ns.AckedUntilRecovery = false
		})
		if err != nil {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("❌ <b>#%d</b> save error: %s", nodeID, html.EscapeString(err.Error())))
			continue
		}
		if !watched {
			_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("ℹ️ <b>#%d</b> not in watchlist.", nodeID))
			continue
		}

		_ = sendReply(b, ctx.EffectiveChat.Id, fmt.Sprintf("🔔 Unmuted <b>#%d</b>", nodeID))
	}

	return nil
}
