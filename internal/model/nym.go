package model

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

var (
	// ErrNilAnnotation indicates the annotation object is null (unbonded or non-existent node).
	ErrNilAnnotation = errors.New("node annotation is null or unbonded")
	// ErrInvalidRoutingScore indicates the routing score could not be extracted.
	ErrInvalidRoutingScore = errors.New("invalid or missing routing score in annotation")
	// ErrInvalidRewardParams indicates the reward parameters could not be parsed.
	ErrInvalidRewardParams = errors.New("invalid reward params response")
	// ErrInvalidStakeValue indicates an invalid numeric stake value.
	ErrInvalidStakeValue = errors.New("invalid stake numeric value")
)

// AnnotationResponse wraps the response from GET /api/v1/nym-nodes/annotation/{node_id}.
type AnnotationResponse struct {
	NodeID     uint32      `json:"node_id"`
	Annotation *Annotation `json:"annotation"`
}

// RoutingScore returns the node's routing score from detailed performance.
// If the annotation is nil (unbonded node), ErrNilAnnotation is returned.
// If detailed routing score is not available, falls back to parsing last_24h_performance.
func (a *AnnotationResponse) RoutingScore() (float64, error) {
	if a == nil || a.Annotation == nil {
		return 0, ErrNilAnnotation
	}
	score := a.Annotation.DetailedPerformance.RoutingScore.Score
	if !math.IsNaN(score) && !math.IsInf(score, 0) && score >= 0 && score <= 1.0 && score > 0 {
		return score, nil
	}

	// Fallback to last_24h_performance if detailed score is missing or 0
	if a.Annotation.Last24hPerformance != "" {
		trimmed := strings.TrimSpace(a.Annotation.Last24hPerformance)
		if v, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1.0 {
			return v, nil
		}
	}

	// If detailed score was explicitly 0.0 (and valid), return 0.0
	if !math.IsNaN(score) && !math.IsInf(score, 0) && score == 0.0 {
		return 0.0, nil
	}

	return 0, ErrInvalidRoutingScore
}

// Annotation contains telemetry and performance metrics for a node.
type Annotation struct {
	Last24hPerformance string              `json:"last_24h_performance"`
	CurrentRole         string              `json:"current_role"`
	DetailedPerformance DetailedPerformance `json:"detailed_performance"`
}

// DetailedPerformance aggregates sub-scores for routing, config, and overall.
type DetailedPerformance struct {
	PerformanceScore float64      `json:"performance_score"`
	RoutingScore     RoutingScore `json:"routing_score"`
	ConfigScore      ConfigScore  `json:"config_score"`
}

// RoutingScore contains the primary routing score metric.
type RoutingScore struct {
	Score float64 `json:"score"`
}

// ConfigScore contains node configuration compliance metrics.
type ConfigScore struct {
	Score                      float64 `json:"score"`
	VersionsBehind             int     `json:"versions_behind"`
	SelfDescribedAPIAvailable  bool    `json:"self_described_api_available"`
	AcceptedTermsAndConditions bool    `json:"accepted_terms_and_conditions"`
	RunsNymNodeBinary          bool    `json:"runs_nym_node_binary"`
}

// RewardParamsResponse represents GET /api/v1/epoch/reward_params.
type RewardParamsResponse struct {
	Interval    RewardInterval `json:"interval"`
	RewardedSet RewardedSet    `json:"rewarded_set"`
}

// StakeSaturationPoint parses the interval stake saturation point as float64 (in unym).
func (r *RewardParamsResponse) StakeSaturationPoint() (float64, error) {
	if r == nil || r.Interval.StakeSaturationPoint == "" {
		return 0, ErrInvalidRewardParams
	}
	val, err := strconv.ParseFloat(strings.TrimSpace(r.Interval.StakeSaturationPoint), 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return 0, fmt.Errorf("%w: failed parsing stake_saturation_point: %v", ErrInvalidRewardParams, err)
	}
	return val, nil
}

// RewardInterval holds epoch reward interval parameters.
type RewardInterval struct {
	RewardPool               string `json:"reward_pool"`
	StakingSupply            string `json:"staking_supply"`
	StakingSupplyScaleFactor string `json:"staking_supply_scale_factor"`
	EpochRewardBudget        string `json:"epoch_reward_budget"`
	StakeSaturationPoint     string `json:"stake_saturation_point"`
	SybilResistance          string `json:"sybil_resistance"`
	ActiveSetWorkFactor      string `json:"active_set_work_factor"`
	IntervalPoolEmission     string `json:"interval_pool_emission"`
}

