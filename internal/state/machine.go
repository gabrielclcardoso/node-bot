package state

import (
	"errors"
	"fmt"
	"html"
	"time"

	"github.com/gabrielclcardoso/node-bot/internal/model"
	"github.com/gabrielclcardoso/node-bot/internal/nym"
)

// EventType identifies the alerting event triggered by a state transition.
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

const (
	DefaultDegradedThreshold      = 2
	DefaultHealthyThreshold       = 2
	DefaultUnreachableThreshold   = 3
	DefaultMinRoutingScore        = 0.95
	DefaultReminderMinImprovement = 0.01
	DefaultUrgentDropDelta        = 0.15
)

// DefaultReminderSchedule defines the default escalating reminder intervals (1h -> 3h -> 6h).
var DefaultReminderSchedule = []time.Duration{1 * time.Hour, 3 * time.Hour, 6 * time.Hour}

// Event describes a significant state transition or alert condition.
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

// MachineOption configures the state machine thresholds.
type MachineOption func(*Machine)

// WithDegradedThreshold sets the consecutive checks required to transition to DEGRADED.
func WithDegradedThreshold(n int) MachineOption {
	return func(m *Machine) {
		if n > 0 {
			m.DegradedThreshold = n
		}
	}
}

// WithHealthyThreshold sets the consecutive checks required to transition to HEALTHY.
func WithHealthyThreshold(n int) MachineOption {
	return func(m *Machine) {
		if n > 0 {
			m.HealthyThreshold = n
		}
	}
}

// WithUnreachableThreshold sets the consecutive API timeouts required to transition to UNREACHABLE.
func WithUnreachableThreshold(n int) MachineOption {
	return func(m *Machine) {
		if n > 0 {
			m.UnreachableThreshold = n
		}
	}
}

// WithReminderSchedule sets the reminder backoff schedule; an empty or nil slice disables scheduled reminders.
func WithReminderSchedule(schedule []time.Duration) MachineOption {
	return func(m *Machine) {
		if len(schedule) == 0 {
			m.ReminderSchedule = nil
			return
		}
		cp := make([]time.Duration, 0, len(schedule))
		for _, d := range schedule {
			if d > 0 {
				cp = append(cp, d)
			}
		}
		m.ReminderSchedule = cp
	}
}

// WithReminderMinImprovement sets the minimum score gain required to suppress a scheduled reminder.
func WithReminderMinImprovement(delta float64) MachineOption {
	return func(m *Machine) {
		if delta >= 0 && delta <= 1.0 {
			m.ReminderMinImprovement = delta
		}
	}
}

// WithUrgentDropDelta sets the score drop threshold for early urgent alerts (0 disables).
func WithUrgentDropDelta(delta float64) MachineOption {
	return func(m *Machine) {
		if delta >= 0 && delta <= 1.0 {
			m.UrgentDropDelta = delta
		}
	}
}

// Machine implements the hysteresis state machine for node health tracking.
type Machine struct {
	MinRoutingScore        float64
	DegradedThreshold      int
	HealthyThreshold       int
	UnreachableThreshold   int
	ReminderSchedule       []time.Duration
	ReminderMinImprovement float64
	UrgentDropDelta        float64
}

// NewMachine initializes a hysteresis state machine with default or custom thresholds.
func NewMachine(minRoutingScore float64, opts ...MachineOption) *Machine {
	if minRoutingScore <= 0 || minRoutingScore > 1.0 {
		minRoutingScore = DefaultMinRoutingScore
	}

	defaultSched := make([]time.Duration, len(DefaultReminderSchedule))
	copy(defaultSched, DefaultReminderSchedule)

	m := &Machine{
		MinRoutingScore:        minRoutingScore,
		DegradedThreshold:      DefaultDegradedThreshold,
		HealthyThreshold:       DefaultHealthyThreshold,
		UnreachableThreshold:   DefaultUnreachableThreshold,
		ReminderSchedule:       defaultSched,
		ReminderMinImprovement: DefaultReminderMinImprovement,
		UrgentDropDelta:        DefaultUrgentDropDelta,
	}

	for _, opt := range opts {
		opt(m)
	}

	return m
}

// ProcessCheck processes telemetry (score or error) for a node and returns an alerting Event if a threshold is crossed.
func (m *Machine) ProcessCheck(ns *model.NodeState, score float64, err error, now time.Time) Event {
	if err != nil {
		return m.ProcessError(ns, err, now)
	}
	return m.ProcessScore(ns, score, now)
}

