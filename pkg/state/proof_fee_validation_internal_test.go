package state

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

// eightProofsOfSize returns the sizes of the maximal number of proofs of the given size.
func eightProofsOfSize(size int) []int {
	sizes := make([]int, proto.MaxProofsCount)
	for i := range sizes {
		sizes[i] = size
	}
	return sizes
}

func wavesFeeValidationParams(stor *testStorageObjects, rideV10Activated bool) *feeValidationParams {
	return &feeValidationParams{
		stor:             stor.entities,
		settings:         settings.MustMainNetSettings(),
		txAssets:         &txAssets{feeAsset: proto.NewOptionalAssetWaves()},
		rideV10Activated: rideV10Activated,
	}
}

func TestProofFeeInUnits(t *testing.T) {
	for _, test := range []struct {
		name      string
		rideV10   bool
		sizes     []int
		feeInUnit uint64
	}{
		{name: "BeforeRideV10", rideV10: false, sizes: []int{4627}, feeInUnit: 0},
		{name: "BeforeRideV10/MaxSize", rideV10: false, sizes: eightProofsOfSize(4627), feeInUnit: 0},
		{name: "NoProofs", rideV10: true, sizes: nil, feeInUnit: 0},
		{name: "LegacyProofs", rideV10: true, sizes: eightProofsOfSize(64), feeInUnit: 0},
		{name: "513", rideV10: true, sizes: []int{513}, feeInUnit: 0},
		{name: "1024", rideV10: true, sizes: []int{1024}, feeInUnit: 0},
		{name: "1025", rideV10: true, sizes: []int{1025}, feeInUnit: 1},
		{name: "2x1025", rideV10: true, sizes: []int{1025, 1025}, feeInUnit: 2},
		{name: "MLDSA44", rideV10: true, sizes: []int{2420}, feeInUnit: 2},
		{name: "MLDSA87", rideV10: true, sizes: []int{4627}, feeInUnit: 4},
		{name: "8xMLDSA87", rideV10: true, sizes: eightProofsOfSize(4627), feeInUnit: 36},
	} {
		t.Run(test.name, func(t *testing.T) {
			fee, err := proofFeeInUnits(transferWithProofSizes(t, test.sizes...), test.rideV10)
			require.NoError(t, err)
			assert.Equal(t, test.feeInUnit, fee)
		})
	}
	t.Run("NilProofs", func(t *testing.T) {
		tx := createTransferWithProofs(t)
		tx.Proofs = nil
		fee, err := proofFeeInUnits(tx, true)
		require.NoError(t, err)
		assert.Zero(t, fee)
	})
	t.Run("WithoutProofs", func(t *testing.T) {
		for _, tx := range []proto.Transaction{
			createTransferWithSig(t), &proto.Genesis{}, &proto.Payment{}, &proto.EthereumTransaction{},
		} {
			fee, err := proofFeeInUnits(tx, true)
			require.NoError(t, err, "%T", tx)
			assert.Zero(t, fee, "%T", tx)
		}
	})
}

// TestMinFeeWithLongProofs mirrors Scala TransactionFeeSpec "charges proof payload size like data after Ride V10
// activation".
func TestMinFeeWithLongProofs(t *testing.T) {
	stor := createStorageObjects(t, true)
	minFee := func(t *testing.T, tx proto.Transaction, rideV10 bool) uint64 {
		cost, err := minFeeInWaves(tx, wavesFeeValidationParams(stor, rideV10))
		require.NoError(t, err)
		return cost.total
	}
	transfers := []proto.MassTransferEntry{
		{Recipient: proto.NewRecipientFromAddress(testGlobal.recipientInfo.addr), Amount: 1},
	}

	t.Run("AfterRideV10", func(t *testing.T) {
		assert.EqualValues(t, 2*FeeUnit, minFee(t, transferWithProofSizes(t, 1025), true))

		massTransfer := createMassTransferWithProofs(t, transfers)
		baseFee := minFee(t, massTransfer, true)
		assert.EqualValues(t, 2*FeeUnit, baseFee)
		massTransfer.Proofs = proofsOfSizes(1025)
		assert.Equal(t, baseFee+FeeUnit, minFee(t, massTransfer, true))
	})
	t.Run("AtMost512ProofBytes", func(t *testing.T) {
		assert.EqualValues(t, FeeUnit, minFee(t, transferWithProofSizes(t, 512), true))
		assert.EqualValues(t, FeeUnit, minFee(t, transferWithProofSizes(t, eightProofsOfSize(64)...), true))
	})
	t.Run("BeforeRideV10", func(t *testing.T) {
		assert.EqualValues(t, FeeUnit, minFee(t, transferWithProofSizes(t, 1025), false))
		massTransfer := createMassTransferWithProofs(t, transfers)
		massTransfer.Proofs = proofsOfSizes(1025)
		assert.EqualValues(t, 2*FeeUnit, minFee(t, massTransfer, false))
	})
}

