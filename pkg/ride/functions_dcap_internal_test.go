package ride

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	stded25519 "crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	stderrs "errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/ride/ast"
	ridec "github.com/wavesplatform/gowaves/pkg/ride/compiler"
)

// Tests of the Ride V10 functions tdxQuoteCollateralKeys (907), verifyTdxQuote (908), ed25519Verify (909),
// parseDstackMrConfig (910), validateX509Crl (911), dcapIssuerRole (912), parseDcapCollateralMetadata (913) and
// validateCertificateChainOffline (914). The native tests of 907 and 908 are in functions_tdx_internal_test.go.
// The rules behind the results are tested in pkg/crypto and pkg/crypto/dcap; these tests cover the size limits,
// the arguments, the result types and the registration.

// The size limits of the items of validateCertificateChainOffline, checked by crypto.ValidateCertificateChainOffline.
const (
	maxChainCertificateSize = 4096
	maxChainCRLSize         = 32768
)

type dcapRideFunction struct {
	name       string
	id         string
	fn         rideFunction
	complexity int
}

func dcapRideFunctions() []dcapRideFunction {
	return []dcapRideFunction{
		{name: "tdxQuoteCollateralKeys", id: "907", fn: tdxQuoteCollateralKeys, complexity: 1000},
		{name: "verifyTdxQuote", id: "908", fn: verifyTdxQuote, complexity: 3000},
		{name: "ed25519Verify", id: "909", fn: ed25519Verify, complexity: 500},
		{name: "parseDstackMrConfig", id: "910", fn: parseDstackMrConfig, complexity: 500},
		{name: "validateX509Crl", id: "911", fn: validateX509Crl, complexity: 500},
		{name: "dcapIssuerRole", id: "912", fn: dcapIssuerRole, complexity: 100},
		{name: "parseDcapCollateralMetadata", id: "913", fn: parseDcapCollateralMetadata, complexity: 500},
		{name: "validateCertificateChainOffline", id: "914", fn: validateCertificateChainOffline, complexity: 43},
	}
}

func readHearthTestdata(tb testing.TB, path string) rideByteVector {
	tb.Helper()
	b, err := os.ReadFile(filepath.Join("..", "crypto", "dcap", "testdata", "hearth", filepath.FromSlash(path)))
	require.NoError(tb, err)
	return b
}

func dcapTestMillis(year int, month time.Month, day int) rideInt {
	return rideInt(time.Date(year, month, day, 0, 0, 0, 0, time.UTC).UnixMilli())
}

// dcapTestTime is a time inside the validity of the generated certificates and CRLs.
func dcapTestTime() rideInt { return dcapTestMillis(2026, time.December, 15) }

// dcapFixtureTime is a time inside the validity of the dstack-v3 fixtures.
func dcapFixtureTime() rideInt { return dcapTestMillis(2026, time.December, 11) }

// dcapTestPadding is a non-critical extension of an unknown type that brings a certificate or CRL to the size
// a test needs.
func dcapTestPadding(tb testing.TB, n int) pkix.Extension {
	tb.Helper()
	v, err := asn1.Marshal(make([]byte, n))
	require.NoError(tb, err)
	return pkix.Extension{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 1}, Value: v}
}

// sizedDER calls build with a growing padding extension until the result has exactly size bytes. With size 0
// it builds without padding. The ECDSA signature changes its length by a byte or two from call to call, so
// a few attempts may be needed.
func sizedDER(tb testing.TB, size int, build func(padding []pkix.Extension) []byte) []byte {
	tb.Helper()
	if size == 0 {
		return build(nil)
	}
	const attempts = 100
	pad := 1
	for range attempts {
		der := build([]pkix.Extension{dcapTestPadding(tb, pad)})
		if len(der) == size {
			return der
		}
		pad = max(1, pad+size-len(der))
	}
	require.FailNow(tb, "failed to build DER of the requested size", "size %d", size)
	return nil
}

type dcapTestIssuer struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func (i *dcapTestIssuer) der() rideByteVector { return i.cert.Raw }

func newDCAPTestKey(tb testing.TB) *ecdsa.PrivateKey {
	tb.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(tb, err)
	return key
}

// dcapTestCertificate issues a certificate of the template, of exactly size bytes unless size is 0, with
// a fresh P-256 key. A nil parent makes it self-signed.
func dcapTestCertificate(tb testing.TB, tmpl *x509.Certificate, parent *dcapTestIssuer, size int) *dcapTestIssuer {
	tb.Helper()
	key := newDCAPTestKey(tb)
	der := sizedDER(tb, size, func(padding []pkix.Extension) []byte {
		t := *tmpl
		t.ExtraExtensions = padding
		parentCert, signer := &t, key
		if parent != nil {
			parentCert, signer = parent.cert, parent.key
		}
		der, err := x509.CreateCertificate(rand.Reader, &t, parentCert, key.Public(), signer)
		require.NoError(tb, err)
		return der
	})
	cert, err := x509.ParseCertificate(der)
	require.NoError(tb, err)
	return &dcapTestIssuer{cert: cert, key: key}
}

