package state

import (
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const (
	featureID  = 1
	featureID1 = 2
	featureID2 = 3
)

type featuresTestObjects struct {
	stor     *testStorageObjects
	features *features
}

func createFeatures(t *testing.T) *featuresTestObjects {
	stor := createStorageObjects(t, true)
	definedFeaturesInfo := make(map[settings.Feature]settings.FeatureInfo)
	definedFeaturesInfo[settings.Feature(featureID)] = settings.FeatureInfo{Implemented: true, Description: "test feature"}
	features, ok := stor.entities.features.(*features)
	require.True(t, ok)
	return &featuresTestObjects{stor, features}
}

func TestAddFeatureVote(t *testing.T) {
	to := createFeatures(t)

	to.stor.addBlock(t, blockID0)
	err := to.features.addVote(featureID, blockID0)
	assert.NoError(t, err, "addVote() failed")
	votes, err := to.features.newestFeatureVotes(featureID)
	assert.NoError(t, err, "newestFeatureVotes() failed")
	assert.Equal(t, uint64(1), votes)
	votes, err = to.features.newestFeatureVotes(0)
	assert.NoError(t, err, "newestFeatureVotes() failed")
	assert.Equal(t, uint64(0), votes)
	to.stor.flush(t)
	votes, err = to.features.newestFeatureVotes(featureID)
	assert.NoError(t, err, "newestFeatureVotes() after flush() failed")
	assert.Equal(t, uint64(1), votes)
}

func TestApproveFeature(t *testing.T) {
	to := createFeatures(t)

	approved, err := to.features.isApproved(featureID)
	assert.NoError(t, err, "isApproved failed")
	assert.Equal(t, false, approved)
	to.stor.addBlock(t, blockID0)
	r := &approvedFeaturesRecord{1}
	err = to.features.approveFeature(featureID, r, blockID0)
	assert.NoError(t, err, "approveFeature() failed")
	to.stor.flush(t)
	approved, err = to.features.isApproved(featureID)
	assert.NoError(t, err, "isApproved failed")
	assert.Equal(t, true, approved)
	approvalHeight, err := to.features.approvalHeight(featureID)
	assert.NoError(t, err, "approvalHeight() failed")
	assert.Equal(t, uint64(1), approvalHeight)
}

func TestActivateFeature(t *testing.T) {
	to := createFeatures(t)

	to.stor.addBlock(t, blockID0)
	activated, err := to.features.isActivated(featureID)
	assert.NoError(t, err, "isActivated failed")
	assert.Equal(t, false, activated)
	r := &activatedFeaturesRecord{1}
	err = to.features.activateFeature(featureID, r, blockID0)
	assert.NoError(t, err, "activateFeature() failed")
	to.stor.flush(t)
	activated, err = to.features.isActivated(featureID)
	assert.NoError(t, err, "isActivated failed")
	assert.Equal(t, true, activated)
	activationHeight, err := to.features.activationHeight(featureID)
	assert.NoError(t, err, "activationHeight() failed")
	assert.Equal(t, uint64(1), activationHeight)
}

func TestFinishVoting(t *testing.T) {
	sets := settings.MustMainNetSettings()
	to := createFeatures(t)

	height := sets.ActivationWindowSize(1)
	ids := genRandBlockIDs(t, int(height*3))
	tests := []struct {
		curHeight        uint64
		votesNum         uint64
		isApproved       bool
		isActivated      bool
		approvalHeight   uint64
		activationHeight uint64
	}{
		{height, sets.VotesForFeatureElection(1) - 1, false, false, 0, 0},
		{height * 2, sets.VotesForFeatureElection(1), true, false, height * 2, 0},
		{height * 3, 0, true, true, height * 2, height * 3},
	}
	heightCounter := uint64(0)
	for _, tc := range tests {
		// Reset votes as we have started next period.
		nextBlockId := ids[heightCounter]
		to.stor.addBlock(t, nextBlockId)
		err := to.features.resetVotes(nextBlockId)
		assert.NoError(t, err, "resetVotes() failed")
		// Add required amount of votes first.
		for i := uint64(0); i < tc.votesNum; i++ {
			to.stor.addBlock(t, ids[heightCounter])
			err = to.features.addVote(featureID, ids[heightCounter])
			assert.NoError(t, err, "addVote() failed")
			heightCounter++
		}
		var lastBlockId proto.BlockID
		// Add remaining blocks until curHeight.
		for ; heightCounter < tc.curHeight; heightCounter++ {
			to.stor.addBlock(t, ids[heightCounter])
			lastBlockId = ids[heightCounter]
		}
		// Flush votes.
		to.stor.flush(t)
		// Features are activated before the approval by the votes of the window.
		err = to.features.activateFeatures(tc.curHeight, lastBlockId)
		assert.NoError(t, err, "activateFeatures() failed")
		votesNum, err := to.features.featureVotes(featureID)
		require.NoError(t, err, "featureVotes() failed")
		err = to.features.approveFeatures(tc.curHeight, map[int16]uint64{featureID: votesNum}, nil, lastBlockId)
		assert.NoError(t, err, "approveFeatures() failed")
		// Flush updates.
		to.stor.flush(t)
		// Check approval and activation.
		isApproved, err := to.features.isApproved(featureID)
		assert.NoError(t, err, "isApproved() failed")
		assert.Equal(t, tc.isApproved, isApproved)
		isActivated, err := to.features.isActivated(featureID)
		assert.NoError(t, err, "isActivated() failed")
		assert.Equal(t, tc.isActivated, isActivated)
		approvalHeight, err := to.features.approvalHeight(featureID)
		if tc.isApproved {
			assert.NoError(t, err, "approvalHeight() failed")
			assert.Equal(t, tc.approvalHeight, approvalHeight)
		} else {
			assert.Error(t, err, "approvalHeight() did not fail with unapproved feature")
		}
		activationHeight, err := to.features.activationHeight(featureID)
		if tc.isActivated {
			assert.NoError(t, err, "activationHeight() failed")
			assert.Equal(t, tc.activationHeight, activationHeight)
		} else {
			assert.Error(t, err, "activationHeight() did not fail with not activated feature")
		}
	}
	// Check votes at height.
	for _, tc := range tests {
		votesNum, err := to.features.featureVotesAtHeight(featureID, tc.curHeight)
		assert.NoError(t, err)
		assert.Equal(t, tc.votesNum, votesNum)
	}
}

// TestNewestVotesForFeatureElection includes the values of Scala `BlockchainUpdaterTest`
// "feature 27 uses the doubled interval before rounding the threshold down" and
// "feature 27 keeps the threshold between one vote and the configured minimum".
func TestNewestVotesForFeatureElection(t *testing.T) {
	const never = math.MaxUint64
	for _, tc := range []struct {
		window, configured, doublingAfter uint64
		activation                        proto.Height // Activation height of feature 27.
		height                            proto.Height
		expected                          uint64
	}{
		{window: 4, configured: 4, doublingAfter: 8, activation: 5, height: 4, expected: 4},
		{window: 4, configured: 4, doublingAfter: 8, activation: 5, height: 5, expected: 2},
		{window: 4, configured: 4, doublingAfter: 8, activation: 5, height: 9, expected: 5},
		{window: 1, configured: 1, doublingAfter: never, activation: 0, height: 1, expected: 1},
		{window: 100, configured: 40, doublingAfter: never, activation: 0, height: 100, expected: 40},
		{window: 5, configured: 5, doublingAfter: never, activation: 2, height: 1, expected: 5},
		{window: 5, configured: 5, doublingAfter: never, activation: 2, height: 2, expected: 3},
		// MainNet values.
		{window: 5000, configured: 4000, doublingAfter: 10, activation: never, height: 11, expected: 8000},
		{window: 5000, configured: 4000, doublingAfter: 10, activation: 5, height: 10, expected: 3333},
		{window: 5000, configured: 4000, doublingAfter: 10, activation: 5, height: 11, expected: 6666},
	} {
		t.Run(fmt.Sprintf("window %d, activation %d, height %d", tc.window, tc.activation, tc.height),
			func(t *testing.T) {
				to := createFeatures(t)
				sets := *to.features.settings
				sets.FeaturesVotingPeriod = tc.window
				sets.VotesForFeatureActivation = tc.configured
				sets.DoubleFeaturesPeriodsAfterHeight = tc.doublingAfter
				to.features.settings = &sets
				to.stor.addBlock(t, blockID0)
				if tc.activation != never {
					// The activation is not flushed: the threshold is taken from the newest state.
					r := &activatedFeaturesRecord{activationHeight: tc.activation}
					require.NoError(t, to.features.activateFeature(int16(settings.ProvenInference), r, blockID0))
				}
				assert.Equal(t, tc.expected, to.features.newestVotesForFeatureElection(tc.height))
			})
	}
}

// TestApproveFeaturesSkipsFeatureWithFixedActivation checks that votes don't approve a feature that is activated at the
// sponsored invoke fee fix height, as Scala doesn't approve pre-activated features.
func TestApproveFeaturesSkipsFeatureWithFixedActivation(t *testing.T) {
	const (
		feature26 = int16(settings.AdjustedBlockRewardDistribution)
		votesNum  = uint64(1_000_000)
	)
	for _, tc := range []struct {
		name      string
		fixHeight proto.Height
		approved  bool
	}{
		{"with the fix height", 1_000_000, false},
		{"without the fix height", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := createFeatures(t)
			sets := *to.features.settings
			sets.SponsoredInvokeFeeFixHeight = tc.fixHeight
			to.features.settings = &sets
			to.stor.addBlock(t, blockID0)
			votes := map[int16]uint64{featureID: votesNum, feature26: votesNum}
			require.NoError(t, to.features.approveFeatures(sets.FeaturesVotingPeriod, votes, nil, blockID0))
			approved, err := to.features.newestIsApproved(feature26)
			require.NoError(t, err)
			assert.Equal(t, tc.approved, approved)
			approved, err = to.features.newestIsApproved(featureID)
			require.NoError(t, err)
			assert.True(t, approved, "other features are approved by votes")
		})
	}
}

