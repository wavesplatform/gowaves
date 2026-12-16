package dcap

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

// Tests ported from Scala's PckCertificateChainTest at b5beb9aa71.

const (
	testPEMBegin = "-----BEGIN CERTIFICATE-----\n"
	testPEMEnd   = "-----END CERTIFICATE-----\n"
)

// quoteV4PEM is the type 5 data of quotev4.hex: three certificates without a NUL at the end.
func quoteV4PEM(t testing.TB) string {
	t.Helper()
	frame := quoteV4(t)
	pem := frame[v4PEMOffset:]
	require.EqualValues(t, len(pem), u32At(frame, v4PCKCertSizeOffset))
	require.Len(t, pem, 3677)
	return string(pem)
}

// splitPEMBlocks splits PEM text after each END line, as Scala's split(end).map(_ + end) does.
func splitPEMBlocks(t testing.TB, pem string) []string {
	t.Helper()
	parts := strings.SplitAfter(pem, testPEMEnd)
	require.Empty(t, parts[len(parts)-1])
	return parts[:len(parts)-1]
}

// encodeTestBlock is the encode helper of the Scala test: Base64 in lines of 64 characters.
func encodeTestBlock(der []byte) string {
	const lineChars = 64
	s := base64.StdEncoding.EncodeToString(der)
	var b strings.Builder
	b.WriteString(testPEMBegin)
	for len(s) > lineChars {
		b.WriteString(s[:lineChars])
		b.WriteByte('\n')
		s = s[lineChars:]
	}
	b.WriteString(s)
	b.WriteByte('\n')
	b.WriteString(testPEMEnd)
	return b.String()
}

// blockDER decodes the Base64 body of one block.
func blockDER(t testing.TB, block string) []byte {
	t.Helper()
	body := strings.TrimSuffix(strings.TrimPrefix(block, testPEMBegin), testPEMEnd)
	der, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\n", ""))
	require.NoError(t, err)
	return der
}

func rejectPCKChain(t *testing.T, input string) {
	t.Helper()
	certs, err := ParsePCKChain([]byte(input))
	assert.ErrorIs(t, err, ErrInvalidPCKChain)
	assert.EqualError(t, err, "invalid PCK certificate chain")
	assert.Nil(t, certs)
}

func TestParsePCKChainAcceptsIntelChain(t *testing.T) {
	pem := quoteV4PEM(t)
	blocks := splitPEMBlocks(t, pem)
	require.Len(t, blocks, 3)
	certs, err := ParsePCKChain([]byte(pem))
	require.NoError(t, err)
	require.Len(t, certs, 3)
	for i, c := range certs {
		assert.Equal(t, blocks[i], encodeTestBlock(c.Raw))
	}
}

func TestParsePCKChainRejectsCriticalFlagNotDER(t *testing.T) {
	pem := quoteV4PEM(t)
	blocks := splitPEMBlocks(t, pem)
	der := blockDER(t, blocks[0])
	flag := bytes.Index(der, []byte{1, 1, 0xff})
	require.GreaterOrEqual(t, flag, 0)
	for _, value := range []byte{1, 0} {
		changed := slices.Clone(der)
		changed[flag+2] = value
		rejectPCKChain(t, encodeTestBlock(changed)+blocks[1]+blocks[2])
	}
}

func TestParsePCKChainRequiresByteIdenticalNames(t *testing.T) {
	pem := quoteV4PEM(t)
	blocks := splitPEMBlocks(t, pem)
	certs, err := ParsePCKChain([]byte(pem))
	require.NoError(t, err)
	for i, c := range certs {
		name := c.RawIssuer
		at := bytes.Index(name, []byte("Intel"))
		require.GreaterOrEqual(t, at, 0)
		changed := slices.Clone(name)
		changed[at] = 'i'
		assert.True(t, crypto.EqualX500Names(changed, name), "Java's X500Principal.equals ignores the case")

		der := slices.Clone(c.Raw)
		pos := bytes.Index(der, name)
		require.GreaterOrEqual(t, pos, 0)
		copy(der[pos:], changed)
		modified := slices.Clone(blocks)
		modified[i] = encodeTestBlock(der)
		rejectPCKChain(t, strings.Join(modified, ""))
	}
}

