package state

import (
	"crypto/mldsa"
	"errors"
	"fmt"
	"testing"

	"github.com/mr-tron/base58/base58"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/errs"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/compiler"
	"github.com/wavesplatform/gowaves/pkg/settings"
	"github.com/wavesplatform/gowaves/pkg/types"
)

// mlDSA44VerifierScript compiles the Ride V10 account verifier, which checks the first proof of a transaction
// with ML-DSA-44 against the given public key.
func mlDSA44VerifierScript(t *testing.T, pk *mldsa.PublicKey) []byte {
	src := fmt.Sprintf(`
		{-# STDLIB_VERSION 10 #-}
		{-# CONTENT_TYPE EXPRESSION #-}
		{-# SCRIPT_TYPE ACCOUNT #-}
		mlDsa44Verify(tx.bodyBytes, tx.proofs[0], base58'%s')`, base58.Encode(pk.Bytes()))
	script, compileErrs := compiler.Compile(src, false, true)
	require.NoError(t, errors.Join(compileErrs...))
	return script
}

// TestMLDSAAccountVerifier checks the account script call of a Ride V10 verifier, which checks the transaction
// proof with ML-DSA-44. TestMLDSAAccountVerifierAppendTx applies such transactions to the state.
func TestMLDSAAccountVerifier(t *testing.T) {
	sk, err := mldsa.GenerateKey(mldsa.MLDSA44())
	require.NoError(t, err)
	script := mlDSA44VerifierScript(t, sk.PublicKey())

	info := defaultCheckerInfo()
	info.rideV5Activated = true
	info.rideV6Activated = true
	to := createCheckerTestObjects(t, info)
	to.stor.activateSponsorship(t)
	to.stor.activateFeature(t, int16(settings.SmartAccounts))
	for _, f := range []settings.Feature{settings.Ride4DApps, settings.BlockV5, settings.RideV5, settings.RideV6,
		settings.BlockRewardDistribution, settings.LightNode, settings.DeterministicFinality, settings.ProvenInference} {
		to.stor.activateFeature(t, int16(f))
	}

	_, err = to.tc.checkSetScriptWithProofs(createSetScriptWithProofs(t, script), info)
	require.NoError(t, err)
	to.stor.setScript(t, testGlobal.senderInfo.pk, script, blockID0)

	scheme := to.stor.settings.AddressSchemeCharacter
	state := types.NewMockEnrichedSmartState(t)
	state.EXPECT().AddingBlockHeight().Return(info.blockchainHeight, nil).Maybe()
	sc, err := newScriptCaller(state, to.stor.entities, to.stor.settings)
	require.NoError(t, err)
	params := defaultAppendTxParams()
	params.checkerInfo = info
	params.blockV5Activated = true
	params.rideV5Activated = true
	params.rideV6Activated = true

	newTransfer := func() *proto.TransferWithProofs {
		return proto.NewUnsignedTransferWithProofs(2, testGlobal.senderInfo.pk, proto.NewOptionalAssetWaves(),
			proto.NewOptionalAssetWaves(), defaultTimestamp, defaultAmount, defaultFee,
			proto.NewRecipientFromAddress(testGlobal.recipientInfo.addr), []byte("ML-DSA"))
	}
	withProof := func(tx *proto.TransferWithProofs, proof []byte) *proto.TransferWithProofs {
		tx.Proofs = proto.NewProofs()
		tx.Proofs.Proofs = append(tx.Proofs.Proofs, proof)
		return tx
	}
	mlDSASignBody := func(t *testing.T, signer *mldsa.PrivateKey, tx *proto.TransferWithProofs) []byte {
		body, bErr := tx.BodyMarshalBinary(scheme)
		require.NoError(t, bErr)
		sig, sErr := signer.Sign(nil, body, nil)
		require.NoError(t, sErr)
		require.Len(t, sig, crypto.MLDSA44.SignatureSize())
		return sig
	}
	assertNotAllowed := func(t *testing.T, err error) {
		var notAllowed *errs.TransactionNotAllowedByScript
		assert.ErrorAs(t, err, &notAllowed)
	}

	t.Run("MatchingProof", func(t *testing.T) {
		tx := newTransfer()
		tx = withProof(tx, mlDSASignBody(t, sk, tx))
		assert.NoError(t, sc.callAccountScriptWithTx(tx, params))
	})
	t.Run("ProofOfAnotherKey", func(t *testing.T) {
		other, gErr := mldsa.GenerateKey(mldsa.MLDSA44())
		require.NoError(t, gErr)
		tx := newTransfer()
		tx = withProof(tx, mlDSASignBody(t, other, tx))
		assertNotAllowed(t, sc.callAccountScriptWithTx(tx, params))
	})
	t.Run("ProofOfAnotherTransaction", func(t *testing.T) {
		tx := newTransfer()
		sig := mlDSASignBody(t, sk, tx)
		tx.Amount++
		tx = withProof(tx, sig)
		assertNotAllowed(t, sc.callAccountScriptWithTx(tx, params))
	})
	t.Run("Ed25519Proof", func(t *testing.T) {
		tx := newTransfer()
		require.NoError(t, tx.Sign(scheme, testGlobal.senderInfo.sk))
		assertNotAllowed(t, sc.callAccountScriptWithTx(tx, params))
	})
}

