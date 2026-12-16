package state

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/compiler"
	"github.com/wavesplatform/gowaves/pkg/settings"
	"github.com/wavesplatform/gowaves/pkg/state/stateerr"
)

// hearthRegistry applies transactions to the Hearth collateral registry of Waves PR #4165
// (node/tests/src/test/resources/hearth/collateral.ride at commit 4b72d08fbc). It ports the helpers of
// Scala CollateralRegistrationTest: the registry account deploys and sets up the contract, the uploader account
// stores collateral in its data and invokes the registry. All transactions are in one block with the given timestamp.
type hearthRegistry struct {
	to        *invokeApplierTestObjects
	params    *appendTxParams
	dApp      *testWavesAddrData
	uploader  *testWavesAddrData
	timestamp uint64
}

const (
	hearthDataKey      = "crl"
	hearthSetScriptFee = proto.PriceConstant
	hearthSetupFee     = proto.PriceConstant + 10*FeeUnit // An issue and an invoke from the scripted registry.
	hearthDataFee      = 10 * FeeUnit
	hearthInvokeFee    = 5 * FeeUnit
)

func hearthFixture(t *testing.T, name string) []byte {
	b, err := os.ReadFile(filepath.Join("..", "crypto", "dcap", "testdata", "hearth", filepath.FromSlash(name)))
	require.NoError(t, err)
	return b
}

func hearthRegistryScript(t *testing.T) []byte {
	src, err := os.ReadFile(filepath.Join("..", "ride", "testData", "hearth", "collateral.ride"))
	require.NoError(t, err)
	script, errs := compiler.Compile(string(src), false, false)
	require.NoError(t, errors.Join(errs...))
	return script
}

func newHearthRegistry(t *testing.T, at time.Time) *hearthRegistry {
	const startBalance = 1000 * proto.PriceConstant
	to := createInvokeApplierTestObjects(t)
	to.state.stor.sponsoredAssets.settings.SponsorshipSingleActivationPeriod = true
	for _, f := range []settings.Feature{settings.DataTransaction, settings.FeeSponsorship, settings.BlockV5,
		settings.RideV5, settings.RideV6, settings.BlockRewardDistribution, settings.LightNode,
		settings.DeterministicFinality} {
		to.activateFeature(t, int16(f))
	}
	to.activateRideV10(t)
	dApp, uploader := testGlobal.recipientInfo, testGlobal.senderInfo
	for _, addr := range []proto.WavesAddress{dApp.addr, uploader.addr} {
		require.NoError(t, to.state.stor.balances.setWavesBalance(addr.ID(),
			wavesValue{profile: balanceProfile{Balance: startBalance}}, blockID0))
	}
	require.NoError(t, to.state.flush())
	to.state.reset()

	ts := uint64(at.UnixMilli())
	params := defaultAppendTxParams()
	params.checkerInfo.currentTimestamp = ts
	params.checkerInfo.parentTimestamp = ts - 1
	params.checkerInfo.rideV5Activated = true
	params.checkerInfo.rideV6Activated = true
	params.blockInfo.Timestamp = ts
	params.block.Timestamp = ts
	params.blockV5Activated = true
	params.rideV5Activated = true
	params.rideV6Activated = true
	params.chans = launchVerifier(t.Context(), 1, proto.MainNetScheme)
	cleanup := to.state.appender.txHandler.sa.SetApplierInfo(
		newBlockSnapshotsApplierInfo(params.checkerInfo, proto.MainNetScheme))
	t.Cleanup(func() {
		cleanup()
		assert.NoError(t, params.chans.closeAndWait())
	})
	return &hearthRegistry{to: to, params: params, dApp: dApp, uploader: uploader, timestamp: ts}
}

// nextTimestamp returns a unique timestamp for the next transaction, so that repeated transactions differ.
func (r *hearthRegistry) nextTimestamp() uint64 {
	r.timestamp++
	return r.timestamp
}

