package model

import (
	"fmt"
	"time"
)

// NodeStatus represents the operational status of a monitored node.
type NodeStatus string

const (
	StatusHealthy     NodeStatus = "HEALTHY"
	StatusDegraded    NodeStatus = "DEGRADED"
	StatusUnreachable NodeStatus = "UNREACHABLE"
	StatusUnknown     NodeStatus = "UNKNOWN"

	// Aliases matching implementation plan specifications
	NodeStateHealthy     = StatusHealthy
	NodeStateDegraded    = StatusDegraded
	NodeStateUnreachable = StatusUnreachable
	NodeStateUnknown     = StatusUnknown
)

// NodeState tracks the state history and latest telemetry for a single node.
type NodeState struct {
	NodeID                 uint32     `json:"node_id"`
	State                  NodeStatus `json:"state"`
	LastScore              float64    `json:"last_score"`
	ConsecutiveDegraded    int        `json:"consecutive_degraded"`
	ConsecutiveHealthy     int        `json:"consecutive_healthy"`
	ConsecutiveUnreachable int        `json:"consecutive_unreachable,omitempty"`
	DegradedSince          *time.Time `json:"degraded_since"`
	LastChecked            time.Time  `json:"last_checked"`
	LastAlertAt            *time.Time `json:"last_alert_at,omitempty"`
	LastAlertScore         float64    `json:"last_alert_score,omitempty"`
	ReminderCount          int        `json:"reminder_count,omitempty"`
	MutedUntil             *time.Time `json:"muted_until,omitempty"`
	AckedUntilRecovery     bool       `json:"acked_until_recovery,omitempty"`
}

// Clone creates an independent copy of NodeState, deep-copying time pointers.
func (ns NodeState) Clone() NodeState {
	cp := ns
	cp.DegradedSince = cloneTimePtr(ns.DegradedSince)
	cp.LastAlertAt = cloneTimePtr(ns.LastAlertAt)
	cp.MutedUntil = cloneTimePtr(ns.MutedUntil)
	return cp
}

// IsMuted returns true if reminders for this node are muted or acknowledged until recovery.
func (ns NodeState) IsMuted(now time.Time) bool {
	if ns.AckedUntilRecovery {
		return true
	}
	if ns.MutedUntil != nil && now.Before(*ns.MutedUntil) {
		return true
	}
	return false
}

// State represents the complete root persistent state structure.
type State struct {
	Version   int                  `json:"version"`
	Watchlist []uint32             `json:"watchlist"`
	Nodes     map[string]NodeState `json:"nodes"`
}

// NewState creates a default initialized State instance.
func NewState() *State {
	return &State{
		Version:   1,
		Watchlist: make([]uint32, 0),
		Nodes:     make(map[string]NodeState),
	}
}

// Clone creates an independent deep copy of State for thread safety.
func (s *State) Clone() *State {
	if s == nil {
		return nil
	}
	clone := &State{
		Version:   s.Version,
		Watchlist: make([]uint32, len(s.Watchlist)),
		Nodes:     make(map[string]NodeState, len(s.Nodes)),
	}
	copy(clone.Watchlist, s.Watchlist)
	for k, v := range s.Nodes {
		clone.Nodes[k] = v.Clone()
	}
	return clone
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}

// GetNode retrieves the state for a given node ID.
func (s *State) GetNode(nodeID uint32) (NodeState, bool) {
	if s == nil || s.Nodes == nil {
		return NodeState{}, false
	}
	k := fmt.Sprintf("%d", nodeID)
	ns, exists := s.Nodes[k]
	return ns, exists
}

// SetNode updates or inserts a node state.
func (s *State) SetNode(ns NodeState) {
	if s.Nodes == nil {
		s.Nodes = make(map[string]NodeState)
	}
	s.Nodes[fmt.Sprintf("%d", ns.NodeID)] = ns
}

// RemoveNode removes a node's telemetry from state.
func (s *State) RemoveNode(nodeID uint32) bool {
	if s == nil || s.Nodes == nil {
		return false
	}
	k := fmt.Sprintf("%d", nodeID)
	if _, exists := s.Nodes[k]; exists {
		delete(s.Nodes, k)
		return true
	}
	return false
}

// HasWatchlist checks whether a node ID is on the watchlist.
func (s *State) HasWatchlist(nodeID uint32) bool {
	if s == nil {
		return false
	}
	for _, id := range s.Watchlist {
		if id == nodeID {
			return true
		}
	}
	return false
}

// AddWatchlist adds a node ID to the watchlist if not already present.
func (s *State) AddWatchlist(nodeID uint32) bool {
	if s == nil {
		return false
	}
	if s.Watchlist == nil {
		s.Watchlist = make([]uint32, 0)
	}
	if s.HasWatchlist(nodeID) {
		return false
	}
	s.Watchlist = append(s.Watchlist, nodeID)
	return true
}

// RemoveWatchlist removes a node ID from the watchlist if present.
func (s *State) RemoveWatchlist(nodeID uint32) bool {
	if s == nil || s.Watchlist == nil {
		return false
	}
	found := false
	newWatchlist := make([]uint32, 0, len(s.Watchlist))
	for _, id := range s.Watchlist {
		if id == nodeID {
			found = true
			continue
		}
		newWatchlist = append(newWatchlist, id)
	}
	if found {
		s.Watchlist = newWatchlist
	}
	return found
}
