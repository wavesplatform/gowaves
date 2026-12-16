package state

import (
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const (
	vwTestWindow  = 5
	vwTestFeature = int16(settings.SmallerMinimalGeneratingBalance) // Feature 1, as in the Scala tests.
)

// newVotingWindowChain creates a chain with the voting window of vwTestWindow blocks and the given threshold.
func newVotingWindowChain(t *testing.T, threshold uint64) *fiChain {
	return newFIChainWithOptions(t, fiChainOptions{configure: func(sets *settings.BlockchainSettings) {
		sets.FeaturesVotingPeriod = vwTestWindow
		sets.VotesForFeatureActivation = threshold
		sets.DoubleFeaturesPeriodsAfterHeight = math.MaxUint64
	}}, 1)
}

// vwApprovalHeight returns the approval height of vwTestFeature or 0 if the feature is not approved.
func vwApprovalHeight(t *testing.T, c *fiChain) proto.Height {
	approved, err := c.sm.IsApproved(vwTestFeature)
	require.NoError(t, err)
	if !approved {
		return 0
	}
	h, err := c.sm.ApprovalHeight(vwTestFeature)
	require.NoError(t, err)
	return h
}

// vwApply applies new blocks up to the given height. The blocks at the voting heights vote for vwTestFeature.
func vwApply(t *testing.T, c *fiChain, last proto.Height, voting ...proto.Height) []*proto.Block {
	var blocks []*proto.Block
	for h := c.height() + 1; h <= last; h++ {
		var votes []int16
		if slices.Contains(voting, h) {
			votes = append(votes, vwTestFeature)
		}
		b := c.mine(votes...)
		require.NoError(t, c.apply(b))
		blocks = append(blocks, b)
	}
	return blocks
}

func vwVotes(t *testing.T, c *fiChain) uint64 {
	votes, err := c.sm.VotesNum(vwTestFeature)
	require.NoError(t, err)
	return votes
}

// TestVotingWindowApprovalAsHeightGrows runs the first part of Scala `BlockchainUpdaterTest`
// "features approved and accepted as height grows": genesis and then window-1 blocks that vote for feature 1,
// with the threshold of window-1 votes. The deciding vote is in the last block of the window.
func TestVotingWindowApprovalAsHeightGrows(t *testing.T) {
	c := newVotingWindowChain(t, vwTestWindow-1)
	for range vwTestWindow - 1 {
		assert.Zero(t, vwApprovalHeight(t, c))
		require.NoError(t, c.apply(c.mine(vwTestFeature)))
	}
	require.Equal(t, proto.Height(vwTestWindow), c.height())
	assert.Equal(t, proto.Height(vwTestWindow), vwApprovalHeight(t, c))
	// All the votes of the window are shown at its last height.
	assert.Equal(t, uint64(vwTestWindow-1), vwVotes(t, c))

	vwApply(t, c, 2*vwTestWindow)
	activationHeight, err := c.sm.ActivationHeight(vwTestFeature)
	require.NoError(t, err)
	assert.Equal(t, proto.Height(2*vwTestWindow), activationHeight)
}

// TestVotingWindowBlocks shows the window of each vote. Two votes in adjacent blocks approve the feature only if both
// are in the same window: the heights [H-window+1, H] are counted at the height H that is a multiple of the window.
func TestVotingWindowBlocks(t *testing.T) {
	for _, tc := range []struct {
		first    proto.Height // The votes are in the blocks at the heights first and first+1.
		approval proto.Height // Zero if the feature is not approved.
	}{
		{first: 2, approval: 5},
		{first: 3, approval: 5},
		{first: 4, approval: 5},
		{first: 5, approval: 0},
		{first: 6, approval: 10},
		{first: 8, approval: 10},
		{first: 9, approval: 10},
		{first: 10, approval: 0},
		{first: 11, approval: 15},
	} {
		t.Run(fmt.Sprintf("votes at %d and %d", tc.first, tc.first+1), func(t *testing.T) {
			c := newVotingWindowChain(t, 2)
			vwApply(t, c, 3*vwTestWindow, tc.first, tc.first+1)
			assert.Equal(t, tc.approval, vwApprovalHeight(t, c))
		})
	}
}

// TestVotingWindowDuplicateVotes checks that a feature repeated in the last block of the window has one vote there,
// but all the repeated votes of the other blocks are counted, as in Scala.
func TestVotingWindowDuplicateVotes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		height   proto.Height
		approval proto.Height
	}{
		{"inside of the window", vwTestWindow - 1, vwTestWindow},
		{"in the last block", vwTestWindow, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newVotingWindowChain(t, 2)
			vwApply(t, c, tc.height-1)
			require.NoError(t, c.apply(c.mine(vwTestFeature, vwTestFeature)))
			vwApply(t, c, vwTestWindow)
			assert.Equal(t, tc.approval, vwApprovalHeight(t, c))
		})
	}
}

