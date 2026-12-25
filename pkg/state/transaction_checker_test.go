package state

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride"
	"github.com/wavesplatform/gowaves/pkg/ride/ast"
	"github.com/wavesplatform/gowaves/pkg/ride/compiler"
	"github.com/wavesplatform/gowaves/pkg/ride/serialization"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

var (
	genSig = crypto.MustSignatureFromBase58(genesisSignature)
)

type checkerTestObjects struct {
	stor *testStorageObjects
	tc   *transactionChecker
	th   *transactionHandler
}

func createCheckerTestObjects(t *testing.T, checkerInfo *checkerInfo) *checkerTestObjects {
	return createCheckerTestObjectsWithStor(t, checkerInfo, createStorageObjects(t, true))
}

func createCheckerTestObjectsWithStor(
	t *testing.T,
	checkerInfo *checkerInfo,
	stor *testStorageObjects,
) *checkerTestObjects {
	snapshotApplier := newBlockSnapshotsApplier(
		newBlockSnapshotsApplierInfo(checkerInfo, stor.settings.AddressSchemeCharacter),
		newSnapshotApplierStorages(stor.entities, stor.rw),
	)
	buildAPIData, err := stor.stateDB.stateStoresApiData()
	require.NoError(t, err)
	genID := proto.NewBlockIDFromSignature(genSig)
	th, err := newTransactionHandler(genID, stor.entities, stor.settings, &snapshotApplier, buildAPIData)
	require.NoError(t, err)
	return &checkerTestObjects{stor, th.tc, th}
}

func defaultCheckerInfo() *checkerInfo {
	return &checkerInfo{
		currentTimestamp: defaultTimestamp,
		parentTimestamp:  defaultTimestamp - settings.MustMainNetSettings().MaxTxTimeBackOffset/2,
		blockID:          blockID0,
		blockVersion:     1,
		blockchainHeight: 100500,
	}
}

func TestCheckGenesis(t *testing.T) {

	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createGenesis()

	_, err := to.tc.checkGenesis(tx, info)
	assert.EqualError(t, err, "genesis transaction inside of non-genesis block")

	info.blockID = proto.NewBlockIDFromSignature(genSig)
	_, err = to.tc.checkGenesis(tx, info)
	assert.EqualError(t, err, "genesis transaction on non zero height")

	info.blockchainHeight = 0
	_, err = to.tc.checkGenesis(tx, info)
	assert.NoError(t, err, "checkGenesis failed in non-initialisation mode")

	to.stor.hs.amend = false
	_, err = to.tc.checkGenesis(tx, info)
	assert.NoError(t, err, "checkGenesis failed with valid genesis tx")
}

func TestCheckPayment(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createPayment(t)

	info.blockchainHeight = to.stor.settings.BlockVersion3AfterHeight
	_, err := to.tc.checkPayment(tx, info)
	assert.Error(t, err, "checkPayment accepted payment tx after Block v3 height")
	info.blockchainHeight = 10
	_, err = to.tc.checkPayment(tx, info)
	assert.NoError(t, err, "checkPayment failed with valid payment tx")

	tx.Timestamp = 0
	_, err = to.tc.checkPayment(tx, info)
	assert.Error(t, err, "checkPayment did not fail with invalid timestamp")
}

func TestCheckTransferWithSig(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createTransferWithSig(t)

	assetId := tx.FeeAsset.ID

	_, err := to.tc.checkTransferWithSig(tx, info)
	assert.Error(t, err, "checkTransferWithSig did not fail with invalid transfer asset")

	to.stor.createAsset(t, assetId)
	_, err = to.tc.checkTransferWithSig(tx, info)
	assert.NoError(t, err, "checkTransferWithSig failed with valid transfer tx")

	// Check that smart assets are detected properly.
	to.stor.createSmartAsset(t, tx.AmountAsset.ID)
	checkerData, err := to.tc.checkTransferWithSig(tx, info)
	assert.NoError(t, err)
	smartAssets := checkerData.smartAssets
	assert.Equal(t, 1, len(smartAssets))
	assert.Equal(t, tx.AmountAsset.ID, smartAssets[0])

	// Sponsorship checks.
	to.stor.activateSponsorship(t)
	_, err = to.tc.checkTransferWithSig(tx, info)
	assert.Error(t, err, "checkTransferWithSig did not fail with non-sponsored asset")
	assert.EqualError(t, err, fmt.Sprintf("Asset %s is not sponsored, cannot be used to pay fees", assetId.String()))
	err = to.stor.entities.sponsoredAssets.sponsorAsset(assetId, 10, info.blockID)
	assert.NoError(t, err, "sponsorAsset() failed")
	_, err = to.tc.checkTransferWithSig(tx, info)
	assert.NoError(t, err, "checkTransferWithSig failed with valid sponsored asset")

	tx.Timestamp = 0
	_, err = to.tc.checkTransferWithSig(tx, info)
	assert.Error(t, err, "checkTransferWithSig did not fail with invalid timestamp")
}

func TestCheckTransferWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createTransferWithProofs(t)

	assetId := tx.FeeAsset.ID

	_, err := to.tc.checkTransferWithProofs(tx, info)
	assert.Error(t, err, "checkTransferWithProofs did not fail with invalid transfer asset")

	to.stor.createAsset(t, assetId)

	_, err = to.tc.checkTransferWithProofs(tx, info)
	assert.Error(t, err, "checkTransferWithProofs did not fail prior to SmartAccounts activation")

	to.stor.activateFeature(t, int16(settings.SmartAccounts))

	to.stor.createAsset(t, assetId)
	_, err = to.tc.checkTransferWithProofs(tx, info)
	assert.NoError(t, err, "checkTransferWithProofs failed with valid transfer tx")

	// Check that smart assets are detected properly.
	to.stor.createSmartAsset(t, tx.AmountAsset.ID)
	checkerData, err := to.tc.checkTransferWithProofs(tx, info)
	assert.NoError(t, err)
	smartAssets := checkerData.smartAssets
	assert.Equal(t, 1, len(smartAssets))
	assert.Equal(t, tx.AmountAsset.ID, smartAssets[0])

	// Sponsorship checks.
	to.stor.activateSponsorship(t)
	_, err = to.tc.checkTransferWithProofs(tx, info)
	assert.Error(t, err, "checkTransferWithProofs did not fail with non-sponsored asset")
	assert.EqualError(t, err, fmt.Sprintf("Asset %s is not sponsored, cannot be used to pay fees", assetId.String()))
	err = to.stor.entities.sponsoredAssets.sponsorAsset(assetId, 10, info.blockID)
	assert.NoError(t, err, "sponsorAsset() failed")
	_, err = to.tc.checkTransferWithProofs(tx, info)
	assert.NoError(t, err, "checkTransferWithProofs failed with valid sponsored asset")

	tx.Timestamp = 0
	_, err = to.tc.checkTransferWithProofs(tx, info)
	assert.Error(t, err, "checkTransferWithProofs did not fail with invalid timestamp")
}

func TestCheckIsValidUtf8(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	err := to.tc.isValidUtf8("just a normal string")
	assert.NoError(t, err)

	err = to.tc.isValidUtf8("более странная ひも")
	assert.NoError(t, err)

	invalid := string([]byte{0xff, 0xfe, 0xfd})
	err = to.tc.isValidUtf8(invalid)
	assert.Error(t, err)

	valid := string([]byte{0xc3, 0x87})
	err = to.tc.isValidUtf8(valid)
	assert.NoError(t, err)
}

func TestCheckIssueWithSig(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createIssueWithSig(t, 1000)

	_, err := to.tc.checkIssueWithSig(tx, info)
	assert.NoError(t, err, "checkIssueWithSig failed with valid issue tx")

	tx.Timestamp = 0
	_, err = to.tc.checkIssueWithSig(tx, info)
	assert.Error(t, err, "checkIssueWithSig did not fail with invalid timestamp")
}

func TestCheckIssueWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createIssueWithProofs(t, 1000)

	to.stor.addBlock(t, blockID0)

	_, err := to.tc.checkIssueWithProofs(tx, info)
	assert.NoError(t, err, "checkIssueWithProofs failed with valid issue tx")

	tx.Timestamp = 0
	_, err = to.tc.checkIssueWithProofs(tx, info)
	assert.Error(t, err, "checkIssueWithProofs did not fail with invalid timestamp")
}

func TestCheckReissueWithSig(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	assetInfo := to.stor.createAsset(t, testGlobal.asset0.asset.ID)

	tx := createReissueWithSig(t, 1000)
	tx.SenderPK = assetInfo.Issuer

	info.currentTimestamp = to.stor.settings.ReissueBugWindowTimeEnd + 1
	_, err := to.tc.checkReissueWithSig(tx, info)
	assert.NoError(t, err, "checkReissueWithSig failed with valid reissue tx")

	// Check that smart assets are detected properly.
	to.stor.createSmartAsset(t, tx.AssetID)
	checkerData, err := to.tc.checkReissueWithSig(tx, info)
	assert.NoError(t, err)
	smartAssets := checkerData.smartAssets
	assert.Equal(t, 1, len(smartAssets))
	assert.Equal(t, tx.AssetID, smartAssets[0])

	temp := tx.Quantity
	tx.Quantity = math.MaxInt64 + 1
	_, err = to.tc.checkReissueWithSig(tx, info)
	assert.EqualError(t, err, "asset total value overflow")
	tx.Quantity = temp

	tx.SenderPK = testGlobal.recipientInfo.pk
	_, err = to.tc.checkReissueWithSig(tx, info)
	assert.EqualError(t, err, "asset was issued by other address")
	tx.SenderPK = assetInfo.Issuer

	tx.Reissuable = false
	_, err = to.th.performTx(tx, defaultPerformerInfo(), false, nil, true, nil)
	assert.NoError(t, err, "performReissueWithSig failed")
	to.stor.addBlock(t, blockID0)
	to.stor.flush(t)

	_, err = to.tc.checkReissueWithSig(tx, info)
	assert.Error(t, err, "checkReissueWithSig did not fail when trying to reissue non-reissuable asset")
	assert.EqualError(t, err, "attempt to reissue asset which is not reissuable")
}

func TestCheckReissueWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	assetInfo := to.stor.createAsset(t, testGlobal.asset0.asset.ID)

	tx := createReissueWithProofs(t, 1000)
	tx.SenderPK = assetInfo.Issuer

	info.currentTimestamp = to.stor.settings.ReissueBugWindowTimeEnd + 1

	_, err := to.tc.checkReissueWithProofs(tx, info)
	assert.Error(t, err, "checkReissueWithProofs did not fail prior to SmartAccounts activation")

	to.stor.activateFeature(t, int16(settings.SmartAccounts))

	_, err = to.tc.checkReissueWithProofs(tx, info)
	assert.NoError(t, err, "checkReissueWithProofs failed with valid reissue tx")

	// Check that smart assets are detected properly.
	to.stor.createSmartAsset(t, tx.AssetID)
	checkerData, err := to.tc.checkReissueWithProofs(tx, info)
	assert.NoError(t, err)
	smartAssets := checkerData.smartAssets
	assert.Equal(t, 1, len(smartAssets))
	assert.Equal(t, tx.AssetID, smartAssets[0])

	temp := tx.Quantity
	tx.Quantity = math.MaxInt64 + 1
	_, err = to.tc.checkReissueWithProofs(tx, info)
	assert.EqualError(t, err, "asset total value overflow")
	tx.Quantity = temp

	tx.SenderPK = testGlobal.recipientInfo.pk
	_, err = to.tc.checkReissueWithProofs(tx, info)
	assert.EqualError(t, err, "asset was issued by other address")
	tx.SenderPK = assetInfo.Issuer

	tx.Reissuable = false
	_, err = to.th.performTx(tx, defaultPerformerInfo(), false, nil, true, nil)
	assert.NoError(t, err, "performReissueWithProofs failed")
	to.stor.addBlock(t, blockID0)
	to.stor.flush(t)

	_, err = to.tc.checkReissueWithProofs(tx, info)
	assert.Error(t, err, "checkReissueWithProofs did not fail when trying to reissue non-reissuable asset")
	assert.EqualError(t, err, "attempt to reissue asset which is not reissuable")
}

func TestCheckBurnWithSig(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	assetInfo := to.stor.createAsset(t, testGlobal.asset0.asset.ID)
	tx := createBurnWithSig(t)
	tx.SenderPK = assetInfo.Issuer

	_, err := to.tc.checkBurnWithSig(tx, info)
	assert.NoError(t, err, "checkBurnWithSig failed with valid burn tx")

	// Check that smart assets are detected properly.
	to.stor.createSmartAsset(t, tx.AssetID)
	checkerData, err := to.tc.checkBurnWithSig(tx, info)
	assert.NoError(t, err)
	smartAssets := checkerData.smartAssets
	assert.Equal(t, 1, len(smartAssets))
	assert.Equal(t, tx.AssetID, smartAssets[0])

	// Change sender and make sure tx is invalid before activation of BurnAnyTokens feature.
	tx.SenderPK = testGlobal.recipientInfo.pk
	_, err = to.tc.checkBurnWithSig(tx, info)
	assert.Error(t, err, "checkBurnWithSig did not fail with burn sender not equal to asset issuer before activation of BurnAnyTokens feature")

	// Activate BurnAnyTokens and make sure previous tx is now valid.
	to.stor.activateFeature(t, int16(settings.BurnAnyTokens))
	_, err = to.tc.checkBurnWithSig(tx, info)
	assert.NoError(t, err, "checkBurnWithSig failed with burn sender not equal to asset issuer after activation of BurnAnyTokens feature")

	tx.Timestamp = 0
	_, err = to.tc.checkBurnWithSig(tx, info)
	assert.Error(t, err, "checkBurnWithSig did not fail with invalid timestamp")
}

func TestCheckBurnWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	assetInfo := to.stor.createAsset(t, testGlobal.asset0.asset.ID)
	tx := createBurnWithProofs(t)
	tx.SenderPK = assetInfo.Issuer

	_, err := to.tc.checkBurnWithProofs(tx, info)
	assert.Error(t, err, "checkBurnWithProofs did not fail prior to SmartAccounts activation")

	to.stor.activateFeature(t, int16(settings.SmartAccounts))

	_, err = to.tc.checkBurnWithProofs(tx, info)
	assert.NoError(t, err, "checkBurnWithProofs failed with valid burn tx")

	// Check that smart assets are detected properly.
	to.stor.createSmartAsset(t, tx.AssetID)
	checkerData, err := to.tc.checkBurnWithProofs(tx, info)
	assert.NoError(t, err)
	smartAssets := checkerData.smartAssets
	assert.Equal(t, 1, len(smartAssets))
	assert.Equal(t, tx.AssetID, smartAssets[0])

	// Change sender and make sure tx is invalid before activation of BurnAnyTokens feature.
	tx.SenderPK = testGlobal.recipientInfo.pk
	_, err = to.tc.checkBurnWithSig(tx, info)
	assert.Error(t, err, "checkBurnWithSig did not fail with burn sender not equal to asset issuer before activation of BurnAnyTokens feature")

	// Activate BurnAnyTokens and make sure previous tx is now valid.
	to.stor.activateFeature(t, int16(settings.BurnAnyTokens))
	_, err = to.tc.checkBurnWithProofs(tx, info)
	assert.NoError(t, err, "checkBurnWithSig failed with burn sender not equal to asset issuer after activation of BurnAnyTokens feature")

	tx.Timestamp = 0
	_, err = to.tc.checkBurnWithProofs(tx, info)
	assert.Error(t, err, "checkBurnWithProofs did not fail with invalid timestamp")
}

