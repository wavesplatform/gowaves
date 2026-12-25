package ride

import (
	"bytes"
	c1 "crypto"
	"crypto/rsa"
	sh256 "crypto/sha256"
	"crypto/x509"
	"fmt"
	"math"
	"math/big"
	"slices"
	"time"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/mr-tron/base58"
	"github.com/pkg/errors"
	"golang.org/x/crypto/blake2b"

	"github.com/wavesplatform/gowaves/pkg/consensus"
	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/dcap"
	"github.com/wavesplatform/gowaves/pkg/keyvalue"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/ast"
	c2 "github.com/wavesplatform/gowaves/pkg/ride/crypto"
	"github.com/wavesplatform/gowaves/pkg/util/common"
)

const (
	invocationsLimit = 100
	maxInputsSize    = 16 * 32
)

func containsAddress(addr proto.WavesAddress, list []proto.WavesAddress) bool {
	return slices.Contains(list, addr)
}

func extractOptionalAsset(v rideType) (proto.OptionalAsset, error) {
	switch tv := v.(type) {
	case rideByteVector:
		asset, err := proto.NewOptionalAssetFromBytes(tv)
		if err != nil {
			return proto.OptionalAsset{}, err
		}
		return *asset, nil
	case rideUnit:
		return proto.NewOptionalAssetWaves(), nil
	default:
		return proto.OptionalAsset{}, errors.Errorf("unexpected type '%s'", v.instanceOf())
	}
}

func convertAttachedPayments(payments rideList) (proto.ScriptPayments, error) {
	res := make([]proto.ScriptPayment, len(payments))
	for i, value := range payments {
		if value.instanceOf() != attachedPaymentTypeName {
			return nil, RuntimeError.Errorf("payments list has an unexpected element %d of type '%s'",
				i, value.instanceOf())
		}
		amount, err := value.get(amountField)
		if err != nil {
			return nil, RuntimeError.Wrap(err, "attached payment")
		}
		intAmount, ok := amount.(rideInt)
		if !ok {
			return nil, RuntimeError.Errorf("property 'amount' of attached payment %d has an invalid type '%s'",
				i, amount.instanceOf())
		}
		assetID, err := value.get(assetIDField)
		if err != nil {
			return nil, RuntimeError.Wrap(err, "attached payment")
		}
		asset, err := extractOptionalAsset(assetID)
		if err != nil {
			return nil, RuntimeError.Errorf("property 'assetId' of attached payment %d has an invalid type '%s': %v",
				i, assetID.instanceOf(), err)
		}
		res[i] = proto.ScriptPayment{Asset: asset, Amount: uint64(intAmount)}
	}
	return res, nil
}

func extractFunctionName(v rideType) (rideString, error) {
	switch tv := v.(type) {
	case rideUnit:
		return "default", nil
	case rideString:
		if tv == "" {
			return "default", nil
		}
		return tv, nil
	default:
		return "", RuntimeError.Errorf("unexpected type '%s'", v.instanceOf())
	}
}

type invocation interface {
	name() string
	blocklist() bool
}

type nonReentrantInvocation struct{}

func (i *nonReentrantInvocation) name() string {
	return "invoke"
}

func (i *nonReentrantInvocation) blocklist() bool {
	return true
}

type reentrantInvocation struct{}

func (i *reentrantInvocation) name() string {
	return "reentrantInvoke"
}

func (i *reentrantInvocation) blocklist() bool {
	return false
}

const (
	// block height of mainnet tx 'B9Uxg5eXYdgW7i8Wxwg8BTJBVvTbR1avwXdRNKQN9kKd'
	// actually, not all actions should be validated, only balances, but almost all actions touch balances.
	validateActionsAgainstCleanStateSinceMainnetHeight = 5253552
)

func performInvoke(invocation invocation, env environment, args ...rideType) (rideType, error) {
	ws, ok := env.state().(*WrappedState)
	if !ok {
		return nil, EvaluationFailure.Errorf("%s: wrong state", invocation.name())
	}
	ws.incrementInvCount()
	ic := ws.invCount()
	if ic > invocationsLimit {
		return rideUnit{}, RuntimeError.Errorf("%s: too many internal invocations", invocation.name())
	}
	defer ws.setInvocationCount(ic)

	validateActionsAgainstCleanState := env.scheme() == proto.MainNetScheme &&
		env.height() >= validateActionsAgainstCleanStateSinceMainnetHeight
	if validateActionsAgainstCleanState {
		ws.lbc.initNewLayeredWavesBalanceChanges()
		defer ws.lbc.squashLastChanges()
	}

	callerAddress, ok := env.this().(rideAddress)
	if !ok {
		return rideUnit{}, RuntimeError.Errorf("%s: this has an unexpected type '%s'", invocation.name(), env.this().instanceOf())
	}

	if err := checkArgs(args, 4); err != nil {
		return nil, RuntimeError.Wrapf(err, "%s", invocation.name())
	}
	recipient, err := extractRecipient(args[0])
	if err != nil {
		return nil, RuntimeError.Wrapf(err, "%s: failed to extract recipient", invocation.name())
	}
	recipient, err = ensureRecipientAddress(env, recipient)
	if err != nil {
		return nil, RuntimeError.Wrap(err, invocation.name())
	}

	tree, err := env.state().NewestScriptByAccount(recipient)
	if err != nil {
		return nil, EvaluationFailure.Wrap(err, "failed to get script by recipient")
	}
	if tree.LibVersion < ast.LibV5 {
		return nil, RuntimeError.Errorf(
			"DApp %s invoked DApp %s that uses RIDE %d, but dApp-to-dApp invocation requires version 5 or higher",
			proto.WavesAddress(callerAddress),
			recipient.Address(),
			tree.LibVersion,
		)
	}

	oldLibVersion, err := env.libVersion()
	if err != nil {
		return rideUnit{}, RuntimeError.Wrap(err, invocation.name())
	}
	env.setLibVersion(tree.LibVersion)
	defer func() {
		env.setLibVersion(oldLibVersion)
	}()

	fn, err := extractFunctionName(args[1])
	if err != nil {
		return nil, RuntimeError.Wrapf(err, "%s: failed to extract function name", invocation.name())
	}
	arguments, ok := args[2].(rideList)
	if !ok {
		return nil, RuntimeError.Errorf("%s: unexpected type '%s' of arguments", invocation.name(), args[2].instanceOf())
	}

	oldInvocationParam := env.invocation()
	originCallerRaw, err := oldInvocationParam.get(originCallerField)
	if err != nil {
		return nil, RuntimeError.Wrapf(err, "%s: failed to get field from oldInvocation", invocation.name())
	}
	originCaller, ok := originCallerRaw.(rideAddress)
	if !ok {
		return nil, RuntimeError.Errorf("%s: unexpected type '%s' of originCaller", invocation.name(), originCallerRaw.instanceOf())
	}
	feeAssetID, err := oldInvocationParam.get(feeAssetIDField)
	if err != nil {
		return nil, RuntimeError.Wrapf(err, "%s: failed to get field from oldInvocation", invocation.name())
	}
	transactionIDRaw, err := oldInvocationParam.get(transactionIDField)
	if err != nil {
		return nil, RuntimeError.Wrapf(err, "%s: failed to get field from oldInvocation", invocation.name())
	}
	transactionID, ok := transactionIDRaw.(rideByteVector)
	if !ok {
		return nil, RuntimeError.Errorf("%s: unexpected type '%s' of transactionID", invocation.name(), transactionIDRaw.instanceOf())
	}
	originCallerPublicKey, err := oldInvocationParam.get(originCallerPublicKeyField)
	if err != nil {
		return nil, RuntimeError.Wrapf(err, "%s: failed to get field from oldInvocation", invocation.name())
	}
	feeRaw, err := oldInvocationParam.get(feeField)
	if err != nil {
		return nil, RuntimeError.Wrapf(err, "%s: failed to get field from oldInvocation", invocation.name())
	}
	fee, ok := feeRaw.(rideInt)
	if !ok {
		return nil, RuntimeError.Errorf("%s: unexpected type '%s' of fee", invocation.name(), feeRaw.instanceOf())
	}
	callerPublicKey, err := env.state().NewestScriptPKByAddr(proto.WavesAddress(callerAddress))
	if err != nil {
		return nil, RuntimeError.Wrapf(err, "%s: failed to get caller public key by address", invocation.name())
	}
	payments, ok := args[3].(rideList)
	if !ok {
		return nil, RuntimeError.Errorf("%s: unexpected type '%s' of payments", invocation.name(), args[3].instanceOf())
	}
	env.setInvocation(newRideInvocationV5(
		originCaller,
		payments,
		common.Dup(callerPublicKey.Bytes()),
		feeAssetID,
		originCallerPublicKey,
		transactionID,
		callerAddress,
		fee,
	))

	attachedPayments, err := convertAttachedPayments(payments)
	if err != nil {
		return nil, RuntimeError.Wrap(err, invocation.name())
	}
	// since RideV5 the limit of attached payments is 10
	if len(attachedPayments) > 10 {
		return nil, InternalInvocationError.Errorf("%s: no more than ten payments is allowed since RideV5 activation", invocation.name())
	}
	attachedPaymentActions := make([]proto.ScriptAction, len(attachedPayments))
	for i, payment := range attachedPayments {
		attachedPaymentActions[i] = &proto.AttachedPaymentScriptAction{
			Sender:    &callerPublicKey,
			Recipient: recipient,
			Amount:    int64(payment.Amount),
			Asset:     payment.Asset,
		}
	}

	oldChangedAccounts := ws.diff.replaceChangedAccounts(make(changedAccounts))
	defer func() {
		_ = ws.diff.replaceChangedAccounts(oldChangedAccounts)
	}()

	localActionsCountValidator := proto.NewScriptActionsCountValidator()

	// Check payments itself. We don't validate result balances in following function,
	// but apply payments to wrapped state as is.
	err = ws.smartAppendActions(attachedPaymentActions, env, &localActionsCountValidator)
	if err != nil {
		if GetEvaluationErrorType(err) == Undefined {
			return nil, InternalInvocationError.Wrapf(err, "%s: failed to apply attached payments", invocation.name())
		}
		return nil, err
	}

	var (
		checkPaymentsApplication = func(errT EvaluationError) error {
			err = ws.validateBalancesAfterPaymentsApplication(env, proto.WavesAddress(callerAddress), attachedPayments)
			if err != nil && GetEvaluationErrorType(err) == Undefined {
				err = errT.Wrapf(err, "%s: failed to apply attached payments", invocation.name())
			}
			return err
		}
		lightNodeActivated   = env.lightNodeActivated()
		paymentsFixActivated = env.paymentsFixActivated() // payments fix can't be activated without light node activation
	)
	if lightNodeActivated && paymentsFixActivated { // Check payments result balances here AFTER Payments Fix activation
		if pErr := checkPaymentsApplication(EvaluationFailure); pErr != nil {
			return nil, pErr
		}
	}
	var (
		restoreComplexityCalculator = func() {} // no-op by default
	)
	if lightNodeActivated && !paymentsFixActivated {
		if pErr := checkPaymentsApplication(NegativeBalanceAfterPayment); pErr != nil {
			if !errors.Is(pErr, errNegativeBalanceAfterPaymentsApplication) { // unexpected error
				return nil, errors.Wrap(pErr, "failed to check payments after application")
			}
			complexityCalcClone := env.complexityCalculator().clone() // clone calculator before the invoke call
			restoreComplexityCalculator = func() {
				env.setComplexityCalculator(complexityCalcClone) // restore complexity calculator
			}
		}
	}

	address, err := env.state().NewestRecipientToAddress(recipient)
	if err != nil {
		return nil, RuntimeError.Wrapf(err,
			"%s: failed to get address from dApp, invokeFunctionFromDApp", invocation.name(),
		)
	}
	recipientAddr := address
	env.setNewDAppAddress(recipientAddr)

	if invocation.blocklist() {
		// append a call to the stack to protect a user from the reentrancy attack
		ws.blocklist = append(ws.blocklist, proto.WavesAddress(callerAddress)) // push
		defer func() {
			ws.blocklist = ws.blocklist[:len(ws.blocklist)-1] // pop
		}()
	}

	if ws.invCount() > 1 {
		if containsAddress(recipientAddr, ws.blocklist) && proto.WavesAddress(callerAddress) != recipientAddr {
			return rideUnit{}, InternalInvocationError.Errorf(
				"%s: function call of %s with dApp address %s is forbidden because it had already been called once by 'invoke'",
				invocation.name(), fn, recipientAddr)
		}
	}

	res, err := invokeFunctionFromDApp(env, tree, fn, arguments)
	if err != nil {
		return nil, EvaluationErrorPushf(err, "%s at '%s' function %s with arguments %v",
			invocation.name(), recipientAddr, fn, arguments,
		)
	}

	if !lightNodeActivated { // Check payments result balances here BEFORE Light Node activation
		if pErr := checkPaymentsApplication(InternalInvocationError); pErr != nil {
			return nil, pErr
		}
	}

	scriptActions := res.ScriptActions()
	err = ws.smartAppendActions(scriptActions, env, &localActionsCountValidator)
	if err != nil {
		if GetEvaluationErrorType(err) == Undefined {
			return nil, InternalInvocationError.Wrapf(err, "%s: failed to apply actions", invocation.name())
		}
		return nil, err
	}
	// Check payments result balances here AFTER Light Node activation and BEFORE Payments Fix activation
	if lightNodeActivated && !paymentsFixActivated {
		if pErr := checkPaymentsApplication(NegativeBalanceAfterPayment); pErr != nil {
			restoreComplexityCalculator() // restore complexity calculator
			return nil, pErr
		}
	}

	if env.validateInternalPayments() || env.rideV6Activated() {
		err = ws.validateBalances(env.rideV6Activated())
	}
	if err != nil {
		if ws.invCount() > 1 {
			return nil, RuntimeError.Wrapf(err, "%s: failed to validate balances", invocation.name())
		}
		return nil, InternalInvocationError.Wrapf(err, "%s: failed to validate balances", invocation.name())
	}

	// here we do validations that should happen in the end of the invocation,
	// but before returning the result to the caller
	if validateActionsAgainstCleanState {
		vErr := ws.validateChangedAccountWavesBalancesAgainstBlockchain(env.scheme(), ws.diff, fn, scriptActions)
		if vErr != nil {
			if GetEvaluationErrorType(vErr) == Undefined {
				return nil, InternalInvocationError.Wrapf(vErr,
					"%s: failed to validate current call '%s' intermediate balances in scala-like way",
					invocation.name(), fn.String(),
				)
			}
			return nil, vErr
		}
	}

	env.setNewDAppAddress(proto.WavesAddress(callerAddress))
	env.setInvocation(oldInvocationParam)

	if res.userResult() == nil {
		return rideUnit{}, nil
	}
	return res.userResult(), nil
}

