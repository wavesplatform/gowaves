package state

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

func proofsOfSizes(sizes ...int) *proto.ProofsV1 {
	p := proto.NewProofs()
	for i, s := range sizes {
		p.Proofs = append(p.Proofs, bytes.Repeat([]byte{byte(i + 1)}, s))
	}
	return p
}

func transferWithProofSizes(t *testing.T, sizes ...int) *proto.TransferWithProofs {
	tx := createTransferWithProofs(t)
	tx.Proofs = proofsOfSizes(sizes...)
	return tx
}

func requireProofTooLarge(t *testing.T, err error, limit, actual int) {
	t.Helper()
	var ptl *proto.ProofTooLargeError
	require.ErrorAs(t, err, &ptl)
	assert.Equal(t, limit, ptl.Max)
	assert.Equal(t, actual, ptl.Actual)
}

func TestCheckTxProofsSize(t *testing.T) {
	t.Run("BeforeRideV10", func(t *testing.T) {
		limit := maxProofSize(false)
		require.Equal(t, proto.LegacyMaxProofSize, limit)
		assert.NoError(t, checkTxProofsSize(transferWithProofSizes(t, 64, 64), limit))
		requireProofTooLarge(t, checkTxProofsSize(transferWithProofSizes(t, 65), limit), 64, 65)
		requireProofTooLarge(t, checkTxProofsSize(transferWithProofSizes(t, 1, 70, 65), limit), 64, 70)
	})
	t.Run("AfterRideV10", func(t *testing.T) {
		limit := maxProofSize(true)
		require.Equal(t, proto.RideV10MaxProofSize, limit)
		assert.NoError(t, checkTxProofsSize(transferWithProofSizes(t, 4627), limit))
		requireProofTooLarge(t, checkTxProofsSize(transferWithProofSizes(t, 4628), limit), 4627, 4628)
	})
	t.Run("TooManyProofs", func(t *testing.T) {
		err := checkTxProofsSize(transferWithProofSizes(t, 1, 1, 1, 1, 1, 1, 1, 1, 1), maxProofSize(true))
		assert.ErrorContains(t, err, "too many proofs (9), only 8 allowed")
	})
}

func TestTransactionProofsCoversAllKinds(t *testing.T) {
	withProofs := []proto.Transaction{
		&proto.IssueWithProofs{},
		&proto.TransferWithProofs{},
		&proto.ReissueWithProofs{},
		&proto.BurnWithProofs{},
		&proto.ExchangeWithProofs{},
		&proto.LeaseWithProofs{},
		&proto.LeaseCancelWithProofs{},
		&proto.CreateAliasWithProofs{},
		&proto.MassTransferWithProofs{},
		&proto.DataWithProofs{},
		&proto.SetScriptWithProofs{},
		&proto.SponsorshipWithProofs{},
		&proto.SetAssetScriptWithProofs{},
		&proto.InvokeScriptWithProofs{},
		&proto.UpdateAssetInfoWithProofs{},
		&proto.InvokeExpressionTransactionWithProofs{},
		&proto.CommitToGenerationWithProofs{},
	}
	for _, tx := range withProofs {
		t.Run(fmt.Sprintf("%T", tx), func(t *testing.T) {
			require.Equal(t, proto.Proof, tx.GetTypeInfo().ProofVersion)
			expected := proofsOfSizes(65)
			setProofs(t, tx, expected)
			p, ok, err := transactionProofs(tx)
			require.NoError(t, err)
			assert.True(t, ok)
			assert.Same(t, expected, p)
			requireProofTooLarge(t, checkTxProofsSize(tx, maxProofSize(false)), 64, 65)
			assert.NoError(t, checkTxProofsSize(tx, maxProofSize(true)))
		})
	}
	withoutProofs := []proto.Transaction{
		createGenesis(),
		createPayment(t),
		createTransferWithSig(t),
		createIssueWithSig(t, 1000),
		&proto.EthereumTransaction{},
	}
	for _, tx := range withoutProofs {
		p, ok, err := transactionProofs(tx)
		require.NoError(t, err, "%T", tx)
		assert.False(t, ok, "%T", tx)
		assert.Nil(t, p, "%T", tx)
		assert.NoError(t, checkTxProofsSize(tx, maxProofSize(false)), "%T", tx)
	}
}

