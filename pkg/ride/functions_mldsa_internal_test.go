package ride

import (
	"bytes"
	"crypto/mldsa"
	"encoding/base64"
	stderrs "errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/ast"
	ridec "github.com/wavesplatform/gowaves/pkg/ride/compiler"
)

type mlDSARideTestCase struct {
	name       string
	id         string
	params     mldsa.Parameters
	fn         rideFunction
	complexity int
}

func mlDSARideTestCases() []mlDSARideTestCase {
	return []mlDSARideTestCase{
		{name: "mlDsa44Verify", id: "904", params: mldsa.MLDSA44(), fn: mlDsa44Verify, complexity: 250},
		{name: "mlDsa65Verify", id: "905", params: mldsa.MLDSA65(), fn: mlDsa65Verify, complexity: 350},
		{name: "mlDsa87Verify", id: "906", params: mldsa.MLDSA87(), fn: mlDsa87Verify, complexity: 450},
	}
}

// mlDSASign generates a fresh key pair of the given parameters and signs the message in pure mode
// with an empty context. It returns the signature and the encoded public key.
func mlDSASign(t testing.TB, params mldsa.Parameters, msg []byte) (rideByteVector, rideByteVector) {
	sk, err := mldsa.GenerateKey(params)
	require.NoError(t, err)
	sig, err := sk.Sign(nil, msg, nil)
	require.NoError(t, err)
	return sig, sk.PublicKey().Bytes()
}

func TestMLDSAVerifyNative(t *testing.T) {
	for _, tc := range mlDSARideTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			msg := rideByteVector{1, 2, 3}
			sig, pk := mlDSASign(t, tc.params, msg)
			require.Len(t, sig, tc.params.SignatureSize())
			require.Len(t, pk, tc.params.PublicKeySize())
			_, otherPK := mlDSASign(t, tc.params, msg)

			largest := bytes.Repeat([]byte{0xAB}, proto.MaxDataWithProofsBytes)
			largestSig, largestPK := mlDSASign(t, tc.params, largest)
			tooLarge := rideByteVector(append(slices.Clone(largest), 0xAB))
			tooLargeErr := fmt.Sprintf("%s: Invalid message size = %d bytes, must be not greater than 150 KB",
				tc.name, len(tooLarge))
			typeErr := func(position string) string {
				return fmt.Sprintf("%s: unexpected type 'Unit' of %s argument", tc.name, position)
			}
			reversed := slices.Clone(msg)
			slices.Reverse(reversed)
			alteredSig := slices.Clone(sig)
			alteredSig[len(alteredSig)/2] ^= 0x01

			for i, test := range []struct {
				name string
				args []rideType
				res  bool
				err  string
			}{
				{name: "valid", args: []rideType{msg, sig, pk}, res: true},
				{name: "reversed message", args: []rideType{reversed, sig, pk}},
				{name: "empty message", args: []rideType{rideByteVector{}, sig, pk}},
				{name: "altered signature", args: []rideType{msg, alteredSig, pk}},
				{name: "other public key", args: []rideType{msg, sig, otherPK}},
				{name: "signature shorter by one byte", args: []rideType{msg, sig[:len(sig)-1], pk}},
				{name: "signature longer by one byte", args: []rideType{msg, append(slices.Clone(sig), 0), pk}},
				{name: "public key shorter by one byte", args: []rideType{msg, sig, pk[:len(pk)-1]}},
				{name: "public key longer by one byte", args: []rideType{msg, sig, append(slices.Clone(pk), 0)}},
				{name: "empty signature and public key", args: []rideType{msg, rideByteVector{}, rideByteVector{}}},
				{name: "largest message", args: []rideType{rideByteVector(largest), largestSig, largestPK}, res: true},
				{name: "too large message", args: []rideType{tooLarge, largestSig, largestPK}, err: tooLargeErr},
				{
					name: "too large message is checked before sizes",
					args: []rideType{tooLarge, rideByteVector{}, rideByteVector{}},
					err:  tooLargeErr,
				},
				{name: "no arguments", args: []rideType{},
					err: tc.name + ": 0 is invalid number of arguments, expected 3"},
				{name: "two arguments", args: []rideType{msg, sig},
					err: tc.name + ": 2 is invalid number of arguments, expected 3"},
				{name: "four arguments", args: []rideType{msg, sig, pk, pk},
					err: tc.name + ": 4 is invalid number of arguments, expected 3"},
				{name: "nil argument", args: []rideType{msg, nil, pk}, err: tc.name + ": argument 2 is empty"},
				{name: "wrong message type", args: []rideType{rideUnit{}, sig, pk}, err: typeErr("first")},
				{name: "wrong signature type", args: []rideType{msg, rideUnit{}, pk}, err: typeErr("second")},
				{name: "wrong public key type", args: []rideType{msg, sig, rideUnit{}}, err: typeErr("third")},
				{name: "string message", args: []rideType{rideString("\x01\x02\x03"), sig, pk},
					err: tc.name + ": unexpected type 'String' of first argument"},
			} {
				t.Run(fmt.Sprintf("#%d: %s", i+1, test.name), func(t *testing.T) {
					r, err := tc.fn(nil, test.args...)
					if test.err != "" {
						assert.EqualError(t, err, test.err)
						assert.Nil(t, r)
						return
					}
					require.NoError(t, err)
					assert.Equal(t, rideBoolean(test.res), r)
				})
			}
		})
	}
}

