package state

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gabrielclcardoso/node-bot/internal/model"
	"github.com/gabrielclcardoso/node-bot/internal/nym"
)

func TestHysteresisHealthyToDegraded(t *testing.T) {
	m := NewMachine(0.95)
	now := time.Now()

	ns := &model.NodeState{
		NodeID: 3182,
		State:  model.NodeStateHealthy,
	}

	// 1st degraded check (< 0.95): should remain HEALTHY due to hysteresis
	ev1 := m.ProcessCheck(ns, 0.90, nil, now)
	if ev1.Type != EventNone {
		t.Fatalf("expected EventNone on 1st degraded check, got: %s", ev1.Type)
	}
	if ns.State != model.NodeStateHealthy {
		t.Fatalf("expected state to remain HEALTHY after 1 check, got: %s", ns.State)
	}
	if ns.ConsecutiveDegraded != 1 {
		t.Errorf("expected ConsecutiveDegraded=1, got: %d", ns.ConsecutiveDegraded)
	}

	// 2nd degraded check (< 0.95): triggers ALERT_DEGRADED
	now = now.Add(15 * time.Minute)
	ev2 := m.ProcessCheck(ns, 0.88, nil, now)
	if ev2.Type != EventDegraded {
		t.Fatalf("expected EventDegraded on 2nd degraded check, got: %s", ev2.Type)
	}
	if ns.State != model.NodeStateDegraded {
		t.Fatalf("expected state to transition to DEGRADED, got: %s", ns.State)
	}
	if ns.DegradedSince == nil {
		t.Fatalf("expected DegradedSince to be set")
	}
	if !strings.Contains(ev2.Message(), "DEGRADED") {
		t.Errorf("unexpected message format: %s", ev2.Message())
	}

	// 3rd degraded check: remains DEGRADED, no duplicate alert
	now = now.Add(15 * time.Minute)
	ev3 := m.ProcessCheck(ns, 0.85, nil, now)
	if ev3.Type != EventNone {
		t.Fatalf("expected EventNone on 3rd degraded check, got: %s", ev3.Type)
	}
	if ns.State != model.NodeStateDegraded {
		t.Fatalf("expected state to remain DEGRADED, got: %s", ns.State)
	}
}

func TestHysteresisDegradedToHealthy(t *testing.T) {
	m := NewMachine(0.95)
	degradedStart := time.Now().Add(-1 * time.Hour)

	ns := &model.NodeState{
		NodeID:              3182,
		State:               model.NodeStateDegraded,
		ConsecutiveDegraded: 3,
		DegradedSince:       &degradedStart,
	}

	now := time.Now()

	// 1st healthy check (>= 0.95): should remain DEGRADED awaiting confirmation
	ev1 := m.ProcessCheck(ns, 0.99, nil, now)
	if ev1.Type != EventNone {
		t.Fatalf("expected EventNone on 1st healthy check, got: %s", ev1.Type)
	}
	if ns.State != model.NodeStateDegraded {
		t.Fatalf("expected state to remain DEGRADED, got: %s", ns.State)
	}
	if ns.ConsecutiveHealthy != 1 {
		t.Errorf("expected ConsecutiveHealthy=1, got: %d", ns.ConsecutiveHealthy)
	}
	if ns.ConsecutiveDegraded != 0 {
		t.Errorf("expected ConsecutiveDegraded to reset to 0, got: %d", ns.ConsecutiveDegraded)
	}

	// 2nd healthy check: recovers to HEALTHY and triggers ALERT_RECOVERED with downtime
	now = now.Add(15 * time.Minute)
	ev2 := m.ProcessCheck(ns, 0.995, nil, now)
	if ev2.Type != EventRecovered {
		t.Fatalf("expected EventRecovered on 2nd healthy check, got: %s", ev2.Type)
	}
	if ns.State != model.NodeStateHealthy {
		t.Fatalf("expected state to transition to HEALTHY, got: %s", ns.State)
	}
	if ns.DegradedSince != nil {
		t.Errorf("expected DegradedSince to be cleared after recovery")
	}
	if ev2.DowntimeDuration <= 0 {
		t.Errorf("expected positive downtime duration, got: %v", ev2.DowntimeDuration)
	}
	if !strings.Contains(ev2.Message(), "RECOVERED") || !strings.Contains(ev2.Message(), "down ") {
		t.Errorf("unexpected recovery message format: %s", ev2.Message())
	}

	// 3rd healthy check: stays HEALTHY, no duplicate alert
	now = now.Add(15 * time.Minute)
	ev3 := m.ProcessCheck(ns, 0.999, nil, now)
	if ev3.Type != EventNone {
		t.Fatalf("expected EventNone on subsequent healthy check, got: %s", ev3.Type)
	}
}

