package state

import "github.com/wavesplatform/gowaves/pkg/proto"

type featuresState interface {
	isActivated(featureID int16) (bool, error)
	newestIsActivated(featureID int16) (bool, error)
	approveFeature(featureID int16, r *approvedFeaturesRecord, blockID proto.BlockID) error
	activateFeature(featureID int16, r *activatedFeaturesRecord, blockID proto.BlockID) error
	newestIsActivatedAtHeight(featureID int16, height uint64) bool
	newestIsApproved(featureID int16) (bool, error)
	addVote(featureID int16, blockID proto.BlockID) error
	newestActivationHeight(featureID int16) (uint64, error)
	newestApprovalHeight(featureID int16) (uint64, error)
	newestSchedulingApprovalHeight(featureID int16) (uint64, error)
	resetVotes(blockID proto.BlockID) error
	activateFeatures(curHeight uint64, blockID proto.BlockID) error
	approveFeatures(
		curHeight uint64, previousVotes map[int16]uint64, lastBlockVotes []int16, blockID proto.BlockID,
	) error
	isActivatedAtHeight(featureID int16, height uint64) bool
	activationHeight(featureID int16) (uint64, error)
	isApproved(featureID int16) (bool, error)
	isApprovedAtHeight(featureID int16, height uint64) bool
	approvalHeight(featureID int16) (uint64, error)
	allFeatures() ([]int16, error)
	checkActivatedFeatures() error
	newestIsActivatedForNBlocks(featureID int16, n int) (bool, error)
	featureVotes(featureID int16) (uint64, error)
	featureVotesAtHeight(featureID int16, height uint64) (uint64, error)
	votesForFeatureElection(height proto.Height) uint64
	clearCache()
	minimalGeneratingBalanceAtHeight(proto.Height, uint64) uint64
	// Feature 27 "Proven Inference": the Finality Improvements rules, Ride V10 with long proofs, Work Boost, and the
	// block reward of 30 WAVES with its own distribution.
	newestIsProvenInferenceActivatedAtHeight(height uint64) bool
	isProvenInferenceActivatedAtHeight(height uint64) bool
}