func TestParsePCKChainRejectsWrongCertificates(t *testing.T) {
	pem := quoteV4PEM(t)
	blocks := splitPEMBlocks(t, pem)
	leaf, issuer, root := blocks[0], blocks[1], blocks[2]
	for _, input := range []string{
		"", leaf, leaf + issuer, pem + root, leaf + leaf + root, leaf + root + root, issuer + issuer + root,
	} {
		rejectPCKChain(t, input)
	}
	for _, order := range [][]int{{0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		rejectPCKChain(t, blocks[order[0]]+blocks[order[1]]+blocks[order[2]])
	}
}

func TestParsePCKChainRejectsNUL(t *testing.T) {
	pem := quoteV4PEM(t)
	for i := 0; i <= len(pem); i++ {
		rejectPCKChain(t, pem[:i]+"\x00"+pem[i:])
	}
	rejectPCKChain(t, pem+strings.Repeat("\x00", 71))
	rejectPCKChain(t, pem[:len(pem)-1]+"\x00")
}

func TestParsePCKChainRejectsSurroundingData(t *testing.T) {
	pem := quoteV4PEM(t)
	blocks := splitPEMBlocks(t, pem)
	leaf, issuer, root := blocks[0], blocks[1], blocks[2]
	for _, junk := range []string{" ", "\t", "\n", "\r", "garbage", "# comment\n", "-----BEGIN CRL-----\n"} {
		rejectPCKChain(t, junk+pem)
		rejectPCKChain(t, leaf+junk+issuer+root)
		rejectPCKChain(t, leaf+issuer+junk+root)
		rejectPCKChain(t, pem+junk)
	}
	for _, prefix := range []string{"\xff", "\xef\xbb\xbf"} {
		rejectPCKChain(t, prefix+pem)
	}
}

func TestParsePCKChainRequiresExactText(t *testing.T) {
	pem := quoteV4PEM(t)
	for _, input := range []string{
		pem[1:],
		pem[:len(pem)-1],
		pem[:len(pem)-len(testPEMEnd)],
		strings.ReplaceAll(pem, "\n", "\r\n"),
		strings.ReplaceAll(pem, "\n", "\r"),
		strings.Replace(pem, "BEGIN", "begin", 1),
		strings.Replace(pem, "END", "end", 1),
		strings.ReplaceAll(pem, "CERTIFICATE", "X509 CERTIFICATE"),
		strings.Replace(pem, "CERTIFICATE", "CERTIFICATE ", 1),
		strings.ReplaceAll(pem, testPEMBegin, testPEMBegin+"Header: value\n"),
	} {
		rejectPCKChain(t, input)
	}
}

func TestParsePCKChainRequiresCanonicalBase64(t *testing.T) {
	blocks := splitPEMBlocks(t, quoteV4PEM(t))
	leaf, issuer, root := blocks[0], blocks[1], blocks[2]
	body := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(root, testPEMBegin), testPEMEnd), "\n")
	require.True(t, strings.HasSuffix(body, "I="))
	replaceAt := func(i int, c string) string { return body[:i] + c + body[i+1:] }
	insertAt := func(i int, s string) string { return body[:i] + s + body[i:] }
	for _, invalid := range []string{
		"",
		strings.ReplaceAll(body, "\n", ""),
		strings.ReplaceAll(body, "\n", "\n\n"),
		insertAt(63, "\n"),
		insertAt(1, " "),
		insertAt(1, "\t"),
		replaceAt(0, "-"),
		replaceAt(0, "_"),
		replaceAt(2, "="),
		body[:len(body)-1],
		body + "=",
		body[:len(body)-2] + "J=",
	} {
		rejectPCKChain(t, leaf+issuer+testPEMBegin+invalid+"\n"+testPEMEnd)
	}
}