func TestTransientDipsAndSpikes(t *testing.T) {
	m := NewMachine(0.95)
	now := time.Now()

	ns := &model.NodeState{
		NodeID: 4055,
		State:  model.NodeStateHealthy,
	}

	// Transient dip: 1 degraded check followed immediately by healthy check
	ev1 := m.ProcessCheck(ns, 0.80, nil, now)
	if ev1.Type != EventNone || ns.State != model.NodeStateHealthy {
		t.Fatalf("unexpected state after 1 dip")
	}

	now = now.Add(15 * time.Minute)
	ev2 := m.ProcessCheck(ns, 0.98, nil, now)
	if ev2.Type != EventNone || ns.State != model.NodeStateHealthy {
		t.Fatalf("unexpected state after recovery from 1 dip")
	}
	if ns.ConsecutiveDegraded != 0 {
		t.Errorf("expected ConsecutiveDegraded reset to 0, got: %d", ns.ConsecutiveDegraded)
	}

	// Transition to DEGRADED
	now = now.Add(15 * time.Minute)
	m.ProcessCheck(ns, 0.80, nil, now)
	now = now.Add(15 * time.Minute)
	m.ProcessCheck(ns, 0.80, nil, now)
	if ns.State != model.NodeStateDegraded {
		t.Fatalf("expected DEGRADED state")
	}

	// Transient spike while DEGRADED: 1 healthy check followed immediately by degraded
	now = now.Add(15 * time.Minute)
	ev3 := m.ProcessCheck(ns, 0.99, nil, now)
	if ev3.Type != EventNone || ns.State != model.NodeStateDegraded {
		t.Fatalf("unexpected recovery after only 1 spike")
	}

	now = now.Add(15 * time.Minute)
	ev4 := m.ProcessCheck(ns, 0.85, nil, now)
	if ev4.Type != EventNone || ns.State != model.NodeStateDegraded {
		t.Fatalf("unexpected event on return to degraded")
	}
}

func TestHysteresisUnreachableAndRecovery(t *testing.T) {
	m := NewMachine(0.95)
	now := time.Now()

	ns := &model.NodeState{
		NodeID: 1234,
		State:  model.NodeStateHealthy,
	}

	apiErr := nym.ErrAPIUnavailable

	// 1st timeout: keep HEALTHY
	ev1 := m.ProcessCheck(ns, 0, apiErr, now)
	if ev1.Type != EventNone || ns.State != model.NodeStateHealthy {
		t.Fatalf("expected HEALTHY after 1 timeout")
	}

	// 2nd timeout: keep HEALTHY
	now = now.Add(15 * time.Minute)
	ev2 := m.ProcessCheck(ns, 0, apiErr, now)
	if ev2.Type != EventNone || ns.State != model.NodeStateHealthy {
		t.Fatalf("expected HEALTHY after 2 timeouts")
	}

	// 3rd timeout: transition to UNREACHABLE with ALERT_UNREACHABLE
	now = now.Add(15 * time.Minute)
	ev3 := m.ProcessCheck(ns, 0, apiErr, now)
	if ev3.Type != EventUnreachable || ns.State != model.NodeStateUnreachable {
		t.Fatalf("expected UNREACHABLE after 3 timeouts, got: %s", ev3.Type)
	}
	if !strings.Contains(ev3.Message(), "UNREACHABLE") {
		t.Errorf("unexpected unreachable message: %s", ev3.Message())
	}

	// 4th timeout: stays UNREACHABLE, no repeated alert
	now = now.Add(15 * time.Minute)
	ev4 := m.ProcessCheck(ns, 0, apiErr, now)
	if ev4.Type != EventNone {
		t.Fatalf("expected EventNone on 4th timeout, got: %s", ev4.Type)
	}

	// Recovery from UNREACHABLE requires 2 consecutive healthy checks
	now = now.Add(15 * time.Minute)
	ev5 := m.ProcessCheck(ns, 0.98, nil, now)
	if ev5.Type != EventNone || ns.State != model.NodeStateUnreachable {
		t.Fatalf("expected UNREACHABLE after 1 healthy check")
	}

	now = now.Add(15 * time.Minute)
	ev6 := m.ProcessCheck(ns, 0.98, nil, now)
	if ev6.Type != EventRecovered || ns.State != model.NodeStateHealthy {
		t.Fatalf("expected EventRecovered after 2 healthy checks from UNREACHABLE")
	}
}

func TestUnbondedNodeTreatedAsDegraded(t *testing.T) {
	m := NewMachine(0.95)
	now := time.Now()

	ns := &model.NodeState{
		NodeID: 7777,
		State:  model.NodeStateHealthy,
	}

	// 1st unbonded error
	ev1 := m.ProcessCheck(ns, 0, nym.ErrNodeUnbonded, now)
	if ev1.Type != EventNone || ns.State != model.NodeStateHealthy {
		t.Fatalf("expected HEALTHY after 1 unbonded check")
	}

	// 2nd unbonded error -> triggers ALERT_DEGRADED
	now = now.Add(15 * time.Minute)
	ev2 := m.ProcessCheck(ns, 0, nym.ErrNodeUnbonded, now)
	if ev2.Type != EventDegraded || ns.State != model.NodeStateDegraded {
		t.Fatalf("expected DEGRADED after 2 unbonded checks")
	}
}

