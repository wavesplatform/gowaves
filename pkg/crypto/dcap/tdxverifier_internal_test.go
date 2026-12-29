package dcap

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Offsets of the TD 1.0 report of a version 4 quote.
const (
	tdTEETCBSVNOffset    = quoteHeaderSize                         // 48
	tdAttributesOffset   = quoteHeaderSize + 120                   // 168
	tdMRTDOffset         = tdAttributesOffset + 2*quoteTDFieldSize // 184
	tdMRConfigIDOffset   = tdMRTDOffset + quoteMeasurementSize     // 232
	tdRTMR0Offset        = tdMRConfigIDOffset + 3*quoteMeasurementSize
	tdReportDataOffset   = tdRTMR0Offset + 4*quoteMeasurementSize // 568
	tdxLateMicrocodeByte = 2                                      // The TEE TCB SVN component "TDX Late Microcode Update".
)

func hearthFixture(t testing.TB, elem ...string) []byte {
	return readTestdata(t, append([]string{"hearth"}, elem...)...)
}

// tdxKit is a quote with the collateral that verifies it at a time.
type tdxKit struct {
	quote, root, rootCRL, pckCRL, tcb, qe []byte
	at                                    int64
}

func (k *tdxKit) verify() (*TD10ReportBody, error) {
	return VerifyQuote(k.quote, k.root, k.rootCRL, k.pckCRL, k.tcb, k.qe, k.at)
}

func (k *tdxKit) keys() (QuoteCollateralKeys, error) {
	return CollateralKeys(k.quote, k.root, k.rootCRL, k.at)
}

// hearthQuote returns a hearth quote fixture as one quote. The quotes captured from hardware have a NUL after the PEM
// and buffer padding, which canonicalV4 drops; the synthetic quotes are returned as they are.
func hearthQuote(t testing.TB, dir, name string) []byte {
	t.Helper()
	raw := hearthFixture(t, dir, name)
	switch dir + "/" + name {
	case "startboost/hearth-testnet.quote", "dstack-v3/a.quote.bin", "dstack-v3/b.quote.bin":
		return canonicalV4(t, raw)
	default:
		return raw
	}
}

func loadKit(t testing.TB, dir, quote, tcb, qe string, at int64) *tdxKit {
	return &tdxKit{
		quote:   hearthQuote(t, dir, quote),
		root:    hearthFixture(t, dir, "root.der"),
		rootCRL: hearthFixture(t, dir, "root-crl.der"),
		pckCRL:  hearthFixture(t, dir, "pck-crl.der"),
		tcb:     hearthFixture(t, dir, tcb),
		qe:      hearthFixture(t, dir, qe),
		at:      at,
	}
}

// startBoostKit is the synthetic quote of the Scala StartBoost run, verified at 2026-11-24.
func startBoostKit(t testing.TB) *tdxKit {
	return loadKit(t, "startboost", "synthetic.quote", "tcb.json", "qe.json", 1795478400000)
}

// maxCollateralKit is the max-collateral fixture at 2026-11-25. Its quote of 4148 bytes was padded to MaxQuoteSize
// before quotes had to end with their signature data.
func maxCollateralKit(t testing.TB) *tdxKit {
	return loadKit(t, "max-collateral", "synthetic.quote", "tcb.body.json", "qe.body.json", 1795564800000)
}

// attestationKey is the synthetic attestation key of the StartBoost, devnet and max-collateral quotes.
func attestationKey(t testing.TB) *ecdsa.PrivateKey {
	t.Helper()
	k, err := x509.ParsePKCS8PrivateKey(hearthFixture(t, "startboost", "test-attestation-key.pkcs8"))
	require.NoError(t, err)
	key, ok := k.(*ecdsa.PrivateKey)
	require.True(t, ok)
	return key
}

func rawPublicKey(t testing.TB, key any) []byte {
	t.Helper()
	pub, ok := key.(*ecdsa.PublicKey)
	require.True(t, ok)
	require.Equal(t, elliptic.P256(), pub.Curve)
	b, err := pub.Bytes()
	require.NoError(t, err)
	return b[1:] // Without the 0x04 prefix of the uncompressed form.
}

// v4Quote holds the parts of a version 4 quote that build writes back.
type v4Quote struct {
	signed, quoteSignature, attestationKey, qeReport, qeSignature, authData, certData []byte
	certType                                                                          uint16
}

func splitV4Quote(t testing.TB, data []byte) *v4Quote {
	t.Helper()
	q, err := ParseQuote(data)
	require.NoError(t, err)
	require.EqualValues(t, 4, q.Header.Version)
	s := q.Signature
	return &v4Quote{
		signed:         slices.Clone(q.SignedMessage),
		quoteSignature: slices.Clone(s.QuoteSignature),
		attestationKey: slices.Clone(s.AttestationKey),
		qeReport:       slices.Clone(s.QEReportMessage),
		qeSignature:    slices.Clone(s.QEReportSignature),
		authData:       slices.Clone(s.AuthData),
		certType:       s.CertData.KeyType,
		certData:       slices.Clone(s.CertData.Data),
	}
}

