package state

import (
	"encoding/json"
	"fmt"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
)

func verifyTransactions(transactions []proto.Transaction, chans *verifierChans) error {
	for _, tx := range transactions {
		task := &verifyTask{
			taskType:   verifyTx,
			tx:         tx,
			checkTxSig: true,
		}
		if err := chans.trySend(task); err != nil {
			return err
		}
	}
	return chans.closeAndWait()
}

func verifyBlocks(blocks []proto.Block, chans *verifierChans) error {
	for i := 1; i < len(blocks); i++ {
		block := blocks[i]
		task := &verifyTask{
			taskType: verifyBlock,
			parentID: blocks[i-1].BlockID(),
			block:    &block,
		}
		if err := chans.trySend(task); err != nil {
			return err
		}
	}
	return chans.closeAndWait()
}

func TestVerifier(t *testing.T) {
	ctx := t.Context()
	// Read real blocks.
	height := uint64(75)
	blocks, err := readBlocksFromTestPath(int(height + 1))
	assert.NoError(t, err, "readBlocksFromTestPath() failed")
	last := blocks[len(blocks)-1]
	// Get real block's transactions.
	txs := last.Transactions

	// Test valid blocks.
	chans := launchVerifier(ctx, runtime.NumCPU(), proto.TestNetScheme)
	err = verifyBlocks(blocks, chans)
	assert.NoError(t, err, "verifyBlocks() failed with valid blocks")
	chans = launchVerifier(ctx, runtime.NumCPU(), proto.TestNetScheme)
	// Test valid transactions.
	err = verifyTransactions(txs, chans)
	assert.NoError(t, err, "verifyTransactions() failed with valid transactions")
	chans = launchVerifier(ctx, runtime.NumCPU(), proto.TestNetScheme)
	// Spoil block parent.
	backup := blocks[len(blocks)/2]
	blocks[len(blocks)/2].Parent = proto.NewBlockIDFromSignature(crypto.Signature{})
	err = verifyBlocks(blocks, chans)
	assert.Error(t, err, "verifyBlocks() did not fail with wrong parent")
	chans = launchVerifier(ctx, runtime.NumCPU(), proto.TestNetScheme)
	blocks[len(blocks)/2] = backup
	err = verifyBlocks(blocks, chans)
	assert.NoError(t, err, "verifyBlocks() failed with valid blocks")
	chans = launchVerifier(ctx, runtime.NumCPU(), proto.TestNetScheme)
	// Spoil block signature.
	blocks[len(blocks)/2].BlockSignature = crypto.Signature{}
	err = verifyBlocks(blocks, chans)
	assert.Error(t, err, "verifyBlocks() did not fail with wrong signature")
	chans = launchVerifier(ctx, runtime.NumCPU(), proto.TestNetScheme)
	blocks[len(blocks)/2] = backup
	err = verifyBlocks(blocks, chans)
	assert.NoError(t, err, "verifyBlocks() failed with valid blocks")
	// Test self-challenged block.
	chans = launchVerifier(ctx, runtime.NumCPU(), proto.TestNetScheme)
	prevBlock := blocks[len(blocks)/2-1]
	block := blocks[len(blocks)/2]
	block.ChallengedHeader = &proto.ChallengedHeader{GeneratorPublicKey: block.GeneratorPublicKey}
	err = verifyBlocks([]proto.Block{prevBlock, block}, chans)
	assert.EqualError(t, err, fmt.Sprintf("State: handleTask: block '%s' is self-challenged", block.ID.String()),
		"verifyBlocks() did not fail with self-challenged block",
	)
	//
	// Test transactions
	//
	chans = launchVerifier(ctx, runtime.NumCPU(), proto.TestNetScheme)
	// Test unsigned tx failure.
	spk, err := crypto.NewPublicKeyFromBase58(testPK)
	assert.NoError(t, err, "NewPublicKeyFromBase58() failed")
	recipient, err := proto.NewAddressFromString(testAddr)
	assert.NoError(t, err, "NewAddressFromString() failed")
	unsignedTx := proto.NewUnsignedPayment(spk, recipient, 100, 1, 0)
	unsignedTx.ID = &crypto.Signature{} // stub to avoid segfault in verifier goroutine
	txs = []proto.Transaction{unsignedTx}
	err = verifyTransactions(txs, chans)
	assert.Error(t, err, "verifyTransactions() did not fail with unsigned tx")
	chans = launchVerifier(ctx, runtime.NumCPU(), proto.TestNetScheme)
	// Test invalid tx failure.
	invalidTx := proto.NewUnsignedGenesis(recipient, 0, 0)
	txs = []proto.Transaction{invalidTx}
	err = verifyTransactions(txs, chans)
	assert.Error(t, err, "verifyTransactions() did not fail with invalid tx")
}

