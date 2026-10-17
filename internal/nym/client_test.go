package nym

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const sampleAnnotationJSON = `{
	"node_id": 3182,
	"annotation": {
		"last_24h_performance": "0.99",
		"current_role": "entryGateway",
		"detailed_performance": {
			"performance_score": 0.9917,
			"routing_score": {
				"score": 0.99172043800354
			},
			"config_score": {
				"score": 1.0,
				"versions_behind": 0,
				"self_described_api_available": true,
				"accepted_terms_and_conditions": true,
				"runs_nym_node_binary": true
			}
		}
	}
}`

const sampleNullAnnotationJSON = `{"node_id": 99999999, "annotation": null}`

const sampleRewardParamsJSON = `{
	"interval": {
		"reward_pool": "157050864714668.54",
		"staking_supply": "61896843657442.14",
		"stake_saturation_point": "250000000000.0"
	},
	"rewarded_set": {
		"entry_gateways": 80,
		"exit_gateways": 100,
		"mixnodes": 60,
		"standby": 0
	}
}`

const sampleBondedNodesJSON = `{
	"pagination": {"total": 2, "page": 0, "size": 2},
	"data": [
		{
			"bond_information": {
				"node_id": 5,
				"owner": "n1owner5",
				"original_pledge": {"denom": "unym", "amount": "28752403445"},
				"bonding_height": 2935258,
				"is_unbonding": false,
				"node": {"host": "185.229.90.217", "custom_http_port": 8000, "identity_key": "key5"}
			},
			"rewarding_details": {
				"cost_params": {"profit_margin_percent": "0.2", "interval_operating_cost": {"denom": "unym", "amount": "40000000"}},
				"operator": "25000000000",
				"delegates": "75000000000",
				"total_unit_reward": "649080464",
				"unit_delegation": "1000000000",
				"last_rewarded_epoch": 34347,
				"unique_delegations": 73
			}
		},
		{
			"bond_information": {
				"node_id": 8,
				"owner": "n1owner8",
				"original_pledge": {"denom": "unym", "amount": "5000000000"},
				"bonding_height": 3560218,
				"is_unbonding": false,
				"node": {"host": "216.238.77.232", "custom_http_port": 8080, "identity_key": "key8"}
			},
			"rewarding_details": {
				"cost_params": {"profit_margin_percent": "0.25", "interval_operating_cost": {"denom": "unym", "amount": "3000000000"}},
				"operator": "10000000000",
				"delegates": "40000000000",
				"total_unit_reward": "542214150",
				"unit_delegation": "1000000000",
				"last_rewarded_epoch": 34347,
				"unique_delegations": 37
			}
		}
	]
}`

func TestGetNodeAnnotationValid(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/nym-nodes/annotation/3182" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(sampleAnnotationJSON))
	}))
	defer ts.Close()

	client := NewClient(ts.URL)
	resp, err := client.GetNodeAnnotation(context.Background(), 3182)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp.NodeID != 3182 {
		t.Errorf("expected node ID 3182, got %d", resp.NodeID)
	}
	score, err := client.GetRoutingScore(context.Background(), 3182)
	if err != nil {
		t.Fatalf("unexpected routing score error: %v", err)
	}
	if score != 0.99172043800354 {
		t.Errorf("expected score 0.99172043800354, got %f", score)
	}
}

func TestGetNodeAnnotationNull(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(sampleNullAnnotationJSON))
	}))
	defer ts.Close()

	client := NewClient(ts.URL)
	_, err := client.GetNodeAnnotation(context.Background(), 99999999)
	if !errors.Is(err, ErrNodeUnbonded) {
		t.Fatalf("expected ErrNodeUnbonded, got %v", err)
	}

	_, err = client.GetRoutingScore(context.Background(), 99999999)
	if !errors.Is(err, ErrNodeUnbonded) {
		t.Fatalf("expected ErrNodeUnbonded on score query, got %v", err)
	}
}

func TestGetNodeAnnotationNotFound(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer ts.Close()

	client := NewClient(ts.URL)
	_, err := client.GetNodeAnnotation(context.Background(), 1234)
	if !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("expected ErrNodeNotFound, got %v", err)
	}
}