func dcapTestCATemplate(serial int64, cn string) *x509.Certificate {
	return &x509.Certificate{
		SerialNumber:          big.NewInt(serial),
		Subject:               pkix.Name{CommonName: cn, Organization: []string{"Gowaves Test"}},
		NotBefore:             time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Date(2028, time.January, 1, 0, 0, 0, 0, time.UTC),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
}

func dcapTestLeafTemplate(serial int64, cn string) *x509.Certificate {
	return &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: cn, Organization: []string{"Gowaves Test"}},
		NotBefore:    time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2028, time.January, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
}

// dcapTestTCBSignerTemplate is an Intel SGX TCB Signing certificate as dcapIssuerRole expects it, with the common
// name first in DER order.
func dcapTestTCBSignerTemplate(tb testing.TB) *x509.Certificate {
	tb.Helper()
	var rdns pkix.RDNSequence
	for _, a := range []struct {
		oid   asn1.ObjectIdentifier
		value string
	}{
		{asn1.ObjectIdentifier{2, 5, 4, 3}, "Intel SGX TCB Signing"},
		{asn1.ObjectIdentifier{2, 5, 4, 10}, "Intel Corporation"},
		{asn1.ObjectIdentifier{2, 5, 4, 7}, "Santa Clara"},
		{asn1.ObjectIdentifier{2, 5, 4, 8}, "CA"},
		{asn1.ObjectIdentifier{2, 5, 4, 6}, "US"},
	} {
		rdns = append(rdns, pkix.RelativeDistinguishedNameSET{{Type: a.oid, Value: a.value}})
	}
	name, err := asn1.Marshal(rdns)
	require.NoError(tb, err)
	tmpl := dcapTestLeafTemplate(1, "")
	tmpl.RawSubject = name
	return tmpl
}

// dcapTestCRL issues an empty CRL with number 1, valid in December 2026, of exactly size bytes unless size is 0.
func dcapTestCRL(tb testing.TB, issuer *dcapTestIssuer, size int) rideByteVector {
	tb.Helper()
	return sizedDER(tb, size, func(padding []pkix.Extension) []byte {
		der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
			Number:          big.NewInt(1),
			ThisUpdate:      time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC),
			NextUpdate:      time.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC),
			ExtraExtensions: padding,
		}, issuer.cert, issuer.key)
		require.NoError(tb, err)
		return der
	})
}

// dcapTestChain builds a chain of n certificates, leaf first and root last, each of certSize bytes, with the CRLs
// of crlSize bytes, all valid at dcapTestTime.
func dcapTestChain(tb testing.TB, n, certSize, crlSize int) (rideList, rideList) {
	tb.Helper()
	issuers := make([]*dcapTestIssuer, n)
	issuers[n-1] = dcapTestCertificate(tb, dcapTestCATemplate(1, "Test Root"), nil, certSize)
	for i := n - 2; i >= 0; i-- {
		tmpl := dcapTestCATemplate(int64(n-i), fmt.Sprintf("Test CA %d", i))
		if i == 0 {
			tmpl = dcapTestLeafTemplate(int64(n), "Test Leaf")
		}
		issuers[i] = dcapTestCertificate(tb, tmpl, issuers[i+1], certSize)
	}
	certs := make(rideList, n)
	crls := make(rideList, n-1)
	for i, c := range issuers {
		certs[i] = c.der()
		if i > 0 {
			crls[i-1] = dcapTestCRL(tb, c, crlSize)
		}
	}
	return certs, crls
}

// dcapTestRawKey returns the leaf key as validateCertificateChainOffline returns it: the coordinates X || Y.
func dcapTestRawKey(tb testing.TB, der []byte) rideByteVector {
	tb.Helper()
	cert, err := x509.ParseCertificate(der)
	require.NoError(tb, err)
	pk, ok := cert.PublicKey.(*ecdsa.PublicKey)
	require.True(tb, ok)
	raw, err := pk.Bytes()
	require.NoError(tb, err)
	return raw[1:]
}

// settlementVector returns the public key, message and signature of settlement-vector.hex.
func settlementVector(tb testing.TB) (rideByteVector, rideByteVector, rideByteVector) {
	tb.Helper()
	var lines []rideByteVector
	sc := bufio.NewScanner(bytes.NewReader(readHearthTestdata(tb, "settlement-vector.hex")))
	for sc.Scan() {
		b, err := hex.DecodeString(sc.Text())
		require.NoError(tb, err)
		lines = append(lines, b)
	}
	require.NoError(tb, sc.Err())
	require.Len(tb, lines, 3)
	return lines[0], lines[1], lines[2]
}

// ed25519TestSign signs the message with a fresh key. A signature by the RFC 8032 signing algorithm is valid under
// the cofactored rule too.
func ed25519TestSign(tb testing.TB, msg []byte) (rideByteVector, rideByteVector) {
	tb.Helper()
	pk, sk, err := stded25519.GenerateKey(rand.Reader)
	require.NoError(tb, err)
	return stded25519.Sign(sk, msg), rideByteVector(pk)
}