func TestExchangeVerifier(t *testing.T) {
	const mainnetTxJSON = `
		{
		  "type": 7,
		  "id": "64Mhr6pJeX21guka35pGFb2dqppwBMGGagNF57Zq8qvD",
		  "fee": 300000,
		  "feeAssetId": null,
		  "timestamp": 1779301779221,
		  "version": 3,
		  "chainId": 87,
		  "sender": "3PHJZGJkQHDSTe1J1uoHdshhDoaBhZCzjns",
		  "senderPublicKey": "J3qN131GYh3swtQZcgtRDguVdJ8LyqfSpnUccNxWNegi",
		  "proofs": [
			"4gBCaG6rLBTQudHte8tycT72W96G4p4LCQLBnbbvHkRnmsYqrxt6cmjCfHJFn35iJBVoQ3vqWxEBUkxdUZfs4Gqn"
		  ],
		  "order1": {
			"version": 3,
			"id": "6yDEoyQ2fm59rZ7fS6jWTw9ApwFchjPnC5m8mhJU3h7C",
			"sender": "3PHJZGJkQHDSTe1J1uoHdshhDoaBhZCzjns",
			"senderPublicKey": "J3qN131GYh3swtQZcgtRDguVdJ8LyqfSpnUccNxWNegi",
			"matcherPublicKey": "J3qN131GYh3swtQZcgtRDguVdJ8LyqfSpnUccNxWNegi",
			"assetPair": {
			  "amountAsset": "4QMfJbtFQ6iKJLMvZ1BbE7Zqb6dho6zh2na8myzUGn1T",
			  "priceAsset": null
			},
			"orderType": "buy",
			"amount": 10,
			"price": 100000,
			"timestamp": 1779301779221,
			"expiration": 1779305379220,
			"matcherFee": 300000,
			"signature": "kJnGej4wz6Kmb3WUYSJWLkPjSAthML73wrJACx9w4g6EBZd4QV2CrqJ6RwvEWFSNgCEFDRQX8NpSaTQTWRFrnc6",
			"proofs": [
			  "kJnGej4wz6Kmb3WUYSJWLkPjSAthML73wrJACx9w4g6EBZd4QV2CrqJ6RwvEWFSNgCEFDRQX8NpSaTQTWRFrnc6"
			],
			"matcherFeeAssetId": null
		  },
		  "order2": {
			"version": 3,
			"id": "59KLuWTV2G6upUKVjnpfVneWSWwtqEC156ekWYQ79Nup",
			"sender": "3PHJZGJkQHDSTe1J1uoHdshhDoaBhZCzjns",
			"senderPublicKey": "J3qN131GYh3swtQZcgtRDguVdJ8LyqfSpnUccNxWNegi",
			"matcherPublicKey": "J3qN131GYh3swtQZcgtRDguVdJ8LyqfSpnUccNxWNegi",
			"assetPair": {
			  "amountAsset": "4QMfJbtFQ6iKJLMvZ1BbE7Zqb6dho6zh2na8myzUGn1T",
			  "priceAsset": null
			},
			"orderType": "sell",
			"amount": 10,
			"price": 100000,
			"timestamp": 1779301779220,
			"expiration": 1779305379220,
			"matcherFee": 300000,
			"signature": "4emUeYCTG3XDkvxNNi8bHFh6AhC45DbkM3nh1VwuckKe1UU19TqdUXUrQHbaTFDds48Nw5w3JoX1hZWdDCope14n",
			"proofs": [
			  "4emUeYCTG3XDkvxNNi8bHFh6AhC45DbkM3nh1VwuckKe1UU19TqdUXUrQHbaTFDds48Nw5w3JoX1hZWdDCope14n"
			],
			"matcherFeeAssetId": null
		  },
		  "amount": 10,
		  "price": 100000,
		  "buyMatcherFee": 300000,
		  "sellMatcherFee": 300000,
		  "height": 5232511,
		  "applicationStatus": "succeeded",
		  "spentComplexity": 0
		}`
	var tx proto.ExchangeWithProofs
	err := json.Unmarshal([]byte(mainnetTxJSON), &tx)
	require.NoError(t, err)
	const scheme = proto.MainNetScheme

	t.Run("verify_tx", func(t *testing.T) {
		err = verifyExchangeTransaction(&tx, scheme, true, true, true, true)
		assert.NoError(t, err)
	})
	t.Run("verify_first_order", func(t *testing.T) {
		o := tx.GetOrder1()
		ok, vErr := o.Verify(scheme)
		assert.True(t, ok)
		assert.NoError(t, vErr)
	})
	t.Run("verify_second_order", func(t *testing.T) {
		o := tx.GetOrder2()
		ok, vErr := o.Valid()
		assert.True(t, ok)
		assert.NoError(t, vErr)

		id, idErr := o.GetID()
		require.NoError(t, idErr)
		gErr := o.GenerateID(scheme)
		require.NoError(t, gErr)
		idG, idErr := o.GetID()
		require.NoError(t, idErr)
		assert.Equal(t, id, idG)

		ok, vErr = o.Verify(scheme)
		assert.True(t, ok)
		assert.NoError(t, vErr)
	})
	t.Run("build_verify_second_order", func(t *testing.T) {
		var (
			orderID   = crypto.MustDigestFromBase58("59KLuWTV2G6upUKVjnpfVneWSWwtqEC156ekWYQ79Nup")
			senderPK  = crypto.MustPublicKeyFromBase58("J3qN131GYh3swtQZcgtRDguVdJ8LyqfSpnUccNxWNegi")
			matcherPK = crypto.MustPublicKeyFromBase58("J3qN131GYh3swtQZcgtRDguVdJ8LyqfSpnUccNxWNegi")
			assetPair = proto.AssetPair{
				AmountAsset: proto.NewOptionalAsset(
					true, crypto.MustDigestFromBase58("4QMfJbtFQ6iKJLMvZ1BbE7Zqb6dho6zh2na8myzUGn1T"),
				),
				PriceAsset: proto.NewOptionalAssetWaves(),
			}
			matcherFeeAsset = proto.NewOptionalAssetWaves()
			sig             = crypto.MustSignatureFromBase58(
				"4emUeYCTG3XDkvxNNi8bHFh6AhC45DbkM3nh1VwuckKe1UU19TqdUXUrQHbaTFDds48Nw5w3JoX1hZWdDCope14n",
			)
		)
		const (
			orderType  = proto.Sell
			price      = 100000
			amount     = 10
			timestamp  = 1779301779220
			expiration = 1779305379220
			matcherFee = 300000
		)
		ov3 := proto.NewUnsignedOrderV3(
			senderPK,
			matcherPK,
			assetPair.AmountAsset,
			assetPair.PriceAsset,
			orderType,
			price,
			amount,
			timestamp,
			expiration,
			matcherFee,
			matcherFeeAsset,
		)
		ov3.Proofs = proto.NewProofsFromSignature(&sig)

		idErr := ov3.GenerateID(scheme)
		require.NoError(t, idErr)
		require.Equal(t, orderID.String(), ov3.ID.String())

		ok, vErr := ov3.Verify(scheme)
		assert.True(t, ok)
		assert.NoError(t, vErr)
	})
}