func (q *v4Quote) build() []byte {
	var inner []byte
	inner = append(inner, q.qeReport...)
	inner = append(inner, q.qeSignature...)
	inner = binary.LittleEndian.AppendUint16(inner, uint16(len(q.authData)))
	inner = append(inner, q.authData...)
	inner = binary.LittleEndian.AppendUint16(inner, q.certType)
	inner = binary.LittleEndian.AppendUint32(inner, uint32(len(q.certData)))
	inner = append(inner, q.certData...)
	var sig []byte
	sig = append(sig, q.quoteSignature...)
	sig = append(sig, q.attestationKey...)
	sig = binary.LittleEndian.AppendUint16(sig, ecdsaSigAuxDataKeyType)
	sig = binary.LittleEndian.AppendUint32(sig, uint32(len(inner)))
	sig = append(sig, inner...)
	out := slices.Clone(q.signed)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(sig)))
	return append(out, sig...)
}

// sign signs the signed message with the attestation key.
func (q *v4Quote) sign(t testing.TB, key *ecdsa.PrivateKey) {
	t.Helper()
	digest := sha256.Sum256(q.signed)
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	require.NoError(t, err)
	q.quoteSignature = append(r.FillBytes(make([]byte, sha256.Size)), s.FillBytes(make([]byte, sha256.Size))...)
}

// chain returns the DER certificates of the quote.
func (q *v4Quote) chain(t testing.TB) [][]byte {
	t.Helper()
	certs, err := ParsePCKChain(q.certData)
	require.NoError(t, err)
	ders := make([][]byte, len(certs))
	for i, c := range certs {
		ders[i] = c.Raw
	}
	return ders
}

// pckChainText returns the certificates as type 5 certification data in the one encoding that ParsePCKChain
// accepts.
func pckChainText(ders ...[]byte) []byte {
	var sb strings.Builder
	for _, d := range ders {
		sb.WriteString(encodeTestBlock(d))
	}
	return []byte(sb.String())
}

func flip(b []byte, off int) []byte {
	out := slices.Clone(b)
	out[off] ^= 1
	return out
}

func TestSplitV4QuoteRoundTrip(t *testing.T) {
	for _, path := range [][]string{
		{"startboost", "synthetic.quote"}, {"startboost", "hearth-testnet.quote"}, {"devnet", "quote.bin"},
		{"dstack-v3", "a.quote.bin"}, {"max-collateral", "synthetic.quote"},
	} {
		data := hearthQuote(t, path[0], path[1])
		assert.Equal(t, data, splitV4Quote(t, data).build(), path)
	}
}

// Scala CollateralRegistrationTest "reads the padded testnet quote and rejects nonzero trailing bytes", with the
// quote made canonical.
func TestCollateralKeysTestnetQuote(t *testing.T) {
	captured := hearthFixture(t, "startboost", "hearth-testnet.quote")
	require.Len(t, captured, 5006)
	quote := canonicalV4(t, captured)
	root, err := os.ReadFile(filepath.Join("..", "testdata", "root-cert.bin"))
	require.NoError(t, err)
	crl, err := os.ReadFile(filepath.Join("..", "testdata", "IntelSGXRootCA.der"))
	require.NoError(t, err)
	on := int64(1769472000000) // 2026-01-27T00:00:00Z.

	q, err := ParseQuote(quote)
	require.NoError(t, err)
	report, ok := q.Body.(*TD10ReportBody)
	require.True(t, ok)
	assert.Equal(t, "2472feb8664d04b2e7ca1cd761aed93596e57ccb7b78cbaeded1c05ba38486b8"+
		"ffa060e129c804d7adc5e2533bcfe2fd25102cf253b3ddba30995b1939ae3998", hex.EncodeToString(report.UserReportData))

	keys, err := CollateralKeys(quote, root, crl, on)
	require.NoError(t, err)
	assert.Equal(t, "b0c06f000000", hex.EncodeToString(keys.FMSPC))
	assert.Equal(t, RolePCKPlatform, keys.Role)
	certs, err := ParsePCKChain(q.Signature.CertData.Data)
	require.NoError(t, err)
	assert.Equal(t, rawPublicKey(t, certs[1].PublicKey), keys.PCKCAKey)
	assert.Equal(t, root, certs[2].Raw)

	for _, input := range [][]byte{captured, append(slices.Clone(quote), 0), append(slices.Clone(quote), 1)} {
		_, err = CollateralKeys(input, root, crl, on)
		assert.EqualError(t, err, "trailing quote bytes")
	}
	// The captured quote without its 70 padding bytes is one quote whose certification data ends with a NUL.
	_, err = CollateralKeys(captured[:len(captured)-70], root, crl, on)
	assert.EqualError(t, err, "invalid PCK certificate chain")
	_, err = CollateralKeys(quote, root[:len(root)-1], crl, on)
	assert.EqualError(t, err, "unexpected PCK root certificate")
}

func TestCollateralKeysSynthetic(t *testing.T) {
	for name, k := range map[string]*tdxKit{
		"startboost":     startBoostKit(t),
		"max-collateral": maxCollateralKit(t),
		"devnet":         loadKit(t, "devnet", "quote.bin", "tcb.json", "qe.json", 1796083200000),
	} {
		t.Run(name, func(t *testing.T) {
			keys, err := k.keys()
			require.NoError(t, err)
			assert.Equal(t, "b0c06f000000", hex.EncodeToString(keys.FMSPC))
			assert.Equal(t, RolePCKPlatform, keys.Role)
			assert.Len(t, keys.PCKCAKey, 64)
		})
	}
}