func TestParsePCKChainRejectsBadDER(t *testing.T) {
	blocks := splitPEMBlocks(t, quoteV4PEM(t))
	leaf, issuer, root := blocks[0], blocks[1], blocks[2]
	der := blockDER(t, leaf)
	rejectPCKChain(t, string(der))
	for _, invalid := range [][]byte{
		{1},
		der[:len(der)-1],
		append(slices.Clone(der), der...),
		append(slices.Clone(der), 0),
		make([]byte, 4097),
		[]byte(leaf),
	} {
		rejectPCKChain(t, encodeTestBlock(invalid)+issuer+root)
	}
}

func TestParsePCKChainCapturedChainsEndWithNUL(t *testing.T) {
	for _, raw := range [][]byte{
		dcapQuote(t, "testnet-startboost-51018.hex"),
		readTestdata(t, "dcap", "quotev5.dat"),
	} {
		q, err := ParseQuote(raw)
		require.NoError(t, err)
		data := q.Signature.CertData.Data
		require.True(t, q.Signature.CertData.IsPCKCertChain())
		require.Len(t, data, 3678)
		require.Zero(t, data[len(data)-1])
		_, err = ParsePCKChain(data)
		require.ErrorIs(t, err, ErrInvalidPCKChain)
		certs, err := ParsePCKChain(data[:len(data)-1])
		require.NoError(t, err)
		assert.Len(t, certs, 3)
	}
}

// TestParsePCKChainRulesAfterLoading checks inputs of testdata/pck-chain whose certificates all load and are in
// canonical DER, so that only the rule named in the case rejects them.
func TestParsePCKChainRulesAfterLoading(t *testing.T) {
	for _, tc := range []struct {
		input  string
		accept bool
	}{
		{"der-size-4096.pem", true},         // The largest certificate.
		{"der-size-4097.pem", false},        // One byte above pckMaxCertificate.
		{"chain-leaf-from-root.pem", false}, // A leaf issued by the root, as [leaf, root, root]: the CA is the root.
		{"chain-root-not-ca.pem", false},    // A self-issued root without basic constraints.
	} {
		t.Run(tc.input, func(t *testing.T) {
			data := readTestdata(t, "pck-chain", "inputs", tc.input)
			blocks := splitPEMBlocks(t, string(data))
			require.Len(t, blocks, pckChainLength)
			for i, block := range blocks {
				der := blockDER(t, block)
				_, err := crypto.ParseDERCertificate(der)
				require.NoError(t, err, "certificate %d", i)
				require.NoError(t, checkCanonicalCertificate(der), "certificate %d", i)
			}
			certs, err := ParsePCKChain(data)
			if tc.accept {
				require.NoError(t, err)
				assert.Len(t, certs, pckChainLength)
			} else {
				assert.ErrorIs(t, err, ErrInvalidPCKChain)
			}
		})
	}
}

// pckChainOpenDifference is an input of testdata/pck-chain on which Gowaves and Scala at b5beb9aa71 give
// different results (see "Open differences" in the plan 20261222-12). All of them are differences of the
// certificate loader crypto.ParseDERCertificate, not of the chain parser: the canonical DER check passes on every
// certificate of these inputs.
type pckChainOpenDifference struct {
	input   string
	scala   string // Result of Scala's parser, column "scala" of results.tsv.
	gowaves string // Present result of ParsePCKChain.
	cert    int    // Index of the changed certificate: 0 is the leaf, 1 the CA.
	loader  string // Error of crypto.ParseDERCertificate on the changed certificate, empty if it loads.
}