// TestExchangeVerifierInvalidSignatures breaks the signatures of an Exchange transaction one by one. A broken signature
// is an error only if its own flag is set, whatever the other flags are.
func TestExchangeVerifierInvalidSignatures(t *testing.T) {
	const ts = 1
	buyer, seller := newStrongAccount(t, "buyer"), newStrongAccount(t, "seller")
	matcher := newStrongAccount(t, "matcher")
	params := proto.TransactionValidationParams{Scheme: proto.CustomNetScheme}
	const (
		transaction = iota
		firstOrder
		secondOrder
		none
	)
	for _, tc := range []struct {
		name                  string
		buyer, seller, signer wkAccount
		broken                int
		err                   string
	}{
		{"valid", buyer, seller, matcher, none, ""},
		{"transaction", buyer, seller, matcher.withBrokenSignature(), transaction,
			"Exchange tx signature verification failed"},
		{"first order", buyer.withBrokenSignature(), seller, matcher, firstOrder,
			"first Order signature verification failed"},
		{"second order", buyer, seller.withBrokenSignature(), matcher, secondOrder,
			"second Order signature verification failed"},
	} {
		orders := wkOrders{version: proto.OrderVersionV3, buyer: tc.buyer, seller: tc.seller, matcher: tc.signer}
		tx := orders.exchange(t, testGlobal.asset0.assetID, ts)
		for mask := range 1 << none { // All combinations of the flags.
			isChecked := func(signature int) bool { return mask&(1<<signature) != 0 }
			chTx, chOrd1, chOrd2 := isChecked(transaction), isChecked(firstOrder), isChecked(secondOrder)
			expectedErr := ""
			if isChecked(tc.broken) {
				expectedErr = tc.err
			}
			t.Run(fmt.Sprintf("%s/%t %t %t", tc.name, chTx, chOrd1, chOrd2), func(t *testing.T) {
				for _, rideV6Activated := range []bool{false, true} {
					err := checkTx(tx, chTx, chOrd1, chOrd2, rideV6Activated, params)
					assertErrorContainsOrNil(t, err, expectedErr)
				}
			})
		}
	}
}