func TestCollateralKeysRejected(t *testing.T) {
	k := startBoostKit(t)
	parts := splitV4Quote(t, k.quote)
	chain := parts.chain(t)
	withChain := func(ders ...[]byte) []byte {
		p := *parts
		p.certData = pckChainText(ders...)
		return p.build()
	}
	otherRoot := hearthFixture(t, "crl-renewal", "root.der")
	otherRootCRL := hearthFixture(t, "crl-renewal", "initial.der")
	for _, tc := range []struct {
		name                 string
		quote, root, rootCRL []byte
		err                  string
	}{
		{"empty quote", []byte{}, k.root, k.rootCRL, "invalid TDX quote size"},
		{"quote above 16384 bytes", make([]byte, MaxQuoteSize+1), k.root, k.rootCRL, "invalid TDX quote size"},
		{"SGX quote", quoteV3(t), k.root, k.rootCRL, "expected a TDX quote"},
		{"two certificates", withChain(chain[0], chain[1]), k.root, k.rootCRL, "invalid PCK certificate chain"},
		{"four certificates", withChain(chain[0], chain[1], chain[2], chain[2]), k.root, k.rootCRL,
			"invalid PCK certificate chain"},
		// A TCB signer is not a CA, so the chain parser rejects it before its role is read.
		{"TCB signer as PCK CA", withChain(chain[0], hearthFixture(t, "startboost", "signer.der"), chain[2]),
			k.root, k.rootCRL, "invalid PCK certificate chain"},
		{"root as PCK leaf", withChain(chain[2], chain[1], chain[2]), k.root, k.rootCRL,
			"invalid PCK certificate chain"},
		{"other root", k.quote, otherRoot, otherRootCRL, "unexpected PCK root certificate"},
		{"root without its last byte", k.quote, k.root[:len(k.root)-1], k.rootCRL, "unexpected PCK root certificate"},
		{"root with a byte after it", k.quote, append(slices.Clone(k.root), 0), k.rootCRL,
			"unexpected PCK root certificate"},
		{"root CRL of another root", k.quote, k.root, otherRootCRL, "CRL issuer does not match the certificate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CollateralKeys(tc.quote, tc.root, tc.rootCRL, k.at)
			assert.ErrorContains(t, err, tc.err)
		})
	}
	t.Run("PCK leaf without an SGX extension", func(t *testing.T) {
		_, err := newTestPCK(t, pckPlatformCommonName, nil).kit(t, nil).keys()
		assert.EqualError(t, err, "PCK certificate has no SGX extension")
	})
	t.Run("PCK CA of another subject", func(t *testing.T) {
		sgxLeaf := chain[0]
		_, err := newTestPCK(t, "Intel SGX PCK Test CA", sgxLeaf).kit(t, nil).keys()
		assert.ErrorIs(t, err, errUnsupportedIssuerProfile)
	})
	t.Run("PCK chain of another type", func(t *testing.T) {
		p := *parts
		p.certType = 4
		_, err := CollateralKeys(p.build(), k.root, k.rootCRL, k.at)
		assert.EqualError(t, err, "TDX quote requires a PCK certificate chain")
	})
}

// CollateralKeys reads the leaf's SGX extension but does not validate the leaf (see Post-Completion of the plan
// 20261215-06): a leaf with a broken signature still gives its FMSPC.
func TestCollateralKeysDoesNotValidateLeaf(t *testing.T) {
	k := startBoostKit(t)
	parts := splitV4Quote(t, k.quote)
	chain := parts.chain(t)
	parts.certData = pckChainText(flip(chain[0], len(chain[0])-1), chain[1], chain[2])
	k.quote = parts.build()
	keys, err := k.keys()
	require.NoError(t, err)
	assert.Equal(t, "b0c06f000000", hex.EncodeToString(keys.FMSPC))
	_, err = k.verify()
	assert.ErrorContains(t, err, "invalid PCK certificate chain")
}

// Scala CollateralRegistrationTest "verifies a maximum-size quote and collateral together".
func TestVerifyQuoteMaxCollateral(t *testing.T) {
	k := maxCollateralKit(t)
	assert.Len(t, k.rootCRL, 32767)
	assert.Len(t, k.pckCRL, 32767)
	assert.Len(t, k.tcb, MaxPCSCollateralSize)
	assert.Len(t, k.qe, MaxPCSCollateralSize)

	report, err := k.verify()
	require.NoError(t, err)
	q := k.quote
	assert.Equal(t, q[184:232], report.MRTD)
	assert.Equal(t, q[376:424], report.RTMR0)
	assert.Equal(t, q[424:472], report.RTMR1)
	assert.Equal(t, q[472:520], report.RTMR2)
	assert.Equal(t, q[232:280], report.MRConfigID)
	assert.Equal(t, q[tdReportDataOffset:tdReportDataOffset+quoteReportDataSize], report.UserReportData)

	assert.Len(t, k.quote, 4148)
	padded := make([]byte, MaxQuoteSize)
	copy(padded, k.quote)
	k.quote = padded
	_, err = k.verify()
	assert.EqualError(t, err, "trailing quote bytes")
	k.quote = append(slices.Clone(padded), 0)
	_, err = k.verify()
	assert.EqualError(t, err, "invalid TDX quote size")
}

func osMeasurement(r *TD10ReportBody) []byte {
	h := sha256.New()
	for _, m := range [][]byte{r.MRTD, r.RTMR0, r.RTMR1, r.RTMR2} {
		h.Write(m)
	}
	return h.Sum(nil)
}

