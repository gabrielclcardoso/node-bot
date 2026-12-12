package model

import (
	"encoding/json"
	"testing"
	"time"
)

func TestStateJSONSerialization(t *testing.T) {
	degradedTime := time.Date(2026, 10, 16, 22, 30, 0, 0, time.UTC)
	s := NewState()
	s.AddWatchlist(3182)
	s.AddWatchlist(4055)

	s.SetNode(NodeState{
		NodeID:              3182,
		State:               NodeStateHealthy,
		LastScore:           0.9984,
		ConsecutiveDegraded: 0,
		ConsecutiveHealthy:  5,
		DegradedSince:       nil,
		LastChecked:         degradedTime,
	})

	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		t.Fatalf("failed to marshal state: %v", err)
	}

	var decoded State
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal state: %v", err)
	}

	if decoded.Version != 1 {
		t.Errorf("expected version 1, got %d", decoded.Version)
	}
	if len(decoded.Watchlist) != 2 || decoded.Watchlist[0] != 3182 || decoded.Watchlist[1] != 4055 {
		t.Errorf("unexpected watchlist: %v", decoded.Watchlist)
	}

	node, exists := decoded.GetNode(3182)
	if !exists {
		t.Fatalf("expected node 3182 to exist")
	}
	if node.LastScore != 0.9984 {
		t.Errorf("expected score 0.9984, got %f", node.LastScore)
	}
	if node.State != NodeStateHealthy {
		t.Errorf("expected HEALTHY state, got %s", node.State)
	}
}

func TestStateClone(t *testing.T) {
	now := time.Now()
	alertAt := now.Add(-15 * time.Minute)
	mutedUntil := now.Add(2 * time.Hour)
	s := NewState()
	s.AddWatchlist(100)
	s.SetNode(NodeState{
		NodeID:         100,
		State:          NodeStateDegraded,
		DegradedSince:  &now,
		LastAlertAt:    &alertAt,
		LastAlertScore: 0.85,
		ReminderCount:  2,
		MutedUntil:     &mutedUntil,
	})

	clone := s.Clone()
	if clone == nil {
		t.Fatal("expected clone to be non-nil")
	}

	// Mutate clone and ensure original does not change
	clone.AddWatchlist(200)
	if len(s.Watchlist) != 1 {
		t.Errorf("original watchlist modified")
	}
	if len(clone.Watchlist) != 2 {
		t.Errorf("clone watchlist not updated")
	}

	cloneNode, _ := clone.GetNode(100)
	*cloneNode.DegradedSince = now.Add(time.Hour)
	*cloneNode.LastAlertAt = now.Add(time.Hour)
	*cloneNode.MutedUntil = now.Add(4 * time.Hour)
	origNode, _ := s.GetNode(100)
	if !origNode.DegradedSince.Equal(now) {
		t.Errorf("original DegradedSince was mutated through pointer alias")
	}
	if !origNode.LastAlertAt.Equal(alertAt) {
		t.Errorf("original LastAlertAt was mutated through pointer alias")
	}
	if !origNode.MutedUntil.Equal(mutedUntil) {
		t.Errorf("original MutedUntil was mutated through pointer alias")
	}

	// Test nil clone
	var nilState *State
	if nilState.Clone() != nil {
		t.Errorf("expected nil clone for nil state")
	}
}

func TestWatchlistOperations(t *testing.T) {
	s := NewState()

	if !s.AddWatchlist(10) {
		t.Errorf("expected AddWatchlist(10) to return true")
	}
	// duplicate add should return false
	if s.AddWatchlist(10) {
		t.Errorf("expected duplicate AddWatchlist(10) to return false")
	}

	if !s.HasWatchlist(10) {
		t.Errorf("expected HasWatchlist(10) to be true")
	}
	if s.HasWatchlist(20) {
		t.Errorf("expected HasWatchlist(20) to be false")
	}

	if !s.RemoveWatchlist(10) {
		t.Errorf("expected RemoveWatchlist(10) to return true")
	}
	if s.RemoveWatchlist(10) {
		t.Errorf("expected second RemoveWatchlist(10) to return false")
	}
	if s.HasWatchlist(10) {
		t.Errorf("expected HasWatchlist(10) to be false after removal")
	}
}