func TestInitialUnknownNode(t *testing.T) {
	m := NewMachine(0.95)
	now := time.Now()

	// Initial node has UNKNOWN state
	ns := &model.NodeState{
		NodeID: 9999,
		State:  model.NodeStateUnknown,
	}

	// 1st check healthy: transitions directly to HEALTHY without alert
	ev1 := m.ProcessCheck(ns, 0.98, nil, now)
	if ev1.Type != EventNone {
		t.Fatalf("expected EventNone for initial node healthy check, got: %s", ev1.Type)
	}
	if ns.State != model.NodeStateHealthy {
		t.Fatalf("expected state to be HEALTHY, got: %s", ns.State)
	}

	// Test initial node starting with degraded score
	nsDegraded := &model.NodeState{
		NodeID: 8888,
		State:  model.NodeStateUnknown,
	}
	ev2 := m.ProcessCheck(nsDegraded, 0.80, nil, now)
	if ev2.Type != EventNone {
		t.Fatalf("expected EventNone on 1st degraded check from UNKNOWN")
	}
	now = now.Add(15 * time.Minute)
	ev3 := m.ProcessCheck(nsDegraded, 0.80, nil, now)
	if ev3.Type != EventDegraded || nsDegraded.State != model.NodeStateDegraded {
		t.Fatalf("expected ALERT_DEGRADED after 2 consecutive degraded checks from UNKNOWN")
	}
}

func TestMachineOptionsAndEdgeCases(t *testing.T) {
	m := NewMachine(
		0.90,
		WithDegradedThreshold(3),
		WithHealthyThreshold(3),
		WithUnreachableThreshold(5),
	)

	if m.MinRoutingScore != 0.90 {
		t.Errorf("expected 0.90 min score, got: %f", m.MinRoutingScore)
	}
	if m.DegradedThreshold != 3 {
		t.Errorf("expected DegradedThreshold=3, got: %d", m.DegradedThreshold)
	}
	if m.HealthyThreshold != 3 {
		t.Errorf("expected HealthyThreshold=3, got: %d", m.HealthyThreshold)
	}
	if m.UnreachableThreshold != 5 {
		t.Errorf("expected UnreachableThreshold=5, got: %d", m.UnreachableThreshold)
	}

	// Nil inputs
	if ev := m.ProcessCheck(nil, 0.99, nil, time.Now()); ev.Type != EventNone {
		t.Errorf("expected EventNone for nil NodeState")
	}
	if ev := m.ProcessError(nil, errors.New("boom"), time.Now()); ev.Type != EventNone {
		t.Errorf("expected EventNone for nil NodeState")
	}

	// Duration formatting
	d1 := formatDuration(45 * time.Second)
	if d1 != "45s" {
		t.Errorf("expected 45s, got: %s", d1)
	}
	d2 := formatDuration(12*time.Minute + 30*time.Second)
	if d2 != "12m30s" {
		t.Errorf("expected 12m30s, got: %s", d2)
	}
	d3 := formatDuration(2*time.Hour + 15*time.Minute + 10*time.Second)
	if d3 != "2h15m10s" {
		t.Errorf("expected 2h15m10s, got: %s", d3)
	}

	// Negative duration formatting should clamp to 0s
	dNeg := formatDuration(-10 * time.Second)
	if dNeg != "0s" {
		t.Errorf("expected 0s for negative duration, got: %s", dNeg)
	}
}

func TestHTMLSafetyOfMessages(t *testing.T) {
	// Verify degraded alert has no raw '<' that would break Telegram HTML mode
	degradedEv := Event{
		Type:      EventDegraded,
		NodeID:    1234,
		Score:     0.88,
		Threshold: 0.95,
	}
	msg := degradedEv.Message()
	if strings.Contains(msg, "< threshold") {
		t.Errorf("message contains unescaped '< threshold' which breaks Telegram HTML parser: %s", msg)
	}

	// Verify unreachable alert escapes error string with HTML tags
	unreachEv := Event{
		Type:        EventUnreachable,
		NodeID:      1234,
		Consecutive: 3,
		Error:       errors.New("dial error <connection timeout & refused>"),
	}
	unreachMsg := unreachEv.Message()
	if strings.Contains(unreachMsg, "<connection") || strings.Contains(unreachMsg, "& refused") {
		t.Errorf("unreachable message contains unescaped HTML characters: %s", unreachMsg)
	}
	if !strings.Contains(unreachMsg, "&lt;connection timeout &amp; refused&gt;") {
		t.Errorf("unreachable message should have escaped HTML entities: %s", unreachMsg)
	}

	// Nil error unreachable event
	unreachNil := Event{
		Type:        EventUnreachable,
		NodeID:      1234,
		Consecutive: 3,
		Error:       nil,
	}
	if strings.Contains(unreachNil.Message(), "<nil>") {
		t.Errorf("unreachable message should not format nil error as <nil>: %s", unreachNil.Message())
	}
}

