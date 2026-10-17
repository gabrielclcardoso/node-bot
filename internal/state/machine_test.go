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
	if !strings.Contains(ev2.Message(), "RECOVERED") || !strings.Contains(ev2.Message(), "Downtime") {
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