// assertErrorContainsOrNil checks that there is no error if the expected text is empty.
func assertErrorContainsOrNil(t *testing.T, err error, expected string) {
	t.Helper()
	if expected == "" {
		assert.NoError(t, err)
	} else {
		assert.ErrorContains(t, err, expected)
	}
}

// foCase is an Exchange transaction with its expected error, which is empty if the transaction is valid.
type foCase struct {
	name string
	tx   func() proto.Transaction
	err  string
}

// forgedOrdersCases makes transactions of the matcher with valid and forged orders of all versions.
func forgedOrdersCases(t *testing.T, c *wkChain, matcher wkAccount) []foCase {
	const signatureErr = "Order signature verification failed"
	newCase := func(name string, orders wkOrders, err string) foCase {
		orders.matcher = matcher
		name = fmt.Sprintf("%s/V%d/sell first %t", name, orders.version, orders.sellFirst)
		return foCase{name, func() proto.Transaction { return orders.exchange(t, c.asset, c.timestamp()) }, err}
	}
	valid, forged := c.trader, c.trader.withBrokenSignature()
	cases := []foCase{
		newCase("order checked by script", wkOrders{version: proto.OrderVersionV3,
			buyer: c.verified.withBrokenSignature(), seller: valid}, ""),
		{"forged Ethereum order", func() proto.Transaction { return c.ethExchange(matcher, true) }, signatureErr},
	}
	for v := proto.OrderVersionV1; v <= proto.OrderVersionV4; v++ {
		for _, sellFirst := range []bool{false, true} {
			if sellFirst && v == proto.OrderVersionV1 {
				continue // Any order of the orders needs a newer version only.
			}
			cases = append(cases,
				newCase("valid orders", wkOrders{version: v, buyer: valid, seller: valid, sellFirst: sellFirst}, ""),
				newCase("forged buy order",
					wkOrders{version: v, buyer: forged, seller: valid, sellFirst: sellFirst}, signatureErr),
				newCase("forged sell order",
					wkOrders{version: v, buyer: valid, seller: forged, sellFirst: sellFirst}, signatureErr),
				newCase("both orders forged",
					wkOrders{version: v, buyer: forged, seller: forged, sellFirst: sellFirst}, signatureErr),
			)
		}
	}
	return cases
}

