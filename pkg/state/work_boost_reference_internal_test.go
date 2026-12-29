package state

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const (
	wbReferenceFirst  = 1000 * wbChainWaves
	wbReferenceSecond = 2000 * wbChainWaves
)

// wbReferenceChain is a chain at the last height of the first generation period. The registry has recorded a quarter
// of the work for the first generator and the rest for the second one. There are no commitments for the next period.
type wbReferenceChain struct {
	*fiChain
	registry chainAccount
	first    chainAccount
	second   chainAccount
}

func newWBReferenceChain(t *testing.T) *wbReferenceChain {
	c := newWBReferenceChainWithoutWork(t)
	require.NoError(t, c.apply(c.mineBlock(blockTemplate{miner: c.miner, transactions: c.work(1, 3)})))
	c.advanceToPeriodEnd()
	return c
}

func (c *wbReferenceChain) advanceToPeriodEnd() {
	for c.height() < wbChainPeriodEnd {
		require.NoError(c.t, c.apply(c.mine()))
	}
}

// newWBReferenceChainWithoutWork starts the chain without the recorded work and leaves it at its start.
func newWBReferenceChainWithoutWork(t *testing.T) *wbReferenceChain {
	c := &wbReferenceChain{
		registry: newChainAccount(t, "registry"),
		first:    newChainAccount(t, "first"),
		second:   newChainAccount(t, "second"),
	}
	c.fiChain = newFIChainWithOptions(t, fiChainOptions{
		configure: func(sets *settings.BlockchainSettings) {
			sets.GenerationPeriod = workBoostTestPeriod
			sets.HearthRegistryAddress = &c.registry.addr
			sets.PreactivatedFeatures = append(sets.PreactivatedFeatures, int16(settings.DataTransaction))
		},
		balances: map[proto.WavesAddress]uint64{
			c.registry.addr: 10 * wbChainWaves,
			c.first.addr:    wbReferenceFirst,
			c.second.addr:   wbReferenceSecond,
		},
	}, 1, settings.SmallerMinimalGeneratingBalance, settings.DeterministicFinality, settings.ProvenInference)
	return c
}

// work returns the transaction that writes the entries of the first period.
func (c *wbReferenceChain) work(first, second int64) proto.Transactions {
	top, err := c.sm.HeaderByHeight(c.height())
	require.NoError(c.t, err)
	tx := proto.NewUnsignedDataWithProofs(2, c.registry.pk, proto.PriceConstant/100, top.Timestamp)
	tx.Entries = proto.DataEntries{
		&proto.IntegerDataEntry{Key: "work:1:" + c.first.addr.String(), Value: first},
		&proto.IntegerDataEntry{Key: "work:1:" + c.second.addr.String(), Value: second},
		&proto.IntegerDataEntry{Key: "work:total:1", Value: first + second},
	}
	require.NoError(c.t, tx.Sign(c.sets.AddressSchemeCharacter, c.registry.sk))
	return proto.Transactions{tx}
}

// TestWorkBoostIsReadAtReference checks that the generator of a block is boosted by the work recorded at the reference
// of the block. The consensus rules are checked after the block is applied, and in a batch after all its blocks are,
// so the state already has the later changes of the entries at that moment.
func TestWorkBoostIsReadAtReference(t *testing.T) {
	const boosted = wbReferenceFirst * 3 / 2
	t.Run("work added by the block itself doesn't count", func(t *testing.T) {
		c := newWBReferenceChain(t)
		early := c.mineBlock(blockTemplate{miner: c.first, balance: 3 * wbReferenceFirst, transactions: c.work(4, 0)})
		require.ErrorContains(t, c.apply(early), "less than min valid timestamp")
		require.Equal(t, wbChainPeriodEnd, c.height())
	})
	t.Run("the first work added by the block itself doesn't count", func(t *testing.T) {
		c := newWBReferenceChainWithoutWork(t)
		c.advanceToPeriodEnd()
		early := c.mineBlock(blockTemplate{miner: c.first, balance: 3 * wbReferenceFirst, transactions: c.work(4, 0)})
		require.ErrorContains(t, c.apply(early), "less than min valid timestamp")
		require.Equal(t, wbChainPeriodEnd, c.height())
		b := c.mineBlock(blockTemplate{miner: c.first, balance: wbReferenceFirst, transactions: c.work(4, 0)})
		require.NoError(t, c.apply(b))
		require.Equal(t, wbChainPeriodEnd+1, c.height())
	})
	t.Run("work removed by the block itself counts", func(t *testing.T) {
		c := newWBReferenceChain(t)
		b := c.mineBlock(blockTemplate{miner: c.first, balance: boosted, transactions: c.work(0, 4)})
		require.NoError(t, c.apply(b))
		require.Equal(t, wbChainPeriodEnd+1, c.height())
	})
	t.Run("work removed by the next block of a batch counts", func(t *testing.T) {
		c := newWBReferenceChain(t)
		b1 := c.mineBlock(blockTemplate{miner: c.first, balance: boosted})
		require.NoError(t, c.apply(b1))
		b2 := c.mineBlock(blockTemplate{miner: c.miner, transactions: c.work(0, 4)})
		require.NoError(t, c.apply(b2))
		require.NoError(t, c.sm.RollbackToHeight(wbChainPeriodEnd, false))

		_, err := c.sm.AddDeserializedBlocks([]*proto.Block{b1, b2})
		require.NoError(t, err)
		require.Equal(t, wbChainPeriodEnd+2, c.height())
	})
}

// TestWorkBoostAtPastHeight checks that a later change of the entries doesn't change the balances at the heights
// before it, including the balance of a challenged generator that is added to the balance of its challenger.
func TestWorkBoostAtPastHeight(t *testing.T) {
	c := newWBReferenceChain(t)
	require.NoError(t, c.apply(c.mineBlock(blockTemplate{miner: c.miner, transactions: c.work(4, 0)})))
	for _, tc := range []struct {
		height        proto.Height
		first, second uint64
	}{
		{wbChainPeriodEnd, wbReferenceFirst * 3 / 2, wbReferenceSecond * 5 / 2},
		{wbChainPeriodEnd + 1, wbReferenceFirst * 3, wbReferenceSecond},
	} {
		first, err := c.sm.GeneratingBalance(proto.NewRecipientFromAddress(c.first.addr), tc.height)
		require.NoError(t, err)
		assert.Equal(t, tc.first, first, "height %d", tc.height)
		challenging, err := c.sm.NewestMinerGeneratingBalance(&proto.BlockHeader{
			GeneratorPublicKey: c.first.pk,
			ChallengedHeader:   &proto.ChallengedHeader{GeneratorPublicKey: c.second.pk},
		}, tc.height)
		require.NoError(t, err)
		assert.Equal(t, tc.first+tc.second, challenging, "height %d", tc.height)
	}
}