type dcapNativeCase struct {
	name string
	args []rideType
	res  rideType
	err  string // Exact error message.
	has  string // Part of the error message, for the errors from the crypto packages.
}

func runDCAPNativeCases(t *testing.T, fn rideFunction, cases []dcapNativeCase) {
	for i, tc := range cases {
		t.Run(fmt.Sprintf("#%d: %s", i+1, tc.name), func(t *testing.T) {
			r, err := fn(nil, tc.args...)
			switch {
			case tc.err != "":
				assert.EqualError(t, err, tc.err)
				assert.Nil(t, r)
			case tc.has != "":
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.has)
				assert.Nil(t, r)
			default:
				require.NoError(t, err)
				assert.Equal(t, tc.res, r)
			}
		})
	}
}

// dcapArgumentCases are the cases of a wrong argument count and of wrong argument types.
func dcapArgumentCases(name string, valid []rideType) []dcapNativeCase {
	positions := []string{"first", "second", "third", "fourth", "fifth", "sixth", "seventh"}
	n := len(valid)
	cases := []dcapNativeCase{
		{name: "no arguments", args: []rideType{},
			err: fmt.Sprintf("%s: 0 is invalid number of arguments, expected %d", name, n)},
		{name: "one argument fewer", args: valid[:n-1],
			err: fmt.Sprintf("%s: %d is invalid number of arguments, expected %d", name, n-1, n)},
		{name: "one argument more", args: append(slices.Clone(valid), rideUnit{}),
			err: fmt.Sprintf("%s: %d is invalid number of arguments, expected %d", name, n+1, n)},
	}
	if n == 0 {
		return cases
	}
	cases = append(cases, dcapNativeCase{name: "nil argument", args: append([]rideType{nil}, valid[1:]...),
		err: name + ": argument 1 is empty"})
	for i := range valid {
		args := slices.Clone(valid)
		args[i] = rideUnit{}
		position := "argument"
		if n > 1 {
			position = positions[i] + " argument"
		}
		cases = append(cases, dcapNativeCase{name: "Unit as " + position, args: args,
			err: fmt.Sprintf("%s: unexpected type 'Unit' of %s", name, position)})
	}
	return cases
}

func TestEd25519VerifyNative(t *testing.T) {
	pk, msg, sig := settlementVector(t)
	largest := repeatedBytes(maxEd25519MessageSize)
	largestSig, largestPK := ed25519TestSign(t, largest)
	tooLarge := append(slices.Clone(largest), 0xAB)
	tooLargeSig, tooLargePK := ed25519TestSign(t, tooLarge)
	alteredSig := slices.Clone(sig)
	alteredSig[10] ^= 0x01
	otherSig, otherPK := ed25519TestSign(t, msg)
	emptySig, emptyPK := ed25519TestSign(t, nil)
	cases := []dcapNativeCase{
		{name: "settlement vector", args: []rideType{msg, sig, pk}, res: rideBoolean(true)},
		{name: "other valid key and signature", args: []rideType{msg, otherSig, otherPK}, res: rideBoolean(true)},
		{name: "empty message", args: []rideType{rideByteVector{}, emptySig, emptyPK}, res: rideBoolean(true)},
		{name: "altered signature", args: []rideType{msg, alteredSig, pk}, res: rideBoolean(false)},
		{name: "other public key", args: []rideType{msg, sig, otherPK}, res: rideBoolean(false)},
		{name: "altered message", args: []rideType{msg[1:], sig, pk}, res: rideBoolean(false)},
		{name: "largest message", args: []rideType{largest, largestSig, largestPK}, res: rideBoolean(true)},
		{name: "too large message", args: []rideType{tooLarge, tooLargeSig, tooLargePK}, res: rideBoolean(false)},
		{name: "signature shorter by one byte", args: []rideType{msg, sig[:63], pk}, res: rideBoolean(false)},
		{name: "signature longer by one byte", args: []rideType{msg, append(slices.Clone(sig), 0), pk},
			res: rideBoolean(false)},
		{name: "public key shorter by one byte", args: []rideType{msg, sig, pk[:31]}, res: rideBoolean(false)},
		{name: "public key longer by one byte", args: []rideType{msg, sig, append(slices.Clone(pk), 0)},
			res: rideBoolean(false)},
		{name: "empty signature and public key", args: []rideType{msg, rideByteVector{}, rideByteVector{}},
			res: rideBoolean(false)},
		{name: "string message", args: []rideType{rideString(msg), sig, pk},
			err: "ed25519Verify: unexpected type 'String' of first argument"},
	}
	cases = append(cases, dcapArgumentCases("ed25519Verify", []rideType{msg, sig, pk})...)
	runDCAPNativeCases(t, ed25519Verify, cases)
}

