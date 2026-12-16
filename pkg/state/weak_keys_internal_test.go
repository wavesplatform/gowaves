package state

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"testing"

	"github.com/btcsuite/btcd/btcec/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/cryptotest"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/compiler"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const (
	wkVotingPeriod     = 3
	wkActivationHeight = proto.Height(2 * wkVotingPeriod) // Ride V6 is approved at the end of the first period.
	wkInitialBalance   = 1_000 * proto.PriceConstant
	wkFee              = proto.PriceConstant / 100
	wkAssetQuantity    = 1_000_000
	wkWeakKeyError     = "weak public key"
)

// wkSign signs the body with the key of an account.
type wkSign func(t *testing.T, body []byte) crypto.Signature

// wkAccount is an account that signs transactions and orders. The signatures of the accounts with weak keys are
// forged, nobody has a secret key for them.
type wkAccount struct {
	sk   crypto.SecretKey // It is empty for the accounts with weak keys.
	pk   crypto.PublicKey
	addr proto.WavesAddress
	sign wkSign
}

func newStrongAccount(t *testing.T, seed string) wkAccount {
	a := newChainAccount(t, seed)
	return wkAccount{sk: a.sk, pk: a.pk, addr: a.addr, sign: func(t *testing.T, body []byte) crypto.Signature {
		sig, err := crypto.Sign(a.sk, body)
		require.NoError(t, err)
		return sig
	}}
}

func newWeakAccount(t *testing.T, pkHex string) wkAccount {
	b, err := hex.DecodeString(pkHex)
	require.NoError(t, err)
	pk, err := crypto.NewPublicKeyFromBytes(b)
	require.NoError(t, err)
	require.True(t, crypto.IsWeakPublicKey(pk))
	addr, err := proto.NewAddressFromPublicKey(proto.CustomNetScheme, pk)
	require.NoError(t, err)
	return wkAccount{pk: pk, addr: addr, sign: func(t *testing.T, body []byte) crypto.Signature {
		return cryptotest.ForgeWeakKeySignature(t, pk, body)
	}}
}

func wkProofs(t *testing.T, a wkAccount, body []byte) *proto.ProofsV1 {
	sig := a.sign(t, body)
	return proto.NewProofsFromSignature(&sig)
}

// signTx signs the transaction on behalf of the account and generates its ID.
func (a wkAccount) signTx(t *testing.T, tx proto.Transaction) proto.Transaction {
	body, err := proto.MarshalTxBody(proto.CustomNetScheme, tx)
	require.NoError(t, err)
	switch tt := tx.(type) {
	case *proto.TransferWithSig:
		sig := a.sign(t, body)
		tt.Signature = &sig
	case *proto.Payment:
		sig := a.sign(t, body)
		tt.Signature = &sig
	case *proto.ExchangeWithSig:
		sig := a.sign(t, body)
		tt.Signature = &sig
	case *proto.TransferWithProofs:
		tt.Proofs = wkProofs(t, a, body)
	case *proto.IssueWithProofs:
		tt.Proofs = wkProofs(t, a, body)
	case *proto.SetScriptWithProofs:
		tt.Proofs = wkProofs(t, a, body)
	case *proto.ExchangeWithProofs:
		tt.Proofs = wkProofs(t, a, body)
	default:
		require.FailNowf(t, "unexpected transaction type", "%T", tx)
	}
	require.NoError(t, tx.GenerateID(proto.CustomNetScheme))
	return tx
}

// wkOrders describes the orders of an Exchange transaction.
type wkOrders struct {
	version       proto.OrderVersion
	buyer, seller wkAccount
	matcher       wkAccount
	sellFirst     bool // The sell order is the first one.
}

