package state

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

// TestWorkBoostOfChallengingBlock ports the test "boosts both the challenging and the challenged miner of
// a challenging block" of Scala WorkBoostTest. The delay of the challenging block is calculated here from the expected
// balance, so the block is valid only if the node boosts each of the balances before it adds them.
func TestWorkBoostOfChallengingBlock(t *testing.T) {
	const (
		firstBalance  = 1000 * wbChainWaves
		secondBalance = 2000 * wbChainWaves
		expected      = firstBalance*3/2 + secondBalance*5/2
	)
	registry := newChainAccount(t, "registry")
	first := newChainAccount(t, "first")
	second := newChainAccount(t, "second")
	c := newFIChainWithOptions(t, fiChainOptions{
		configure: func(sets *settings.BlockchainSettings) {
			sets.GenerationPeriod = workBoostTestPeriod
			sets.HearthRegistryAddress = &registry.addr
			// Blocks have state hashes and may be challenged only after the first generation period.
			sets.LightNodeBlockFieldsAbsenceInterval = wbChainPeriodEnd
			sets.PreactivatedFeatures = append(sets.PreactivatedFeatures, int16(settings.DataTransaction))
		},
		balances: map[proto.WavesAddress]uint64{
			registry.addr: 10 * wbChainWaves,
			first.addr:    firstBalance,
			second.addr:   secondBalance,
		},
	}, 1, settings.SmallerMinimalGeneratingBalance, settings.LightNode, settings.DeterministicFinality,
		settings.ProvenInference)

	parent, err := c.sm.HeaderByHeight(1)
	require.NoError(t, err)
	work := proto.NewUnsignedDataWithProofs(2, registry.pk, proto.PriceConstant/100, parent.Timestamp)
	work.Entries = proto.DataEntries{
		&proto.IntegerDataEntry{Key: "work:1:" + first.addr.String(), Value: 1},
		&proto.IntegerDataEntry{Key: "work:1:" + second.addr.String(), Value: 3},
		&proto.IntegerDataEntry{Key: "work:total:1", Value: 4},
	}
	require.NoError(t, work.Sign(c.sets.AddressSchemeCharacter, registry.sk))
	require.NoError(t, c.apply(c.mineBlock(blockTemplate{miner: c.miner, transactions: proto.Transactions{work}})))
	for c.height() < wbChainPeriodEnd {
		require.NoError(t, c.apply(c.mine()))
	}

	// The second generator makes a block with a wrong state hash.
	wrongHash := crypto.MustFastHash([]byte("wrong state hash"))
	challenged := c.mineBlock(blockTemplate{miner: second, balance: secondBalance * 5 / 2, stateHash: &wrongHash})
	require.ErrorIs(t, c.apply(challenged), errBlockSnapshotStateHashMismatch)
	require.Equal(t, wbChainPeriodEnd, c.height())

	// The first one challenges it.
	challenge := func(balance uint64) *proto.Block {
		b := c.mineBlock(blockTemplate{miner: first, balance: balance, challenged: &proto.ChallengedHeader{
			Timestamp:          challenged.Timestamp,
			NxtConsensus:       challenged.NxtConsensus,
			Features:           challenged.Features,
			GeneratorPublicKey: challenged.GeneratorPublicKey,
			RewardVote:         challenged.RewardVote,
			StateHash:          challenged.StateHash,
			BlockSignature:     challenged.BlockSignature,
		}})
		stateHash, shErr := c.sm.CreateNextSnapshotHash(b)
		require.NoError(t, shErr)
		b.StateHash = &stateHash
		c.sign(b, first)
		return b
	}
	challenging := challenge(expected)
	require.Less(t, challenging.Timestamp, challenge(firstBalance*3/2+secondBalance).Timestamp)
	require.Less(t, challenging.Timestamp, challenge(firstBalance+secondBalance*5/2).Timestamp)

	// A block of a greater balance is made too early.
	require.ErrorContains(t, c.apply(challenge(3*(firstBalance+secondBalance))), "less than min valid timestamp")
	require.Equal(t, wbChainPeriodEnd, c.height())

	require.NoError(t, c.apply(challenging))
	require.Equal(t, wbChainPeriodEnd+1, c.height())
	top := c.sm.TopBlock()
	require.Equal(t, challenging.BlockID(), top.BlockID())
	_, ok := top.GetChallengedHeader()
	require.True(t, ok)
	// The balance at the reference is the same after the block is applied, but the challenged generator has lost its own.
	balance, err := c.sm.NewestMinerGeneratingBalance(&top.BlockHeader, wbChainPeriodEnd)
	require.NoError(t, err)
	assert.Equal(t, expected, balance)
	for _, tc := range []struct {
		generator chainAccount
		expected  uint64
	}{{first, firstBalance * 3 / 2}, {second, 0}} {
		gb, gbErr := c.sm.GeneratingBalance(proto.NewRecipientFromAddress(tc.generator.addr), wbChainPeriodEnd+1)
		require.NoError(t, gbErr)
		assert.Equal(t, tc.expected, gb)
	}
}