func TestUnreachableToDegradedHysteresis(t *testing.T) {
	m := NewMachine(0.95)
	now := time.Now()

	ns := &model.NodeState{
		NodeID:              1234,
		State:               model.NodeStateDegraded,
		ConsecutiveDegraded: 4, // Was already degraded
	}

	apiErr := nym.ErrAPIUnavailable

	// Transitions to UNREACHABLE on 3 timeouts
	m.ProcessCheck(ns, 0, apiErr, now)
	m.ProcessCheck(ns, 0, apiErr, now.Add(15*time.Minute))
	evUnreach := m.ProcessCheck(ns, 0, apiErr, now.Add(30*time.Minute))
	if evUnreach.Type != EventUnreachable || ns.State != model.NodeStateUnreachable {
		t.Fatalf("expected UNREACHABLE state")
	}

	// API recovers, but score is degraded (0.80):
	// Check 1: must NOT transition to DEGRADED on check 1 because ConsecutiveDegraded was reset
	now = now.Add(45 * time.Minute)
	ev1 := m.ProcessCheck(ns, 0.80, nil, now)
	if ev1.Type != EventNone {
		t.Fatalf("expected EventNone on check 1 after UNREACHABLE, got: %s", ev1.Type)
	}
	if ns.State != model.NodeStateUnreachable {
		t.Fatalf("state should remain UNREACHABLE after only 1 degraded check, got: %s", ns.State)
	}
	if ns.ConsecutiveDegraded != 1 {
		t.Errorf("expected ConsecutiveDegraded=1, got: %d", ns.ConsecutiveDegraded)
	}

	// Check 2: transitions to DEGRADED
	now = now.Add(15 * time.Minute)
	ev2 := m.ProcessCheck(ns, 0.80, nil, now)
	if ev2.Type != EventDegraded || ns.State != model.NodeStateDegraded {
		t.Fatalf("expected transition to DEGRADED on 2nd degraded check, got: %s", ev2.Type)
	}
}

func TestOutageResetsDegradedCount(t *testing.T) {
	m := NewMachine(0.95)
	now := time.Now()

	ns := &model.NodeState{
		NodeID: 1234,
		State:  model.NodeStateHealthy,
	}

	// Check 1: score below threshold
	m.ProcessCheck(ns, 0.80, nil, now)
	if ns.ConsecutiveDegraded != 1 {
		t.Fatalf("expected ConsecutiveDegraded=1")
	}

	// Check 2: API timeout occurs -> must reset ConsecutiveDegraded to 0 so non-consecutive score dips don't trigger alert
	now = now.Add(15 * time.Minute)
	m.ProcessCheck(ns, 0, nym.ErrAPIUnavailable, now)
	if ns.ConsecutiveDegraded != 0 {
		t.Fatalf("expected ConsecutiveDegraded to be reset to 0 after timeout, got: %d", ns.ConsecutiveDegraded)
	}

	// Check 3: another low score -> should only be count 1, not trigger DEGRADED
	now = now.Add(15 * time.Minute)
	ev3 := m.ProcessCheck(ns, 0.80, nil, now)
	if ev3.Type != EventNone || ns.State != model.NodeStateHealthy {
		t.Fatalf("expected state to remain HEALTHY after non-consecutive score dip")
	}
	if ns.ConsecutiveDegraded != 1 {
		t.Errorf("expected ConsecutiveDegraded=1, got: %d", ns.ConsecutiveDegraded)
	}
}