// order makes the order on behalf of the account. It is a buy order, or a sell order if sell is true.
func (o wkOrders) order(t *testing.T, a wkAccount, asset crypto.Digest, ts uint64, sell bool) proto.Order {
	const (
		amount     = 1
		price      = proto.PriceConstant
		expiration = 1_000_000 // Milliseconds.
	)
	typ := proto.Buy
	if sell {
		typ = proto.Sell
	}
	waves, amountAsset := proto.NewOptionalAssetWaves(), *proto.NewOptionalAssetFromDigest(asset)
	exp := ts + expiration
	var order proto.Order
	switch o.version {
	case proto.OrderVersionV1:
		order = proto.NewUnsignedOrderV1(a.pk, o.matcher.pk, amountAsset, waves, typ, price, amount, ts, exp, wkFee)
	case proto.OrderVersionV2:
		order = proto.NewUnsignedOrderV2(a.pk, o.matcher.pk, amountAsset, waves, typ, price, amount, ts, exp, wkFee)
	case proto.OrderVersionV3:
		order = proto.NewUnsignedOrderV3(a.pk, o.matcher.pk, amountAsset, waves, typ, price, amount, ts, exp, wkFee,
			waves)
	case proto.OrderVersionV4:
		order = proto.NewUnsignedOrderV4(a.pk, o.matcher.pk, amountAsset, waves, typ, price, amount, ts, exp, wkFee,
			waves, proto.OrderPriceModeDefault, nil)
	default:
		require.FailNowf(t, "unexpected order version", "%d", o.version)
	}
	body, err := proto.MarshalOrderBody(proto.CustomNetScheme, order)
	require.NoError(t, err)
	switch tt := order.(type) {
	case *proto.OrderV1:
		sig := a.sign(t, body)
		tt.Signature = &sig
	case *proto.OrderV2:
		tt.Proofs = wkProofs(t, a, body)
	case *proto.OrderV3:
		tt.Proofs = wkProofs(t, a, body)
	case *proto.OrderV4:
		tt.Proofs = wkProofs(t, a, body)
	}
	require.NoError(t, order.GenerateID(proto.CustomNetScheme))
	return order
}

func (o wkOrders) exchange(t *testing.T, asset crypto.Digest, ts uint64) proto.Transaction {
	return newWKExchange(t, o.matcher, o.order(t, o.buyer, asset, ts, false), o.order(t, o.seller, asset, ts, true),
		ts, o.sellFirst)
}

func newWKExchange(
	t *testing.T, matcher wkAccount, buy, sell proto.Order, ts uint64, sellFirst bool,
) *proto.ExchangeWithProofs {
	const version = 3
	first, second := buy, sell
	if sellFirst {
		first, second = sell, buy
	}
	tx := proto.NewUnsignedExchangeWithProofs(version, first, second, buy.GetPrice(), buy.GetAmount(),
		buy.GetMatcherFee(), sell.GetMatcherFee(), wkFee, ts)
	matcher.signTx(t, tx)
	return tx
}

// wkChain is a chain with funded accounts with weak keys, where Ride V6 is activated at wkActivationHeight by voting.
type wkChain struct {
	*fiChain
	trader   wkAccount // An account with a strong key.
	matcher  wkAccount // An account with a strong key.
	ethSK    *proto.EthereumPrivateKey
	weak     wkAccount // An account without a script.
	other    wkAccount // Another account without a script, the order of its key is 8.
	verified wkAccount // An account with a verifier that allows everything.
	dApp     wkAccount // An account with a dApp script without a verifier.
	asset    crypto.Digest
	nonce    uint64 // Makes the transactions unique.
}