func TestCheckExchangeWithSig(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createExchangeWithSig(t)

	_, err := to.tc.checkExchangeWithSig(tx, info)
	assert.Error(t, err, "checkExchangeWithSig did not fail with exchange with unknown assets")

	to.stor.createAsset(t, testGlobal.asset0.asset.ID)
	to.stor.createAsset(t, testGlobal.asset1.asset.ID)
	_, err = to.tc.checkExchangeWithSig(tx, info)
	assert.NoError(t, err, "checkExchangeWithSig failed with valid exchange")

	// Set script.
	to.stor.addBlock(t, blockID0)
	addr := testGlobal.recipientInfo.addr
	err = to.stor.entities.scriptsStorage.setAccountScript(addr, testGlobal.scriptBytes, testGlobal.recipientInfo.pk, blockID0)
	assert.NoError(t, err)

	_, err = to.tc.checkExchangeWithSig(tx, info)
	assert.Error(t, err, "checkExchangeWithSig did not fail with exchange with smart account before SmartAccountTrading activation")

	to.stor.activateFeature(t, int16(settings.SmartAccountTrading))
	_, err = to.tc.checkExchangeWithSig(tx, info)
	assert.NoError(t, err, "checkExchangeWithSig failed with valid exchange")

	// Make one of involved assets smart.
	smartAsset := tx.Order1.AssetPair.AmountAsset.ID
	to.stor.createSmartAsset(t, smartAsset)

	_, err = to.tc.checkExchangeWithSig(tx, info)
	assert.Error(t, err, "checkExchangeWithSig did not fail with exchange with smart assets before SmartAssets activation")

	to.stor.activateFeature(t, int16(settings.SmartAssets))
	_, err = to.tc.checkExchangeWithSig(tx, info)
	assert.NoError(t, err, "checkExchangeWithSig failed with valid exchange")

	// Check that smart assets are detected properly.
	checkerData, err := to.tc.checkExchangeWithSig(tx, info)
	assert.NoError(t, err)
	smartAssets := checkerData.smartAssets
	assert.Equal(t, 1, len(smartAssets))
	assert.Equal(t, smartAsset, smartAssets[0])

	// Now overfill volume and make sure check fails.
	tx.Amount = tx.Order2.Amount + 1
	_, err = to.tc.checkExchangeWithSig(tx, info)
	assert.Error(t, err, "checkExchangeWithSig did not fail with exchange that overfills sell order amount volume")
	tx.Amount = tx.Order2.Amount

	tx.BuyMatcherFee = tx.Order2.MatcherFee + 1
	_, err = to.tc.checkExchangeWithSig(tx, info)
	assert.Error(t, err, "checkExchangeWithSig did not fail with exchange that overfills sell order matcher fee volume")
	tx.BuyMatcherFee = tx.Order2.MatcherFee

	tx.BuyMatcherFee = tx.Order1.MatcherFee + 1
	_, err = to.tc.checkExchangeWithSig(tx, info)
	assert.Error(t, err, "checkExchangeWithSig did not fail with exchange that overfills buy order matcher fee volume")
	tx.BuyMatcherFee = tx.Order1.MatcherFee

	tx.Amount = tx.Order1.Amount + 1
	_, err = to.tc.checkExchangeWithSig(tx, info)
	assert.Error(t, err, "checkExchangeWithSig did not fail with exchange that overfills buy order amount volume")
	tx.Amount = tx.Order1.Amount
}

func TestCheckExchangeWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	txOV2 := createExchangeWithProofs(t)

	_, err := to.tc.checkExchangeWithProofs(txOV2, info)
	assert.Error(t, err, "checkExchangeWithProofs did not fail with exchange with unknown assets")

	to.stor.createAsset(t, testGlobal.asset0.asset.ID)
	to.stor.createAsset(t, testGlobal.asset1.asset.ID)
	to.stor.createAsset(t, testGlobal.asset2.asset.ID)

	_, err = to.tc.checkExchangeWithProofs(txOV2, info)
	assert.Error(t, err, "checkExchangeWithProofs did not fail prior to SmartAccountTrading activation")

	_, err = to.tc.checkExchangeWithProofs(txOV2, info)
	assert.Error(t, err, "checkExchangeWithProofs did not fail prior to SmartAccountTrading activation")

	to.stor.activateFeature(t, int16(settings.SmartAccountTrading))

	_, err = to.tc.checkExchangeWithProofs(txOV2, info)
	assert.NoError(t, err, "checkExchangeWithProofs failed with valid exchange")

	// Make one of involved assets smart.
	smartAsset := txOV2.GetOrder1().GetAssetPair().AmountAsset.ID
	to.stor.createSmartAsset(t, smartAsset)

	_, err = to.tc.checkExchangeWithProofs(txOV2, info)
	assert.Error(t, err, "checkExchangeWithProofs did not fail with exchange with smart assets before SmartAssets activation")

	to.stor.activateFeature(t, int16(settings.SmartAssets))
	_, err = to.tc.checkExchangeWithProofs(txOV2, info)
	assert.NoError(t, err, "checkExchangeWithProofs failed with valid exchange")

	// Check that smart assets are detected properly.
	checkerData, err := to.tc.checkExchangeWithProofs(txOV2, info)
	assert.NoError(t, err)
	smartAssets := checkerData.smartAssets
	assert.Equal(t, 1, len(smartAssets))
	assert.Equal(t, smartAsset, smartAssets[0])

	// Check validation of ExchangeWithProofs with Orders version 3
	to.stor.activateFeature(t, int16(settings.OrderV3))

	_, err = to.tc.checkExchangeWithProofs(txOV2, info)
	assert.NoError(t, err, "checkExchangeWithProofs failed with valid exchange")

	checkerData, err = to.tc.checkExchangeWithProofs(txOV2, info)
	assert.NoError(t, err)
	smartAssets = checkerData.smartAssets
	assert.Equal(t, 1, len(smartAssets))
	assert.Equal(t, smartAsset, smartAssets[0])

	txOV3 := createExchangeV2WithProofsWithOrdersV3(t, orderBuildInfo{
		price:  10e8,
		amount: 100,
	})

	// Matcher fee asset should be added to the list of smart assets when it is smart.
	smartAsset2 := txOV3.GetOrder1().GetMatcherFeeAsset().ID
	to.stor.createSmartAsset(t, smartAsset2)

	_, err = to.tc.checkExchangeWithProofs(txOV3, info)
	assert.NoError(t, err, "checkExchangeWithProofs failed with valid exchange")

	checkerData, err = to.tc.checkExchangeWithProofs(txOV3, info)
	assert.NoError(t, err)
	smartAssets = checkerData.smartAssets
	assert.Equal(t, 2, len(smartAssets))
	assert.ElementsMatch(t, []crypto.Digest{smartAsset, smartAsset2}, smartAssets)

	// Now overfill volume and make sure check fails.
	bo := txOV2.GetOrder1()
	so := txOV2.GetOrder2()
	txOV2.Amount = so.GetAmount() + 1
	_, err = to.tc.checkExchangeWithProofs(txOV2, info)
	assert.Error(t, err, "checkExchangeWithProofs did not fail with exchange that overfills sell order amount volume")
	txOV2.Amount = so.GetAmount()

	txOV2.BuyMatcherFee = so.GetMatcherFee() + 1
	_, err = to.tc.checkExchangeWithProofs(txOV2, info)
	assert.Error(t, err, "checkExchangeWithProofs did not fail with exchange that overfills sell order matcher fee volume")
	txOV2.BuyMatcherFee = so.GetMatcherFee()

	txOV2.BuyMatcherFee = bo.GetMatcherFee() + 1
	_, err = to.tc.checkExchangeWithProofs(txOV2, info)
	assert.Error(t, err, "checkExchangeWithProofs did not fail with exchange that overfills buy order matcher fee volume")
	txOV2.BuyMatcherFee = bo.GetMatcherFee()

	txOV2.Amount = bo.GetAmount() + 1
	_, err = to.tc.checkExchangeWithProofs(txOV2, info)
	assert.Error(t, err, "checkExchangeWithProofs did not fail with exchange that overfills buy order amount volume")
	txOV2.Amount = bo.GetAmount()
}

func TestCheckUnorderedExchangeV2WithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createUnorderedExchangeWithProofs(t, 2)

	to.stor.createAsset(t, testGlobal.asset0.asset.ID)
	to.stor.createAsset(t, testGlobal.asset1.asset.ID)
	to.stor.createAsset(t, testGlobal.asset2.asset.ID)

	to.stor.activateFeature(t, int16(settings.SmartAccountTrading))
	to.stor.activateFeature(t, int16(settings.SmartAssets))
	to.stor.activateFeature(t, int16(settings.OrderV3))
	to.stor.activateFeature(t, int16(settings.BlockV5))

	_, err := to.tc.checkExchangeWithProofs(tx, info)
	assert.Errorf(t, err, "have to fail on incorrect order of orders after activation of BlockV5")
}

func TestCheckUnorderedExchangeV3WithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createUnorderedExchangeWithProofs(t, 3)

	to.stor.createAsset(t, testGlobal.asset0.asset.ID)
	to.stor.createAsset(t, testGlobal.asset1.asset.ID)
	to.stor.createAsset(t, testGlobal.asset2.asset.ID)

	to.stor.activateFeature(t, int16(settings.SmartAccountTrading))
	to.stor.activateFeature(t, int16(settings.SmartAssets))
	to.stor.activateFeature(t, int16(settings.OrderV3))
	to.stor.activateFeature(t, int16(settings.BlockV5))

	_, err := to.tc.checkExchangeWithProofs(tx, info)
	assert.NoErrorf(t, err, "failed on with incorrect order of orders after activation of BlockV5")
}

func TestCheckEthExchangeWithPaddedOrderSig(t *testing.T) {
	// 'Whu126znDdAm4bSrGdd6JdKaGUk62Rvt7kLLG1ZA6Kh' == real mainnet tx with padded ethereum order2 sig
	//nolint:lll
	const signedTxPbBase64 = "Cv0DCFcSIP1QhcVoqOY4mVQ1fVdVV4PkkNdb91o9gGpfSVsq/WRrGgQQ4KcSIMmbi7TkMygD2gbGAwgKEKCNBhjgpxIg4KcSKsgBCFcSIP1QhcVoqOY4mVQ1fVdVV4PkkNdb91o9gGpfSVsq/WRrGiD9UIXFaKjmOJlUNX1XVVeD5JDXW/daPYBqX0lbKv1kayIiCiAyjse5/6KS+I6Ks76HspXb625CfKJGCEjlq7kNtgBSFjAKOKCNBkDJm4u05DNI5PfmteQzUgQQ4KcSWANiQIrsR98dmGoG4BNtQzdTGkUR/E4Eo2Ve5ZTAs494SNxRZVAYgTOIK/SH9ueVpveyI05KSuqdbgz5/WK2fop5AAIq6gEIVxog/VCFxWio5jiZVDV9V1VXg+SQ11v3Wj2Aal9JWyr9ZGsiIgogMo7Huf+ikviOirO+h7KV2+tuQnyiRghI5au5DbYAUhYoATAKOKCNBkDkmou05DNI5PfmteQzUgQQ4KcSWARqgQEAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAKMH4sUdjhTFJDQBlW+N+qfe79mlT6KrNRggoB1PGsjTAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAFM191XxfhECosU2AsywbEraw/u4FZ3gSYzcJVAvIQC9BsSQIw5MKiJHmFXm1PIEYJnLg4hKQ/jbXxkT4sg5wscXXMS6EZ2KTKNia+Hnfy3G+4dgRqfSkuhfZ6M3OvrDTMj6AE="
	pbData, decErr := base64.StdEncoding.DecodeString(signedTxPbBase64)
	require.NoError(t, decErr)
	tx, decErr := proto.SignedTxFromProtobuf(pbData)
	require.NoError(t, decErr)

	createEnv := func(t *testing.T, fs ...settings.Feature) (*checkerTestObjects, *checkerInfo) {
		info := defaultCheckerInfo()
		to := createCheckerTestObjects(t, info)
		// assetID from tx above
		assetID, idErr := crypto.NewDigestFromBase58("4QMfJbtFQ6iKJLMvZ1BbE7Zqb6dho6zh2na8myzUGn1T")
		require.NoError(t, idErr)
		to.stor.createAsset(t, assetID)
		// basic features
		to.stor.activateFeature(t, int16(settings.SmartAccountTrading))
		to.stor.activateFeature(t, int16(settings.SmartAssets))
		to.stor.activateFeature(t, int16(settings.OrderV3))
		to.stor.activateFeature(t, int16(settings.BlockV5))
		// extra features
		for _, f := range fs {
			to.stor.activateFeature(t, int16(f))
		}
		return to, info
	}
	t.Run("NoRideV6", func(t *testing.T) {
		const expErrStr = "order2 features checks failed: " +
			"ethereum order is not allowed before metamask feature activation"
		t.Run("NoStrictChecksFeatures", func(t *testing.T) {
			to, info := createEnv(t)
			_, err := to.tc.checkExchangeWithProofs(tx, info)
			assert.EqualError(t, err, expErrStr)
		})
		t.Run("DeterministicFinalityActivated", func(t *testing.T) {
			to, info := createEnv(t, settings.DeterministicFinality)
			_, err := to.tc.checkExchangeWithProofs(tx, info)
			assert.EqualError(t, err, expErrStr)
		})
	})
	// Mirrors Scala StrictEthSignatureChecksSpec: the strict checks are off with none of their features
	// and on with any one of them alone.
	t.Run("NoStrictChecksFeatures", func(t *testing.T) {
		to, info := createEnv(t, settings.RideV6)
		_, err := to.tc.checkExchangeWithProofs(tx, info)
		assert.NoError(t, err)
	})
	t.Run("UnrelatedFeature", func(t *testing.T) {
		to, info := createEnv(t, settings.RideV6, settings.LightNode)
		_, err := to.tc.checkExchangeWithProofs(tx, info)
		assert.NoError(t, err)
	})
	for _, tc := range []struct {
		name    string
		feature settings.Feature
	}{
		{name: "DeterministicFinalityActivated", feature: settings.DeterministicFinality},
		{name: "AdjustedBlockRewardDistributionActivated", feature: settings.AdjustedBlockRewardDistribution},
		{name: "ProvenInferenceActivated", feature: settings.ProvenInference},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const expErrStr = "order2 features checks failed: " +
				"invalid original EIP-712 signature length for ethereum order: got 129, want 65"
			to, info := createEnv(t, settings.RideV6, tc.feature)
			_, err := to.tc.checkExchangeWithProofs(tx, info)
			assert.EqualError(t, err, expErrStr)
		})
	}
}