func (r *hearthRegistry) append(t *testing.T, tx proto.Transaction) error {
	t.Helper()
	_, err := r.to.state.appender.appendTx(tx, r.params)
	return err
}

// deploy installs the registry and sets it up with the given trust anchor.
func (r *hearthRegistry) deploy(t *testing.T, root []byte) {
	setScript := proto.NewUnsignedSetScriptWithProofs(2, r.dApp.pk, hearthRegistryScript(t), hearthSetScriptFee,
		r.nextTimestamp())
	require.NoError(t, setScript.Sign(proto.MainNetScheme, r.dApp.sk))
	require.NoError(t, r.append(t, setScript))
	emptyList := &proto.ListArgument{Items: proto.Arguments{}}
	setup := r.invokeTx(t, r.dApp, "setup", proto.Arguments{
		&proto.BinaryArgument{Value: root}, emptyList, emptyList, emptyList,
		proto.NewIntegerArgument(1000), proto.NewStringArgument(r.uploader.addr.String()),
	}, nil, hearthSetupFee)
	require.NoError(t, r.append(t, setup))
	r.requireBinary(t, "pki:root", root)
	asset := r.binary(t, "reserve:asset")
	assetID, err := crypto.NewDigestFromBytes(asset)
	require.NoError(t, err)
	balance, err := r.to.state.NewestAssetBalance(proto.NewRecipientFromAddress(r.uploader.addr), assetID)
	require.NoError(t, err)
	assert.Equal(t, uint64(1000), balance)
}

func (r *hearthRegistry) invokeTx(t *testing.T, sender *testWavesAddrData, name string, args proto.Arguments,
	payments proto.ScriptPayments, fee uint64,
) *proto.InvokeScriptWithProofs {
	tx := proto.NewUnsignedInvokeScriptWithProofs(2, sender.pk, proto.NewRecipientFromAddress(r.dApp.addr),
		proto.NewFunctionCall(name, args), payments, proto.NewOptionalAssetWaves(), fee, r.nextTimestamp())
	require.NoError(t, tx.Sign(proto.MainNetScheme, sender.sk))
	return tx
}

func (r *hearthRegistry) invoke(t *testing.T, name string, args ...proto.Argument) error {
	return r.append(t, r.invokeTx(t, r.uploader, name, args, nil, hearthInvokeFee))
}

// upload stores the value under the key in the data of the uploader account.
func (r *hearthRegistry) upload(t *testing.T, key string, value []byte) {
	tx := proto.NewUnsignedDataWithProofs(2, r.uploader.pk, hearthDataFee, r.nextTimestamp())
	require.NoError(t, tx.AppendEntry(&proto.BinaryDataEntry{Key: key, Value: value}))
	require.NoError(t, tx.Sign(proto.MainNetScheme, r.uploader.sk))
	require.NoError(t, r.append(t, tx))
}

// crlUpdate uploads the CRL and registers it with the callable and the leading arguments.
func (r *hearthRegistry) crlUpdate(t *testing.T, name string, crl []byte, args ...proto.Argument) error {
	r.upload(t, hearthDataKey, crl)
	args = append(args, proto.NewStringArgument(r.uploader.addr.String()), proto.NewStringArgument(hearthDataKey),
		proto.NewIntegerArgument(-1))
	return r.invoke(t, name, args...)
}

func (r *hearthRegistry) rootUpdate(t *testing.T, crl []byte) error {
	return r.crlUpdate(t, "registerRootCrl", crl)
}

func (r *hearthRegistry) issuerUpdate(t *testing.T, role string, cert []byte) error {
	return r.invoke(t, "registerIssuer", proto.NewStringArgument(role), &proto.BinaryArgument{Value: cert})
}