// TestVotingWindowVotesNum checks that the number of votes at a height is the number of votes in the window of that
// height up to that height.
func TestVotingWindowVotesNum(t *testing.T) {
	c := newVotingWindowChain(t, vwTestWindow+1) // The feature is never approved, so its votes are always counted.
	vwApply(t, c, 12, 2, 4, 5, 6, 10, 11)
	for i, expected := range []uint64{0, 1, 1, 2, 3, 1, 1, 1, 1, 2, 1, 1} {
		height := proto.Height(i + 1)
		votes, err := c.sm.VotesNumAtHeight(vwTestFeature, height)
		require.NoError(t, err)
		assert.Equal(t, expected, votes, "height %d", height)
	}
}

// TestVotingWindowRollback checks that a rollback of the last block of the window removes the approval and restores
// the vote counts, and that the same blocks give the same approval again.
func TestVotingWindowRollback(t *testing.T) {
	const end = 2 * vwTestWindow
	c := newVotingWindowChain(t, 2)
	blocks := vwApply(t, c, end+1, 5, 8, end, end+1)
	check := func() {
		require.Equal(t, proto.Height(end+1), c.height())
		assert.Equal(t, proto.Height(end), vwApprovalHeight(t, c))
		for height, expected := range map[proto.Height]uint64{end - 1: 1, end: 2, end + 1: 0} {
			votes, err := c.sm.VotesNumAtHeight(vwTestFeature, height)
			require.NoError(t, err)
			assert.Equal(t, expected, votes, "height %d", height)
		}
	}
	check()

	// The rollback of the first block of the next window keeps the approval and restores the counts of the window.
	require.NoError(t, c.sm.RollbackToHeight(end, false))
	assert.Equal(t, proto.Height(end), vwApprovalHeight(t, c))
	assert.Equal(t, uint64(2), vwVotes(t, c))

	require.NoError(t, c.sm.RollbackToHeight(end-1, false))
	assert.Zero(t, vwApprovalHeight(t, c))
	assert.Equal(t, uint64(1), vwVotes(t, c))

	for _, b := range blocks[end-2:] { // The first of the blocks is at the height 2.
		require.NoError(t, c.apply(b))
	}
	check()

	// Without the vote of the last block the feature is not approved.
	require.NoError(t, c.sm.RollbackToHeight(end-1, false))
	vwApply(t, c, end)
	assert.Zero(t, vwApprovalHeight(t, c))
}

// TestVotingWindowOldCounters checks a state written by the previous node version in the middle of a window.
// That version finished the window before the block at its last height was applied, so its counters include the vote of
// the last block of the previous window.
func TestVotingWindowOldCounters(t *testing.T) {
	const end = 2 * vwTestWindow
	for _, tc := range []struct {
		name     string
		voting   []proto.Height
		approval proto.Height
	}{
		{"vote before the window", []proto.Height{5, 6}, 0},
		{"vote in the last block", []proto.Height{6, 10}, end},
		{"votes before the window and in the last block", []proto.Height{5, 10}, 0},
		{"all votes", []proto.Height{5, 6, 10}, end},
	} {
		for updateHeight := proto.Height(vwTestWindow); updateHeight < end; updateHeight++ {
			t.Run(fmt.Sprintf("%s/update at %d", tc.name, updateHeight), func(t *testing.T) {
				c := newVotingWindowChain(t, 2)
				vwApply(t, c, updateHeight, tc.voting...)
				var oldVotes uint64 // Votes at the heights from vwTestWindow to updateHeight.
				for _, h := range tc.voting {
					if h <= updateHeight {
						oldVotes++
					}
				}
				vwStoreVotes(t, c, oldVotes)
				require.Equal(t, oldVotes, vwVotes(t, c))

				vwApply(t, c, end, tc.voting...)
				assert.Equal(t, tc.approval, vwApprovalHeight(t, c))
				// The next window starts from zero.
				vwApply(t, c, end+1)
				assert.Zero(t, vwVotes(t, c))
			})
		}
	}
}