// configID is the MR config id that dstack derives from an MR config document.
func configID(doc []byte) []byte {
	h := sha256.New()
	h.Write([]byte("dstack-mr-config-v3:"))
	h.Write([]byte{0})
	h.Write(doc)
	out := append([]byte{3}, h.Sum(nil)...)
	return append(out, make([]byte, 15)...)
}

// Scala CollateralRegistrationTest "authenticates two dstack VMs with the same OS measurements and different
// MR configs", the TdxQuoteVerifier part.
func TestVerifyQuoteDstackVMs(t *testing.T) {
	at := int64(1796947200000) // 2026-12-11T00:00:00Z.
	type vm struct {
		report         *TD10ReportBody
		compose, kmsID []byte
	}
	vms := make([]vm, 0, 2)
	for _, name := range []string{"a", "b"} {
		k := loadKit(t, "dstack-v3", name+".quote.bin", "tcb.json", "qe.json", at)
		assert.Equal(t, hearthFixture(t, "intel-root.der"), k.root)
		report, err := k.verify()
		require.NoError(t, err, name)
		captured := *k
		captured.quote = hearthFixture(t, "dstack-v3", name+".quote.bin")
		_, err = captured.verify()
		assert.EqualError(t, err, "trailing quote bytes", name)
		captured.quote = captured.quote[:len(captured.quote)-70]
		_, err = captured.verify()
		assert.EqualError(t, err, "invalid PCK certificate chain", name)
		doc := hearthFixture(t, "dstack-v3", name+".mr-config.json")
		assert.Equal(t, configID(doc), report.MRConfigID, name)
		compose, kmsID, err := ParseDstackMrConfig(doc)
		require.NoError(t, err)
		vms = append(vms, vm{report, compose, kmsID})
	}
	a, b := vms[0], vms[1]
	assert.Equal(t, osMeasurement(a.report), osMeasurement(b.report))
	assert.NotEqual(t, a.report.RTMR3, b.report.RTMR3)
	assert.NotEqual(t, a.report.MRConfigID, b.report.MRConfigID)
	assert.Equal(t, a.compose, b.compose)
	assert.Equal(t, a.kmsID, b.kmsID)
}

// Scala CollateralRegistrationTest "keeps the private node's devnet kit verifiable from 2026-12-01 to
// 2036-11-30", the TdxQuoteVerifier part.
func TestVerifyQuoteDevnetKit(t *testing.T) {
	policy := string(hearthFixture(t, "devnet", "policy.json"))
	for _, at := range []int64{1796083200000, 2111616000000} { // 2026-12-01 and 2036-11-30.
		k := loadKit(t, "devnet", "quote.bin", "tcb.json", "qe.json", at)
		report, err := k.verify()
		require.NoError(t, err)
		assert.Contains(t, policy, hex.EncodeToString(osMeasurement(report)))
		_, err = k.keys()
		require.NoError(t, err)
	}
}

// Scala CollateralRegistrationTest "runs StartBoost, ...": the synthetic quote verifies, and one flipped bit of
// its quote signature fails it.
func TestVerifyQuoteStartBoost(t *testing.T) {
	k := startBoostKit(t)
	report, err := k.verify()
	require.NoError(t, err)
	assert.Equal(t, k.quote[tdMRTDOffset:tdMRTDOffset+quoteMeasurementSize], report.MRTD)

	k.quote = flip(k.quote, v4SignatureDataOffset)
	_, err = k.verify()
	assert.ErrorContains(t, err, "invalid TDX report signature")
}

// replaceOnce replaces the first occurrence of old in the body; the test fails if there is none.
func replaceOnce(t testing.TB, body []byte, old, repl string) []byte {
	t.Helper()
	require.Contains(t, string(body), old)
	return []byte(strings.Replace(string(body), old, repl, 1))
}

// resigned returns the quote with the change applied to its signed message and a new quote signature.
func resigned(t testing.TB, quote []byte, change func(signed []byte)) []byte {
	t.Helper()
	p := splitV4Quote(t, quote)
	change(p.signed)
	p.sign(t, attestationKey(t))
	return p.build()
}