// pckChainOpenDifferences returns the open rows. Scala reads the certificates with Java's X509CertImpl, which
// ignores a non-critical extension it cannot parse and does not check the values that Go's x509 parser checks;
// Go's parser rejects these certificates. The last row is the other way round: Java's key factory fails on the
// DH parameters, Go keeps a key algorithm it does not know.
func pckChainOpenDifferences() []pckChainOpenDifference {
	return []pckChainOpenDifference{
		// Leaf with basic constraints cA true and path length -1, critical and not critical. Scala: accepted, Java
		// reads the leaf as not a CA (getBasicConstraints is -1). Gowaves: rejected, Go fails on the negative length.
		{"cert-leaf-bc-ca-pathm1-c.pem", "accept", "reject", 0, "invalid basic constraints"},
		{"cert-leaf-bc-ca-pathm1-n.pem", "accept", "reject", 0, "invalid basic constraints"},
		// Leaf with cA true and a 9-byte path length, not critical. Scala: accepted, Java drops the extension it
		// cannot parse, so the leaf is not a CA. Gowaves: rejected, Go fails on the length.
		{"cert-leaf-bc-ca-pathhuge-n.pem", "accept", "reject", 0, "invalid basic constraints"},
		// Leaf with basic constraints that is not a sequence, not critical. Scala: accepted, the extension is dropped.
		// Gowaves: rejected.
		{"cert-leaf-bc-garbage-n.pem", "accept", "reject", 0, "invalid basic constraints"},
		// CA with cA encoded as 0x01 inside the extension value, critical and not critical. Scala: accepted, Java reads
		// any non-zero byte as true and BouncyCastle does not re-encode extension values. Gowaves: rejected, Go
		// requires 0xff.
		{"cert-issuer-bc-true01-c.pem", "accept", "reject", 1, "invalid basic constraints"},
		{"cert-issuer-bc-true01-n.pem", "accept", "reject", 1, "invalid basic constraints"},
		// The same with cA encoded as 0xac, critical. Scala: accepted. Gowaves: rejected.
		{"cert-issuer-bc-trueac-c.pem", "accept", "reject", 1, "invalid basic constraints"},
		// Negative serial number of the leaf and of the CA, valid DER. Scala: accepted. Gowaves: rejected.
		{"cert-leaf-negserial.pem", "accept", "reject", 0, "negative serial number"},
		{"cert-issuer-negserial.pem", "accept", "reject", 1, "negative serial number"},
		// Leaf with a malformed subject alternative name, not critical. Scala: accepted, the extension is dropped.
		// Gowaves: rejected.
		{"cert-leaf-san-garbage.pem", "accept", "reject", 0, "invalid subject alternative names"},
		// Leaf with a key usage that has a set unused bit, critical and not critical. Scala: accepted, Java ignores
		// the unused bits. Gowaves: rejected.
		{"cert-leaf-ku-unusedbits-c.pem", "accept", "reject", 0, "invalid key usage"},
		{"cert-leaf-ku-unusedbits-n.pem", "accept", "reject", 0, "invalid key usage"},
		// Leaf key with the X9.42 DH algorithm and P-256 parameters. Scala: rejected, Java's key factory fails.
		// Gowaves: accepted, the loader keeps a key algorithm it does not know and the chain is well formed.
		{"cert-leaf-key-dh.pem", "reject", "accept", 0, ""},
	}
}

// TestParsePCKChainOpenDifferences pins the present Gowaves result of each open row and checks that the
// difference comes from the certificate loader: the canonical DER check passes on every certificate of the input.
func TestParsePCKChainOpenDifferences(t *testing.T) {
	for _, tc := range pckChainOpenDifferences() {
		t.Run(tc.input, func(t *testing.T) {
			require.NotEqual(t, tc.scala, tc.gowaves)
			data, err := os.ReadFile(filepath.Join("testdata", "pck-chain", "inputs", tc.input))
			require.NoError(t, err)
			_, err = ParsePCKChain(data)
			if tc.gowaves == "accept" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrInvalidPCKChain)
			}
			blocks := splitPEMBlocks(t, string(data))
			require.Len(t, blocks, pckChainLength)
			for i, block := range blocks {
				der := blockDER(t, block)
				require.NoError(t, checkCanonicalCertificate(der), "certificate %d", i)
				_, lErr := crypto.ParseDERCertificate(der)
				if i == tc.cert && tc.loader != "" {
					require.ErrorContains(t, lErr, tc.loader, "certificate %d", i)
				} else {
					require.NoError(t, lErr, "certificate %d", i)
				}
			}
		})
	}
}