func TestEvaluateReminderEscalatingAndFixedAndDisabled(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

	t.Run("default escalating backoff 1h -> 3h -> 6h", func(t *testing.T) {
		m := NewMachine(0.95)
		ns := &model.NodeState{NodeID: 3182, State: model.NodeStateHealthy}

		// Transition to DEGRADED at t0+15m
		m.ProcessCheck(ns, 0.85, nil, t0)
		evInit := m.ProcessCheck(ns, 0.85, nil, t0.Add(15*time.Minute))
		if evInit.Type != EventDegraded {
			t.Fatalf("expected EventDegraded, got %s", evInit.Type)
		}

		// Before 1h: no reminder
		if ev := m.EvaluateReminder(ns, t0.Add(1*time.Hour)); ev.Type != EventNone {
			t.Fatalf("expected EventNone before 1h, got %s", ev.Type)
		}

		// At +1h (1h15m from t0): 1st reminder
		r1Time := t0.Add(1*time.Hour + 15*time.Minute)
		ev1 := m.EvaluateReminder(ns, r1Time)
		if ev1.Type != EventStillDegraded || ns.ReminderCount != 1 {
			t.Fatalf("expected 1st EventStillDegraded, got %s (count=%d)", ev1.Type, ns.ReminderCount)
		}
		if !strings.Contains(ev1.Message(), "STILL DEGRADED") || !strings.Contains(ev1.Message(), "→ stalled") {
			t.Errorf("unexpected reminder message: %s", ev1.Message())
		}

		// At +2h from r1: no reminder yet (needs 3h)
		if ev := m.EvaluateReminder(ns, r1Time.Add(2*time.Hour)); ev.Type != EventNone {
			t.Fatalf("expected EventNone before 3h interval, got %s", ev.Type)
		}

		// At +3h from r1 with slight drop: 2nd reminder
		r2Time := r1Time.Add(3 * time.Hour)
		m.ProcessCheck(ns, 0.82, nil, r2Time)
		ev2 := m.EvaluateReminder(ns, r2Time)
		if ev2.Type != EventStillDegraded || ns.ReminderCount != 2 {
			t.Fatalf("expected 2nd EventStillDegraded, got %s (count=%d)", ev2.Type, ns.ReminderCount)
		}
		if !strings.Contains(ev2.Message(), "↘ from 0.8500") {
			t.Errorf("expected downward trend in message, got: %s", ev2.Message())
		}

		// At +5h from r2: no reminder yet (needs 6h)
		if ev := m.EvaluateReminder(ns, r2Time.Add(5*time.Hour)); ev.Type != EventNone {
			t.Fatalf("expected EventNone before 6h interval, got %s", ev.Type)
		}

		// At +6h from r2: 3rd reminder, and still capped at 6h thereafter
		r3Time := r2Time.Add(6 * time.Hour)
		ev3 := m.EvaluateReminder(ns, r3Time)
		if ev3.Type != EventStillDegraded || ns.ReminderCount != 3 {
			t.Fatalf("expected 3rd EventStillDegraded, got %s (count=%d)", ev3.Type, ns.ReminderCount)
		}
		if ev := m.EvaluateReminder(ns, r3Time.Add(6*time.Hour)); ev.Type != EventStillDegraded || ns.ReminderCount != 4 {
			t.Fatalf("expected 4th EventStillDegraded after capped 6h, got %s (count=%d)", ev.Type, ns.ReminderCount)
		}
	})

	t.Run("fixed interval 3h", func(t *testing.T) {
		m := NewMachine(0.95, WithReminderSchedule([]time.Duration{3 * time.Hour}))
		ns := &model.NodeState{NodeID: 3182, State: model.NodeStateHealthy}
		m.ProcessCheck(ns, 0.85, nil, t0)
		m.ProcessCheck(ns, 0.85, nil, t0.Add(15*time.Minute))

		if ev := m.EvaluateReminder(ns, t0.Add(2*time.Hour)); ev.Type != EventNone {
			t.Fatalf("expected EventNone before 3h, got %s", ev.Type)
		}
		if ev := m.EvaluateReminder(ns, t0.Add(3*time.Hour+15*time.Minute)); ev.Type != EventStillDegraded {
			t.Fatalf("expected EventStillDegraded at 3h, got %s", ev.Type)
		}
	})

	t.Run("disabled schedule", func(t *testing.T) {
		m := NewMachine(0.95, WithReminderSchedule(nil), WithUrgentDropDelta(0))
		ns := &model.NodeState{NodeID: 3182, State: model.NodeStateHealthy}
		m.ProcessCheck(ns, 0.85, nil, t0)
		m.ProcessCheck(ns, 0.85, nil, t0.Add(15*time.Minute))
		if ev := m.EvaluateReminder(ns, t0.Add(24*time.Hour)); ev.Type != EventNone {
			t.Fatalf("expected EventNone when schedule disabled, got %s", ev.Type)
		}
	})
}

func TestEvaluateReminderTrendSuppressionAndStall(t *testing.T) {
	m := NewMachine(0.95, WithReminderSchedule([]time.Duration{3 * time.Hour}))
	t0 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	ns := &model.NodeState{NodeID: 4055, State: model.NodeStateHealthy}

	m.ProcessCheck(ns, 0.75, nil, t0)
	m.ProcessCheck(ns, 0.75, nil, t0.Add(15*time.Minute))

	// Score improves meaningfully (0.75 -> 0.88) by +3h: suppress reminder and advance baseline
	t1 := t0.Add(3*time.Hour + 15*time.Minute)
	m.ProcessCheck(ns, 0.88, nil, t1)
	if ev := m.EvaluateReminder(ns, t1); ev.Type != EventNone {
		t.Fatalf("expected improving trend to suppress reminder, got %s", ev.Type)
	}
	if ns.LastAlertScore != 0.88 || ns.ReminderCount != 0 || ns.LastAlertAt == nil || !ns.LastAlertAt.Equal(t1) {
		t.Fatalf("expected baseline to advance without incrementing ReminderCount, got %+v", ns)
	}

	// Score then stalls at 0.88 for the next 3h: reminder should fire now
	t2 := t1.Add(3 * time.Hour)
	m.ProcessCheck(ns, 0.88, nil, t2)
	ev := m.EvaluateReminder(ns, t2)
	if ev.Type != EventStillDegraded || ev.Score != 0.88 || ev.PreviousScore != 0.88 {
		t.Fatalf("expected stalled EventStillDegraded at 0.88, got %+v", ev)
	}
}