func TestMLDSAVerifyRegisteredOnlyInV10(t *testing.T) {
	check9, err := selectFunctionChecker(ast.LibV9)
	require.NoError(t, err)
	check10, err := selectFunctionChecker(ast.LibV10)
	require.NoError(t, err)
	byID10, err := selectFunctions(ast.LibV10)
	require.NoError(t, err)
	names10, err := selectFunctionNameProvider(ast.LibV10)
	require.NoError(t, err)
	for _, tc := range mlDSARideTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := check9(tc.id)
			assert.False(t, ok, "function %s must be unknown in V9", tc.id)
			_, ok = _functions_map_V9[tc.id]
			assert.False(t, ok)
			_, ok = CatalogueV9[tc.id]
			assert.False(t, ok)

			idx, ok := check10(tc.id)
			require.True(t, ok, "function %s must be known in V10", tc.id)
			assert.Equal(t, tc.id, names10(int(idx)))
			assert.Equal(t, reflect.ValueOf(tc.fn).Pointer(), reflect.ValueOf(byID10(int(idx))).Pointer())
			assert.Equal(t, tc.complexity, CatalogueV10[tc.id])
			assert.Equal(t, tc.complexity, EvaluationCatalogueV10EvaluatorV1[tc.id])
			assert.Equal(t, tc.complexity, EvaluationCatalogueV10EvaluatorV2[tc.id])
		})
	}
}

// TestMLDSAVerifyRide mirrors Scala MlDsaTest: the functions verify raw keys and signatures starting in V10.
func TestMLDSAVerifyRide(t *testing.T) {
	const scriptTmpl = `
		{-# STDLIB_VERSION %d #-}
		{-# CONTENT_TYPE EXPRESSION #-}
		{-# SCRIPT_TYPE ACCOUNT #-}
		%s(base64'%s', base64'%s', base64'%s')`
	b64 := base64.StdEncoding.EncodeToString
	for _, tc := range mlDSARideTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			msg := []byte{1, 2, 3}
			sig, pk := mlDSASign(t, tc.params, msg)
			script := func(v ast.LibraryVersion, msg, sig, pk []byte) string {
				return fmt.Sprintf(scriptTmpl, v, tc.name, b64(msg), b64(sig), b64(pk))
			}
			eval := func(t *testing.T, msg, sig, pk []byte) bool {
				tree, errs := ridec.CompileToTree(script(ast.LibV10, msg, sig, pk))
				require.NoError(t, stderrs.Join(errs...))
				require.Equal(t, ast.LibV10, tree.LibVersion)
				env := newTestEnv(t).withProtobufTx().withLibVersion(tree.LibVersion).
					withComplexityLimit(2000).withRideV6Activated().toEnv()
				res, err := CallVerifier(env, tree)
				require.NoError(t, err)
				assert.Equal(t, tc.complexity, env.complexityCalculator().complexity())
				return res.Result()
			}

			_, errs := ridec.CompileToTree(script(ast.LibV9, msg, sig, pk))
			require.NotEmpty(t, errs, "%s must not compile in V9", tc.name)
			assert.ErrorContains(t, errs[0], "Undefined function '"+tc.name)

			reversed := slices.Clone(msg)
			slices.Reverse(reversed)
			assert.True(t, eval(t, msg, sig, pk), "valid call")
			assert.False(t, eval(t, reversed, sig, pk), "reversed message")
			assert.False(t, eval(t, msg, sig[:len(sig)-1], pk), "signature shorter by one byte")
			assert.False(t, eval(t, msg, sig, pk[:len(pk)-1]), "public key shorter by one byte")
		})
	}
}

