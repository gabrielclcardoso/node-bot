package state

import (
	"fmt"
	"html"
	"time"

	"github.com/gabrielclcardoso/node-bot/internal/model"
)

// EventType identifies the alerting event triggered by a state transition or reminder.
type EventType string

const (
	EventNone             EventType = "NONE"
	EventDegraded         EventType = "ALERT_DEGRADED"
	EventRecovered        EventType = "ALERT_RECOVERED"
	EventUnreachable      EventType = "ALERT_UNREACHABLE"
	EventStillDegraded    EventType = "REMINDER_DEGRADED"
	EventStillUnreachable EventType = "REMINDER_UNREACHABLE"
	EventUrgentDrop       EventType = "ALERT_URGENT_DROP"
)

// Event describes a significant state transition, reminder, or alert condition.
type Event struct {
	Type             EventType
	NodeID           uint32
	PreviousState    model.NodeStatus
	CurrentState     model.NodeStatus
	Score            float64
	PreviousScore    float64
	Threshold        float64
	DowntimeDuration time.Duration
	Consecutive      int
	Error            error
	Timestamp        time.Time
}

// Message returns a concise, mobile-friendly formatted message describing the event.
func (e Event) Message() string {
	switch e.Type {
	case EventDegraded:
		return fmt.Sprintf("⚠️ <b>#%d DEGRADED</b>: <code>%.4f</code> (min %.2f)", e.NodeID, e.Score, e.Threshold)
	case EventRecovered:
		if e.DowntimeDuration > 0 {
			return fmt.Sprintf("✅ <b>#%d RECOVERED</b>: <code>%.4f</code> (down %s)", e.NodeID, e.Score, formatDuration(e.DowntimeDuration))
		}
		return fmt.Sprintf("✅ <b>#%d RECOVERED</b>: <code>%.4f</code>", e.NodeID, e.Score)
	case EventUnreachable:
		if e.Error != nil {
			return fmt.Sprintf("🚨 <b>#%d UNREACHABLE</b> (%dx): %s", e.NodeID, e.Consecutive, html.EscapeString(e.Error.Error()))
		}
		return fmt.Sprintf("🚨 <b>#%d UNREACHABLE</b> (%dx)", e.NodeID, e.Consecutive)
	case EventStillDegraded:
		trend := "→ stalled"
		if e.Score < e.PreviousScore-0.0001 {
			trend = fmt.Sprintf("↘ from %.4f", e.PreviousScore)
		}
		if e.DowntimeDuration > 0 {
			return fmt.Sprintf("🔁 <b>#%d STILL DEGRADED</b>: <code>%.4f</code> (%s, down %s)", e.NodeID, e.Score, trend, formatDuration(e.DowntimeDuration))
		}
		return fmt.Sprintf("🔁 <b>#%d STILL DEGRADED</b>: <code>%.4f</code> (%s)", e.NodeID, e.Score, trend)
	case EventUrgentDrop:
		if e.DowntimeDuration > 0 {
			return fmt.Sprintf("📉 <b>#%d SCORE DROP</b>: <code>%.4f</code> (↘ from %.4f, down %s)", e.NodeID, e.Score, e.PreviousScore, formatDuration(e.DowntimeDuration))
		}
		return fmt.Sprintf("📉 <b>#%d SCORE DROP</b>: <code>%.4f</code> (↘ from %.4f)", e.NodeID, e.Score, e.PreviousScore)
	case EventStillUnreachable:
		if e.DowntimeDuration > 0 {
			return fmt.Sprintf("🔁 <b>#%d STILL UNREACHABLE</b> (down %s)", e.NodeID, formatDuration(e.DowntimeDuration))
		}
		return fmt.Sprintf("🔁 <b>#%d STILL UNREACHABLE</b>", e.NodeID)
	default:
		return ""
	}
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60

	if h > 0 {
		return fmt.Sprintf("%dh%dm%ds", h, m, s)
	}
	if m > 0 {
		return fmt.Sprintf("%dm%ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}