// signedUpdate uploads the PCS collateral body and registers it with the signature of the TCB signer.
func (r *hearthRegistry) signedUpdate(t *testing.T, kind int64, key string, body, signer, signature []byte) error {
	r.upload(t, key, body)
	signerID := sha256.Sum256(signer)
	return r.invoke(t, "registerSignedCollateral", proto.NewIntegerArgument(kind),
		proto.NewStringArgument(r.uploader.addr.String()), proto.NewStringArgument(key),
		&proto.BinaryArgument{Value: signerID[:]}, &proto.BinaryArgument{Value: signature})
}

func (r *hearthRegistry) entry(t *testing.T, key string) proto.DataEntry {
	e, err := r.to.state.RetrieveNewestEntry(proto.NewRecipientFromAddress(r.dApp.addr), key)
	require.NoError(t, err, key)
	return e
}

func (r *hearthRegistry) binary(t *testing.T, key string) []byte {
	e, ok := r.entry(t, key).(*proto.BinaryDataEntry)
	require.True(t, ok, "entry %q is not binary", key)
	return e.Value
}

func (r *hearthRegistry) requireBinary(t *testing.T, key string, expected []byte) {
	assert.Equal(t, expected, r.binary(t, key), key)
}

func (r *hearthRegistry) requireInteger(t *testing.T, key string, expected int64) {
	e, ok := r.entry(t, key).(*proto.IntegerDataEntry)
	require.True(t, ok, "entry %q is not an integer", key)
	assert.Equal(t, expected, e.Value, key)
}

func (r *hearthRegistry) requireNoEntry(t *testing.T, key string) {
	_, err := r.to.state.RetrieveNewestEntry(proto.NewRecipientFromAddress(r.dApp.addr), key)
	assert.True(t, stateerr.IsNotFound(err), "entry %q: %v", key, err) // The entry is missing or deleted.
}

func mustParseTime(t *testing.T, value string) time.Time {
	ts, err := time.Parse(time.RFC3339, value)
	require.NoError(t, err)
	return ts
}

// TestHearthRegistryRootCRL ports "registers an Intel root CRL, accepts a retry and rejects a modified signature"
// of Scala CollateralRegistrationTest.
func TestHearthRegistryRootCRL(t *testing.T) {
	crl, err := os.ReadFile(filepath.Join("..", "crypto", "testdata", "IntelSGXRootCA.der"))
	require.NoError(t, err)
	expiry := mustParseTime(t, "2026-04-03T11:21:57Z").UnixMilli()

	r := newHearthRegistry(t, mustParseTime(t, "2026-01-27T00:00:00Z"))
	r.deploy(t, hearthFixture(t, "intel-root.der"))

	require.NoError(t, r.rootUpdate(t, crl))
	r.requireBinary(t, "rootCrl", crl)
	r.requireInteger(t, "rootCrlExpiry", expiry)
	require.NoError(t, r.rootUpdate(t, crl))

	dAppBalance, err := r.to.state.NewestWavesBalance(proto.NewRecipientFromAddress(r.dApp.addr))
	require.NoError(t, err)
	paidRetry := r.invokeTx(t, r.uploader, "registerRootCrl", proto.Arguments{
		proto.NewStringArgument(r.uploader.addr.String()), proto.NewStringArgument(hearthDataKey),
		proto.NewIntegerArgument(-1),
	}, proto.ScriptPayments{{Amount: proto.PriceConstant, Asset: proto.NewOptionalAssetWaves()}}, hearthInvokeFee)
	assert.ErrorContains(t, r.append(t, paidRetry), "This callable does not accept payments")
	balance, err := r.to.state.NewestWavesBalance(proto.NewRecipientFromAddress(r.dApp.addr))
	require.NoError(t, err)
	assert.Equal(t, dAppBalance, balance)

	corrupt := append([]byte(nil), crl...)
	corrupt[len(corrupt)-1] ^= 1
	assert.ErrorContains(t, r.rootUpdate(t, corrupt), "CRL validation failed")
	r.requireBinary(t, "rootCrl", crl)
}