func TestCheckLeaseWithSig(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createLeaseWithSig(t)

	tx.Recipient = proto.NewRecipientFromAddress(testGlobal.senderInfo.addr)
	_, err := to.tc.checkLeaseWithSig(tx, info)
	assert.Error(t, err, "checkLeaseWithSig did not fail when leasing to self")

	tx = createLeaseWithSig(t)
	_, err = to.tc.checkLeaseWithSig(tx, info)
	assert.NoError(t, err, "checkLeaseWithSig failed with valid lease tx")
}

func TestCheckLeaseWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createLeaseWithProofs(t)

	tx.Recipient = proto.NewRecipientFromAddress(testGlobal.senderInfo.addr)
	_, err := to.tc.checkLeaseWithProofs(tx, info)
	assert.Error(t, err, "checkLeaseWithProofs did not fail when leasing to self")

	tx = createLeaseWithProofs(t)

	_, err = to.tc.checkLeaseWithProofs(tx, info)
	assert.Error(t, err, "checkLeaseWithProofs did not fail prior to SmartAccounts activation")

	to.stor.activateFeature(t, int16(settings.SmartAccounts))

	_, err = to.tc.checkLeaseWithProofs(tx, info)
	assert.NoError(t, err, "checkLeaseWithProofs failed with valid lease tx")
}

func TestCheckLeaseCancelWithSig(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	leaseTx := createLeaseWithSig(t)

	info.currentTimestamp = to.stor.settings.AllowMultipleLeaseCancelUntilTime + 1
	tx := createLeaseCancelWithSig(t, *leaseTx.ID)

	_, err := to.tc.checkLeaseCancelWithSig(tx, info)
	assert.Error(t, err, "checkLeaseCancelWithSig did not fail when cancelling nonexistent lease")

	to.stor.addBlock(t, blockID0)
	_, err = to.th.performTx(leaseTx, defaultPerformerInfo(), false, nil, true, nil)
	assert.NoError(t, err, "performLeaseWithSig failed")
	to.stor.flush(t)

	tx.SenderPK = testGlobal.recipientInfo.pk
	_, err = to.tc.checkLeaseCancelWithSig(tx, info)
	assert.Error(t, err, "checkLeaseCancelWithSig did not fail when cancelling lease with different sender")
	tx = createLeaseCancelWithSig(t, *leaseTx.ID)

	_, err = to.tc.checkLeaseCancelWithSig(tx, info)
	assert.NoError(t, err, "checkLeaseCancelWithSig failed with valid leaseCancel tx")

	_, err = to.tc.checkLeaseWithSig(tx, info)
	assert.Error(t, err, "checkLeaseCancelWithSig did not fail when cancelling same lease multiple times")
}

func TestCheckLeaseCancelWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	leaseTx := createLeaseWithProofs(t)

	info.currentTimestamp = to.stor.settings.AllowMultipleLeaseCancelUntilTime + 1
	tx := createLeaseCancelWithProofs(t, *leaseTx.ID)

	_, err := to.tc.checkLeaseCancelWithProofs(tx, info)
	assert.Error(t, err, "checkLeaseCancelWithProofs did not fail when cancelling nonexistent lease")

	to.stor.addBlock(t, blockID0)
	_, err = to.th.performTx(leaseTx, defaultPerformerInfo(), false, nil, true, nil)
	assert.NoError(t, err, "performLeaseWithProofs failed")
	to.stor.flush(t)

	tx.SenderPK = testGlobal.recipientInfo.pk
	_, err = to.tc.checkLeaseCancelWithProofs(tx, info)
	assert.Error(t, err, "checkLeaseCancelWithProofs did not fail when cancelling lease with different sender")
	tx = createLeaseCancelWithProofs(t, *leaseTx.ID)

	_, err = to.tc.checkLeaseCancelWithProofs(tx, info)
	assert.Error(t, err, "checkLeaseCancelWithProofs did not fail prior to SmartAccounts activation")

	to.stor.activateFeature(t, int16(settings.SmartAccounts))

	_, err = to.tc.checkLeaseCancelWithProofs(tx, info)
	assert.NoError(t, err, "checkLeaseCancelWithProofs failed with valid leaseCancel tx")
	_, err = to.th.performTx(tx, defaultPerformerInfo(), false, nil, true, nil)
	assert.NoError(t, err, "performLeaseCancelWithProofs() failed")

	_, err = to.tc.checkLeaseCancelWithProofs(tx, info)
	assert.Error(t, err, "checkLeaseCancelWithProofs did not fail when cancelling same lease multiple times")
}

func TestCheckCreateAliasWithSig(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createCreateAliasWithSig(t)

	_, err := to.tc.checkCreateAliasWithSig(tx, info)
	assert.NoError(t, err, "checkCreateAliasWithSig failed with valid createAlias tx")

	to.stor.addBlock(t, blockID0)
	_, err = to.th.performTx(tx, defaultPerformerInfo(), false, nil, true, nil)
	assert.NoError(t, err, "performCreateAliasWithSig failed")
	to.stor.flush(t)

	_, err = to.tc.checkCreateAliasWithSig(tx, info)
	assert.Error(t, err, "checkCreateAliasWithSig did not fail when using alias which is already taken")

	// Check that checker allows to steal aliases at specified timestamp window on MainNet.
	info.currentTimestamp = to.stor.settings.StolenAliasesWindowTimeStart
	_, err = to.tc.checkCreateAliasWithSig(tx, info)
	assert.NoError(t, err, "checkCreateAliasWithSig failed when stealing aliases is allowed")
}

func TestCheckCreateAliasWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createCreateAliasWithProofs(t)

	_, err := to.tc.checkCreateAliasWithProofs(tx, info)
	assert.Error(t, err, "checkCreateAliasWithProofs did not fail prior to SmartAccounts activation")

	to.stor.activateFeature(t, int16(settings.SmartAccounts))

	_, err = to.tc.checkCreateAliasWithProofs(tx, info)
	assert.NoError(t, err, "checkCreateAliasWithProofs failed with valid createAlias tx")

	to.stor.addBlock(t, blockID0)
	_, err = to.th.performTx(tx, defaultPerformerInfo(), false, nil, true, nil)
	assert.NoError(t, err, "performCreateAliasWithProofs failed")
	to.stor.flush(t)

	_, err = to.tc.checkCreateAliasWithProofs(tx, info)
	assert.Error(t, err, "checkCreateAliasWithProofs did not fail when using alias which is already taken")

	// Check that checker allows to steal aliases at specified timestamp window on MainNet.
	info.currentTimestamp = to.stor.settings.StolenAliasesWindowTimeStart
	_, err = to.tc.checkCreateAliasWithProofs(tx, info)
	assert.NoError(t, err, "checkCreateAliasWithSig failed when stealing aliases is allowed")
}

func TestCheckMassTransferWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	entriesNum := 50
	entries := generateMassTransferEntries(t, entriesNum)
	tx := createMassTransferWithProofs(t, entries)

	_, err := to.tc.checkMassTransferWithProofs(tx, info)
	assert.Error(t, err, "checkMassTransferWithProofs did not fail prior to feature activation")
	assert.EqualError(t, err, "MassTransfer transaction has not been activated yet")

	// Activate MassTransfer.
	to.stor.activateFeature(t, int16(settings.MassTransfer))
	_, err = to.tc.checkMassTransferWithProofs(tx, info)
	assert.Error(t, err, "checkMassTransferWithProofs did not fail with unissued asset")
	assert.EqualError(t, err, fmt.Sprintf("unknown asset %s", tx.Asset.ID.String()))

	to.stor.createAsset(t, testGlobal.asset0.asset.ID)
	_, err = to.tc.checkMassTransferWithProofs(tx, info)
	assert.NoError(t, err, "checkMassTransferWithProofs failed with valid massTransfer tx")

	// Check that smart assets are detected properly.
	to.stor.createSmartAsset(t, tx.Asset.ID)
	checkerData, err := to.tc.checkMassTransferWithProofs(tx, info)
	assert.NoError(t, err)
	smartAssets := checkerData.smartAssets
	assert.Equal(t, 1, len(smartAssets))
	assert.Equal(t, tx.Asset.ID, smartAssets[0])
}

func TestCheckDataWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createDataWithProofs(t, 1)

	_, err := to.tc.checkDataWithProofs(tx, info)
	assert.Error(t, err, "checkDataWithProofs did not fail prior to feature activation")
	assert.EqualError(t, err, "Data transaction has not been activated yet")

	// Activate Data transactions.
	to.stor.activateFeature(t, int16(settings.DataTransaction))
	_, err = to.tc.checkDataWithProofs(tx, info)
	assert.NoError(t, err, "checkDataWithProofs failed with valid Data tx")

	// Check invalid timestamp failure.
	prevTimestamp := tx.Timestamp
	tx.Timestamp = 0
	_, err = to.tc.checkDataWithProofs(tx, info)
	assert.Error(t, err, "checkDataWithProofs did not fail with invalid timestamp")
	assert.EqualError(t, err, "invalid timestamp: Transaction timestamp 0 is more than 7200000ms in the past: early transaction creation time")
	tx.Timestamp = prevTimestamp

	// Check data entries
	tx.Entries = append(tx.Entries, &proto.BooleanDataEntry{})
	_, err = to.tc.checkDataWithProofs(tx, info)
	assert.Error(t, err, "checkDataWithProofs did not fail with invalid data entry")
	assert.EqualError(t, err, "at least one of the DataWithProofs entry is not valid: invalid entry 1: empty entry key")
	tx.Entries = tx.Entries[:len(tx.Entries)-1]

	// Check data tx size binary before rideV6 activation
	bigEntry := &proto.BinaryDataEntry{Key: "NOTE: see key duplication validation in transactions_test.go", Value: make([]byte, 32*1024-1)}
	bigEntries := proto.DataEntries{bigEntry, bigEntry, bigEntry, bigEntry, bigEntry}
	tx.Entries = append(tx.Entries, bigEntries...)
	_, err = to.tc.checkDataWithProofs(tx, info)
	assert.Error(t, err, "checkDataWithProofs did not fail with tx size limit exceeding")
	assert.EqualError(t, err, "data tx binary size limit exceeded, limit=153600, actual size=164299")
	tx.Entries = tx.Entries[:len(tx.Entries)-len(bigEntries)]

	to.stor.activateFeature(t, int16(settings.RideV6))
	tx.Entries = append(tx.Entries, bigEntries...)
	_, err = to.tc.checkDataWithProofs(tx, info)
	assert.NoError(t, err, "checkDataWithProofs failed with valid Data tx")
	tx.Entries = tx.Entries[:len(tx.Entries)-len(bigEntries)]
}

func TestCheckSponsorshipWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createSponsorshipWithProofs(t, 1000)
	assetInfo := to.stor.createAsset(t, tx.AssetID)
	tx.SenderPK = assetInfo.Issuer

	_, err := to.tc.checkSponsorshipWithProofs(tx, info)
	assert.Error(t, err, "checkSponsorshipWithProofs did not fail prior to feature activation")
	assert.EqualError(t, err, "sponsorship has not been activated yet")

	// Activate sponsorship.
	to.stor.activateFeature(t, int16(settings.FeeSponsorship))
	_, err = to.tc.checkSponsorshipWithProofs(tx, info)
	assert.NoError(t, err, "checkSponsorshipWithProofs failed with valid Sponsorship tx")
	to.stor.activateSponsorship(t)

	// Check min fee.
	feeConst, ok := feeConstants[proto.SponsorshipTransaction]
	assert.Equal(t, ok, true)
	tx.Fee = FeeUnit*feeConst - 1
	_, err = to.tc.checkSponsorshipWithProofs(tx, info)
	assert.Error(t, err, "checkSponsorshipWithProofs did not fail with fee less than minimum")
	assert.EqualError(t, err, fmt.Sprintf("Fee %d does not exceed minimal value of %d WAVES. ", tx.Fee, FeeUnit*feeConst))
	tx.Fee = FeeUnit * feeConst
	_, err = to.tc.checkSponsorshipWithProofs(tx, info)
	assert.NoError(t, err, "checkSponsorshipWithProofs failed with valid Sponsorship tx")

	// Check invalid sender.
	tx.SenderPK = testGlobal.recipientInfo.pk
	_, err = to.tc.checkSponsorshipWithProofs(tx, info)
	assert.EqualError(t, err, "asset was issued by other address")
	tx.SenderPK = assetInfo.Issuer
	_, err = to.tc.checkSponsorshipWithProofs(tx, info)
	assert.NoError(t, err, "checkSponsorshipWithProofs failed with valid Sponsorship tx")

	// Check invalid timestamp failure.
	tx.Timestamp = 0
	_, err = to.tc.checkSponsorshipWithProofs(tx, info)
	assert.Error(t, err, "checkSponsorshipWithProofs did not fail with invalid timestamp")
}

func TestCheckSetScriptWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createSetScriptWithProofs(t)

	// Activate sponsorship.
	to.stor.activateSponsorship(t)

	// Activate SmartAccounts.
	to.stor.activateFeature(t, int16(settings.SmartAccounts))
	_, err := to.tc.checkSetScriptWithProofs(tx, info)
	assert.NoError(t, err, "checkSetScriptWithProofs failed with valid SetScriptWithProofs tx")

	// Check min fee.
	feeConst, ok := feeConstants[proto.SetScriptTransaction]
	assert.Equal(t, ok, true)
	tx.Fee = FeeUnit*feeConst - 1
	_, err = to.tc.checkSetScriptWithProofs(tx, info)
	assert.Error(t, err, "checkSetScriptWithProofs did not fail with fee less than minimum")
	assert.EqualError(t, err, fmt.Sprintf("Fee %d does not exceed minimal value of %d WAVES. ", tx.Fee, FeeUnit*feeConst))
	tx.Fee = FeeUnit * feeConst
	_, err = to.tc.checkSetScriptWithProofs(tx, info)
	assert.NoError(t, err, "checkSetScriptWithProofs failed with valid SetScriptWithProofs tx")

	// Test script activation rules.
	scriptBytes, err := readTestScript("version3.base64")
	require.NoError(t, err)
	prevScript := tx.Script
	tx.Script = scriptBytes
	_, err = to.tc.checkSetScriptWithProofs(tx, info)
	assert.Error(t, err, "checkSetScriptWithProofs did not fail with Script V3 before Ride4DApps activation")
	tx.Script = prevScript
	_, err = to.tc.checkSetScriptWithProofs(tx, info)
	assert.NoError(t, err, "checkSetScriptWithProofs failed with valid SetScriptWithProofs tx")

	scriptBytes, err = readTestScript("exceeds_complexity.base64")
	require.NoError(t, err)
	tx.Script = scriptBytes
	_, err = to.tc.checkSetScriptWithProofs(tx, info)
	assert.Error(t, err, "checkSetScriptWithProofs did not fail with Script that exceeds complexity limit")
	tx.Script = prevScript
	_, err = to.tc.checkSetScriptWithProofs(tx, info)
	assert.NoError(t, err, "checkSetScriptWithProofs failed with valid SetScriptWithProofs tx")

	// Check script that exceeds 32kb in size
	to.stor.activateFeature(t, int16(settings.RideV5))
	scriptBytes, err = readTestScript("ride5_dapp_exceeds_32kb.base64")
	require.NoError(t, err)
	tx.Script = scriptBytes
	// Big script, RideV6 feature is not activated
	_, err = to.tc.checkSetScriptWithProofs(tx, info)
	assert.EqualError(t, err,
		"checkScript() tx HRXWrnrRy1f7Ur3SNXTtVkNFHNgoqUkpQTB8foqVbptx: script size 32857 is greater than limit of 32768")
	// RideV6 feature is active, but fee is not enough
	to.stor.activateFeature(t, int16(settings.RideV6))
	_, err = to.tc.checkSetScriptWithProofs(tx, info)
	assert.EqualError(t, err, "Fee 1000000 does not exceed minimal value of 3300000 WAVES. ") // Scala error text, note the space at the end
	// Everything fine now
	tx.Fee = 3300000
	_, err = to.tc.checkSetScriptWithProofs(tx, info)
	assert.NoError(t, err)

	// Check invalid timestamp failure.
	tx.Timestamp = 0
	_, err = to.tc.checkSetScriptWithProofs(tx, info)
	assert.Error(t, err, "checkSetScriptWithProofs did not fail with invalid timestamp")
}

