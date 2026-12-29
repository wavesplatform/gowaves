package state

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
)

const (
	lsTxError    = "Can't process transaction with signature from scripted account"
	lsOrderError = "Can't process order with signature from scripted account"
)

func (c *wkChain) payment(from wkAccount) proto.Transaction {
	const amount = 100
	return from.signTx(c.t, proto.NewUnsignedPayment(from.pk, c.trader.addr, amount, wkFee, c.timestamp()))
}

func (c *wkChain) exchangeWithSig(matcher wkAccount) proto.Transaction {
	ts := c.timestamp()
	orders := wkOrders{version: proto.OrderVersionV1, matcher: matcher}
	buy, ok := orders.order(c.t, c.trader, c.asset, ts, false).(*proto.OrderV1)
	require.True(c.t, ok)
	sell, ok := orders.order(c.t, c.trader, c.asset, ts, true).(*proto.OrderV1)
	require.True(c.t, ok)
	return matcher.signTx(c.t,
		proto.NewUnsignedExchangeWithSig(buy, sell, buy.Price, buy.Amount, wkFee, wkFee, wkFee, ts))
}

// TestLegacySignaturesOfScriptedAccounts checks that transactions and orders of version 1 are rejected if the account
// that signed them has a script, even if the script has no verifier. All signatures are valid and the verifier allows
// everything, Ride V6 is not active.
func TestLegacySignaturesOfScriptedAccounts(t *testing.T) {
	exchange := func(c *wkChain, v proto.OrderVersion, buyer, seller, matcher wkAccount) proto.Transaction {
		return wkOrders{version: v, buyer: buyer, seller: seller, matcher: matcher}.exchange(t, c.asset, c.timestamp())
	}
	const v1, v2 = proto.OrderVersionV1, proto.OrderVersionV2
	c := newWKChain(t)
	require.False(t, c.isRideV6Activated())
	for _, tc := range []struct {
		name string
		tx   func() proto.Transaction
		err  string
	}{
		{"transfer/verifier", func() proto.Transaction { return c.transferWithSig(c.verified) }, lsTxError},
		{"transfer/dApp without verifier", func() proto.Transaction { return c.transferWithSig(c.dApp) }, lsTxError},
		{"payment/verifier", func() proto.Transaction { return c.payment(c.verified) }, lsTxError},
		{"payment/dApp without verifier", func() proto.Transaction { return c.payment(c.dApp) }, lsTxError},
		{"exchange/verifier", func() proto.Transaction { return c.exchangeWithSig(c.verified) }, lsTxError},
		{"exchange/dApp without verifier", func() proto.Transaction { return c.exchangeWithSig(c.dApp) }, lsTxError},
		{"buy order/verifier", func() proto.Transaction {
			return exchange(c, v1, c.verified, c.trader, c.matcher)
		}, lsOrderError},
		{"sell order/verifier", func() proto.Transaction {
			return exchange(c, v1, c.trader, c.verified, c.matcher)
		}, lsOrderError},
		{"sell order/dApp without verifier", func() proto.Transaction {
			return exchange(c, v1, c.trader, c.dApp, c.matcher)
		}, lsOrderError},
		{"sell order/verifier of seller and matcher", func() proto.Transaction {
			return exchange(c, v1, c.trader, c.verified, c.verified)
		}, lsOrderError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			height := c.height()
			require.ErrorContains(t, c.validateUTX(tc.tx()), tc.err)
			require.ErrorContains(t, c.applyTxs(tc.tx()), tc.err)
			require.Equal(t, height, c.height())
		})
	}
	accepted := func() []proto.Transaction {
		return []proto.Transaction{
			c.transferWithSig(c.trader),
			c.exchangeWithSig(c.matcher),
			c.transferWaves(c.verified),
			c.transferWaves(c.dApp),
			exchange(c, v1, c.trader, c.trader, c.verified), // Only the matcher has a script, it signs with proofs.
			exchange(c, v2, c.verified, c.trader, c.matcher),
			exchange(c, v2, c.trader, c.dApp, c.matcher),
		}
	}
	for _, tx := range accepted() {
		require.NoError(t, c.validateUTX(tx))
	}
	c.mustApply(accepted()...)
	require.False(t, c.isRideV6Activated())
}