// vwStoreVotes replaces the stored vote counter of vwTestFeature at the top block.
func vwStoreVotes(t *testing.T, c *fiChain, votes uint64) {
	key := votesFeaturesKey{featureID: vwTestFeature}
	keyBytes, err := key.bytes()
	require.NoError(t, err)
	record := votesFeaturesRecord{votesNum: votes}
	recordBytes, err := record.marshalBinary()
	require.NoError(t, err)
	topID, err := c.sm.HeightToBlockID(c.height())
	require.NoError(t, err)
	require.NoError(t, c.sm.stor.hs.addNewEntry(featureVote, keyBytes, recordBytes, topID))
	require.NoError(t, c.sm.flush())
	c.sm.reset()
}

// TestNoVotingWindow checks that a blockchain without the size of the voting window works and approves nothing.
func TestNoVotingWindow(t *testing.T) {
	c := newFIChainWithOptions(t, fiChainOptions{configure: func(sets *settings.BlockchainSettings) {
		sets.FeaturesVotingPeriod = 0
		sets.VotesForFeatureActivation = 1
	}}, 1)
	vwApply(t, c, 4, 2, 3, 4)
	assert.Zero(t, vwApprovalHeight(t, c))
}

// TestProvenInferenceLowersVotesThreshold ports Scala `BlockchainUpdaterTest` "feature 27 lowers the vote threshold to
// two thirds of the window at its activation height". The window that ends at the activation height of feature 27
// already uses the new threshold, so three votes are not enough at the height 5, but they are at the height 10.
func TestProvenInferenceLowersVotesThreshold(t *testing.T) {
	const (
		feature2  = int16(settings.NG)
		feature27 = int16(settings.ProvenInference)
	)
	c := newVotingWindowChain(t, vwTestWindow-1)
	requireHeight := func(heightOf func(int16) (uint64, error), featureID int16, expected proto.Height) {
		t.Helper()
		h, err := heightOf(featureID)
		require.NoError(t, err)
		require.Equal(t, expected, h)
	}
	requireNotApproved := func(featureID int16) {
		t.Helper()
		approved, err := c.sm.IsApproved(featureID)
		require.NoError(t, err)
		require.False(t, approved)
	}
	// Heights 2-5: four votes for feature 27, three votes for feature 1.
	for _, votes := range [][]int16{
		{vwTestFeature, feature27}, {vwTestFeature, feature27}, {vwTestFeature, feature27}, {feature27},
	} {
		require.NoError(t, c.apply(c.mine(votes...)))
	}
	requireHeight(c.sm.ApprovalHeight, feature27, 5)
	requireNotApproved(vwTestFeature)

	// Heights 6-10: three votes for feature 1, two votes for feature 2.
	for _, votes := range [][]int16{{vwTestFeature, feature2}, {vwTestFeature, feature2}, nil, nil, {vwTestFeature}} {
		requireNotApproved(vwTestFeature)
		require.NoError(t, c.apply(c.mine(votes...)))
	}
	requireHeight(c.sm.ActivationHeight, feature27, 10)
	requireHeight(c.sm.ApprovalHeight, vwTestFeature, 10)
	requireNotApproved(feature2)
	// The threshold of a past height is still the old one.
	vwRequireThresholds(t, c, map[proto.Height]uint64{1: 4, 5: 4, 9: 4, 10: 3})

	vwApply(t, c, 15)
	requireHeight(c.sm.ActivationHeight, vwTestFeature, 15)
	requireNotApproved(feature2)
}

func vwRequireThresholds(t *testing.T, c *fiChain, thresholds map[proto.Height]uint64) {
	t.Helper()
	for height, expected := range thresholds {
		threshold, err := c.sm.VotesForFeatureElection(height)
		require.NoError(t, err)
		require.Equal(t, expected, threshold, "height %d", height)
	}
}

// TestVotesForFeatureElectionAtHeight uses the numbers of Scala `BlockchainApiGrpcSpec` "activation status uses the
// voting threshold at the requested height".
func TestVotesForFeatureElectionAtHeight(t *testing.T) {
	c := newVotingWindowChain(t, vwTestWindow)
	vwRequireThresholds(t, c, map[proto.Height]uint64{1: 5, 2: 5})

	genesisID, err := c.sm.HeightToBlockID(1)
	require.NoError(t, err)
	record := &activatedFeaturesRecord{activationHeight: 2}
	require.NoError(t, c.sm.stor.features.activateFeature(int16(settings.ProvenInference), record, genesisID))
	require.NoError(t, c.sm.flush())
	c.sm.reset()
	c.sm.stor.features.clearCache()

	vwApply(t, c, 2)
	vwRequireThresholds(t, c, map[proto.Height]uint64{1: 5, 2: 3})
}

