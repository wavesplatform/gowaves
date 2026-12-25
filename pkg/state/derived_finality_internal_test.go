package state

import (
	"errors"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/keyvalue"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/ast"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const (
	finalityID  = int16(settings.DeterministicFinality)
	inferenceID = int16(settings.ProvenInference)
)

// checkFeatureActivation checks all the methods of features that read an activation. Each of them is called with the
// empty cache first and then with the cache filled by the others. Zero height means that the feature is not activated.
// The stable methods are skipped if the changes are not flushed.
func checkFeatureActivation(t *testing.T, f *features, featureID int16, height proto.Height, flushed bool) {
	type method struct {
		name  string
		check func(t *testing.T)
	}
	checkIsActivated := func(isActivated func(int16) (bool, error)) func(t *testing.T) {
		return func(t *testing.T) {
			activated, err := isActivated(featureID)
			require.NoError(t, err)
			assert.Equal(t, height != 0, activated)
		}
	}
	checkHeight := func(activationHeight func(int16) (uint64, error)) func(t *testing.T) {
		return func(t *testing.T) {
			h, err := activationHeight(featureID)
			if height == 0 {
				assert.True(t, isNotFoundInHistoryOrDBErr(err), "unexpected error: %v", err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, height, h)
		}
	}
	checkAtHeight := func(isActivatedAtHeight func(int16, uint64) bool) func(t *testing.T) {
		return func(t *testing.T) {
			if height == 0 {
				assert.False(t, isActivatedAtHeight(featureID, 1000))
				return
			}
			assert.False(t, isActivatedAtHeight(featureID, height-1))
			assert.True(t, isActivatedAtHeight(featureID, height))
			assert.True(t, isActivatedAtHeight(featureID, height+1))
		}
	}
	methods := []method{
		{"newestIsActivated", checkIsActivated(f.newestIsActivated)},
		{"newestActivationHeight", checkHeight(f.newestActivationHeight)},
		{"newestIsActivatedAtHeight", checkAtHeight(f.newestIsActivatedAtHeight)},
		{"newestIsActivatedForNBlocks", func(t *testing.T) {
			current := f.rw.addingBlockHeight()
			for n := range int(current) + 1 {
				activated, err := f.newestIsActivatedForNBlocks(featureID, n)
				require.NoError(t, err)
				assert.Equal(t, height != 0 && current-uint64(n) >= height, activated, "%d blocks", n)
			}
		}},
	}
	if flushed {
		methods = append(methods,
			method{"isActivated", checkIsActivated(f.isActivated)},
			method{"activationHeight", checkHeight(f.activationHeight)},
			method{"isActivatedAtHeight", checkAtHeight(f.isActivatedAtHeight)},
		)
	}
	for _, first := range methods {
		t.Run(first.name, func(t *testing.T) {
			f.clearCache()
			first.check(t)
			for _, m := range methods {
				m.check(t)
			}
		})
	}
}

// TestWithDerivedFinalityErrors checks that a storage error is never taken for a missing activation.
func TestWithDerivedFinalityErrors(t *testing.T) {
	errStorage := errors.New("storage error")
	type result struct {
		height uint64
		err    error
	}
	found, missing, failed := result{height: 5}, result{err: keyvalue.ErrNotFound}, result{err: errStorage}
	for _, tc := range []struct {
		name      string
		featureID int16
		results   map[int16]result
		height    uint64
		err       error
	}{
		{"own height fails", finalityID, map[int16]result{finalityID: failed, inferenceID: found}, 0, errStorage},
		{"feature 27 fails, own height", finalityID,
			map[int16]result{finalityID: found, inferenceID: failed}, 0, errStorage},
		{"feature 27 fails, no own height", finalityID,
			map[int16]result{finalityID: missing, inferenceID: failed}, 0, errStorage},
		{"both are missing", finalityID,
			map[int16]result{finalityID: missing, inferenceID: missing}, 0, keyvalue.ErrNotFound},
		{"other feature fails", inferenceID, map[int16]result{inferenceID: failed}, 0, errStorage},
		// There is no result for feature 27, so the test fails if it is read.
		{"other feature is not derived", int16(settings.LightNode),
			map[int16]result{int16(settings.LightNode): missing}, 0, keyvalue.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			height, err := withDerivedFinality(tc.featureID, func(id int16) (uint64, error) {
				r, ok := tc.results[id]
				require.True(t, ok, "unexpected read of feature %d", id)
				return r.height, r.err
			})
			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.height, height)
		})
	}
}