func reentrantInvoke(env environment, args ...rideType) (rideType, error) {
	return performInvoke(&reentrantInvocation{}, env, args...)
}

func invoke(env environment, args ...rideType) (rideType, error) {
	return performInvoke(&nonReentrantInvocation{}, env, args...)
}

func ensureRecipientAddress(env environment, recipient proto.Recipient) (proto.Recipient, error) {
	if addr := recipient.Address(); addr != nil {
		return recipient, nil
	}
	alias := recipient.Alias()
	if alias == nil {
		return proto.Recipient{}, errors.New("empty recipient")
	}
	address, err := env.state().NewestAddrByAlias(*alias)
	if err != nil {
		return proto.Recipient{}, errors.Wrap(err, "failed to get address by alias")
	}
	return proto.NewRecipientFromAddress(address), nil
}

func recipientArg(args []rideType) (proto.Recipient, error) {
	if len(args) != 1 {
		return proto.Recipient{}, errors.Errorf("%d is invalid number of arguments, expected 1", len(args))
	}
	if args[0] == nil {
		return proto.Recipient{}, errors.Errorf("argument 1 is empty")
	}
	return extractRecipient(args[0])
}

func hashScriptAtAddress(env environment, args ...rideType) (rideType, error) {
	recipient, err := recipientArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "hashScriptAtAddress")
	}
	script, err := env.state().NewestScriptBytesByAccount(recipient)
	if err != nil {
		if errors.Is(err, keyvalue.ErrNotFound) {
			return rideUnit{}, nil
		}
		return nil, errors.Wrap(err, "hashScriptAtAddress: failed to get script by recipient")
	}
	if len(script) != 0 {
		hash, hErr := crypto.FastHash(script)
		if hErr != nil {
			return nil, errors.Wrap(hErr, "hashScriptAtAddress: failed to get hash of script")
		}
		return rideByteVector(hash.Bytes()), nil
	}
	return rideUnit{}, nil
}

func isDataStorageUntouched(env environment, args ...rideType) (rideType, error) {
	recipient, err := recipientArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "isDataStorageUntouched")
	}
	isUntouched, err := env.state().IsStateUntouched(recipient)
	if err != nil {
		return nil, errors.Wrapf(err, "isDataStorageUntouched")
	}
	return rideBoolean(isUntouched), nil
}

func addressFromString(env environment, args ...rideType) (rideType, error) {
	s, err := stringArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "addressFromString")
	}
	a, err := proto.NewAddressFromString(string(s))
	if err != nil {
		return rideUnit{}, nil
	}
	if a[1] != env.scheme() {
		return rideUnit{}, nil
	}
	return rideAddress(a), nil
}

func addressValueFromString(env environment, args ...rideType) (rideType, error) {
	r, err := addressFromString(env, args...)
	if err != nil {
		return nil, errors.Wrap(err, "addressValueFromString")
	}
	if _, ok := r.(rideUnit); ok {
		return nil, UserError.New("failed to extract from Unit value")
	}
	return r, nil
}

func transactionByID(env environment, args ...rideType) (rideType, error) {
	b, err := bytesArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "transactionByID")
	}
	tx, err := env.state().NewestTransactionByID(b)
	if err != nil {
		if env.state().IsNotFound(err) {
			return rideUnit{}, nil
		}
		return nil, errors.Wrap(err, "transactionByID")
	}
	obj, err := transactionToObject(env, tx)
	if err != nil {
		return nil, errors.Wrap(err, "transactionByID")
	}
	return obj, nil
}

func transactionHeightByID(env environment, args ...rideType) (rideType, error) {
	b, err := bytesArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "transactionHeightByID")
	}
	h, err := env.state().NewestTransactionHeightByID(b)
	if err != nil {
		if env.state().IsNotFound(err) {
			return rideUnit{}, nil
		}
		return nil, errors.Wrap(err, "transactionHeightByID")
	}
	return rideInt(h), nil
}