// TestHearthRegistryPCSCollateral registers the synthetic StartBoost PKI of Scala CollateralRegistrationTest:
// the root CRL, the TCB signer, the TCB Info, which is longer than 4096 bytes and is stored by a reentrant
// invocation, and the QE Identity.
func TestHearthRegistryPCSCollateral(t *testing.T) {
	artifact := func(name string) []byte { return hearthFixture(t, "startboost/"+name) }
	r := newHearthRegistry(t, mustParseTime(t, "2026-11-24T00:00:00Z"))
	r.deploy(t, artifact("root.der"))

	signer := artifact("signer.der")
	tcb, tcbSig := artifact("tcb.json"), artifact("tcb.sig")
	qe, qeSig := artifact("qe.json"), artifact("qe.sig")
	require.Greater(t, len(tcb), 4096)
	require.LessOrEqual(t, len(qe), 4096)

	assert.ErrorContains(t, r.issuerUpdate(t, "tcbSigning", signer), "Root CRL is required")
	require.NoError(t, r.rootUpdate(t, artifact("root-crl.der")))
	assert.ErrorContains(t, r.signedUpdate(t, 0, "tcb", tcb, signer, tcbSig), "TCB signer is required")
	require.NoError(t, r.issuerUpdate(t, "tcbSigning", signer))
	signerID := sha256.Sum256(signer)
	r.requireBinary(t, "issuer:tcbSigning:"+hex.EncodeToString(signerID[:]), signer)

	modified := append([]byte(nil), tcbSig...)
	modified[len(modified)-1] ^= 1
	assert.ErrorContains(t, r.signedUpdate(t, 0, "tcb", tcb, signer, modified), "Invalid PCS collateral signature")

	require.NoError(t, r.signedUpdate(t, 0, "tcb", tcb, signer, tcbSig))
	const tcbPrefix = "tcbInfo:b0c06f000000"
	r.requireBinary(t, tcbPrefix+":head", tcb[:4096])
	r.requireBinary(t, tcbPrefix+":tail", tcb[4096:])
	tcbDigest := sha256.Sum256(tcb)
	r.requireBinary(t, tcbPrefix+":hash", tcbDigest[:])
	r.requireBinary(t, tcbPrefix+":signature:"+hex.EncodeToString(tcbDigest[:])+":"+hex.EncodeToString(signerID[:]),
		tcbSig)
	require.NoError(t, r.signedUpdate(t, 0, "tcb", tcb, signer, tcbSig)) // A retry changes nothing.

	require.NoError(t, r.signedUpdate(t, 1, "qe", qe, signer, qeSig))
	r.requireBinary(t, "qeIdentity:tail", qe)
	r.requireNoEntry(t, "qeIdentity:head")
	qeDigest := sha256.Sum256(qe)
	r.requireBinary(t, "qeIdentity:hash", qeDigest[:])
}

// TestHearthRegistryStalePCSCollateral ports the PCS collateral cases of "rejects conflicting CRLs and stale,
// conflicting or expired PCS collateral" of Scala CollateralRegistrationTest.
func TestHearthRegistryStalePCSCollateral(t *testing.T) {
	replay := func(name string) []byte { return hearthFixture(t, "pcs-replay/"+name) }
	r := newHearthRegistry(t, mustParseTime(t, "2026-11-28T00:00:00Z"))
	r.deploy(t, replay("root.der"))
	signer := replay("signer.der")
	register := func(name string) error {
		return r.signedUpdate(t, 0, "tcb", replay(name+".body.json"), signer, replay(name+".sig"))
	}

	require.NoError(t, r.rootUpdate(t, replay("root-crl.der")))
	assert.ErrorContains(t, r.rootUpdate(t, replay("root-crl-conflict.der")), "conflicting CRL")
	require.NoError(t, r.issuerUpdate(t, "tcbSigning", signer))
	require.NoError(t, register("current"))
	assert.ErrorContains(t, register("stale-number"), "Stale PCS collateral")
	assert.ErrorContains(t, register("stale-issue"), "Stale PCS collateral")
	assert.ErrorContains(t, register("conflict"), "Conflicting PCS collateral")
	assert.ErrorContains(t, register("expired"), "PCS collateral is outside its validity window")
	require.NoError(t, register("current"))
	const prefix = "tcbInfo:b0c06f000000"
	stored := append(r.binary(t, prefix+":head"), r.binary(t, prefix+":tail")...)
	assert.Equal(t, replay("current.body.json"), stored)
}

