package storage

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gabrielclcardoso/node-bot/internal/model"
)

func TestStorageInitialization(t *testing.T) {
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "sub", "state.json")

	s, err := New(filePath)
	if err != nil {
		t.Fatalf("failed to create new storage: %v", err)
	}

	st := s.GetState()
	if st.Version != 1 {
		t.Errorf("expected version 1, got %d", st.Version)
	}
	if len(st.Watchlist) != 0 {
		t.Errorf("expected empty watchlist, got %v", st.Watchlist)
	}

	// Verify file was written to disk
	if _, err := os.Stat(filePath); err != nil {
		t.Fatalf("expected file to exist at %s: %v", filePath, err)
	}
}

func TestStorageSaveAndLoadRoundtrip(t *testing.T) {
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "state.json")

	s, err := New(filePath)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	st := model.NewState()
	st.AddWatchlist(3182)
	st.AddWatchlist(4055)
	st.SetNode(model.NodeState{
		NodeID:              3182,
		State:               model.NodeStateHealthy,
		LastScore:           0.9984,
		ConsecutiveDegraded: 0,
		ConsecutiveHealthy:  5,
		DegradedSince:       nil,
		LastChecked:         now,
	})

	if err := s.Save(st); err != nil {
		t.Fatalf("failed to save state: %v", err)
	}

	// Reload with a new Storage instance
	s2, err := New(filePath)
	if err != nil {
		t.Fatalf("failed to reload storage: %v", err)
	}

	loadedState := s2.GetState()
	if loadedState.Version != 1 {
		t.Errorf("expected version 1, got %d", loadedState.Version)
	}
	if len(loadedState.Watchlist) != 2 || loadedState.Watchlist[0] != 3182 || loadedState.Watchlist[1] != 4055 {
		t.Errorf("unexpected watchlist: %v", loadedState.Watchlist)
	}

	node, exists := loadedState.GetNode(3182)
	if !exists {
		t.Fatalf("expected node 3182 to exist")
	}
	if node.LastScore != 0.9984 {
		t.Errorf("expected score 0.9984, got %f", node.LastScore)
	}
	if node.State != model.NodeStateHealthy {
		t.Errorf("expected state HEALTHY, got %s", node.State)
	}
	if !node.LastChecked.Equal(now) {
		t.Errorf("expected LastChecked %v, got %v", now, node.LastChecked)
	}
}

func TestStorageWatchlistOperations(t *testing.T) {
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "state.json")

	s, err := New(filePath)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	if err := s.AddWatchlistNode(100); err != nil {
		t.Fatalf("failed to add watchlist node 100: %v", err)
	}
	if err := s.AddWatchlistNode(200); err != nil {
		t.Fatalf("failed to add watchlist node 200: %v", err)
	}
	// duplicate add
	if err := s.AddWatchlistNode(100); err != nil {
		t.Fatalf("duplicate add failed: %v", err)
	}

	watchlist := s.GetWatchlist()
	if len(watchlist) != 2 || watchlist[0] != 100 || watchlist[1] != 200 {
		t.Errorf("unexpected watchlist: %v", watchlist)
	}

	// Check default UNKNOWN state created for added node
	ns, exists := s.GetNodeState(100)
	if !exists {
		t.Fatalf("expected node 100 to exist in state")
	}
	if ns.State != model.NodeStateUnknown {
		t.Errorf("expected UNKNOWN state, got %s", ns.State)
	}

	// Remove node
	if err := s.RemoveWatchlistNode(100); err != nil {
		t.Fatalf("failed to remove node: %v", err)
	}

	watchlist = s.GetWatchlist()
	if len(watchlist) != 1 || watchlist[0] != 200 {
		t.Errorf("expected only node 200 in watchlist, got %v", watchlist)
	}

	// Verify node 100 state was cleaned up
	if _, exists := s.GetNodeState(100); exists {
		t.Errorf("expected node 100 state to be deleted after removal from watchlist")
	}

	// Remove non-existent node
	if err := s.RemoveWatchlistNode(999); err != nil {
		t.Fatalf("unexpected error removing non-existent node: %v", err)
	}
}

func TestStorageUpdateNodeState(t *testing.T) {
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "state.json")

	s, err := New(filePath)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	err = s.UpdateNodeState(3182, func(ns *model.NodeState) {
		ns.State = model.NodeStateHealthy
		ns.LastScore = 0.98
		ns.ConsecutiveHealthy = 3
	})
	if err != nil {
		t.Fatalf("failed to update node state: %v", err)
	}

	ns, ok := s.GetNodeState(3182)
	if !ok {
		t.Fatalf("node 3182 not found")
	}
	if ns.LastScore != 0.98 || ns.ConsecutiveHealthy != 3 || ns.State != model.NodeStateHealthy {
		t.Errorf("unexpected node state: %+v", ns)
	}

	// Reload from disk to verify persistence
	s2, err := New(filePath)
	if err != nil {
		t.Fatalf("failed to reload storage: %v", err)
	}
	ns2, ok := s2.GetNodeState(3182)
	if !ok || ns2.LastScore != 0.98 {
		t.Errorf("reloaded state mismatch: %+v", ns2)
	}
}

