package nym

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gabrielclcardoso/node-bot/internal/model"
)

var (
	// ErrNodeNotFound indicates that the validator returned a 404 or the node was not found.
	ErrNodeNotFound = errors.New("node not found")
	// ErrNodeUnbonded indicates the node exists in namespace but has null annotation (unbonded).
	ErrNodeUnbonded = errors.New("node is unbonded or invalid (null annotation)")
	// ErrAPIUnavailable indicates repeated failure to reach the validator API.
	ErrAPIUnavailable = errors.New("nym validator API unavailable")
)

const (
	DefaultBaseURL       = "https://validator.nymtech.net"
	DefaultTimeout       = 10 * time.Second
	DefaultRewardTTL     = 1 * time.Hour
	DefaultBondedTTL     = 2 * time.Minute
	DefaultMaxRetries    = 2
	DefaultRetryInterval = 100 * time.Millisecond
	MaxResponseBodyBytes = 10 * 1024 * 1024 // 10 MB maximum payload limit to protect RSS
)

// Option configures a Nym API Client.
type Option func(*Client)

// WithHTTPClient overrides the default http.Client.
func WithHTTPClient(httpClient *http.Client) Option {
	return func(c *Client) {
		c.httpClient = httpClient
	}
}

// WithBaseURL overrides the validator API base URL.
func WithBaseURL(baseURL string) Option {
	return func(c *Client) {
		baseURL = strings.TrimSpace(baseURL)
		baseURL = strings.TrimRight(baseURL, "/")
		if idx := strings.Index(baseURL, "/api/v1"); idx != -1 {
			baseURL = baseURL[:idx]
		}
		c.baseURL = baseURL
	}
}

// WithRewardCacheTTL sets the in-memory cache TTL for reward parameters.
func WithRewardCacheTTL(ttl time.Duration) Option {
	return func(c *Client) {
		c.rewardTTL = ttl
	}
}

// WithBondedCacheTTL sets the in-memory cache TTL for the bonded nodes list.
func WithBondedCacheTTL(ttl time.Duration) Option {
	return func(c *Client) {
		c.bondedTTL = ttl
	}
}

// WithMaxRetries sets the maximum number of transient retries.
func WithMaxRetries(retries int) Option {
	return func(c *Client) {
		c.maxRetries = retries
	}
}

type cachedRewardParams struct {
	params    *model.RewardParamsResponse
	expiresAt time.Time
}

type cachedBondedNodes struct {
	nodes     []model.BondedNodeEntry
	byID      map[uint32]model.BondedNodeEntry
	expiresAt time.Time
}

// Client interacts with the Nym Validator REST API.
type Client struct {
	baseURL       string
	httpClient    *http.Client
	rewardTTL     time.Duration
	bondedTTL     time.Duration
	maxRetries    int
	retryInterval time.Duration

	cacheMu     sync.RWMutex
	rewardCache cachedRewardParams
	bondedCache cachedBondedNodes
}

// NewClient initializes a new Nym API client with hardened transport defaults.
func NewClient(baseURL string, opts ...Option) *Client {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	// Strip subpath if caller passed e.g. /api/v1
	if idx := strings.Index(baseURL, "/api/v1"); idx != -1 {
		baseURL = baseURL[:idx]
	}

	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          5,
		MaxIdleConnsPerHost:   5,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DisableKeepAlives:     false,
	}

	c := &Client{
		baseURL: baseURL,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   DefaultTimeout,
		},
		rewardTTL:     DefaultRewardTTL,
		bondedTTL:     DefaultBondedTTL,
		maxRetries:    DefaultMaxRetries,
		retryInterval: DefaultRetryInterval,
	}

	for _, opt := range opts {
		opt(c)
	}

	return c
}

// GetNodeAnnotation fetches node telemetry from GET /api/v1/nym-nodes/annotation/{node_id}.
// Returns ErrNodeUnbonded if the annotation object in the response is null.
func (c *Client) GetNodeAnnotation(ctx context.Context, nodeID uint32) (*model.AnnotationResponse, error) {
	endpoint := fmt.Sprintf("%s/api/v1/nym-nodes/annotation/%d", c.baseURL, nodeID)

	body, err := c.doRequestWithRetry(ctx, endpoint)
	if err != nil {
		return nil, err
	}

	var resp model.AnnotationResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("parsing annotation JSON for node %d: %w", nodeID, err)
	}

	if resp.Annotation == nil {
		return nil, ErrNodeUnbonded
	}

	return &resp, nil
}

// GetRoutingScore is a convenience method that returns the float64 routing score for a node.
func (c *Client) GetRoutingScore(ctx context.Context, nodeID uint32) (float64, error) {
	annot, err := c.GetNodeAnnotation(ctx, nodeID)
	if err != nil {
		return 0, err
	}
	return annot.RoutingScore()
}

// GetRewardParams fetches epoch reward parameters from GET /api/v1/epoch/reward_params.
// Results are cached in-memory with a 1-hour TTL to avoid redundant network overhead.
func (c *Client) GetRewardParams(ctx context.Context) (*model.RewardParamsResponse, error) {
	c.cacheMu.RLock()
	if c.rewardCache.params != nil && time.Now().Before(c.rewardCache.expiresAt) {
		res := c.rewardCache.params
		c.cacheMu.RUnlock()
		return res, nil
	}
	c.cacheMu.RUnlock()

	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()

	// Double check after acquiring write lock
	if c.rewardCache.params != nil && time.Now().Before(c.rewardCache.expiresAt) {
		return c.rewardCache.params, nil
	}

	endpoint := fmt.Sprintf("%s/api/v1/epoch/reward_params", c.baseURL)
	body, err := c.doRequestWithRetry(ctx, endpoint)
	if err != nil {
		return nil, err
	}

	var resp model.RewardParamsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("parsing reward_params JSON: %w", err)
	}

	c.rewardCache = cachedRewardParams{
		params:    &resp,
		expiresAt: time.Now().Add(c.rewardTTL),
	}

	return &resp, nil
}

