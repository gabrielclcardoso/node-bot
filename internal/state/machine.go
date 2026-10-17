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
	EventNone        EventType = "NONE"
	EventDegraded    EventType = "ALERT_DEGRADED"
	EventRecovered   EventType = "ALERT_RECOVERED"
	EventUnreachable EventType = "ALERT_UNREACHABLE"
)

const (
	DefaultDegradedThreshold    = 2
	DefaultHealthyThreshold     = 2
	DefaultUnreachableThreshold = 3
	DefaultMinRoutingScore      = 0.95
)

// Event describes a significant state transition or alert condition.
type Event struct {
	Type             EventType
	NodeID           uint32
	PreviousState    model.NodeStatus
	CurrentState     model.NodeStatus
	Score            float64
	Threshold        float64
	DowntimeDuration time.Duration
	Consecutive      int
	Error            error
	Timestamp        time.Time
}

// Message returns a user-friendly formatted message describing the event.
func (e Event) Message() string {
	switch e.Type {
	case EventDegraded:
		return fmt.Sprintf("⚠️ Node %d DEGRADED: routing score %.4f (threshold: %.2f)", e.NodeID, e.Score, e.Threshold)
	case EventRecovered:
		if e.DowntimeDuration > 0 {
			return fmt.Sprintf("✅ Node %d RECOVERED: routing score %.4f (Downtime: %s)", e.NodeID, e.Score, formatDuration(e.DowntimeDuration))
		}
		return fmt.Sprintf("✅ Node %d RECOVERED: routing score %.4f", e.NodeID, e.Score)
	case EventUnreachable:
		if e.Error != nil {
			return fmt.Sprintf("🚨 Node %d UNREACHABLE: %d consecutive API failures (%s)", e.NodeID, e.Consecutive, html.EscapeString(e.Error.Error()))
		}
		return fmt.Sprintf("🚨 Node %d UNREACHABLE: %d consecutive API failures", e.NodeID, e.Consecutive)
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

// Machine implements the hysteresis state machine for node health tracking.
type Machine struct {
	MinRoutingScore      float64
	DegradedThreshold    int
	HealthyThreshold     int
	UnreachableThreshold int
}

// NewMachine initializes a hysteresis state machine with default or custom thresholds.
func NewMachine(minRoutingScore float64, opts ...MachineOption) *Machine {
	if minRoutingScore <= 0 || minRoutingScore > 1.0 {
		minRoutingScore = DefaultMinRoutingScore
	}

	m := &Machine{
		MinRoutingScore:      minRoutingScore,
		DegradedThreshold:    DefaultDegradedThreshold,
		HealthyThreshold:     DefaultHealthyThreshold,
		UnreachableThreshold: DefaultUnreachableThreshold,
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