// TestDerivedFinalityActivation checks the rule of Scala BlockchainFeatures.withFinality for the recorded activations.
func TestDerivedFinalityActivation(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		finality, inference, expected proto.Height // Zero is for a feature without activation.
	}{
		{"no features", 0, 0, 0},
		{"feature 25 alone", 3, 0, 3},
		{"feature 27 alone", 0, 3, 3},
		{"feature 25 is earlier", 2, 4, 2},
		{"feature 25 is later", 4, 2, 2},
		{"the same height", 3, 3, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := createFeatures(t)
			to.stor.addBlocks(t, 5)
			to.stor.addBlock(t, blockID0)
			for id, height := range map[int16]proto.Height{finalityID: tc.finality, inferenceID: tc.inference} {
				if height != 0 {
					require.NoError(t, to.features.activateFeature(id, &activatedFeaturesRecord{height}, blockID0))
				}
			}
			t.Run("before flush", func(t *testing.T) {
				checkFeatureActivation(t, to.features, finalityID, tc.expected, false)
				checkFeatureActivation(t, to.features, inferenceID, tc.inference, false)
			})
			to.stor.flush(t)
			t.Run("after flush", func(t *testing.T) {
				checkFeatureActivation(t, to.features, finalityID, tc.expected, true)
				checkFeatureActivation(t, to.features, inferenceID, tc.inference, true)
			})
			// The derived activation is neither an approval nor a record of feature 25.
			approved, err := to.features.newestIsApproved(finalityID)
			require.NoError(t, err)
			assert.False(t, approved)
			recorded, err := to.features.newestRecordedActivationHeight(finalityID)
			if tc.finality == 0 {
				assert.True(t, isNotFoundInHistoryOrDBErr(err), "unexpected error: %v", err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.finality, recorded)
			}
		})
	}
}

// TestDerivedFinalityOfApprovedFeatures checks the methods that use an approval if there is no activation yet.
func TestDerivedFinalityOfApprovedFeatures(t *testing.T) {
	const window = 5000 // MainNet settings.
	for _, tc := range []struct {
		name                          string
		finality, inference, expected proto.Height // Approval heights, zero is for a feature without approval.
	}{
		{"no features", 0, 0, 0},
		{"feature 25 alone", window, 0, window},
		{"feature 27 alone", 0, window, window},
		{"feature 25 is earlier", window, 2 * window, window},
		{"feature 25 is later", 2 * window, window, window},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, stor := createMockStateManager(t, settings.MustMainNetSettings())
			f, ok := stor.entities.features.(*features)
			require.True(t, ok)
			require.EqualValues(t, window, f.settings.ActivationWindowSize(window))
			stor.addBlock(t, blockID0)
			for id, height := range map[int16]proto.Height{finalityID: tc.finality, inferenceID: tc.inference} {
				if height != 0 {
					require.NoError(t, f.approveFeature(id, &approvedFeaturesRecord{height}, blockID0))
				}
			}
			stor.flush(t)
			for name, isActivatedAtHeight := range map[string]func(int16, uint64) bool{
				"newest": f.newestIsActivatedAtHeight,
				"stable": f.isActivatedAtHeight,
			} {
				assert.False(t, isActivatedAtHeight(finalityID, tc.expected+window-1), name)
				assert.Equal(t, tc.expected != 0, isActivatedAtHeight(finalityID, tc.expected+window), name)
			}
			// There is no activation until it is recorded.
			activated, err := f.newestIsActivated(finalityID)
			require.NoError(t, err)
			assert.False(t, activated)
			_, err = f.newestActivationHeight(finalityID)
			assert.ErrorIs(t, err, keyvalue.ErrNotFound)

			height, ok, err := state.newestFinalityActivationOrScheduledHeight()
			require.NoError(t, err)
			assert.Equal(t, tc.expected != 0, ok)
			if ok {
				assert.Equal(t, tc.expected+window, height)
			}
			// The approval itself is not derived.
			approved, err := f.newestIsApproved(finalityID)
			require.NoError(t, err)
			assert.Equal(t, tc.finality != 0, approved)
		})
	}
}

