package dcap_test

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/dcap"
)

// The tests below mirror the cases of Scala CollateralRegistrationTest (Waves PR #4165) that call P256Curve,
// DcapIssuer, DcapCollateralMetadata or DstackMrConfig directly. The cases that go through the registry
// contract or TdxQuoteVerifier belong to later plans.

func registrationFixture(t *testing.T, path ...string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{"testdata", "hearth"}, path...)...))
	require.NoError(t, err)
	return b
}

// langFixture reads a file of Scala's lang test resources, which Gowaves keeps in pkg/crypto/testdata.
func langFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "testdata", name))
	require.NoError(t, err)
	return b
}

func instantMillis(t *testing.T, s string) int64 {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	require.NoError(t, err)
	return v.UnixMilli()
}

// verifyP256 checks a signature as Scala's P256Curve.verify does: SHA256withECDSA over the message, with a raw
// 64-byte key and a raw 64-byte signature.
func verifyP256(t *testing.T, message, signature, key []byte) {
	t.Helper()
	digest := sha256.Sum256(message)
	ok, err := crypto.SecP256Verify(digest[:], key, signature)
	require.NoError(t, err)
	assert.True(t, ok)
}

// "rejects an expired CRL and trailing DER data".
func TestRegistrationExpiredCRLAndTrailingData(t *testing.T) {
	crl := langFixture(t, "IntelSGXRootCA.der")
	root := langFixture(t, "root-cert.bin")
	on := instantMillis(t, "2026-01-27T00:00:00Z")
	expiry := instantMillis(t, "2026-04-03T11:21:57Z")

	_, err := crypto.ValidateCRL(crl, root, expiry+1)
	assert.ErrorContains(t, err, "CRL is outside its validity window")
	_, err = crypto.ValidateCRL(append(append([]byte{}, crl...), 0), root, on)
	assert.ErrorContains(t, err, "expected one DER CRL")

	chain := [][]byte{langFixture(t, "platform-cert.bin"), root}
	_, err = crypto.ValidateCertificateChainOffline(chain, [][]byte{crl}, expiry)
	assert.NoError(t, err)
	_, err = crypto.ValidateCertificateChainOffline(chain, [][]byte{crl}, expiry+1)
	assert.ErrorContains(t, err, "CRL is outside its validity window")
}

// pckIssuerId of the Scala test, used by "registers an Intel PCK issuer once root CRL is available", "registers
// a real Intel PCK CRL", "registers CRLs under both overlapping PCK issuer keys", "rejects an issuer revoked by
// a newer root CRL" and the StartBoost run: the chain of a PCK CA and its root must be valid.
func TestRegistrationPCKIssuerChains(t *testing.T) {
	on := instantMillis(t, "2026-01-27T00:00:00Z")
	nov24 := instantMillis(t, "2026-11-24T00:00:00Z")
	for _, tc := range []struct {
		name       string
		cert, root []byte
		crl        []byte
		ts         int64
	}{
		{"Intel platform CA", langFixture(t, "platform-cert.bin"), langFixture(t, "root-cert.bin"),
			langFixture(t, "IntelSGXRootCA.der"), on},
		{"crl-renewal pck1", registrationFixture(t, "crl-renewal", "pck1.der"),
			registrationFixture(t, "crl-renewal", "root.der"), registrationFixture(t, "crl-renewal", "initial.der"),
			nov24},
		{"crl-renewal pck2", registrationFixture(t, "crl-renewal", "pck2.der"),
			registrationFixture(t, "crl-renewal", "root.der"), registrationFixture(t, "crl-renewal", "initial.der"),
			nov24},
		{"test PCK CA", registrationFixture(t, "test-pck-ca.der"), registrationFixture(t, "test-root.der"),
			registrationFixture(t, "test-root-crl.der"), nov24},
		{"StartBoost PCK CA", registrationFixture(t, "startboost", "issuer.der"),
			registrationFixture(t, "startboost", "root.der"), registrationFixture(t, "startboost", "root-crl.der"),
			nov24},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, err := crypto.ValidateCertificateChainOffline([][]byte{tc.cert, tc.root}, [][]byte{tc.crl}, tc.ts)
			require.NoError(t, err)
			assert.Len(t, key, crypto.P256RawPubKeySize)
			role, err := dcap.IssuerRole(tc.cert)
			require.NoError(t, err)
			assert.Equal(t, dcap.RolePCKPlatform, role)
		})
	}
	// The two overlapping PCK CAs share a name but have different keys, so their issuer ids differ.
	root := registrationFixture(t, "crl-renewal", "root.der")
	initial := registrationFixture(t, "crl-renewal", "initial.der")
	k1, err := crypto.ValidateCertificateChainOffline(
		[][]byte{registrationFixture(t, "crl-renewal", "pck1.der"), root}, [][]byte{initial}, nov24)
	require.NoError(t, err)
	k2, err := crypto.ValidateCertificateChainOffline(
		[][]byte{registrationFixture(t, "crl-renewal", "pck2.der"), root}, [][]byte{initial}, nov24)
	require.NoError(t, err)
	assert.NotEqual(t, sha256.Sum256(k1), sha256.Sum256(k2))
	// After the root revokes it, the test PCK CA has no issuer id.
	_, err = crypto.ValidateCertificateChainOffline(
		[][]byte{registrationFixture(t, "test-pck-ca.der"), registrationFixture(t, "test-root.der")},
		[][]byte{registrationFixture(t, "test-root-crl-revoked.der")}, nov24)
	assert.ErrorContains(t, err, "revoked")
}