// TestParsePCKChainInputs runs the inputs of testdata/pck-chain with the results of Scala's parser at b5beb9aa71
// (column "scala" of results.tsv) as the expected results. On the open differences it expects the recorded
// Gowaves result instead.
func TestParsePCKChainInputs(t *testing.T) {
	open := make(map[string]pckChainOpenDifference)
	for _, d := range pckChainOpenDifferences() {
		open[d.input] = d
	}
	dir := filepath.Join("testdata", "pck-chain")
	f, err := os.Open(filepath.Join(dir, "results.tsv"))
	require.NoError(t, err)
	defer func() { require.NoError(t, f.Close()) }()
	s := bufio.NewScanner(f)
	require.True(t, s.Scan())
	header := strings.Split(s.Text(), "\t")
	scala := slices.Index(header, "scala")
	require.Positive(t, scala)
	n := 0
	for s.Scan() {
		row := strings.Split(s.Text(), "\t")
		require.Len(t, row, len(header))
		name, expected := row[0], row[scala]
		n++
		t.Run(name, func(t *testing.T) {
			data, rErr := os.ReadFile(filepath.Join(dir, "inputs", name))
			require.NoError(t, rErr)
			_, pErr := ParsePCKChain(data)
			got := "accept"
			if pErr != nil {
				got = "reject"
			}
			if d, ok := open[name]; ok {
				require.Equal(t, d.scala, expected, "Scala result of an open difference")
				assert.Equal(t, d.gowaves, got, "Gowaves result of an open difference")
				return
			}
			assert.Equal(t, expected, got)
		})
	}
	require.NoError(t, s.Err())
	entries, err := os.ReadDir(filepath.Join(dir, "inputs"))
	require.NoError(t, err)
	assert.Len(t, entries, n)
	for name := range open {
		assert.FileExists(t, filepath.Join(dir, "inputs", name))
	}
}