// TestActivateFinalityAfterProvenInference checks that an own approval of feature 25 still writes the activation record
// when feature 25 is already activated by feature 27, and that the record doesn't change the activation height.
func TestActivateFinalityAfterProvenInference(t *testing.T) {
	const (
		window          = 5000 // MainNet settings.
		inferenceHeight = window
		ownHeight       = 2 * window
	)
	to := createFeatures(t)
	to.stor.addBlock(t, blockID0)
	require.NoError(t, to.features.activateFeature(inferenceID, &activatedFeaturesRecord{inferenceHeight}, blockID0))
	require.NoError(t, to.features.approveFeature(finalityID, &approvedFeaturesRecord{window}, blockID0))
	to.stor.addBlock(t, blockID1)
	require.NoError(t, to.features.activateFeatures(ownHeight, blockID1))
	to.stor.flush(t)
	for _, own := range []func(int16) (uint64, error){
		to.features.newestRecordedActivationHeight, to.features.recordedActivationHeight,
	} {
		height, err := own(finalityID)
		require.NoError(t, err)
		assert.EqualValues(t, ownHeight, height)
	}
	height, err := to.features.newestActivationHeight(finalityID)
	require.NoError(t, err)
	assert.EqualValues(t, inferenceHeight, height)

	// The next voting period doesn't replace the record.
	to.stor.addBlock(t, blockID2)
	require.NoError(t, to.features.activateFeatures(ownHeight+window, blockID2))
	height, err = to.features.newestRecordedActivationHeight(finalityID)
	require.NoError(t, err)
	assert.EqualValues(t, ownHeight, height)
}

// TestRollbackOfProvenInferenceRestoresFinality checks that the own activation of feature 25 is back after a rollback
// of the activation of feature 27.
func TestRollbackOfProvenInferenceRestoresFinality(t *testing.T) {
	for _, tc := range []struct {
		name string
		own  proto.Height
	}{
		{"without own activation", 0},
		{"with own activation", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := createFeatures(t)
			to.stor.addBlock(t, blockID0)
			if tc.own != 0 {
				require.NoError(t, to.features.activateFeature(finalityID, &activatedFeaturesRecord{tc.own}, blockID0))
			}
			to.stor.addBlock(t, blockID1)
			require.NoError(t, to.features.activateFeature(inferenceID, &activatedFeaturesRecord{2}, blockID1))
			to.stor.flush(t)
			checkFeatureActivation(t, to.features, finalityID, 2, true)
			to.stor.fullRollbackBlockClearCache(t, blockID0)
			checkFeatureActivation(t, to.features, finalityID, tc.own, true)
		})
	}
}

// TestDerivedFirstGenerationPeriod ports the test "feature 27 preserves earlier finality and brings later finality
// forward" of Scala Feature27Spec.
func TestDerivedFirstGenerationPeriod(t *testing.T) {
	const inferenceHeight = 2
	for _, finalityHeight := range []proto.Height{1, 3} {
		state, stor := newGenerationPeriodTestState(t)
		stor.addBlock(t, blockID0)
		for id, height := range map[int16]proto.Height{finalityID: finalityHeight, inferenceID: inferenceHeight} {
			require.NoError(t, stor.entities.features.activateFeature(id, &activatedFeaturesRecord{height}, blockID0))
		}
		stor.flush(t)
		start, end, ok, err := state.NewestGenerationPeriodOf(inferenceHeight)
		require.NoError(t, err)
		require.True(t, ok)
		expected := min(finalityHeight, inferenceHeight)
		assert.Equal(t, expected, start)
		assert.Equal(t, expected+generationPeriodTestLength, end)
	}
}

// TestProvenInferenceActivatesFinalityAndRideV10 ports the test "feature 27 activates finality and Ride V10 at the same
// height" of Scala Feature27Spec. The votes are checked in package miner.
func TestProvenInferenceActivatesFinalityAndRideV10(t *testing.T) {
	const activationHeight = 2
	c := newFIChainWithOptions(t, fiChainOptions{configure: func(sets *settings.BlockchainSettings) {
		for _, f := range []settings.Feature{settings.Ride4DApps, settings.RideV5, settings.RideV6,
			settings.BlockRewardDistribution, settings.LightNode} {
			sets.PreactivatedFeatures = append(sets.PreactivatedFeatures, int16(f))
		}
	}}, activationHeight, settings.ProvenInference)
	checkRideVersion := func(expected ast.LibraryVersion) {
		v, err := newFeaturesActivationStatusesValidator(c.sm.stor.features)
		require.NoError(t, err)
		require.NoError(t, v.Validate(expected, false))
		for version := expected + 1; version <= ast.CurrentMaxLibraryVersion(); version++ {
			require.Error(t, v.Validate(version, false))
		}
	}
	checkRideVersion(ast.LibV8)
	active, err := c.sm.IsActiveAtHeight(finalityID, c.height())
	require.NoError(t, err)
	require.False(t, active)
	activated, err := c.sm.IsActivated(finalityID)
	require.NoError(t, err)
	require.False(t, activated)

	require.NoError(t, c.apply(c.mine()))

	checkRideVersion(ast.LibV10)
	height, err := c.sm.ActivationHeight(finalityID)
	require.NoError(t, err)
	assert.EqualValues(t, activationHeight, height)
	active, err = c.sm.IsActiveAtHeight(finalityID, c.height())
	require.NoError(t, err)
	assert.True(t, active)
}