func TestAllFeatures(t *testing.T) {
	to := createFeatures(t)

	to.stor.addBlock(t, blockID0)
	err := to.features.addVote(featureID1, blockID0)
	assert.NoError(t, err, "addVote() failed")
	err = to.features.addVote(featureID2, blockID0)
	assert.NoError(t, err, "addVote() failed")
	to.stor.flush(t)
	features, err := to.features.allFeatures()
	assert.NoError(t, err, "allFeatures() failed")
	assert.Equal(t, 2, len(features))
	assert.Equal(t, int16(featureID1), features[0])
	assert.Equal(t, int16(featureID2), features[1])
}

func TestRollbackActivation(t *testing.T) {
	to := createFeatures(t)

	to.stor.addBlock(t, blockID0)
	to.stor.addBlock(t, blockID1)
	to.stor.flush(t)

	activated, err := to.features.isActivated(featureID)
	assert.NoError(t, err, "isActivated failed")
	assert.Equal(t, false, activated)

	r := &activatedFeaturesRecord{2}
	err = to.features.activateFeature(featureID, r, blockID1)
	assert.NoError(t, err, "activateFeature() failed")
	to.stor.flush(t)

	activated, err = to.features.isActivated(featureID)
	assert.NoError(t, err, "isActivated failed")
	assert.Equal(t, true, activated)
	activationHeight, err := to.features.activationHeight(featureID)
	assert.NoError(t, err, "activationHeight() failed")
	assert.Equal(t, uint64(2), activationHeight)

	to.stor.fullRollbackBlockClearCache(t, blockID0)

	activated, err = to.features.isActivated(featureID)
	assert.NoError(t, err, "isActivated failed")
	assert.Equal(t, false, activated)
}