func newWKChain(t *testing.T) *wkChain {
	ethSK := &testGlobal.senderEthInfo.sk
	c := &wkChain{
		trader:   newStrongAccount(t, "trader"),
		matcher:  newStrongAccount(t, "matcher"),
		ethSK:    ethSK,
		weak:     newWeakAccount(t, "0000000000000000000000000000000000000000000000000000000000000000"),
		other:    newWeakAccount(t, "e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b880"),
		verified: newWeakAccount(t, "0100000000000000000000000000000000000000000000000000000000000000"),
		dApp:     newWeakAccount(t, "ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"),
	}
	ethAddr, err := ethSK.EthereumPublicKey().EthereumAddress().ToWavesAddress(proto.CustomNetScheme)
	require.NoError(t, err)
	holders := []proto.WavesAddress{c.weak.addr, c.other.addr, c.verified.addr, c.dApp.addr, ethAddr}
	balances := map[proto.WavesAddress]uint64{c.trader.addr: wkInitialBalance, c.matcher.addr: wkInitialBalance}
	for _, addr := range holders {
		balances[addr] = wkInitialBalance
	}
	c.fiChain = newFIChainWithOptions(t, fiChainOptions{
		configure: func(sets *settings.BlockchainSettings) {
			for _, f := range []settings.Feature{
				settings.NG, settings.SmartAccounts, settings.SmartAccountTrading, settings.OrderV3,
				settings.Ride4DApps, settings.RideV5,
			} {
				sets.PreactivatedFeatures = append(sets.PreactivatedFeatures, int16(f))
			}
			sets.FeaturesVotingPeriod = wkVotingPeriod
			sets.VotesForFeatureActivation = 1
			sets.DoubleFeaturesPeriodsAfterHeight = math.MaxUint64
		},
		balances: balances,
	}, wkActivationHeight)

	const (
		issueVersion = 3
		issueFee     = proto.PriceConstant
		decimals     = 8 // The same as of Waves, so the price is the same in the orders of all versions.
	)
	issue := proto.NewUnsignedIssueWithProofs(issueVersion, c.trader.pk, "asset", "", wkAssetQuantity, decimals,
		false, nil, c.timestamp(), issueFee)
	c.trader.signTx(t, issue)
	c.asset = *issue.ID
	c.mustApply(issue)

	txs := []proto.Transaction{
		c.setScript(c.verified, `
			{-# STDLIB_VERSION 5 #-}
			{-# CONTENT_TYPE EXPRESSION #-}
			{-# SCRIPT_TYPE ACCOUNT #-}
			true`),
		c.setScript(c.dApp, `
			{-# STDLIB_VERSION 5 #-}
			{-# CONTENT_TYPE DAPP #-}
			{-# SCRIPT_TYPE ACCOUNT #-}
			@Callable(i)
			func call() = []`),
	}
	for _, addr := range holders {
		txs = append(txs, c.transfer(c.trader, addr, *proto.NewOptionalAssetFromDigest(c.asset)))
	}
	c.mustApply(txs...)
	return c
}

// timestamp returns a unique timestamp that is close to the last block.
func (c *wkChain) timestamp() uint64 {
	top, err := c.sm.HeaderByHeight(c.height())
	require.NoError(c.t, err)
	c.nonce++
	return top.Timestamp + c.nonce
}

func (c *wkChain) transfer(from wkAccount, to proto.WavesAddress, asset proto.OptionalAsset) proto.Transaction {
	const version, amount = 3, 100
	return from.signTx(c.t, proto.NewUnsignedTransferWithProofs(version, from.pk, asset,
		proto.NewOptionalAssetWaves(), c.timestamp(), amount, wkFee, proto.NewRecipientFromAddress(to), nil))
}

func (c *wkChain) transferWaves(from wkAccount) proto.Transaction {
	return c.transfer(from, c.trader.addr, proto.NewOptionalAssetWaves())
}

func (c *wkChain) transferWithSig(from wkAccount) proto.Transaction {
	const amount = 100
	waves := proto.NewOptionalAssetWaves()
	return from.signTx(c.t, proto.NewUnsignedTransferWithSig(from.pk, waves, waves, c.timestamp(), amount, wkFee,
		proto.NewRecipientFromAddress(c.trader.addr), nil))
}

func (c *wkChain) setScript(a wkAccount, src string) proto.Transaction {
	const version = 2
	script, errs := compiler.Compile(src, false, true)
	require.NoError(c.t, errors.Join(errs...))
	return a.signTx(c.t, proto.NewUnsignedSetScriptWithProofs(version, a.pk, script, wkFee, c.timestamp()))
}

func (c *wkChain) applyTxs(txs ...proto.Transaction) error {
	return c.apply(c.mineBlock(blockTemplate{miner: c.miner, votes: []int16{int16(settings.RideV6)}, transactions: txs}))
}

func (c *wkChain) mustApply(txs ...proto.Transaction) {
	c.t.Helper()
	require.NoError(c.t, c.applyTxs(txs...))
}

func (c *wkChain) isRideV6Activated() bool {
	activated, err := c.sm.IsActivated(int16(settings.RideV6))
	require.NoError(c.t, err)
	return activated
}