// newVotingFIChain creates a chain without activated features and with the voting window of 4 blocks and 2 votes.
// The votes of blocks 2 and 3 approve a feature at height 4, so it is activated at height 8.
func newVotingFIChain(t *testing.T) *fiChain {
	return newFIChainWithOptions(t, fiChainOptions{configure: func(sets *settings.BlockchainSettings) {
		sets.FeaturesVotingPeriod = 4
		sets.VotesForFeatureActivation = 2
		sets.DoubleFeaturesPeriodsAfterHeight = math.MaxUint64
	}}, 1)
}

// mineWithVotes applies blocks with the given votes up to the given height.
func (c *fiChain) mineWithVotes(height proto.Height, votes ...int16) {
	for c.height() < height {
		require.NoError(c.t, c.apply(c.mine(votes...)))
	}
}

func (c *fiChain) checkScheduledFinality(expected proto.Height) {
	c.t.Helper()
	height, ok, err := c.sm.newestFinalityActivationOrScheduledHeight()
	require.NoError(c.t, err)
	assert.Equal(c.t, expected != 0, ok)
	assert.Equal(c.t, expected, height)
}

// TestVotingForProvenInferenceSchedulesFinality ports the test "voting for feature 27 schedules finality until the
// approval is rolled back" of Scala BlockchainUpdaterTest.
func TestVotingForProvenInferenceSchedulesFinality(t *testing.T) {
	const approvalHeight, activationHeight = 4, 8
	c := newVotingFIChain(t)
	c.checkScheduledFinality(0)
	c.mineWithVotes(approvalHeight-1, inferenceID)
	c.checkScheduledFinality(0)
	c.mineWithVotes(approvalHeight)
	c.checkScheduledFinality(activationHeight)
	c.mineWithVotes(approvalHeight + 1)
	c.checkScheduledFinality(activationHeight)
	for _, isActiveAtHeight := range []func(int16, proto.Height) (bool, error){
		c.sm.IsActiveAtHeight, c.sm.NewestIsActiveAtHeight,
	} {
		active, err := isActiveAtHeight(finalityID, activationHeight-1)
		require.NoError(t, err)
		assert.False(t, active)
		active, err = isActiveAtHeight(finalityID, activationHeight)
		require.NoError(t, err)
		assert.True(t, active)
	}
	// Feature 25 is neither activated nor approved yet, so miners still vote for it.
	for _, check := range []func(int16) (bool, error){c.sm.IsActivated, c.sm.IsApproved} {
		ok, err := check(finalityID)
		require.NoError(t, err)
		assert.False(t, ok)
	}
	// In the last block before the activation the next height is already under the rules of feature 27. It selects
	// the form of the proof of possession in /transactions/sign.
	c.mineWithVotes(activationHeight - 1)
	for height, expected := range map[proto.Height]bool{c.height(): false, c.height() + 1: true} {
		active, err := c.sm.IsProvenInferenceActiveAtHeight(height)
		require.NoError(t, err)
		assert.Equal(t, expected, active, "height %d", height)
	}
	// The activation comes at the scheduled height and disappears after the rollback.
	c.mineWithVotes(activationHeight + 1)
	c.checkScheduledFinality(activationHeight)
	height, err := c.sm.ActivationHeight(finalityID)
	require.NoError(t, err)
	assert.EqualValues(t, activationHeight, height)

	require.NoError(t, c.sm.RollbackToHeight(1, false))
	c.checkScheduledFinality(0)
	activated, err := c.sm.IsActivated(finalityID)
	require.NoError(t, err)
	assert.False(t, activated)
}

// TestVoteForFinalityBeforeScheduledProvenInference ports the test "a vote can activate finality before a scheduled
// feature 27" of Scala BlockchainUpdaterTest. Here feature 27 is scheduled by votes of the next voting window.
func TestVoteForFinalityBeforeScheduledProvenInference(t *testing.T) {
	const finalityHeight, inferenceHeight = 8, 12
	c := newVotingFIChain(t)
	c.mineWithVotes(3, finalityID)
	c.mineWithVotes(4)
	c.checkScheduledFinality(finalityHeight)
	c.mineWithVotes(7, inferenceID)
	c.checkScheduledFinality(finalityHeight)
	c.mineWithVotes(8) // Feature 25 is activated and feature 27 is approved.
	c.checkScheduledFinality(finalityHeight)
	c.mineWithVotes(inferenceHeight)
	for id, expected := range map[int16]proto.Height{finalityID: finalityHeight, inferenceID: inferenceHeight} {
		height, err := c.sm.ActivationHeight(id)
		require.NoError(t, err)
		assert.Equal(t, expected, height)
	}
}