func TestParseDstackMrConfigNative(t *testing.T) {
	doc := readHearthTestdata(t, "devnet/mr-config.json")
	compose := rideByteVector(bytes.Repeat([]byte{0x01}, 32))
	devnet := tuple2{el1: compose, el2: rideByteVector{0x02}}
	// JSON allows trailing white space, so padding with spaces keeps the document valid.
	largest := append(slices.Clone(doc), bytes.Repeat([]byte{' '}, maxDstackMrConfigSize-len(doc))...)
	tooLarge := append(slices.Clone(largest), ' ')
	dstackKMS, err := hex.DecodeString("3059301306072a8648ce3d020106082a8648ce3d03010703420004e8e325a477b0bf22800dc9" +
		"27a46c68638938d283fe73d1f9028eeac7028193f3470122193875f598b7addc503e534712ab437b4120776bbac32ddf8897f844ee")
	require.NoError(t, err)
	dstackCompose, err := hex.DecodeString("a9f41f87d4e170e377c3b11d63d30ec41491d074279d6ecd891de0036b5871d1")
	require.NoError(t, err)
	cases := []dcapNativeCase{
		{name: "devnet", args: []rideType{doc}, res: devnet},
		{name: "dstack-v3 a", args: []rideType{readHearthTestdata(t, "dstack-v3/a.mr-config.json")},
			res: tuple2{el1: rideByteVector(dstackCompose), el2: rideByteVector(dstackKMS)}},
		{name: "largest document", args: []rideType{largest}, res: devnet},
		{name: "too large document", args: []rideType{tooLarge},
			err: "parseDstackMrConfig: Dstack MR config exceeds 1024 bytes"},
		{name: "empty document", args: []rideType{rideByteVector{}},
			err: "parseDstackMrConfig: expected a dstack MR config object with seven fields"},
		{name: "not a document", args: []rideType{rideByteVector("[]")},
			err: "parseDstackMrConfig: expected a dstack MR config object with seven fields"},
		{name: "string argument", args: []rideType{rideString(doc)},
			err: "parseDstackMrConfig: unexpected type 'String' of argument"},
	}
	cases = append(cases, dcapArgumentCases("parseDstackMrConfig", []rideType{doc})...)
	runDCAPNativeCases(t, parseDstackMrConfig, cases)
}

func TestValidateX509CrlNative(t *testing.T) {
	crl := readHearthTestdata(t, "dstack-v3/root-crl.der")
	root := readHearthTestdata(t, "dstack-v3/root.der")
	ts := dcapFixtureTime()
	fixture := tuple3{el1: rideBigInt{v: big.NewInt(1)}, el2: rideInt(1803647040000), el3: rideInt(1772111040000)}

	largestIssuer := dcapTestCertificate(t, dcapTestCATemplate(1, "Test Root"), nil, maxX509CRLFunctionInputSize)
	largestCRL := dcapTestCRL(t, largestIssuer, maxX509CRLFunctionInputSize)
	require.Len(t, largestIssuer.der(), maxX509CRLFunctionInputSize)
	require.Len(t, largestCRL, maxX509CRLFunctionInputSize)
	generated := tuple3{
		el1: rideBigInt{v: big.NewInt(1)},
		el2: dcapTestMillis(2026, time.December, 31),
		el3: dcapTestMillis(2026, time.December, 1),
	}
	tooLargeErr := "validateX509Crl: CRL or issuer certificate exceeds 32768 bytes"
	cases := []dcapNativeCase{
		{name: "dstack-v3 root CRL", args: []rideType{crl, root, ts}, res: fixture},
		{name: "at nextUpdate", args: []rideType{crl, root, rideInt(1803647040000)}, res: fixture},
		{name: "after nextUpdate", args: []rideType{crl, root, rideInt(1803647040001)},
			err: "validateX509Crl: CRL is outside its validity window"},
		{name: "before thisUpdate", args: []rideType{crl, root, rideInt(1772111039999)},
			err: "validateX509Crl: CRL is outside its validity window"},
		{name: "wrong issuer", args: []rideType{crl, readHearthTestdata(t, "devnet/root.der"), ts},
			err: "validateX509Crl: CRL issuer does not match the certificate"},
		{name: "trailing byte", args: []rideType{append(slices.Clone(crl), 0), root, ts},
			err: "validateX509Crl: expected one DER CRL"},
		{name: "without CRL number", args: []rideType{readHearthTestdata(t, "crl-without-number.der"),
			readHearthTestdata(t, "crl-without-number-issuer.der"), dcapTestMillis(2026, time.November, 25)},
			has: "CRL has no CRL Number"},
		{name: "largest CRL and issuer", args: []rideType{largestCRL, largestIssuer.der(), dcapTestTime()},
			res: generated},
		{name: "too large CRL", args: []rideType{append(slices.Clone(largestCRL), 0), largestIssuer.der(),
			dcapTestTime()}, err: tooLargeErr},
		{name: "too large issuer", args: []rideType{largestCRL, append(slices.Clone(largestIssuer.der()), 0),
			dcapTestTime()}, err: tooLargeErr},
		{name: "string timestamp", args: []rideType{crl, root, rideString("1")},
			err: "validateX509Crl: unexpected type 'String' of third argument"},
	}
	cases = append(cases, dcapArgumentCases("validateX509Crl", []rideType{crl, root, ts})...)
	runDCAPNativeCases(t, validateX509Crl, cases)
}

