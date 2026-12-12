package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gabrielclcardoso/node-bot/internal/model"
)

var (
	// ErrNodeNotFound indicates that the requested node is not present in storage.
	ErrNodeNotFound = errors.New("node not found in storage")
)

// Storage handles thread-safe atomic POSIX file persistence of application state.
type Storage struct {
	mu       sync.RWMutex
	filePath string
	state    *model.State
}

// resolveFilePath normalizes filePath, appending state.json if a directory is given.
func resolveFilePath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return path
	}
	if strings.HasSuffix(path, "/") || strings.HasSuffix(path, string(os.PathSeparator)) {
		return filepath.Join(path, "state.json")
	}
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		return filepath.Join(path, "state.json")
	}
	if filepath.Ext(path) == "" {
		return filepath.Join(path, "state.json")
	}
	return path
}

// New creates a new Storage instance, initializing or loading state from filePath.
// If the target file does not exist, an empty state is initialized and saved.
func New(filePath string) (*Storage, error) {
	if filePath == "" {
		return nil, errors.New("filePath cannot be empty")
	}

	filePath = resolveFilePath(filePath)
	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("ensuring directory %s exists: %w", dir, err)
	}

	s := &Storage{
		filePath: filePath,
	}

	if _, err := os.Stat(filePath); errors.Is(err, os.ErrNotExist) {
		s.state = model.NewState()
		if err := s.saveLocked(s.state); err != nil {
			return nil, fmt.Errorf("initializing state file: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("checking state file: %w", err)
	} else {
		if err := s.loadFromFileLocked(); err != nil {
			return nil, fmt.Errorf("loading state file: %w", err)
		}
	}

	return s, nil
}

// Load forces a reload of the state from disk.
func (s *Storage) Load() (*model.State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.loadFromFileLocked(); err != nil {
		return nil, err
	}
	return s.state.Clone(), nil
}

func (s *Storage) loadFromFileLocked() error {
	data, err := os.ReadFile(s.filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.state = model.NewState()
			return nil
		}
		return fmt.Errorf("reading state file %s: %w", s.filePath, err)
	}

	var st model.State
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("parsing state JSON: %w", err)
	}

	if st.Watchlist == nil {
		st.Watchlist = make([]uint32, 0)
	}
	if st.Nodes == nil {
		st.Nodes = make(map[string]model.NodeState)
	}

	s.state = &st
	return nil
}

// Save writes the provided state atomically to disk and updates the in-memory state.
func (s *Storage) Save(st *model.State) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.saveLocked(st)
}

// saveLocked executes the write-sync-rename POSIX protocol under lock.
func (s *Storage) saveLocked(st *model.State) error {
	if st == nil {
		return errors.New("cannot save nil state")
	}

	dir := filepath.Dir(s.filePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("creating directory %s: %w", dir, err)
	}

	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling state JSON: %w", err)
	}

	// 1. Serialize state into a temporary file on the same filesystem
	tmpPattern := fmt.Sprintf("%s.tmp.%d.*", filepath.Base(s.filePath), os.Getpid())
	tmpFile, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return fmt.Errorf("creating temp file in %s: %w", dir, err)
	}
	tmpPath := tmpFile.Name()

	renamed := false
	defer func() {
		if !renamed {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		return fmt.Errorf("writing to temp file %s: %w", tmpPath, err)
	}

	// 2. Call file.Sync() (fsync(2)) to force flush dirty OS blocks to disk
	if err := tmpFile.Sync(); err != nil {
		return fmt.Errorf("syncing temp file %s: %w", tmpPath, err)
	}

	// 3. Close temporary file descriptor
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("closing temp file %s: %w", tmpPath, err)
	}

	// 4. Perform atomic rename os.Rename(tmpPath, s.filePath)
	if err := os.Rename(tmpPath, s.filePath); err != nil {
		return fmt.Errorf("renaming temp file %s to %s: %w", tmpPath, s.filePath, err)
	}
	renamed = true

	// 5. Sync parent directory entry to persist directory inode changes
	if df, err := os.Open(dir); err == nil {
		_ = df.Sync()
		_ = df.Close()
	}

	s.state = st.Clone()
	return nil
}

// GetState returns an independent deep copy of the current state.
func (s *Storage) GetState() *model.State {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.state.Clone()
}

// GetWatchlist returns a copy of the current watchlist node IDs.
func (s *Storage) GetWatchlist() []uint32 {
	s.mu.RLock()
	defer s.mu.RUnlock()

	list := make([]uint32, len(s.state.Watchlist))
	copy(list, s.state.Watchlist)
	return list
}

// AddWatchlistNode adds a node ID to the watchlist and persists the updated state.
// If the node ID is already on the watchlist, it returns nil without error.
func (s *Storage) AddWatchlistNode(nodeID uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.state.HasWatchlist(nodeID) {
		return nil
	}

	newState := s.state.Clone()
	newState.AddWatchlist(nodeID)

	// Ensure node state entry exists with UNKNOWN status if not already present
	if _, exists := newState.GetNode(nodeID); !exists {
		newState.SetNode(model.NodeState{
			NodeID: nodeID,
			State:  model.NodeStateUnknown,
		})
	}

	return s.saveLocked(newState)
}

// RemoveWatchlistNode removes a node ID from the watchlist and removes its node state entry, persisting the state.
func (s *Storage) RemoveWatchlistNode(nodeID uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.state.HasWatchlist(nodeID) {
		return nil
	}

	newState := s.state.Clone()
	newState.RemoveWatchlist(nodeID)
	newState.RemoveNode(nodeID)

	return s.saveLocked(newState)
}

// GetNodeState retrieves a deep copy of the recorded state for a given node ID.
func (s *Storage) GetNodeState(nodeID uint32) (model.NodeState, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ns, ok := s.state.GetNode(nodeID)
	if !ok {
		return model.NodeState{}, false
	}
	return ns.Clone(), true
}

// SetNodeState sets the state for a given node ID and persists it atomically.
func (s *Storage) SetNodeState(ns model.NodeState) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	newState := s.state.Clone()
	newState.SetNode(ns.Clone())

	return s.saveLocked(newState)
}

// UpdateNodeState applies an update mutation function to a node's state under lock.
func (s *Storage) UpdateNodeState(nodeID uint32, updateFn func(*model.NodeState)) error {
	if updateFn == nil {
		return errors.New("updateFn cannot be nil")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	newState := s.state.Clone()
	ns, exists := newState.GetNode(nodeID)
	if !exists {
		ns = model.NodeState{
			NodeID: nodeID,
			State:  model.NodeStateUnknown,
		}
	}

	updateFn(&ns)
	ns.NodeID = nodeID
	newState.SetNode(ns)

	return s.saveLocked(newState)
}

// UpdateState applies an update mutation function across the entire state and persists it atomically in a single write.
func (s *Storage) UpdateState(updateFn func(*model.State)) error {
	if updateFn == nil {
		return errors.New("updateFn cannot be nil")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	newState := s.state.Clone()
	updateFn(newState)

	return s.saveLocked(newState)
}