func assetBalanceV3(env environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 2); err != nil {
		return nil, errors.Wrap(err, "assetBalanceV3")
	}
	recipient, err := extractRecipient(args[0])
	if err != nil {
		return nil, errors.Wrap(err, "assetBalanceV3")
	}
	var balance uint64
	switch assetBytes := args[1].(type) {
	case rideUnit:
		balance, err = env.state().NewestWavesBalance(recipient)
	case rideByteVector:
		asset, digestErr := crypto.NewDigestFromBytes(assetBytes)
		if digestErr != nil {
			return rideInt(0), nil // according to the scala node implementation
		}
		balance, err = env.state().NewestAssetBalance(recipient, asset)
	default:
		return nil, errors.Errorf("assetBalanceV3: unable to extract asset ID from '%s'", assetBytes.instanceOf())
	}
	if err != nil {
		return nil, errors.Wrap(err, "assetBalanceV3")
	}
	return rideInt(balance), nil
}

func assetBalanceV4(env environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 2); err != nil {
		return nil, errors.Wrap(err, "assetBalanceV4")
	}
	recipient, err := extractRecipient(args[0])
	if err != nil {
		return nil, errors.Wrap(err, "assetBalanceV4")
	}
	assetBytes, ok := args[1].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("assetBalanceV4: unable to extract asset ID from '%s'", args[1].instanceOf())
	}
	asset, digestErr := crypto.NewDigestFromBytes(assetBytes)
	if digestErr != nil {
		return rideInt(0), nil // according to the scala node implementation
	}
	balance, err := env.state().NewestAssetBalance(recipient, asset)
	if err != nil {
		return nil, errors.Wrap(err, "assetBalanceV4")
	}
	return rideInt(balance), nil
}

func intFromState(env environment, args ...rideType) (rideType, error) {
	r, k, err := extractRecipientAndKey(args)
	if err != nil {
		return rideUnit{}, nil
	}
	entry, err := env.state().RetrieveNewestIntegerEntry(r, k)
	if err != nil {
		if env.state().IsNotFound(err) {
			return rideUnit{}, nil
		}
		return rideUnit{}, errors.Wrap(err, "intFromState")
	}
	return rideInt(entry.Value), nil
}

func intFromSelfState(env environment, args ...rideType) (rideType, error) {
	k, err := keyArg(args)
	if err != nil {
		return rideUnit{}, nil
	}
	a, ok := env.this().(rideAddress)
	if !ok {
		return rideUnit{}, nil
	}
	r := proto.NewRecipientFromAddress(proto.WavesAddress(a))
	entry, err := env.state().RetrieveNewestIntegerEntry(r, k)
	if err != nil {
		if env.state().IsNotFound(err) {
			return rideUnit{}, nil
		}
		return rideUnit{}, errors.Wrap(err, "intFromSelfState")
	}
	return rideInt(entry.Value), nil
}

func bytesFromState(env environment, args ...rideType) (rideType, error) {
	r, k, err := extractRecipientAndKey(args)
	if err != nil {
		return rideUnit{}, nil
	}
	entry, err := env.state().RetrieveNewestBinaryEntry(r, k)
	if err != nil {
		if env.state().IsNotFound(err) {
			return rideUnit{}, nil
		}
		return rideUnit{}, errors.Wrap(err, "bytesFromState")
	}
	return rideByteVector(entry.Value), nil
}

func bytesFromSelfState(env environment, args ...rideType) (rideType, error) {
	k, err := keyArg(args)
	if err != nil {
		return rideUnit{}, nil
	}
	a, ok := env.this().(rideAddress)
	if !ok {
		return rideUnit{}, nil
	}
	r := proto.NewRecipientFromAddress(proto.WavesAddress(a))
	entry, err := env.state().RetrieveNewestBinaryEntry(r, k)
	if err != nil {
		if env.state().IsNotFound(err) {
			return rideUnit{}, nil
		}
		return rideUnit{}, errors.Wrap(err, "bytesFromSelfState")
	}
	return rideByteVector(entry.Value), nil
}

func stringFromState(env environment, args ...rideType) (rideType, error) {
	r, k, err := extractRecipientAndKey(args)
	if err != nil {
		return rideUnit{}, nil
	}
	entry, err := env.state().RetrieveNewestStringEntry(r, k)
	if err != nil {
		if env.state().IsNotFound(err) {
			return rideUnit{}, nil
		}
		return rideUnit{}, errors.Wrap(err, "stringFromState")
	}
	return rideString(entry.Value), nil
}

func stringFromSelfState(env environment, args ...rideType) (rideType, error) {
	k, err := keyArg(args)
	if err != nil {
		return rideUnit{}, nil
	}
	a, ok := env.this().(rideAddress)
	if !ok {
		return rideUnit{}, nil
	}
	r := proto.NewRecipientFromAddress(proto.WavesAddress(a))
	entry, err := env.state().RetrieveNewestStringEntry(r, k)
	if err != nil {
		if env.state().IsNotFound(err) {
			return rideUnit{}, nil
		}
		return rideUnit{}, errors.Wrap(err, "stringFromSelfState")
	}
	return rideString(entry.Value), nil
}

func booleanFromState(env environment, args ...rideType) (rideType, error) {
	r, k, err := extractRecipientAndKey(args)
	if err != nil {
		return rideUnit{}, nil
	}
	entry, err := env.state().RetrieveNewestBooleanEntry(r, k)
	if err != nil {
		if env.state().IsNotFound(err) {
			return rideUnit{}, nil
		}
		return rideUnit{}, errors.Wrap(err, "booleanFromState")
	}
	return rideBoolean(entry.Value), nil
}

func booleanFromSelfState(env environment, args ...rideType) (rideType, error) {
	k, err := keyArg(args)
	if err != nil {
		return rideUnit{}, nil
	}
	a, ok := env.this().(rideAddress)
	if !ok {
		return rideUnit{}, nil
	}
	r := proto.NewRecipientFromAddress(proto.WavesAddress(a))
	entry, err := env.state().RetrieveNewestBooleanEntry(r, k)
	if err != nil {
		if env.state().IsNotFound(err) {
			return rideUnit{}, nil
		}
		return rideUnit{}, errors.Wrap(err, "booleanFromSelfState")
	}
	return rideBoolean(entry.Value), nil
}

func addressFromRecipient(env environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 1); err != nil {
		return nil, errors.Wrap(err, "addressFromRecipient")
	}
	switch r := args[0].(type) {
	case rideAddress:
		return r, nil
	case rideAlias:
		addr, err := env.state().NewestAddrByAlias(proto.Alias(r))
		if err != nil {
			return nil, errors.Wrap(err, "addressFromRecipient")
		}
		return rideAddress(addr), nil
	default:
		return nil, errors.Errorf("addressFromRecipient: unexpected argument type '%s'", args[0].instanceOf())
	}
}

func sigVerify(env environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 3); err != nil {
		return nil, errors.Wrap(err, "sigVerify")
	}
	message, ok := args[0].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("sigVerify: unexpected argument type '%s'", args[0].instanceOf())
	}
	if env != nil {
		v, err := env.libVersion()
		if err != nil {
			return nil, errors.Wrap(err, "sigVerify")
		}
		if l := len(message); v == ast.LibV3 && !env.checkMessageLength(l) {
			return nil, errors.Errorf("sigVerify: invalid message size %d", l)
		}
	}
	signature, ok := args[1].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("sigVerify: unexpected argument type '%s'", args[1].instanceOf())
	}
	pkb, ok := args[2].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("sigVerify: unexpected argument type '%s'", args[2].instanceOf())
	}
	pk, err := crypto.NewPublicKeyFromBytes(pkb)
	if err != nil {
		return rideBoolean(false), nil
	}
	sig, err := crypto.NewSignatureFromBytes(signature)
	if err != nil {
		return rideBoolean(false), nil
	}
	ok = crypto.Verify(pk, sig, message)
	return rideBoolean(ok), nil
}

func keccak256(env environment, args ...rideType) (rideType, error) {
	data, err := bytesOrStringArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "keccak256")
	}
	if l := len(data); env != nil && !env.checkMessageLength(l) {
		return nil, errors.Errorf("keccak256: invalid data size %d", l)
	}
	d, err := crypto.Keccak256(data)
	if err != nil {
		return nil, errors.Wrap(err, "keccak256")
	}
	return rideByteVector(d.Bytes()), nil
}

func blake2b256(env environment, args ...rideType) (rideType, error) {
	data, err := bytesOrStringArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "blake2b256")
	}
	if l := len(data); env != nil && !env.checkMessageLength(l) {
		return nil, errors.Errorf("blake2b256: invalid data size %d", l)
	}
	d, err := crypto.FastHash(data)
	if err != nil {
		return nil, errors.Wrap(err, "blake2b256")
	}
	return rideByteVector(d.Bytes()), nil
}

func sha256(env environment, args ...rideType) (rideType, error) {
	data, err := bytesOrStringArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "sha256")
	}
	if l := len(data); env != nil && !env.checkMessageLength(l) {
		return nil, errors.Errorf("sha256: invalid data size %d", l)
	}
	h := sh256.New()
	if _, err = h.Write(data); err != nil {
		return nil, errors.Wrap(err, "sha256")
	}
	d := h.Sum(nil)
	return rideByteVector(d), nil
}