// TestTransactionProofsCoversAllRegisteredTypes checks that every known transaction type and version is handled by
// transactionProofs, so a new transaction type with proofs can't be added without checking its proofs size.
func TestTransactionProofsCoversAllRegisteredTypes(t *testing.T) {
	const (
		maxType    = 64 // Well above the last known transaction type, unknown types are skipped.
		maxVersion = 4
	)
	checked := 0
	for typ := proto.GenesisTransaction; typ <= maxType; typ++ {
		for version := byte(1); version <= maxVersion; version++ {
			tx, err := proto.GuessTransactionType(&proto.TransactionTypeVersion{Type: typ, Version: version})
			if err != nil {
				continue // Unknown type.
			}
			_, _, err = transactionProofs(tx)
			require.NoError(t, err, "type %d version %d (%T)", typ, version, tx)
			checked++
		}
	}
	assert.Positive(t, checked)
}

func setProofs(t *testing.T, tx proto.Transaction, p *proto.ProofsV1) {
	switch tt := tx.(type) {
	case *proto.IssueWithProofs:
		tt.Type, tt.Proofs = proto.IssueTransaction, p
	case *proto.TransferWithProofs:
		tt.Type, tt.Proofs = proto.TransferTransaction, p
	case *proto.ReissueWithProofs:
		tt.Type, tt.Proofs = proto.ReissueTransaction, p
	case *proto.BurnWithProofs:
		tt.Type, tt.Proofs = proto.BurnTransaction, p
	case *proto.ExchangeWithProofs:
		tt.Type, tt.Proofs = proto.ExchangeTransaction, p
	case *proto.LeaseWithProofs:
		tt.Type, tt.Proofs = proto.LeaseTransaction, p
	case *proto.LeaseCancelWithProofs:
		tt.Type, tt.Proofs = proto.LeaseCancelTransaction, p
	case *proto.CreateAliasWithProofs:
		tt.Type, tt.Proofs = proto.CreateAliasTransaction, p
	case *proto.MassTransferWithProofs:
		tt.Type, tt.Proofs = proto.MassTransferTransaction, p
	case *proto.DataWithProofs:
		tt.Type, tt.Proofs = proto.DataTransaction, p
	case *proto.SetScriptWithProofs:
		tt.Type, tt.Proofs = proto.SetScriptTransaction, p
	case *proto.SponsorshipWithProofs:
		tt.Type, tt.Proofs = proto.SponsorshipTransaction, p
	case *proto.SetAssetScriptWithProofs:
		tt.Type, tt.Proofs = proto.SetAssetScriptTransaction, p
	case *proto.InvokeScriptWithProofs:
		tt.Type, tt.Proofs = proto.InvokeScriptTransaction, p
	case *proto.UpdateAssetInfoWithProofs:
		tt.Type, tt.Proofs = proto.UpdateAssetInfoTransaction, p
	case *proto.InvokeExpressionTransactionWithProofs:
		tt.Type, tt.Proofs = proto.InvokeExpressionTransaction, p
	case *proto.CommitToGenerationWithProofs:
		tt.Type, tt.Proofs = proto.CommitToGenerationTransaction, p
	default:
		require.FailNowf(t, "unexpected transaction type", "%T", tx)
	}
}

// activateRideV10 activates Ride V10, which is a part of feature Proven Inference, in the state of the test objects.
func (to *invokeApplierTestObjects) activateRideV10(t *testing.T) {
	to.activateFeature(t, int16(settings.ProvenInference))
}