// "rejects duplicate JSON fields and trailing tokens".
func TestRegistrationDuplicateFieldsAndTrailingTokens(t *testing.T) {
	body := string(registrationFixture(t, "intel-qe-identity.body.json"))
	_, err := dcap.ParseCollateralMetadata(dcap.CollateralTDQEIdentity, []byte(body))
	require.NoError(t, err)

	duplicate := `{"id":"TD_QE",` + body[1:]
	_, err = dcap.ParseCollateralMetadata(dcap.CollateralTDQEIdentity, []byte(duplicate))
	assert.ErrorContains(t, err, "duplicate member name")
	_, err = dcap.ParseCollateralMetadata(dcap.CollateralTDQEIdentity, []byte(body+"{}"))
	assert.ErrorContains(t, err, "trailing content")
	_, err = dcap.ParseCollateralMetadata(dcap.CollateralTDXTCBInfo, []byte(body))
	assert.ErrorContains(t, err, "unsupported DCAP collateral profile")
}

// "authenticates two dstack VMs with the same OS measurements and different MR configs", without the quote
// verification of plan 06.
func TestRegistrationDstackVMs(t *testing.T) {
	at := instantMillis(t, "2026-12-11T00:00:00Z")
	root := registrationFixture(t, "dstack-v3", "root.der")
	assert.Equal(t, registrationFixture(t, "intel-root.der"), root)
	key, err := crypto.ValidateCertificateChainOffline(
		[][]byte{registrationFixture(t, "dstack-v3", "tcb-signer.der"), root},
		[][]byte{registrationFixture(t, "dstack-v3", "root-crl.der")}, at)
	require.NoError(t, err)
	for _, name := range []string{"tcb", "qe"} {
		verifyP256(t, registrationFixture(t, "dstack-v3", name+".json"),
			registrationFixture(t, "dstack-v3", name+".sig"), key)
	}
	composeA, kmsA, err := dcap.ParseDstackMrConfig(registrationFixture(t, "dstack-v3", "a.mr-config.json"))
	require.NoError(t, err)
	composeB, kmsB, err := dcap.ParseDstackMrConfig(registrationFixture(t, "dstack-v3", "b.mr-config.json"))
	require.NoError(t, err)
	assert.Equal(t, composeA, composeB)
	assert.Equal(t, kmsA, kmsB)
}

// "keeps the private node's devnet kit verifiable from 2026-12-01 to 2036-11-30", without the quote verification
// of plan 06.
func TestRegistrationDevnetKit(t *testing.T) {
	kit := func(name string) []byte { return registrationFixture(t, "devnet", name) }
	root, rootCRL, pckIssuer, pckCRL, signer :=
		kit("root.der"), kit("root-crl.der"), kit("pck-issuer.der"), kit("pck-crl.der"), kit("tcb-signer.der")

	roles := map[string]string{"pck-issuer.der": dcap.RolePCKPlatform, "tcb-signer.der": dcap.RoleTCBSigning}
	for cert, want := range roles {
		role, err := dcap.IssuerRole(kit(cert))
		require.NoError(t, err)
		assert.Equal(t, want, role)
	}

	for _, s := range []string{"2026-12-01T00:00:00Z", "2036-11-30T00:00:00Z"} {
		t.Run(s, func(t *testing.T) {
			at := instantMillis(t, s)
			_, err := crypto.ValidateCertificateChainOffline([][]byte{pckIssuer, root}, [][]byte{rootCRL}, at)
			require.NoError(t, err)
			_, err = crypto.ValidateCRL(pckCRL, pckIssuer, at)
			require.NoError(t, err)
			key, err := crypto.ValidateCertificateChainOffline([][]byte{signer, root}, [][]byte{rootCRL}, at)
			require.NoError(t, err)
			for _, c := range []struct {
				kind int64
				name string
			}{{dcap.CollateralTDXTCBInfo, "tcb"}, {dcap.CollateralTDQEIdentity, "qe"}} {
				body := kit(c.name + ".json")
				verifyP256(t, body, kit(c.name+".sig"), key)
				m, mErr := dcap.ParseCollateralMetadata(c.kind, body)
				require.NoError(t, mErr)
				assert.GreaterOrEqual(t, at, m.IssueDate)
				assert.LessOrEqual(t, at, m.NextUpdate)
			}
		})
	}
}

// The StartBoost run parses the devnet MR config before it sets the registry policy.
func TestRegistrationStartBoostMrConfig(t *testing.T) {
	compose, kms, err := dcap.ParseDstackMrConfig(registrationFixture(t, "devnet", "mr-config.json"))
	require.NoError(t, err)
	assert.Len(t, compose, sha256.Size)
	assert.NotEmpty(t, kms)
}