func TestActivateFeaturesAtSponsoredInvokeFeeFixHeight(t *testing.T) {
	const fixHeight = proto.Height(100)
	id := genRandBlockIDs(t, 1)[0]
	feature26 := int16(settings.AdjustedBlockRewardDistribution)

	t.Run("nothing happens before and after the fix height", func(t *testing.T) {
		mf := NewMockFeaturesState(t) // no calls expected
		require.NoError(t, activateFeaturesAtSponsoredInvokeFeeFixHeight(mf, fixHeight, fixHeight-1, id))
		require.NoError(t, activateFeaturesAtSponsoredInvokeFeeFixHeight(mf, fixHeight, fixHeight+1, id))
	})
	t.Run("nothing happens if the fix height is not set", func(t *testing.T) {
		mf := NewMockFeaturesState(t) // no calls expected
		require.NoError(t, activateFeaturesAtSponsoredInvokeFeeFixHeight(mf, 0, 0, id))
	})
	t.Run("feature is approved and activated at the fix height", func(t *testing.T) {
		mf := NewMockFeaturesState(t)
		mf.EXPECT().newestIsActivated(feature26).Return(false, nil).Once()
		mf.EXPECT().newestIsApproved(feature26).Return(false, nil).Once()
		mf.EXPECT().approveFeature(feature26, &approvedFeaturesRecord{fixHeight}, id).Return(nil).Once()
		mf.EXPECT().activateFeature(feature26, &activatedFeaturesRecord{fixHeight}, id).Return(nil).Once()
		require.NoError(t, activateFeaturesAtSponsoredInvokeFeeFixHeight(mf, fixHeight, fixHeight, id))
	})
	t.Run("approved feature keeps its approval and is activated at the fix height", func(t *testing.T) {
		mf := NewMockFeaturesState(t)
		mf.EXPECT().newestIsActivated(feature26).Return(false, nil).Once()
		mf.EXPECT().newestIsApproved(feature26).Return(true, nil).Once()
		mf.EXPECT().activateFeature(feature26, &activatedFeaturesRecord{fixHeight}, id).Return(nil).Once()
		require.NoError(t, activateFeaturesAtSponsoredInvokeFeeFixHeight(mf, fixHeight, fixHeight, id))
	})
	t.Run("already activated feature is skipped", func(t *testing.T) {
		mf := NewMockFeaturesState(t)
		mf.EXPECT().newestIsActivated(feature26).Return(true, nil).Once()
		require.NoError(t, activateFeaturesAtSponsoredInvokeFeeFixHeight(mf, fixHeight, fixHeight, id))
	})
}