func TestDcapIssuerRoleNative(t *testing.T) {
	largest := dcapTestCertificate(t, dcapTestTCBSignerTemplate(t), nil, maxDcapIssuerCertSize)
	require.Len(t, largest.der(), maxDcapIssuerCertSize)
	tooLarge := dcapTestCertificate(t, dcapTestTCBSignerTemplate(t), nil, maxDcapIssuerCertSize+1)
	pckIssuer := readHearthTestdata(t, "devnet/pck-issuer.der")
	cases := []dcapNativeCase{
		{name: "PCK platform CA", args: []rideType{pckIssuer}, res: rideString("pckPlatform")},
		{name: "TCB signer", args: []rideType{readHearthTestdata(t, "devnet/tcb-signer.der")},
			res: rideString("tcbSigning")},
		{name: "Intel root", args: []rideType{readHearthTestdata(t, "intel-root.der")},
			err: "dcapIssuerRole: unsupported DCAP issuer certificate profile"},
		{name: "empty certificate", args: []rideType{rideByteVector{}},
			err: "dcapIssuerRole: DCAP certificate profile validation failed: expected one DER certificate"},
		{name: "largest certificate", args: []rideType{largest.der()}, res: rideString("tcbSigning")},
		{name: "too large certificate", args: []rideType{tooLarge.der()},
			err: "dcapIssuerRole: Issuer certificate exceeds 4096 bytes"},
	}
	cases = append(cases, dcapArgumentCases("dcapIssuerRole", []rideType{pckIssuer})...)
	runDCAPNativeCases(t, dcapIssuerRole, cases)
}

func TestParseDcapCollateralMetadataNative(t *testing.T) {
	tcb := readHearthTestdata(t, "max-collateral/tcb.body.json")
	qe := readHearthTestdata(t, "max-collateral/qe.body.json")
	require.Len(t, tcb, maxDcapCollateralBodySize)
	require.Len(t, qe, maxDcapCollateralBodySize)
	tooLargeErr := "parseDcapCollateralMetadata: DCAP collateral body exceeds 8192 bytes"
	cases := []dcapNativeCase{
		{name: "largest TCB Info", args: []rideType{rideInt(0), tcb}, res: tuple4{
			el1: rideByteVector{0xb0, 0xc0, 0x6f, 0, 0, 0}, el2: rideInt(20),
			el3: rideInt(1795478400000), el4: rideInt(1798070400000),
		}},
		{name: "largest QE Identity", args: []rideType{rideInt(1), qe}, res: tuple4{
			el1: rideByteVector{}, el2: rideInt(20), el3: rideInt(1795478400000), el4: rideInt(1798070400000),
		}},
		{name: "TCB Info", args: []rideType{rideInt(0), readHearthTestdata(t, "pcs-test-tcb-info.body.json")},
			res: tuple4{
				el1: rideByteVector{0xb0, 0xc0, 0x6f, 0, 0, 0}, el2: rideInt(20),
				el3: dcapTestMillis(2026, time.November, 23), el4: dcapTestMillis(2026, time.December, 23),
			}},
		{name: "QE Identity as TCB Info", args: []rideType{rideInt(0), qe},
			err: "parseDcapCollateralMetadata: unsupported DCAP collateral profile"},
		{name: "TCB Info as QE Identity", args: []rideType{rideInt(1), tcb},
			err: "parseDcapCollateralMetadata: unsupported DCAP collateral profile"},
		{name: "unknown kind", args: []rideType{rideInt(2), tcb},
			err: "parseDcapCollateralMetadata: unsupported DCAP collateral profile"},
		{name: "negative kind", args: []rideType{rideInt(-1), tcb},
			err: "parseDcapCollateralMetadata: unsupported DCAP collateral profile"},
		{name: "too large TCB Info", args: []rideType{rideInt(0), append(slices.Clone(tcb), ' ')}, err: tooLargeErr},
		{name: "too large QE Identity", args: []rideType{rideInt(1), append(slices.Clone(qe), ' ')}, err: tooLargeErr},
		{name: "empty body", args: []rideType{rideInt(0), rideByteVector{}},
			err: "parseDcapCollateralMetadata: expected one DCAP JSON object"},
		{name: "byte vector kind", args: []rideType{rideByteVector{0}, tcb},
			err: "parseDcapCollateralMetadata: unexpected type 'ByteVector' of first argument"},
	}
	cases = append(cases, dcapArgumentCases("parseDcapCollateralMetadata", []rideType{rideInt(0), tcb})...)
	runDCAPNativeCases(t, parseDcapCollateralMetadata, cases)
}