// ProcessScore evaluates a successful routing score check against hysteresis thresholds.
func (m *Machine) ProcessScore(ns *model.NodeState, score float64, now time.Time) Event {
	if ns == nil {
		return Event{Type: EventNone}
	}

	prevState := ns.State
	ns.LastScore = score
	ns.LastChecked = now
	ns.ConsecutiveUnreachable = 0

	if score < m.MinRoutingScore {
		ns.ConsecutiveHealthy = 0
		ns.ConsecutiveDegraded++

		// Transition to DEGRADED if not already DEGRADED and threshold reached
		if prevState != model.NodeStateDegraded {
			if ns.ConsecutiveDegraded >= m.DegradedThreshold {
				ns.State = model.NodeStateDegraded
				if ns.DegradedSince == nil {
					t := now
					ns.DegradedSince = &t
				}
				alertAt := now
				ns.LastAlertAt = &alertAt
				ns.LastAlertScore = score
				ns.ReminderCount = 0
				return Event{
					Type:          EventDegraded,
					NodeID:        ns.NodeID,
					PreviousState: prevState,
					CurrentState:  model.NodeStateDegraded,
					Score:         score,
					Threshold:     m.MinRoutingScore,
					Consecutive:   ns.ConsecutiveDegraded,
					Timestamp:     now,
				}
			}
		}

		// Already degraded or waiting for next check
		return Event{Type: EventNone}
	}

	// score >= m.MinRoutingScore
	ns.ConsecutiveDegraded = 0
	ns.ConsecutiveHealthy++

	if prevState == model.NodeStateDegraded || prevState == model.NodeStateUnreachable {
		if ns.ConsecutiveHealthy >= m.HealthyThreshold {
			ns.State = model.NodeStateHealthy
			var downtime time.Duration
			if ns.DegradedSince != nil {
				downtime = now.Sub(*ns.DegradedSince)
				ns.DegradedSince = nil
			}
			ns.LastAlertAt = nil
			ns.LastAlertScore = 0
			ns.ReminderCount = 0
			ns.MutedUntil = nil
			ns.AckedUntilRecovery = false
			return Event{
				Type:             EventRecovered,
				NodeID:           ns.NodeID,
				PreviousState:    prevState,
				CurrentState:     model.NodeStateHealthy,
				Score:            score,
				Threshold:        m.MinRoutingScore,
				DowntimeDuration: downtime,
				Consecutive:      ns.ConsecutiveHealthy,
				Timestamp:        now,
			}
		}
		// Still waiting for 2nd healthy check
		return Event{Type: EventNone}
	}

	// Transition UNKNOWN (or uninitialized) node to HEALTHY on first healthy check without alert
	if prevState == model.NodeStateUnknown || prevState == "" {
		ns.State = model.NodeStateHealthy
	}

	return Event{Type: EventNone}
}

// ProcessError evaluates a check failure (e.g. timeout, unbonded, or API outage).
func (m *Machine) ProcessError(ns *model.NodeState, err error, now time.Time) Event {
	if ns == nil || err == nil {
		return Event{Type: EventNone}
	}

	// Unbonded or missing nodes have 0 routing performance
	if errors.Is(err, model.ErrNilAnnotation) || errors.Is(err, nym.ErrNodeUnbonded) || errors.Is(err, nym.ErrNodeNotFound) {
		return m.ProcessScore(ns, 0.0, now)
	}

	prevState := ns.State
	ns.LastChecked = now
	ns.ConsecutiveHealthy = 0
	ns.ConsecutiveDegraded = 0
	ns.ConsecutiveUnreachable++

	if prevState != model.NodeStateUnreachable {
		if ns.ConsecutiveUnreachable >= m.UnreachableThreshold {
			ns.State = model.NodeStateUnreachable
			ns.ConsecutiveDegraded = 0
			if ns.DegradedSince == nil {
				t := now
				ns.DegradedSince = &t
			}
			alertAt := now
			ns.LastAlertAt = &alertAt
			ns.ReminderCount = 0
			return Event{
				Type:          EventUnreachable,
				NodeID:        ns.NodeID,
				PreviousState: prevState,
				CurrentState:  model.NodeStateUnreachable,
				Consecutive:   ns.ConsecutiveUnreachable,
				Error:         err,
				Timestamp:     now,
			}
		}
	}

	return Event{Type: EventNone}
}

