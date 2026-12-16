package state

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

// The tests in this file mirror the "proof size" block of Scala TransactionFeeSpec that runs against a blockchain.
// Scala CommonValidation.validateProofSize corresponds to txAppender.checkTxsProofsSize, and FeeValidation.getMinFee
// corresponds to minFeeInWaves with the parameters built from the state, as transactionChecker.checkFee does.
// The JSON and binary assertions of the block are mirrored in pkg/proto.

// stateMinFee returns the minimal fee in Waves for the transaction with Ride V10 activation taken from the state.
func stateMinFee(t *testing.T, to *invokeApplierTestObjects, tx proto.Transaction) uint64 {
	t.Helper()
	rideV10Activated, err := to.state.stor.features.newestIsActivated(int16(settings.ProvenInference))
	require.NoError(t, err)
	params := &feeValidationParams{
		stor:             to.state.stor,
		settings:         to.state.settings,
		txAssets:         &txAssets{feeAsset: proto.NewOptionalAssetWaves()},
		rideV10Activated: rideV10Activated,
	}
	cost, err := minFeeInWaves(tx, params)
	require.NoError(t, err)
	return cost.total
}

// TestProofSizeRemainsLimitedBeforeRideV10 mirrors "remains limited before Ride V10 activation".
func TestProofSizeRemainsLimitedBeforeRideV10(t *testing.T) {
	to := createInvokeApplierTestObjects(t)
	tx := transferWithProofSizes(t, 65)
	requireProofTooLarge(t, to.state.appender.checkTxsProofsSize(tx), proto.LegacyMaxProofSize, 65)
}

// TestProofSizeChargedLikeDataAfterRideV10 mirrors "charges proof payload size like data after Ride V10 activation".
func TestProofSizeChargedLikeDataAfterRideV10(t *testing.T) {
	to := createInvokeApplierTestObjects(t)
	to.activateRideV10(t)
	tx := transferWithProofSizes(t, 1025)
	assert.NoError(t, to.state.appender.checkTxsProofsSize(tx))
	assert.EqualValues(t, 2*FeeUnit, stateMinFee(t, to, tx))

	massTransfer := createMassTransferWithProofs(t, []proto.MassTransferEntry{
		{Recipient: proto.NewRecipientFromAddress(testGlobal.recipientInfo.addr), Amount: 1},
	})
	baseFee := stateMinFee(t, to, massTransfer)
	massTransfer.Proofs = tx.Proofs
	assert.Equal(t, baseFee+FeeUnit, stateMinFee(t, to, massTransfer))
}

// TestProofSizeLimitedToLargestMLDSASignatureAfterRideV10 mirrors "limits each proof to the largest ML-DSA signature
// after Ride V10 activation".
func TestProofSizeLimitedToLargestMLDSASignatureAfterRideV10(t *testing.T) {
	to := createInvokeApplierTestObjects(t)
	to.activateRideV10(t)
	allowed := transferWithProofSizes(t, proto.RideV10MaxProofSize)
	oversized := transferWithProofSizes(t, proto.RideV10MaxProofSize+1)
	assert.NoError(t, to.state.appender.checkTxsProofsSize(allowed))
	requireProofTooLarge(t, to.state.appender.checkTxsProofsSize(oversized),
		proto.RideV10MaxProofSize, proto.RideV10MaxProofSize+1)
}