// newTwoBlockWindowChain creates a chain with the voting window of two blocks and the threshold of one vote.
func newTwoBlockWindowChain(t *testing.T, preactivated ...settings.Feature) *fiChain {
	return newFIChainWithOptions(t, fiChainOptions{configure: func(sets *settings.BlockchainSettings) {
		sets.FeaturesVotingPeriod = 2
		sets.VotesForFeatureActivation = 1
		sets.DoubleFeaturesPeriodsAfterHeight = math.MaxUint64
	}}, 1, preactivated...)
}

// TestProvenInferenceSingleVoteInLastBlock ports Scala `BlockchainUpdaterTest` "feature 27 counts a single
// deciding vote in the last block of a two-block window".
func TestProvenInferenceSingleVoteInLastBlock(t *testing.T) {
	c := newTwoBlockWindowChain(t, settings.ProvenInference)
	vwApply(t, c, 2, 2)
	assert.Equal(t, proto.Height(2), vwApprovalHeight(t, c))
	vwApply(t, c, 4)
	activationHeight, err := c.sm.ActivationHeight(vwTestFeature)
	require.NoError(t, err)
	assert.Equal(t, proto.Height(4), activationHeight)
}

// TestSingleVoteBeforeProvenInference checks the old rule: with the configured threshold of one vote a feature voted
// for only in the last block of the window is not approved, but one vote in the block before it is enough.
func TestSingleVoteBeforeProvenInference(t *testing.T) {
	for _, tc := range []struct {
		name     string
		voting   []proto.Height
		approval proto.Height
	}{
		{"in the last block", []proto.Height{4}, 0},
		{"before the last block", []proto.Height{3}, 4},
		{"in the last blocks of two windows", []proto.Height{2, 4}, 0},
		{"in both blocks", []proto.Height{3, 4}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newTwoBlockWindowChain(t)
			vwApply(t, c, 6, tc.voting...)
			assert.Equal(t, tc.approval, vwApprovalHeight(t, c))
		})
	}
}

// TestVotingWindowDoubled checks the voting window after the height where its size and the threshold are doubled.
func TestVotingWindowDoubled(t *testing.T) {
	const doublingAfter = 2 * vwTestWindow
	for _, tc := range []struct {
		name     string
		voting   []proto.Height
		approval proto.Height
	}{
		{"one vote before the doubling", []proto.Height{7}, 10},
		{"one vote after the doubling", []proto.Height{12}, 0},
		{"votes in the first half of the window", []proto.Height{12, 13}, 20},
		{"votes in both halves of the window", []proto.Height{11, 20}, 20},
		{"votes in different windows", []proto.Height{20, 21}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newFIChainWithOptions(t, fiChainOptions{configure: func(sets *settings.BlockchainSettings) {
				sets.FeaturesVotingPeriod = vwTestWindow
				sets.VotesForFeatureActivation = 1
				sets.DoubleFeaturesPeriodsAfterHeight = doublingAfter
			}}, 1)
			vwApply(t, c, 30, tc.voting...)
			assert.Equal(t, tc.approval, vwApprovalHeight(t, c))
			if tc.approval == 20 {
				// The counters are not reset in the middle of the doubled window.
				votes, err := c.sm.VotesNumAtHeight(vwTestFeature, 20)
				require.NoError(t, err)
				assert.Equal(t, uint64(2), votes)
				activationHeight, err := c.sm.ActivationHeight(vwTestFeature)
				require.NoError(t, err)
				assert.Equal(t, proto.Height(30), activationHeight)
			}
		})
	}
}