// TestCheckCanonicalCertificate checks the leaf certificates of the canon-* inputs of testdata/pck-chain, changed
// copies of the leaf of ok.pem, one by one. The results were taken from the Java copy of Scala's parser on JDK
// 21.0.13 with BouncyCastle 1.87 and Conscrypt 2.10.0: javaParses is P256Curve.derCertificate, canonical is
// isCanonicalDer (false also where BouncyCastle throws). goLoaderRejects marks BER that Java's certificate parser
// reads and crypto.ParseDERCertificate rejects (see "BER inside the signed part" in the plan of
// validateCertificateChainOffline); the canonical DER check rejects these certificates anyway, so the chain parser
// gives Scala's result.
func TestCheckCanonicalCertificate(t *testing.T) {
	for _, tc := range []struct {
		input           string
		javaParses      bool
		canonical       bool
		goLoaderRejects bool
	}{
		{"ok.pem", true, true, false},
		// An explicit version 1 is left out by the new TBSCertificate; version 2 and an absent version are kept.
		{"canon-version-explicit-v1.pem", true, false, false},
		{"canon-version-absent-v1.pem", true, true, false},
		{"canon-version-v2.pem", true, true, false},
		// A critical flag that is false is left out, and true is encoded as 0xff.
		{"canon-ext-critical-false.pem", true, false, false},
		{"canon-ext-critical-01.pem", true, false, true},
		{"canon-ext-noncritical.pem", true, true, false},
		{"canon-ext-octets-constructed.pem", true, false, true},
		{"canon-ext-repeated.pem", false, false, false},
		{"canon-ext-empty.pem", true, true, false},
		{"canon-ext-trailing-in-3.pem", true, false, false},    // BouncyCastle: object implicit - explicit expected.
		{"canon-ext-trailing-after-3.pem", true, false, false}, // BouncyCastle: unknown tag encountered: 4.
		{"canon-empty-issuer.pem", false, false, false},
		// The elements of a SET are sorted by their encodings.
		{"canon-rdn-sorted.pem", true, true, false},
		{"canon-rdn-unsorted.pem", true, false, false},
		{"canon-rdn-empty-set.pem", true, true, false},
		{"canon-len-nonminimal-serial.pem", true, false, true},
		{"canon-subject-cn-constructed.pem", true, false, false}, // BouncyCastle: unknown tag 19 encountered.
		{"canon-subject-indefinite-set.pem", true, false, true},
		// Unique identifiers: the unused bits are cleared, the order is fixed and the form is primitive.
		{"canon-uid-clear.pem", true, true, false},
		{"canon-uid-unusedbits.pem", true, false, false},
		{"canon-uid-both.pem", true, true, false},
		{"canon-uid-reversed.pem", true, false, false}, // BouncyCastle: tag [1] repeated or out of order.
		{"canon-uid-constructed.pem", true, false, false},
		// A GeneralizedTime in UTC is encoded with seconds and a fraction after '.' without trailing zeros; one
		// with an offset and a UTCTime are kept.
		{"canon-time-gen.pem", true, true, false},
		{"canon-time-gen-frac.pem", true, true, false},
		{"canon-time-gen-frac0.pem", true, false, false},
		{"canon-time-gen-comma.pem", true, false, false},
		{"canon-time-gen-nosec.pem", true, false, false},
		{"canon-time-gen-offset.pem", true, true, false},
		{"canon-time-utc-offset.pem", true, true, false},
		{"canon-time-utc-nosec.pem", true, true, false},
		{"canon-alg-null-params.pem", true, true, false},
		// Parameters of the signature algorithm, inside and outside the TBSCertificate. Go's x509 parser keeps them
		// unread, so only the canonical DER check rejects constructed strings and EXTERNALs that DER encodes again.
		{"canon-alg-octets.pem", true, true, false},
		{"canon-alg-octets-constructed.pem", true, false, false},
		{"canon-alg-bits-constructed.pem", true, false, false},
		{"canon-alg-external-0.pem", true, true, false},
		{"canon-alg-external-1.pem", true, true, false},
		{"canon-alg-external-1-constructed.pem", true, false, false},
		{"canon-alg-external-2.pem", true, true, false},
		{"canon-alg-external-2-unusedbits.pem", true, false, false},
		// Extra fields by version: none in version 1, unique identifiers but no extensions in version 2.
		{"canon-version-v1-ext.pem", false, false, false},
		{"canon-version-v1-uid.pem", false, false, false},
		{"canon-version-v2-ext.pem", false, false, false},
		{"canon-version-v2-uid.pem", true, true, false},
	} {
		t.Run(tc.input, func(t *testing.T) {
			data := readTestdata(t, "pck-chain", "inputs", tc.input)
			der := blockDER(t, splitPEMBlocks(t, string(data))[0])
			_, pErr := crypto.ParseDERCertificate(der)
			assert.Equal(t, tc.javaParses && !tc.goLoaderRejects, pErr == nil, "ParseDERCertificate: %v", pErr)
			cErr := checkCanonicalCertificate(der)
			assert.Equal(t, tc.canonical, cErr == nil, "checkCanonicalCertificate: %v", cErr)
			_, err := ParsePCKChain(data)
			assert.Equal(t, tc.javaParses && tc.canonical, err == nil)
		})
	}
}

func TestIsDERGeneralizedTime(t *testing.T) {
	for _, tc := range []struct {
		time string
		der  bool
	}{
		{"20501231235959Z", true},
		{"20501231235959.5Z", true},
		{"20501231235959.0005Z", true},
		{"20501231235959.50Z", false},
		{"20501231235959.0Z", false},
		{"20501231235959,5Z", false},
		{"205012312359Z", false},
		{"2050123123Z", false},
		{"2050123123.5Z", false},
		{"20501231235959+0100", true},
		{"20501231235959", true},
	} {
		c := []byte(tc.time)
		require.True(t, isBCValidGeneralizedTime(c), tc.time)
		assert.Equal(t, tc.der, isDERGeneralizedTime(c), tc.time)
	}
}