func TestVerifyQuoteMutations(t *testing.T) {
	base := startBoostKit(t)
	parts := splitV4Quote(t, base.quote)
	chain := parts.chain(t)
	withChain := func(ders ...[]byte) []byte {
		p := *parts
		p.certData = pckChainText(ders...)
		return p.build()
	}
	qeOffset := v4InnerOffset
	authOffset := qeOffset + enclaveReportBodySize + quoteSignatureSize + u16Size
	devnet := loadKit(t, "devnet", "quote.bin", "tcb.json", "qe.json", base.at)
	otherRoot := hearthFixture(t, "crl-renewal", "root.der")
	otherRootCRL := hearthFixture(t, "crl-renewal", "initial.der")
	for _, tc := range []struct {
		name   string
		mutate func(k *tdxKit)
		err    string
	}{
		{"header PCE SVN", func(k *tdxKit) { k.quote = flip(k.quote, 10) },
			"invalid TDX report signature"},
		{"header user data", func(k *tdxKit) { k.quote = flip(k.quote, 40) }, "invalid TDX report signature"},
		{"TD report MRTD", func(k *tdxKit) { k.quote = flip(k.quote, tdMRTDOffset) }, "invalid TDX report signature"},
		{"TD report data", func(k *tdxKit) { k.quote = flip(k.quote, tdReportDataOffset+63) },
			"invalid TDX report signature"},
		{"quote signature", func(k *tdxKit) { k.quote = flip(k.quote, v4SignatureDataOffset+40) },
			"invalid TDX report signature"},
		{"attestation key", func(k *tdxKit) { k.quote = flip(k.quote, v4SignatureDataOffset+quoteSignatureSize+5) },
			"invalid attestation key binding"},
		{"QE report", func(k *tdxKit) { k.quote = flip(k.quote, qeOffset+100) }, "invalid QE report signature"},
		{"QE report data", func(k *tdxKit) { k.quote = flip(k.quote, qeOffset+enclaveReportBodySize-1) },
			"invalid QE report signature"},
		{"QE report signature", func(k *tdxKit) { k.quote = flip(k.quote, qeOffset+enclaveReportBodySize+3) },
			"invalid QE report signature"},
		{"authentication data", func(k *tdxKit) { k.quote = flip(k.quote, authOffset) },
			"invalid attestation key binding"},
		{"trailing zeros", func(k *tdxKit) { k.quote = append(slices.Clone(k.quote), make([]byte, 100)...) },
			"trailing quote bytes"},
		{"PCK leaf signature", func(k *tdxKit) {
			k.quote = withChain(flip(chain[0], len(chain[0])-1), chain[1], chain[2])
		}, "invalid PCK certificate chain"},
		{"PCK CA signature", func(k *tdxKit) {
			k.quote = withChain(chain[0], flip(chain[1], len(chain[1])-1), chain[2])
		}, "invalid PCK certificate chain"},
		{"other root", func(k *tdxKit) { k.root, k.rootCRL = otherRoot, otherRootCRL },
			"unexpected PCK root certificate"},
		{"root without its last byte", func(k *tdxKit) { k.root = k.root[:len(k.root)-1] },
			"unexpected PCK root certificate"},
		{"PCK CRL not yet valid", func(k *tdxKit) { k.pckCRL = devnet.pckCRL }, "CRL is outside its validity window"},
		{"root CRL as PCK CRL", func(k *tdxKit) { k.pckCRL = k.rootCRL }, "CRL issuer does not match the certificate"},
		{"third certificate does not parse", func(k *tdxKit) {
			k.quote = withChain(chain[0], chain[1], chain[2][:len(chain[2])-1])
		}, "invalid PCK certificate chain"},
		{"third certificate not the root", func(k *tdxKit) {
			k.quote = withChain(chain[0], chain[1], hearthFixture(t, "devnet", "tcb-signer.der"))
		}, "invalid PCK certificate chain"},
		{"certificates with CRLF line ends", func(k *tdxKit) {
			p := *parts
			p.certData = bytes.ReplaceAll(pckChainText(chain...), []byte("\n"), []byte("\r\n"))
			k.quote = p.build()
		}, "invalid PCK certificate chain"},
		{"certificates in DER", func(k *tdxKit) {
			p := *parts
			p.certData = slices.Concat(chain[0], chain[1], chain[2])
			k.quote = p.build()
		}, "invalid PCK certificate chain"},
		{"certificates with a NUL at the end", func(k *tdxKit) {
			p := *parts
			p.certData = append(pckChainText(chain...), 0)
			k.quote = p.build()
		}, "invalid PCK certificate chain"},
		{"TCB Info of another FMSPC", func(k *tdxKit) {
			k.tcb = replaceOnce(t, k.tcb, `"fmspc":"b0c06f000000"`, `"fmspc":"b0c06f000001"`)
		}, "TCB Info FMSPC does not match PCK certificate"},
		{"TCB Info issued after the time", func(k *tdxKit) {
			k.tcb = replaceOnce(t, k.tcb, `"issueDate":"2026-11-23T00:00:00Z"`, `"issueDate":"2026-11-24T00:00:01Z"`)
		}, "PCS collateral is outside its validity window"},
		{"TCB Info expired", func(k *tdxKit) {
			k.tcb = replaceOnce(t, k.tcb, `"nextUpdate":"2026-12-23T00:00:00Z"`, `"nextUpdate":"2026-11-23T23:59:59Z"`)
		}, "PCS collateral is outside its validity window"},
		{"QE Identity issued after the time", func(k *tdxKit) {
			k.qe = replaceOnce(t, k.qe, `"issueDate":"2026-11-23T00:00:00Z"`, `"issueDate":"2026-11-24T00:00:01Z"`)
		}, "PCS collateral is outside its validity window"},
		{"QE Identity expired", func(k *tdxKit) {
			k.qe = replaceOnce(t, k.qe, `"nextUpdate":"2026-12-23T00:00:00Z"`, `"nextUpdate":"2026-11-23T23:59:59Z"`)
		}, "PCS collateral is outside its validity window"},
		{"TCB Info and QE Identity swapped", func(k *tdxKit) { k.tcb, k.qe = k.qe, k.tcb },
			"unsupported DCAP collateral profile"},
		{"TCB Info not JSON", func(k *tdxKit) { k.tcb = []byte("{") }, "JSON"},
		{"QE Identity not JSON", func(k *tdxKit) { k.qe = []byte("{") }, "JSON"},
		{"QE Identity of another profile", func(k *tdxKit) {
			k.qe = replaceOnce(t, k.qe, `"id":"TD_QE"`, `"id":"QE"`)
		}, "unsupported DCAP collateral profile"},
		{"TCB Info body invalid", func(k *tdxKit) {
			k.tcb = replaceOnce(t, k.tcb, `"pceId":"0000"`, `"pceId":"000"`)
		}, "invalid DCAP pceId"},
		{"QE Identity body invalid", func(k *tdxKit) {
			k.qe = replaceOnce(t, k.qe, `"isvprodid":2`, `"isvprodid":-2`)
		}, "invalid DCAP isvprodid"},
		// The metadata of both bodies is checked before either body is read, and the TCB Info is read first.
		{"TCB Info body and QE Identity metadata invalid", func(k *tdxKit) {
			k.tcb = replaceOnce(t, k.tcb, `"pceId":"0000"`, `"pceId":"000"`)
			k.qe = replaceOnce(t, k.qe, `"id":"TD_QE"`, `"id":"QE"`)
		}, "unsupported DCAP collateral profile"},
		{"TCB Info body and QE Identity body invalid", func(k *tdxKit) {
			k.tcb = replaceOnce(t, k.tcb, `"pceId":"0000"`, `"pceId":"000"`)
			k.qe = replaceOnce(t, k.qe, `"isvprodid":2`, `"isvprodid":-2`)
		}, "invalid DCAP pceId"},
		{"TCB Info of another PCE ID", func(k *tdxKit) {
			k.tcb = replaceOnce(t, k.tcb, `"pceId":"0000"`, `"pceId":"0001"`)
		}, "PCE ID 0000 is not the TCB Info's 0001"},
		{"no TDX module identity of the quote's module", func(k *tdxKit) {
			for _, id := range []string{"TDX_01", "TDX_03"} {
				k.tcb = replaceOnce(t, k.tcb, `"id":"`+id+`"`, `"id":"X`+id+`"`)
			}
		}, "no TDX module identity"},
		{"zero quote signature", func(k *tdxKit) {
			p := splitV4Quote(t, k.quote)
			p.quoteSignature = make([]byte, len(p.quoteSignature))
			k.quote = p.build()
		}, "invalid TDX report signature: failed to parse ECDSA signature"},
		{"TCB Info above 8192 bytes", func(k *tdxKit) { k.tcb = append(k.tcb, make([]byte, 8193-len(k.tcb))...) },
			"invalid PCS collateral size"},
		{"QE Identity above 8192 bytes", func(k *tdxKit) { k.qe = append(k.qe, make([]byte, 8193-len(k.qe))...) },
			"invalid PCS collateral size"},
		{"platform level SWHardeningNeeded", func(k *tdxKit) {
			k.tcb = replaceOnce(t, k.tcb, `{"svn":0}]},"tcbDate":"2025-08-13T00:00:00Z","tcbStatus":"UpToDate"`,
				`{"svn":0}]},"tcbDate":"2025-08-13T00:00:00Z","tcbStatus":"SWHardeningNeeded"`)
		}, "TDX TCB status is SWHardeningNeeded"},
		{"module levels OutOfDate", func(k *tdxKit) {
			for _, svn := range []string{"5", "11"} {
				k.tcb = replaceOnce(t, k.tcb, `"isvsvn":`+svn+`},"tcbDate":"2025-08-13T00:00:00Z","tcbStatus":"UpToDate"`,
					`"isvsvn":`+svn+`},"tcbDate":"2025-08-13T00:00:00Z","tcbStatus":"OutOfDate"`)
			}
		}, "TDX TCB status is OutOfDate"},
		{"QE level OutOfDate", func(k *tdxKit) {
			k.qe = replaceOnce(t, k.qe, `"tcbStatus":"UpToDate"`, `"tcbStatus":"OutOfDate"`)
		}, "TDX TCB status is OutOfDate"},
		{"older TDX microcode", func(k *tdxKit) {
			k.quote = resigned(t, k.quote, func(s []byte) { s[tdTEETCBSVNOffset+tdxLateMicrocodeByte] = 3 })
		}, "TDX TCB status is OutOfDate"},
		{"QE ISV SVN below every level", func(k *tdxKit) {
			k.qe = replaceOnce(t, k.qe, `"isvsvn":4`, `"isvsvn":250`)
		}, "QE ISVSVN"},
		{"debug TD", func(k *tdxKit) {
			k.quote = resigned(t, k.quote, func(s []byte) { s[tdAttributesOffset] |= 1 })
		}, "TD attributes are not allowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := *base
			tc.mutate(&k)
			_, err := k.verify()
			assert.ErrorContains(t, err, tc.err)
		})
	}
}