func TestEvaluateReminderUrgentDrop(t *testing.T) {
	m := NewMachine(0.95)
	t0 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	ns := &model.NodeState{NodeID: 3182, State: model.NodeStateHealthy}

	m.ProcessCheck(ns, 0.90, nil, t0)
	m.ProcessCheck(ns, 0.90, nil, t0.Add(15*time.Minute))

	// Sudden 0.15 drop (0.90 -> 0.75) within 15m (before 1h timer)
	t1 := t0.Add(30 * time.Minute)
	m.ProcessCheck(ns, 0.75, nil, t1)
	ev := m.EvaluateReminder(ns, t1)
	if ev.Type != EventUrgentDrop {
		t.Fatalf("expected EventUrgentDrop, got %s", ev.Type)
	}
	if !strings.Contains(ev.Message(), "SCORE DROP") || !strings.Contains(ev.Message(), "↘ from 0.9000") {
		t.Errorf("unexpected urgent drop message: %s", ev.Message())
	}
	if ns.ReminderCount != 0 {
		t.Errorf("urgent drop should not increment ReminderCount, got %d", ns.ReminderCount)
	}

	// Collapse to 0.0000 even if delta < 0.15 (e.g. 0.10 -> 0.0)
	ns.LastAlertScore = 0.10
	t2 := t1.Add(15 * time.Minute)
	m.ProcessCheck(ns, 0.0, nil, t2)
	evZero := m.EvaluateReminder(ns, t2)
	if evZero.Type != EventUrgentDrop || evZero.Score != 0.0 {
		t.Fatalf("expected EventUrgentDrop on collapse to 0.0, got %+v", evZero)
	}

	// Staying at 0.0000 on next cycle must NOT repeatedly fire urgent drop
	t3 := t2.Add(15 * time.Minute)
	m.ProcessCheck(ns, 0.0, nil, t3)
	if evRepeat := m.EvaluateReminder(ns, t3); evRepeat.Type != EventNone {
		t.Fatalf("expected no repeated urgent drop while staying at 0.0, got %s", evRepeat.Type)
	}
}

func TestEvaluateReminderUnreachableMuteRecoveryAndEdgeCases(t *testing.T) {
	m := NewMachine(0.95)
	t0 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	ns := &model.NodeState{NodeID: 777, State: model.NodeStateHealthy}

	// Transition to UNREACHABLE
	for i := 0; i < 3; i++ {
		m.ProcessCheck(ns, 0, nym.ErrAPIUnavailable, t0.Add(time.Duration(i)*15*time.Minute))
	}
	if ns.State != model.NodeStateUnreachable || ns.LastAlertAt == nil {
		t.Fatalf("expected UNREACHABLE with LastAlertAt set, got %+v", ns)
	}

	// Reminder after 1h
	tRem := ns.LastAlertAt.Add(1 * time.Hour)
	ev := m.EvaluateReminder(ns, tRem)
	if ev.Type != EventStillUnreachable {
		t.Fatalf("expected EventStillUnreachable, got %s", ev.Type)
	}
	if !strings.Contains(ev.Message(), "STILL UNREACHABLE") {
		t.Errorf("unexpected unreachable reminder msg: %s", ev.Message())
	}

	// MutedUntil suppresses reminder until expired
	muteEnd := tRem.Add(4 * time.Hour)
	ns.MutedUntil = &muteEnd
	if evMuted := m.EvaluateReminder(ns, tRem.Add(3*time.Hour)); evMuted.Type != EventNone {
		t.Fatalf("expected EventNone while muted, got %s", evMuted.Type)
	}
	// After mute expires (and 3h schedule elapsed), reminder resumes
	if evAfter := m.EvaluateReminder(ns, muteEnd.Add(1*time.Minute)); evAfter.Type != EventStillUnreachable {
		t.Fatalf("expected reminder after mute expires, got %s", evAfter.Type)
	}

	// Recovery clears reminder, mute, and ack fields
	ns.AckedUntilRecovery = true
	m.ProcessCheck(ns, 0.99, nil, muteEnd.Add(15*time.Minute))
	// 1 check away from recovery: EvaluateReminder skips while ConsecutiveHealthy > 0
	if evPendingRec := m.EvaluateReminder(ns, muteEnd.Add(5*time.Hour)); evPendingRec.Type != EventNone {
		t.Fatalf("expected EventNone when 1 check away from recovery, got %s", evPendingRec.Type)
	}
	evRec := m.ProcessCheck(ns, 0.99, nil, muteEnd.Add(30*time.Minute))
	if evRec.Type != EventRecovered {
		t.Fatalf("expected EventRecovered, got %s", evRec.Type)
	}
	if ns.LastAlertAt != nil || ns.LastAlertScore != 0 || ns.ReminderCount != 0 || ns.MutedUntil != nil || ns.AckedUntilRecovery {
		t.Fatalf("expected recovery to clear all reminder/mute fields, got %+v", ns)
	}

	// Legacy state.json migration (DegradedSince set, LastAlertAt nil)
	degSince := t0.Add(-2 * time.Hour)
	legacy := &model.NodeState{
		NodeID:        888,
		State:         model.NodeStateDegraded,
		LastScore:     0.80,
		DegradedSince: &degSince,
	}
	evLegacy := m.EvaluateReminder(legacy, t0)
	if evLegacy.Type != EventStillDegraded {
		t.Fatalf("expected legacy degraded node to emit reminder, got %s", evLegacy.Type)
	}

	// Transient API outage on DEGRADED node skips reminder until score refreshes
	legacy.ConsecutiveUnreachable = 1
	if evTransient := m.EvaluateReminder(legacy, t0.Add(10*time.Hour)); evTransient.Type != EventNone {
		t.Fatalf("expected EventNone during transient API error, got %s", evTransient.Type)
	}
}

