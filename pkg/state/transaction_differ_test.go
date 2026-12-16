package state

import (
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const (
	// priceConstant is used for exchange calculations.
	priceConstant = 10e7
)

//nolint:gochecknoglobals // no writes
var defaultTimestamp = settings.MustMainNetSettings().CheckTempNegativeAfterTime

const (
	defaultAmount   = uint64(100)
	defaultFee      = uint64(FeeUnit)
	defaultQuantity = uint64(1000)
	defaultDecimals = byte(7)
)

type differTestObjects struct {
	stor *testStorageObjects
	td   *transactionDiffer
	th   *transactionHandler
}

func createDifferTestObjects(t *testing.T, checkerInfo *checkerInfo) *differTestObjects {
	cto := createCheckerTestObjects(t, checkerInfo)
	return &differTestObjects{cto.stor, cto.th.td, cto.th}
}

func createGenesis() *proto.Genesis {
	return proto.NewUnsignedGenesis(testGlobal.recipientInfo.addr, defaultAmount, defaultTimestamp)
}

func TestCreateDiffGenesis(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)

	tx := createGenesis()
	ch, err := to.td.createDiffGenesis(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffGenesis() failed")
	correctDiff := txDiff{testGlobal.recipientInfo.wavesKey: newBalanceDiff(int64(tx.Amount), 0, 0, 0, false)}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.recipientInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createPayment(t *testing.T) *proto.Payment {
	tx := proto.NewUnsignedPayment(testGlobal.senderInfo.pk, testGlobal.recipientInfo.addr, defaultAmount, defaultFee, defaultTimestamp)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffPayment(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	ddi := defaultDifferInfo()
	tx := createPayment(t)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr:    empty,
		testGlobal.recipientInfo.addr: empty,
	}
	t.Run("BeforeNG", func(t *testing.T) {
		to := createDifferTestObjects(t, checkerInfo)
		ch, err := to.td.createDiffPayment(tx, ddi)
		assert.NoError(t, err, "createDiffPayment() failed")

		correctDiff := txDiff{
			testGlobal.senderInfo.wavesKey:    newBalanceDiff(-int64(tx.Amount+tx.Fee), 0, 0, 0, true),
			testGlobal.recipientInfo.wavesKey: newBalanceDiff(int64(tx.Amount), 0, 0, 0, true),
			// No key-value for miner because NG is not activated
			// Fee should be paid once at the beginning of the block for all transactions
			// See doMinerPayoutBeforeNG() in block_differ.go
		}
		assert.Equal(t, correctDiff, ch.diff)
		assert.Equal(t, correctAddrs, ch.addrs)
	})
	t.Run("AfterNG", func(t *testing.T) {
		to := createDifferTestObjects(t, checkerInfo)
		to.stor.activateFeature(t, int16(settings.NG))
		to.stor.addBlock(t, blockID0) // act as genesis block

		ch, err := to.td.createDiffPayment(tx, defaultDifferInfo())
		assert.NoError(t, err, "createDiffPayment() failed")
		feePart := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
		correctDiff := txDiff{
			testGlobal.senderInfo.wavesKey:    newBalanceDiff(-int64(tx.Amount+tx.Fee), 0, 0, 0, true),
			testGlobal.recipientInfo.wavesKey: newBalanceDiff(int64(tx.Amount), 0, 0, 0, true),
			testGlobal.minerInfo.wavesKey:     newMinerFeeForcedBalanceDiff(int64(feePart), true),
		}
		assert.Equal(t, correctDiff, ch.diff)
		assert.Equal(t, correctAddrs, ch.addrs)
	})
}

func createTransferWithSig(t *testing.T) *proto.TransferWithSig {
	tx := proto.NewUnsignedTransferWithSig(testGlobal.senderInfo.pk, *(testGlobal.asset0.asset), *(testGlobal.asset0.asset), defaultTimestamp, defaultAmount, defaultFee, proto.NewRecipientFromAddress(testGlobal.recipientInfo.addr), []byte("attachment"))
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "Sign() failed")
	return tx
}

func TestCreateDiffTransferWithSig(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)

	tx := createTransferWithSig(t)
	feeFullAssetID := tx.FeeAsset.ID
	feeShortAssetID := proto.AssetIDFromDigest(feeFullAssetID)

	to.stor.createAsset(t, feeFullAssetID)

	ch, err := to.td.createDiffTransferWithSig(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffTransferWithSig() failed")

	correctDiff := txDiff{
		testGlobal.senderInfo.assetKeys[0]:    newBalanceDiff(-int64(tx.Amount+tx.Fee), 0, 0, 0, true),
		testGlobal.recipientInfo.assetKeys[0]: newBalanceDiff(int64(tx.Amount), 0, 0, 0, true),
		// No key-value for miner because NG is not activated
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr:    empty,
		testGlobal.recipientInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)

	to.stor.activateSponsorship(t)
	_, err = to.td.createDiffTransferWithSig(tx, defaultDifferInfo())
	assert.Error(t, err, "createDiffTransferWithSig() did not fail with unsponsored asset")
	err = to.stor.entities.sponsoredAssets.sponsorAsset(feeFullAssetID, 10, blockID0)
	assert.NoError(t, err, "sponsorAsset() failed")

	// without NG activation
	_, err = to.td.createDiffTransferWithSig(tx, defaultDifferInfo())
	assert.EqualError(t, err, "sponsorship is activated, but NG is not")

	// with NG activation
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	ch, err = to.td.createDiffTransferWithSig(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffTransferWithSig() failed with valid sponsored asset")

	feeInWaves, err := to.stor.entities.sponsoredAssets.sponsoredAssetToWaves(feeShortAssetID, tx.Fee)
	assert.NoError(t, err, "sponsoredAssetToWaves() failed")
	minerFee := calculateCurrentBlockTxFee(feeInWaves, true) // NG is activated
	correctDiff = txDiff{
		testGlobal.senderInfo.assetKeys[0]:    newBalanceDiff(-int64(tx.Amount+tx.Fee), 0, 0, 0, true),
		testGlobal.recipientInfo.assetKeys[0]: newBalanceDiff(int64(tx.Amount), 0, 0, 0, true),
		testGlobal.issuerInfo.assetKeys[0]:    newBalanceDiff(int64(tx.Fee), 0, 0, 0, true),
		testGlobal.issuerInfo.wavesKey:        newBalanceDiff(-int64(feeInWaves), 0, 0, 0, true),
		testGlobal.minerInfo.wavesKey:         newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs = map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr:    empty,
		testGlobal.recipientInfo.addr: empty,
		testGlobal.issuerInfo.addr:    empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createTransferWithProofs(t *testing.T) *proto.TransferWithProofs {
	tx := proto.NewUnsignedTransferWithProofs(2, testGlobal.senderInfo.pk, *(testGlobal.asset0.asset), *(testGlobal.asset0.asset), defaultTimestamp, defaultAmount, defaultFee, proto.NewRecipientFromAddress(testGlobal.recipientInfo.addr), []byte("attachment"))
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "Sign() failed")
	return tx
}

func TestCreateDiffTransferWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)

	tx := createTransferWithProofs(t)
	feeFullAssetID := tx.FeeAsset.ID
	feeShortAssetID := proto.AssetIDFromDigest(feeFullAssetID)

	to.stor.createAsset(t, feeFullAssetID)

	ch, err := to.td.createDiffTransferWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffTransferWithProofs() failed")

	correctDiff := txDiff{
		testGlobal.senderInfo.assetKeys[0]:    newBalanceDiff(-int64(tx.Amount+tx.Fee), 0, 0, 0, true),
		testGlobal.recipientInfo.assetKeys[0]: newBalanceDiff(int64(tx.Amount), 0, 0, 0, true),
		// No key-value for miner because NG is not activated
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr:    empty,
		testGlobal.recipientInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)

	to.stor.activateSponsorship(t)
	_, err = to.td.createDiffTransferWithProofs(tx, defaultDifferInfo())
	assert.Error(t, err, "createDiffTransferWithProofs() did not fail with unsponsored asset")
	err = to.stor.entities.sponsoredAssets.sponsorAsset(feeFullAssetID, 10, blockID0)
	assert.NoError(t, err, "sponsorAsset() failed")

	// without NG activation
	_, err = to.td.createDiffTransferWithProofs(tx, defaultDifferInfo())
	assert.EqualError(t, err, "sponsorship is activated, but NG is not")

	// with NG activation
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	ch, err = to.td.createDiffTransferWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffTransferWithProofs() failed with valid sponsored asset")

	feeInWaves, err := to.stor.entities.sponsoredAssets.sponsoredAssetToWaves(feeShortAssetID, tx.Fee)
	assert.NoError(t, err, "sponsoredAssetToWaves() failed")
	minerFee := calculateCurrentBlockTxFee(feeInWaves, true) // NG is activated
	correctDiff = txDiff{
		testGlobal.senderInfo.assetKeys[0]:    newBalanceDiff(-int64(tx.Amount+tx.Fee), 0, 0, 0, true),
		testGlobal.recipientInfo.assetKeys[0]: newBalanceDiff(int64(tx.Amount), 0, 0, 0, true),
		testGlobal.issuerInfo.assetKeys[0]:    newBalanceDiff(int64(tx.Fee), 0, 0, 0, true),
		testGlobal.issuerInfo.wavesKey:        newBalanceDiff(-int64(feeInWaves), 0, 0, 0, true),
		testGlobal.minerInfo.wavesKey:         newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs = map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr:    empty,
		testGlobal.recipientInfo.addr: empty,
		testGlobal.issuerInfo.addr:    empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createIssueWithSig(t *testing.T, feeUnits int) *proto.IssueWithSig {
	tx := proto.NewUnsignedIssueWithSig(testGlobal.senderInfo.pk, "name", "description", defaultQuantity, defaultDecimals, true, defaultTimestamp, uint64(feeUnits*FeeUnit))
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "Sign() failed")
	return tx
}

func createNFTIssueWithSig(t *testing.T) *proto.IssueWithSig {
	tx := proto.NewUnsignedIssueWithSig(testGlobal.senderInfo.pk, "nft", "nft asset", 1, 0, false, defaultTimestamp, defaultFee)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "Sign() failed")
	return tx
}

func TestCreateDiffIssueWithSig(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createIssueWithSig(t, 1000)
	ch, err := to.td.createDiffIssueWithSig(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffIssueWithSig() failed")

	issuedKey := byteKey(testGlobal.senderInfo.addr.ID(), *proto.NewOptionalAssetFromDigest(*tx.ID))
	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		string(issuedKey):              newBalanceDiff(int64(tx.Quantity), 0, 0, 0, false),
		testGlobal.senderInfo.wavesKey: newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:  newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createIssueWithProofs(t *testing.T, feeUnits int) *proto.IssueWithProofs {
	tx := proto.NewUnsignedIssueWithProofs(2, testGlobal.senderInfo.pk, "name", "description", defaultQuantity, defaultDecimals, true, testGlobal.scriptBytes, defaultTimestamp, uint64(feeUnits*FeeUnit))
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "Sign() failed")
	return tx
}

func createNFTIssueWithProofs(t *testing.T) *proto.IssueWithProofs {
	tx := proto.NewUnsignedIssueWithProofs(2, testGlobal.senderInfo.pk, "nfg", "nft like asset", 1, 0, false, testGlobal.scriptBytes, defaultTimestamp, defaultFee)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "Sign() failed")
	return tx
}

func TestCreateDiffIssueWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createIssueWithProofs(t, 1000)
	ch, err := to.td.createDiffIssueWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffIssueWithProofs() failed")

	issuedKey := byteKey(testGlobal.senderInfo.addr.ID(), *proto.NewOptionalAssetFromDigest(*tx.ID))
	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		string(issuedKey):              newBalanceDiff(int64(tx.Quantity), 0, 0, 0, false),
		testGlobal.senderInfo.wavesKey: newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:  newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createReissueWithSig(t *testing.T, feeUnits int) *proto.ReissueWithSig {
	tx := proto.NewUnsignedReissueWithSig(testGlobal.senderInfo.pk, testGlobal.asset0.asset.ID, defaultQuantity, false, defaultTimestamp, uint64(feeUnits*FeeUnit))
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffReissueWithSig(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createReissueWithSig(t, 1000)
	ch, err := to.td.createDiffReissueWithSig(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffReissueWithSig() failed")
	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.assetKeys[0]: newBalanceDiff(int64(tx.Quantity), 0, 0, 0, false),
		testGlobal.senderInfo.wavesKey:     newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:      newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createReissueWithProofs(t *testing.T, feeUnits int) *proto.ReissueWithProofs {
	tx := proto.NewUnsignedReissueWithProofs(2, testGlobal.senderInfo.pk, testGlobal.asset0.asset.ID, defaultQuantity, false, defaultTimestamp, uint64(feeUnits*FeeUnit))
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffReissueWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createReissueWithProofs(t, 1000)
	ch, err := to.td.createDiffReissueWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffReissueWithProofs() failed")
	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.assetKeys[0]: newBalanceDiff(int64(tx.Quantity), 0, 0, 0, false),
		testGlobal.senderInfo.wavesKey:     newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:      newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createBurnWithSig(t *testing.T) *proto.BurnWithSig {
	tx := proto.NewUnsignedBurnWithSig(testGlobal.senderInfo.pk, testGlobal.asset0.asset.ID, defaultAmount, defaultTimestamp, defaultFee)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffBurnWithSig(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createBurnWithSig(t)
	ch, err := to.td.createDiffBurnWithSig(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffBurnWithSig() failed")
	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.assetKeys[0]: newBalanceDiff(-int64(tx.Amount), 0, 0, 0, false),
		testGlobal.senderInfo.wavesKey:     newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:      newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createBurnWithProofs(t *testing.T) *proto.BurnWithProofs {
	tx := proto.NewUnsignedBurnWithProofs(2, testGlobal.senderInfo.pk, testGlobal.asset0.asset.ID, defaultAmount, defaultTimestamp, defaultFee)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffBurnWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createBurnWithProofs(t)
	ch, err := to.td.createDiffBurnWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffBurnWithProofs() failed")
	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.assetKeys[0]: newBalanceDiff(-int64(tx.Amount), 0, 0, 0, false),
		testGlobal.senderInfo.wavesKey:     newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:      newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createExchangeWithSig(t *testing.T) *proto.ExchangeWithSig {
	bo := proto.NewUnsignedOrderV1(testGlobal.senderInfo.pk, testGlobal.matcherInfo.pk, *testGlobal.asset0.asset, *testGlobal.asset1.asset, proto.Buy, 10e8, 100, 0, 0, 3)
	err := bo.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "bo.Sign() failed")
	so := proto.NewUnsignedOrderV1(testGlobal.recipientInfo.pk, testGlobal.matcherInfo.pk, *testGlobal.asset0.asset, *testGlobal.asset1.asset, proto.Sell, 10e8, 100, 0, 0, 3)
	err = so.Sign(proto.TestNetScheme, testGlobal.recipientInfo.sk)
	assert.NoError(t, err, "so.Sign() failed")
	tx := proto.NewUnsignedExchangeWithSig(bo, so, bo.Price, bo.Amount, 1, 2, defaultFee, defaultTimestamp)
	err = tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

//TODO: this function is used in test that is commented for now
//func createExchangeWithSigParams(t *testing.T, price, amount uint64) *proto.ExchangeWithSig {
//	bo := proto.NewUnsignedOrderV1(testGlobal.senderInfo.pk, testGlobal.matcherInfo.pk, *testGlobal.asset0.asset, *testGlobal.asset1.asset, proto.Buy, price, amount, 0, 0, 3)
//	err := bo.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
//	assert.NoError(t, err, "bo.Sign() failed")
//	so := proto.NewUnsignedOrderV1(testGlobal.recipientInfo.pk, testGlobal.matcherInfo.pk, *testGlobal.asset0.asset, *testGlobal.asset1.asset, proto.Sell, price, amount, 0, 0, 3)
//	err = so.Sign(proto.TestNetScheme, testGlobal.recipientInfo.sk)
//	assert.NoError(t, err, "so.Sign() failed")
//	tx := proto.NewUnsignedExchangeWithSig(bo, so, bo.Price, bo.Amount, 1, 2, defaultFee, defaultTimestamp)
//	err = tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
//	assert.NoError(t, err, "tx.Sign() failed")
//	return tx
//}

func TestCreateDiffExchangeWithSig(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createExchangeWithSig(t)
	ch, err := to.td.createDiffExchange(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffExchange() failed")
	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	price := tx.Price * tx.Amount / priceConstant
	correctDiff := txDiff{
		testGlobal.recipientInfo.assetKeys[0]: newBalanceDiff(-int64(tx.Amount), 0, 0, 0, false),
		testGlobal.recipientInfo.assetKeys[1]: newBalanceDiff(int64(price), 0, 0, 0, false),
		testGlobal.recipientInfo.wavesKey:     newBalanceDiff(-int64(tx.SellMatcherFee), 0, 0, 0, false),
		testGlobal.senderInfo.assetKeys[0]:    newBalanceDiff(int64(tx.Amount), 0, 0, 0, false),
		testGlobal.senderInfo.assetKeys[1]:    newBalanceDiff(-int64(price), 0, 0, 0, false),
		testGlobal.senderInfo.wavesKey:        newBalanceDiff(-int64(tx.BuyMatcherFee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:         newMinerFeeForcedBalanceDiff(int64(minerFee), true),
		testGlobal.matcherInfo.wavesKey: newBalanceDiff(int64(tx.SellMatcherFee+tx.BuyMatcherFee-tx.Fee), 0,
			0, 0, false),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.recipientInfo.addr: empty,
		testGlobal.senderInfo.addr:    empty,
		testGlobal.matcherInfo.addr:   empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createExchangeWithProofs(t *testing.T) *proto.ExchangeWithProofs {
	bo := proto.NewUnsignedOrderV2(testGlobal.senderInfo.pk, testGlobal.matcherInfo.pk, *testGlobal.asset0.asset, *testGlobal.asset1.asset, proto.Buy, 10e8, 100, 0, 0, 3)
	err := bo.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "bo.Sign() failed")
	so := proto.NewUnsignedOrderV2(testGlobal.recipientInfo.pk, testGlobal.matcherInfo.pk, *testGlobal.asset0.asset, *testGlobal.asset1.asset, proto.Sell, 10e8, 100, 0, 0, 3)
	err = so.Sign(proto.TestNetScheme, testGlobal.recipientInfo.sk)
	assert.NoError(t, err, "so.Sign() failed")
	tx := proto.NewUnsignedExchangeWithProofs(2, bo, so, bo.Price, bo.Amount, 1, 2, defaultFee, defaultTimestamp)
	err = tx.Sign(proto.TestNetScheme, testGlobal.matcherInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func createUnorderedExchangeWithProofs(t *testing.T, v int) *proto.ExchangeWithProofs {
	bo := proto.NewUnsignedOrderV3(testGlobal.senderInfo.pk, testGlobal.matcherInfo.pk, *testGlobal.asset0.asset, *testGlobal.asset1.asset, proto.Buy, 10e8, 100, 0, 0, 3, *testGlobal.asset2.asset)
	err := bo.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "bo.Sign() failed")
	so := proto.NewUnsignedOrderV3(testGlobal.recipientInfo.pk, testGlobal.matcherInfo.pk, *testGlobal.asset0.asset, *testGlobal.asset1.asset, proto.Sell, 10e8, 100, 0, 0, 3, *testGlobal.asset2.asset)
	err = so.Sign(proto.TestNetScheme, testGlobal.recipientInfo.sk)
	assert.NoError(t, err, "so.Sign() failed")
	tx := proto.NewUnsignedExchangeWithProofs(byte(v), so, bo, bo.Price, bo.Amount, 1, 2, defaultFee, defaultTimestamp)
	err = tx.Sign(proto.TestNetScheme, testGlobal.matcherInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffExchangeWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createExchangeWithProofs(t)
	ch, err := to.td.createDiffExchange(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffExchange() failed")
	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	price := tx.Price * tx.Amount / priceConstant
	correctDiff := txDiff{
		testGlobal.recipientInfo.assetKeys[0]: newBalanceDiff(-int64(tx.Amount), 0, 0, 0, false),
		testGlobal.recipientInfo.assetKeys[1]: newBalanceDiff(int64(price), 0, 0, 0, false),
		testGlobal.recipientInfo.wavesKey:     newBalanceDiff(-int64(tx.SellMatcherFee), 0, 0, 0, false),
		testGlobal.senderInfo.assetKeys[0]:    newBalanceDiff(int64(tx.Amount), 0, 0, 0, false),
		testGlobal.senderInfo.assetKeys[1]:    newBalanceDiff(-int64(price), 0, 0, 0, false),
		testGlobal.senderInfo.wavesKey:        newBalanceDiff(-int64(tx.BuyMatcherFee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:         newMinerFeeForcedBalanceDiff(int64(minerFee), true),
		testGlobal.matcherInfo.wavesKey: newBalanceDiff(int64(tx.SellMatcherFee+tx.BuyMatcherFee-tx.Fee), 0,
			0, 0, false),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.recipientInfo.addr: empty,
		testGlobal.senderInfo.addr:    empty,
		testGlobal.matcherInfo.addr:   empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

type orderBuildTypeID byte

const (
	orderV3 orderBuildTypeID = iota + 1
	orderV4
	ethereumOrderV4
)

type orderBuildInfo struct {
	orderBuildTypeID orderBuildTypeID
	price            uint64
	amount           uint64
}

func createExchangeWithProofsWithMixedOrders(t *testing.T, txVersion byte, buyInfo, sellInfo orderBuildInfo) *proto.ExchangeWithProofs {
	var bo proto.Order
	switch buyInfo.orderBuildTypeID {
	case orderV3:
		boV3 := proto.NewUnsignedOrderV3(testGlobal.senderInfo.pk, testGlobal.matcherInfo.pk, *testGlobal.asset0.asset, *testGlobal.asset1.asset, proto.Buy, buyInfo.price, buyInfo.amount, 0, 0, 3, *testGlobal.asset2.asset)
		err := boV3.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
		require.NoError(t, err, "boV3.Sign() failed")
		bo = boV3
	case orderV4:
		boV4 := proto.NewUnsignedOrderV4(
			testGlobal.senderInfo.pk,
			testGlobal.matcherInfo.pk,
			*testGlobal.asset0.asset,
			*testGlobal.asset1.asset,
			proto.Buy,
			buyInfo.price,
			buyInfo.amount,
			0,
			0,
			3,
			*testGlobal.asset2.asset,
			proto.OrderPriceModeDefault,
			proto.Attachment{},
		)
		err := boV4.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
		require.NoError(t, err, "boV4.Sign() failed")
		bo = boV4
	case ethereumOrderV4:
		eboV4 := proto.NewUnsignedEthereumOrderV4(
			&testGlobal.senderEthInfo.pk,
			testGlobal.matcherInfo.pk,
			*testGlobal.asset0.asset,
			*testGlobal.asset1.asset,
			proto.Buy,
			buyInfo.price,
			buyInfo.amount,
			0,
			0,
			3,
			*testGlobal.asset2.asset,
			proto.OrderPriceModeDefault,
			proto.Attachment{},
		)
		err := eboV4.EthereumSign(proto.TestNetScheme, &testGlobal.senderEthInfo.sk)
		require.NoError(t, err, "eboV4.EthereumSign() failed")
		bo = eboV4
	default:
		require.Fail(t, "unknown orderBuildTypeID in buy order")
		return nil
	}

	var so proto.Order
	switch sellInfo.orderBuildTypeID {
	case orderV3:
		soV3 := proto.NewUnsignedOrderV3(
			testGlobal.recipientInfo.pk,
			testGlobal.matcherInfo.pk,
			*testGlobal.asset0.asset,
			*testGlobal.asset1.asset,
			proto.Sell,
			sellInfo.price,
			sellInfo.amount,
			0,
			0,
			3,
			*testGlobal.asset2.asset,
		)
		err := soV3.Sign(proto.TestNetScheme, testGlobal.recipientInfo.sk)
		require.NoError(t, err, "soV3.Sign() failed")
		so = soV3
	case orderV4:
		soV4 := proto.NewUnsignedOrderV4(
			testGlobal.recipientInfo.pk,
			testGlobal.matcherInfo.pk,
			*testGlobal.asset0.asset,
			*testGlobal.asset1.asset,
			proto.Sell,
			sellInfo.price,
			sellInfo.amount,
			0,
			0,
			3,
			*testGlobal.asset2.asset,
			proto.OrderPriceModeDefault,
			proto.Attachment{},
		)
		err := soV4.Sign(proto.TestNetScheme, testGlobal.recipientInfo.sk)
		require.NoError(t, err, "soV4.Sign() failed")
		so = soV4
	case ethereumOrderV4:
		esoV4 := proto.NewUnsignedEthereumOrderV4(
			&testGlobal.recipientEthInfo.pk,
			testGlobal.matcherInfo.pk,
			*testGlobal.asset0.asset,
			*testGlobal.asset1.asset,
			proto.Sell,
			sellInfo.price,
			sellInfo.amount,
			0,
			0,
			3,
			*testGlobal.asset2.asset,
			proto.OrderPriceModeDefault,
			proto.Attachment{},
		)
		err := esoV4.EthereumSign(proto.TestNetScheme, &testGlobal.recipientEthInfo.sk)
		require.NoError(t, err, "esoV4.EthereumSign() failed")
		so = esoV4
	default:
		require.Fail(t, "unknown orderBuildTypeID in sell order")
		return nil
	}

	tx := proto.NewUnsignedExchangeWithProofs(txVersion, bo, so, sellInfo.price, bo.GetAmount(), 1, 2, defaultFee, defaultTimestamp)
	err := tx.Sign(proto.TestNetScheme, testGlobal.matcherInfo.sk)
	require.NoError(t, err, "tx.Sign() failed")
	return tx
}

func createExchangeWithProofsWithSameOrders(t *testing.T, txVersion byte, info orderBuildInfo) *proto.ExchangeWithProofs {
	return createExchangeWithProofsWithMixedOrders(t, txVersion, info, info)
}

func createExchangeV3WithProofsWithSameOrders(t *testing.T, info orderBuildInfo) *proto.ExchangeWithProofs {
	return createExchangeWithProofsWithSameOrders(t, 3, info)
}

func createExchangeV3WithProofsWithMixedOrders(t *testing.T, buyInfo, sellInfo orderBuildInfo) *proto.ExchangeWithProofs {
	return createExchangeWithProofsWithMixedOrders(t, 3, buyInfo, sellInfo)
}

func createExchangeV2WithProofsWithOrdersV3(t *testing.T, info orderBuildInfo) *proto.ExchangeWithProofs {
	info.orderBuildTypeID = orderV3
	return createExchangeWithProofsWithSameOrders(t, 2, info)
}

func TestCreateDiffExchangeV2WithProofsWithOrdersV3(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createExchangeV2WithProofsWithOrdersV3(t, orderBuildInfo{
		price:  10e8,
		amount: 100,
	})
	ch, err := to.td.createDiffExchange(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffExchange() failed")
	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	price := tx.Price * tx.Amount / priceConstant
	correctDiff := txDiff{
		testGlobal.recipientInfo.assetKeys[0]: newBalanceDiff(-int64(tx.Amount), 0, 0, 0, false),
		testGlobal.recipientInfo.assetKeys[1]: newBalanceDiff(int64(price), 0, 0, 0, false),
		testGlobal.recipientInfo.assetKeys[2]: newBalanceDiff(-int64(tx.SellMatcherFee), 0, 0, 0, false),
		testGlobal.senderInfo.assetKeys[0]:    newBalanceDiff(int64(tx.Amount), 0, 0, 0, false),
		testGlobal.senderInfo.assetKeys[1]:    newBalanceDiff(-int64(price), 0, 0, 0, false),
		testGlobal.senderInfo.assetKeys[2]:    newBalanceDiff(-int64(tx.BuyMatcherFee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:         newMinerFeeForcedBalanceDiff(int64(minerFee), true),
		testGlobal.matcherInfo.wavesKey:       newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.matcherInfo.assetKeys[2]:   newBalanceDiff(int64(tx.SellMatcherFee+tx.BuyMatcherFee), 0, 0, 0, false),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.recipientInfo.addr: empty,
		testGlobal.senderInfo.addr:    empty,
		testGlobal.matcherInfo.addr:   empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func TestCreateDiffExchangeV3WithProofsWithMixedOrders(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	const (
		asset0Decimals = 5
		asset1Decimals = 8
	)
	priceDecimalsDiffMultiplier := uint64(math.Pow(10, asset1Decimals-asset0Decimals))

	to.stor.createAssetWithDecimals(t, testGlobal.asset0.asset.ID, asset0Decimals)
	to.stor.createAssetWithDecimals(t, testGlobal.asset1.asset.ID, asset1Decimals)

	tests := []struct {
		buy           orderBuildInfo
		sell          orderBuildInfo
		senderInfo    testWavesAddr
		recipientInfo testWavesAddr
	}{
		{
			buy:           orderBuildInfo{ethereumOrderV4, 10 * priceConstant, 100},
			sell:          orderBuildInfo{ethereumOrderV4, 10 * priceConstant, 100},
			senderInfo:    testGlobal.senderEthInfo,
			recipientInfo: testGlobal.recipientEthInfo,
		},
		{
			buy:           orderBuildInfo{orderV4, 11 * priceConstant, 111},
			sell:          orderBuildInfo{orderV4, 11 * priceConstant, 111},
			senderInfo:    testGlobal.senderInfo,
			recipientInfo: testGlobal.recipientInfo,
		},
		{
			buy:           orderBuildInfo{orderV3, 45 * priceConstant * priceDecimalsDiffMultiplier, 432},
			sell:          orderBuildInfo{orderV3, 45 * priceConstant, 432},
			senderInfo:    testGlobal.senderInfo,
			recipientInfo: testGlobal.recipientInfo,
		},

		{
			buy:           orderBuildInfo{orderV4, 125 * priceConstant, 110},
			sell:          orderBuildInfo{ethereumOrderV4, 125 * priceConstant, 110},
			senderInfo:    testGlobal.senderInfo,
			recipientInfo: testGlobal.recipientEthInfo,
		},
		{
			buy:           orderBuildInfo{orderV3, 114 * priceConstant * priceDecimalsDiffMultiplier, 118},
			sell:          orderBuildInfo{ethereumOrderV4, 114 * priceConstant, 118},
			senderInfo:    testGlobal.senderInfo,
			recipientInfo: testGlobal.recipientEthInfo,
		},

		{
			buy:           orderBuildInfo{ethereumOrderV4, 150 * priceConstant, 1000},
			sell:          orderBuildInfo{orderV4, 150 * priceConstant, 1000},
			senderInfo:    testGlobal.senderEthInfo,
			recipientInfo: testGlobal.recipientInfo,
		},
		{
			buy:           orderBuildInfo{ethereumOrderV4, 42 * priceConstant, 21},
			sell:          orderBuildInfo{orderV3, 42 * priceConstant, 21},
			senderInfo:    testGlobal.senderEthInfo,
			recipientInfo: testGlobal.recipientInfo,
		},

		{
			buy:           orderBuildInfo{orderV4, 42 * priceConstant, 21},
			sell:          orderBuildInfo{orderV3, 42 * priceConstant, 21},
			senderInfo:    testGlobal.senderInfo,
			recipientInfo: testGlobal.recipientInfo,
		},
		{
			buy:           orderBuildInfo{orderV3, 45 * priceConstant * priceDecimalsDiffMultiplier, 432},
			sell:          orderBuildInfo{orderV4, 45 * priceConstant, 432},
			senderInfo:    testGlobal.senderInfo,
			recipientInfo: testGlobal.recipientInfo,
		},
	}

	for _, tc := range tests {
		tx := createExchangeV3WithProofsWithMixedOrders(t, tc.buy, tc.sell)
		ch, err := to.td.createDiffExchange(tx, defaultDifferInfo())
		assert.NoError(t, err, "createDiffExchange() failed")
		minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
		price := priceDecimalsDiffMultiplier * tx.Price * tx.Amount / priceConstant
		correctDiff := txDiff{
			tc.senderInfo.AssetKeys()[0]:        newBalanceDiff(int64(tx.Amount), 0, 0, 0, false),
			tc.senderInfo.AssetKeys()[1]:        newBalanceDiff(-int64(price), 0, 0, 0, false),
			tc.senderInfo.AssetKeys()[2]:        newBalanceDiff(-int64(tx.BuyMatcherFee), 0, 0, 0, false),
			tc.recipientInfo.AssetKeys()[0]:     newBalanceDiff(-int64(tx.Amount), 0, 0, 0, false),
			tc.recipientInfo.AssetKeys()[1]:     newBalanceDiff(int64(price), 0, 0, 0, false),
			tc.recipientInfo.AssetKeys()[2]:     newBalanceDiff(-int64(tx.SellMatcherFee), 0, 0, 0, false),
			testGlobal.minerInfo.wavesKey:       newMinerFeeForcedBalanceDiff(int64(minerFee), true),
			testGlobal.matcherInfo.wavesKey:     newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
			testGlobal.matcherInfo.assetKeys[2]: newBalanceDiff(int64(tx.SellMatcherFee+tx.BuyMatcherFee), 0, 0, 0, false),
		}
		assert.Equal(t, correctDiff, ch.diff)
		correctAddrs := map[proto.WavesAddress]struct{}{
			tc.recipientInfo.Address():  empty,
			tc.senderInfo.Address():     empty,
			testGlobal.matcherInfo.addr: empty,
		}
		assert.Equal(t, correctAddrs, ch.addrs)
	}
}

// TODO: This test is based on real transaction from Testnet https://wavesexplorer.com/testnet/tx/6cEuK2q1FzhcVhiHUhYZXiZigroqTiRQ2Zswg139fcFW
// and produces an incorrect or unexpected diff, should be fixes some how
//
//	func TestCreateDiffExchangeWithSignature(t *testing.T) {
//		to, path := createDifferTestObjects(t, checkerInfo)
//
//		to.stor.createAssetWithDecimals(t, testGlobal.asset0.asset.ID, 8)
//		to.stor.createAssetWithDecimals(t, testGlobal.asset1.asset.ID, 8)
//
//		amount := uint64(394)
//		price := uint64(251566)
//
//		tx := createExchangeWithSigParams(t, price, amount)
//		ch, err := to.td.createDiffExchange(tx, defaultDifferInfo(t))
//		assert.NoError(t, err, "createDiffExchange() failed")
//
//		priceAmount := price * amount
//		correctDiff := txDiff{
//			testGlobal.recipientInfo.assetKeys[0]: newBalanceDiff(-int64(amount), 0, 0, false),
//			testGlobal.recipientInfo.assetKeys[1]: newBalanceDiff(int64(priceAmount), 0, 0, false),
//			testGlobal.recipientInfo.assetKeys[2]: newBalanceDiff(-int64(tx.SellMatcherFee), 0, 0, false),
//			testGlobal.senderInfo.assetKeys[0]:    newBalanceDiff(int64(amount), 0, 0, false),
//			testGlobal.senderInfo.assetKeys[1]:    newBalanceDiff(-int64(priceAmount), 0, 0, false),
//			testGlobal.senderInfo.assetKeys[2]:    newBalanceDiff(-int64(tx.BuyMatcherFee), 0, 0, false),
//			testGlobal.minerInfo.wavesKey:         newBalanceDiff(int64(tx.Fee), 0, 0, false),
//			testGlobal.matcherInfo.wavesKey:       newBalanceDiff(-int64(tx.Fee), 0, 0, false),
//			testGlobal.matcherInfo.assetKeys[2]:   newBalanceDiff(int64(tx.SellMatcherFee+tx.BuyMatcherFee), 0, 0, false),
//		}
//		correctAddrs := map[proto.Address]struct{}{
//			testGlobal.recipientInfo.addr: empty,
//			testGlobal.senderInfo.addr:    empty,
//			testGlobal.matcherInfo.addr:   empty,
//		}
//
//		assert.Equal(t, correctDiff, ch.diff)
//		assert.Equal(t, correctAddrs, ch.addrs)
//	}
func TestCreateDiffExchangeV3WithProofsWithOrdersV4(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	to.stor.createAssetWithDecimals(t, testGlobal.asset0.asset.ID, 0)
	to.stor.createAssetWithDecimals(t, testGlobal.asset1.asset.ID, 8)

	amount := uint64(1)
	price := uint64(10 * priceConstant)

	tx3o4 := createExchangeV3WithProofsWithSameOrders(t, orderBuildInfo{
		orderBuildTypeID: orderV4,
		price:            price,
		amount:           amount,
	})
	ch1, err := to.td.createDiffExchange(tx3o4, defaultDifferInfo())
	assert.NoError(t, err, "createDiffExchange() failed")

	tx2o3 := createExchangeV2WithProofsWithOrdersV3(t, orderBuildInfo{
		price:  10 * priceConstant * priceConstant,
		amount: amount,
	})
	ch2, err := to.td.createDiffExchange(tx2o3, defaultDifferInfo())
	assert.NoError(t, err, "createDiffExchange() failed")

	tx3mo := createExchangeV3WithProofsWithMixedOrders(t,
		orderBuildInfo{
			orderBuildTypeID: orderV3,
			price:            10 * priceConstant * priceConstant,
			amount:           amount,
		},
		orderBuildInfo{
			orderBuildTypeID: orderV4,
			price:            10 * priceConstant,
			amount:           amount,
		},
	)

	ch3, err := to.td.createDiffExchange(tx3mo, defaultDifferInfo())
	assert.NoError(t, err, "createDiffExchange() failed")

	minerFee := calculateCurrentBlockTxFee(tx3o4.Fee, true) // NG is activated
	priceAmount := price * amount
	correctDiff := txDiff{
		testGlobal.recipientInfo.assetKeys[0]: newBalanceDiff(-int64(amount), 0, 0, 0, false),
		testGlobal.recipientInfo.assetKeys[1]: newBalanceDiff(int64(priceAmount), 0, 0, 0, false),
		testGlobal.recipientInfo.assetKeys[2]: newBalanceDiff(-int64(tx3o4.SellMatcherFee), 0, 0, 0, false),
		testGlobal.senderInfo.assetKeys[0]:    newBalanceDiff(int64(amount), 0, 0, 0, false),
		testGlobal.senderInfo.assetKeys[1]:    newBalanceDiff(-int64(priceAmount), 0, 0, 0, false),
		testGlobal.senderInfo.assetKeys[2]:    newBalanceDiff(-int64(tx3o4.BuyMatcherFee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:         newMinerFeeForcedBalanceDiff(int64(minerFee), true),
		testGlobal.matcherInfo.wavesKey:       newBalanceDiff(-int64(tx3o4.Fee), 0, 0, 0, false),
		testGlobal.matcherInfo.assetKeys[2]: newBalanceDiff(int64(tx3o4.SellMatcherFee+tx3o4.BuyMatcherFee), 0,
			0, 0, false),
	}
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.recipientInfo.addr: empty,
		testGlobal.senderInfo.addr:    empty,
		testGlobal.matcherInfo.addr:   empty,
	}

	assert.Equal(t, correctDiff, ch1.diff)
	assert.Equal(t, correctAddrs, ch1.addrs)
	assert.Equal(t, correctDiff, ch2.diff)
	assert.Equal(t, correctAddrs, ch2.addrs)
	assert.Equal(t, correctDiff, ch3.diff)
	assert.Equal(t, correctAddrs, ch3.addrs)
}

func createLeaseWithSig(t *testing.T) *proto.LeaseWithSig {
	tx := proto.NewUnsignedLeaseWithSig(testGlobal.senderInfo.pk, proto.NewRecipientFromAddress(testGlobal.recipientInfo.addr), defaultAmount, defaultFee, defaultTimestamp)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "Sign() failed")
	return tx
}

func TestCreateDiffLeaseWithSig(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createLeaseWithSig(t)
	ch, err := to.td.createDiffLeaseWithSig(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffLeaseWithSig() failed")

	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.wavesKey:    newBalanceDiff(-int64(tx.Fee), 0, int64(tx.Amount), 0, false),
		testGlobal.recipientInfo.wavesKey: newBalanceDiff(0, int64(tx.Amount), 0, 0, false),
		testGlobal.minerInfo.wavesKey:     newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.recipientInfo.addr: empty,
		testGlobal.senderInfo.addr:    empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createLeaseWithProofs(t *testing.T) *proto.LeaseWithProofs {
	tx := proto.NewUnsignedLeaseWithProofs(2, testGlobal.senderInfo.pk, proto.NewRecipientFromAddress(testGlobal.recipientInfo.addr), defaultAmount, defaultFee, defaultTimestamp)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "Sign() failed")
	return tx
}

func TestCreateDiffLeaseWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createLeaseWithProofs(t)
	ch, err := to.td.createDiffLeaseWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffLeaseWithProofs() failed")

	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.wavesKey:    newBalanceDiff(-int64(tx.Fee), 0, int64(tx.Amount), 0, false),
		testGlobal.recipientInfo.wavesKey: newBalanceDiff(0, int64(tx.Amount), 0, 0, false),
		testGlobal.minerInfo.wavesKey:     newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.recipientInfo.addr: empty,
		testGlobal.senderInfo.addr:    empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createLeaseCancelWithSig(t *testing.T, leaseID crypto.Digest) *proto.LeaseCancelWithSig {
	tx := proto.NewUnsignedLeaseCancelWithSig(testGlobal.senderInfo.pk, leaseID, defaultFee, defaultTimestamp)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffLeaseCancelWithSig(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	leaseTx := createLeaseWithSig(t)
	info := defaultPerformerInfo()
	to.stor.addBlock(t, blockID0)
	_, err := to.th.performTx(leaseTx, info, false, nil, true, nil)
	assert.NoError(t, err, "performLeaseWithSig failed")

	tx := createLeaseCancelWithSig(t, *leaseTx.ID)
	ch, err := to.td.createDiffLeaseCancelWithSig(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffLeaseCancelWithSig() failed")

	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.wavesKey:    newBalanceDiff(-int64(tx.Fee), 0, -int64(leaseTx.Amount), 0, false),
		testGlobal.recipientInfo.wavesKey: newBalanceDiff(0, -int64(leaseTx.Amount), 0, 0, false),
		testGlobal.minerInfo.wavesKey:     newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.recipientInfo.addr: empty,
		testGlobal.senderInfo.addr:    empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createLeaseCancelWithProofs(t *testing.T, leaseID crypto.Digest) *proto.LeaseCancelWithProofs {
	tx := proto.NewUnsignedLeaseCancelWithProofs(2, testGlobal.senderInfo.pk, leaseID, defaultFee, defaultTimestamp)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffLeaseCancelWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	leaseTx := createLeaseWithProofs(t)
	info := defaultPerformerInfo()
	to.stor.addBlock(t, blockID0)
	_, err := to.th.performTx(leaseTx, info, false, nil, true, nil)
	assert.NoError(t, err, "performLeaseWithProofs failed")

	tx := createLeaseCancelWithProofs(t, *leaseTx.ID)
	ch, err := to.td.createDiffLeaseCancelWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffLeaseCancelWithProofs() failed")

	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.wavesKey:    newBalanceDiff(-int64(tx.Fee), 0, -int64(leaseTx.Amount), 0, false),
		testGlobal.recipientInfo.wavesKey: newBalanceDiff(0, -int64(leaseTx.Amount), 0, 0, false),
		testGlobal.minerInfo.wavesKey:     newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.recipientInfo.addr: empty,
		testGlobal.senderInfo.addr:    empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createCreateAliasWithSig(t *testing.T) *proto.CreateAliasWithSig {
	aliasStr := "alias"
	aliasFull := fmt.Sprintf("alias:W:%s", aliasStr)
	alias, err := proto.NewAliasFromString(aliasFull)
	assert.NoError(t, err, "NewAliasFromString() failed")
	tx := proto.NewUnsignedCreateAliasWithSig(testGlobal.senderInfo.pk, *alias, defaultFee, defaultTimestamp)
	err = tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffCreateAliasWithSig(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createCreateAliasWithSig(t)
	ch, err := to.td.createDiffCreateAliasWithSig(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffCreateAliasWithSig failed")

	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.wavesKey: newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:  newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createCreateAliasWithProofs(t *testing.T) *proto.CreateAliasWithProofs {
	aliasStr := "alias"
	aliasFull := fmt.Sprintf("alias:W:%s", aliasStr)
	alias, err := proto.NewAliasFromString(aliasFull)
	assert.NoError(t, err, "NewAliasFromString() failed")
	tx := proto.NewUnsignedCreateAliasWithProofs(2, testGlobal.senderInfo.pk, *alias, defaultFee, defaultTimestamp)
	err = tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffCreateAliasWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createCreateAliasWithProofs(t)
	ch, err := to.td.createDiffCreateAliasWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffCreateAliasWithProofs failed")

	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.wavesKey: newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:  newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func generateMassTransferEntries(t *testing.T, entriesNum int) []proto.MassTransferEntry {
	res := make([]proto.MassTransferEntry, entriesNum)
	for i := range entriesNum {
		amount := uint64(i)
		rcp := generateRandomRecipient(t)
		entry := proto.MassTransferEntry{Recipient: rcp, Amount: amount}
		res[i] = entry
	}
	return res
}

func createMassTransferWithProofs(t *testing.T, transfers []proto.MassTransferEntry) *proto.MassTransferWithProofs {
	tx := proto.NewUnsignedMassTransferWithProofs(1, testGlobal.senderInfo.pk, *testGlobal.asset0.asset, transfers, defaultFee, defaultTimestamp, []byte("attachment"))
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffMassTransferWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	entriesNum := 66
	entries := generateMassTransferEntries(t, entriesNum)
	tx := createMassTransferWithProofs(t, entries)
	ch, err := to.td.createDiffMassTransferWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffMassTransferWithProofs failed")

	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.wavesKey: newBalanceDiff(-int64(tx.Fee), 0, 0, 0, true),
		testGlobal.minerInfo.wavesKey:  newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	for _, entry := range entries {
		recipientAddr, err := recipientToAddress(entry.Recipient, to.stor.entities.aliases)
		assert.NoError(t, err, "recipientToAddress() failed")
		err = correctDiff.appendBalanceDiff(
			byteKey(recipientAddr.ID(), tx.Asset),
			newBalanceDiff(int64(entry.Amount), 0, 0, 0, true))
		assert.NoError(t, err, "appendBalanceDiff() failed")
		err = correctDiff.appendBalanceDiff(
			byteKey(testGlobal.senderInfo.addr.ID(), tx.Asset),
			newBalanceDiff(-int64(entry.Amount), 0, 0, 0, true))
		assert.NoError(t, err, "appendBalanceDiff() failed")
		correctAddrs[recipientAddr] = empty
	}
	assert.Equal(t, correctDiff, ch.diff)
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createDataWithProofs(t *testing.T, entriesNum int) *proto.DataWithProofs {
	tx := proto.NewUnsignedDataWithProofs(1, testGlobal.senderInfo.pk, defaultFee, defaultTimestamp)
	for range entriesNum {
		entry := &proto.IntegerDataEntry{Key: "TheKey", Value: int64(666)}
		tx.Entries = append(tx.Entries, entry)
	}
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "Sign() failed")
	return tx
}

func TestCreateDiffDataWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createDataWithProofs(t, 1)
	ch, err := to.td.createDiffDataWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffDataWithProofs failed")

	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.wavesKey: newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:  newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createSponsorshipWithProofs(t *testing.T, fee uint64) *proto.SponsorshipWithProofs {
	tx := proto.NewUnsignedSponsorshipWithProofs(1, testGlobal.senderInfo.pk, testGlobal.asset0.asset.ID, defaultQuantity, FeeUnit*fee, defaultTimestamp)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffSponsorshipWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createSponsorshipWithProofs(t, 1000)
	ch, err := to.td.createDiffSponsorshipWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffSponsorshipWithProofs failed")

	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.wavesKey: newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:  newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createSetScriptWithProofs(t *testing.T, customScriptBytes ...[]byte) *proto.SetScriptWithProofs {
	require.Less(t, len(customScriptBytes), 2, "len(customScriptBytes) should be 0 or 1")
	scriptBytes := testGlobal.scriptBytes
	if len(customScriptBytes) != 0 {
		scriptBytes = customScriptBytes[0]
	}
	feeConst, ok := feeConstants[proto.SetScriptTransaction]
	assert.Equal(t, ok, true)
	tx := proto.NewUnsignedSetScriptWithProofs(1, testGlobal.senderInfo.pk, scriptBytes, FeeUnit*feeConst, defaultTimestamp)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffSetScriptWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createSetScriptWithProofs(t)
	ch, err := to.td.createDiffSetScriptWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffSetScriptWithProofs failed")

	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.wavesKey: newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:  newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createSetAssetScriptWithProofs(t *testing.T) *proto.SetAssetScriptWithProofs {
	feeConst, ok := feeConstants[proto.SetAssetScriptTransaction]
	assert.Equal(t, ok, true)
	tx := proto.NewUnsignedSetAssetScriptWithProofs(1, testGlobal.senderInfo.pk, testGlobal.asset0.asset.ID, testGlobal.scriptBytes, FeeUnit*feeConst, defaultTimestamp)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffSetAssetScriptWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createSetAssetScriptWithProofs(t)
	ch, err := to.td.createDiffSetAssetScriptWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffSetAssetScriptWithProofs failed")

	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.wavesKey: newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.minerInfo.wavesKey:  newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createInvokeScriptWithProofs(t *testing.T, pmts proto.ScriptPayments, fc proto.FunctionCall, feeAsset proto.OptionalAsset, fee uint64) *proto.InvokeScriptWithProofs {
	tx := proto.NewUnsignedInvokeScriptWithProofs(1, testGlobal.senderInfo.pk, proto.NewRecipientFromAddress(testGlobal.recipientInfo.addr), fc, pmts, feeAsset, fee, defaultTimestamp)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffInvokeScriptWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	feeConst, ok := feeConstants[proto.InvokeScriptTransaction]
	assert.Equal(t, ok, true)
	paymentAmount0 := uint64(100500)
	paymentAmount1 := uint64(90)
	paymentAmount2 := uint64(42)
	pmts := []proto.ScriptPayment{
		{Amount: paymentAmount0, Asset: *testGlobal.asset0.asset},
		{Amount: paymentAmount1, Asset: proto.NewOptionalAssetWaves()},
		{Amount: paymentAmount2, Asset: *testGlobal.asset0.asset},
	}
	totalAssetAmount := paymentAmount0 + paymentAmount2
	totalWavesAmount := paymentAmount1
	tx := createInvokeScriptWithProofs(t, pmts, proto.FunctionCall{}, *testGlobal.asset0.asset, feeConst*FeeUnit)

	feeFullAssetID := tx.FeeAsset.ID
	feeShortAssetID := proto.AssetIDFromDigest(feeFullAssetID)

	to.stor.createAsset(t, feeFullAssetID)

	to.stor.activateSponsorship(t)
	_, err := to.td.createDiffInvokeScriptWithProofs(tx, defaultDifferInfo())
	assert.Error(t, err, "createDiffInvokeScriptWithProofs() did not fail with unsponsored asset")
	err = to.stor.entities.sponsoredAssets.sponsorAsset(feeFullAssetID, 10, blockID0)
	assert.NoError(t, err, "sponsorAsset() failed")
	ch, err := to.td.createDiffInvokeScriptWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffInvokeScriptWithProofs() failed with valid sponsored asset")

	feeInWaves, err := to.stor.entities.sponsoredAssets.sponsoredAssetToWaves(feeShortAssetID, tx.Fee)
	assert.NoError(t, err, "sponsoredAssetToWaves() failed")
	minerFee := calculateCurrentBlockTxFee(feeInWaves, true) // NG is activated
	recipientAssetDiff := balanceDiff{
		balance:                      ich(int64(totalAssetAmount)),
		updateMinIntermediateBalance: true,
		minBalance:                   ich(int64(paymentAmount0)),
	}
	correctDiff := txDiff{
		testGlobal.senderInfo.assetKeys[0]:    newBalanceDiff(-int64(tx.Fee+totalAssetAmount), 0, 0, 0, true),
		testGlobal.senderInfo.wavesKey:        newBalanceDiff(-int64(totalWavesAmount), 0, 0, 0, true),
		testGlobal.recipientInfo.assetKeys[0]: recipientAssetDiff,
		testGlobal.recipientInfo.wavesKey:     newBalanceDiff(int64(totalWavesAmount), 0, 0, 0, true),
		testGlobal.issuerInfo.assetKeys[0]:    newBalanceDiff(int64(tx.Fee), 0, 0, 0, true),
		testGlobal.issuerInfo.wavesKey:        newBalanceDiff(-int64(feeInWaves), 0, 0, 0, true),
		testGlobal.minerInfo.wavesKey:         newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr:    empty,
		testGlobal.recipientInfo.addr: empty,
		testGlobal.issuerInfo.addr:    empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func TestCreateDiffCommitToGenerationWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createDifferTestObjects(t, info)
	to.stor.addBlock(t, blockID0)
	to.stor.activateSponsorship(t)
	to.stor.activateFeature(t, int16(settings.NG))
	to.stor.activateFeature(t, int16(settings.DeterministicFinality))

	const (
		fee     = 1000_0000     // 0.1 WAVES.
		deposit = 100_0000_0000 // 100 WAVES.
	)

	tx := createCommitToGenerationWithProofs(t, 10_002)

	ch, err := to.td.createDiffCommitToGenerationWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err)

	minerFee := calculateCurrentBlockTxFee(fee, true)
	correctDiff := txDiff{
		testGlobal.senderInfo.wavesKey: newBalanceDiff(-int64(fee), 0, 0, deposit, true),
		testGlobal.minerInfo.wavesKey:  newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createUpdateAssetInfoWithProofs(t *testing.T) *proto.UpdateAssetInfoWithProofs {
	return createUpdateAssetInfoForAssetWithProofs(t, testGlobal.asset0.asset.ID)
}

func createUpdateAssetInfoForAssetWithProofs(t *testing.T, assetID crypto.Digest) *proto.UpdateAssetInfoWithProofs {
	tx := proto.NewUnsignedUpdateAssetInfoWithProofs(
		1,
		assetID,
		testGlobal.senderInfo.pk,
		"noname",
		"someDescription",
		defaultTimestamp,
		*testGlobal.asset1.asset,
		defaultFee,
	)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

func TestCreateDiffUpdateAssetInfoWithProofs(t *testing.T) {
	checkerInfo := defaultCheckerInfo()
	to := createDifferTestObjects(t, checkerInfo)
	to.stor.addBlock(t, blockID0) // act as genesis block
	to.stor.activateFeature(t, int16(settings.NG))

	tx := createUpdateAssetInfoWithProofs(t)
	ch, err := to.td.createDiffUpdateAssetInfoWithProofs(tx, defaultDifferInfo())
	assert.NoError(t, err, "createDiffUpdateAssetInfoWithProofs() failed")

	minerFee := calculateCurrentBlockTxFee(tx.Fee, true) // NG is activated
	correctDiff := txDiff{
		testGlobal.senderInfo.assetKeys[1]: newBalanceDiff(-int64(tx.Fee), 0, 0, 0, false),
		testGlobal.minerInfo.assetKeys[1]:  newMinerFeeForcedBalanceDiff(int64(minerFee), true),
	}
	assert.Equal(t, correctDiff, ch.diff)
	correctAddrs := map[proto.WavesAddress]struct{}{
		testGlobal.senderInfo.addr: empty,
	}
	assert.Equal(t, correctAddrs, ch.addrs)
}

func createInvokeExpressionWithProofs(t *testing.T, expression proto.B64Bytes, feeAsset proto.OptionalAsset, fee uint64) *proto.InvokeExpressionTransactionWithProofs {
	tx := proto.NewUnsignedInvokeExpressionWithProofs(1, testGlobal.senderInfo.pk, expression, feeAsset, fee, defaultTimestamp)
	err := tx.Sign(proto.TestNetScheme, testGlobal.senderInfo.sk)
	assert.NoError(t, err, "tx.Sign() failed")
	return tx
}

type txOption[T any] func(tx T) T

func withTimestamp[T interface {
	*proto.CommitToGenerationWithProofs
}](ts uint64) txOption[T] {
	return func(tx T) T {
		(*tx).Timestamp = ts
		return tx
	}
}

func withFee[T interface {
	*proto.CommitToGenerationWithProofs
}](fee uint64) txOption[T] {
	return func(tx T) T {
		(*tx).Fee = fee
		return tx
	}
}

// createCommitToGenerationWithProofs creates a commitment of testGlobal.senderInfo with a proof of possession that is
// not bound to the sender (the form before the Finality Improvements rules).
func createCommitToGenerationWithProofs(
	t testing.TB, start uint32, opts ...txOption[*proto.CommitToGenerationWithProofs],
) *proto.CommitToGenerationWithProofs {
	return createCommitToGenerationWithProofsBy(t, testGlobal.senderInfo, start, nil, opts...)
}

// createCommitToGenerationWithProofsBy creates a commitment of the given sender to the testGlobal.endorserPK.
// The proof of possession is bound to the popSender if it is not nil, see bls.BuildPoPMessage.
// Passing a popSender other than the sender's public key gives a proof copied from another account's commitment.
func createCommitToGenerationWithProofsBy(
	t testing.TB, sender *testWavesAddrData, start uint32, popSender *crypto.PublicKey,
	opts ...txOption[*proto.CommitToGenerationWithProofs],
) *proto.CommitToGenerationWithProofs {
	const fee = 10_000_000 // 0.1 WAVES.
	_, sig, popErr := bls.ProvePoP(testGlobal.endorserSK, testGlobal.endorserPK, start, popSender)
	require.NoError(t, popErr, "ProvePoP() failed")
	tx := proto.NewUnsignedCommitToGenerationWithProofs(1, sender.pk, start, testGlobal.endorserPK,
		sig, fee, defaultTimestamp)
	for _, opt := range opts {
		tx = opt(tx)
	}
	err := tx.Sign(proto.MainNetScheme, sender.sk)
	require.NoError(t, err, "tx.Sign() failed")
	return tx
}
