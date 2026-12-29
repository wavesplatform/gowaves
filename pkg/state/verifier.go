package state

import (
	"context"
	"fmt"

	"github.com/mr-tron/base58"
	"github.com/pkg/errors"
	"golang.org/x/sync/errgroup"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/errs"
	"github.com/wavesplatform/gowaves/pkg/proto"
)

type verifyTaskType byte

const (
	verifyBlock verifyTaskType = iota + 1
	verifyTx
)

type verifierChans struct {
	errChan   <-chan error
	tasksChan chan<- *verifyTask
}

func (ch *verifierChans) trySend(task *verifyTask) error {
	select {
	case verifyError, ok := <-ch.errChan:
		if !ok {
			return errors.Errorf("sending task with task type (%d) to finished verifier", task.taskType)
		}
		return verifyError
	case ch.tasksChan <- task:
		return nil
	}
}

func (ch *verifierChans) closeAndWait() error {
	close(ch.tasksChan)
	return <-ch.errChan
}

type verifyTask struct {
	taskType        verifyTaskType
	parentID        proto.BlockID
	block           *proto.Block
	tx              proto.Transaction
	checkTxSig      bool
	checkOrder1     bool
	checkOrder2     bool
	checkVersion    bool
	rideV6Activated bool // Must be set for transactions, weak public keys are denied if it is true.
}

type selfVerifier interface {
	GetSenderPK() crypto.PublicKey
	GetType() proto.TransactionType
	Verify(scheme proto.Scheme, pk crypto.PublicKey) (bool, error)
}

var ( // compile-time interface checks
	_ proto.Exchange = (*proto.ExchangeWithProofs)(nil)
	_ proto.Exchange = (*proto.ExchangeWithSig)(nil)
	_ selfVerifier   = (*proto.ExchangeWithProofs)(nil)
	_ selfVerifier   = (*proto.ExchangeWithSig)(nil)
	_ selfVerifier   = (*proto.TransferWithProofs)(nil)
	_ selfVerifier   = (*proto.IssueWithProofs)(nil)
	_ selfVerifier   = (*proto.ReissueWithProofs)(nil)
	_ selfVerifier   = (*proto.BurnWithProofs)(nil)
	_ selfVerifier   = (*proto.LeaseWithProofs)(nil)
	_ selfVerifier   = (*proto.LeaseCancelWithProofs)(nil)
	_ selfVerifier   = (*proto.CreateAliasWithProofs)(nil)
	_ selfVerifier   = (*proto.SponsorshipWithProofs)(nil)
	_ selfVerifier   = (*proto.MassTransferWithProofs)(nil)
	_ selfVerifier   = (*proto.DataWithProofs)(nil)
	_ selfVerifier   = (*proto.SetScriptWithProofs)(nil)
	_ selfVerifier   = (*proto.SetAssetScriptWithProofs)(nil)
	_ selfVerifier   = (*proto.InvokeScriptWithProofs)(nil)
	_ selfVerifier   = (*proto.InvokeExpressionTransactionWithProofs)(nil)
	_ selfVerifier   = (*proto.UpdateAssetInfoWithProofs)(nil)
	_ selfVerifier   = (*proto.Payment)(nil)
	_ selfVerifier   = (*proto.TransferWithSig)(nil)
	_ selfVerifier   = (*proto.IssueWithSig)(nil)
	_ selfVerifier   = (*proto.ReissueWithSig)(nil)
	_ selfVerifier   = (*proto.BurnWithSig)(nil)
	_ selfVerifier   = (*proto.LeaseWithSig)(nil)
	_ selfVerifier   = (*proto.LeaseCancelWithSig)(nil)
	_ selfVerifier   = (*proto.CreateAliasWithSig)(nil)
	_ selfVerifier   = (*proto.CommitToGenerationWithProofs)(nil)
)