func TestCompareBCSetEncodings(t *testing.T) {
	assert.Negative(t, compareBCSetEncodings([]byte{0x30, 0x0f, 0x06}, []byte{0x30, 0x10, 0x06}))
	assert.Positive(t, compareBCSetEncodings([]byte{0x31, 0x01, 0x00}, []byte{0x30, 0x02, 0x00, 0x00}))
	assert.Negative(t, compareBCSetEncodings([]byte{0x24, 0x01, 0x00}, []byte{0x05, 0x00}), "constructed bit ignored")
	assert.Zero(t, compareBCSetEncodings([]byte{0x30, 0x00}, []byte{0x30, 0x00}))
}

func TestAppendBCIdentifierAndLength(t *testing.T) {
	assert.Equal(t, []byte{0x30}, bcIdentifier(0, true, bcTagSequence))
	assert.Equal(t, []byte{0x81}, bcIdentifier(berContextSpecific, false, 1))
	assert.Equal(t, []byte{0x9f, 0x1f}, bcIdentifier(berContextSpecific, false, 31))
	assert.Equal(t, []byte{0x7f, 0x81, 0x00}, bcIdentifier(0x40, true, 128))
	assert.Equal(t, []byte{0x7f}, appendDERLength(nil, 127))
	assert.Equal(t, []byte{0x81, 0x80}, appendDERLength(nil, 128))
	assert.Equal(t, []byte{0x82, 0x01, 0x00}, appendDERLength(nil, 256))
	for _, der := range [][]byte{
		{0x9f, 0x1f, 0x00},
		{0x7f, 0x81, 0x00, 0x02, 0x05, 0x00},
		{0x30, 0x81, 0x80, 0x04, 0x7e},
	} {
		if len(der) == 5 {
			der = append(der, make([]byte, 0x7e)...)
		}
		e, err := parseBCElement(der)
		require.NoError(t, err)
		encoded, err := e.der()
		require.NoError(t, err)
		assert.Equal(t, der, encoded)
	}
}

func pckChainFuzzSeeds(f *testing.F) [][]byte {
	pem := quoteV4PEM(f)
	seeds := [][]byte{[]byte(pem), readTestdata(f, "pck-chain", "inputs", "ok.pem")}
	entries, err := os.ReadDir(filepath.Join("testdata", "pck-chain", "inputs"))
	require.NoError(f, err)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "canon-") {
			seeds = append(seeds, readTestdata(f, "pck-chain", "inputs", e.Name()))
		}
	}
	return seeds
}

// FuzzParsePCKChain checks that the parser does not panic and that every accepted input is exactly the three
// certificates encoded again.
func FuzzParsePCKChain(f *testing.F) {
	for _, s := range pckChainFuzzSeeds(f) {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		certs, err := ParsePCKChain(data)
		if err != nil {
			require.ErrorIs(t, err, ErrInvalidPCKChain)
			require.Nil(t, certs)
			return
		}
		require.Len(t, certs, 3)
		var b strings.Builder
		for _, c := range certs {
			b.WriteString(encodeTestBlock(c.Raw))
		}
		require.Equal(t, string(data), b.String())
	})
}

// FuzzCheckCanonicalCertificate feeds DER directly to the canonical check, which Base64 hides from
// FuzzParsePCKChain. It only checks that the check does not panic: comparing the encoding again with the input is
// what the check itself does.
func FuzzCheckCanonicalCertificate(f *testing.F) {
	for _, s := range pckChainFuzzSeeds(f) {
		blocks := splitPEMBlocks(f, string(s))
		f.Add(blockDER(f, blocks[0]))
	}
	f.Fuzz(func(_ *testing.T, der []byte) {
		_ = checkCanonicalCertificate(der)
	})
}
