package nym

import (
	"errors"
	"math"
	"testing"

	"github.com/gabrielclcardoso/node-bot/internal/model"
)

func TestCalculateSaturation(t *testing.T) {
	// 25,000 operator + 75,000 delegates = 100,000 total stake
	// Saturation point = 100,000 -> 100.0%
	info, err := CalculateSaturation(1, "25000", "75000", "100000")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if info.NodeID != 1 {
		t.Errorf("expected node ID 1, got %d", info.NodeID)
	}
	if info.OperatorStake != 25000 {
		t.Errorf("expected operator stake 25000, got %f", info.OperatorStake)
	}
	if info.DelegateStake != 75000 {
		t.Errorf("expected delegate stake 75000, got %f", info.DelegateStake)
	}
	if info.TotalStake != 100000 {
		t.Errorf("expected total stake 100000, got %f", info.TotalStake)
	}
	if info.SaturationPoint != 100000 {
		t.Errorf("expected saturation point 100000, got %f", info.SaturationPoint)
	}
	if math.Abs(info.SaturationPercent-100.0) > 1e-6 {
		t.Errorf("expected 100%%, got %f", info.SaturationPercent)
	}

	// Verify NYM conversion helpers
	if info.TotalStakeNYM() != 100000.0/1e6 {
		t.Errorf("expected %f NYM, got %f", 100000.0/1e6, info.TotalStakeNYM())
	}
}

func TestCalculateSaturationRealNumbers(t *testing.T) {
	// Real-world values from live mainnet
	opStr := "29375373061.749714429994575358"
	delStr := "257434186880.622452172737854926"
	satPointStr := "257903515239.342279038459861967"

	info, err := CalculateSaturation(3182, opStr, delStr, satPointStr)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// (29375373061.7497... + 257434186880.6224...) / 257903515239.34... * 100
	// Total stake is ~286809559942.37...
	// Saturation should be ~111.208%
	if info.SaturationPercent < 111.0 || info.SaturationPercent > 112.0 {
		t.Errorf("expected saturation around 111.2%%, got %f", info.SaturationPercent)
	}
}

func TestCalculateSaturationErrors(t *testing.T) {
	// Zero saturation point
	_, err := CalculateSaturation(1, "100", "200", "0")
	if !errors.Is(err, ErrInvalidSaturationPoint) {
		t.Errorf("expected ErrInvalidSaturationPoint for 0 saturation point, got %v", err)
	}

	// Negative saturation point
	_, err = CalculateSaturation(1, "100", "200", "-1000")
	if err == nil {
		t.Errorf("expected error for negative saturation point")
	}

	// Invalid operator stake string
	_, err = CalculateSaturation(1, "invalid_num", "200", "1000")
	if err == nil {
		t.Errorf("expected error for invalid operator stake")
	}

	// Negative delegate stake
	_, err = CalculateSaturation(1, "100", "-50", "1000")
	if err == nil {
		t.Errorf("expected error for negative delegate stake")
	}

	// NaN operator stake
	_, err = CalculateSaturation(1, "NaN", "100", "1000")
	if err == nil {
		t.Errorf("expected error for NaN operator stake")
	}

	// Inf saturation point
	_, err = CalculateSaturation(1, "100", "200", "+Inf")
	if err == nil {
		t.Errorf("expected error for Inf saturation point")
	}
}

func TestComputeNodeSaturation(t *testing.T) {
	entry := &model.BondedNodeEntry{
		BondInformation: model.BondInformation{NodeID: 42},
		RewardingDetails: model.RewardingDetails{
			Operator:  "50000000",
			Delegates: "50000000",
		},
	}
	params := &model.RewardParamsResponse{
		Interval: model.RewardInterval{
			StakeSaturationPoint: "200000000",
		},
	}

	info, err := ComputeNodeSaturation(entry, params)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if info.SaturationPercent != 50.0 {
		t.Errorf("expected 50%%, got %f", info.SaturationPercent)
	}

	// Nil entry
	_, err = ComputeNodeSaturation(nil, params)
	if !errors.Is(err, ErrNilBondedEntry) {
		t.Errorf("expected ErrNilBondedEntry, got %v", err)
	}

	// Nil params
	_, err = ComputeNodeSaturation(entry, nil)
	if !errors.Is(err, ErrNilRewardParams) {
		t.Errorf("expected ErrNilRewardParams, got %v", err)
	}
}