// TestCheckSetScriptWithProofsRideV9AndV10Activation mirrors Scala SetScriptTransactionDiffTest
// "RIDE V10 scripts require Proven Inference".
func TestCheckSetScriptWithProofsRideV9AndV10Activation(t *testing.T) {
	compile := func(t *testing.T, version ast.LibraryVersion) []byte {
		src := fmt.Sprintf(`
			{-# STDLIB_VERSION %d #-}
			{-# CONTENT_TYPE EXPRESSION #-}
			{-# SCRIPT_TYPE ACCOUNT #-}
			sigVerify(tx.bodyBytes, tx.proofs[0], tx.senderPublicKey)`, version)
		scriptBytes, compileErrs := compiler.Compile(src, false, true)
		require.NoError(t, errors.Join(compileErrs...))
		return scriptBytes
	}
	createEnv := func(t *testing.T, fs ...settings.Feature) (*checkerTestObjects, *checkerInfo) {
		info := defaultCheckerInfo()
		info.rideV5Activated = true
		info.rideV6Activated = true
		to := createCheckerTestObjects(t, info)
		to.stor.activateSponsorship(t)
		to.stor.activateFeature(t, int16(settings.SmartAccounts))
		for _, f := range fs {
			to.stor.activateFeature(t, int16(f))
		}
		return to, info
	}
	uptoLightNode := []settings.Feature{settings.Ride4DApps, settings.BlockV5, settings.RideV5, settings.RideV6,
		settings.BlockRewardDistribution, settings.LightNode}
	deterministicFinality := append(slices.Clone(uptoLightNode), settings.DeterministicFinality)
	provenInference := append(slices.Clone(deterministicFinality), settings.ProvenInference)
	provenInferenceAlone := append(slices.Clone(uptoLightNode), settings.ProvenInference)

	scriptV9 := compile(t, ast.LibV9)
	scriptV10 := compile(t, ast.LibV10)

	t.Run("NoV9Features", func(t *testing.T) {
		to, info := createEnv(t, uptoLightNode...)
		_, err := to.tc.checkSetScriptWithProofs(createSetScriptWithProofs(t, scriptV9), info)
		assert.ErrorContains(t, err, "DeterministicFinality feature must be activated for scripts version 9")
	})
	t.Run("DeterministicFinality", func(t *testing.T) {
		to, info := createEnv(t, deterministicFinality...)
		_, err := to.tc.checkSetScriptWithProofs(createSetScriptWithProofs(t, scriptV10), info)
		assert.ErrorContains(t, err, "ProvenInference feature must be activated for scripts version 10")
		_, err = to.tc.checkSetScriptWithProofs(createSetScriptWithProofs(t, scriptV9), info)
		assert.NoError(t, err)
	})
	for _, tc := range []struct {
		name     string
		features []settings.Feature
	}{
		{name: "ProvenInference", features: provenInference},
		// Proven Inference switches on Deterministic Finality too, so it permits V9 scripts by itself.
		{name: "ProvenInferenceWithoutDeterministicFinality", features: provenInferenceAlone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to, info := createEnv(t, tc.features...)
			_, err := to.tc.checkSetScriptWithProofs(createSetScriptWithProofs(t, scriptV10), info)
			assert.NoError(t, err)
			_, err = to.tc.checkSetScriptWithProofs(createSetScriptWithProofs(t, scriptV9), info)
			assert.NoError(t, err)
		})
	}
}

func TestCheckSetScriptWithProofsCheckScriptComplexity(t *testing.T) {
	tests := []struct {
		estimationStub            ride.TreeEstimation
		libVersions               []ast.LibraryVersion
		isDapp                    bool
		reducedVerifierComplexity bool
		valid                     bool
	}{
		// libVersion 1, 2
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV12 - 1,
				Verifier:   MaxVerifierScriptComplexityReduced - 1,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV1, ast.LibV2},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     true,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV12,
				Verifier:   MaxVerifierScriptComplexityReduced,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV1, ast.LibV2},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     true,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV12 + 1,
				Verifier:   MaxVerifierScriptComplexityReduced,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV1, ast.LibV2},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     false,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV12,
				Verifier:   MaxVerifierScriptComplexityReduced + 1,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV1, ast.LibV2},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     false,
		},
		// libVersion 3, 4
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV34 - 1,
				Verifier:   MaxVerifierScriptComplexity - 1,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV3, ast.LibV4},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     true,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV12,
				Verifier:   MaxVerifierScriptComplexity,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV3, ast.LibV4},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     true,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV34 + 1,
				Verifier:   MaxVerifierScriptComplexity,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV3, ast.LibV4},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     false,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV34,
				Verifier:   MaxVerifierScriptComplexity + 1,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV3, ast.LibV4},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     false,
		},
		// libVersion 5
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV5 - 1,
				Verifier:   MaxVerifierScriptComplexity - 1,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV5},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     true,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV5,
				Verifier:   MaxVerifierScriptComplexity,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV5},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     true,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV5 + 1,
				Verifier:   MaxVerifierScriptComplexity,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV5},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     false,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV5,
				Verifier:   MaxVerifierScriptComplexity + 1,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV5},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     false,
		},
		// libVersion 6, 7, 8, 9, 10
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV6 - 1,
				Verifier:   MaxVerifierScriptComplexity - 1,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV6, ast.LibV7, ast.LibV8, ast.LibV9, ast.LibV10},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     true,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV6,
				Verifier:   MaxVerifierScriptComplexity,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV6, ast.LibV7, ast.LibV8, ast.LibV9, ast.LibV10},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     true,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV6 + 1,
				Verifier:   MaxVerifierScriptComplexity,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV6, ast.LibV7, ast.LibV8, ast.LibV9, ast.LibV10},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     false,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV6,
				Verifier:   MaxVerifierScriptComplexity + 1,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV6, ast.LibV7, ast.LibV8, ast.LibV9, ast.LibV10},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     false,
		},
		// libVersion 3 to 10 - reduced script complexity
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV34,
				Verifier:   MaxVerifierScriptComplexityReduced - 1,
			},
			libVersions: []ast.LibraryVersion{
				ast.LibV3, ast.LibV4, ast.LibV5, ast.LibV6, ast.LibV7, ast.LibV8, ast.LibV9, ast.LibV10,
			},
			isDapp:                    true,
			reducedVerifierComplexity: true,
			valid:                     true,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV34,
				Verifier:   MaxVerifierScriptComplexityReduced,
			},
			libVersions: []ast.LibraryVersion{
				ast.LibV3, ast.LibV4, ast.LibV5, ast.LibV6, ast.LibV7, ast.LibV8, ast.LibV9, ast.LibV10,
			},
			isDapp:                    true,
			reducedVerifierComplexity: true,
			valid:                     true,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV34,
				Verifier:   MaxVerifierScriptComplexityReduced + 1,
			},
			libVersions: []ast.LibraryVersion{
				ast.LibV3, ast.LibV4, ast.LibV5, ast.LibV6, ast.LibV7, ast.LibV8, ast.LibV9, ast.LibV10,
			},
			isDapp:                    true,
			reducedVerifierComplexity: true,
			valid:                     false,
		},
		// libVersion 3 to 10 - not DApp
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV6 + 1,
				Verifier:   MaxVerifierScriptComplexity,
			},
			libVersions: []ast.LibraryVersion{
				ast.LibV3, ast.LibV4, ast.LibV5, ast.LibV6, ast.LibV7, ast.LibV8, ast.LibV9, ast.LibV10,
			},
			isDapp:                    false,
			reducedVerifierComplexity: false,
			valid:                     true,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV6,
				Verifier:   MaxVerifierScriptComplexity + 1,
			},
			libVersions: []ast.LibraryVersion{
				ast.LibV3, ast.LibV4, ast.LibV5, ast.LibV6, ast.LibV7, ast.LibV8, ast.LibV9, ast.LibV10,
			},
			isDapp:                    false,
			reducedVerifierComplexity: false,
			valid:                     false,
		},
		// libVersion 1, 2 - not DApp
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV6,
				Verifier:   MaxVerifierScriptComplexityReduced - 1,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV1, ast.LibV2},
			isDapp:                    false,
			reducedVerifierComplexity: false,
			valid:                     true,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV6,
				Verifier:   MaxVerifierScriptComplexityReduced,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV1, ast.LibV2},
			isDapp:                    false,
			reducedVerifierComplexity: false,
			valid:                     true,
		},
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV6,
				Verifier:   MaxVerifierScriptComplexityReduced + 1,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV1, ast.LibV2},
			isDapp:                    false,
			reducedVerifierComplexity: false,
			valid:                     false,
		},
		// unknown lib version
		{
			estimationStub: ride.TreeEstimation{
				Estimation: MaxCallableScriptComplexityV34,
				Verifier:   MaxVerifierScriptComplexity,
			},
			libVersions:               []ast.LibraryVersion{ast.LibV10 + 1, 128},
			isDapp:                    true,
			reducedVerifierComplexity: false,
			valid:                     false,
		},
	}
	for i, tc := range tests {
		for _, libVersion := range tc.libVersions {
			var checker transactionChecker

			err := checker.checkScriptComplexity(libVersion, tc.estimationStub, tc.isDapp, tc.reducedVerifierComplexity)
			if tc.valid {
				assert.NoError(t, err, "test case %d, libVersion %d", i, libVersion)
			} else {
				assert.Error(t, err, "test case %d, libVersion %d", i, libVersion)
			}
		}
	}
}

func TestCheckSetScriptWithProofsCheckDAppCallables(t *testing.T) {
	tests := []struct {
		comment         string
		source          string
		rideV6Activated bool
		valid           bool
	}{
		{
			comment: `
				{-# STDLIB_VERSION 6 #-}
				{-# CONTENT_TYPE DAPP #-}
				{-# SCRIPT_TYPE ACCOUNT #-}
				
				func test(a: List[Int|String], b: Int|String) = []
				
				@Callable(i)
				func f(a: Int) = []`,
			source:          "AAIGAAAAAAAAAAcIAhIDCgEBAAAAAQEAAAAEdGVzdAAAAAIAAAABYQAAAAFiBQAAAANuaWwAAAABAAAAAWkBAAAAAWYAAAABAAAAAWEFAAAAA25pbAAAAABzg4fU",
			rideV6Activated: true,
			valid:           true,
		},
		{
			comment: `
				{-# STDLIB_VERSION 6 #-}
				{-# CONTENT_TYPE DAPP #-}
				{-# SCRIPT_TYPE ACCOUNT #-}
				
				func test(a: List[Int|String], b: Int|String) = []
				
				@Callable(i)
				func f(a: List[Int]) = []`,
			source:          "AAIGAAAAAAAAAAcIAhIDCgERAAAAAQEAAAAEdGVzdAAAAAIAAAABYQAAAAFiBQAAAANuaWwAAAABAAAAAWkBAAAAAWYAAAABAAAAAWEFAAAAA25pbAAAAABqAgBk",
			rideV6Activated: true,
			valid:           true,
		},
		{
			comment: `
				{-# STDLIB_VERSION 5 #-}
				{-# CONTENT_TYPE DAPP #-}
				{-# SCRIPT_TYPE ACCOUNT #-}
				
				@Callable(i)
				func f(a: List[Int|String], b: Int|String) = []`,
			source:          "AAIFAAAAAAAAAAgIAhIECgIZCQAAAAAAAAABAAAAAWkBAAAAAWYAAAACAAAAAWEAAAABYgUAAAADbmlsAAAAAAcJFxY=",
			rideV6Activated: false,
			valid:           true,
		},
		{
			comment: `
				{-# STDLIB_VERSION 5 #-}
				{-# CONTENT_TYPE DAPP #-}
				{-# SCRIPT_TYPE ACCOUNT #-}
				
				@Callable(i)
				func f(a: List[Int|String], b: Int|String) = []`,
			source:          "AAIFAAAAAAAAAAgIAhIECgIZCQAAAAAAAAABAAAAAWkBAAAAAWYAAAACAAAAAWEAAAABYgUAAAADbmlsAAAAAAcJFxY=",
			rideV6Activated: true,
			valid:           true,
		},
		{
			comment: `
				{-# STDLIB_VERSION 6 #-}
				{-# CONTENT_TYPE DAPP #-}
				{-# SCRIPT_TYPE ACCOUNT #-}
				
				func test(a: List[Int|String], b: Int|String) = []
				
				@Verifier(tx)
				func verify() = sigVerify(tx.bodyBytes, tx.proofs[0], tx.senderPublicKey)`,
			source:          "AAIGAAAAAAAAAAIIAgAAAAEBAAAABHRlc3QAAAACAAAAAWEAAAABYgUAAAADbmlsAAAAAAAAAAEAAAACdHgBAAAABnZlcmlmeQAAAAAJAAH0AAAAAwgFAAAAAnR4AAAACWJvZHlCeXRlcwkAAZEAAAACCAUAAAACdHgAAAAGcHJvb2ZzAAAAAAAAAAAACAUAAAACdHgAAAAPc2VuZGVyUHVibGljS2V5UI0jkA==",
			rideV6Activated: true,
			valid:           true,
		},
		{
			comment: `
				{-# STDLIB_VERSION 6 #-}
				{-# CONTENT_TYPE DAPP #-}
				{-# SCRIPT_TYPE ACCOUNT #-}
				
				func test(a: List[Int|String], b: Int|String) = []
				
				@Callable(i)
				func f(a: Int, b: ByteVector, c: String, d: Boolean, e: List[Int]) = []`,
			source:          "AAIGAAAAAAAAAAsIAhIHCgUBAggEEQAAAAEBAAAABHRlc3QAAAACAAAAAWEAAAABYgUAAAADbmlsAAAAAQAAAAFpAQAAAAFmAAAABQAAAAFhAAAAAWIAAAABYwAAAAFkAAAAAWUFAAAAA25pbAAAAAAhm5rh",
			rideV6Activated: true,
			valid:           true,
		},
		{
			comment: `
				{-# STDLIB_VERSION 6 #-}
				{-# CONTENT_TYPE DAPP #-}
				{-# SCRIPT_TYPE ACCOUNT #-}
				
				@Callable(i)
				func f(a: Int|String) = []`,
			source:          "AAIGAAAAAAAAAAcIAhIDCgEJAAAAAAAAAAEAAAABaQEAAAABZgAAAAEAAAABYQUAAAADbmlsAAAAAK91tTo=",
			rideV6Activated: true,
			valid:           false,
		},
		{
			comment: `
				{-# STDLIB_VERSION 6 #-}
				{-# CONTENT_TYPE DAPP #-}
				{-# SCRIPT_TYPE ACCOUNT #-}
				
				@Callable(i)
				func f(a: List[Int|String]) = []`,
			source:          "AAIGAAAAAAAAAAcIAhIDCgEZAAAAAAAAAAEAAAABaQEAAAABZgAAAAEAAAABYQUAAAADbmlsAAAAAJ5dF/0=",
			rideV6Activated: true,
			valid:           false,
		},
		{
			comment: `
				{-# STDLIB_VERSION 6 #-}
				{-# CONTENT_TYPE DAPP #-}
				{-# SCRIPT_TYPE ACCOUNT #-}
				
				#serialized without metadata
				@Callable(i)
				func f(a: Int|String, b: List[Int|String]) = []`,
			source:          "AAIGAAAAAAAAAAIIAgAAAAAAAAABAAAAAWkBAAAAAWYAAAACAAAAAWEAAAABYgUAAAADbmlsAAAAAASMZSY=",
			rideV6Activated: true,
			valid:           true,
		},
		{
			comment: `
				{-# STDLIB_VERSION 6 #-}
				{-# CONTENT_TYPE DAPP #-}
				{-# SCRIPT_TYPE ACCOUNT #-}
				
				#serialized without metadata
				@Callable(i)
				func f(a: List[Int|String]) = []`,
			source:          "AAIGAAAAAAAAAAIIAgAAAAAAAAABAAAAAWkBAAAAAWYAAAABAAAAAWEFAAAAA25pbAAAAABbsAMQ",
			rideV6Activated: true,
			valid:           true,
		},
		{
			comment: `
				{-# STDLIB_VERSION 6 #-}
				{-# CONTENT_TYPE DAPP #-}
				{-# SCRIPT_TYPE ACCOUNT #-}
				
				func test(a: List[Int|String], b: Int|String) = []
				
				#serialized without metadata
				@Callable(i)
				func f(a: Int|String) = []`,
			source:          "AAIGAAAAAAAAAAIIAgAAAAEBAAAABHRlc3QAAAACAAAAAWEAAAABYgUAAAADbmlsAAAAAQAAAAFpAQAAAAFmAAAAAQAAAAFhBQAAAANuaWwAAAAAYJr92g==",
			rideV6Activated: true,
			valid:           true,
		},
	}
	for i, tc := range tests {
		var checker transactionChecker

		script, err := base64.StdEncoding.DecodeString(tc.source)
		require.NoError(t, err)
		tree, err := serialization.Parse(script)
		require.NoError(t, err)

		err = checker.checkDAppCallables(tree, tc.rideV6Activated)
		if tc.valid {
			assert.NoError(t, err, "test case %d: %s", i, tc.comment)
		} else {
			assert.Error(t, err, "test case %d: %s", i, tc.comment)
		}
	}
}

func TestCheckSetAssetScriptWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createSetAssetScriptWithProofs(t)

	assetInfo := defaultAssetInfo(proto.DigestTail(tx.AssetID), true)
	assetInfo.Issuer = tx.SenderPK
	to.stor.createAssetUsingInfo(t, tx.AssetID, assetInfo)

	// Must fail on non-smart assets.
	_, err := to.tc.checkSetAssetScriptWithProofs(tx, info)
	assert.Error(t, err, "checkSetAssetScriptWithProofs did not fail with non-smart asset")

	// Make it smart.
	err = to.stor.entities.scriptsStorage.setAssetScript(tx.AssetID, tx.Script, blockID0)
	assert.NoError(t, err, "setAssetScript failed")

	// Now should pass.
	_, err = to.tc.checkSetAssetScriptWithProofs(tx, info)
	assert.NoError(t, err, "checkSetAssetScriptWithProofs failed with valid SetAssetScriptWithProofs tx")

	// Check that smart assets are detected properly.
	to.stor.createSmartAsset(t, tx.AssetID)
	checkerData, err := to.tc.checkSetAssetScriptWithProofs(tx, info)
	assert.NoError(t, err)
	smartAssets := checkerData.smartAssets
	assert.Equal(t, 1, len(smartAssets))
	assert.Equal(t, tx.AssetID, smartAssets[0])

	// Check invalid timestamp failure.
	tx.Timestamp = 0
	_, err = to.tc.checkSetAssetScriptWithProofs(tx, info)
	assert.Error(t, err, "checkSetAssetScriptWithProofs did not fail with invalid timestamp")
}

func TestCheckInvokeScriptWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	payments := []proto.ScriptPayment{
		{Amount: 1, Asset: *testGlobal.asset0.asset},
	}
	tx := createInvokeScriptWithProofs(t, payments, proto.FunctionCall{}, proto.OptionalAsset{}, 1)

	to.stor.addBlock(t, blockID0)
	assetId := tx.Payments[0].Asset.ID
	to.stor.createAsset(t, assetId)
	to.stor.setScript(t, testGlobal.recipientInfo.pk, testGlobal.scriptBytes, blockID0)

	// Check activation.
	_, err := to.tc.checkInvokeScriptWithProofs(tx, info)
	assert.Error(t, err, "checkInvokeScriptWithProofs did not fail prior to Ride4DApps activation")
	to.stor.activateFeature(t, int16(settings.Ride4DApps))
	_, err = to.tc.checkInvokeScriptWithProofs(tx, info)
	assert.NoError(t, err, "checkInvokeScriptWithProofs failed with valid tx")

	// Check non-issued asset.
	tx.Payments[0].Asset = *testGlobal.asset2.asset
	_, err = to.tc.checkInvokeScriptWithProofs(tx, info)
	assert.Error(t, err, "checkInvokeScriptWithProofs did not fail with invalid asset")
	tx.Payments[0].Asset = *testGlobal.asset0.asset

	// Check that smart assets are detected properly.
	to.stor.createSmartAsset(t, assetId)
	checkerData, err := to.tc.checkInvokeScriptWithProofs(tx, info)
	assert.NoError(t, err)
	smartAssets := checkerData.smartAssets
	assert.Equal(t, 1, len(smartAssets))
	assert.Equal(t, assetId, smartAssets[0])

	// Check invalid timestamp failure.
	tx.Timestamp = 0
	_, err = to.tc.checkInvokeScriptWithProofs(tx, info)
	assert.Error(t, err, "checkInvokeScriptWithProofs did not fail with invalid timestamp")
}

func TestCheckUpdateAssetInfoWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createUpdateAssetInfoWithProofs(t)
	// We create asset using random block here on purpose, this way
	// heights are not messed up in this test.
	assetInfo := to.stor.createAssetUsingRandomBlock(t, tx.AssetID)
	to.stor.createAsset(t, tx.FeeAsset.ID)
	tx.SenderPK = assetInfo.Issuer

	info.blockchainHeight = 100001

	// Check fail prior to activation.
	_, err := to.tc.checkUpdateAssetInfoWithProofs(tx, info)
	assert.EqualError(t, err, "BlockV5 must be activated for UpdateAssetInfo transaction")

	to.stor.activateFeature(t, int16(settings.BlockV5))

	// Check valid.
	_, err = to.tc.checkUpdateAssetInfoWithProofs(tx, info)
	assert.NoError(t, err, "checkUpdateAssetInfoWithProofs failed with valid tx")

	// Check that smart assets are detected properly.
	to.stor.createSmartAsset(t, tx.AssetID)
	checkerData, err := to.tc.checkUpdateAssetInfoWithProofs(tx, info)
	assert.NoError(t, err)
	smartAssets := checkerData.smartAssets
	assert.Equal(t, 1, len(smartAssets))
	assert.Equal(t, tx.AssetID, smartAssets[0])

	tx.SenderPK = testGlobal.recipientInfo.pk
	_, err = to.tc.checkUpdateAssetInfoWithProofs(tx, info)
	assert.EqualError(t, err, "asset was issued by other address")
	tx.SenderPK = assetInfo.Issuer

	info.blockchainHeight = 99999
	_, err = to.tc.checkUpdateAssetInfoWithProofs(tx, info)
	correctError := fmt.Sprintf("Can't update info of asset with id=%s before height %d, current height is %d",
		tx.AssetID.String(), 1+to.tc.settings.MinUpdateAssetInfoInterval, info.blockchainHeight+1,
	)
	assert.EqualError(t, err, correctError)
}

func TestCheckInvokeExpressionWithProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)

	tx := createInvokeExpressionWithProofs(t, make([]byte, 1), proto.OptionalAsset{}, 1)

	// Check activation.
	_, err := to.tc.checkInvokeExpressionWithProofs(tx, info)
	assert.EqualError(t, err, fmt.Sprintf("can not use InvokeExpression before feature (%d) activation",
		settings.InvokeExpression))
}

// TestCheckInvokeExpressionWithProofsRideV10 follows Scala InvokeExpressionTest "Ride V10 expressions require
// Ride V10 activation": an expression of library version 10 and above needs feature Proven Inference, while older
// expressions are checked against no Ride feature at all.
func TestCheckInvokeExpressionWithProofsRideV10(t *testing.T) {
	const fee = invokeFeeInFeeUnits * FeeUnit
	compile := func(t *testing.T, version ast.LibraryVersion) []byte {
		src := fmt.Sprintf(`
			{-# STDLIB_VERSION %d #-}
			{-# CONTENT_TYPE EXPRESSION #-}
			{-# SCRIPT_TYPE ACCOUNT #-}
			true`, version)
		scriptBytes, compileErrs := compiler.Compile(src, false, true)
		require.NoError(t, errors.Join(compileErrs...))
		return scriptBytes
	}
	rideV10Error := "ProvenInference feature must be activated for scripts version 10"
	for _, test := range []struct {
		name     string
		features []settings.Feature
		version  ast.LibraryVersion
		err      string
	}{
		{name: "V10 without ProvenInference", features: []settings.Feature{settings.InvokeExpression},
			version: ast.LibV10, err: rideV10Error},
		{name: "V10 with DeterministicFinality only",
			features: []settings.Feature{settings.InvokeExpression, settings.DeterministicFinality},
			version:  ast.LibV10, err: rideV10Error},
		{name: "V6 without RideV6 and ProvenInference", features: []settings.Feature{settings.InvokeExpression},
			version: ast.LibV6},
		{name: "V9 without DeterministicFinality", features: []settings.Feature{settings.InvokeExpression},
			version: ast.LibV9},
		{name: "V10 with ProvenInference", features: []settings.Feature{settings.InvokeExpression, settings.ProvenInference},
			version: ast.LibV10},
		{name: "V6 with ProvenInference", features: []settings.Feature{settings.InvokeExpression, settings.ProvenInference},
			version: ast.LibV6},
		{name: "V10 without InvokeExpression", features: []settings.Feature{settings.ProvenInference},
			version: ast.LibV10,
			err:     fmt.Sprintf("can not use InvokeExpression before feature (%d) activation", settings.InvokeExpression)},
	} {
		t.Run(test.name, func(t *testing.T) {
			info := defaultCheckerInfo()
			to := createCheckerTestObjects(t, info)
			for _, f := range test.features {
				to.stor.activateAnyFeature(t, f)
			}
			tx := createInvokeExpressionWithProofs(t, compile(t, test.version), proto.OptionalAsset{}, fee)
			_, err := to.tc.checkInvokeExpressionWithProofs(tx, info)
			if test.err != "" {
				assert.EqualError(t, err, test.err)
				return
			}
			assert.NoError(t, err)
		})
	}
	t.Run("unparsable expression", func(t *testing.T) {
		info := defaultCheckerInfo()
		to := createCheckerTestObjects(t, info)
		to.stor.activateAnyFeature(t, settings.InvokeExpression)
		tx := createInvokeExpressionWithProofs(t, []byte{0xff, 0x01}, proto.OptionalAsset{}, fee)
		_, err := to.tc.checkInvokeExpressionWithProofs(tx, info)
		assert.ErrorContains(t, err, "failed to parse invoke expression")
	})
}

