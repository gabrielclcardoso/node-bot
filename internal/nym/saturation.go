package nym

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/gabrielclcardoso/node-bot/internal/model"
)

var (
	// ErrInvalidSaturationPoint indicates that stake saturation point is zero or negative.
	ErrInvalidSaturationPoint = errors.New("stake saturation point must be greater than zero")
	// ErrNilBondedEntry indicates a nil bonded node entry was provided.
	ErrNilBondedEntry = errors.New("bonded node entry is nil")
	// ErrNilRewardParams indicates nil reward parameters were provided.
	ErrNilRewardParams = errors.New("reward params response is nil")
)

// CalculateSaturation computes stake sums and saturation percentage from string representations in unym.
func CalculateSaturation(nodeID uint32, operatorStr, delegatesStr, saturationPointStr string) (*model.SaturationInfo, error) {
	satPoint, err := parseUnym(saturationPointStr)
	if err != nil {
		return nil, fmt.Errorf("parsing stake_saturation_point: %w", err)
	}
	if satPoint <= 0 {
		return nil, ErrInvalidSaturationPoint
	}

	operatorStake, err := parseUnym(operatorStr)
	if err != nil {
		return nil, fmt.Errorf("parsing operator stake: %w", err)
	}

	delegateStake, err := parseUnym(delegatesStr)
	if err != nil {
		return nil, fmt.Errorf("parsing delegate stake: %w", err)
	}

	totalStake := operatorStake + delegateStake
	saturationPercent := (totalStake / satPoint) * 100.0

	return &model.SaturationInfo{
		NodeID:            nodeID,
		OperatorStake:     operatorStake,
		DelegateStake:     delegateStake,
		TotalStake:        totalStake,
		SaturationPoint:   satPoint,
		SaturationPercent: saturationPercent,
	}, nil
}

// ComputeNodeSaturation computes saturation info from a BondedNodeEntry and RewardParamsResponse.
func ComputeNodeSaturation(entry *model.BondedNodeEntry, params *model.RewardParamsResponse) (*model.SaturationInfo, error) {
	if entry == nil {
		return nil, ErrNilBondedEntry
	}
	if params == nil {
		return nil, ErrNilRewardParams
	}

	return CalculateSaturation(
		entry.BondInformation.NodeID,
		entry.RewardingDetails.Operator,
		entry.RewardingDetails.Delegates,
		params.Interval.StakeSaturationPoint,
	)
}

func parseUnym(s string) (float64, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0, nil
	}
	val, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: '%s'", model.ErrInvalidStakeValue, s)
	}
	if math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, fmt.Errorf("%w: invalid numeric float: %s", model.ErrInvalidStakeValue, s)
	}
	if val < 0 {
		return 0, fmt.Errorf("%w: stake cannot be negative: %f", model.ErrInvalidStakeValue, val)
	}
	return val, nil
}
