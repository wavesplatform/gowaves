package state

import (
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const (
	noRewardVote       = int64(-1)
	decreaseRewardVote = int64(0)
)

// wavesShares returns the shares given in WAVES.
func wavesShares(miner, dao, xtnBuyback uint64) rewardShares {
	return rewardShares{miner: miner, dao: dao, xtnBuyback: xtnBuyback}.multiply(proto.PriceConstant)
}

// rewardChain is a chain of real blocks that checks the payouts of the block reward.
type rewardChain struct {
	*fiChain
	dao        chainAccount
	xtnBuyback chainAccount
	features   []featureAtHeight
}

// newRewardChain creates a chain with the genesis block only. The features with the heights 0 and 1 are activated from
// the start, the others are activated by the chain itself. Like Scala preset BlockRewardDistribution with the settings
// of adjustedDistributionSettings, it has features 14, 19 and 20 pre-activated, unless their heights are given.
// Their height is 1, as the node records it for pre-activated features, and not 0 as in Scala tests: with feature 14 at
// height 0 TotalWavesAmount ignores the boost of feature 23.
func newRewardChain(
	t *testing.T, configure func(sets *settings.BlockchainSettings), features ...featureAtHeight,
) *rewardChain {
	const activatedByChain = 2 // Any height above the genesis block makes the chain activate features itself.
	c := &rewardChain{
		dao:        newChainAccount(t, "block reward DAO"),
		xtnBuyback: newChainAccount(t, "block reward XTN buy-back"),
	}
	c.fiChain = newFIChainWithOptions(t, fiChainOptions{configure: func(sets *settings.BlockchainSettings) {
		sets.InitialBlockReward = 6 * proto.PriceConstant
		sets.BlockRewardIncrement = proto.PriceConstant / 2
		sets.BlockRewardTerm = 1000
		sets.BlockRewardTermAfter20 = 1000
		sets.BlockRewardVotingPeriod = 4
		sets.BlockRewardBoostPeriod = 1000
		sets.DAOAddress = &c.dao.addr
		sets.XTNBuybackAddress = &c.xtnBuyback.addr
		if configure != nil {
			configure(sets)
		}
	}}, activatedByChain)
	heights := map[settings.Feature]proto.Height{ //nolint:exhaustive // only relevant features
		settings.BlockReward:             1,
		settings.BlockRewardDistribution: 1,
		settings.CappedRewards:           1,
	}
	for _, f := range features {
		heights[f.feature] = f.height
	}
	genesisID, err := c.sm.HeightToBlockID(1)
	require.NoError(t, err)
	for f, height := range heights {
		if height > 1 {
			c.features = append(c.features, featureAtHeight{feature: f, height: height})
			continue
		}
		require.NoError(t, c.sm.stor.features.activateFeature(int16(f), &activatedFeaturesRecord{height}, genesisID))
	}
	require.NoError(t, c.sm.flush())
	return c
}

func (c *rewardChain) balances() rewardShares {
	balance := func(a chainAccount) uint64 {
		b, err := c.sm.WavesBalance(proto.NewRecipientFromAddress(a.addr))
		require.NoError(c.t, err)
		return b
	}
	return rewardShares{miner: balance(c.miner), dao: balance(c.dao), xtnBuyback: balance(c.xtnBuyback)}
}

// append applies the next block with the reward vote and returns the payouts of the block.
func (c *rewardChain) append(vote int64) rewardShares {
	parentHeight := c.height()
	parentID, err := c.sm.HeightToBlockID(parentHeight)
	require.NoError(c.t, err)
	for _, f := range c.features {
		if f.height == parentHeight+1 { // A feature is activated at the next height after its approval.
			r := &approvedFeaturesRecord{approvalHeight: parentHeight}
			require.NoError(c.t, c.sm.stor.features.approveFeature(int16(f.feature), r, parentID))
		}
	}
	require.NoError(c.t, c.sm.flush())

	before := c.balances()
	b := c.mine()
	b.RewardVote = vote
	c.sign(b, c.miner)
	require.NoError(c.t, c.apply(b))
	after := c.balances()
	return rewardShares{
		miner:      after.miner - before.miner,
		dao:        after.dao - before.dao,
		xtnBuyback: after.xtnBuyback - before.xtnBuyback,
	}
}

// appendUpTo applies blocks without votes until the chain reaches the height.
func (c *rewardChain) appendUpTo(height proto.Height) {
	for c.height() < height {
		c.append(noRewardVote)
	}
}

func (c *rewardChain) requirePayouts(vote int64, expected rewardShares) {
	c.t.Helper()
	actual := c.append(vote)
	require.Equal(c.t, expected, actual, "height %d", c.height())
}

func (c *rewardChain) requireReward(height proto.Height, expected uint64) {
	c.t.Helper()
	reward, err := c.sm.RewardAtHeight(height)
	require.NoError(c.t, err)
	require.Equal(c.t, expected, reward, "height %d", height)
}

func (c *rewardChain) totalAmount(height proto.Height) uint64 {
	amount, err := c.sm.TotalWavesAmount(height)
	require.NoError(c.t, err)
	return amount
}

// TestFeature27RewardWithFeature26 ports the test "pays 20 DAO, 8 miner and 2 XTN regardless of feature 26 activation
// order" of Scala BlockRewardSpec.
func TestFeature27RewardWithFeature26(t *testing.T) {
	const notActivated = proto.Height(math.MaxUint64)
	for _, height26 := range []proto.Height{notActivated, 6, 8, 9} {
		t.Run(fmt.Sprintf("feature 26 at %d", height26), func(t *testing.T) {
			c := newRewardChain(t, nil,
				featureAtHeight{settings.BoostBlockReward, 5},
				featureAtHeight{settings.ProvenInference, 8},
				featureAtHeight{settings.AdjustedBlockRewardDistribution, height26},
			)
			c.appendUpTo(7)
			amount := c.totalAmount(7)
			for range 2 { // The second pass repeats the activation after a rollback.
				c.requirePayouts(noRewardVote, wavesShares(8, 20, 2))
				c.requirePayouts(noRewardVote, wavesShares(8, 20, 2))
				require.Equal(t, amount+60*proto.PriceConstant, c.totalAmount(9))
				c.requireReward(9, 30*proto.PriceConstant)
				require.NoError(t, c.sm.RollbackToHeight(7, false))
				require.Equal(t, amount, c.totalAmount(7))
			}
		})
	}
}

// TestFeature27RewardStaysVotable ports the test "keeps voted rewards when feature 26 activates later and splits the
// remainder 10 to 1" of Scala BlockRewardSpec.
func TestFeature27RewardStaysVotable(t *testing.T) {
	c := newRewardChain(t, func(sets *settings.BlockchainSettings) {
		sets.BlockRewardTerm = 5
		sets.BlockRewardTermAfter20 = 5
		sets.BlockRewardIncrement = 11 * proto.PriceConstant
	},
		featureAtHeight{settings.BlockReward, 0}, // Reward terms are counted from this height, 0 is the height of Scala.
		featureAtHeight{settings.ProvenInference, 0},
		featureAtHeight{settings.AdjustedBlockRewardDistribution, 11},
	)
	for c.height() < 5 {
		c.requirePayouts(noRewardVote, wavesShares(8, 20, 2))
	}
	for c.height() < 9 {
		c.requirePayouts(decreaseRewardVote, wavesShares(8, 20, 2))
	}
	c.requirePayouts(noRewardVote, wavesShares(8, 10, 1))
	c.requirePayouts(noRewardVote, wavesShares(8, 10, 1))
	c.requireReward(11, 19*proto.PriceConstant)
}

// TestFeature27RewardAfterXTNBuybackCeases ports the test "gives the XTN share to the miner after buyback ceases" of
// Scala BlockRewardSpec.
func TestFeature27RewardAfterXTNBuybackCeases(t *testing.T) {
	c := newRewardChain(t, func(sets *settings.BlockchainSettings) {
		sets.MinXTNBuyBackPeriod = 0
	},
		featureAtHeight{settings.XTNBuyBackCessation, 0},
		featureAtHeight{settings.ProvenInference, 2},
		featureAtHeight{settings.AdjustedBlockRewardDistribution, 8},
	)
	c.requirePayouts(noRewardVote, wavesShares(10, 20, 0))
	c.requireReward(2, 30*proto.PriceConstant)
}

// TestFeature27ResetOverridesVote checks that the vote result of the activation height is discarded.
func TestFeature27ResetOverridesVote(t *testing.T) {
	c := newRewardChain(t, func(sets *settings.BlockchainSettings) {
		sets.BlockRewardTerm = 5
		sets.BlockRewardTermAfter20 = 5
	}, featureAtHeight{settings.ProvenInference, 10})
	c.appendUpTo(5)
	for c.height() < 9 {
		c.requirePayouts(decreaseRewardVote, wavesShares(2, 2, 2))
	}
	c.requirePayouts(noRewardVote, wavesShares(8, 20, 2))
	c.requireReward(9, 6*proto.PriceConstant)
	c.requireReward(10, 30*proto.PriceConstant)
}

// TestFeature27WithoutDistributionFeatures checks that the reset and the split don't need features 19 and 20.
func TestFeature27WithoutDistributionFeatures(t *testing.T) {
	const notActivated = proto.Height(math.MaxUint64)
	c := newRewardChain(t, nil,
		featureAtHeight{settings.BlockRewardDistribution, notActivated},
		featureAtHeight{settings.CappedRewards, notActivated},
		featureAtHeight{settings.ProvenInference, 4},
	)
	amount := c.totalAmount(1)
	c.requirePayouts(noRewardVote, wavesShares(6, 0, 0))
	c.requirePayouts(noRewardVote, wavesShares(6, 0, 0))
	c.requirePayouts(noRewardVote, wavesShares(8, 20, 2))
	c.requirePayouts(noRewardVote, wavesShares(8, 20, 2))
	c.requireReward(3, 6*proto.PriceConstant)
	c.requireReward(4, 30*proto.PriceConstant)
	assert.Equal(t, amount+72*proto.PriceConstant, c.totalAmount(5))
}

// TestRewardResetInsideVotingPeriod checks that the votes given before the reset of the reward are compared with the
// new reward, like in Scala BlockchainUpdaterImpl.computeNextReward. The voting period is 6..9, the threshold is 3.
func TestRewardResetInsideVotingPeriod(t *testing.T) {
	const increment = 11 * proto.PriceConstant
	for _, test := range []struct {
		feature settings.Feature
		vote    int64 // Above the initial reward of 6 WAVES and below the reward after the reset.
		reward  uint64
	}{
		{settings.AdjustedBlockRewardDistribution, 10 * proto.PriceConstant, adjustedFullReward},
		{settings.ProvenInference, 20 * proto.PriceConstant, feature27FullReward},
	} {
		for _, height := range []proto.Height{6, 7, 8, 9} {
			t.Run(fmt.Sprintf("feature %d at %d", test.feature, height), func(t *testing.T) {
				c := newRewardChain(t, func(sets *settings.BlockchainSettings) {
					sets.BlockRewardTerm = 5
					sets.BlockRewardTermAfter20 = 5
					sets.BlockRewardIncrement = increment
				},
					featureAtHeight{settings.BlockReward, 0}, // Reward terms are counted from this height.
					featureAtHeight{test.feature, height},
				)
				c.appendUpTo(5)
				for range 2 { // The second pass repeats the voting after a rollback.
					for c.height() < 9 {
						c.append(test.vote)
						h := c.height()
						expected := proto.RewardVotes{Decrease: uint32(h - 5)} // #nosec G115: small heights.
						if h < height {
							expected = proto.RewardVotes{Increase: uint32(h - 5)} // #nosec G115: small heights.
						}
						votes, err := c.sm.RewardVotes(h)
						require.NoError(t, err)
						require.Equal(t, expected, votes, "height %d", h)
					}
					c.requireReward(9, test.reward)
					c.append(noRewardVote)
					c.requireReward(10, test.reward-increment)
					require.NoError(t, c.sm.RollbackToHeight(5, false))
				}
			})
		}
	}
}

// TestFeature27BlockWithoutVote checks that a block without a vote doesn't erase the other votes of the voting period.
func TestFeature27BlockWithoutVote(t *testing.T) {
	c := newRewardChain(t, func(sets *settings.BlockchainSettings) {
		sets.BlockRewardTerm = 5
		sets.BlockRewardTermAfter20 = 5
		sets.BlockRewardIncrement = 11 * proto.PriceConstant
	},
		featureAtHeight{settings.BlockReward, 0}, // Reward terms are counted from this height.
		featureAtHeight{settings.ProvenInference, 0},
	)
	c.appendUpTo(5)
	for _, vote := range []int64{decreaseRewardVote, decreaseRewardVote, noRewardVote, decreaseRewardVote} {
		c.requirePayouts(vote, wavesShares(8, 20, 2))
	}
	c.requirePayouts(noRewardVote, wavesShares(8, 10, 1))
	c.requireReward(10, 19*proto.PriceConstant)
}

// TestRewardVotesOfPreviousVersion checks that the result of the voting doesn't depend on the stored counters of
// votes. The previous version of the node erased the counters at a block without a vote, and the node can be updated
// before the end of the voting period.
func TestRewardVotesOfPreviousVersion(t *testing.T) {
	const updateHeight = 8 // The voting period is 6..9, the threshold is 3.
	c := newRewardChain(t, func(sets *settings.BlockchainSettings) {
		sets.BlockRewardTerm = 5
		sets.BlockRewardTermAfter20 = 5
		sets.BlockRewardIncrement = 11 * proto.PriceConstant
	},
		featureAtHeight{settings.BlockReward, 0}, // Reward terms are counted from this height.
		featureAtHeight{settings.ProvenInference, 0},
	)
	c.appendUpTo(5)
	c.append(decreaseRewardVote)
	c.append(decreaseRewardVote)
	c.append(noRewardVote)
	id, err := c.sm.HeightToBlockID(updateHeight)
	require.NoError(t, err)
	require.NoError(t, c.sm.stor.monetaryPolicy.saveVotes(zeroVotesRecord(), id, updateHeight))
	require.NoError(t, c.sm.flush())
	c.append(decreaseRewardVote)
	for range 2 { // The second pass repeats the end of the term after a rollback.
		c.requirePayouts(noRewardVote, wavesShares(8, 10, 1))
		c.requireReward(10, 19*proto.PriceConstant)
		require.NoError(t, c.sm.RollbackToHeight(9, false))
	}
}

// TestRewardVotesBeforeCappedRewardsActivation checks that the shorter reward term of feature 20 is not used for the
// last block before its activation. Scala BlockchainUpdaterImpl.computeNextReward checks the feature at the current
// height.
func TestRewardVotesBeforeCappedRewardsActivation(t *testing.T) {
	const (
		increaseRewardVote = int64(100 * proto.PriceConstant)
		increment          = proto.PriceConstant
		initial            = 6 * proto.PriceConstant
	)
	for _, test := range []struct {
		activation proto.Height
		expected   uint64
	}{
		{activation: 15, expected: initial},             // The end of a term of 5 blocks, but not of 10 blocks.
		{activation: 20, expected: initial + increment}, // The end of both terms.
	} {
		t.Run(fmt.Sprintf("feature 20 at height %d", test.activation), func(t *testing.T) {
			c := newRewardChain(t, func(sets *settings.BlockchainSettings) {
				sets.BlockRewardTerm = 10
				sets.BlockRewardTermAfter20 = 5
				sets.BlockRewardIncrement = increment
			},
				featureAtHeight{settings.BlockReward, 0}, // Reward terms are counted from this height.
				featureAtHeight{settings.CappedRewards, test.activation},
			)
			c.appendUpTo(test.activation - 5)
			for range 4 {
				c.append(increaseRewardVote)
			}
			c.append(noRewardVote)
			c.requireReward(test.activation, test.expected)
		})
	}
}

// TestScriptBlockRewards checks the rewards given to Ride scripts against Scala WavesEnvironment.toBlockInfo: the
// thirds of the reward are reported until the activation of feature 20, whatever is paid.
func TestScriptBlockRewards(t *testing.T) {
	const notActivated = proto.Height(math.MaxUint64)
	requireRewards := func(t *testing.T, c *rewardChain, height proto.Height, expected rewardShares) {
		t.Helper()
		info, err := c.sm.NewestBlockInfoByHeight(height)
		require.NoError(t, err)
		rewards := proto.Rewards{
			proto.NewReward(c.miner.addr, expected.miner),
			proto.NewReward(c.dao.addr, expected.dao),
			proto.NewReward(c.xtnBuyback.addr, expected.xtnBuyback),
		}
		require.Equal(t, rewards.Sorted(), info.Rewards, "height %d", height)
	}
	t.Run("without feature 19", func(t *testing.T) {
		c := newRewardChain(t, nil,
			featureAtHeight{settings.BlockRewardDistribution, notActivated},
			featureAtHeight{settings.CappedRewards, notActivated},
			featureAtHeight{settings.ProvenInference, 2},
		)
		c.requirePayouts(noRewardVote, wavesShares(8, 20, 2))
		info, err := c.sm.NewestBlockInfoByHeight(2)
		require.NoError(t, err)
		require.Empty(t, info.Rewards)
	})
	t.Run("feature 20 after feature 27", func(t *testing.T) {
		c := newRewardChain(t, nil,
			featureAtHeight{settings.BlockRewardDistribution, 3},
			featureAtHeight{settings.BoostBlockReward, 4},
			featureAtHeight{settings.ProvenInference, 5},
			featureAtHeight{settings.CappedRewards, 6},
		)
		c.requirePayouts(noRewardVote, wavesShares(6, 0, 0))
		c.requirePayouts(noRewardVote, wavesShares(2, 2, 2))
		c.requirePayouts(noRewardVote, wavesShares(20, 20, 20))
		c.requirePayouts(noRewardVote, wavesShares(8, 20, 2))
		requireRewards(t, c, 2, wavesShares(2, 2, 2)) // Feature 19 is not checked at the height of the block.
		requireRewards(t, c, 3, wavesShares(2, 2, 2))
		requireRewards(t, c, 4, wavesShares(2, 2, 2)) // The boost is ignored.
		requireRewards(t, c, 5, wavesShares(10, 10, 10))

		c.requirePayouts(noRewardVote, wavesShares(8, 20, 2))
		requireRewards(t, c, 3, wavesShares(2, 2, 2))
		requireRewards(t, c, 4, wavesShares(20, 20, 20))
		requireRewards(t, c, 5, wavesShares(8, 20, 2))
		requireRewards(t, c, 6, wavesShares(8, 20, 2))
	})
}

// TestRewardVotingPeriodEqualToTerm checks that every voting period starts without the votes of the previous one, even
// if there are no blocks between the periods. The voting periods are 1..5, 6..10 and so on, the threshold is 3.
func TestRewardVotingPeriodEqualToTerm(t *testing.T) {
	const increment = 11 * proto.PriceConstant
	newChain := func(t *testing.T, height27 proto.Height) *rewardChain {
		return newRewardChain(t, func(sets *settings.BlockchainSettings) {
			sets.BlockRewardTerm = 5
			sets.BlockRewardTermAfter20 = 5
			sets.BlockRewardVotingPeriod = 5
			sets.BlockRewardIncrement = increment
		}, featureAtHeight{settings.ProvenInference, height27})
	}
	requireVotes := func(t *testing.T, c *rewardChain, expected proto.RewardVotes) {
		votes, err := c.sm.RewardVotes(c.height())
		require.NoError(t, err)
		require.Equal(t, expected, votes, "height %d", c.height())
	}
	t.Run("votes are counted once", func(t *testing.T) {
		c := newChain(t, 1)
		c.appendUpTo(5)
		for c.height() < 10 {
			c.append(decreaseRewardVote)
		}
		requireVotes(t, c, proto.RewardVotes{Decrease: 5})
		for c.height() < 22 {
			c.append(noRewardVote)
			requireVotes(t, c, proto.RewardVotes{})
			c.requireReward(c.height(), feature27FullReward-increment)
		}
	})
	t.Run("reset at the start of the period", func(t *testing.T) {
		c := newChain(t, 11)
		c.appendUpTo(5)
		for c.height() < 10 {
			c.append(20 * proto.PriceConstant) // Above the initial reward of 6 WAVES.
		}
		requireVotes(t, c, proto.RewardVotes{Increase: 5})
		for c.height() < 17 {
			c.append(noRewardVote)
			requireVotes(t, c, proto.RewardVotes{})
			c.requireReward(c.height(), feature27FullReward)
		}
	})
}

// TestFeature27FirstReward checks that the first block reward is 30 WAVES if feature 27 is already activated, and that
// the reward of the settings is never paid or counted.
func TestFeature27FirstReward(t *testing.T) {
	for _, test := range []struct {
		height14, height27, firstRewarded proto.Height
	}{
		{height14: 1, height27: 1, firstRewarded: 2},
		{height14: 1, height27: 2, firstRewarded: 2},
		{height14: 4, height27: 1, firstRewarded: 4},
		{height14: 4, height27: 3, firstRewarded: 4},
		{height14: 4, height27: 4, firstRewarded: 4},
	} {
		t.Run(fmt.Sprintf("feature 14 at %d, feature 27 at %d", test.height14, test.height27), func(t *testing.T) {
			c := newRewardChain(t, nil,
				featureAtHeight{settings.BlockReward, test.height14},
				featureAtHeight{settings.CappedRewards, test.height14}, // Not supported before feature 14.
				featureAtHeight{settings.ProvenInference, test.height27},
			)
			amount := c.totalAmount(1)
			for h := proto.Height(2); h <= test.firstRewarded+1; h++ {
				if h < test.firstRewarded {
					c.requirePayouts(noRewardVote, rewardShares{})
					c.requireReward(h, 0)
				} else {
					c.requirePayouts(noRewardVote, wavesShares(8, 20, 2))
					c.requireReward(h, 30*proto.PriceConstant)
					amount += 30 * proto.PriceConstant
				}
				assert.Equal(t, amount, c.totalAmount(h), "height %d", h)
			}
		})
	}
}

// TestFeature27TotalWavesAmountWithBoost checks that the reward and the total amount are boosted by feature 23 only
// before the activation of feature 27.
func TestFeature27TotalWavesAmountWithBoost(t *testing.T) {
	c := newRewardChain(t, nil,
		featureAtHeight{settings.BoostBlockReward, 5},
		featureAtHeight{settings.ProvenInference, 8},
	)
	expected := c.totalAmount(1)
	rewards := []uint64{6, 6, 6, 60, 60, 60, 30, 30, 30} // Rewards of heights from 2 to 10 in WAVES.
	c.appendUpTo(proto.Height(len(rewards)) + 1)
	for i, reward := range rewards {
		height := proto.Height(i) + 2
		c.requireReward(height, reward*proto.PriceConstant)
		expected += reward * proto.PriceConstant
		assert.Equal(t, expected, c.totalAmount(height), "height %d", height)
	}
}

func TestRewardBoostFeatureInfoWithProvenInference(t *testing.T) {
	const (
		boostActivationHeight = proto.Height(100)
		boostPeriod           = uint64(50) // The boost covers heights 100..149.
		height                = proto.Height(200)
		notActivated          = proto.Height(math.MaxUint64)
	)
	sets := settings.MustMainNetSettings()
	sets.BlockRewardBoostPeriod = boostPeriod
	for _, test := range []struct {
		name                        string
		height26, height27          proto.Height
		expectedFirst, expectedLast proto.Height
	}{
		{"not activated", notActivated, notActivated, 100, 149},
		{"after the boost period", notActivated, 160, 100, 149},
		{"cuts the boost period short", notActivated, 120, 100, 119},
		{"at the first boosted block", notActivated, 100, 0, 0},
		{"before the boost", notActivated, 50, 0, 0},
		{"before feature 26", 130, 120, 100, 119},
		{"after feature 26", 110, 120, 100, 109},
		{"activated later than the requested height", notActivated, 201, 100, 149},
	} {
		t.Run(test.name, func(t *testing.T) {
			heights := map[settings.Feature]proto.Height{ //nolint:exhaustive // only relevant features
				settings.BoostBlockReward:                boostActivationHeight,
				settings.AdjustedBlockRewardDistribution: test.height26,
				settings.ProvenInference:                 test.height27,
			}
			mf := NewMockFeaturesState(t)
			mf.EXPECT().isActivatedAtHeight(mock.Anything, mock.Anything).RunAndReturn(
				func(featureID int16, h uint64) bool { return h >= heights[settings.Feature(featureID)] })
			mf.EXPECT().activationHeight(mock.Anything).RunAndReturn(
				func(featureID int16) (uint64, error) { return heights[settings.Feature(featureID)], nil })
			first, last, err := rewardBoostFeatureInfo(height, mf, sets)
			require.NoError(t, err)
			assert.Equal(t, test.expectedFirst, first)
			assert.Equal(t, test.expectedLast, last)
		})
	}
}