func TestRewardParamsCaching(t *testing.T) {
	var requestCount int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(sampleRewardParamsJSON))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, WithRewardCacheTTL(100*time.Millisecond))

	// First request: hits server
	params1, err := client.GetRewardParams(context.Background())
	if err != nil {
		t.Fatalf("unexpected error on first call: %v", err)
	}
	if atomic.LoadInt32(&requestCount) != 1 {
		t.Errorf("expected 1 server request, got %d", atomic.LoadInt32(&requestCount))
	}
	satPoint, _ := params1.StakeSaturationPoint()
	if satPoint != 250000000000.0 {
		t.Errorf("expected 250000000000.0, got %f", satPoint)
	}

	// Second request: hits cache
	params2, err := client.GetRewardParams(context.Background())
	if err != nil {
		t.Fatalf("unexpected error on second call: %v", err)
	}
	if atomic.LoadInt32(&requestCount) != 1 {
		t.Errorf("expected cache hit (still 1 request), got %d", atomic.LoadInt32(&requestCount))
	}
	if params2 != params1 {
		t.Errorf("expected cached pointer to match")
	}

	// Wait for TTL expiry
	time.Sleep(120 * time.Millisecond)

	// Third request: cache expired, hits server
	_, err = client.GetRewardParams(context.Background())
	if err != nil {
		t.Fatalf("unexpected error after expiry: %v", err)
	}
	if atomic.LoadInt32(&requestCount) != 2 {
		t.Errorf("expected 2 server requests after expiry, got %d", atomic.LoadInt32(&requestCount))
	}

	// Invalidate cache explicitly
	client.ClearRewardParamsCache()
	_, err = client.GetRewardParams(context.Background())
	if err != nil {
		t.Fatalf("unexpected error after ClearRewardParamsCache: %v", err)
	}
	if atomic.LoadInt32(&requestCount) != 3 {
		t.Errorf("expected 3 server requests after clear cache, got %d", atomic.LoadInt32(&requestCount))
	}
}

func TestGetBondedNodesAndSaturation(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/nym-nodes/bonded":
			_, _ = w.Write([]byte(sampleBondedNodesJSON))
		case "/api/v1/epoch/reward_params":
			_, _ = w.Write([]byte(sampleRewardParamsJSON))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	client := NewClient(ts.URL)

	nodes, err := client.GetBondedNodes(context.Background())
	if err != nil {
		t.Fatalf("unexpected error getting bonded nodes: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(nodes))
	}

	// Test GetBondedNode existing
	node5, err := client.GetBondedNode(context.Background(), 5)
	if err != nil {
		t.Fatalf("unexpected error getting node 5: %v", err)
	}
	if node5.BondInformation.NodeID != 5 {
		t.Errorf("expected node ID 5, got %d", node5.BondInformation.NodeID)
	}

	// Test GetBondedNode non-existing
	_, err = client.GetBondedNode(context.Background(), 999)
	if !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("expected ErrNodeNotFound, got %v", err)
	}

	// Test GetNodeSaturation
	// Node 5: operator 25,000,000,000, delegates 75,000,000,000, total = 100,000,000,000
	// Saturation point = 250,000,000,000
	// Saturation % = 100,000,000,000 / 250,000,000,000 * 100 = 40.0%
	satInfo, err := client.GetNodeSaturation(context.Background(), 5)
	if err != nil {
		t.Fatalf("unexpected error computing saturation: %v", err)
	}
	if satInfo.TotalStake != 100000000000.0 {
		t.Errorf("expected total stake 100,000,000,000, got %f", satInfo.TotalStake)
	}
	if satInfo.SaturationPercent != 40.0 {
		t.Errorf("expected 40%% saturation, got %f", satInfo.SaturationPercent)
	}
}

func TestRetryOnTransientServerError(t *testing.T) {
	var attempts int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := atomic.AddInt32(&attempts, 1)
		if count < 3 {
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(sampleAnnotationJSON))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, WithMaxRetries(3))
	resp, err := client.GetNodeAnnotation(context.Background(), 3182)
	if err != nil {
		t.Fatalf("expected retry to succeed, got error: %v", err)
	}
	if resp.NodeID != 3182 {
		t.Errorf("expected node 3182, got %d", resp.NodeID)
	}
	if atomic.LoadInt32(&attempts) != 3 {
		t.Errorf("expected 3 attempts, got %d", atomic.LoadInt32(&attempts))
	}
}

func TestRetryExhausted(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gateway timeout", http.StatusGatewayTimeout)
	}))
	defer ts.Close()

	client := NewClient(ts.URL, WithMaxRetries(2))
	_, err := client.GetNodeAnnotation(context.Background(), 3182)
	if !errors.Is(err, ErrAPIUnavailable) {
		t.Fatalf("expected ErrAPIUnavailable, got %v", err)
	}
}