// TestBlocksOfDerivedFinality applies blocks from the activation height of feature 27, where feature 25 has no record,
// to the end of the second generation period.
func TestBlocksOfDerivedFinality(t *testing.T) {
	const (
		activationHeight = 3
		periodLength     = 4
		secondStart      = activationHeight + periodLength + 1 // The periods are [3, 7] and [8, 11].
		secondEnd        = secondStart + periodLength - 1
	)
	c := newFIChainWithOptions(t, fiChainOptions{stateHashes: true, configure: func(sets *settings.BlockchainSettings) {
		sets.GenerationPeriod = periodLength
		sets.PreactivatedFeatures = append(sets.PreactivatedFeatures, int16(settings.LightNode))
		sets.LightNodeBlockFieldsAbsenceInterval = 100
	}}, activationHeight, settings.ProvenInference)
	blsSK, err := bls.GenerateSecretKey([]byte("seed of the BLS key of the derived finality test"))
	require.NoError(t, err)
	blsPK, err := blsSK.PublicKey()
	require.NoError(t, err)
	commitment := func() *proto.Block {
		_, pop, popErr := bls.ProvePoP(blsSK, blsPK, secondStart, &c.miner.pk)
		require.NoError(t, popErr)
		top, topErr := c.sm.HeaderByHeight(c.height())
		require.NoError(t, topErr)
		tx := proto.NewUnsignedCommitToGenerationWithProofs(1, c.miner.pk, secondStart, blsPK, pop,
			proto.PriceConstant/10, top.Timestamp)
		require.NoError(t, tx.Sign(proto.CustomNetScheme, c.miner.sk))
		return c.mineBlock(blockTemplate{miner: c.miner, transactions: proto.Transactions{tx}})
	}
	deposit := func() uint64 {
		profile, pErr := c.sm.newestWavesBalanceProfile(c.miner.addr.ID())
		require.NoError(t, pErr)
		return profile.Deposit
	}
	require.ErrorContains(t, c.apply(commitment()), "DeterministicFinality feature must be activated")

	var blocks []*proto.Block
	apply := func(b *proto.Block) {
		require.NoError(t, c.apply(b))
		blocks = append(blocks, b)
	}
	apply(c.mine())
	require.EqualValues(t, activationHeight-1, c.height())
	apply(commitment()) // The commitment is accepted in the block at the activation height.
	require.EqualValues(t, activationHeight, c.height())
	assert.EqualValues(t, Deposit, deposit())
	for c.height() < secondEnd {
		gs, gErr := c.sm.CommittedGenerators(c.height())
		if c.height() < secondStart {
			assert.ErrorIs(t, gErr, ErrNoGeneratorsSet)
		} else {
			require.NoError(t, gErr)
			assert.Len(t, gs, 1)
		}
		apply(c.mine())
	}
	assert.EqualValues(t, Deposit, deposit())
	apply(c.mine())
	assert.Zero(t, deposit(), "the deposit is returned after the end of the period")

	_, err = c.sm.stor.features.newestApprovalHeight(finalityID)
	assert.True(t, isNotFoundInHistoryOrDBErr(err), "unexpected error: %v", err)

	// The format of the state hash changes at the activation height.
	for h := proto.Height(1); h <= c.height(); h++ {
		sh, shErr := c.sm.LegacyStateHashAtHeight(h)
		require.NoError(t, shErr)
		assert.IsType(t, proto.EmptyLegacyStateHash(h >= activationHeight), sh, "height %d", h)
		id, idErr := c.sm.HeightToBlockID(h)
		require.NoError(t, idErr)
		assert.Equal(t, id, sh.GetBlockID())
	}

	// The blocks can be applied again after a rollback below the activation height.
	topID := blocks[len(blocks)-1].BlockID()
	require.NoError(t, c.sm.RollbackToHeight(1, false))
	for _, b := range blocks {
		require.NoError(t, c.apply(b))
	}
	id, err := c.sm.HeightToBlockID(c.height())
	require.NoError(t, err)
	assert.Equal(t, topID, id)
	assert.Zero(t, deposit())
}