func TestValidateCertificateChainOfflineNative(t *testing.T) {
	signer := readHearthTestdata(t, "dstack-v3/tcb-signer.der")
	root := readHearthTestdata(t, "dstack-v3/root.der")
	rootCRL := readHearthTestdata(t, "dstack-v3/root-crl.der")
	ts := dcapFixtureTime()

	largestCerts, largestCRLs := dcapTestChain(t, crypto.MaxOfflineChainCertificates, maxChainCertificateSize,
		maxChainCRLSize)
	largestLeaf, ok := largestCerts[0].(rideByteVector)
	require.True(t, ok)
	for i := range largestCerts {
		require.Len(t, largestCerts[i], maxChainCertificateSize)
	}
	for i := range largestCRLs {
		require.Len(t, largestCRLs[i], maxChainCRLSize)
	}
	tooLargeCert, tooLargeCertCRLs := dcapTestChain(t, 2, maxChainCertificateSize+1, 0)
	tooLargeCRLCerts, tooLargeCRL := dcapTestChain(t, 2, 0, maxChainCRLSize+1)
	sixCerts, sixCRLs := dcapTestChain(t, crypto.MaxOfflineChainCertificates+1, 0, 0)
	sizeErr := "invalid certificate chain or CRL input sizes"

	cases := []dcapNativeCase{
		{name: "dstack-v3 TCB signer", args: []rideType{rideList{signer, root}, rideList{rootCRL}, ts},
			res: dcapTestRawKey(t, signer)},
		{name: "dstack-v3 TCB signer after the CRL",
			args: []rideType{rideList{signer, root}, rideList{rootCRL}, dcapTestMillis(2027, time.March, 1)},
			err:  "validateCertificateChainOffline: CRL is outside its validity window"},
		{name: "single certificate", args: []rideType{rideList{root}, rideList{}, ts}, res: dcapTestRawKey(t, root)},
		{name: "largest chain", args: []rideType{largestCerts, largestCRLs, dcapTestTime()},
			res: dcapTestRawKey(t, largestLeaf)},
		{name: "too large certificate", args: []rideType{tooLargeCert, tooLargeCertCRLs, dcapTestTime()},
			has: sizeErr},
		{name: "too large CRL", args: []rideType{tooLargeCRLCerts, tooLargeCRL, dcapTestTime()}, has: sizeErr},
		{name: "no certificates", args: []rideType{rideList{}, rideList{}, ts},
			err: "validateCertificateChainOffline: certificate chain must contain a trust anchor"},
		{name: "six certificates", args: []rideType{sixCerts, sixCRLs, dcapTestTime()},
			err: "validateCertificateChainOffline: certificate chain can not contain more than 5 certificates"},
		{name: "missing CRL", args: []rideType{rideList{signer, root}, rideList{}, ts},
			err: "validateCertificateChainOffline: certificate chain contains 2 certificates and requires 1 CRLs, " +
				"0 provided"},
		{name: "extra CRL", args: []rideType{rideList{root}, rideList{rootCRL}, ts},
			err: "validateCertificateChainOffline: certificate chain contains 1 certificates and requires 0 CRLs, " +
				"1 provided"},
		{name: "string certificate", args: []rideType{rideList{signer, rideString("root")}, rideList{rootCRL}, ts},
			err: "validateCertificateChainOffline: certificates: unexpected type 'String' of list item 1"},
		{name: "integer CRL", args: []rideType{rideList{signer, root}, rideList{rideInt(1)}, ts},
			err: "validateCertificateChainOffline: CRLs: unexpected type 'Int' of list item 0"},
		{name: "byte vector instead of list", args: []rideType{signer, rideList{}, ts},
			err: "validateCertificateChainOffline: unexpected type 'ByteVector' of first argument"},
	}
	cases = append(cases, dcapArgumentCases("validateCertificateChainOffline",
		[]rideType{rideList{signer, root}, rideList{rootCRL}, ts})...)
	runDCAPNativeCases(t, validateCertificateChainOffline, cases)
}

