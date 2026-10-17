package model

import (
	"encoding/json"
	"testing"
)

func TestAnnotationResponseParsing(t *testing.T) {
	rawValid := `{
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

	var validResp AnnotationResponse
	if err := json.Unmarshal([]byte(rawValid), &validResp); err != nil {
		t.Fatalf("failed to unmarshal valid annotation: %v", err)
	}

	score, err := validResp.RoutingScore()
	if err != nil {
		t.Fatalf("unexpected error getting routing score: %v", err)
	}
	if score != 0.99172043800354 {
		t.Errorf("expected score 0.99172043800354, got %f", score)
	}

	// Test unbonded/null annotation
	rawNull := `{"node_id": 99999999, "annotation": null}`
	var nullResp AnnotationResponse
	if err := json.Unmarshal([]byte(rawNull), &nullResp); err != nil {
		t.Fatalf("failed to unmarshal null annotation: %v", err)
	}

	_, err = nullResp.RoutingScore()
	if err != ErrNilAnnotation {
		t.Errorf("expected ErrNilAnnotation, got %v", err)
	}

	var nilResp *AnnotationResponse
	_, err = nilResp.RoutingScore()
	if err != ErrNilAnnotation {
		t.Errorf("expected ErrNilAnnotation for nil pointer, got %v", err)
	}
}

func TestRewardParamsResponse(t *testing.T) {
	raw := `{
		"interval": {
			"stake_saturation_point": "257903515239.342279038459861967"
		}
	}`

	var resp RewardParamsResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("failed to unmarshal reward params: %v", err)
	}

	satPoint, err := resp.StakeSaturationPoint()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if satPoint <= 0 {
		t.Errorf("expected positive saturation point, got %f", satPoint)
	}

	// Test invalid
	emptyResp := RewardParamsResponse{}
	_, err = emptyResp.StakeSaturationPoint()
	if err == nil {
		t.Errorf("expected error for empty saturation point")
	}
}

func TestBondedNodeEntry(t *testing.T) {
	entry := BondedNodeEntry{
		RewardingDetails: RewardingDetails{
			Operator:  "29375373061.75",
			Delegates: "257434186880.25",
		},
	}

	op, err := entry.OperatorStake()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	del, err := entry.DelegateStake()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	total, err := entry.TotalStake()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expectedTotal := op + del
	if total != expectedTotal {
		t.Errorf("expected %f, got %f", expectedTotal, total)
	}

	// Test invalid / NaN / negative stake
	invalidEntry := BondedNodeEntry{
		RewardingDetails: RewardingDetails{
			Operator:  "NaN",
			Delegates: "-100",
		},
	}
	if _, err := invalidEntry.OperatorStake(); err == nil {
		t.Errorf("expected error for NaN operator stake")
	}
	if _, err := invalidEntry.DelegateStake(); err == nil {
		t.Errorf("expected error for negative delegate stake")
	}
}

func TestRoutingScoreFallback(t *testing.T) {
	// Detailed score is 0.0 or unpopulated, fallback to last_24h_performance
	rawFallback := `{
		"node_id": 1234,
		"annotation": {
			"last_24h_performance": "0.88",
			"current_role": "mixnode",
			"detailed_performance": {
				"routing_score": {"score": 0.0}
			}
		}
	}`
	var resp AnnotationResponse
	if err := json.Unmarshal([]byte(rawFallback), &resp); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	score, err := resp.RoutingScore()
	if err != nil {
		t.Fatalf("expected fallback score to succeed, got %v", err)
	}
	if score != 0.88 {
		t.Errorf("expected 0.88, got %f", score)
	}

	// Invalid score string
	rawInvalid := `{
		"node_id": 1234,
		"annotation": {
			"last_24h_performance": "invalid",
			"detailed_performance": {
				"routing_score": {"score": -5.0}
			}
		}
	}`
	var invalidResp AnnotationResponse
	_ = json.Unmarshal([]byte(rawInvalid), &invalidResp)
	if _, err := invalidResp.RoutingScore(); err == nil {
		t.Errorf("expected error for invalid score")
	}
}