// TestForgedOrdersInState applies Exchange transactions with forged orders to the state. A script of the matcher must
// not turn off the checks of the orders of other accounts: anyone can be a matcher and trade assets of the others.
func TestForgedOrdersInState(t *testing.T) {
	c := newWKChain(t)
	c.advanceTo(wkActivationHeight) // Ethereum orders are not allowed before Ride V6.
	run := func(t *testing.T, matcher wkAccount) {
		for _, tc := range forgedOrdersCases(t, c, matcher) {
			t.Run(tc.name, func(t *testing.T) { c.checkFOCase(t, tc) })
		}
	}
	t.Run("matcher without script", func(t *testing.T) { run(t, c.matcher) })
	t.Run("matcher with script", func(t *testing.T) { run(t, c.verified) })
}

// checkFOCase validates the transaction for UTX and applies it in a block.
func (c *wkChain) checkFOCase(t *testing.T, tc foCase) {
	t.Helper()
	assertErrorContainsOrNil(t, c.validateUTX(tc.tx()), tc.err)
	expectedHeight := c.height()
	if tc.err == "" {
		expectedHeight++
	}
	assertErrorContainsOrNil(t, c.applyTxs(tc.tx()), tc.err)
	assert.Equal(t, expectedHeight, c.height())
}

// checkFOTrade does the same as checkFOCase for an Exchange transaction with the given orders, and checks that the
// asset goes from the seller to the buyer only if the transaction is valid. The buyer and the seller must be different.
func (c *wkChain) checkFOTrade(t *testing.T, orders wkOrders, expectedErr string) {
	t.Helper()
	balance := func(a wkAccount) uint64 {
		b, err := c.sm.AssetBalance(proto.NewRecipientFromAddress(a.addr), proto.AssetIDFromDigest(c.asset))
		require.NoError(t, err)
		return b
	}
	buyerBalance, sellerBalance := balance(orders.buyer), balance(orders.seller)
	c.checkFOCase(t, foCase{
		tx:  func() proto.Transaction { return orders.exchange(t, c.asset, c.timestamp()) },
		err: expectedErr,
	})
	if expectedErr == "" {
		buyerBalance++
		sellerBalance--
	}
	assert.Equal(t, buyerBalance, balance(orders.buyer), "buyer")
	assert.Equal(t, sellerBalance, balance(orders.seller), "seller")
}