func addressFromPublicKey(env environment, args ...rideType) (rideType, error) {
	b, err := bytesArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "addressFromPublicKey")
	}
	addr, err := proto.NewAddressLikeFromAnyBytes(env.scheme(), b)
	if err != nil {
		return rideUnit{}, nil
	}
	return rideAddress(addr), nil
}

func addressFromPublicKeyStrict(env environment, args ...rideType) (rideType, error) {
	b, err := bytesArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "addressFromPublicKeyStrict")
	}
	switch len(b) {
	case crypto.PublicKeySize:
		pk, err := crypto.NewPublicKeyFromBytes(b)
		if err != nil {
			return nil, errors.Wrap(err, "addressFromPublicKeyStrict")
		}
		a, err := proto.NewAddressFromPublicKey(env.scheme(), pk)
		if err != nil {
			return nil, errors.Wrap(err, "addressFromPublicKeyStrict")
		}
		return rideAddress(a), nil

	case proto.EthereumPublicKeyLength:
		pk, err := proto.NewEthereumPublicKeyFromBytes(b)
		if err != nil {
			return nil, errors.Wrap(err, "addressFromPublicKeyStrict")
		}
		ea := pk.EthereumAddress()
		a, err := ea.ToWavesAddress(env.scheme())
		if err != nil {
			return nil, errors.Wrap(err, "addressFromPublicKeyStrict")
		}
		return rideAddress(a), nil

	default:
		return nil, errors.Errorf("addressFromPublicKeyStrict: unexpected public key length '%d'", len(b))
	}
}

func wavesBalanceV3(env environment, args ...rideType) (rideType, error) {
	recipient, err := recipientArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "wavesBalanceV3")
	}
	balance, err := env.state().NewestWavesBalance(recipient)
	if err != nil {
		return nil, errors.Wrap(err, "wavesBalanceV3")
	}
	return rideInt(balance), nil
}

func wavesBalanceV4(env environment, args ...rideType) (rideType, error) {
	r, err := recipientArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "wavesBalanceV4")
	}
	balance, err := env.state().NewestFullWavesBalance(r)
	if err != nil {
		return nil, errors.Wrapf(err, "wavesBalanceV4(%s)", r.String())
	}
	return balanceDetailsToObject(balance), nil
}

func assetInfoV3(env environment, args ...rideType) (rideType, error) {
	b, err := bytesArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "assetInfoV3")
	}
	asset, err := crypto.NewDigestFromBytes(b)
	if err != nil {
		return rideUnit{}, nil
	}
	info, err := env.state().NewestAssetInfo(asset)
	if err != nil {
		if env.state().IsNotFound(err) {
			return rideUnit{}, nil
		}
		return rideUnit{}, errors.Wrap(err, "assetInfoV3")
	}
	return assetInfoToObject(info), nil
}

func assetInfoV4(env environment, args ...rideType) (rideType, error) {
	b, err := bytesArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "assetInfoV4")
	}
	asset, err := crypto.NewDigestFromBytes(b)
	if err != nil {
		return rideUnit{}, nil
	}
	info, err := env.state().NewestFullAssetInfo(asset)
	if err != nil {
		if env.state().IsNotFound(err) {
			return rideUnit{}, nil
		}
		return rideUnit{}, errors.Wrap(err, "assetInfoV4")
	}
	return fullAssetInfoToObject(info), nil
}

func blockInfoByHeight(env environment, args ...rideType) (rideType, error) {
	i, err := intArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "blockInfoByHeight")
	}
	if i <= 0 {
		return rideUnit{}, nil
	}
	height := proto.Height(i)
	blockInfo, err := env.state().NewestBlockInfoByHeight(height)
	if err != nil {
		if errors.Is(err, keyvalue.ErrNotFound) {
			return rideUnit{}, nil
		}
		return nil, errors.Wrap(err, "blockInfoByHeight")
	}
	v, err := env.libVersion()
	if err != nil {
		return nil, errors.Wrap(err, "blockInfoByHeight")
	}
	return blockInfoToObject(blockInfo, v)
}

func transferByID(env environment, args ...rideType) (rideType, error) {
	b, err := bytesArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "transferByID")
	}
	tx, err := env.state().NewestTransactionByID(b)
	if err != nil {
		if env.state().IsNotFound(err) {
			return rideUnit{}, nil
		}
		return nil, errors.Wrap(err, "transferByID")
	}
	switch t := tx.GetTypeInfo().Type; t {
	case proto.TransferTransaction:
		// ok, it's transfer tx
	case proto.EthereumMetamaskTransaction:
		ethTx, ok := tx.(*proto.EthereumTransaction)
		if !ok {
			return nil, errors.Errorf("transferByID: expected ethereum transaction, got (%T)", tx)
		}
		kindType, ktErr := proto.GuessEthereumTransactionKindType(ethTx.Data())
		if ktErr != nil {
			return nil, errors.Wrap(ktErr, "transferByID: failed to guess ethereum transaction kind type")
		}
		switch kindType {
		case proto.EthereumTransferWavesKindType, proto.EthereumTransferAssetsKindType:
			// ok, it's an ethereum transfer tx (waves or asset)
		case proto.EthereumInvokeKindType:
			return rideUnit{}, nil // it's not an ethereum transfer tx
		default:
			return rideUnit{}, errors.Errorf("transferByID: unreachable point reached in eth kind type switch")
		}
	case proto.GenesisTransaction, proto.PaymentTransaction, proto.IssueTransaction,
		proto.ReissueTransaction, proto.BurnTransaction, proto.ExchangeTransaction,
		proto.LeaseTransaction, proto.LeaseCancelTransaction, proto.CreateAliasTransaction,
		proto.MassTransferTransaction, proto.DataTransaction, proto.SetScriptTransaction,
		proto.SponsorshipTransaction, proto.SetAssetScriptTransaction, proto.InvokeScriptTransaction,
		proto.UpdateAssetInfoTransaction, proto.InvokeExpressionTransaction, proto.CommitToGenerationTransaction:
		// it's not a transfer transaction
		return rideUnit{}, nil
	default:
		return rideUnit{}, errors.Errorf("transferByID: unreachable point reached in tx type switch")
	}
	obj, err := transactionToObject(env, tx)
	if err != nil {
		return nil, errors.Wrap(err, "transferByID")
	}
	return obj, nil
}

func addressToString(_ environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 1); err != nil {
		return nil, errors.Wrap(err, "addressToString")
	}
	switch a := args[0].(type) {
	case rideAddress:
		return rideString(proto.WavesAddress(a).String()), nil
	case rideAddressLike:
		return rideString(base58.Encode(a)), nil
	default:
		return nil, errors.Errorf("addressToString: invalid argument type '%s'", args[0].instanceOf())
	}
}

func rsaVerify(env environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 4); err != nil {
		return nil, errors.Wrap(err, "rsaVerify")
	}
	digest, err := digest(args[0])
	if err != nil {
		return nil, errors.Wrap(err, "rsaVerify")
	}
	message, ok := args[1].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("rsaVerify: unexpected argument type '%s'", args[1].instanceOf())
	}
	if env != nil {
		v, err := env.libVersion()
		if err != nil {
			return nil, errors.Wrap(err, "rsaVerify")
		}
		if l := len(message); v == ast.LibV3 && !env.checkMessageLength(l) {
			return nil, errors.Errorf("rsaVerify: invalid message size %d", l)
		}
	}
	sig, ok := args[2].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("rsaVerify: unexpected argument type '%s'", args[2].instanceOf())
	}
	pk, ok := args[3].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("rsaVerify unexpected argument type '%s'", args[3].instanceOf())
	}
	key, err := x509.ParsePKIXPublicKey(pk)
	if err != nil {
		return nil, errors.Wrap(err, "rsaVerify: invalid public key")
	}
	k, ok := key.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("rsaVerify: not an RSA key")
	}
	d := message
	if digest != 0 {
		h := digest.New()
		_, _ = h.Write(message)
		d = h.Sum(nil)
	}
	ok, err = c2.VerifyPKCS1v15(k, digest, d, sig)
	if err != nil {
		return nil, errors.Wrap(err, "rsaVerify")
	}
	return rideBoolean(ok), nil
}

