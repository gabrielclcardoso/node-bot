package state

import (
	"time"

	"github.com/gabrielclcardoso/node-bot/internal/model"
)

// EvaluateReminder checks whether a node in DEGRADED or UNREACHABLE state should emit
// a periodic reminder or an urgent score-drop alert. Intended for background monitor cycles only.
func (m *Machine) EvaluateReminder(ns *model.NodeState, now time.Time) Event {
	if ns == nil || ns.IsMuted(now) {
		return Event{Type: EventNone}
	}

	switch ns.State {
	case model.NodeStateDegraded:
		return m.evaluateDegradedReminder(ns, now)
	case model.NodeStateUnreachable:
		return m.evaluateUnreachableReminder(ns, now)
	default:
		return Event{Type: EventNone}
	}
}

func (m *Machine) evaluateDegradedReminder(ns *model.NodeState, now time.Time) Event {
	// Skip if one check away from recovery or experiencing a transient API error.
	if ns.ConsecutiveHealthy > 0 && ns.LastScore >= m.MinRoutingScore {
		return Event{Type: EventNone}
	}
	if ns.ConsecutiveUnreachable > 0 {
		return Event{Type: EventNone}
	}
	if !backfillAlertBaseline(ns, now, true) {
		return Event{Type: EventNone}
	}

	downtime := downtimeSince(ns.DegradedSince, now)

	if ev, fired := m.evaluateUrgentDrop(ns, now, downtime); fired {
		return ev
	}

	if len(m.ReminderSchedule) == 0 {
		return Event{Type: EventNone}
	}

	interval := m.nextReminderInterval(ns.ReminderCount)
	if now.Sub(*ns.LastAlertAt) < interval {
		return Event{Type: EventNone}
	}

	if isScoreImproved(ns.LastScore, ns.LastAlertScore, m.ReminderMinImprovement) {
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

func (m *Machine) evaluateUnreachableReminder(ns *model.NodeState, now time.Time) Event {
	// Skip if node is already responding and progressing toward recovery or DEGRADED.
	if ns.ConsecutiveHealthy > 0 || ns.ConsecutiveDegraded > 0 {
		return Event{Type: EventNone}
	}
	if !backfillAlertBaseline(ns, now, false) {
		return Event{Type: EventNone}
	}
	if len(m.ReminderSchedule) == 0 {
		return Event{Type: EventNone}
	}

	interval := m.nextReminderInterval(ns.ReminderCount)
	if now.Sub(*ns.LastAlertAt) < interval {
		return Event{Type: EventNone}
	}

	t := now
	ns.LastAlertAt = &t
	ns.ReminderCount++
	return Event{
		Type:             EventStillUnreachable,
		NodeID:           ns.NodeID,
		PreviousState:    model.NodeStateUnreachable,
		CurrentState:     model.NodeStateUnreachable,
		DowntimeDuration: downtimeSince(ns.DegradedSince, now),
		Consecutive:      ns.ReminderCount,
		Timestamp:        now,
	}
}

func (m *Machine) evaluateUrgentDrop(ns *model.NodeState, now time.Time, downtime time.Duration) (Event, bool) {
	if m.UrgentDropDelta <= 0 {
		return Event{}, false
	}

	droppedSignificantly := (ns.LastAlertScore-ns.LastScore)+1e-9 >= m.UrgentDropDelta
	collapsedToZero := ns.LastAlertScore > 0 && ns.LastScore == 0
	if !droppedSignificantly && !collapsedToZero {
		return Event{}, false
	}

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
	}, true
}

// backfillAlertBaseline populates missing alert timestamps on legacy state.json entries.
// Returns false when no prior DegradedSince existed (baseline was initialized to now).
func backfillAlertBaseline(ns *model.NodeState, now time.Time, trackScore bool) bool {
	if ns.LastAlertAt != nil {
		return true
	}
	if ns.DegradedSince != nil {
		ref := *ns.DegradedSince
		ns.LastAlertAt = &ref
		if trackScore && ns.LastAlertScore == 0 {
			ns.LastAlertScore = ns.LastScore
		}
		return true
	}
	t := now
	ns.DegradedSince = &t
	ns.LastAlertAt = &t
	if trackScore {
		ns.LastAlertScore = ns.LastScore
	}
	return false
}

func downtimeSince(since *time.Time, now time.Time) time.Duration {
	if since == nil {
		return 0
	}
	return now.Sub(*since)
}

func isScoreImproved(current, baseline, minImprovement float64) bool {
	gain := current - baseline
	if minImprovement == 0 {
		return gain > 1e-9
	}
	return gain+1e-9 >= minImprovement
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