// TestGenerationPeriodFunctionsInInvoke evaluates generationPeriod and isCommittedGenerator in invocations applied
// by the transaction appender, so the functions read the real state through the wrapped state of the invocation.
func TestGenerationPeriodFunctionsInInvoke(t *testing.T) {
	const src = `
{-# STDLIB_VERSION 10 #-}
{-# CONTENT_TYPE DAPP #-}
{-# SCRIPT_TYPE ACCOUNT #-}

@Callable(i)
func check(h: Int) = {
  let p = generationPeriod(h)
  let start = if (isDefined(p)) then p.value()._1 else -1
  let end = if (isDefined(p)) then p.value()._2 else -1
  [IntegerEntry("start", start), IntegerEntry("end", end),
   BooleanEntry("committed", isCommittedGenerator(i.caller, h))]
}
`
	r := newHearthRegistry(t, mustParseTime(t, "2026-11-24T00:00:00Z"))
	script, errs := compiler.Compile(src, false, false)
	require.NoError(t, errors.Join(errs...))
	setScript := proto.NewUnsignedSetScriptWithProofs(2, r.dApp.pk, script, hearthSetScriptFee, r.nextTimestamp())
	require.NoError(t, setScript.Sign(proto.MainNetScheme, r.dApp.sk))
	require.NoError(t, r.append(t, setScript))

	// Feature DeterministicFinality is active from height 1, so the current period is [1, 1 + n].
	n := r.to.state.settings.GenerationPeriod
	blockHeight, err := r.to.state.AddingBlockHeight()
	require.NoError(t, err)
	require.LessOrEqual(t, blockHeight, 1+n)
	nextStart := int64(2 + n)
	cm := generateCommitments(t, 1)[0]
	require.NoError(t, r.to.state.stor.commitments.store(1, r.uploader.pk, cm.EndorserPK, generateRandomDigest(t),
		blockID0))
	require.NoError(t, r.to.state.flush())
	r.to.state.reset()

	check := func(sender *testWavesAddrData, h int64) (int64, int64, bool) {
		tx := r.invokeTx(t, sender, "check", proto.Arguments{proto.NewIntegerArgument(h)}, nil, hearthInvokeFee)
		require.NoError(t, r.append(t, tx))
		start, ok := r.entry(t, "start").(*proto.IntegerDataEntry)
		require.True(t, ok)
		end, ok := r.entry(t, "end").(*proto.IntegerDataEntry)
		require.True(t, ok)
		committed, ok := r.entry(t, "committed").(*proto.BooleanDataEntry)
		require.True(t, ok)
		return start.Value, end.Value, committed.Value
	}
	for _, test := range []struct {
		name      string
		sender    *testWavesAddrData
		height    int64
		start     int64
		end       int64
		committed bool
	}{
		{"committed generator, current period", r.uploader, 1, 1, int64(1 + n), true},
		{"committed generator, last height of current period", r.uploader, int64(1 + n), 1, int64(1 + n), true},
		{"another address", r.dApp, 1, 1, int64(1 + n), false},
		{"next period without commitments", r.uploader, nextStart, nextStart, nextStart + int64(n) - 1, false},
		{"zero height", r.uploader, 0, -1, -1, false},
		{"minus one", r.uploader, -1, -1, -1, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			start, end, committed := check(test.sender, test.height)
			assert.Equal(t, test.start, start)
			assert.Equal(t, test.end, end)
			assert.Equal(t, test.committed, committed)
		})
	}
}