// checkWeakPublicKey denies weak public keys after the activation of Ride V6, because anyone can make a signature
// for them. It must be called wherever a signature of a transaction or of an order is verified. The keys can't be
// denied before the activation, there are transactions with them in the history of MainNet.
func checkWeakPublicKey(pk crypto.PublicKey, rideV6Activated bool) error {
	if rideV6Activated && crypto.IsWeakPublicKey(pk) {
		return errs.NewTxValidationError(fmt.Sprintf("weak public key '%s' is not allowed", pk.String()))
	}
	return nil
}

func verifyTransactionSignature(sv selfVerifier, scheme proto.Scheme, rideV6Activated bool) error {
	if _, isPayment := sv.(*proto.Payment); !isPayment { // Scala node never checks the key of Payment.
		if err := checkWeakPublicKey(sv.GetSenderPK(), rideV6Activated); err != nil {
			return errs.Extend(err, fmt.Sprintf("%s signature verification failed", sv.GetType().String()))
		}
	}
	if ok, err := sv.Verify(scheme, sv.GetSenderPK()); !ok {
		if err != nil {
			return errs.Extend(err, fmt.Sprintf("%s signature verification failed", sv.GetType().String()))
		}
		return errs.NewTxValidationError(fmt.Sprintf("%s signature verification failed", sv.GetType().String()))
	}
	return nil
}

func checkTx(
	tx proto.Transaction, checkTxSig, checkOrder1, checkOrder2, rideV6Activated bool,
	params proto.TransactionValidationParams,
) error {
	if _, err := tx.Validate(params); err != nil {
		return errs.Extend(err, "invalid tx data")
	}
	// Exchange must be handled before the return below. It also has signatures of the senders of the orders, and a script
	// of the matcher replaces only the check of the matcher's signature.
	if exchange, ok := tx.(proto.Exchange); ok {
		return verifyExchangeTransaction(exchange, params.Scheme, checkTxSig, checkOrder1, checkOrder2, rideV6Activated)
	}
	if !checkTxSig { // The only signature is the sender's one, and the script of the sender is run instead of its check.
		return nil
	}
	switch t := tx.(type) {
	case *proto.Genesis:
		return nil
	case *proto.EthereumTransaction:
		if _, err := t.Verify(); err != nil {
			return errs.NewTxValidationError(fmt.Sprintf(
				"EthereumTransaction transaction signature verification failed: %v", err,
			))
		}
	case selfVerifier:
		return verifyTransactionSignature(t, params.Scheme, rideV6Activated)
	default:
		return errors.New("unknown transaction type")
	}
	return nil
}

// verifyExchangeTransaction verifies the signature of the matcher if chTx is true, and the signatures of the first and
// the second orders if chOrd1 and chOrd2 are true. The flags don't depend on each other, each one is false only if
// the account that made the signature has a verifier script.
func verifyExchangeTransaction(
	tx proto.Exchange, sch proto.Scheme, chTx, chOrd1, chOrd2, rideV6Activated bool,
) error {
	if chTx {
		if err := checkWeakPublicKey(tx.GetSenderPK(), rideV6Activated); err != nil {
			return errs.Extend(err, "Exchange transaction signature verification failed")
		}
		if ok, err := tx.Verify(sch, tx.GetSenderPK()); err != nil {
			return errs.Extend(err, "Exchange transaction signature verification failed")
		} else if !ok {
			return errs.NewTxValidationError("Exchange tx signature verification failed")
		}
	}
	if chOrd1 {
		if err := verifyOrderSignature(tx.GetOrder1(), sch, rideV6Activated); err != nil {
			return errs.Extend(err, "first Order signature verification failed")
		}
	}
	if chOrd2 {
		if err := verifyOrderSignature(tx.GetOrder2(), sch, rideV6Activated); err != nil {
			return errs.Extend(err, "second Order signature verification failed")
		}
	}
	return nil
}

