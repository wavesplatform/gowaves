package state

import (
	"fmt"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

// maxProofSize returns the maximal size of a single transaction proof, which depends on Ride V10 activation.
func maxProofSize(rideV10Activated bool) int {
	if rideV10Activated {
		return proto.RideV10MaxProofSize
	}
	return proto.LegacyMaxProofSize
}

// transactionProofs returns the proofs of a transaction that carries them.
// Transactions without proofs (genesis, payment, legacy transactions with a signature and Ethereum transactions)
// have a fixed-size signature, false is returned for them.
func transactionProofs(tx proto.Transaction) (*proto.ProofsV1, bool, error) {
	switch t := tx.(type) {
	case *proto.IssueWithProofs:
		return t.Proofs, true, nil
	case *proto.TransferWithProofs:
		return t.Proofs, true, nil
	case *proto.ReissueWithProofs:
		return t.Proofs, true, nil
	case *proto.BurnWithProofs:
		return t.Proofs, true, nil
	case *proto.ExchangeWithProofs:
		return t.Proofs, true, nil
	case *proto.LeaseWithProofs:
		return t.Proofs, true, nil
	case *proto.LeaseCancelWithProofs:
		return t.Proofs, true, nil
	case *proto.CreateAliasWithProofs:
		return t.Proofs, true, nil
	case *proto.MassTransferWithProofs:
		return t.Proofs, true, nil
	case *proto.DataWithProofs:
		return t.Proofs, true, nil
	case *proto.SetScriptWithProofs:
		return t.Proofs, true, nil
	case *proto.SponsorshipWithProofs:
		return t.Proofs, true, nil
	case *proto.SetAssetScriptWithProofs:
		return t.Proofs, true, nil
	case *proto.InvokeScriptWithProofs:
		return t.Proofs, true, nil
	case *proto.UpdateAssetInfoWithProofs:
		return t.Proofs, true, nil
	case *proto.InvokeExpressionTransactionWithProofs:
		return t.Proofs, true, nil
	case *proto.CommitToGenerationWithProofs:
		return t.Proofs, true, nil
	case *proto.EthereumTransaction:
		return nil, false, nil
	default:
		if tx.GetTypeInfo().ProofVersion == proto.Signature {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("unexpected transaction type %T with proofs", tx)
	}
}

// checkTxProofsSize checks that the transaction has no more than 8 proofs and every proof is not larger than
// maxSize bytes. It mirrors Scala CommonValidation.validateProofSize.
func checkTxProofsSize(tx proto.Transaction, maxSize int) error {
	proofs, ok, err := transactionProofs(tx)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if err = proofs.ValidSize(maxSize); err != nil {
		return fmt.Errorf("invalid transaction proofs: %w", err)
	}
	return nil
}

// checkTxsProofsSize checks proofs of the transactions against the limit in effect at the height of the block,
// which is being applied. The limit is 64 bytes before Ride V10 activation and 4627 bytes after it.
func (a *txAppender) checkTxsProofsSize(txs ...proto.Transaction) error {
	rideV10Activated, err := a.stor.features.newestIsActivated(int16(settings.ProvenInference))
	if err != nil {
		return fmt.Errorf("failed to check 'ProvenInference' is activated: %w", err)
	}
	limit := maxProofSize(rideV10Activated)
	for i, tx := range txs {
		if cErr := checkTxProofsSize(tx, limit); cErr != nil {
			return fmt.Errorf("transaction #%d: %w", i+1, cErr)
		}
	}
	return nil
}