func TestAppendTxProofsSize(t *testing.T) {
	appendTx := func(to *invokeApplierTestObjects, tx proto.Transaction, utx bool) error {
		params := defaultAppendTxParams()
		params.validatingUtx = utx
		if !utx {
			params.chans = launchVerifier(t.Context(), 1, proto.MainNetScheme)
			// Signature verification errors of the accepted proofs are not the subject of the test.
			defer func() { _ = params.chans.closeAndWait() }()
		}
		cleanup := to.state.appender.txHandler.sa.SetApplierInfo(
			newBlockSnapshotsApplierInfo(params.checkerInfo, proto.MainNetScheme))
		defer cleanup()
		_, err := to.state.appender.appendTx(tx, params)
		return err
	}
	for _, utx := range []bool{false, true} {
		t.Run(fmt.Sprintf("BeforeRideV10/UTX=%t", utx), func(t *testing.T) {
			to := createInvokeApplierTestObjects(t)
			requireProofTooLarge(t, appendTx(to, transferWithProofSizes(t, 65), utx), 64, 65)
		})
		t.Run(fmt.Sprintf("AfterRideV10/UTX=%t", utx), func(t *testing.T) {
			to := createInvokeApplierTestObjects(t)
			to.activateRideV10(t)
			requireProofTooLarge(t, appendTx(to, transferWithProofSizes(t, 4628), utx), 4627, 4628)
			// The proof size is accepted, the transaction fails on the next checks.
			err := appendTx(to, transferWithProofSizes(t, 4627), utx)
			var ptl *proto.ProofTooLargeError
			assert.NotErrorAs(t, err, &ptl)
			if utx { // Signatures are checked synchronously in UTX.
				assert.ErrorContains(t, err, "signature verification failed")
			} else { // The transaction is executed, the signature is verified in background.
				assert.ErrorContains(t, err, "unknown asset")
			}
		})
	}
}

// TestAppendBlockProofsSize mirrors Scala BlockDifferTest "rejects long proofs before Ride V10 when applying
// snapshots": the proofs are checked before the transactions are executed or their snapshots are applied.
func TestAppendBlockProofsSize(t *testing.T) {
	appendBlock := func(to *invokeApplierTestObjects, snapshot *proto.BlockSnapshot, proofSize int) error {
		return to.state.appender.appendBlock(&appendBlockParams{
			transactions:     []proto.Transaction{createTransferWithProofs(t), transferWithProofSizes(t, proofSize)},
			block:            defaultBlock(),
			blockchainHeight: 2,
			optionalSnapshot: snapshot,
		})
	}
	for _, snapshot := range []*proto.BlockSnapshot{{}, nil} {
		name := fmt.Sprintf("WithSnapshot=%t", snapshot != nil)
		t.Run("BeforeRideV10/"+name, func(t *testing.T) {
			to := createInvokeApplierTestObjects(t)
			err := appendBlock(to, snapshot, 65)
			requireProofTooLarge(t, err, 64, 65)
			assert.ErrorContains(t, err, "transaction #2")
		})
		t.Run("AfterRideV10/"+name, func(t *testing.T) {
			to := createInvokeApplierTestObjects(t)
			to.activateRideV10(t)
			requireProofTooLarge(t, appendBlock(to, snapshot, 4628), 4627, 4628)
			// The proofs size is accepted, appending fails on the next step, which is not set up by the test.
			err := appendBlock(to, snapshot, 4627)
			var ptl *proto.ProofTooLargeError
			assert.NotErrorAs(t, err, &ptl)
			assert.ErrorContains(t, err, "failed to get current block info")
		})
	}
}

func TestCheckTxsProofsSizeAtRideV10(t *testing.T) {
	to := createInvokeApplierTestObjects(t)
	a := to.state.appender
	txs := []proto.Transaction{createTransferWithProofs(t), transferWithProofSizes(t, 4627)}
	requireProofTooLarge(t, a.checkTxsProofsSize(txs...), 64, 4627)
	to.activateFeature(t, int16(settings.DeterministicFinality)) // Feature 25 alone does not change the limit.
	requireProofTooLarge(t, a.checkTxsProofsSize(txs...), 64, 4627)
	to.activateRideV10(t)
	assert.NoError(t, a.checkTxsProofsSize(txs...))
	requireProofTooLarge(t, a.checkTxsProofsSize(transferWithProofSizes(t, 4628)), 4627, 4628)
}