func TestScriptActivation(t *testing.T) {
	uptoRide4DApps := []settings.Feature{settings.Ride4DApps}
	uptoBlockV5 := []settings.Feature{settings.Ride4DApps, settings.BlockV5}
	uptoRideV5 := []settings.Feature{settings.Ride4DApps, settings.BlockV5, settings.RideV5}
	uptoRideV6 := []settings.Feature{settings.Ride4DApps, settings.BlockV5, settings.RideV5, settings.RideV6}
	uptoBlockRewardDistribution := []settings.Feature{settings.Ride4DApps, settings.BlockV5, settings.RideV5,
		settings.RideV6, settings.BlockRewardDistribution}
	uptoLightNode := []settings.Feature{settings.Ride4DApps, settings.BlockV5, settings.RideV5,
		settings.RideV6, settings.BlockRewardDistribution, settings.LightNode}
	uptoDeterministicFinality := []settings.Feature{settings.Ride4DApps, settings.BlockV5, settings.RideV5,
		settings.RideV6, settings.BlockRewardDistribution, settings.LightNode, settings.BoostBlockReward,
		settings.DeterministicFinality}
	uptoProvenInference := []settings.Feature{settings.Ride4DApps, settings.BlockV5, settings.RideV5,
		settings.RideV6, settings.BlockRewardDistribution, settings.LightNode, settings.BoostBlockReward,
		settings.DeterministicFinality, settings.ProvenInference}
	tests := []struct {
		libVersion ast.LibraryVersion
		active     []settings.Feature
		valid      bool
	}{
		{libVersion: ast.LibV1, active: nil, valid: true},
		{libVersion: ast.LibV2, active: nil, valid: true},
		{libVersion: ast.LibV3, active: nil, valid: false},
		{libVersion: ast.LibV4, active: nil, valid: false},
		{libVersion: ast.LibV5, active: nil, valid: false},
		{libVersion: ast.LibV6, active: nil, valid: false},
		{libVersion: ast.LibV7, active: nil, valid: false},
		{libVersion: ast.LibV8, active: nil, valid: false},
		{libVersion: ast.LibV9, active: nil, valid: false},
		{libVersion: ast.LibV10, active: nil, valid: false},

		{libVersion: ast.LibV1, active: uptoRide4DApps, valid: true},
		{libVersion: ast.LibV2, active: uptoRide4DApps, valid: true},
		{libVersion: ast.LibV3, active: uptoRide4DApps, valid: true},
		{libVersion: ast.LibV4, active: uptoRide4DApps, valid: false},
		{libVersion: ast.LibV5, active: uptoRide4DApps, valid: false},
		{libVersion: ast.LibV6, active: uptoRide4DApps, valid: false},
		{libVersion: ast.LibV7, active: uptoRide4DApps, valid: false},
		{libVersion: ast.LibV8, active: uptoRide4DApps, valid: false},
		{libVersion: ast.LibV9, active: uptoRide4DApps, valid: false},
		{libVersion: ast.LibV10, active: uptoRide4DApps, valid: false},

		{libVersion: ast.LibV1, active: uptoBlockV5, valid: true},
		{libVersion: ast.LibV2, active: uptoBlockV5, valid: true},
		{libVersion: ast.LibV3, active: uptoBlockV5, valid: true},
		{libVersion: ast.LibV4, active: uptoBlockV5, valid: true},
		{libVersion: ast.LibV5, active: uptoBlockV5, valid: false},
		{libVersion: ast.LibV6, active: uptoBlockV5, valid: false},
		{libVersion: ast.LibV7, active: uptoBlockV5, valid: false},
		{libVersion: ast.LibV8, active: uptoBlockV5, valid: false},
		{libVersion: ast.LibV9, active: uptoBlockV5, valid: false},
		{libVersion: ast.LibV10, active: uptoBlockV5, valid: false},

		{libVersion: ast.LibV1, active: uptoRideV5, valid: true},
		{libVersion: ast.LibV2, active: uptoRideV5, valid: true},
		{libVersion: ast.LibV3, active: uptoRideV5, valid: true},
		{libVersion: ast.LibV4, active: uptoRideV5, valid: true},
		{libVersion: ast.LibV5, active: uptoRideV5, valid: true},
		{libVersion: ast.LibV6, active: uptoRideV5, valid: false},
		{libVersion: ast.LibV7, active: uptoRideV5, valid: false},
		{libVersion: ast.LibV8, active: uptoRideV5, valid: false},
		{libVersion: ast.LibV9, active: uptoRideV5, valid: false},
		{libVersion: ast.LibV10, active: uptoRideV5, valid: false},

		{libVersion: ast.LibV1, active: uptoRideV6, valid: true},
		{libVersion: ast.LibV2, active: uptoRideV6, valid: true},
		{libVersion: ast.LibV3, active: uptoRideV6, valid: true},
		{libVersion: ast.LibV4, active: uptoRideV6, valid: true},
		{libVersion: ast.LibV5, active: uptoRideV6, valid: true},
		{libVersion: ast.LibV6, active: uptoRideV6, valid: true},
		{libVersion: ast.LibV7, active: uptoRideV6, valid: false},
		{libVersion: ast.LibV8, active: uptoRideV6, valid: false},
		{libVersion: ast.LibV9, active: uptoRideV6, valid: false},
		{libVersion: ast.LibV10, active: uptoRideV6, valid: false},

		{libVersion: ast.LibV1, active: uptoBlockRewardDistribution, valid: true},
		{libVersion: ast.LibV2, active: uptoBlockRewardDistribution, valid: true},
		{libVersion: ast.LibV3, active: uptoBlockRewardDistribution, valid: true},
		{libVersion: ast.LibV4, active: uptoBlockRewardDistribution, valid: true},
		{libVersion: ast.LibV5, active: uptoBlockRewardDistribution, valid: true},
		{libVersion: ast.LibV6, active: uptoBlockRewardDistribution, valid: true},
		{libVersion: ast.LibV7, active: uptoBlockRewardDistribution, valid: true},
		{libVersion: ast.LibV8, active: uptoBlockRewardDistribution, valid: false},
		{libVersion: ast.LibV9, active: uptoBlockRewardDistribution, valid: false},
		{libVersion: ast.LibV10, active: uptoBlockRewardDistribution, valid: false},

		{libVersion: ast.LibV1, active: uptoLightNode, valid: false},
		{libVersion: ast.LibV2, active: uptoLightNode, valid: false},
		{libVersion: ast.LibV3, active: uptoLightNode, valid: false},
		{libVersion: ast.LibV4, active: uptoLightNode, valid: true},
		{libVersion: ast.LibV5, active: uptoLightNode, valid: true},
		{libVersion: ast.LibV6, active: uptoLightNode, valid: true},
		{libVersion: ast.LibV7, active: uptoLightNode, valid: true},
		{libVersion: ast.LibV8, active: uptoLightNode, valid: true},
		{libVersion: ast.LibV9, active: uptoLightNode, valid: false},
		{libVersion: ast.LibV10, active: uptoLightNode, valid: false},

		{libVersion: ast.LibV1, active: uptoDeterministicFinality, valid: false},
		{libVersion: ast.LibV2, active: uptoDeterministicFinality, valid: false},
		{libVersion: ast.LibV3, active: uptoDeterministicFinality, valid: false},
		{libVersion: ast.LibV4, active: uptoDeterministicFinality, valid: true},
		{libVersion: ast.LibV5, active: uptoDeterministicFinality, valid: true},
		{libVersion: ast.LibV6, active: uptoDeterministicFinality, valid: true},
		{libVersion: ast.LibV7, active: uptoDeterministicFinality, valid: true},
		{libVersion: ast.LibV8, active: uptoDeterministicFinality, valid: true},
		{libVersion: ast.LibV9, active: uptoDeterministicFinality, valid: true},
		{libVersion: ast.LibV10, active: uptoDeterministicFinality, valid: false},

		{libVersion: ast.LibV1, active: uptoProvenInference, valid: false},
		{libVersion: ast.LibV2, active: uptoProvenInference, valid: false},
		{libVersion: ast.LibV3, active: uptoProvenInference, valid: false},
		{libVersion: ast.LibV4, active: uptoProvenInference, valid: true},
		{libVersion: ast.LibV5, active: uptoProvenInference, valid: true},
		{libVersion: ast.LibV6, active: uptoProvenInference, valid: true},
		{libVersion: ast.LibV7, active: uptoProvenInference, valid: true},
		{libVersion: ast.LibV8, active: uptoProvenInference, valid: true},
		{libVersion: ast.LibV9, active: uptoProvenInference, valid: true},
		{libVersion: ast.LibV10, active: uptoProvenInference, valid: true},
	}
	for i, test := range tests {
		mfs := NewMockFeaturesState(t)
		mfs.EXPECT().newestIsActivated(mock.Anything).RunAndReturn(func(featureID int16) (bool, error) {
			for _, f := range test.active {
				if int16(f) == featureID {
					return true, nil
				}
			}
			return false, nil
		}).Maybe()
		stor := &blockchainEntitiesStorage{features: mfs}
		checker, err := newTransactionChecker(proto.BlockID{}, stor, settings.MustTestNetSettings())
		require.NoError(t, err)
		blockV2 := test.libVersion >= ast.LibV3
		_, err = checker.scriptActivation(test.libVersion, blockV2)
		if test.valid {
			assert.NoError(t, err, "test case %d", i)
		} else {
			assert.Error(t, err, "test case %d", i)
		}
	}
}

func TestGenerationPeriodStart(t *testing.T) {
	for i, test := range []struct {
		activation, height, length uint64
		currStart                  uint64
		nextStart                  uint64
		failed                     bool
		err                        string
	}{
		// Activation at height 0, period length 10.
		{activation: 0, height: 0, length: 10, currStart: 0, nextStart: 11, failed: false, err: ""},
		{activation: 0, height: 1, length: 10, currStart: 0, nextStart: 11, failed: false, err: ""},
		{activation: 0, height: 5, length: 10, currStart: 0, nextStart: 11, failed: false, err: ""},
		{activation: 0, height: 10, length: 10, currStart: 0, nextStart: 11, failed: false, err: ""},
		{activation: 0, height: 11, length: 10, currStart: 11, nextStart: 21, failed: false, err: ""},
		{activation: 0, height: 15, length: 10, currStart: 11, nextStart: 21, failed: false, err: ""},
		{activation: 0, height: 20, length: 10, currStart: 11, nextStart: 21, failed: false, err: ""},
		// Activation at height 10, period length 10.
		{activation: 10, height: 10, length: 10, currStart: 10, nextStart: 21, failed: false, err: ""},
		{activation: 10, height: 11, length: 10, currStart: 10, nextStart: 21, failed: false, err: ""},
		{activation: 10, height: 15, length: 10, currStart: 10, nextStart: 21, failed: false, err: ""},
		{activation: 10, height: 20, length: 10, currStart: 10, nextStart: 21, failed: false, err: ""},
		{activation: 10, height: 21, length: 10, currStart: 21, nextStart: 31, failed: false, err: ""},
		{activation: 10, height: 25, length: 10, currStart: 21, nextStart: 31, failed: false, err: ""},
		{activation: 10, height: 30, length: 10, currStart: 21, nextStart: 31, failed: false, err: ""},
		// Activation at height 1, period length 10.
		{activation: 1, height: 1, length: 10, currStart: 1, nextStart: 12, failed: false, err: ""},
		{activation: 1, height: 2, length: 10, currStart: 1, nextStart: 12, failed: false, err: ""},
		{activation: 1, height: 5, length: 10, currStart: 1, nextStart: 12, failed: false, err: ""},
		{activation: 1, height: 11, length: 10, currStart: 1, nextStart: 12, failed: false, err: ""},
		{activation: 1, height: 12, length: 10, currStart: 12, nextStart: 22, failed: false, err: ""},
		{activation: 1, height: 15, length: 10, currStart: 12, nextStart: 22, failed: false, err: ""},
		{activation: 1, height: 21, length: 10, currStart: 12, nextStart: 22, failed: false, err: ""},
		// Activation at height 3, period length 10.
		{activation: 3, height: 3, length: 10, currStart: 3, nextStart: 14, failed: false, err: ""},
		{activation: 3, height: 4, length: 10, currStart: 3, nextStart: 14, failed: false, err: ""},
		{activation: 3, height: 8, length: 10, currStart: 3, nextStart: 14, failed: false, err: ""},
		{activation: 3, height: 13, length: 10, currStart: 3, nextStart: 14, failed: false, err: ""},
		{activation: 3, height: 14, length: 10, currStart: 14, nextStart: 24, failed: false, err: ""},
		{activation: 3, height: 18, length: 10, currStart: 14, nextStart: 24, failed: false, err: ""},
		{activation: 3, height: 23, length: 10, currStart: 14, nextStart: 24, failed: false, err: ""},
		// Activation at height 1, period length 3_000.
		{activation: 1, height: 1, length: 3_000, currStart: 1, nextStart: 3_002, failed: false, err: ""},
		{activation: 1, height: 2, length: 3_000, currStart: 1, nextStart: 3_002, failed: false, err: ""},
		{activation: 1, height: 1_500, length: 3_000, currStart: 1, nextStart: 3_002, failed: false, err: ""},
		{activation: 1, height: 3_001, length: 3_000, currStart: 1, nextStart: 3_002, failed: false, err: ""},
		{activation: 1, height: 3_002, length: 3_000, currStart: 3_002, nextStart: 6_002, failed: false, err: ""},
		{activation: 1, height: 4_500, length: 3_000, currStart: 3_002, nextStart: 6_002, failed: false, err: ""},
		{activation: 1, height: 6_001, length: 3_000, currStart: 3_002, nextStart: 6_002, failed: false, err: ""},
		// Activation at height 9_000, period length 3_000.
		{activation: 9_000, height: 9_000, length: 3_000, currStart: 9_000, nextStart: 12_001, failed: false, err: ""},
		{activation: 9_000, height: 9_001, length: 3_000, currStart: 9_000, nextStart: 12_001, failed: false, err: ""},
		{activation: 9_000, height: 10_500, length: 3_000, currStart: 9_000, nextStart: 12_001, failed: false, err: ""},
		{activation: 9_000, height: 12_000, length: 3_000, currStart: 9_000, nextStart: 12_001, failed: false, err: ""},
		{activation: 9_000, height: 12_001, length: 3_000, currStart: 12_001, nextStart: 15_001, failed: false, err: ""},
		{activation: 9_000, height: 14_500, length: 3_000, currStart: 12_001, nextStart: 15_001, failed: false, err: ""},
		{activation: 9_000, height: 15_000, length: 3_000, currStart: 12_001, nextStart: 15_001, failed: false, err: ""},
		// Fail on heights less than activation height.
		{activation: 9_000, height: 1_000, length: 3_000, currStart: 0, nextStart: 0, failed: true,
			err: "invalid block height 1000, must be greater than feature #25 \"Deterministic Finality and Ride V9\" " +
				"activation height 9000\n" +
				"invalid block height 1000, must be greater than feature #25 \"Deterministic Finality and Ride V9\" " +
				"activation height 9000"},
		{activation: 1, height: 110_001, length: 10_000, currStart: 100_002, nextStart: 110_002, failed: false, err: ""},
		// Scala tests
		{activation: 7, height: 7, length: 3, currStart: 7, nextStart: 11, failed: false, err: ""},
		{activation: 7, height: 8, length: 3, currStart: 7, nextStart: 11, failed: false, err: ""},
		{activation: 7, height: 10, length: 3, currStart: 7, nextStart: 11, failed: false, err: ""},
		{activation: 7, height: 11, length: 3, currStart: 11, nextStart: 14, failed: false, err: ""},
		{activation: 7, height: 12, length: 3, currStart: 11, nextStart: 14, failed: false, err: ""},
		{activation: 7, height: 13, length: 3, currStart: 11, nextStart: 14, failed: false, err: ""},
		{activation: 7, height: 14, length: 3, currStart: 14, nextStart: 17, failed: false, err: ""},
	} {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			currStart, currErr := CurrentGenerationPeriodStart(test.activation, test.height, test.length)
			nextStart, nextErr := NextGenerationPeriodStart(test.activation, test.height, test.length)
			err := errors.Join(currErr, nextErr)
			if test.failed {
				assert.EqualError(t, err, test.err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, int(test.currStart), int(currStart))
				assert.Equal(t, int(test.nextStart), int(nextStart))
			}
		})
	}
}