func TestActivateUnimplementedFeature(t *testing.T) {
	const feature = settings.InvokeExpression
	to := createFeatures(t)
	require.False(t, settings.FeaturesInfo[feature].Implemented)
	to.stor.addBlock(t, blockID0)
	assert.Panics(t, func() {
		_ = to.features.activateFeature(int16(feature), &activatedFeaturesRecord{1}, blockID0)
	}, "activation of a not implemented feature must panic")

	to = createFeatures(t)
	to.stor.activateUnimplementedFeature(t, feature)
	activated, err := to.features.newestIsActivated(int16(feature))
	require.NoError(t, err)
	assert.True(t, activated)
	assert.True(t, to.features.definedFeaturesInfo[feature].Implemented)
	assert.Equal(t, settings.FeaturesInfo[feature].Description, to.features.definedFeaturesInfo[feature].Description)
	// Global features info stays untouched.
	assert.False(t, settings.FeaturesInfo[feature].Implemented)
}

// TestOpenStateWithUnimplementedFeature checks that a state with the activation of an unknown or not implemented
// feature, stored by another version of the node, is not opened.
func TestOpenStateWithUnimplementedFeature(t *testing.T) {
	const unknownFeature settings.Feature = 1000
	for _, tc := range []struct {
		name    string
		feature settings.Feature
		fail    bool
	}{
		{"implemented", settings.DeterministicFinality, false},
		{"not implemented", settings.InvokeExpression, true},
		{"unknown", unknownFeature, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			sets := settings.MustMainNetSettings()
			open := func() (*stateManager, error) {
				return newStateManager(t.Context(), dataDir, true, DefaultTestingStateParams(), sets, false, nil)
			}
			sm, err := open()
			require.NoError(t, err)
			if tc.fail {
				markImplemented(t, sm.stor.features, tc.feature)
			}
			genesisID, err := sm.HeightToBlockID(1)
			require.NoError(t, err)
			require.NoError(t,
				sm.stor.features.activateFeature(int16(tc.feature), &activatedFeaturesRecord{1}, genesisID))
			require.NoError(t, sm.flush())
			require.NoError(t, sm.Close())

			// The second attempt checks that the failed one releases the database.
			for range 2 {
				sm, err = open()
				if tc.fail {
					require.ErrorContains(t, err, fmt.Sprintf("feature %d activated at height 1", tc.feature))
					continue
				}
				require.NoError(t, err)
				require.NoError(t, sm.Close())
			}
		})
	}
}