func TestMLDSAVerifyEstimation(t *testing.T) {
	const (
		expressionTmpl = `
			{-# STDLIB_VERSION 10 #-}
			{-# CONTENT_TYPE EXPRESSION #-}
			{-# SCRIPT_TYPE ACCOUNT #-}
			%s(base16'01', base16'02', base16'03')`
		dAppTmpl = `
			{-# STDLIB_VERSION 10 #-}
			{-# CONTENT_TYPE DAPP #-}
			{-# SCRIPT_TYPE ACCOUNT #-}
			@Callable(i)
			func call() = {
				let res = %s(base16'01', base16'02', base16'03')
				[BooleanEntry("res", res)]
			}`
	)
	for _, tc := range mlDSARideTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			expression, errs := ridec.CompileToTree(fmt.Sprintf(expressionTmpl, tc.name))
			require.NoError(t, stderrs.Join(errs...))
			dApp, errs := ridec.CompileToTree(fmt.Sprintf(dAppTmpl, tc.name))
			require.NoError(t, stderrs.Join(errs...))
			for _, test := range []struct {
				estimator  int
				expression int
				dApp       int
			}{
				// The overheads are the same as for p256Verify, see TestSecP256Estimation and TestSecP256EstimationDApp.
				{estimator: 1, expression: tc.complexity + 3, dApp: tc.complexity + 26},
				{estimator: 2, expression: tc.complexity + 3, dApp: tc.complexity + 26},
				{estimator: 3, expression: tc.complexity + 3, dApp: tc.complexity + 9},
				{estimator: 4, expression: tc.complexity, dApp: tc.complexity + 3},
			} {
				t.Run(fmt.Sprintf("estimator V%d", test.estimator), func(t *testing.T) {
					e, err := EstimateTree(expression, test.estimator)
					require.NoError(t, err)
					assert.Empty(t, e.Functions)
					assert.Equal(t, test.expression, e.Estimation)
					assert.Equal(t, test.expression, e.Verifier)

					e, err = EstimateTree(dApp, test.estimator)
					require.NoError(t, err)
					assert.Zero(t, e.Verifier)
					assert.Equal(t, test.dApp, e.Estimation)
					assert.Equal(t, test.dApp, e.Functions["call"])
				})
			}
		})
	}
}

// TestTransactionObjectKeepsLongProofs checks that proofs longer than an Ed25519 signature, as ML-DSA signatures are,
// reach the Ride transaction object unchanged.
func TestTransactionObjectKeepsLongProofs(t *testing.T) {
	_, senderPK, err := crypto.GenerateKeyPair([]byte("sender"))
	require.NoError(t, err)
	recipient, err := proto.NewAddressFromPublicKey(proto.TestNetScheme, senderPK)
	require.NoError(t, err)
	sizes := []int{
		mldsa.MLDSA44().SignatureSize(),
		mldsa.MLDSA65().SignatureSize(),
		mldsa.MLDSA87().SignatureSize(),
		64,
		0,
	}
	tx := proto.NewUnsignedTransferWithProofs(3, senderPK, proto.NewOptionalAssetWaves(), proto.NewOptionalAssetWaves(),
		1, 1, 100000, proto.NewRecipientFromAddress(recipient), []byte("ML-DSA"))
	tx.Proofs = proto.NewProofs()
	for i, size := range sizes {
		tx.Proofs.Proofs = append(tx.Proofs.Proofs, bytes.Repeat([]byte{byte(i + 1)}, size))
	}
	require.NoError(t, tx.GenerateID(proto.TestNetScheme))
	for _, v := range []ast.LibraryVersion{ast.LibV9, ast.LibV10} {
		obj, oErr := transactionToObjectTestFn(t, v, tx)
		require.NoError(t, oErr)
		ps, pErr := obj.get(proofsField)
		require.NoError(t, pErr)
		list, ok := ps.(rideList)
		require.True(t, ok)
		require.Len(t, list, rideProofsCount)
		for i := range list {
			var expected rideByteVector
			if i < len(sizes) {
				expected = bytes.Repeat([]byte{byte(i + 1)}, sizes[i])
			}
			assert.Equal(t, expected, list[i], "proof %d", i)
		}
	}
}