// Mutations that must keep the quote valid: the collateral windows include their bounds, and the allowed TD
// attribute bits.
func TestVerifyQuoteAccepted(t *testing.T) {
	base := startBoostKit(t)
	for _, tc := range []struct {
		name   string
		mutate func(k *tdxKit)
	}{
		{"TCB Info issued at the time", func(k *tdxKit) {
			k.tcb = replaceOnce(t, k.tcb, `"issueDate":"2026-11-23T00:00:00Z"`, `"issueDate":"2026-11-24T00:00:00Z"`)
		}},
		{"TCB Info expires at the time", func(k *tdxKit) {
			k.tcb = replaceOnce(t, k.tcb, `"nextUpdate":"2026-12-23T00:00:00Z"`, `"nextUpdate":"2026-11-24T00:00:00Z"`)
		}},
		{"QE Identity issued at the time", func(k *tdxKit) {
			k.qe = replaceOnce(t, k.qe, `"issueDate":"2026-11-23T00:00:00Z"`, `"issueDate":"2026-11-24T00:00:00Z"`)
		}},
		{"QE Identity expires at the time", func(k *tdxKit) {
			k.qe = replaceOnce(t, k.qe, `"nextUpdate":"2026-12-23T00:00:00Z"`, `"nextUpdate":"2026-11-24T00:00:00Z"`)
		}},
		{"all allowed TD attributes", func(k *tdxKit) {
			k.quote = resigned(t, k.quote, func(s []byte) {
				binary.LittleEndian.PutUint64(s[tdAttributesOffset:], allowedTDAttributes)
			})
		}},
		{"no TD attributes", func(k *tdxKit) {
			k.quote = resigned(t, k.quote, func(s []byte) { binary.LittleEndian.PutUint64(s[tdAttributesOffset:], 0) })
		}},
		{"TCB Info and QE Identity of 8192 bytes", func(k *tdxKit) {
			k.tcb = append(slices.Clone(k.tcb), bytes.Repeat([]byte{' '}, MaxPCSCollateralSize-len(k.tcb))...)
			k.qe = append(slices.Clone(k.qe), bytes.Repeat([]byte{'\n'}, MaxPCSCollateralSize-len(k.qe))...)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := *base
			tc.mutate(&k)
			_, err := k.verify()
			assert.NoError(t, err)
		})
	}
}

