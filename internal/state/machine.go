package state

import (
	"errors"
	"time"

	"github.com/gabrielclcardoso/node-bot/internal/model"
	"github.com/gabrielclcardoso/node-bot/internal/nym"
)

const (
	DefaultDegradedThreshold      = 2
	DefaultHealthyThreshold       = 2
	DefaultUnreachableThreshold   = 3
	DefaultMinRoutingScore        = 0.95
	DefaultReminderMinImprovement = 0.01
	DefaultUrgentDropDelta        = 0.15
)

// DefaultReminderSchedule returns a fresh copy of the default escalating reminder intervals (1h -> 3h -> 6h).
func DefaultReminderSchedule() []time.Duration {
	return []time.Duration{1 * time.Hour, 3 * time.Hour, 6 * time.Hour}
}

// ReminderConfig groups reminder and urgent-drop configuration for NewMachine.
type ReminderConfig struct {
	Schedule        []time.Duration
	MinImprovement  float64
	UrgentDropDelta float64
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

// WithReminderConfig applies all reminder and urgent-drop settings in a single option.
func WithReminderConfig(rc ReminderConfig) MachineOption {
	return func(m *Machine) {
		WithReminderSchedule(rc.Schedule)(m)
		WithReminderMinImprovement(rc.MinImprovement)(m)
		WithUrgentDropDelta(rc.UrgentDropDelta)(m)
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
	if !(minRoutingScore > 0 && minRoutingScore <= 1.0) {
		minRoutingScore = DefaultMinRoutingScore
	}

	m := &Machine{
		MinRoutingScore:        minRoutingScore,
		DegradedThreshold:      DefaultDegradedThreshold,
		HealthyThreshold:       DefaultHealthyThreshold,
		UnreachableThreshold:   DefaultUnreachableThreshold,
		ReminderSchedule:       DefaultReminderSchedule(),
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
		if prevState != model.NodeStateDegraded && ns.ConsecutiveDegraded >= m.DegradedThreshold {
			ns.State = model.NodeStateDegraded
			if ns.DegradedSince == nil {
				t := now
				ns.DegradedSince = &t
			}
			alertAt := now
			ns.LastAlertAt = &alertAt
			ns.LastAlertScore = score
			ns.ReminderCount = 0
			if prevState == model.NodeStateHealthy || prevState == model.NodeStateUnknown || prevState == "" {
				ns.AckedUntilRecovery = false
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

	if prevState != model.NodeStateUnreachable && ns.ConsecutiveUnreachable >= m.UnreachableThreshold {
		ns.State = model.NodeStateUnreachable
		ns.ConsecutiveDegraded = 0
		if ns.DegradedSince == nil {
			t := now
			ns.DegradedSince = &t
		}
		alertAt := now
		ns.LastAlertAt = &alertAt
		ns.ReminderCount = 0
		if prevState == model.NodeStateHealthy || prevState == model.NodeStateUnknown || prevState == "" {
			ns.AckedUntilRecovery = false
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

	return Event{Type: EventNone}
}