// TestProofFeeForReducedFees checks the surcharge for the transactions whose type fee is reduced: NFT issue, reissue
// and sponsorship.
func TestProofFeeForReducedFees(t *testing.T) {
	stor := createStorageObjects(t, true)
	stor.activateFeature(t, int16(settings.ReducedNFTFee))
	stor.activateFeature(t, int16(settings.BlockV5))

	nft := createNFTIssueWithProofs(t)
	reissue := createReissueWithProofs(t, 1)
	sponsorship := createSponsorshipWithProofs(t, 1)
	nft.Proofs, reissue.Proofs, sponsorship.Proofs = proofsOfSizes(1025), proofsOfSizes(1025), proofsOfSizes(1025)

	for _, test := range []struct {
		tx  proto.Transaction
		set func(fee uint64)
	}{
		{tx: nft, set: func(fee uint64) { nft.Fee = fee }},
		{tx: reissue, set: func(fee uint64) { reissue.Fee = fee }},
		{tx: sponsorship, set: func(fee uint64) { sponsorship.Fee = fee }},
	} {
		t.Run(test.tx.GetTypeInfo().Type.String(), func(t *testing.T) {
			before := wavesFeeValidationParams(stor, false)
			after := wavesFeeValidationParams(stor, true)

			units, err := minFeeInUnits(before, test.tx)
			require.NoError(t, err)
			assert.EqualValues(t, 1, units)
			units, err = minFeeInUnits(after, test.tx)
			require.NoError(t, err)
			assert.EqualValues(t, 2, units)

			test.set(FeeUnit)
			require.NoError(t, checkMinFeeWaves(test.tx, before))
			require.Error(t, checkMinFeeWaves(test.tx, after))
			test.set(2 * FeeUnit)
			require.NoError(t, checkMinFeeWaves(test.tx, after))
		})
	}
}

func TestProofFeeInSponsoredAsset(t *testing.T) {
	to := createSponsoredAssets(t, true)

	tx := transferWithProofSizes(t, 1025)
	require.True(t, tx.FeeAsset.Present)
	to.stor.addBlock(t, blockID0)
	const assetCost = 4 // Amount of the sponsored asset equal to FeeUnit.
	require.NoError(t, to.sponsoredAssets.sponsorAsset(tx.FeeAsset.ID, assetCost, blockID0))
	to.stor.flush(t)

	before := wavesFeeValidationParams(to.stor, false)
	after := wavesFeeValidationParams(to.stor, true)

	tx.Fee = assetCost
	require.NoError(t, checkMinFeeAsset(tx, tx.FeeAsset.ID, before))
	require.Error(t, checkMinFeeAsset(tx, tx.FeeAsset.ID, after))
	tx.Fee = 2*assetCost - 1
	require.Error(t, checkMinFeeAsset(tx, tx.FeeAsset.ID, after))
	tx.Fee = 2 * assetCost
	require.NoError(t, checkMinFeeAsset(tx, tx.FeeAsset.ID, after))
}

// TestCheckFeeWithLongProofs checks that the transaction checker takes Ride V10 activation from the state.
func TestCheckFeeWithLongProofs(t *testing.T) {
	info := defaultCheckerInfo()
	to := createCheckerTestObjects(t, info)
	to.stor.activateSponsorship(t)

	tx := transferWithProofSizes(t, 1025)
	tx.FeeAsset = proto.NewOptionalAssetWaves()
	tx.Fee = FeeUnit
	assets := &txAssets{feeAsset: tx.FeeAsset}

	require.NoError(t, to.tc.checkFee(tx, assets, info))
	to.stor.activateFeature(t, int16(settings.DeterministicFinality)) // Feature 25 alone does not add the fee.
	require.NoError(t, to.tc.checkFee(tx, assets, info))
	to.stor.activateFeature(t, int16(settings.ProvenInference))
	require.Error(t, to.tc.checkFee(tx, assets, info))
	tx.Fee = 2 * FeeUnit
	require.NoError(t, to.tc.checkFee(tx, assets, info))
}

// TestInvokeFullFeeWithoutProofFee pins that the minimal fee of an invoke, checked after its execution, does not
// include the proof surcharge, as Scala InvokeDiffsCommon computes it from the fee constants only. The surcharge is
// charged by the common fee check of the transaction.
func TestInvokeFullFeeWithoutProofFee(t *testing.T) {
	to := createInvokeApplierTestObjects(t)
	to.activateFeature(t, int16(settings.FeeSponsorship))
	to.activateRideV10(t)

	fc := proto.NewFunctionCall("f", proto.Arguments{})
	tx := createInvokeScriptWithProofs(t, proto.ScriptPayments{}, fc, proto.NewOptionalAssetWaves(), 5*FeeUnit)
	tx.Proofs = proofsOfSizes(4627)

	ia := to.state.appender.ia
	assert.NoError(t, ia.checkFullFee(tx, 0, 0))
	tx.Fee = 5*FeeUnit - 1
	assert.Error(t, ia.checkFullFee(tx, 0, 0))

	// The common fee check charges the proofs: 5 units for the invoke and 4 units for 4627 bytes of proofs.
	params := &feeValidationParams{
		stor:             to.state.stor,
		settings:         to.state.settings,
		txAssets:         &txAssets{feeAsset: proto.NewOptionalAssetWaves(), smartAssets: []crypto.Digest{}},
		rideV10Activated: true,
	}
	units, err := minFeeInUnits(params, tx)
	require.NoError(t, err)
	assert.EqualValues(t, 9, units)
}