func (c *wkChain) advanceTo(height proto.Height) {
	for c.height() < height {
		c.mustApply()
	}
}

// validateUTX validates the transaction in the same way as UTX pool does.
func (c *wkChain) validateUTX(tx proto.Transaction) error {
	defer c.sm.ResetValidationList()
	top, err := c.sm.HeaderByHeight(c.height())
	require.NoError(c.t, err)
	_, err = c.sm.ValidateNextTx(tx, top.Timestamp, top.Timestamp, top.Version, false)
	return err
}

// ethExchange makes an Exchange transaction with an Ethereum order. If forged is true, the signature of the Ethereum
// order was made for another order.
func (c *wkChain) ethExchange(matcher wkAccount, forged bool) proto.Transaction {
	ts := c.timestamp()
	orders := wkOrders{version: proto.OrderVersionV4, matcher: matcher}
	sell := orders.order(c.t, c.trader, c.asset, ts, true)
	waves := proto.NewOptionalAssetWaves()
	newBuy := func(amount uint64) *proto.EthereumOrderV4 {
		buy := proto.NewUnsignedEthereumOrderV4(c.ethSK.EthereumPublicKey(), matcher.pk,
			sell.GetAssetPair().AmountAsset, waves, proto.Buy, sell.GetPrice(), amount, ts, sell.GetExpiration(),
			wkFee, waves, proto.OrderPriceModeDefault, nil)
		buy.Proofs = proto.NewProofs()
		require.NoError(c.t, buy.EthereumSign(proto.CustomNetScheme, c.ethSK))
		return buy
	}
	buy := newBuy(sell.GetAmount())
	if forged {
		buy.Eip712Signature = newBuy(sell.GetAmount() + 1).Eip712Signature
	}
	// The unused public key of the embedded order is a weak one.
	require.True(c.t, crypto.IsWeakPublicKey(buy.OrderV4.SenderPK))
	return newWKExchange(c.t, matcher, buy, sell, ts, false)
}

type wkCase struct {
	name string
	tx   func(c *wkChain) proto.Transaction
}

func wkExchangeCase(name string, orders func(c *wkChain) wkOrders) wkCase {
	return wkCase{name: name, tx: func(c *wkChain) proto.Transaction {
		return orders(c).exchange(c.t, c.asset, c.timestamp())
	}}
}

// wkRejectedCases are the transactions that must be rejected after the activation of Ride V6.
func wkRejectedCases() []wkCase {
	cases := []wkCase{
		{"transfer with proofs", func(c *wkChain) proto.Transaction { return c.transferWaves(c.weak) }},
		{"transfer with signature", func(c *wkChain) proto.Transaction { return c.transferWithSig(c.weak) }},
		{"transfer of key of order 8", func(c *wkChain) proto.Transaction { return c.transferWaves(c.other) }},
		{"transfer of dApp without verifier", func(c *wkChain) proto.Transaction { return c.transferWaves(c.dApp) }},
		wkExchangeCase("weak matcher", func(c *wkChain) wkOrders {
			return wkOrders{version: proto.OrderVersionV3, buyer: c.trader, seller: c.trader, matcher: c.weak}
		}),
		wkExchangeCase("weak order of dApp without verifier", func(c *wkChain) wkOrders {
			return wkOrders{version: proto.OrderVersionV3, buyer: c.dApp, seller: c.trader, matcher: c.matcher}
		}),
		wkExchangeCase("weak buyer and matcher checked by script", func(c *wkChain) wkOrders {
			return wkOrders{version: proto.OrderVersionV3, buyer: c.weak, seller: c.trader, matcher: c.verified}
		}),
		wkExchangeCase("weak seller and matcher checked by script", func(c *wkChain) wkOrders {
			return wkOrders{version: proto.OrderVersionV3, buyer: c.trader, seller: c.weak, matcher: c.verified}
		}),
	}
	for v := proto.OrderVersionV1; v <= proto.OrderVersionV4; v++ {
		for _, sellFirst := range []bool{false, true} {
			if sellFirst && v == proto.OrderVersionV1 {
				continue // Any order of the orders needs a newer version only.
			}
			cases = append(cases,
				wkExchangeCase(fmt.Sprintf("weak buyer/order V%d/sell first %t", v, sellFirst),
					func(c *wkChain) wkOrders {
						return wkOrders{version: v, buyer: c.weak, seller: c.trader, matcher: c.matcher,
							sellFirst: sellFirst}
					}),
				wkExchangeCase(fmt.Sprintf("weak seller/order V%d/sell first %t", v, sellFirst),
					func(c *wkChain) wkOrders {
						return wkOrders{version: v, buyer: c.trader, seller: c.weak, matcher: c.matcher,
							sellFirst: sellFirst}
					}),
			)
		}
	}
	return cases
}