func TestRemoveNode(t *testing.T) {
	s := NewState()
	s.SetNode(NodeState{NodeID: 42, State: NodeStateHealthy})

	if _, exists := s.GetNode(42); !exists {
		t.Fatalf("expected node 42 to exist")
	}

	if !s.RemoveNode(42) {
		t.Errorf("expected RemoveNode(42) to return true")
	}
	if _, exists := s.GetNode(42); exists {
		t.Errorf("expected node 42 to be removed")
	}
	if s.RemoveNode(42) {
		t.Errorf("expected second RemoveNode(42) to return false")
	}

	var nilState *State
	if nilState.RemoveNode(42) {
		t.Errorf("expected nil state RemoveNode to return false")
	}
	if nilState.AddWatchlist(42) {
		t.Errorf("expected nil state AddWatchlist to return false")
	}
	if nilState.RemoveWatchlist(42) {
		t.Errorf("expected nil state RemoveWatchlist to return false")
	}
	if nilState.HasWatchlist(42) {
		t.Errorf("expected nil state HasWatchlist to return false")
	}
}

func TestNodeStateIsMutedAndReminderJSONRoundtrip(t *testing.T) {
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	future := now.Add(30 * time.Minute)
	past := now.Add(-30 * time.Minute)

	if (NodeState{}).IsMuted(now) {
		t.Errorf("expected default NodeState not to be muted")
	}
	if !(NodeState{AckedUntilRecovery: true}).IsMuted(now) {
		t.Errorf("expected AckedUntilRecovery NodeState to be muted")
	}
	if !(NodeState{MutedUntil: &future}).IsMuted(now) {
		t.Errorf("expected future MutedUntil to be muted")
	}
	if (NodeState{MutedUntil: &past}).IsMuted(now) {
		t.Errorf("expected expired MutedUntil not to be muted")
	}
	if (NodeState{MutedUntil: &now}).IsMuted(now) {
		t.Errorf("expected exact MutedUntil boundary (now == MutedUntil) not to be muted")
	}
	if !(NodeState{AckedUntilRecovery: true, MutedUntil: &past}).IsMuted(now) {
		t.Errorf("expected AckedUntilRecovery with expired MutedUntil to remain muted")
	}

	orig := NodeState{
		NodeID:        100,
		DegradedSince: &now,
		LastAlertAt:   &past,
		MutedUntil:    &future,
	}
	cloned := orig.Clone()
	*cloned.DegradedSince = now.Add(time.Hour)
	*cloned.LastAlertAt = now.Add(time.Hour)
	*cloned.MutedUntil = now.Add(2 * time.Hour)
	if !orig.DegradedSince.Equal(now) || !orig.LastAlertAt.Equal(past) || !orig.MutedUntil.Equal(future) {
		t.Errorf("NodeState.Clone mutated original pointers: %+v", orig)
	}

	alertAt := now.Add(-1 * time.Hour)
	s := NewState()
	s.AddWatchlist(3182)
	s.SetNode(NodeState{
		NodeID:             3182,
		State:              NodeStateDegraded,
		LastScore:          0.75,
		DegradedSince:      &alertAt,
		LastChecked:        now,
		LastAlertAt:        &alertAt,
		LastAlertScore:     0.80,
		ReminderCount:      1,
		MutedUntil:         &future,
		AckedUntilRecovery: true,
	})

	data, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("failed to marshal state: %v", err)
	}

	var decoded State
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal state: %v", err)
	}

	node, ok := decoded.GetNode(3182)
	if !ok {
		t.Fatalf("expected node 3182 after roundtrip")
	}
	if node.LastAlertAt == nil || !node.LastAlertAt.Equal(alertAt) {
		t.Errorf("LastAlertAt mismatch: got %v, want %v", node.LastAlertAt, alertAt)
	}
	if node.LastAlertScore != 0.80 || node.ReminderCount != 1 {
		t.Errorf("unexpected reminder fields: score=%f count=%d", node.LastAlertScore, node.ReminderCount)
	}
	if node.MutedUntil == nil || !node.MutedUntil.Equal(future) || !node.AckedUntilRecovery {
		t.Errorf("unexpected mute fields: mutedUntil=%v acked=%v", node.MutedUntil, node.AckedUntilRecovery)
	}
}