func TestContextCancellation(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	client := NewClient(ts.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := client.GetNodeAnnotation(ctx, 3182)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
}

func TestBondedNodesCaching(t *testing.T) {
	var requestCount int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleBondedNodesJSON))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, WithBondedCacheTTL(100*time.Millisecond))

	// First call: hits server
	nodes1, err := client.GetBondedNodes(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(nodes1) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(nodes1))
	}
	if atomic.LoadInt32(&requestCount) != 1 {
		t.Errorf("expected 1 server request, got %d", atomic.LoadInt32(&requestCount))
	}

	// Second call: hits cache
	nodes2, err := client.GetBondedNodes(context.Background())
	if err != nil {
		t.Fatalf("unexpected error on second call: %v", err)
	}
	if len(nodes2) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(nodes2))
	}
	if atomic.LoadInt32(&requestCount) != 1 {
		t.Errorf("expected cache hit (still 1 request), got %d", atomic.LoadInt32(&requestCount))
	}

	// Fast lookup by ID hits cache without extra network request
	node5, err := client.GetBondedNode(context.Background(), 5)
	if err != nil {
		t.Fatalf("unexpected error on GetBondedNode: %v", err)
	}
	if node5.BondInformation.NodeID != 5 {
		t.Errorf("expected node 5, got %d", node5.BondInformation.NodeID)
	}
	if atomic.LoadInt32(&requestCount) != 1 {
		t.Errorf("expected GetBondedNode to use cached map (still 1 request), got %d", atomic.LoadInt32(&requestCount))
	}

	// Wait for TTL expiry
	time.Sleep(120 * time.Millisecond)

	// Call after expiry hits server
	_, err = client.GetBondedNodes(context.Background())
	if err != nil {
		t.Fatalf("unexpected error after expiry: %v", err)
	}
	if atomic.LoadInt32(&requestCount) != 2 {
		t.Errorf("expected 2 requests after expiry, got %d", atomic.LoadInt32(&requestCount))
	}

	// Invalidate cache explicitly
	client.ClearBondedNodesCache()
	_, err = client.GetBondedNodes(context.Background())
	if err != nil {
		t.Fatalf("unexpected error after ClearBondedNodesCache: %v", err)
	}
	if atomic.LoadInt32(&requestCount) != 3 {
		t.Errorf("expected 3 requests after clearing cache, got %d", atomic.LoadInt32(&requestCount))
	}
}

func TestLiveNymAPI(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live API test in short mode")
	}

	client := NewClient("")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Query live reward params
	params, err := client.GetRewardParams(ctx)
	if err != nil {
		t.Skipf("Live Nym API unavailable: %v", err)
	}
	satPoint, err := params.StakeSaturationPoint()
	if err != nil || satPoint <= 0 {
		t.Errorf("expected positive live saturation point, got %f (%v)", satPoint, err)
	}

	// 2. Query live annotation for known bonded node 3182
	annot, err := client.GetNodeAnnotation(ctx, 3182)
	if err != nil {
		t.Skipf("Live node annotation unavailable: %v", err)
	}
	score, err := annot.RoutingScore()
	if err != nil || score < 0 || score > 1.0 {
		t.Errorf("expected valid routing score between 0 and 1, got %f (%v)", score, err)
	}

	// 3. Query unbonded node 99999999
	_, err = client.GetNodeAnnotation(ctx, 99999999)
	if !errors.Is(err, ErrNodeUnbonded) {
		t.Errorf("expected ErrNodeUnbonded for non-existent node on live API, got %v", err)
	}

	// 4. Query live bonded node and compute saturation
	satInfo, err := client.GetNodeSaturation(ctx, 3182)
	if err != nil {
		t.Skipf("Live node saturation unavailable: %v", err)
	} else {
		if satInfo.NodeID != 3182 {
			t.Errorf("expected node ID 3182, got %d", satInfo.NodeID)
		}
		if satInfo.TotalStake <= 0 {
			t.Errorf("expected positive total stake for 3182, got %f", satInfo.TotalStake)
		}
		if satInfo.SaturationPercent <= 0 {
			t.Errorf("expected positive saturation percent for 3182, got %f", satInfo.SaturationPercent)
		}
	}
}
