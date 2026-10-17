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
	s := NewState()
	s.AddWatchlist(100)
	s.SetNode(NodeState{
		NodeID:        100,
		State:         NodeStateDegraded,
		DegradedSince: &now,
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
	origNode, _ := s.GetNode(100)
	if !origNode.DegradedSince.Equal(now) {
		t.Errorf("original DegradedSince was mutated through pointer alias")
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