func TestDCAPFunctionsRegisteredOnlyInV10(t *testing.T) {
	check9, err := selectFunctionChecker(ast.LibV9)
	require.NoError(t, err)
	check10, err := selectFunctionChecker(ast.LibV10)
	require.NoError(t, err)
	byID10, err := selectFunctions(ast.LibV10)
	require.NoError(t, err)
	names10, err := selectFunctionNameProvider(ast.LibV10)
	require.NoError(t, err)
	for _, tc := range dcapRideFunctions() {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := check9(tc.id)
			assert.False(t, ok, "function %s must be unknown in V9", tc.id)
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

// dcapScripts returns a V10 expression per function that destructures the result and compares every element with
// the expected value; the compiler must know the tuple types to compile them.
func dcapScripts(t *testing.T) map[string]string {
	b64 := func(b []byte) string { return "base64'" + base64.StdEncoding.EncodeToString(b) + "'" }
	pk, msg, sig := settlementVector(t)
	signer := readHearthTestdata(t, "dstack-v3/tcb-signer.der")
	root := readHearthTestdata(t, "dstack-v3/root.der")
	rootCRL := readHearthTestdata(t, "dstack-v3/root-crl.der")
	k := startBoostRideKit(t)
	report := k.expectedReport()
	return map[string]string{
		"tdxQuoteCollateralKeys": fmt.Sprintf(`
			let (fmspc, role, key) = tdxQuoteCollateralKeys(%s, %s, %s, %d)
			fmspc == base16'b0c06f000000' && role == "pckPlatform" && key == base16'%x'`,
			b64(k.quote), b64(k.root), b64(k.rootCRL), k.at,
			[]byte(dcapTestRawKey(t, readHearthTestdata(t, "startboost/issuer.der")))),
		"verifyTdxQuote": fmt.Sprintf(`
			func measurements(r: TdxQuoteReport) = r.mrTd + r.rtmr0 + r.rtmr1 + r.rtmr2
			let report = verifyTdxQuote(%s, %s, %s, %s, %s, %s, %d)
			let configId = match report {
				case q: TdxQuoteReport => q.mrConfigId
			}
			report.reportData == base16'%x' && measurements(report) == base16'%x' && configId == base16'%x'`,
			b64(k.quote), b64(k.root), b64(k.rootCRL), b64(k.pckCRL), b64(k.tcb), b64(k.qe), k.at,
			[]byte(report.reportData), []byte(slices.Concat(report.mrTd, report.rtmr0, report.rtmr1, report.rtmr2)),
			[]byte(report.mrConfigId)),
		"ed25519Verify": fmt.Sprintf(`
			let valid = ed25519Verify(%[1]s, %[2]s, %[3]s)
			let invalid = ed25519Verify(%[1]s, %[2]s, base16'%[4]x')
			valid && !invalid`, b64(msg), b64(sig), b64(pk), make([]byte, 32)),
		"parseDstackMrConfig": fmt.Sprintf(`
			let (composeHash, keyProviderId) = parseDstackMrConfig(%s)
			composeHash == base16'%x' && keyProviderId == base16'02'`,
			b64(readHearthTestdata(t, "devnet/mr-config.json")), bytes.Repeat([]byte{1}, 32)),
		"validateX509Crl": fmt.Sprintf(`
			let (number, nextUpdate, thisUpdate) = validateX509Crl(%s, %s, %d)
			number == toBigInt(1) && nextUpdate == 1803647040000 && thisUpdate == 1772111040000`,
			b64(rootCRL), b64(root), dcapFixtureTime()),
		"dcapIssuerRole": fmt.Sprintf(`dcapIssuerRole(%s) == "pckPlatform"`,
			b64(readHearthTestdata(t, "devnet/pck-issuer.der"))),
		"parseDcapCollateralMetadata": fmt.Sprintf(`
			let (fmspc, evaluationNumber, issueDate, nextUpdate) = parseDcapCollateralMetadata(0, %s)
			fmspc == base16'b0c06f000000' && evaluationNumber == 20 &&
				issueDate == 1795478400000 && nextUpdate == 1798070400000`,
			b64(readHearthTestdata(t, "max-collateral/tcb.body.json"))),
		"validateCertificateChainOffline": fmt.Sprintf(`
			let key = validateCertificateChainOffline([%s, %s], [%s], %d)
			key == base16'%x' && key.size() == 64`,
			b64(signer), b64(root), b64(rootCRL), dcapFixtureTime(), []byte(dcapTestRawKey(t, signer))),
	}
}

// dcapScriptComplexities returns the complexity that evaluating each script of dcapScripts spends: the cost of
// the function times the number of calls (ed25519Verify is called twice, the others once), plus the cost of the
// operations around the calls, measured once. A function that is charged twice or not at all changes the sum.
func dcapScriptComplexities() map[string]int {
	return map[string]int{
		"tdxQuoteCollateralKeys":          1000 + 3,
		"verifyTdxQuote":                  3000 + 10,
		"ed25519Verify":                   2*500 + 1,
		"parseDstackMrConfig":             500 + 2,
		"validateX509Crl":                 500 + 4,
		"dcapIssuerRole":                  100 + 1,
		"parseDcapCollateralMetadata":     500 + 4,
		"validateCertificateChainOffline": 43 + 6,
	}
}

func TestDCAPFunctionsRide(t *testing.T) {
	const header = `
		{-# STDLIB_VERSION %d #-}
		{-# CONTENT_TYPE EXPRESSION #-}
		{-# SCRIPT_TYPE ACCOUNT #-}
	`
	scripts := dcapScripts(t)
	for _, tc := range dcapRideFunctions() {
		t.Run(tc.name, func(t *testing.T) {
			body, ok := scripts[tc.name]
			require.True(t, ok)
			_, errs := ridec.CompileToTree(fmt.Sprintf(header, ast.LibV9) + body)
			require.NotEmpty(t, errs, "%s must not compile in V9", tc.name)
			// The script of verifyTdxQuote names the type TdxQuoteReport first, which V9 does not know either.
			assert.ErrorContains(t, stderrs.Join(errs...), "Undefined function '"+tc.name)

			tree, errs := ridec.CompileToTree(fmt.Sprintf(header, ast.LibV10) + body)
			require.NoError(t, stderrs.Join(errs...))
			require.Equal(t, ast.LibV10, tree.LibVersion)
			env := newTestEnv(t).withProtobufTx().withLibVersion(tree.LibVersion).
				withComplexityLimit(4000).withRideV6Activated().toEnv()
			res, err := CallVerifier(env, tree)
			require.NoError(t, err)
			assert.True(t, res.Result())
			assert.Equal(t, dcapScriptComplexities()[tc.name], env.complexityCalculator().complexity())
		})
	}
}

func TestDCAPFunctionsEstimation(t *testing.T) {
	const tmpl = `
		{-# STDLIB_VERSION 10 #-}
		{-# CONTENT_TYPE EXPRESSION #-}
		{-# SCRIPT_TYPE ACCOUNT #-}
		%s`
	for _, tc := range []struct {
		name string
		call string
		// Overheads of the arguments for the estimators V1 to V4. The constants cost 1 in V1 to V3 and 0 in V4.
		// A list literal is a chain of cons calls over the reference to nil.
		overhead [4]int
	}{
		{"tdxQuoteCollateralKeys", "tdxQuoteCollateralKeys(base16'01', base16'02', base16'03', 4)",
			[4]int{4, 4, 4, 0}},
		{"verifyTdxQuote",
			"verifyTdxQuote(base16'01', base16'02', base16'03', base16'04', base16'05', base16'06', 7)",
			[4]int{7, 7, 7, 0}},
		{"ed25519Verify", "ed25519Verify(base16'01', base16'02', base16'03')", [4]int{3, 3, 3, 0}},
		{"parseDstackMrConfig", "parseDstackMrConfig(base16'01')", [4]int{1, 1, 1, 0}},
		{"validateX509Crl", "validateX509Crl(base16'01', base16'02', 3)", [4]int{3, 3, 3, 0}},
		{"dcapIssuerRole", "dcapIssuerRole(base16'01')", [4]int{1, 1, 1, 0}},
		{"parseDcapCollateralMetadata", "parseDcapCollateralMetadata(0, base16'01')", [4]int{2, 2, 2, 0}},
		{"validateCertificateChainOffline", "validateCertificateChainOffline([base16'01'], [], 3)",
			[4]int{dcapListOverheadV1, dcapListOverheadV1, dcapListOverheadV3, dcapListOverheadV4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var complexity int
			for _, f := range dcapRideFunctions() {
				if f.name == tc.name {
					complexity = f.complexity
				}
			}
			require.NotZero(t, complexity)
			// An expression must be Boolean, so the call is compared with itself: two calls and the equality,
			// which costs 1.
			tree, errs := ridec.CompileToTree(fmt.Sprintf(tmpl, tc.call+" == "+tc.call))
			require.NoError(t, stderrs.Join(errs...))
			for i, overhead := range tc.overhead {
				e, err := EstimateTree(tree, i+1)
				require.NoError(t, err)
				expected := 2*(complexity+overhead) + 1
				assert.Equal(t, expected, e.Estimation, "estimator V%d", i+1)
				assert.Equal(t, expected, e.Verifier, "estimator V%d", i+1)
				assert.Empty(t, e.Functions)
			}
		})
	}
}

// nativeBenchDCAPCases are the benchmark cases of the DCAP functions with the largest inputs the functions take.
func nativeBenchDCAPCases(tb testing.TB) []nativeBenchCase {
	tb.Helper()
	msg := repeatedBytes(maxEd25519MessageSize)
	sig, pk := ed25519TestSign(tb, msg)
	mrConfig := readHearthTestdata(tb, "devnet/mr-config.json")
	mrConfig = append(mrConfig, bytes.Repeat([]byte{' '}, maxDstackMrConfigSize-len(mrConfig))...)
	crlIssuer := dcapTestCertificate(tb, dcapTestCATemplate(1, "Test Root"), nil, maxX509CRLFunctionInputSize)
	crl := dcapTestCRL(tb, crlIssuer, maxX509CRLFunctionInputSize)
	tcbSigner := dcapTestCertificate(tb, dcapTestTCBSignerTemplate(tb), nil, maxDcapIssuerCertSize)
	certs, crls := dcapTestChain(tb, crypto.MaxOfflineChainCertificates, maxChainCertificateSize, maxChainCRLSize)
	tdx := maxCollateralRideKit(tb)
	return []nativeBenchCase{
		{fn: tdxQuoteCollateralKeys, variant: "large", args: tdx.keysArgs()},
		{fn: verifyTdxQuote, variant: "large", args: tdx.verifyArgs()},
		{fn: ed25519Verify, variant: "large", args: []rideType{msg, sig, pk}},
		{fn: parseDstackMrConfig, variant: "large", args: []rideType{mrConfig}},
		{fn: validateX509Crl, variant: "large", args: []rideType{crl, crlIssuer.der(), dcapTestTime()}},
		{fn: dcapIssuerRole, variant: "large", args: []rideType{tcbSigner.der()}},
		{fn: parseDcapCollateralMetadata, variant: "large",
			args: []rideType{rideInt(0), readHearthTestdata(tb, "max-collateral/tcb.body.json")}},
		{fn: validateCertificateChainOffline, variant: "large", args: []rideType{certs, crls, dcapTestTime()}},
	}
}

// The overhead of the arguments of validateCertificateChainOffline([base16'01'], [], 3) in the estimators: the cons
// call of the list literal costs 1, the constants 1 in V1 to V3, the two references to nil 2 each in V1 and V2
// and 1 each in V3. V4 counts only the cons call.
const (
	dcapListOverheadV1 = 7
	dcapListOverheadV3 = 5
	dcapListOverheadV4 = 1
)