// wkAcceptedCases are the transactions that must be accepted after the activation of Ride V6.
func wkAcceptedCases() []wkCase {
	return []wkCase{
		{"strong keys", func(c *wkChain) proto.Transaction { return c.transferWaves(c.trader) }},
		{"transfer checked by script", func(c *wkChain) proto.Transaction { return c.transferWaves(c.verified) }},
		wkExchangeCase("exchange with strong keys", func(c *wkChain) wkOrders {
			return wkOrders{version: proto.OrderVersionV4, buyer: c.trader, seller: c.trader, matcher: c.matcher}
		}),
		wkExchangeCase("first order checked by script", func(c *wkChain) wkOrders {
			return wkOrders{version: proto.OrderVersionV3, buyer: c.verified, seller: c.trader, matcher: c.matcher}
		}),
		wkExchangeCase("second order checked by script", func(c *wkChain) wkOrders {
			return wkOrders{version: proto.OrderVersionV3, buyer: c.trader, seller: c.verified, matcher: c.matcher}
		}),
		wkExchangeCase("matcher checked by script", func(c *wkChain) wkOrders {
			return wkOrders{version: proto.OrderVersionV3, buyer: c.trader, seller: c.trader, matcher: c.verified}
		}),
		{"Ethereum order", func(c *wkChain) proto.Transaction { return c.ethExchange(c.matcher, false) }},
		{"Ethereum order and matcher checked by script", func(c *wkChain) proto.Transaction {
			return c.ethExchange(c.verified, false)
		}},
	}
}

// TestWeakKeysOfTransactionsAndOrders applies blocks with forged signatures and validates them for UTX. The flag of
// the check goes the whole way from the state here, so the test fails if one of the paths does not set it.
func TestWeakKeysOfTransactionsAndOrders(t *testing.T) {
	t.Run("before activation", func(t *testing.T) {
		for _, tc := range wkRejectedCases() {
			t.Run(tc.name, func(t *testing.T) {
				c := newWKChain(t)
				require.NoError(t, c.validateUTX(tc.tx(c)))
				c.advanceTo(wkActivationHeight - 2)
				require.NoError(t, c.applyTxs(tc.tx(c)), "the last block before the activation")
				require.False(t, c.isRideV6Activated())
				c.mustApply()
				require.True(t, c.isRideV6Activated())
			})
		}
	})
	t.Run("after activation", func(t *testing.T) {
		c := newWKChain(t)
		c.advanceTo(wkActivationHeight - 1)
		for _, tc := range wkRejectedCases() {
			t.Run(tc.name+"/block", func(t *testing.T) {
				require.ErrorContains(t, c.applyTxs(tc.tx(c)), wkWeakKeyError, "the block of the activation height")
				require.Equal(t, wkActivationHeight-1, c.height())
			})
		}
		c.advanceTo(wkActivationHeight)
		for _, tc := range wkRejectedCases() {
			t.Run(tc.name+"/UTX", func(t *testing.T) {
				require.ErrorContains(t, c.validateUTX(tc.tx(c)), wkWeakKeyError)
			})
		}
		for _, tc := range wkAcceptedCases() {
			t.Run(tc.name, func(t *testing.T) {
				require.NoError(t, c.validateUTX(tc.tx(c)))
				require.NoError(t, c.applyTxs(tc.tx(c)))
			})
		}
	})
}