func TestProvenInferenceActivated(t *testing.T) {
	const activationHeight = 10
	for _, tc := range []struct {
		name     string
		features []settings.Feature
	}{
		{name: "no features", features: nil},
		{name: "ProvenInference alone", features: []settings.Feature{settings.ProvenInference}},
		{name: "DeterministicFinality alone", features: []settings.Feature{settings.DeterministicFinality}},
		{name: "both features", features: []settings.Feature{settings.DeterministicFinality, settings.ProvenInference}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := createFeatures(t)
			on := false
			to.stor.addBlock(t, blockID0)
			for _, f := range tc.features {
				r := &activatedFeaturesRecord{activationHeight: activationHeight}
				require.NoError(t, to.features.activateFeature(int16(f), r, blockID0))
				on = on || f == settings.ProvenInference
			}
			check := func(t *testing.T) {
				for _, h := range []proto.Height{1, activationHeight - 1} {
					assert.False(t, to.features.newestIsProvenInferenceActivatedAtHeight(h), "height %d", h)
					assert.False(t, to.features.isProvenInferenceActivatedAtHeight(h), "height %d", h)
				}
				for _, h := range []proto.Height{activationHeight, activationHeight + 1, 1000} {
					assert.Equal(t, on, to.features.newestIsProvenInferenceActivatedAtHeight(h), "height %d", h)
					assert.Equal(t, on, to.features.isProvenInferenceActivatedAtHeight(h), "height %d", h)
				}
				activated, err := to.features.newestIsActivated(int16(settings.ProvenInference))
				require.NoError(t, err)
				assert.Equal(t, on, activated)
			}
			to.stor.flush(t)
			check(t)
		})
	}
}

func TestNewestProvenInferenceActivatedBeforeFlush(t *testing.T) {
	const activationHeight = 5
	to := createFeatures(t)
	to.stor.addBlock(t, blockID0)
	r := &activatedFeaturesRecord{activationHeight: activationHeight}
	require.NoError(t, to.features.activateFeature(int16(settings.ProvenInference), r, blockID0))
	// Not flushed yet: the newest variants already see the activation.
	assert.False(t, to.features.newestIsProvenInferenceActivatedAtHeight(activationHeight-1))
	assert.True(t, to.features.newestIsProvenInferenceActivatedAtHeight(activationHeight))
	activated, err := to.features.newestIsActivated(int16(settings.ProvenInference))
	require.NoError(t, err)
	assert.True(t, activated)
}

func TestStateManagerProvenInferenceActiveAtHeight(t *testing.T) {
	const activationHeight = 7
	stor := createStorageObjects(t, true)
	stor.addBlock(t, blockID0)
	r := &activatedFeaturesRecord{activationHeight: activationHeight}
	require.NoError(t, stor.entities.features.activateFeature(int16(settings.ProvenInference), r, blockID0))
	s := &stateManager{stor: stor.entities}
	newest, err := s.NewestIsProvenInferenceActiveAtHeight(activationHeight - 1)
	require.NoError(t, err)
	assert.False(t, newest)
	newest, err = s.NewestIsProvenInferenceActiveAtHeight(activationHeight)
	require.NoError(t, err)
	assert.True(t, newest)
	stor.flush(t)
	stored, err := s.IsProvenInferenceActiveAtHeight(activationHeight - 1)
	require.NoError(t, err)
	assert.False(t, stored)
	stored, err = s.IsProvenInferenceActiveAtHeight(activationHeight)
	require.NoError(t, err)
	assert.True(t, stored)
}