// TestMLDSAAccountVerifierAppendTx mirrors Scala MlDsaAccountVerifierTest "account verifier checks transaction
// proofs with ML-DSA": with Ride V10 active the account sets a Ride V10 verifier by a set script transaction, then
// a transfer whose only proof is the 2420-byte ML-DSA-44 signature of its body bytes is applied.
func TestMLDSAAccountVerifierAppendTx(t *testing.T) {
	const (
		startBalance = 100 * proto.PriceConstant
		setScriptFee = 10 * FeeUnit
		amount       = 1
		// The fee of a transfer from a smart account, whose verifier is more complex than FreeVerifierComplexity,
		// and the fee for 2420 bytes of proofs after Ride V10 activation: (2420 - 1) / 1024 = 2 units.
		transferFee = (1+2)*FeeUnit + scriptExtraFee
	)
	sk, err := mldsa.GenerateKey(mldsa.MLDSA44())
	require.NoError(t, err)
	otherSK, err := mldsa.GenerateKey(mldsa.MLDSA44())
	require.NoError(t, err)
	sender, recipient := testGlobal.senderInfo, testGlobal.recipientInfo

	to := createInvokeApplierTestObjects(t)
	// Sponsorship takes effect right after the activation of the feature, so the minimal fee is checked.
	to.state.stor.sponsoredAssets.settings.SponsorshipSingleActivationPeriod = true
	for _, f := range []settings.Feature{settings.FeeSponsorship, settings.BlockV5, settings.RideV5, settings.RideV6,
		settings.BlockRewardDistribution, settings.LightNode, settings.DeterministicFinality} {
		to.activateFeature(t, int16(f))
	}
	to.activateRideV10(t)
	for _, addr := range []proto.WavesAddress{sender.addr, recipient.addr} {
		require.NoError(t, to.state.stor.balances.setWavesBalance(addr.ID(),
			wavesValue{profile: balanceProfile{Balance: startBalance}}, blockID0))
	}
	require.NoError(t, to.state.flush())
	to.state.reset()

	params := defaultAppendTxParams()
	params.checkerInfo.rideV5Activated = true
	params.checkerInfo.rideV6Activated = true
	params.blockV5Activated = true
	params.rideV5Activated = true
	params.rideV6Activated = true
	params.chans = launchVerifier(t.Context(), 1, proto.MainNetScheme)
	defer func() { require.NoError(t, params.chans.closeAndWait()) }()
	cleanup := to.state.appender.txHandler.sa.SetApplierInfo(
		newBlockSnapshotsApplierInfo(params.checkerInfo, proto.MainNetScheme))
	defer cleanup()

	setScript := proto.NewUnsignedSetScriptWithProofs(2, sender.pk, mlDSA44VerifierScript(t, sk.PublicKey()),
		setScriptFee, defaultTimestamp)
	require.NoError(t, setScript.Sign(proto.MainNetScheme, sender.sk))
	_, err = to.state.appender.appendTx(setScript, params)
	require.NoError(t, err)

	timestamp := defaultTimestamp
	mlDSASignedTransfer := func(t *testing.T, signer *mldsa.PrivateKey, version byte, fee uint64,
	) *proto.TransferWithProofs {
		timestamp++
		tx := proto.NewUnsignedTransferWithProofs(version, sender.pk, proto.NewOptionalAssetWaves(),
			proto.NewOptionalAssetWaves(), timestamp, amount, fee, proto.NewRecipientFromAddress(recipient.addr), nil)
		body, bErr := proto.MarshalTxBody(proto.MainNetScheme, tx)
		require.NoError(t, bErr)
		sig, sErr := signer.Sign(nil, body, nil)
		require.NoError(t, sErr)
		require.Len(t, sig, crypto.MLDSA44.SignatureSize())
		tx.Proofs = proto.NewProofs()
		tx.Proofs.Proofs = append(tx.Proofs.Proofs, sig)
		return tx
	}
	balance := func(t *testing.T, addr proto.WavesAddress) uint64 {
		b, bErr := to.state.NewestWavesBalance(proto.NewRecipientFromAddress(addr))
		require.NoError(t, bErr)
		return b
	}

	for _, version := range []byte{2, 3} { // Binary and protobuf body bytes.
		t.Run(fmt.Sprintf("TransferV%d", version), func(t *testing.T) {
			senderBefore, recipientBefore := balance(t, sender.addr), balance(t, recipient.addr)

			_, aErr := to.state.appender.appendTx(mlDSASignedTransfer(t, sk, version, transferFee-1), params)
			var feeErr *errs.FeeValidation
			require.ErrorAs(t, aErr, &feeErr)
			assert.ErrorContains(t, aErr, fmt.Sprintf("minimal value of %d WAVES", transferFee))

			_, aErr = to.state.appender.appendTx(mlDSASignedTransfer(t, otherSK, version, transferFee), params)
			var notAllowed *errs.TransactionNotAllowedByScript
			require.ErrorAs(t, aErr, &notAllowed)

			_, aErr = to.state.appender.appendTx(mlDSASignedTransfer(t, sk, version, transferFee), params)
			require.NoError(t, aErr)
			assert.Equal(t, senderBefore-amount-transferFee, balance(t, sender.addr))
			assert.Equal(t, recipientBefore+amount, balance(t, recipient.addr))
		})
	}
}