func TestVerifyQuoteDisallowedTDAttributes(t *testing.T) {
	base := startBoostKit(t)
	key := attestationKey(t)
	parts := splitV4Quote(t, base.quote)
	for bit := range 64 {
		if allowedTDAttributes&(uint64(1)<<bit) != 0 {
			continue
		}
		p := *parts
		p.signed = slices.Clone(parts.signed)
		binary.LittleEndian.PutUint64(p.signed[tdAttributesOffset:], uint64(1)<<bit)
		p.sign(t, key)
		k := *base
		k.quote = p.build()
		_, err := k.verify()
		assert.EqualError(t, err, "TD attributes are not allowed", "bit %d", bit)
	}
}

// td15Quote turns a version 4 TD 1.0 quote into a version 5 TD 1.5 quote with the given extra fields, signed
// with the attestation key.
func td15Quote(t testing.TB, quote, teeTCBSVN2, mrServiceTD []byte, change func(signed []byte)) []byte {
	t.Helper()
	p := splitV4Quote(t, quote)
	signed := slices.Clone(p.signed[:quoteHeaderSize])
	binary.LittleEndian.PutUint16(signed, quoteVersionWithExplicitBody)
	signed = binary.LittleEndian.AppendUint16(signed, quoteBodyTypeTD15)
	signed = binary.LittleEndian.AppendUint32(signed, td15ReportBodySize)
	signed = append(signed, p.signed[quoteHeaderSize:]...)
	signed = append(signed, teeTCBSVN2...)
	signed = append(signed, mrServiceTD...)
	p.signed = signed
	if change != nil {
		change(p.signed)
	}
	p.sign(t, attestationKey(t))
	return p.build()
}

func TestVerifyQuoteTD15(t *testing.T) {
	base := startBoostKit(t)
	teeTCBSVN := base.quote[tdTEETCBSVNOffset : tdTEETCBSVNOffset+quoteTCBSVNSize]
	mrServiceTD := bytes.Repeat([]byte{0x5a}, quoteMeasurementSize)

	k := *base
	k.quote = td15Quote(t, base.quote, teeTCBSVN, mrServiceTD, nil)
	q, err := ParseQuote(k.quote)
	require.NoError(t, err)
	require.IsType(t, &TD15ReportBody{}, q.Body)
	assert.Len(t, q.SignedMessage, v5SignatureLengthOffset)
	report, err := k.verify()
	require.NoError(t, err)
	assert.Equal(t, base.quote[tdMRTDOffset:tdMRTDOffset+quoteMeasurementSize], report.MRTD)
	keys, err := k.keys()
	require.NoError(t, err)
	assert.Equal(t, "b0c06f000000", hex.EncodeToString(keys.FMSPC))

	// Launched on older microcode, now current: the TD only needs relaunching, which is not UpToDate.
	launch := v5PrefixSize + tdTEETCBSVNOffset + tdxLateMicrocodeByte
	k.quote = td15Quote(t, base.quote, teeTCBSVN, mrServiceTD, func(s []byte) { s[launch] = 3 })
	_, err = k.verify()
	assert.EqualError(t, err, "TDX TCB status is TDRelaunchAdvised")

	// The TD attributes are those of the TD 1.0 part.
	attributes := v5PrefixSize + tdAttributesOffset
	k.quote = td15Quote(t, base.quote, teeTCBSVN, mrServiceTD, func(s []byte) { s[attributes] |= 1 })
	_, err = k.verify()
	assert.EqualError(t, err, "TD attributes are not allowed")
}

// testPCK is a PCK certificate chain generated for a test, valid at the StartBoost time: a root, a PCK CA with the
// Intel subject of the given common name, and a leaf that has the SGX extension of the given leaf (none if it is
// nil), with the CRLs of the root and the CA. The leaf key signs QE reports.
type testPCK struct {
	root, rootCRL, ca, pckCRL, leaf []byte
	caKey, leafKey                  *ecdsa.PrivateKey
}