// TestCheckTxWeakKeys checks the kinds of transactions that can't be easily applied to the test chain.
func TestCheckTxWeakKeys(t *testing.T) {
	const amount, ts = 100, 1
	params := proto.TransactionValidationParams{Scheme: proto.CustomNetScheme}
	weak := newWeakAccount(t, "0000000000000000000000000000000000000000000000000000000000000000")
	strong := newStrongAccount(t, "strong")

	t.Run("payment is never checked", func(t *testing.T) {
		tx := weak.signTx(t, proto.NewUnsignedPayment(weak.pk, strong.addr, amount, wkFee, ts))
		for _, rideV6Activated := range []bool{false, true} {
			assert.NoError(t, checkTx(tx, true, true, true, rideV6Activated, params))
		}
	})
	t.Run("exchange with signature", func(t *testing.T) {
		orders := wkOrders{version: proto.OrderVersionV1, buyer: strong, seller: strong, matcher: weak}
		asset := testGlobal.asset0.assetID
		buy, ok := orders.order(t, orders.buyer, asset, ts, false).(*proto.OrderV1)
		require.True(t, ok)
		sell, ok := orders.order(t, orders.seller, asset, ts, true).(*proto.OrderV1)
		require.True(t, ok)
		tx := weak.signTx(t, proto.NewUnsignedExchangeWithSig(buy, sell, buy.Price, buy.Amount, wkFee, wkFee, wkFee,
			ts))
		assert.NoError(t, checkTx(tx, true, true, true, false, params))
		assert.ErrorContains(t, checkTx(tx, true, true, true, true, params), wkWeakKeyError)
	})
	t.Run("signature checked by script", func(t *testing.T) {
		tx := weak.signTx(t, proto.NewUnsignedTransferWithSig(weak.pk, proto.NewOptionalAssetWaves(),
			proto.NewOptionalAssetWaves(), ts, amount, wkFee, proto.NewRecipientFromAddress(strong.addr), nil))
		assert.NoError(t, checkTx(tx, false, true, true, true, params))
		assert.ErrorContains(t, checkTx(tx, true, true, true, true, params), wkWeakKeyError)
	})
	t.Run("Ethereum order", func(t *testing.T) {
		// This weak key is also a valid X coordinate, so there is an Ethereum public key with the same first half.
		const (
			weakX             = "edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"
			compressedEvenKey = 0x02 // The format of a compressed secp256k1 public key.
		)
		weakPK := newWeakAccount(t, weakX).pk
		weakBytes := weakPK.Bytes()
		inner, err := btcec.ParsePubKey(append([]byte{compressedEvenKey}, weakBytes...))
		require.NoError(t, err)
		ethPK := (*proto.EthereumPublicKey)(inner)
		waves := proto.NewOptionalAssetWaves()
		newOrder := func(pk *proto.EthereumPublicKey) *proto.EthereumOrderV4 {
			return proto.NewUnsignedEthereumOrderV4(pk, strong.pk, *testGlobal.asset0.asset, waves, proto.Buy,
				proto.PriceConstant, amount, ts, ts, wkFee, waves, proto.OrderPriceModeDefault, nil)
		}
		signed := newOrder(&testGlobal.senderEthInfo.pk)
		require.NoError(t, signed.EthereumSign(proto.CustomNetScheme, &testGlobal.senderEthInfo.sk))
		assert.NoError(t, verifyOrderSignature(signed, proto.CustomNetScheme, true))

		order := newOrder(ethPK)
		order.Eip712Signature = signed.Eip712Signature
		require.Equal(t, weakBytes, order.GetSenderPKBytes()[:crypto.PublicKeySize])
		// The signature is checked, not the bytes of the key.
		assert.EqualError(t, verifyOrderSignature(order, proto.CustomNetScheme, true), "invalid signature")
	})
	t.Run("Ethereum transaction", func(t *testing.T) {
		const value, gas = 1_000_000_000_000_000, 100_000
		to := testGlobal.recipientEthInfo.pk.EthereumAddress()
		data := defaultEthereumLegacyTxData(value, &to, nil, gas, proto.CustomNetScheme)
		data.R, data.S = big.NewInt(1), big.NewInt(1)
		tx := proto.NewEthereumTransaction(data, proto.NewEthereumTransferWavesTxKind(), nil,
			&testGlobal.senderEthInfo.pk, 0)
		assert.NoError(t, checkTx(&tx, true, true, true, true, params))
	})
}
