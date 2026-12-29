package state

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
)

const rbVerifier = `
	{-# STDLIB_VERSION 5 #-}
	{-# CONTENT_TYPE EXPRESSION #-}
	{-# SCRIPT_TYPE ACCOUNT #-}
	true`

// checkRBWithoutScript checks that the signatures of the account are verified and that it can use version 1.
func (c *wkChain) checkRBWithoutScript(t *testing.T, a wkAccount) {
	t.Helper()
	forged := a.withBrokenSignature()
	order := func(seller wkAccount) proto.Transaction {
		return wkOrders{version: proto.OrderVersionV3, buyer: c.trader, seller: seller, matcher: c.verified}.
			exchange(t, c.asset, c.timestamp())
	}
	height := c.height()
	require.Error(t, c.applyTxs(c.transferWaves(forged)), "forged transfer")
	require.Error(t, c.applyTxs(order(forged)), "forged order")
	require.Equal(t, height, c.height())
	c.mustApply(c.transferWithSig(a), c.transferWaves(a))
}

// TestScriptOfRejectedBlock checks that a script set in a rejected block is forgotten together with the block.
// Otherwise, the account is taken for a scripted one: its signatures are not verified, so anyone can spend its funds.
func TestScriptOfRejectedBlock(t *testing.T) {
	t.Run("forged SetScript", func(t *testing.T) {
		c := newWKChain(t)
		height := c.height()
		require.ErrorContains(t, c.applyTxs(c.setScript(c.matcher.withBrokenSignature(), rbVerifier)),
			"signature verification failed")
		require.Equal(t, height, c.height())
		c.checkRBWithoutScript(t, c.matcher)
	})
	t.Run("valid SetScript in a block with another invalid transaction", func(t *testing.T) {
		c := newWKChain(t)
		height := c.height()
		require.ErrorContains(t, c.applyTxs(
			c.setScript(c.matcher, rbVerifier), c.transferWaves(c.trader.withBrokenSignature()),
		), "signature verification failed")
		require.Equal(t, height, c.height())
		c.checkRBWithoutScript(t, c.matcher)
	})
}

// TestFeatureActivationOfRejectedBlocks checks that a feature activated by a rejected batch of blocks is not active
// after it, and that the next blocks follow the rules without the feature.
func TestFeatureActivationOfRejectedBlocks(t *testing.T) {
	const start = wkActivationHeight - 2
	c := newWKChain(t)
	c.advanceTo(wkActivationHeight + 1)
	require.True(t, c.isRideV6Activated())
	var blocks []*proto.Block
	for h := start + 1; h <= c.height(); h++ {
		b, err := c.sm.BlockByHeight(h)
		require.NoError(t, err)
		blocks = append(blocks, b)
	}
	require.NoError(t, c.sm.RollbackToHeight(start, false))
	require.False(t, c.isRideV6Activated())

	last := blocks[len(blocks)-1] // Ride V6 is activated by the blocks before this one.
	last.BlockSignature = crypto.Signature{1, 2, 3}
	require.NoError(t, last.GenerateBlockID(proto.CustomNetScheme))
	_, err := c.sm.AddDeserializedBlocks(blocks)
	require.Error(t, err)
	require.EqualValues(t, start, c.height())

	require.False(t, c.isRideV6Activated())
	c.mustApply(c.transferWaves(c.weak)) // Weak keys are denied by Ride V6.
}