// TestOrderRejectedByScriptInState checks that an order is rejected if the script of its sender returns false, whether
// the signature of the order is valid or not. The same orders are accepted while the sender has no script.
func TestOrderRejectedByScriptInState(t *testing.T) {
	c := newWKChain(t)
	sender := c.matcher // It only sends orders here, the matchers are other accounts.
	c.mustApply(c.transfer(c.trader, sender.addr, *proto.NewOptionalAssetFromDigest(c.asset)))
	run := func(t *testing.T, sender wkAccount, firstErr, secondErr string) {
		for _, m := range []struct {
			name    string
			matcher wkAccount
		}{{"matcher without script", c.trader}, {"matcher with script", c.verified}} {
			for _, sellFirst := range []bool{false, true} {
				buyErr, sellErr := firstErr, secondErr
				if sellFirst {
					buyErr, sellErr = secondErr, firstErr
				}
				t.Run(fmt.Sprintf("%s/sell first %t", m.name, sellFirst), func(t *testing.T) {
					orders := wkOrders{version: proto.OrderVersionV3, matcher: m.matcher, sellFirst: sellFirst}
					orders.buyer, orders.seller = sender, c.trader
					c.checkFOTrade(t, orders, buyErr)
					orders.buyer, orders.seller = c.trader, sender
					c.checkFOTrade(t, orders, sellErr)
				})
			}
		}
	}
	t.Run("without script", func(t *testing.T) { run(t, sender, "", "") })
	c.mustApply(c.setScript(sender, `
		{-# STDLIB_VERSION 5 #-}
		{-# CONTENT_TYPE EXPRESSION #-}
		{-# SCRIPT_TYPE ACCOUNT #-}
		false`))
	const firstErr, secondErr = "script failure on first order: account script on order",
		"script failure on second order: account script on order"
	t.Run("valid signature", func(t *testing.T) { run(t, sender, firstErr, secondErr) })
	t.Run("wrong signature", func(t *testing.T) { run(t, sender.withBrokenSignature(), firstErr, secondErr) })
}

// TestMatcherIsOrderSenderInState applies Exchange transactions in which the matcher is also the sender of one order.
// The script of the matcher replaces the checks of the transaction and of the matcher's own order, but not the check of
// the other order. Without the script the transaction and both orders need valid signatures.
func TestMatcherIsOrderSenderInState(t *testing.T) {
	const (
		txErr     = "Exchange tx signature verification failed"
		firstErr  = "first Order signature verification failed"
		secondErr = "second Order signature verification failed"
	)
	c := newWKChain(t)
	c.mustApply(c.transfer(c.trader, c.matcher.addr, *proto.NewOptionalAssetFromDigest(c.asset)))
	c.advanceTo(wkActivationHeight) // The key of the scripted matcher is weak, its script replaces this check too.
	trader, forgedTrader := c.trader, c.trader.withBrokenSignature()
	matcher, forgedMatcher := c.matcher, c.matcher.withBrokenSignature()
	scripted, forgedScripted := c.verified, c.verified.withBrokenSignature()
	for _, tc := range []struct {
		name                string
		matcher, own, other wkAccount // The signers of the transaction, of the matcher's order and of the other order.
		ownFirstErr         string    // The expected error if the matcher's order is the first one.
		otherFirstErr       string    // The expected error if the other order is the first one.
	}{
		{"without script/valid", matcher, matcher, trader, "", ""},
		{"without script/wrong transaction", forgedMatcher, matcher, trader, txErr, txErr},
		{"without script/wrong own order", matcher, forgedMatcher, trader, firstErr, secondErr},
		{"without script/forged other order", matcher, matcher, forgedTrader, secondErr, firstErr},
		{"with script/valid", scripted, scripted, trader, "", ""},
		{"with script/wrong transaction and own order", forgedScripted, forgedScripted, trader, "", ""},
		{"with script/forged other order", scripted, scripted, forgedTrader, secondErr, firstErr},
	} {
		for _, sellFirst := range []bool{false, true} {
			buyErr, sellErr := tc.ownFirstErr, tc.otherFirstErr // The errors if the matcher buys and if it sells.
			if sellFirst {
				buyErr, sellErr = sellErr, buyErr
			}
			t.Run(fmt.Sprintf("%s/sell first %t", tc.name, sellFirst), func(t *testing.T) {
				orders := wkOrders{version: proto.OrderVersionV3, matcher: tc.matcher, sellFirst: sellFirst}
				orders.buyer, orders.seller = tc.own, tc.other
				c.checkFOTrade(t, orders, buyErr)
				orders.buyer, orders.seller = tc.other, tc.own
				c.checkFOTrade(t, orders, sellErr)
			})
		}
	}
}