// validateCertChain function validates certificates chain checking their signatures and revocation status at
// the given timestamp. The function accepts the following arguments:
//
//	certificates: List[ByteVector],
//	revocations: List[ByteVector],
//	timestamp: Int.
//
// And returns the public key of leaf certificate of the chain in form of ByteVector.
func validateCertChain(_ environment, args ...rideType) (rideType, error) {
	const numberOfArgs = 3
	if err := checkArgs(args, numberOfArgs); err != nil {
		return nil, fmt.Errorf("validateCertChain: %w", err)
	}
	cl, ok := args[0].(rideList)
	if !ok {
		return nil, fmt.Errorf("validateCertChain: unexpected type '%s' of first argument", args[0].instanceOf())
	}
	rl, ok := args[1].(rideList)
	if !ok {
		return nil, fmt.Errorf("validateCertChain: unexpected type '%s' of second argument", args[1].instanceOf())
	}
	const minCertsInChain = 2
	if len(cl) < minCertsInChain {
		return nil, fmt.Errorf("validateCertChain: certificates chain must contain at least two certificates")
	}
	const maxCertsInChain = 5
	if len(cl) > maxCertsInChain {
		return nil, fmt.Errorf("validateCertChain: certificates chain must not contain more than %d certificates",
			maxCertsInChain)
	}
	if len(rl) != len(cl)-1 {
		return nil, fmt.Errorf("validateCertChain: CRL size must be one less than certificates chain size")
	}
	ts, ok := args[2].(rideInt)
	if !ok {
		return nil, fmt.Errorf("validateCertChain: unexpected type '%s' of third argument", args[2].instanceOf())
	}

	cd := make([][]byte, 0, len(cl))
	for _, c := range cl {
		cb, cOK := c.(rideByteVector)
		if !cOK {
			return nil, fmt.Errorf("validateCertChain: unexpected type '%s' in certificates list", c.instanceOf())
		}
		cd = append(cd, cb)
	}
	certificates, err := crypto.ParseCertificates(cd)
	if err != nil {
		return nil, fmt.Errorf("validateCertChain: %w", err)
	}

	rd := make([][]byte, 0, len(rl))
	for _, r := range rl {
		rb, rOK := r.(rideByteVector)
		if !rOK {
			return nil, fmt.Errorf("validateCertChain: unexpected type '%s' in revocations list", r.instanceOf())
		}
		rd = append(rd, rb)
	}
	revocations, err := crypto.ParseRevocationLists(rd)
	if err != nil {
		return nil, fmt.Errorf("validateCertChain: %w", err)
	}
	tm := time.UnixMilli(int64(ts))
	cert, err := crypto.LoadCertificate(certificates, revocations, tm)
	if err != nil {
		return nil, fmt.Errorf("validateCertChain: %w", err)
	}
	pkb, err := crypto.CertificatePublicKeyToBytes(cert)
	if err != nil {
		return nil, fmt.Errorf("validateCertChain: %w", err)
	}
	return rideByteVector(pkb), nil
}

// secP256Verify function validates secp256k1 signature. It accepts the following arguments:
//
//	message: ByteVector,
//	signature: ByteVector,
//	publicKey: ByteVector.
//
// And return Boolean value - true if the signature is valid, false otherwise.
func secP256Verify(_ environment, args ...rideType) (rideType, error) {
	const numberOfArgs = 3
	if err := checkArgs(args, numberOfArgs); err != nil {
		return nil, fmt.Errorf("secP256Verify: %w", err)
	}
	msg, ok := args[0].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("secP256Verify: unexpected type '%s' of first argument", args[0].instanceOf())
	}
	d := sh256.Sum256(msg)
	sig, ok := args[1].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("secP256Verify: unexpected type '%s' of second argument", args[1].instanceOf())
	}
	pk, ok := args[2].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("secP256Verify: unexpected type '%s' of third argument", args[2].instanceOf())
	}
	ok, err := crypto.SecP256Verify(d[:], pk, sig)
	if err != nil {
		return nil, fmt.Errorf("secP256Verify: %w", err)
	}
	return rideBoolean(ok), nil
}

func mlDsa44Verify(_ environment, args ...rideType) (rideType, error) {
	return mlDSAVerify("mlDsa44Verify", crypto.MLDSA44, args...)
}

func mlDsa65Verify(_ environment, args ...rideType) (rideType, error) {
	return mlDSAVerify("mlDsa65Verify", crypto.MLDSA65, args...)
}

func mlDsa87Verify(_ environment, args ...rideType) (rideType, error) {
	return mlDSAVerify("mlDsa87Verify", crypto.MLDSA87, args...)
}

// mlDSAVerify verifies an ML-DSA signature (FIPS 204, pure mode, empty context) of the given level.
// Arguments are the message, the signature and the public key, all ByteVector.
// As in Scala, the message size limit is checked first and fails the evaluation;
// a signature or public key of a wrong size gives false.
func mlDSAVerify(name string, level crypto.MLDSALevel, args ...rideType) (rideType, error) {
	const numberOfArgs = 3
	if err := checkArgs(args, numberOfArgs); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	msg, ok := args[0].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of first argument", name, args[0].instanceOf())
	}
	sig, ok := args[1].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of second argument", name, args[1].instanceOf())
	}
	pk, ok := args[2].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of third argument", name, args[2].instanceOf())
	}
	const (
		maxMessageSize = proto.MaxDataWithProofsBytes
		bytesInKB      = 1024
	)
	if l := len(msg); l > maxMessageSize {
		return nil, fmt.Errorf("%s: Invalid message size = %d bytes, must be not greater than %d KB",
			name, l, maxMessageSize/bytesInKB)
	}
	// crypto.MLDSAVerify returns false for a signature or public key of a wrong size.
	return rideBoolean(crypto.MLDSAVerify(level, msg, sig, pk)), nil
}

// Size limits of the Ride V10 DCAP and X.509 functions, as in Scala CryptoContext.
const (
	maxEd25519MessageSize       = 8192
	maxDstackMrConfigSize       = 1024
	maxX509CRLFunctionInputSize = 32768
	maxDcapIssuerCertSize       = 4096
	maxDcapCollateralBodySize   = 8192
)

// ed25519Verify checks an Ed25519 signature with the cofactored rule of BouncyCastle that Scala uses, see
// crypto.Ed25519VerifyCofactored. Arguments are message, signature and public key, all ByteVector.
// A message longer than 8192 bytes, a signature other than 64 bytes or a key other than 32 bytes gives false.
// It has nothing in common with sigVerify, which checks Curve25519 signatures.
func ed25519Verify(_ environment, args ...rideType) (rideType, error) {
	const name, numberOfArgs = "ed25519Verify", 3
	if err := checkArgs(args, numberOfArgs); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	msg, ok := args[0].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of first argument", name, args[0].instanceOf())
	}
	sig, ok := args[1].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of second argument", name, args[1].instanceOf())
	}
	pk, ok := args[2].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of third argument", name, args[2].instanceOf())
	}
	if len(msg) > maxEd25519MessageSize {
		return rideBoolean(false), nil
	}
	// crypto.Ed25519VerifyCofactored returns false for a signature or public key of a wrong size.
	return rideBoolean(crypto.Ed25519VerifyCofactored(msg, sig, pk)), nil
}

// parseDstackMrConfig reads a dstack MR config JSON document of at most 1024 bytes and returns the tuple of
// the compose hash and the key provider id.
func parseDstackMrConfig(_ environment, args ...rideType) (rideType, error) {
	const name = "parseDstackMrConfig"
	if err := checkArgs(args, 1); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	doc, ok := args[0].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of argument", name, args[0].instanceOf())
	}
	if len(doc) > maxDstackMrConfigSize {
		return nil, fmt.Errorf("%s: Dstack MR config exceeds %d bytes", name, maxDstackMrConfigSize)
	}
	composeHash, keyProviderID, err := dcap.ParseDstackMrConfig(doc)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return tuple2{el1: rideByteVector(composeHash), el2: rideByteVector(keyProviderID)}, nil
}

// validateX509Crl checks a DER CRL against the DER certificate of its issuer at the given time in milliseconds,
// both at most 32768 bytes, and returns the tuple of the CRL number, nextUpdate and thisUpdate.
func validateX509Crl(_ environment, args ...rideType) (rideType, error) {
	const (
		name         = "validateX509Crl"
		numberOfArgs = 3
	)
	if err := checkArgs(args, numberOfArgs); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	crl, ok := args[0].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of first argument", name, args[0].instanceOf())
	}
	issuer, ok := args[1].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of second argument", name, args[1].instanceOf())
	}
	ts, ok := args[2].(rideInt)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of third argument", name, args[2].instanceOf())
	}
	if len(crl) > maxX509CRLFunctionInputSize || len(issuer) > maxX509CRLFunctionInputSize {
		return nil, fmt.Errorf("%s: CRL or issuer certificate exceeds %d bytes", name, maxX509CRLFunctionInputSize)
	}
	v, err := crypto.ValidateCRL(crl, issuer, int64(ts))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return tuple3{el1: rideBigInt{v: v.Number}, el2: rideInt(v.NextUpdate), el3: rideInt(v.ThisUpdate)}, nil
}

// dcapIssuerRole classifies a DER certificate of at most 4096 bytes as an Intel DCAP issuer and returns
// "pckPlatform", "pckProcessor" or "tcbSigning".
func dcapIssuerRole(_ environment, args ...rideType) (rideType, error) {
	const name = "dcapIssuerRole"
	if err := checkArgs(args, 1); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	der, ok := args[0].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of argument", name, args[0].instanceOf())
	}
	if len(der) > maxDcapIssuerCertSize {
		return nil, fmt.Errorf("%s: Issuer certificate exceeds %d bytes", name, maxDcapIssuerCertSize)
	}
	role, err := dcap.IssuerRole(der)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return rideString(role), nil
}

// parseDcapCollateralMetadata reads the signed body of at most 8192 bytes of a TDX TCB Info (kind 0) or TD QE
// Identity (kind 1) and returns the tuple of the FMSPC, the TCB evaluation data number, the issue date and
// the next update date, the dates in milliseconds.
func parseDcapCollateralMetadata(_ environment, args ...rideType) (rideType, error) {
	const name = "parseDcapCollateralMetadata"
	if err := checkArgs(args, 2); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	kind, ok := args[0].(rideInt)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of first argument", name, args[0].instanceOf())
	}
	body, ok := args[1].(rideByteVector)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of second argument", name, args[1].instanceOf())
	}
	if len(body) > maxDcapCollateralBodySize {
		return nil, fmt.Errorf("%s: DCAP collateral body exceeds %d bytes", name, maxDcapCollateralBodySize)
	}
	m, err := dcap.ParseCollateralMetadata(int64(kind), body)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return tuple4{
		el1: rideByteVector(m.FMSPC),
		el2: rideInt(m.EvaluationNumber),
		el3: rideInt(m.IssueDate),
		el4: rideInt(m.NextUpdate),
	}, nil
}