func verifyOrderSignature(order proto.Order, scheme proto.Scheme, rideV6Activated bool) error {
	// The sender of an Ethereum order has a public key of another kind, which can't be weak.
	if _, isEthereumOrder := order.(*proto.EthereumOrderV4); !isEthereumOrder {
		pk, err := crypto.NewPublicKeyFromBytes(order.GetSenderPKBytes())
		if err != nil {
			return errors.Wrap(err, "failed to get sender public key of order")
		}
		if wkErr := checkWeakPublicKey(pk, rideV6Activated); wkErr != nil {
			return wkErr
		}
	}
	ok, err := order.Verify(scheme)
	if err != nil {
		return err
	}
	if !ok {
		return errs.NewTxValidationError("invalid signature")
	}
	return nil
}

func handleTask(task *verifyTask, scheme proto.Scheme) error {
	switch task.taskType {
	case verifyBlock:
		// Check parent.
		if task.parentID != task.block.Parent {
			return errors.Errorf("incorrect parent: want: %s, have: %s", task.parentID.String(), task.block.Parent.String())
		}
		// Deny self-challenged blocks.
		if ch, ok := task.block.GetChallengedHeader(); ok {
			if task.block.GeneratorPublicKey == ch.GeneratorPublicKey {
				return errors.Errorf("State: handleTask: block '%s' is self-challenged", task.block.ID.String())
			}
		}
		// Check block signature and transactions root hash if applied.
		validSig, err := task.block.VerifySignature(scheme)
		if err != nil {
			return errors.Wrap(err, "State: handleTask: failed to verify block signature")
		}
		if !validSig {
			return errors.Errorf("State: handleTask: invalid block signature (%s) of block '%s'",
				task.block.BlockSignature.String(), task.block.ID.String())
		}
		validRootHash, err := task.block.VerifyTransactionsRoot(scheme)
		if err != nil {
			return errors.Wrap(err, "State: handleTask: failed to verify transactions root hash")
		}
		if !validRootHash {
			return errors.Errorf("State: handleTask: invalid transaction root hash (%s) of block '%s'",
				task.block.TransactionsRoot.String(), task.block.ID.String())
		}
	case verifyTx:
		params := proto.TransactionValidationParams{Scheme: scheme, CheckVersion: task.checkVersion}
		err := checkTx(task.tx, task.checkTxSig, task.checkOrder1, task.checkOrder2, task.rideV6Activated, params)
		if err != nil {
			txID, txIdErr := task.tx.GetID(scheme)
			if txIdErr != nil {
				return errors.Wrap(txIdErr, "failed to get transaction ID")
			}
			return errors.Wrapf(err, "transaction '%s' verification failed", base58.Encode(txID))
		}
	default:
		return errors.Errorf("unknown verify task type (%d)", task.taskType)
	}
	return nil
}

func verify(ctx context.Context, tasks <-chan *verifyTask, scheme proto.Scheme) error {
	for {
		select {
		case task, ok := <-tasks:
			if !ok {
				return nil
			}
			if err := handleTask(task, scheme); err != nil {
				return err
			}
		case <-ctx.Done():
			return nil
		}
	}
}

func launchVerifier(ctx context.Context, goroutinesNum int, scheme proto.Scheme) *verifierChans {
	if goroutinesNum <= 0 {
		panic("verifier launched with negative or zero goroutines number")
	}
	errgr, ctx := errgroup.WithContext(ctx)
	// run verifier goroutines
	tasksChan := make(chan *verifyTask)
	for range goroutinesNum {
		errgr.Go(func() error {
			return verify(ctx, tasksChan, scheme)
		})
	}
	// run waiter goroutine
	errChan := make(chan error, 1)
	go func(ch chan<- error) {
		if err := errgr.Wait(); err != nil {
			ch <- err
		}
		close(ch)
	}(errChan)
	return &verifierChans{tasksChan: tasksChan, errChan: errChan}
}