func TestGenerationPeriodEnd(t *testing.T) {
	for i, test := range []struct {
		activation, height, length, offset uint64
		end                                uint64
		failed                             bool
		err                                string
	}{
		// Activation at height 0, period length 10.
		{activation: 0, height: 0, length: 10, offset: 0, end: 10, failed: false, err: ""},
		{activation: 0, height: 1, length: 10, offset: 0, end: 10, failed: false, err: ""},
		{activation: 0, height: 5, length: 10, offset: 0, end: 10, failed: false, err: ""},
		{activation: 0, height: 10, length: 10, offset: 0, end: 10, failed: false, err: ""},
		{activation: 0, height: 0, length: 10, offset: 1, end: 20, failed: false, err: ""},
		{activation: 0, height: 1, length: 10, offset: 1, end: 20, failed: false, err: ""},
		{activation: 0, height: 5, length: 10, offset: 1, end: 20, failed: false, err: ""},
		{activation: 0, height: 10, length: 10, offset: 1, end: 20, failed: false, err: ""},
		{activation: 0, height: 11, length: 10, offset: 0, end: 20, failed: false, err: ""},
		{activation: 0, height: 15, length: 10, offset: 0, end: 20, failed: false, err: ""},
		{activation: 0, height: 20, length: 10, offset: 0, end: 20, failed: false, err: ""},
		// Activation at height 10, period length 10.
		{activation: 10, height: 10, length: 10, offset: 0, end: 20, failed: false, err: ""},
		{activation: 10, height: 11, length: 10, offset: 0, end: 20, failed: false, err: ""},
		{activation: 10, height: 15, length: 10, offset: 0, end: 20, failed: false, err: ""},
		{activation: 10, height: 20, length: 10, offset: 0, end: 20, failed: false, err: ""},
		{activation: 10, height: 21, length: 10, offset: 0, end: 30, failed: false, err: ""},
		{activation: 10, height: 25, length: 10, offset: 0, end: 30, failed: false, err: ""},
		{activation: 10, height: 30, length: 10, offset: 0, end: 30, failed: false, err: ""},
		// Activation at height 1, period length 10.
		{activation: 1, height: 1, length: 10, offset: 0, end: 11, failed: false, err: ""},
		{activation: 1, height: 2, length: 10, offset: 0, end: 11, failed: false, err: ""},
		{activation: 1, height: 5, length: 10, offset: 0, end: 11, failed: false, err: ""},
		{activation: 1, height: 11, length: 10, offset: 0, end: 11, failed: false, err: ""},
		{activation: 1, height: 12, length: 10, offset: 0, end: 21, failed: false, err: ""},
		{activation: 1, height: 15, length: 10, offset: 0, end: 21, failed: false, err: ""},
		{activation: 1, height: 21, length: 10, offset: 0, end: 21, failed: false, err: ""},
		// Activation at height 3, period length 10.
		{activation: 3, height: 3, length: 10, offset: 0, end: 13, failed: false, err: ""},
		{activation: 3, height: 4, length: 10, offset: 0, end: 13, failed: false, err: ""},
		{activation: 3, height: 8, length: 10, offset: 0, end: 13, failed: false, err: ""},
		{activation: 3, height: 13, length: 10, offset: 0, end: 13, failed: false, err: ""},
		{activation: 3, height: 14, length: 10, offset: 0, end: 23, failed: false, err: ""},
		{activation: 3, height: 18, length: 10, offset: 0, end: 23, failed: false, err: ""},
		{activation: 3, height: 23, length: 10, offset: 0, end: 23, failed: false, err: ""},
		{activation: 3, height: 14, length: 10, offset: 1, end: 33, failed: false, err: ""},
		{activation: 3, height: 18, length: 10, offset: 1, end: 33, failed: false, err: ""},
		{activation: 3, height: 23, length: 10, offset: 1, end: 33, failed: false, err: ""},
		// Activation at height 1, period length 3_000.
		{activation: 1, height: 1, length: 3_000, offset: 0, end: 3_001, failed: false, err: ""},
		{activation: 1, height: 2, length: 3_000, offset: 0, end: 3_001, failed: false, err: ""},
		{activation: 1, height: 1_500, length: 3_000, offset: 0, end: 3_001, failed: false, err: ""},
		{activation: 1, height: 3_001, length: 3_000, offset: 0, end: 3_001, failed: false, err: ""},
		{activation: 1, height: 3_002, length: 3_000, offset: 0, end: 6_001, failed: false, err: ""},
		{activation: 1, height: 4_500, length: 3_000, offset: 0, end: 6_001, failed: false, err: ""},
		{activation: 1, height: 6_001, length: 3_000, offset: 0, end: 6_001, failed: false, err: ""},
		// Activation at height 9_000, period length 3_000.
		{activation: 9_000, height: 9_000, length: 3_000, offset: 0, end: 12_000, failed: false, err: ""},
		{activation: 9_000, height: 9_001, length: 3_000, offset: 0, end: 12_000, failed: false, err: ""},
		{activation: 9_000, height: 10_500, length: 3_000, offset: 0, end: 12_000, failed: false, err: ""},
		{activation: 9_000, height: 12_000, length: 3_000, offset: 0, end: 12_000, failed: false, err: ""},
		{activation: 9_000, height: 9_000, length: 3_000, offset: 1, end: 15_000, failed: false, err: ""},
		{activation: 9_000, height: 9_001, length: 3_000, offset: 1, end: 15_000, failed: false, err: ""},
		{activation: 9_000, height: 10_500, length: 3_000, offset: 1, end: 15_000, failed: false, err: ""},
		{activation: 9_000, height: 12_000, length: 3_000, offset: 1, end: 15_000, failed: false, err: ""},
		{activation: 9_000, height: 12_001, length: 3_000, offset: 0, end: 15_000, failed: false, err: ""},
		{activation: 9_000, height: 14_500, length: 3_000, offset: 0, end: 15_000, failed: false, err: ""},
		{activation: 9_000, height: 15_000, length: 3_000, offset: 0, end: 15_000, failed: false, err: ""},
		// Fail on heights less than activation height.
		{activation: 9_000, height: 1_000, length: 3_000, offset: 0, end: 0, failed: true,
			err: "invalid block height 1000, must be greater than feature #25 \"Deterministic Finality and Ride V9\" " +
				"activation height 9000"},
		{activation: 1, height: 110_001, length: 10_000, offset: 0, end: 110_001, failed: false, err: ""},
		{activation: 1, height: 110_001, length: 10_000, offset: 1, end: 120_001, failed: false, err: ""},
		{activation: 1, height: 110_001, length: 10_000, offset: 2, end: 130_001, failed: false, err: ""},
		// Scala tests
		{activation: 7, height: 7, length: 3, offset: 0, end: 10, failed: false, err: ""},
		{activation: 7, height: 8, length: 3, offset: 0, end: 10, failed: false, err: ""},
		{activation: 7, height: 10, length: 3, offset: 0, end: 10, failed: false, err: ""},
		{activation: 7, height: 11, length: 3, offset: 0, end: 13, failed: false, err: ""},
		{activation: 7, height: 12, length: 3, offset: 0, end: 13, failed: false, err: ""},
		{activation: 7, height: 13, length: 3, offset: 0, end: 13, failed: false, err: ""},
		{activation: 7, height: 14, length: 3, offset: 0, end: 16, failed: false, err: ""},
	} {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			end, err := generationPeriodEnd(test.activation, test.height, test.length, test.offset)
			if test.failed {
				assert.EqualError(t, err, test.err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, int(test.end), int(end))
			}
		})
	}
}

func TestCheckCommitToGenerationWithProofs(t *testing.T) {
	invalidFeeOpts := []txOption[*proto.CommitToGenerationWithProofs]{
		withFee[*proto.CommitToGenerationWithProofs](12345),
	}
	// Calculate transaction timestamps based on the value of defaultTimestamp increased by 1.
	dts := defaultTimestamp + 1
	parentTimestamp := dts - settings.MustMainNetSettings().MaxTxTimeBackOffset/2
	tsInThePastOpts := []txOption[*proto.CommitToGenerationWithProofs]{
		withTimestamp[*proto.CommitToGenerationWithProofs](parentTimestamp - 7_200_001),
	}
	tsInTheFutureOpts := []txOption[*proto.CommitToGenerationWithProofs]{
		withTimestamp[*proto.CommitToGenerationWithProofs](dts + 5_400_001),
	}
	for i, test := range []struct {
		start            uint32
		opts             []txOption[*proto.CommitToGenerationWithProofs]
		blockchainHeight uint64
		active           bool
		valid            bool
		err              string
	}{
		{start: 12345, opts: nil, blockchainHeight: 100_000, active: false, valid: false,
			err: "DeterministicFinality feature must be activated for CommitToGeneration transaction"},
		{start: 12345, opts: nil, blockchainHeight: 100_000, active: true, valid: false,
			err: "invalid NextGenerationPeriodStart: expected 100002, got 12345"},
		// Invalid because of insufficient fee.
		{start: 100_001, opts: invalidFeeOpts, blockchainHeight: 100_000, active: true, valid: false,
			err: "Fee 12345 does not exceed minimal value of 10000000 WAVES. "},
		// Invalid because of incorrect timestamp.
		{start: 100_001, opts: tsInThePastOpts, blockchainHeight: 100_000, active: true, valid: false,
			err: "invalid timestamp: Transaction timestamp 1479157200000 is more than 7200000ms in the past: " +
				"early transaction creation time"},
		{start: 100_001, opts: tsInTheFutureOpts, blockchainHeight: 100_000, active: true, valid: false,
			err: "invalid timestamp: Transaction timestamp 1479173400002 is more than 5400000ms in the future"},
		// Invalid to commit to the current period at any moment of the period.
		{start: 100_001, opts: nil, blockchainHeight: 100_000, active: true, valid: false,
			err: "invalid NextGenerationPeriodStart: expected 100002, got 100001"},
		{start: 100_001, opts: nil, blockchainHeight: 101_234, active: true, valid: false,
			err: "invalid NextGenerationPeriodStart: expected 110002, got 100001"},
		{start: 100_001, opts: nil, blockchainHeight: 109_999, active: true, valid: false,
			err: "invalid NextGenerationPeriodStart: expected 110002, got 100001"},
		// Valid to commit to the next period at the start of the current period.
		{start: 10_002, opts: nil, blockchainHeight: 1, active: true, valid: true, err: ""},
		// Valid to commit to the next period at any moment of the current period.
		{start: 10_002, opts: nil, blockchainHeight: 1_234, active: true, valid: true, err: ""},
		// Valid to commit to the next period at the end of the current period.
		{start: 10_002, opts: nil, blockchainHeight: 10_000, active: true, valid: true, err: ""},
		// Invalid to commit for more than one period ahead.
		{start: 120_001, opts: nil, blockchainHeight: 100_000, active: true, valid: false,
			err: "invalid NextGenerationPeriodStart: expected 100002, got 120001"},
		{start: 120_001, opts: nil, blockchainHeight: 101_234, active: true, valid: false,
			err: "invalid NextGenerationPeriodStart: expected 110002, got 120001"},
		{start: 120_001, opts: nil, blockchainHeight: 109_999, active: true, valid: false,
			err: "invalid NextGenerationPeriodStart: expected 110002, got 120001"},
		// Invalid to commit for a previous period.
		{start: 90_001, opts: nil, blockchainHeight: 100_000, active: true, valid: false,
			err: "invalid NextGenerationPeriodStart: expected 100002, got 90001"},
		{start: 90_001, opts: nil, blockchainHeight: 101_234, active: true, valid: false,
			err: "invalid NextGenerationPeriodStart: expected 110002, got 90001"},
		{start: 90_001, opts: nil, blockchainHeight: 109_999, active: true, valid: false,
			err: "invalid NextGenerationPeriodStart: expected 110002, got 90001"},
	} {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			info := defaultCheckerInfo() // MainNet settings with 10_000 blocks generation period.
			// Increase parent and current timestamps by 1 to activate check on transactions from future.
			info.currentTimestamp++
			info.parentTimestamp++
			to := createCheckerTestObjects(t, info)
			to.stor.activateSponsorship(t)
			to.stor.activateFeature(t, int16(settings.SmallerMinimalGeneratingBalance))

			if test.active {
				to.stor.activateFeature(t, int16(settings.DeterministicFinality))
			}
			info.blockchainHeight = test.blockchainHeight
			// Set generator's balance for the valid tests only, because creation of test.start blocks takes time.
			if test.valid {
				to.stor.setWavesBalance(t, testGlobal.senderInfo.addr, balanceProfile{Balance: 1_100_10000000}, info.blockID)
				to.stor.addBlocks(t, int(test.start))
			}
			tx := createCommitToGenerationWithProofs(t, test.start, test.opts...)
			_, err := to.tc.checkCommitToGenerationWithProofs(tx, info)
			if test.valid {
				assert.NoError(t, err)
			} else {
				assert.EqualError(t, err, test.err)
			}
		})
	}
}

// createCommitToGenerationCheckerObjects prepares the checker for commitments to the period starting at 10_002
// by testGlobal.senderInfo and testGlobal.recipientInfo, with DeterministicFinality and the given features activated
// at the given height.
func createCommitToGenerationCheckerObjects(
	t *testing.T, activationHeight proto.Height, features ...settings.Feature,
) (*checkerTestObjects, *checkerInfo) {
	info := defaultCheckerInfo() // MainNet settings with 10_000 blocks generation period.
	to := createCheckerTestObjects(t, info)
	to.stor.activateSponsorship(t)
	to.stor.activateFeature(t, int16(settings.SmallerMinimalGeneratingBalance))
	to.stor.activateFeature(t, int16(settings.DeterministicFinality))
	for _, f := range features {
		r := &activatedFeaturesRecord{activationHeight: activationHeight}
		require.NoError(t, to.stor.entities.features.activateFeature(int16(f), r, blockID0))
	}
	to.stor.flush(t)
	for _, acc := range []*testWavesAddrData{testGlobal.senderInfo, testGlobal.recipientInfo} {
		to.stor.setWavesBalance(t, acc.addr, balanceProfile{Balance: 1_100_10000000}, info.blockID)
	}
	to.stor.addBlocks(t, 10_002)
	return to, info
}

// TestCheckCommitToGenerationWithProofs_SenderBoundPoP mirrors the "Proof of possession" cases of Scala's
// CommitToGenerationTransactionDiffTest.
func TestCheckCommitToGenerationWithProofs_SenderBoundPoP(t *testing.T) {
	const start = 10_002
	sender := testGlobal.senderInfo
	other := testGlobal.recipientInfo // Another account resubmits the sender's BLS key and proof as its own.
	for _, test := range []struct {
		name     string
		features []settings.Feature
		bound    bool // Whether the Finality Improvements rules are on.
	}{
		{name: "DeterministicFinality alone", features: nil, bound: false},
		{name: "ProvenInference", features: []settings.Feature{settings.ProvenInference}, bound: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			to, info := createCommitToGenerationCheckerObjects(t, 1, test.features...)
			info.blockchainHeight = 1_234
			check := func(t *testing.T, tx *proto.CommitToGenerationWithProofs, valid bool) {
				_, err := to.tc.checkCommitToGenerationWithProofs(tx, info)
				if valid {
					assert.NoError(t, err)
				} else {
					assert.EqualError(t, err, "invalid commitment signature")
				}
			}
			t.Run("unbound", func(t *testing.T) {
				check(t, createCommitToGenerationWithProofsBy(t, sender, start, nil), !test.bound)
			})
			t.Run("bound", func(t *testing.T) {
				check(t, createCommitToGenerationWithProofsBy(t, sender, start, &sender.pk), test.bound)
			})
			t.Run("copied unbound", func(t *testing.T) {
				// An unbound proof is the same for any sender, so it can be copied before the rules.
				check(t, createCommitToGenerationWithProofsBy(t, other, start, nil), !test.bound)
			})
			t.Run("copied bound", func(t *testing.T) {
				check(t, createCommitToGenerationWithProofsBy(t, other, start, &sender.pk), false)
			})
		})
	}
}