// TestActivationAfterVotingWindowDoubled checks that the delay of the activation is the size of the window at the
// approval height, as in Scala `RocksDBWriter.doAppend`. A feature approved in the last window before the doubling is
// activated in the middle of the first doubled window.
func TestActivationAfterVotingWindowDoubled(t *testing.T) {
	for _, tc := range []struct {
		doublingAfter        proto.Height
		voting               []proto.Height
		approval, activation proto.Height
	}{
		{doublingAfter: 10, voting: []proto.Height{3}, approval: 5, activation: 10},
		{doublingAfter: 10, voting: []proto.Height{7}, approval: 10, activation: 15},
		{doublingAfter: 12, voting: []proto.Height{7}, approval: 10, activation: 15},
		{doublingAfter: 10, voting: []proto.Height{12, 13}, approval: 20, activation: 30},
	} {
		t.Run(fmt.Sprintf("doubling after %d, approval at %d", tc.doublingAfter, tc.approval), func(t *testing.T) {
			c := newFIChainWithOptions(t, fiChainOptions{configure: func(sets *settings.BlockchainSettings) {
				sets.FeaturesVotingPeriod = vwTestWindow
				sets.VotesForFeatureActivation = 1
				sets.DoubleFeaturesPeriodsAfterHeight = tc.doublingAfter
			}}, 1)
			checkActiveAtHeights := func() {
				t.Helper()
				for height, expected := range map[proto.Height]bool{tc.activation - 1: false, tc.activation: true} {
					active, err := c.sm.IsActiveAtHeight(vwTestFeature, height)
					require.NoError(t, err)
					assert.Equal(t, expected, active, "height %d", height)
				}
			}
			blocks := vwApply(t, c, tc.activation-1, tc.voting...)
			require.Equal(t, tc.approval, vwApprovalHeight(t, c))
			activated, err := c.sm.IsActivated(vwTestFeature)
			require.NoError(t, err)
			require.False(t, activated)
			checkActiveAtHeights() // By the approval.

			checkActivated := func() {
				t.Helper()
				activationHeight, ahErr := c.sm.ActivationHeight(vwTestFeature)
				require.NoError(t, ahErr)
				assert.Equal(t, tc.activation, activationHeight)
				checkActiveAtHeights() // By the activation.
			}
			blocks = append(blocks, vwApply(t, c, 31)...)
			checkActivated()

			// The same blocks in one batch give the same result.
			require.NoError(t, c.sm.RollbackToHeight(1, false))
			_, err = c.sm.AddDeserializedBlocks(blocks)
			require.NoError(t, err)
			checkActivated()
		})
	}
}

// TestVotingWindowBatch checks that blocks applied in one batch give the same result as the blocks applied one by one:
// the approval must see the headers and the activation of feature 27 that are not flushed yet.
func TestVotingWindowBatch(t *testing.T) {
	const (
		feature27 = int16(settings.ProvenInference)
		last      = proto.Height(8)
	)
	c := newTwoBlockWindowChain(t)
	// Feature 27 is approved at 4 and activated at 6, the only vote for feature 1 is in the last block of the window at 8.
	var blocks []*proto.Block
	for h := c.height() + 1; h <= last; h++ {
		var votes []int16
		switch h {
		case 3:
			votes = []int16{feature27}
		case last:
			votes = []int16{vwTestFeature}
		}
		b := c.mine(votes...)
		require.NoError(t, c.apply(b))
		blocks = append(blocks, b)
	}
	check := func() {
		approvalHeight, err := c.sm.ApprovalHeight(feature27)
		require.NoError(t, err)
		assert.Equal(t, proto.Height(4), approvalHeight)
		activationHeight, err := c.sm.ActivationHeight(feature27)
		require.NoError(t, err)
		assert.Equal(t, proto.Height(6), activationHeight)
		assert.Equal(t, last, vwApprovalHeight(t, c))
		assert.Equal(t, uint64(1), vwVotes(t, c))
	}
	check()

	require.NoError(t, c.sm.RollbackToHeight(1, false))
	require.Zero(t, vwApprovalHeight(t, c))
	_, err := c.sm.AddDeserializedBlocks(blocks)
	require.NoError(t, err)
	require.Equal(t, last, c.height())
	check()
}

// TestVotingWindowApprovedOnce checks that votes for an approved or pre-activated feature don't change its heights.
func TestVotingWindowApprovedOnce(t *testing.T) {
	const preactivated = int16(settings.FairPoS) // It is in the pre-activated features of the chain.
	c := newVotingWindowChain(t, 2)
	for h := c.height() + 1; h <= 3*vwTestWindow; h++ {
		require.NoError(t, c.apply(c.mine(vwTestFeature, preactivated)))
	}
	for _, tc := range []struct {
		featureID            int16
		approval, activation proto.Height
	}{
		{vwTestFeature, vwTestWindow, 2 * vwTestWindow},
		{preactivated, 1, 1},
	} {
		approvalHeight, err := c.sm.ApprovalHeight(tc.featureID)
		require.NoError(t, err)
		assert.Equal(t, tc.approval, approvalHeight, "feature %d", tc.featureID)
		activationHeight, err := c.sm.ActivationHeight(tc.featureID)
		require.NoError(t, err)
		assert.Equal(t, tc.activation, activationHeight, "feature %d", tc.featureID)
	}
}