// ClearRewardParamsCache invalidates the in-memory reward parameters cache.
func (c *Client) ClearRewardParamsCache() {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	c.rewardCache = cachedRewardParams{}
}

// GetBondedNodes fetches all bonded nodes from GET /api/v1/nym-nodes/bonded.
// Results are cached in-memory with a configurable TTL (default 2m) to conserve network and memory.
func (c *Client) GetBondedNodes(ctx context.Context) ([]model.BondedNodeEntry, error) {
	c.cacheMu.RLock()
	if c.bondedCache.nodes != nil && time.Now().Before(c.bondedCache.expiresAt) {
		result := make([]model.BondedNodeEntry, len(c.bondedCache.nodes))
		copy(result, c.bondedCache.nodes)
		c.cacheMu.RUnlock()
		return result, nil
	}
	c.cacheMu.RUnlock()

	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()

	// Double check under write lock
	if c.bondedCache.nodes != nil && time.Now().Before(c.bondedCache.expiresAt) {
		result := make([]model.BondedNodeEntry, len(c.bondedCache.nodes))
		copy(result, c.bondedCache.nodes)
		return result, nil
	}

	endpoint := fmt.Sprintf("%s/api/v1/nym-nodes/bonded", c.baseURL)
	body, err := c.doRequestWithRetry(ctx, endpoint)
	if err != nil {
		return nil, err
	}

	var resp model.BondedNodesResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("parsing bonded nodes JSON: %w", err)
	}

	byID := make(map[uint32]model.BondedNodeEntry, len(resp.Data))
	for _, entry := range resp.Data {
		byID[entry.BondInformation.NodeID] = entry
	}

	c.bondedCache = cachedBondedNodes{
		nodes:     resp.Data,
		byID:      byID,
		expiresAt: time.Now().Add(c.bondedTTL),
	}

	result := make([]model.BondedNodeEntry, len(resp.Data))
	copy(result, resp.Data)
	return result, nil
}

// ClearBondedNodesCache invalidates the in-memory bonded nodes cache.
func (c *Client) ClearBondedNodesCache() {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	c.bondedCache = cachedBondedNodes{}
}

// GetBondedNode retrieves the specific BondedNodeEntry for nodeID from the bonded nodes list.
// Uses fast in-memory map lookup and returns an independent copy to prevent retaining the 1100+ slice backing array.
// If not found in the bonded set, returns ErrNodeNotFound.
func (c *Client) GetBondedNode(ctx context.Context, nodeID uint32) (*model.BondedNodeEntry, error) {
	c.cacheMu.RLock()
	if c.bondedCache.byID != nil && time.Now().Before(c.bondedCache.expiresAt) {
		entry, found := c.bondedCache.byID[nodeID]
		c.cacheMu.RUnlock()
		if !found {
			return nil, ErrNodeNotFound
		}
		res := entry
		return &res, nil
	}
	c.cacheMu.RUnlock()

	// Populate cache
	if _, err := c.GetBondedNodes(ctx); err != nil {
		return nil, err
	}

	c.cacheMu.RLock()
	defer c.cacheMu.RUnlock()

	entry, found := c.bondedCache.byID[nodeID]
	if !found {
		return nil, ErrNodeNotFound
	}
	res := entry
	return &res, nil
}

// GetNodeSaturation fetches the bonded information and reward parameters to calculate stake saturation.
func (c *Client) GetNodeSaturation(ctx context.Context, nodeID uint32) (*model.SaturationInfo, error) {
	entry, err := c.GetBondedNode(ctx, nodeID)
	if err != nil {
		return nil, err
	}

	rewardParams, err := c.GetRewardParams(ctx)
	if err != nil {
		return nil, err
	}

	return ComputeNodeSaturation(entry, rewardParams)
}

func (c *Client) doRequestWithRetry(ctx context.Context, url string) ([]byte, error) {
	var lastErr error

	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if attempt > 0 {
			backoff := c.retryInterval * time.Duration(1<<(attempt-1))
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, fmt.Errorf("creating request: %w", err)
		}
		req.Header.Set("User-Agent", "NymNodeBot/1.0 (Go; Linux)")
		req.Header.Set("Accept", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}

		body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBodyBytes))
		_ = resp.Body.Close()

		if err != nil {
			lastErr = fmt.Errorf("reading response body: %w", err)
			continue
		}

		if resp.StatusCode == http.StatusOK {
			return body, nil
		}

		if resp.StatusCode == http.StatusNotFound {
			return nil, ErrNodeNotFound
		}

		// 5xx errors are retryable
		if resp.StatusCode >= 500 && resp.StatusCode <= 599 {
			lastErr = fmt.Errorf("%w: HTTP status %d", ErrAPIUnavailable, resp.StatusCode)
			continue
		}

		// Other 4xx client errors are fatal
		return nil, fmt.Errorf("unexpected HTTP status %d: %s", resp.StatusCode, string(body))
	}

	return nil, fmt.Errorf("%w: %v", ErrAPIUnavailable, lastErr)
}