// EvaluateReminder checks whether a node in DEGRADED or UNREACHABLE state should emit
// a periodic reminder or an urgent score-drop alert. Intended for background monitor cycles only.
func (m *Machine) EvaluateReminder(ns *model.NodeState, now time.Time) Event {
	if ns == nil || ns.IsMuted(now) {
		return Event{Type: EventNone}
	}

	switch ns.State {
	case model.NodeStateDegraded:
		// Skip if one check away from recovery or experiencing a transient API error.
		if ns.ConsecutiveHealthy > 0 && ns.LastScore >= m.MinRoutingScore {
			return Event{Type: EventNone}
		}
		if ns.ConsecutiveUnreachable > 0 {
			return Event{Type: EventNone}
		}

		// Legacy state.json migration: backfill missing LastAlertAt/LastAlertScore.
		if ns.LastAlertAt == nil {
			if ns.DegradedSince != nil {
				ref := *ns.DegradedSince
				ns.LastAlertAt = &ref
				if ns.LastAlertScore == 0 {
					ns.LastAlertScore = ns.LastScore
				}
			} else {
				t := now
				ns.DegradedSince = &t
				ns.LastAlertAt = &t
				ns.LastAlertScore = ns.LastScore
				return Event{Type: EventNone}
			}
		}

		var downtime time.Duration
		if ns.DegradedSince != nil {
			downtime = now.Sub(*ns.DegradedSince)
		}

		// Urgent drop escalation before scheduled timer expires.
		if m.UrgentDropDelta > 0 {
			droppedSignificantly := (ns.LastAlertScore - ns.LastScore) + 1e-9 >= m.UrgentDropDelta
			collapsedToZero := ns.LastAlertScore > 0 && ns.LastScore == 0
			if droppedSignificantly || collapsedToZero {
				prev := ns.LastAlertScore
				t := now
				ns.LastAlertAt = &t
				ns.LastAlertScore = ns.LastScore
				return Event{
					Type:             EventUrgentDrop,
					NodeID:           ns.NodeID,
					PreviousState:    model.NodeStateDegraded,
					CurrentState:     model.NodeStateDegraded,
					Score:            ns.LastScore,
					PreviousScore:    prev,
					Threshold:        m.MinRoutingScore,
					DowntimeDuration: downtime,
					Timestamp:        now,
				}
			}
		}

		// Scheduled trend-aware reminder.
		if len(m.ReminderSchedule) > 0 {
			interval := m.nextReminderInterval(ns.ReminderCount)
			if now.Sub(*ns.LastAlertAt) >= interval {
				if ns.LastScore > ns.LastAlertScore+m.ReminderMinImprovement {
					// Meaningful improvement: suppress reminder and advance baseline.
					t := now
					ns.LastAlertAt = &t
					ns.LastAlertScore = ns.LastScore
					return Event{Type: EventNone}
				}
				prev := ns.LastAlertScore
				t := now
				ns.LastAlertAt = &t
				ns.LastAlertScore = ns.LastScore
				ns.ReminderCount++
				return Event{
					Type:             EventStillDegraded,
					NodeID:           ns.NodeID,
					PreviousState:    model.NodeStateDegraded,
					CurrentState:     model.NodeStateDegraded,
					Score:            ns.LastScore,
					PreviousScore:    prev,
					Threshold:        m.MinRoutingScore,
					DowntimeDuration: downtime,
					Consecutive:      ns.ReminderCount,
					Timestamp:        now,
				}
			}
		}

	case model.NodeStateUnreachable:
		if ns.ConsecutiveHealthy > 0 {
			return Event{Type: EventNone}
		}

		if ns.LastAlertAt == nil {
			if ns.DegradedSince != nil {
				ref := *ns.DegradedSince
				ns.LastAlertAt = &ref
			} else {
				t := now
				ns.DegradedSince = &t
				ns.LastAlertAt = &t
				return Event{Type: EventNone}
			}
		}

		var downtime time.Duration
		if ns.DegradedSince != nil {
			downtime = now.Sub(*ns.DegradedSince)
		}

		if len(m.ReminderSchedule) > 0 {
			interval := m.nextReminderInterval(ns.ReminderCount)
			if now.Sub(*ns.LastAlertAt) >= interval {
				t := now
				ns.LastAlertAt = &t
				ns.ReminderCount++
				return Event{
					Type:             EventStillUnreachable,
					NodeID:           ns.NodeID,
					PreviousState:    model.NodeStateUnreachable,
					CurrentState:     model.NodeStateUnreachable,
					DowntimeDuration: downtime,
					Consecutive:      ns.ReminderCount,
					Timestamp:        now,
				}
			}
		}
	}

	return Event{Type: EventNone}
}

func (m *Machine) nextReminderInterval(reminderCount int) time.Duration {
	if len(m.ReminderSchedule) == 0 {
		return 0
	}
	idx := reminderCount
	if idx < 0 {
		idx = 0
	}
	if idx >= len(m.ReminderSchedule) {
		idx = len(m.ReminderSchedule) - 1
	}
	return m.ReminderSchedule[idx]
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