// validateCertificateChainOffline checks a chain of one to five DER certificates, leaf first and trust anchor
// last, with one CRL fewer than certificates, at the given time in milliseconds, and returns the 64-byte P-256
// key of the leaf. The list checks are those Scala shares with validateCertChain, except that one certificate
// is allowed; the sizes of the items are checked by crypto.ValidateCertificateChainOffline.
func validateCertificateChainOffline(_ environment, args ...rideType) (rideType, error) {
	const (
		name         = "validateCertificateChainOffline"
		numberOfArgs = 3
	)
	if err := checkArgs(args, numberOfArgs); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	cl, ok := args[0].(rideList)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of first argument", name, args[0].instanceOf())
	}
	rl, ok := args[1].(rideList)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of second argument", name, args[1].instanceOf())
	}
	ts, ok := args[2].(rideInt)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected type '%s' of third argument", name, args[2].instanceOf())
	}
	if len(cl) == 0 {
		return nil, fmt.Errorf("%s: certificate chain must contain a trust anchor", name)
	}
	if len(cl) > crypto.MaxOfflineChainCertificates {
		return nil, fmt.Errorf("%s: certificate chain can not contain more than %d certificates",
			name, crypto.MaxOfflineChainCertificates)
	}
	if len(rl) != len(cl)-1 {
		return nil, fmt.Errorf("%s: certificate chain contains %d certificates and requires %d CRLs, %d provided",
			name, len(cl), len(cl)-1, len(rl))
	}
	certs, err := byteVectorListItems(cl)
	if err != nil {
		return nil, fmt.Errorf("%s: certificates: %w", name, err)
	}
	crls, err := byteVectorListItems(rl)
	if err != nil {
		return nil, fmt.Errorf("%s: CRLs: %w", name, err)
	}
	pk, err := crypto.ValidateCertificateChainOffline(certs, crls, int64(ts))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return rideByteVector(pk), nil
}

// The size limits of the trust material of tdxQuoteCollateralKeys and verifyTdxQuote, as in Scala CryptoContext.
// The limits of the quote and of the collateral bodies are checked by the dcap package.
const (
	maxTdxRootSize = 4096
	maxTdxCRLSize  = 32768
)

// tdxArgs checks the argument count (at most seven), that the first numberOfArgs-1 arguments are ByteVector and
// that the last one is Int, and returns them.
func tdxArgs(name string, numberOfArgs int, args []rideType) ([][]byte, int64, error) {
	if err := checkArgs(args, numberOfArgs); err != nil {
		return nil, 0, fmt.Errorf("%s: %w", name, err)
	}
	positions := [...]string{"first", "second", "third", "fourth", "fifth", "sixth", "seventh"}
	bvs := make([][]byte, numberOfArgs-1)
	for i := range bvs {
		b, ok := args[i].(rideByteVector)
		if !ok {
			return nil, 0, fmt.Errorf("%s: unexpected type '%s' of %s argument",
				name, args[i].instanceOf(), positions[i])
		}
		bvs[i] = b
	}
	ts, ok := args[numberOfArgs-1].(rideInt)
	if !ok {
		return nil, 0, fmt.Errorf("%s: unexpected type '%s' of %s argument",
			name, args[numberOfArgs-1].instanceOf(), positions[numberOfArgs-1])
	}
	return bvs, int64(ts), nil
}

// tdxQuoteCollateralKeys reads a TDX quote and returns the tuple of the FMSPC of its platform, the role of its PCK
// CA ("pckPlatform" or "pckProcessor") and the 64-byte key of that CA, which tell the script which TCB Info and
// PCK CRL to look up. The arguments are the quote, the DER root certificate (at most 4096 bytes), the DER root CRL
// (at most 32768 bytes) and the time in milliseconds. Only the chain of the PCK CA is validated, see
// dcap.CollateralKeys.
func tdxQuoteCollateralKeys(_ environment, args ...rideType) (rideType, error) {
	const (
		name         = "tdxQuoteCollateralKeys"
		numberOfArgs = 4
	)
	bvs, ts, err := tdxArgs(name, numberOfArgs, args)
	if err != nil {
		return nil, err
	}
	quote, root, rootCRL := bvs[0], bvs[1], bvs[2]
	if len(root) > maxTdxRootSize || len(rootCRL) > maxTdxCRLSize {
		return nil, fmt.Errorf("%s: Invalid TDX trust material size", name)
	}
	keys, err := dcap.CollateralKeys(quote, root, rootCRL, ts)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return tuple3{
		el1: rideByteVector(keys.FMSPC),
		el2: rideString(keys.Role),
		el3: rideByteVector(keys.PCKCAKey),
	}, nil
}

// verifyTdxQuote verifies a TDX quote against Intel's collateral and returns its TdxQuoteReport. The arguments are
// the quote, the DER root certificate (at most 4096 bytes), the DER root CRL and the DER PCK CRL (at most 32768
// bytes each), the TCB Info and QE Identity bodies, and the time in milliseconds. The signatures of the two bodies
// are not checked here; the script checks them before the call. See dcap.VerifyQuote for the steps.
func verifyTdxQuote(_ environment, args ...rideType) (rideType, error) {
	const (
		name         = "verifyTdxQuote"
		numberOfArgs = 7
	)
	bvs, ts, err := tdxArgs(name, numberOfArgs, args)
	if err != nil {
		return nil, err
	}
	quote, root, rootCRL, pckCRL, tcb, qe := bvs[0], bvs[1], bvs[2], bvs[3], bvs[4], bvs[5]
	if len(root) > maxTdxRootSize || len(rootCRL) > maxTdxCRLSize || len(pckCRL) > maxTdxCRLSize {
		return nil, fmt.Errorf("%s: Invalid TDX trust material size", name)
	}
	r, err := dcap.VerifyQuote(quote, root, rootCRL, pckCRL, tcb, qe, ts)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	// The fields of the report are slices of the quote; the copies keep the result independent of the argument.
	return newRideTdxQuoteReport(
		bytes.Clone(r.UserReportData),
		bytes.Clone(r.MRTD),
		bytes.Clone(r.RTMR0),
		bytes.Clone(r.RTMR1),
		bytes.Clone(r.RTMR2),
		bytes.Clone(r.MRConfigID),
	), nil
}

func byteVectorListItems(l rideList) ([][]byte, error) {
	r := make([][]byte, len(l))
	for i, item := range l {
		b, ok := item.(rideByteVector)
		if !ok {
			return nil, fmt.Errorf("unexpected type '%s' of list item %d", item.instanceOf(), i)
		}
		r[i] = b
	}
	return r, nil
}

func checkMerkleProof(_ environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 3); err != nil {
		return nil, errors.Wrap(err, "checkMerkleProof")
	}
	root, ok := args[0].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("checkMerkleProof: unexpected argument type '%s'", args[0].instanceOf())
	}
	proof, ok := args[1].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("checkMerkleProof: unexpected argument type '%s'", args[1].instanceOf())
	}
	leaf, ok := args[2].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("checkMerkleProof: unexpected argument type '%s'", args[2].instanceOf())
	}
	r, err := c2.MerkleRootHash(leaf, proof)
	if err != nil {
		return rideBoolean(false), nil
	}
	return rideBoolean(bytes.Equal(root, r)), nil
}

func intValueFromState(env environment, args ...rideType) (rideType, error) {
	v, err := intFromState(env, args...)
	if err != nil {
		return nil, err
	}
	return extractValue(v)
}

func intValueFromSelfState(env environment, args ...rideType) (rideType, error) {
	v, err := intFromSelfState(env, args...)
	if err != nil {
		return nil, err
	}
	return extractValue(v)
}

func booleanValueFromState(env environment, args ...rideType) (rideType, error) {
	v, err := booleanFromState(env, args...)
	if err != nil {
		return nil, err
	}
	return extractValue(v)
}

func booleanValueFromSelfState(env environment, args ...rideType) (rideType, error) {
	v, err := booleanFromSelfState(env, args...)
	if err != nil {
		return nil, err
	}
	return extractValue(v)
}

func bytesValueFromState(env environment, args ...rideType) (rideType, error) {
	v, err := bytesFromState(env, args...)
	if err != nil {
		return nil, err
	}
	return extractValue(v)
}

func bytesValueFromSelfState(env environment, args ...rideType) (rideType, error) {
	v, err := bytesFromSelfState(env, args...)
	if err != nil {
		return nil, err
	}
	return extractValue(v)
}

func stringValueFromState(env environment, args ...rideType) (rideType, error) {
	v, err := stringFromState(env, args...)
	if err != nil {
		return nil, err
	}
	return extractValue(v)
}

func stringValueFromSelfState(env environment, args ...rideType) (rideType, error) {
	v, err := stringFromSelfState(env, args...)
	if err != nil {
		return nil, err
	}
	return extractValue(v)
}