func newTestPCK(t testing.TB, caCommonName string, sgxLeaf []byte) *testPCK {
	t.Helper()
	notBefore := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	notAfter := time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC)
	newKey := func() *ecdsa.PrivateKey {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		return key
	}
	create := func(tmpl, parent *x509.Certificate, pub any, signer *ecdsa.PrivateKey) (*x509.Certificate, []byte) {
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, signer)
		require.NoError(t, err)
		cert, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		return cert, der
	}
	revocationList := func(issuer *x509.Certificate, key *ecdsa.PrivateKey) []byte {
		der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
			Number: big.NewInt(1), ThisUpdate: notBefore, NextUpdate: notAfter,
		}, issuer, key)
		require.NoError(t, err)
		return der
	}
	var extensions []pkix.Extension
	if sgxLeaf != nil {
		sgx, err := x509.ParseCertificate(sgxLeaf)
		require.NoError(t, err)
		idx := slices.IndexFunc(sgx.Extensions, func(e pkix.Extension) bool { return e.Id.Equal(oidSGXExtension()) })
		require.GreaterOrEqual(t, idx, 0)
		extensions = append(extensions, sgx.Extensions[idx])
	}

	rootKey, caKey, leafKey := newKey(), newKey(), newKey()
	rootTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), RawSubject: intelSubject("Test SGX Root CA"),
		NotBefore: notBefore, NotAfter: notAfter, BasicConstraintsValid: true, IsCA: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	rootCert, rootDER := create(rootTmpl, rootTmpl, rootKey.Public(), rootKey)
	caCert, caDER := create(&x509.Certificate{
		SerialNumber: big.NewInt(2), RawSubject: intelSubject(caCommonName),
		NotBefore: notBefore, NotAfter: notAfter, BasicConstraintsValid: true, IsCA: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}, rootCert, caKey.Public(), rootKey)
	_, leafDER := create(&x509.Certificate{
		SerialNumber: big.NewInt(3), RawSubject: intelSubject("Intel SGX PCK Certificate"),
		NotBefore: notBefore, NotAfter: notAfter, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtraExtensions: extensions,
	}, caCert, leafKey.Public(), caKey)
	return &testPCK{
		root: rootDER, rootCRL: revocationList(rootCert, rootKey),
		ca: caDER, pckCRL: revocationList(caCert, caKey),
		leaf: leafDER, caKey: caKey, leafKey: leafKey,
	}
}

// kit returns the StartBoost kit with the generated chain in the quote and the generated root and CRLs. The change
// is applied to the quote's parts, then the QE report is signed with the leaf key.
func (p *testPCK) kit(t testing.TB, change func(q *v4Quote)) *tdxKit {
	t.Helper()
	k := *startBoostKit(t)
	q := splitV4Quote(t, k.quote)
	q.certData = pckChainText(p.leaf, p.ca, p.root)
	if change != nil {
		change(q)
	}
	digest := sha256.Sum256(q.qeReport)
	r, s, err := ecdsa.Sign(rand.Reader, p.leafKey, digest[:])
	require.NoError(t, err)
	q.qeSignature = append(r.FillBytes(make([]byte, sha256.Size)), s.FillBytes(make([]byte, sha256.Size))...)
	k.quote = q.build()
	k.root, k.rootCRL, k.pckCRL = p.root, p.rootCRL, p.pckCRL
	return &k
}

func TestPCKProcessorCA(t *testing.T) {
	sgxLeaf := splitV4Quote(t, startBoostKit(t).quote).chain(t)[0]
	p := newTestPCK(t, "Intel SGX PCK Processor CA", sgxLeaf)
	k := p.kit(t, nil)
	keys, err := k.keys()
	require.NoError(t, err)
	assert.Equal(t, QuoteCollateralKeys{
		FMSPC: []byte{0xb0, 0xc0, 0x6f, 0, 0, 0}, Role: RolePCKProcessor, PCKCAKey: rawPublicKey(t, p.caKey.Public()),
	}, keys)
	_, err = k.verify()
	assert.NoError(t, err)
}

// Checks of the QE report that need a re-signed QE report, so the QE report signature does not fail first.
func TestVerifyQuoteResignedQEReport(t *testing.T) {
	sgxLeaf := splitV4Quote(t, startBoostKit(t).quote).chain(t)[0]
	p := newTestPCK(t, "Intel SGX PCK Platform CA", sgxLeaf)
	reportData := func(q *v4Quote) []byte { return q.qeReport[enclaveReportBodySize-quoteReportDataSize:] }
	for _, tc := range []struct {
		name   string
		change func(q *v4Quote)
		err    string
	}{
		{"unchanged", nil, ""},
		{"nonzero byte after the attestation key hash", func(q *v4Quote) {
			reportData(q)[quoteReportDataSize-1] = 1
		}, "invalid attestation key binding"},
		{"nonzero first padding byte", func(q *v4Quote) {
			reportData(q)[sha256.Size] = 1
		}, "invalid attestation key binding"},
		{"attestation key not on the curve", func(q *v4Quote) {
			q.attestationKey = make([]byte, len(q.attestationKey))
			binding := sha256.Sum256(slices.Concat(q.attestationKey, q.authData))
			copy(reportData(q), binding[:])
		}, "invalid TDX report signature: failed to verify P-256 signature: invalid public key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := p.kit(t, tc.change).verify()
			if tc.err == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, tc.err)
		})
	}
}

func BenchmarkCollateralKeys(b *testing.B) {
	k := maxCollateralKit(b)
	for b.Loop() {
		if _, err := k.keys(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerifyQuote(b *testing.B) {
	k := maxCollateralKit(b)
	for b.Loop() {
		if _, err := k.verify(); err != nil {
			b.Fatal(err)
		}
	}
}
