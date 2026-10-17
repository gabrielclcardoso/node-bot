package telegram

import (
	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers"
)

// SilentAuthMiddleware wraps a gotgbot handler response with authorization check.
// If the incoming update's effective chat ID does not match authorizedChatID,
// it returns ext.EndGroups silently without sending any reply to the chat.
func SilentAuthMiddleware(authorizedChatID int64, next handlers.Response) handlers.Response {
	return func(b *gotgbot.Bot, ctx *ext.Context) error {
		if ctx.EffectiveChat == nil || ctx.EffectiveChat.Id != authorizedChatID {
			return ext.EndGroups
		}
		return next(b, ctx)
	}
}

// SilentAuthHandler is a dispatcher-level handler (group -1) that drops any updates
// originating from unauthorized chats before other handlers are evaluated.
type SilentAuthHandler struct {
	AuthorizedChatID int64
}

// CheckUpdate matches any update whose EffectiveChat is missing or does not match AuthorizedChatID.
func (h SilentAuthHandler) CheckUpdate(b *gotgbot.Bot, ctx *ext.Context) bool {
	return ctx.EffectiveChat == nil || ctx.EffectiveChat.Id != h.AuthorizedChatID
}

// HandleUpdate halts group iteration silently for unauthorized chats.
func (h SilentAuthHandler) HandleUpdate(b *gotgbot.Bot, ctx *ext.Context) error {
	return ext.EndGroups
}

// Name returns the unique handler name.
func (h SilentAuthHandler) Name() string {
	return "silent_auth_handler"
}