func transferFromProtobuf(env environment, args ...rideType) (rideType, error) {
	b, err := bytesArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "transferFromProtobuf")
	}
	tx := new(proto.TransferWithProofs)
	err = tx.UnmarshalSignedFromProtobuf(b)
	if err != nil {
		return nil, errors.Wrap(err, "transferFromProtobuf")
	}
	//TODO: using scope's scheme is not quite correct here, because it should be possible to validate transfers from other networks
	err = tx.GenerateID(env.scheme())
	if err != nil {
		return nil, errors.Wrap(err, "transferFromProtobuf")
	}
	obj, err := transferWithProofsToObject(env.scheme(), tx)
	if err != nil {
		return nil, errors.Wrap(err, "transferFromProtobuf")
	}
	return obj, nil
}

func calcAssetID(env environment, name, description rideString, decimals, quantity rideInt, reissuable rideBoolean, nonce rideInt) (rideByteVector, error) {
	pid, ok := env.txID().(rideByteVector)
	if !ok {
		return nil, errors.New("calculateAssetID: no parent transaction ID found")
	}
	d, err := crypto.NewDigestFromBytes(pid)
	if err != nil {
		return nil, errors.Wrap(err, "calculateAssetID")
	}
	id := proto.GenerateIssueScriptActionID(string(name), string(description), int64(decimals), int64(quantity), bool(reissuable), int64(nonce), d)
	return id.Bytes(), nil
}

func calculateAssetID(env environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 1); err != nil {
		return nil, errors.Wrap(err, "calculateAssetID")
	}
	issue, ok := args[0].(rideIssue)
	if !ok {
		return nil, errors.Errorf("calculateAssetID: unexpected argument type '%s'", args[0])
	}
	return calcAssetID(env, issue.name, issue.description, issue.decimals, issue.quantity, issue.isReissuable, issue.nonce)
}

func simplifiedIssue(env environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 5); err != nil {
		return nil, errors.Wrap(err, "simplifiedIssue")
	}
	issue, err := issueConstructor(env, args[0], args[1], args[2], args[3], args[4], rideUnit{}, rideInt(0))
	if err != nil {
		return nil, errors.Wrap(err, "simplifiedIssue")
	}
	return issue, nil
}

func fullIssue(env environment, args ...rideType) (rideType, error) {
	issue, err := issueConstructor(env, args...)
	if err != nil {
		return nil, errors.Wrap(err, "fullIssue")
	}
	return issue, nil
}

// rebuildMerkleRoot == createMerkleRoot(proofs: List[ByteVector], leaf: ByteVector, index: Int) returns ByteVector
// Recalculates the Merkle root hash from the Merkle proof list, leaf hash, and leaf index.
// proofs - list of proofs in the order from leaf to root.
// The function reproduces the behavior of Scala's Merkle.createRoot, which works with the index as a signed
// 32-bit integer and uses the truncated division to walk the levels. Because of that the negative index -x
// produces the same root as x, and the index must be exhausted after all proofs are processed.
func rebuildMerkleRoot(_ environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 3); err != nil {
		return nil, errors.Wrap(err, "rebuildMerkleRoot")
	}
	proofsLeafsToRootOrder, ok := args[0].(rideList)
	if !ok {
		return nil, errors.Errorf("rebuildMerkleRoot: unexpected argument type '%s'", args[0].instanceOf())
	}
	const maxProofsCount = 16
	if l := len(proofsLeafsToRootOrder); l > maxProofsCount {
		return nil, errors.New("rebuildMerkleRoot: no more than 16 proofs is allowed")
	}
	var proofsBuf [maxProofsCount]crypto.Digest
	proofsRootToLeafsOrder := proofsBuf[:0]
	for i, x := range slices.Backward(proofsLeafsToRootOrder) { // reverse order
		b, ok := x.(rideByteVector)
		if !ok {
			return nil, errors.Errorf("rebuildMerkleRoot: unexpected proof type '%s' at position %d", x.instanceOf(), i)
		}
		d, err := crypto.NewDigestFromBytes(b)
		if err != nil {
			return nil, errors.Wrap(err, "rebuildMerkleRoot")
		}
		proofsRootToLeafsOrder = append(proofsRootToLeafsOrder, d)
	}
	leaf, ok := args[1].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("rebuildMerkleRoot: unexpected argument type '%s'", args[1].instanceOf())
	}
	lf, err := crypto.NewDigestFromBytes(leaf)
	if err != nil {
		return nil, errors.Wrap(err, "rebuildMerkleRoot")
	}
	index, ok := args[2].(rideInt)
	if !ok {
		return nil, errors.Errorf("rebuildMerkleRoot: unexpected argument type '%s'", args[2].instanceOf())
	}
	if index < math.MinInt32 || index > math.MaxInt32 { // Same as Math.toIntExact in Scala
		return nil, errors.Errorf("rebuildMerkleRoot: index %d is out of int32 range", index)
	}
	// With the truncated division, the path of the negative index -x is the same as the path of x.
	idx := uint64(index) // #nosec G115: a negative index is replaced below.
	if index < 0 {
		idx = uint64(-index)
	}
	root, err := crypto.RebuildMerkleRoot(lf, proofsRootToLeafsOrder, idx)
	if err != nil {
		return nil, fmt.Errorf("rebuildMerkleRoot: %w", err)
	}
	return rideByteVector(root[:]), nil
}

func bls12Groth16Verify(_ environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 3); err != nil {
		return nil, errors.Wrap(err, "bls12Groth16Verify")
	}
	key, ok := args[0].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("bls12Groth16Verify: unexpected argument type '%s'", args[0].instanceOf())
	}
	proof, ok := args[1].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("bls12Groth16Verify: unexpected argument type '%s'", args[1].instanceOf())
	}
	inputs, ok := args[2].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("bls12Groth16Verify: unexpected argument type '%s'", args[2].instanceOf())
	}
	inputsLength := len(inputs)
	if inputsLength > maxInputsSize {
		return nil, errors.Errorf(
			"bls12Groth16Verify: invalid inputs size %d bytes, must be not greater than 512 bytes", inputsLength)
	}
	const inputSize = 32
	if inputsLength%inputSize != 0 {
		return nil, errors.Errorf(
			"bls12Groth16Verify: invalid inputs size %d bytes, must be a multiple of 32 bytes", inputsLength)
	}
	const proofSize = 192
	if len(proof) != proofSize {
		return nil, errors.Errorf("bls12Groth16Verify: invalid proof size %d bytes, must be 192 bytes", len(proof))
	}
	const keyMultiplier = 48
	const keyOverhead = 8
	if kl, ekl := len(key), keyMultiplier*(keyOverhead+inputsLength/inputSize); kl != ekl {
		return nil, errors.Errorf("bls12Groth16Verify: invalid key size %d bytes, must be %d bytes for %d inputs",
			kl, ekl, inputsLength/inputSize)
	}
	ok, err := crypto.Groth16Verify(key, proof, inputs, ecc.BLS12_381)
	if err != nil {
		return rideBoolean(false), nil //nolint:nilerr // Suppress verification errors, return False instead.
	}
	return rideBoolean(ok), nil
}

func bn256Groth16Verify(_ environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 3); err != nil {
		return nil, errors.Wrap(err, "bn256Groth16Verify")
	}
	key, ok := args[0].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("bn256Groth16Verify: unexpected argument type '%s'", args[0].instanceOf())
	}
	proof, ok := args[1].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("bn256Groth16Verify: unexpected argument type '%s'", args[1].instanceOf())
	}
	inputs, ok := args[2].(rideByteVector)
	if !ok {
		return nil, errors.Errorf("bn256Groth16Verify: unexpected argument type '%s'", args[2].instanceOf())
	}
	inputsLength := len(inputs)
	if inputsLength > maxInputsSize {
		return nil, errors.Errorf(
			"bn256Groth16Verify: invalid inputs size %d bytes, must be not greater than 512 bytes", inputsLength)
	}
	const inputSize = 32
	if inputsLength%inputSize != 0 {
		return nil, errors.Errorf(
			"bn256Groth16Verify: invalid inputs size %d bytes, must be a multiple of 32 bytes", inputsLength)
	}
	const proofSize = 128
	if len(proof) != proofSize {
		return nil, errors.Errorf("bn256Groth16Verify: invalid proof size %d bytes, must be 128 bytes", len(proof))
	}
	const keyOverhead = 256
	if kl, ekl := len(key), inputsLength+keyOverhead; kl != ekl {
		return nil, errors.Errorf("bn256Groth16Verify: invalid key size %d bytes, must be %d bytes for %d inputs",
			kl, ekl, inputsLength/inputSize)
	}
	ok, err := crypto.Groth16Verify(key, proof, inputs, ecc.BN254)
	if err != nil {
		return rideBoolean(false), nil //nolint:nilerr // Suppress verification errors, return False instead.
	}
	return rideBoolean(ok), nil
}

func ecRecover(_ environment, args ...rideType) (rideType, error) {
	digest, signature, err := bytesArgs2(args)
	if err != nil {
		return nil, errors.Wrap(err, "ecRecover")
	}
	if l := len(digest); l != 32 {
		return nil, errors.Errorf("ecRecover: invalid message digest size %d, expected 32 bytes", l)
	}
	if l := len(signature); l != 65 {
		return nil, errors.Errorf("ecRecover: invalid signature size %d, expected 65 bytes", l)
	}
	pk, err := crypto.ECDSARecoverPublicKey(digest, signature)
	if err != nil {
		return nil, errors.Wrapf(err, "ecRecover")
	}
	pkb := pk.SerializeUncompressed()
	//We have to drop first byte because in bitcoin library where is a length.
	return rideByteVector(pkb[1:]), nil
}