func TestEvaluateReminderBugFixesAndCoverage(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

	t.Run("unreachable receiving 1 degraded score suppresses STILL UNREACHABLE", func(t *testing.T) {
		m := NewMachine(0.95)
		ns := &model.NodeState{NodeID: 3182, State: model.NodeStateHealthy}
		for i := 0; i < 3; i++ {
			m.ProcessCheck(ns, 0, nym.ErrAPIUnavailable, t0.Add(time.Duration(i)*15*time.Minute))
		}
		// 2 hours later, node responds with degraded score (0.80): ConsecutiveDegraded=1, still UNREACHABLE
		tResp := t0.Add(2 * time.Hour)
		evCheck := m.ProcessCheck(ns, 0.80, nil, tResp)
		if evCheck.Type != EventNone || ns.State != model.NodeStateUnreachable || ns.ConsecutiveDegraded != 1 {
			t.Fatalf("unexpected check state: ev=%v ns=%+v", evCheck, ns)
		}
		if evRem := m.EvaluateReminder(ns, tResp); evRem.Type != EventNone {
			t.Fatalf("expected EventNone when UNREACHABLE node just responded with degraded score, got %s", evRem.Type)
		}
	})

	t.Run("trend suppression float boundary and zero min improvement", func(t *testing.T) {
		m := NewMachine(0.95, WithReminderSchedule([]time.Duration{1 * time.Hour}), WithReminderMinImprovement(0.01))

		// 0.80 -> 0.81 (exact 0.01 gain in binary float64) must suppress
		nsExact := &model.NodeState{
			NodeID:         1,
			State:          model.NodeStateDegraded,
			LastScore:      0.81,
			DegradedSince:  &t0,
			LastAlertAt:    &t0,
			LastAlertScore: 0.80,
		}
		if ev := m.EvaluateReminder(nsExact, t0.Add(1*time.Hour)); ev.Type != EventNone {
			t.Fatalf("expected exact 0.01 gain (0.80 -> 0.81) to suppress reminder, got %s", ev.Type)
		}

		// 0.80 -> 0.805 (< 0.01 gain) must still fire reminder
		nsSmall := &model.NodeState{
			NodeID:         2,
			State:          model.NodeStateDegraded,
			LastScore:      0.805,
			DegradedSince:  &t0,
			LastAlertAt:    &t0,
			LastAlertScore: 0.80,
		}
		if ev := m.EvaluateReminder(nsSmall, t0.Add(1*time.Hour)); ev.Type != EventStillDegraded {
			t.Fatalf("expected gain < 0.01 to fire reminder, got %s", ev.Type)
		}

		// MinImprovement == 0: stalled fires, slight gain suppresses
		mZero := NewMachine(0.95, WithReminderSchedule([]time.Duration{1 * time.Hour}), WithReminderMinImprovement(0))
		nsStalled := &model.NodeState{
			NodeID:         3,
			State:          model.NodeStateDegraded,
			LastScore:      0.80,
			DegradedSince:  &t0,
			LastAlertAt:    &t0,
			LastAlertScore: 0.80,
		}
		if ev := mZero.EvaluateReminder(nsStalled, t0.Add(1*time.Hour)); ev.Type != EventStillDegraded {
			t.Fatalf("expected stalled score with minImp=0 to fire reminder, got %s", ev.Type)
		}
		nsSlightGain := &model.NodeState{
			NodeID:         4,
			State:          model.NodeStateDegraded,
			LastScore:      0.801,
			DegradedSince:  &t0,
			LastAlertAt:    &t0,
			LastAlertScore: 0.80,
		}
		if ev := mZero.EvaluateReminder(nsSlightGain, t0.Add(1*time.Hour)); ev.Type != EventNone {
			t.Fatalf("expected slight gain with minImp=0 to suppress reminder, got %s", ev.Type)
		}
	})

	t.Run("urgent drop mute interaction, schedule-nil, and delta-zero", func(t *testing.T) {
		// Suppressed while muted, fires after mute expires
		m := NewMachine(0.95, WithReminderSchedule(nil), WithUrgentDropDelta(0.15))
		muteEnd := t0.Add(1 * time.Hour)
		ns := &model.NodeState{
			NodeID:         10,
			State:          model.NodeStateDegraded,
			LastScore:      0.60,
			DegradedSince:  &t0,
			LastAlertAt:    &t0,
			LastAlertScore: 0.85,
			MutedUntil:     &muteEnd,
		}
		if ev := m.EvaluateReminder(ns, t0.Add(30*time.Minute)); ev.Type != EventNone {
			t.Fatalf("expected urgent drop suppressed while muted, got %s", ev.Type)
		}
		// Fires after mute expires even when ReminderSchedule == nil
		if ev := m.EvaluateReminder(ns, muteEnd.Add(time.Minute)); ev.Type != EventUrgentDrop {
			t.Fatalf("expected urgent drop after mute expires with nil schedule, got %s", ev.Type)
		}

		// UrgentDropDelta == 0 disables collapse to 0.0 too
		mNoUrgent := NewMachine(0.95, WithReminderSchedule(nil), WithUrgentDropDelta(0))
		nsZero := &model.NodeState{
			NodeID:         11,
			State:          model.NodeStateDegraded,
			LastScore:      0.0,
			DegradedSince:  &t0,
			LastAlertAt:    &t0,
			LastAlertScore: 0.85,
		}
		if ev := mNoUrgent.EvaluateReminder(nsZero, t0.Add(15*time.Minute)); ev.Type != EventNone {
			t.Fatalf("expected UrgentDropDelta=0 to disable collapse alert, got %s", ev.Type)
		}
	})

	t.Run("stale AckedUntilRecovery cleared on fresh outage while MutedUntil persists", func(t *testing.T) {
		m := NewMachine(0.95)
		futureMute := t0.Add(24 * time.Hour)
		ns := &model.NodeState{
			NodeID:             20,
			State:              model.NodeStateHealthy,
			AckedUntilRecovery: true,
			MutedUntil:         &futureMute,
		}
		m.ProcessCheck(ns, 0.80, nil, t0)
		ev := m.ProcessCheck(ns, 0.80, nil, t0.Add(15*time.Minute))
		if ev.Type != EventDegraded {
			t.Fatalf("expected EventDegraded, got %s", ev.Type)
		}
		if ns.AckedUntilRecovery {
			t.Errorf("expected stale AckedUntilRecovery cleared on fresh DEGRADED outage")
		}
		if ns.MutedUntil == nil || !ns.MutedUntil.Equal(futureMute) {
			t.Errorf("expected planned MutedUntil preserved on fresh outage")
		}
	})

	t.Run("nil, non-down states, legacy unreachable, nil-both backfill, and zero-downtime messages", func(t *testing.T) {
		m := NewMachine(0.95)
		if ev := m.EvaluateReminder(nil, t0); ev.Type != EventNone {
			t.Errorf("expected EventNone for nil")
		}
		if ev := m.EvaluateReminder(&model.NodeState{State: model.NodeStateHealthy}, t0); ev.Type != EventNone {
			t.Errorf("expected EventNone for HEALTHY")
		}
		if ev := m.EvaluateReminder(&model.NodeState{State: model.NodeStateUnknown}, t0); ev.Type != EventNone {
			t.Errorf("expected EventNone for UNKNOWN")
		}

		// Legacy UNREACHABLE (DegradedSince != nil, LastAlertAt == nil)
		degSince := t0.Add(-2 * time.Hour)
		legUnreach := &model.NodeState{
			NodeID:        30,
			State:         model.NodeStateUnreachable,
			DegradedSince: &degSince,
		}
		if ev := m.EvaluateReminder(legUnreach, t0); ev.Type != EventStillUnreachable {
			t.Errorf("expected EventStillUnreachable for legacy unreachable, got %s", ev.Type)
		}

		// Both LastAlertAt and DegradedSince nil -> initializes baseline without firing
		noDates := &model.NodeState{NodeID: 31, State: model.NodeStateDegraded, LastScore: 0.80}
		if ev := m.EvaluateReminder(noDates, t0); ev.Type != EventNone || noDates.LastAlertAt == nil || noDates.DegradedSince == nil {
			t.Errorf("expected baseline backfill without firing, got ev=%v ns=%+v", ev, noDates)
		}
		noDatesUnreach := &model.NodeState{NodeID: 32, State: model.NodeStateUnreachable}
		if ev := m.EvaluateReminder(noDatesUnreach, t0); ev.Type != EventNone || noDatesUnreach.LastAlertAt == nil || noDatesUnreach.DegradedSince == nil {
			t.Errorf("expected unreachable baseline backfill without firing, got ev=%v ns=%+v", ev, noDatesUnreach)
		}

		// Zero-downtime message formatting
		if msg := (Event{Type: EventStillDegraded, NodeID: 1, Score: 0.8, PreviousScore: 0.85}).Message(); !strings.Contains(msg, "↘ from 0.8500") || strings.Contains(msg, "down ") {
			t.Errorf("unexpected zero-downtime STILL DEGRADED msg: %s", msg)
		}
		if msg := (Event{Type: EventUrgentDrop, NodeID: 1, Score: 0.6, PreviousScore: 0.85}).Message(); !strings.Contains(msg, "SCORE DROP") || strings.Contains(msg, "down ") {
			t.Errorf("unexpected zero-downtime SCORE DROP msg: %s", msg)
		}
		if msg := (Event{Type: EventStillUnreachable, NodeID: 1}).Message(); msg != "🔁 <b>#1 STILL UNREACHABLE</b>" {
			t.Errorf("unexpected zero-downtime STILL UNREACHABLE msg: %s", msg)
		}
	})
}