// RewardedSet contains set target counts for network roles.
type RewardedSet struct {
	EntryGateways int `json:"entry_gateways"`
	ExitGateways  int `json:"exit_gateways"`
	Mixnodes      int `json:"mixnodes"`
	Standby       int `json:"standby"`
}

// BondedNodesResponse represents GET /api/v1/nym-nodes/bonded.
type BondedNodesResponse struct {
	Pagination Pagination        `json:"pagination"`
	Data       []BondedNodeEntry `json:"data"`
}

// Pagination contains list pagination metadata.
type Pagination struct {
	Total int `json:"total"`
	Page  int `json:"page"`
	Size  int `json:"size"`
}

// BondedNodeEntry represents an individual bonded node's bond and rewarding status.
type BondedNodeEntry struct {
	BondInformation  BondInformation  `json:"bond_information"`
	RewardingDetails RewardingDetails `json:"rewarding_details"`
}

// OperatorStake parses rewarding_details.operator into float64 unym.
func (b *BondedNodeEntry) OperatorStake() (float64, error) {
	trimmed := strings.TrimSpace(b.RewardingDetails.Operator)
	if trimmed == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, fmt.Errorf("%w: parsing operator stake: %v", ErrInvalidStakeValue, err)
	}
	return v, nil
}

// DelegateStake parses rewarding_details.delegates into float64 unym.
func (b *BondedNodeEntry) DelegateStake() (float64, error) {
	trimmed := strings.TrimSpace(b.RewardingDetails.Delegates)
	if trimmed == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, fmt.Errorf("%w: parsing delegate stake: %v", ErrInvalidStakeValue, err)
	}
	return v, nil
}

// TotalStake calculates operator stake + delegate stake.
func (b *BondedNodeEntry) TotalStake() (float64, error) {
	op, err := b.OperatorStake()
	if err != nil {
		return 0, err
	}
	del, err := b.DelegateStake()
	if err != nil {
		return 0, err
	}
	return op + del, nil
}

// BondInformation contains identity, pledge and node endpoint info.
type BondInformation struct {
	NodeID         uint32       `json:"node_id"`
	Owner          string       `json:"owner"`
	OriginalPledge Coin         `json:"original_pledge"`
	BondingHeight  int64        `json:"bonding_height"`
	IsUnbonding    bool         `json:"is_unbonding"`
	Node           NodeEndpoint `json:"node"`
}

// Coin represents a token amount with denomination.
type Coin struct {
	Denom  string `json:"denom"`
	Amount string `json:"amount"`
}

// NodeEndpoint describes network connection parameters.
type NodeEndpoint struct {
	Host           string `json:"host"`
	CustomHTTPPort int    `json:"custom_http_port"`
	IdentityKey    string `json:"identity_key"`
}

// RewardingDetails contains operator, delegator, and reward distribution info.
type RewardingDetails struct {
	CostParams        CostParams `json:"cost_params"`
	Operator          string     `json:"operator"`
	Delegates         string     `json:"delegates"`
	TotalUnitReward   string     `json:"total_unit_reward"`
	UnitDelegation    string     `json:"unit_delegation"`
	LastRewardedEpoch int64      `json:"last_rewarded_epoch"`
	UniqueDelegations int        `json:"unique_delegations"`
}

// CostParams details operational costs and profit margin.
type CostParams struct {
	ProfitMarginPercent   string `json:"profit_margin_percent"`
	IntervalOperatingCost Coin   `json:"interval_operating_cost"`
}

// SaturationInfo contains computed stake and saturation statistics for a node.
type SaturationInfo struct {
	NodeID            uint32  `json:"node_id"`
	OperatorStake     float64 `json:"operator_stake"`     // in unym
	DelegateStake     float64 `json:"delegate_stake"`     // in unym
	TotalStake        float64 `json:"total_stake"`        // in unym
	SaturationPoint   float64 `json:"saturation_point"`   // in unym
	SaturationPercent float64 `json:"saturation_percent"` // in % (e.g. 98.5)
}

// TotalStakeNYM converts total stake from unym to NYM.
func (s SaturationInfo) TotalStakeNYM() float64 {
	return s.TotalStake / 1e6
}

// SaturationPointNYM converts saturation point from unym to NYM.
func (s SaturationInfo) SaturationPointNYM() float64 {
	return s.SaturationPoint / 1e6
}