func TestCheckCommitToGenerationWithProofs_SenderBoundPoPAtActivationHeight(t *testing.T) {
	const (
		start            = 10_002
		activationHeight = 5_000
	)
	sender := testGlobal.senderInfo
	to, info := createCommitToGenerationCheckerObjects(t, activationHeight, settings.ProvenInference)
	unbound := createCommitToGenerationWithProofsBy(t, sender, start, nil)
	bound := createCommitToGenerationWithProofsBy(t, sender, start, &sender.pk)

	info.blockchainHeight = activationHeight - 2 // The transaction is in the block at activationHeight - 1.
	_, err := to.tc.checkCommitToGenerationWithProofs(unbound, info)
	assert.NoError(t, err)
	_, err = to.tc.checkCommitToGenerationWithProofs(bound, info)
	assert.EqualError(t, err, "invalid commitment signature")

	info.blockchainHeight = activationHeight - 1 // The transaction is in the block at activationHeight.
	_, err = to.tc.checkCommitToGenerationWithProofs(unbound, info)
	assert.EqualError(t, err, "invalid commitment signature")
	_, err = to.tc.checkCommitToGenerationWithProofs(bound, info)
	assert.NoError(t, err)
}

func TestCheckCommitToGenerationWithProofs_InvalidCommitmentSignature(t *testing.T) {
	const start = 10_002
	sender := testGlobal.senderInfo
	otherBLSSK, err := bls.GenerateSecretKey([]byte("OTHER_ENDORSER"))
	require.NoError(t, err)
	otherBLSPK, err := otherBLSSK.PublicKey()
	require.NoError(t, err)
	brokenBLSPK := testGlobal.endorserPK
	brokenBLSPK[0] = 0xFF
	withEndorser := func(pk bls.PublicKey) txOption[*proto.CommitToGenerationWithProofs] {
		return func(tx *proto.CommitToGenerationWithProofs) *proto.CommitToGenerationWithProofs {
			tx.EndorserPublicKey = pk
			return tx
		}
	}
	for _, test := range []struct {
		name string
		tx   *proto.CommitToGenerationWithProofs
		err  string
	}{
		{name: "proof for another period",
			tx: createCommitToGenerationWithProofsBy(t, sender, start, nil,
				func(tx *proto.CommitToGenerationWithProofs) *proto.CommitToGenerationWithProofs {
					_, tx.CommitmentSignature, err = bls.ProvePoP(testGlobal.endorserSK, testGlobal.endorserPK,
						start+10_000, nil)
					require.NoError(t, err)
					return tx
				}),
			err: "invalid commitment signature"},
		{name: "proof by another BLS key",
			tx:  createCommitToGenerationWithProofsBy(t, sender, start, nil, withEndorser(otherBLSPK)),
			err: "invalid commitment signature"},
		{name: "invalid endorser public key",
			tx: createCommitToGenerationWithProofsBy(t, sender, start, nil, withEndorser(brokenBLSPK)),
			err: "invalid endorser public key: failed to verify PoP, invalid public key: " +
				"failed to get CIRCL public key: incorrect encoding"},
	} {
		t.Run(test.name, func(t *testing.T) {
			to, info := createCommitToGenerationCheckerObjects(t, 1)
			info.blockchainHeight = 1_234
			_, cErr := to.tc.checkCommitToGenerationWithProofs(test.tx, info)
			assert.EqualError(t, cErr, test.err)
		})
	}
}

func TestCheckCommitToGenerationWithProofs_SecondCommitmentAttempt(t *testing.T) {
	info := defaultCheckerInfo() // MainNet settings with 10_000 blocks generation period.
	to := createCheckerTestObjects(t, info)
	to.stor.activateSponsorship(t)
	to.stor.activateFeature(t, int16(settings.DeterministicFinality))
	to.stor.setWavesBalance(t, testGlobal.senderInfo.addr, balanceProfile{Balance: 10_100_10000000}, info.blockID)
	to.stor.addBlocks(t, 10_000)
	info.blockchainHeight = 10_000

	tx1 := createCommitToGenerationWithProofs(t, 10_002)
	_, err := to.tc.checkCommitToGenerationWithProofs(tx1, info)
	assert.NoError(t, err)

	err = to.stor.entities.commitments.store(tx1.GenerationPeriodStart, tx1.SenderPK, tx1.EndorserPublicKey, *tx1.ID,
		info.blockID)
	require.NoError(t, err)

	tx2 := createCommitToGenerationWithProofs(t, 10_002,
		withTimestamp[*proto.CommitToGenerationWithProofs](tx1.Timestamp+1))
	_, err = to.tc.checkCommitToGenerationWithProofs(tx2, info)
	assert.EqualError(t, err,
		"generator \"3P3p1SmQq78f1wf8mzUBr5BYWfxcwQJ4Fcz\" has already committed to the next period 10002")
}

func TestCheckCommitToGenerationWithProofs_InsufficientGenerationBalance(t *testing.T) {
	for i, test := range []struct {
		balance uint64
		fee     uint64
		err     string
	}{
		{
			balance: 100_00000000, fee: 10000000,
			err: "failed to calculate balance after transaction application: sub: integer overflow/underflow",
		},
		{
			balance: 101_00000000, fee: 1_00000000,
			err: "insufficient generating balance on account \"3P3p1SmQq78f1wf8mzUBr5BYWfxcwQJ4Fcz\": " +
				"have 0, need at least 100000000000",
		},
		{
			balance: 500_00000000, fee: 10000000,
			err: "insufficient generating balance on account \"3P3p1SmQq78f1wf8mzUBr5BYWfxcwQJ4Fcz\": " +
				"have 39990000000, need at least 100000000000",
		},
		{
			balance: 1100_00000000, fee: 10000000,
			err: "insufficient generating balance on account \"3P3p1SmQq78f1wf8mzUBr5BYWfxcwQJ4Fcz\": " +
				"have 99990000000, need at least 100000000000",
		},
		{
			balance: 1100_00000000, fee: math.MaxInt64,
			err: "failed to calculate future spends: add: integer overflow/underflow",
		},
	} {
		t.Run(fmt.Sprintf("case %d", i+1), func(t *testing.T) {
			info := defaultCheckerInfo() // MainNet settings with 10_000 blocks generation period.
			to := createCheckerTestObjects(t, info)
			to.stor.activateSponsorship(t)
			to.stor.activateFeature(t, int16(settings.DeterministicFinality))
			to.stor.activateFeature(t, int16(settings.SmallerMinimalGeneratingBalance))
			to.stor.setWavesBalance(t, testGlobal.senderInfo.addr, balanceProfile{Balance: test.balance}, info.blockID)
			to.stor.addBlocks(t, 10_000)
			info.blockchainHeight = 10_000
			tx1 := createCommitToGenerationWithProofs(t, 10_002, withFee(test.fee))
			_, err := to.tc.checkCommitToGenerationWithProofs(tx1, info)
			assert.EqualError(t, err, test.err)
		})
	}
}

// TestCheckCommitToGenerationWithProofs_BalanceChangedInWindow checks that the deposit and the fee are subtracted only
// from the current effective balance, while the minimal balance in the generating balance window is taken as is.
// The minimal generating balance is 1000 WAVES, the deposit is 100 WAVES and the fee is 0.1 WAVES.
func TestCheckCommitToGenerationWithProofs_BalanceChangedInWindow(t *testing.T) {
	const waves = 1_00000000
	for i, test := range []struct {
		window balanceProfile // Balance at the beginning of the generating balance window.
		now    balanceProfile // Balance set in the last block, the current balance.
		err    string
	}{
		{ // Balance in the window is less than the minimum, the current balance is enough.
			window: balanceProfile{Balance: 900 * waves}, now: balanceProfile{Balance: 5000 * waves},
			err: "insufficient generating balance on account \"3P3p1SmQq78f1wf8mzUBr5BYWfxcwQJ4Fcz\": " +
				"have 90000000000, need at least 100000000000",
		},
		{ // Steady balance, not enough to pay the deposit and the fee.
			window: balanceProfile{Balance: 1050 * waves}, now: balanceProfile{Balance: 1050 * waves},
			err: "insufficient generating balance on account \"3P3p1SmQq78f1wf8mzUBr5BYWfxcwQJ4Fcz\": " +
				"have 94990000000, need at least 100000000000",
		},
		{ // Balance in the window is enough, the current balance pays the deposit and the fee.
			window: balanceProfile{Balance: 1050 * waves}, now: balanceProfile{Balance: 5000 * waves},
		},
		{ // Balance in the window is enough to pay the deposit and the fee.
			window: balanceProfile{Balance: 1101 * waves}, now: balanceProfile{Balance: 5000 * waves},
		},
		{ // Steady balance, exactly the minimum is left after the deposit and the fee.
			window: balanceProfile{Balance: 1100_10000000}, now: balanceProfile{Balance: 1100_10000000},
		},
		{ // Current balance is reduced by an earlier deposit.
			window: balanceProfile{Balance: 1050 * waves},
			now:    balanceProfile{Balance: 5000 * waves, Deposit: 3950 * waves},
			err: "insufficient generating balance on account \"3P3p1SmQq78f1wf8mzUBr5BYWfxcwQJ4Fcz\": " +
				"have 94990000000, need at least 100000000000",
		},
		{ // Current balance is increased by a lease.
			window: balanceProfile{Balance: 1050 * waves}, now: balanceProfile{Balance: 1050 * waves, LeaseIn: 3950 * waves},
		},
		{ // Current balance is reduced by a lease.
			window: balanceProfile{Balance: 1050 * waves},
			now:    balanceProfile{Balance: 5000 * waves, LeaseOut: 3950 * waves},
			err: "insufficient generating balance on account \"3P3p1SmQq78f1wf8mzUBr5BYWfxcwQJ4Fcz\": " +
				"have 94990000000, need at least 100000000000",
		},
		{ // Current balance is inconsistent, the lease out exceeds the balance.
			window: balanceProfile{Balance: 1050 * waves},
			now:    balanceProfile{Balance: 5000 * waves, LeaseOut: 5001 * waves},
			err: "failed to get sender's current effective balance: invalid effective balance value: " +
				"conversion issue: -100000000 (int64) is less than 0 (uint64): minimum value for this type exceeded",
		},
	} {
		t.Run(fmt.Sprintf("case %d", i+1), func(t *testing.T) {
			info := defaultCheckerInfo() // MainNet settings with 10_000 blocks generation period.
			to := createCheckerTestObjects(t, info)
			to.stor.activateSponsorship(t)
			to.stor.activateFeature(t, int16(settings.DeterministicFinality))
			to.stor.activateFeature(t, int16(settings.SmallerMinimalGeneratingBalance))
			to.stor.setWavesBalance(t, testGlobal.senderInfo.addr, test.window, info.blockID)
			to.stor.addBlocks(t, 9_999)
			to.stor.addBlockAndDo(t, genRandBlockIDs(t, 1)[0], func(id proto.BlockID) {
				to.stor.setWavesBalance(t, testGlobal.senderInfo.addr, test.now, id)
			})
			info.blockchainHeight = 10_000
			tx := createCommitToGenerationWithProofs(t, 10_002)
			_, err := to.tc.checkCommitToGenerationWithProofs(tx, info)
			if test.err == "" {
				assert.NoError(t, err)
			} else {
				assert.EqualError(t, err, test.err)
			}
		})
	}
}

func TestCheckCommitToGenerationWithProofs_ChallengedAddress(t *testing.T) {
	const waves = 1_00000000
	info := defaultCheckerInfo() // MainNet settings with 10_000 blocks generation period.
	to := createCheckerTestObjects(t, info)
	to.stor.activateSponsorship(t)
	to.stor.activateFeature(t, int16(settings.DeterministicFinality))
	to.stor.activateFeature(t, int16(settings.SmallerMinimalGeneratingBalance))
	to.stor.setWavesBalance(t, testGlobal.senderInfo.addr, balanceProfile{Balance: 5000 * waves}, info.blockID)
	to.stor.addBlocks(t, 9_999)
	to.stor.addBlockAndDo(t, genRandBlockIDs(t, 1)[0], func(id proto.BlockID) {
		to.stor.setWavesBalance(t, testGlobal.senderInfo.addr, balanceProfile{Balance: 10_000 * waves}, id)
		err := to.stor.entities.balances.storeChallenge(testGlobal.recipientInfo.addr.ID(),
			testGlobal.senderInfo.addr.ID(), 10_000, id)
		require.NoError(t, err)
	})
	info.blockchainHeight = 10_000
	tx := createCommitToGenerationWithProofs(t, 10_002)
	_, err := to.tc.checkCommitToGenerationWithProofs(tx, info)
	assert.EqualError(t, err, "insufficient generating balance on account \"3P3p1SmQq78f1wf8mzUBr5BYWfxcwQJ4Fcz\": "+
		"have 0, need at least 100000000000")
}

func TestCheckEthereumOrderSignatureSizeGate(t *testing.T) {
	const ethPrivateKeyHex = "0x9e07ada1b1d3b1e6b5e9bd7b3d0b8a3c1c7ffb7a1b2e2c3d4e5f60718293a4b5"
	sk, err := crypto.ECDSAPrivateKeyFromHexString(ethPrivateKeyHex)
	require.NoError(t, err)
	ethSK := (*proto.EthereumPrivateKey)(sk)
	ethPK := ethSK.EthereumPublicKey()

	matcherPK, err := crypto.NewPublicKeyFromBase58("9BUoYQYq7K38mkk61q8aMH9kD9fKSVL1Fib7FbH6nUkQ")
	require.NoError(t, err)

	ethOrder := proto.NewUnsignedEthereumOrderV4(ethPK, matcherPK,
		proto.NewOptionalAssetWaves(), proto.NewOptionalAssetWaves(), proto.Buy,
		100, 1, 1, 123, 100000, proto.NewOptionalAssetWaves(),
		proto.OrderPriceModeDefault, proto.Attachment{},
	)
	require.NoError(t, ethOrder.EthereumSign(proto.TestNetScheme, ethSK))
	// A properly signed ethereum order carries a signature of the standard length.
	require.Len(t, ethOrder.OrigEip712SignatureBytes(), proto.EthereumSignatureLength)

	wavesOrder := proto.NewUnsignedOrderV4(matcherPK, matcherPK,
		proto.NewOptionalAssetWaves(), proto.NewOptionalAssetWaves(), proto.Buy,
		100, 1, 1, 123, 100000, proto.NewOptionalAssetWaves(),
		proto.OrderPriceModeDefault, proto.Attachment{},
	)

	// The signature size check is enabled by the activation of feature 25 or feature 26, neither of them
	// rejects an order of the standard signature size.
	for _, sigSizeChecked := range []bool{false, true} {
		assert.NoError(t, checkOrderWithFeatures(ethOrder, true, sigSizeChecked))
		assert.NoError(t, checkOrderWithFeatures(wavesOrder, true, sigSizeChecked))
	}
	// An ethereum order is not allowed at all before the metamask feature activation.
	assert.Error(t, checkOrderWithFeatures(ethOrder, false, true))
	assert.NoError(t, checkOrderWithFeatures(wavesOrder, false, true))
}