func calculateDelay(env environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 2); err != nil {
		return nil, errors.Wrap(err, "calculateDelay")
	}
	var addr []byte
	switch arg0 := args[0].(type) {
	case rideAddress:
		addr = proto.WavesAddress(arg0).Bytes()
	case rideAddressLike:
		addr = arg0
	default:
		return nil, errors.Errorf("calculateDelay: unexpected argument type '%s'", args[0].instanceOf())
	}
	balance, ok := args[1].(rideInt)
	if !ok {
		return nil, errors.Errorf("calculateDelay: unexpected argument type '%s'", args[1].instanceOf())
	}
	if balance <= 0 {
		return nil, errors.Errorf("calculateDelay: balance '%d' should by positive", balance)
	}
	vrf, err := env.block().get(vrfField)
	if err != nil {
		return nil, errors.Wrap(err, "calculateDelay")
	}
	hitSource, ok := vrf.(rideByteVector)
	if !ok {
		return nil, errors.New("calculateDelay: empty hit source")
	}
	bt, err := env.block().get(baseTargetField)
	if err != nil {
		return nil, errors.Wrap(err, "calculateDelay")
	}
	baseTarget, ok := bt.(rideInt)
	if !ok {
		return nil, errors.Errorf("calculateDelay: invalid type '%T' of baseTarget", bt)
	}
	// The buffer fits the VRF and the address, so the hashing of the concatenation doesn't allocate.
	var buf [crypto.DigestSize + proto.WavesAddressSize]byte
	hs := blake2b.Sum256(append(append(buf[:0], hitSource...), addr...))
	hit := big.NewInt(0).SetBytes(hs[:consensus.HitSize])

	pos := consensus.NewFairPosCalculator(0, 0)
	delay, err := pos.CalculateDelay(hit, uint64(baseTarget), uint64(balance))
	if err != nil {
		return nil, errors.Wrap(err, "calculateDelay")
	}
	return rideInt(delay), nil
}

// Constructors

func address(_ environment, args ...rideType) (rideType, error) {
	b, err := bytesArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "address")
	}
	addr, err := proto.NewAddressFromBytes(b)
	if err != nil {
		return rideAddressLike(b), nil
	}
	return rideAddress(addr), nil
}

func alias(env environment, args ...rideType) (rideType, error) {
	s, err := stringArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "alias")
	}
	alias := proto.NewAlias(env.scheme(), string(s))
	return rideAlias(*alias), nil
}

func unit(_ environment, _ ...rideType) (rideType, error) {
	return rideUnit{}, nil
}

func extractRecipient(v rideType) (proto.Recipient, error) {
	var r proto.Recipient
	switch a := v.(type) {
	case rideAddress:
		r = proto.NewRecipientFromAddress(proto.WavesAddress(a))
	case rideAlias:
		r = proto.NewRecipientFromAlias(proto.Alias(a))
	default:
		return proto.Recipient{}, errors.Errorf("unable to extract recipient from '%s'", v.instanceOf())
	}
	return r, nil
}

func extractRecipientAndKey(args []rideType) (proto.Recipient, string, error) {
	if err := checkArgs(args, 2); err != nil {
		return proto.Recipient{}, "", err
	}
	r, err := extractRecipient(args[0])
	if err != nil {
		return proto.Recipient{}, "", err
	}
	key, ok := args[1].(rideString)
	if !ok {
		return proto.Recipient{}, "", errors.Errorf("unexpected argument '%s'", args[1].instanceOf())
	}
	return r, string(key), nil
}

func keyArg(args []rideType) (string, error) {
	if err := checkArgs(args, 1); err != nil {
		return "", err
	}
	key, ok := args[0].(rideString)
	if !ok {
		return "", errors.Errorf("unexpected key type '%s'", args[0].instanceOf())
	}
	return string(key), nil
}

func bytesOrStringArg(args []rideType) (rideByteVector, error) {
	if len(args) != 1 {
		return nil, errors.Errorf("%d is invalid number of arguments, expected 1", len(args))
	}
	if args[0] == nil {
		return nil, errors.Errorf("argument is empty")
	}
	switch a := args[0].(type) {
	case rideByteVector:
		return a, nil
	case rideString:
		return []byte(a), nil
	default:
		return nil, errors.Errorf("unexpected argument type '%s'", args[0].instanceOf())
	}
}

func digest(v rideType) (c1.Hash, error) {
	switch v.instanceOf() {
	case "NoAlg":
		return 0, nil
	case "Md5":
		return c1.MD5, nil
	case "Sha1":
		return c1.SHA1, nil
	case "Sha224":
		return c1.SHA224, nil
	case "Sha256":
		return c1.SHA256, nil
	case "Sha384":
		return c1.SHA384, nil
	case "Sha512":
		return c1.SHA512, nil
	case "Sha3224":
		return c1.SHA3_224, nil
	case "Sha3256":
		return c1.SHA3_256, nil
	case "Sha3384":
		return c1.SHA3_384, nil
	case "Sha3512":
		return c1.SHA3_512, nil
	default:
		return 0, errors.Errorf("unexpected argument type '%s'", v.instanceOf())
	}
}

func calcLeaseID(env environment, recipient proto.Recipient, amount, nonce rideInt) (rideByteVector, error) {
	pid, ok := env.txID().(rideByteVector)
	if !ok {
		return nil, errors.New("calcLeaseID: no parent transaction ID found")
	}
	d, err := crypto.NewDigestFromBytes(pid)
	if err != nil {
		return nil, errors.Wrap(err, "calcLeaseID")
	}
	id := proto.GenerateLeaseScriptActionID(recipient, int64(amount), int64(nonce), d)
	return id.Bytes(), nil
}

func calculateLeaseID(env environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 1); err != nil {
		return nil, errors.Wrap(err, "calculateLeaseID")
	}
	lease, ok := args[0].(rideLease)
	if !ok {
		return nil, errors.Errorf("calculateLeaseID: unexpected argument type '%s'", args[0])
	}
	recipient, err := recipientProperty(lease, recipientField)
	if err != nil {
		return nil, errors.Wrap(err, "calculateLeaseID")
	}
	return calcLeaseID(env, recipient, lease.amount, lease.nonce)
}

func simplifiedLease(env environment, args ...rideType) (rideType, error) {
	if err := checkArgs(args, 2); err != nil {
		return nil, errors.Wrap(err, "simplifiedLease")
	}
	rideLease, err := leaseConstructor(env, args[0], args[1], rideInt(0))
	if err != nil {
		return nil, errors.Wrap(err, "simplifiedLease")
	}
	return rideLease, nil
}

func fullLease(env environment, args ...rideType) (rideType, error) {
	rideLease, err := leaseConstructor(env, args...)
	if err != nil {
		return nil, errors.Wrap(err, "fullLease")
	}
	return rideLease, nil
}

// generationPeriod returns the tuple of the first and the last height of the generation period that contains
// the height, or unit if there is no such period. As in Scala, unit is returned for a height that does not fit
// into Int.
func generationPeriod(env environment, args ...rideType) (rideType, error) {
	const name = "generationPeriod"
	if err := checkArgs(args, 1); err != nil {
		return nil, errors.Wrap(err, name)
	}
	height, ok := args[0].(rideInt)
	if !ok {
		return nil, errors.Errorf("%s: unexpected argument type '%s'", name, args[0].instanceOf())
	}
	if height < 0 || height > math.MaxInt32 {
		return rideUnit{}, nil
	}
	start, end, ok, err := env.state().NewestGenerationPeriodOf(proto.Height(height))
	if err != nil {
		return nil, errors.Wrap(err, name)
	}
	if !ok {
		return rideUnit{}, nil
	}
	return tuple2{el1: scalaIntHeight(start), el2: scalaIntHeight(end)}, nil
}

// isCommittedGenerator reports whether the generator committed to generate blocks in the generation period that
// contains the height. As in Scala, false is returned for a height that does not fit into Int, and only the current
// and the next generation periods are answered.
func isCommittedGenerator(env environment, args ...rideType) (rideType, error) {
	const name = "isCommittedGenerator"
	if err := checkArgs(args, 2); err != nil {
		return nil, errors.Wrap(err, name)
	}
	var addr proto.WavesAddress
	switch arg0 := args[0].(type) {
	case rideAddress:
		addr = proto.WavesAddress(arg0)
	case rideAddressLike:
		if len(arg0) != proto.WavesAddressSize {
			// Scala compares the bytes, bytes of another length never match an address of a generator.
			return rideBoolean(false), nil
		}
		copy(addr[:], arg0)
	default:
		return nil, errors.Errorf("%s: unexpected argument type '%s'", name, args[0].instanceOf())
	}
	height, ok := args[1].(rideInt)
	if !ok {
		return nil, errors.Errorf("%s: unexpected argument type '%s'", name, args[1].instanceOf())
	}
	if height < 0 || height > math.MaxInt32 {
		return rideBoolean(false), nil
	}
	committed, err := env.state().NewestIsCommittedGenerator(addr, proto.Height(height))
	if err != nil {
		return nil, errors.Wrap(err, name)
	}
	return rideBoolean(committed), nil
}

// scalaIntHeight converts a height to the value Scala gets for it in a 32-bit Int: a height above the maximal Int
// wraps around to a negative value.
func scalaIntHeight(h proto.Height) rideInt {
	return rideInt(int32(uint32(h))) // #nosec G115: Truncation to 32 bits reproduces Scala Int overflow.
}