func TestStorageConcurrentAccess(t *testing.T) {
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "state.json")

	s, err := New(filePath)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	const goroutines = 25
	const iterations = 20

	var wg sync.WaitGroup
	wg.Add(goroutines * 2)

	// Writers
	for i := 0; i < goroutines; i++ {
		nodeID := uint32(1000 + i)
		go func(id uint32) {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				_ = s.AddWatchlistNode(id)
				_ = s.UpdateNodeState(id, func(ns *model.NodeState) {
					ns.LastScore = float64(j) / 100.0
					ns.ConsecutiveHealthy = j
				})
			}
		}(nodeID)
	}

	// Readers
	for i := 0; i < goroutines; i++ {
		nodeID := uint32(1000 + i)
		go func(id uint32) {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				_ = s.GetState()
				_ = s.GetWatchlist()
				_, _ = s.GetNodeState(id)
			}
		}(nodeID)
	}

	wg.Wait()

	// Verify file is valid JSON after concurrent execution
	data, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("failed to read persisted file: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("persisted file is empty")
	}

	reloaded, err := New(filePath)
	if err != nil {
		t.Fatalf("failed to reload persisted state after concurrency test: %v", err)
	}
	if len(reloaded.GetWatchlist()) != goroutines {
		t.Errorf("expected %d nodes in watchlist, got %d", goroutines, len(reloaded.GetWatchlist()))
	}
}

func TestStorageMalformedFile(t *testing.T) {
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "state.json")

	// Write invalid JSON
	if err := os.WriteFile(filePath, []byte("NOT_VALID_JSON{{{"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	_, err := New(filePath)
	if err == nil {
		t.Fatalf("expected error loading malformed JSON, got nil")
	}
}

func TestStorageEmptyPath(t *testing.T) {
	_, err := New("")
	if err == nil {
		t.Fatalf("expected error for empty path, got nil")
	}
}

func TestStorageDirectoryResolution(t *testing.T) {
	tmpDir := t.TempDir()
	subDir := filepath.Join(tmpDir, "bot-data")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}

	// Passing directory path without filename should resolve to subDir/state.json
	s, err := New(subDir)
	if err != nil {
		t.Fatalf("unexpected error creating storage with dir path: %v", err)
	}

	if err := s.AddWatchlistNode(3182); err != nil {
		t.Fatalf("failed to add node: %v", err)
	}

	expectedFile := filepath.Join(subDir, "state.json")
	if _, err := os.Stat(expectedFile); err != nil {
		t.Errorf("expected state.json to be created at %s, got: %v", expectedFile, err)
	}
}

func TestStorageUpdateNilFunction(t *testing.T) {
	tmpDir := t.TempDir()
	s, err := New(filepath.Join(tmpDir, "state.json"))
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	if err := s.UpdateNodeState(3182, nil); err == nil {
		t.Fatalf("expected error for nil updateFn, got nil")
	}
}

func TestStorageWriteFailurePreservesState(t *testing.T) {
	tmpDir := t.TempDir()
	stateFile := filepath.Join(tmpDir, "state.json")

	s, err := New(stateFile)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	if err := s.AddWatchlistNode(555); err != nil {
		t.Fatalf("failed to add node: %v", err)
	}

	// Make the directory read-only so CreateTemp / Write fails
	if err := os.Chmod(tmpDir, 0555); err != nil {
		t.Skipf("cannot change permissions on %s: %v", tmpDir, err)
	}
	defer func() {
		_ = os.Chmod(tmpDir, 0755)
	}()

	// Save should fail cleanly
	err = s.AddWatchlistNode(777)
	if err == nil {
		t.Fatalf("expected save to fail on read-only directory")
	}

	// Restore permissions
	_ = os.Chmod(tmpDir, 0755)

	// Check that existing state on disk is still valid and has node 555
	s2, err := New(stateFile)
	if err != nil {
		t.Fatalf("failed to reload storage: %v", err)
	}
	wl := s2.GetWatchlist()
	if len(wl) != 1 || wl[0] != 555 {
		t.Errorf("expected state to be preserved with node 555, got: %v", wl)
	}

	// Verify no stray .tmp files were left behind
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatalf("failed to read dir: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp.") {
			t.Errorf("found leftover temp file: %s", entry.Name())
		}
	}
}

func TestStorageUpdateStateBatch(t *testing.T) {
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "state.json")

	s, err := New(filePath)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	// Update nil function should return error
	if err := s.UpdateState(nil); err == nil {
		t.Errorf("expected error for nil updateFn")
	}

	// Batch update watchlist and multiple nodes in a single call
	err = s.UpdateState(func(st *model.State) {
		st.AddWatchlist(101)
		st.AddWatchlist(102)
		st.SetNode(model.NodeState{
			NodeID: 101,
			State:  model.NodeStateHealthy,
		})
		st.SetNode(model.NodeState{
			NodeID: 102,
			State:  model.NodeStateDegraded,
		})
	})
	if err != nil {
		t.Fatalf("unexpected error updating state: %v", err)
	}

	// Reload from disk to verify persistence
	sReloaded, err := New(filePath)
	if err != nil {
		t.Fatalf("failed to reload storage: %v", err)
	}

	wl := sReloaded.GetWatchlist()
	if len(wl) != 2 || wl[0] != 101 || wl[1] != 102 {
		t.Errorf("unexpected watchlist: %v", wl)
	}
	n1, exists1 := sReloaded.GetNodeState(101)
	if !exists1 || n1.State != model.NodeStateHealthy {
		t.Errorf("unexpected node 101 state: %+v", n1)
	}
	n2, exists2 := sReloaded.GetNodeState(102)
	if !exists2 || n2.State != model.NodeStateDegraded {
		t.Errorf("unexpected node 102 state: %+v", n2)
	}
}
