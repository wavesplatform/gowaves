package crypto

import (
	"bytes"
	"testing"
)

func addHearthSeeds(f *testing.F, names ...string) [][]byte {
	seeds := make([][]byte, 0, len(names))
	for _, name := range names {
		seeds = append(seeds, readHearthFixture(f, name))
	}
	return seeds
}

func FuzzParseDERCertificate(f *testing.F) {
	for _, seed := range addHearthSeeds(f, "test-root.der", "test-pck-ca.der", "intel-root.der", "signing.der") {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, der []byte) {
		cert, err := ParseDERCertificate(der)
		if err == nil && !bytes.Equal(cert.Raw, der) {
			t.Fatal("accepted input is not a single DER certificate")
		}
	})
}

func FuzzValidateCRL(f *testing.F) {
	seeds := addHearthSeeds(f, "test-root-crl.der", "test-root.der", "crl-without-number.der",
		"crl-without-number-issuer.der")
	f.Add(seeds[0], seeds[1], int64(1795564800000))
	f.Add(seeds[2], seeds[3], int64(1795564800000))
	f.Fuzz(func(t *testing.T, crl, issuer []byte, ts int64) {
		v, err := ValidateCRL(crl, issuer, ts)
		if err != nil {
			return
		}
		const maxCRLNumberBits = 160
		if v.ThisUpdate > ts || ts > v.NextUpdate {
			t.Fatalf("accepted CRL outside its window [%d, %d] at %d", v.ThisUpdate, v.NextUpdate, ts)
		}
		if v.Number.Sign() < 0 || v.Number.BitLen() > maxCRLNumberBits {
			t.Fatalf("accepted CRL number %s", v.Number)
		}
	})
}

func FuzzEqualX500Names(f *testing.F) {
	f.Add(testDERName("CN", "Intel SGX PCK Platform CA", "O", "Intel Corporation"),
		testDERName("CN", "intel sgx  pck platform ca", "O", "INTEL CORPORATION"))
	f.Add(utf8CN("a"+cps(0x3a3)), utf8CN("a"+cps(0x3f2)))
	f.Fuzz(func(t *testing.T, a, b []byte) {
		if EqualX500Names(a, b) != EqualX500Names(b, a) {
			t.Fatal("name equality is not symmetric")
		}
		if _, err := parseX500Name(a); err == nil && !EqualX500Names(a, a) {
			t.Fatal("name is not equal to itself")
		}
	})
}

func FuzzValidateCertificateChainOffline(f *testing.F) {
	seeds := addHearthSeeds(f, "test-pck-ca.der", "test-root.der", "test-root-crl-revoked.der",
		"dstack-v3/tcb-signer.der", "dstack-v3/root.der", "dstack-v3/root-crl.der")
	f.Add(seeds[0], seeds[1], seeds[2], int64(1796083200000))
	f.Add(seeds[3], seeds[4], seeds[5], int64(1797033600000))
	f.Fuzz(func(t *testing.T, leaf, root, crl []byte, ts int64) {
		key, err := ValidateCertificateChainOffline([][]byte{leaf, root}, [][]byte{crl}, ts)
		if err == nil && len(key) != 2*p256CoordinateSize {
			t.Fatalf("unexpected key length %d", len(key))
		}
		_, _ = ValidateCertificateChainOffline([][]byte{leaf}, nil, ts)
	})
}

func FuzzJavaX500String(f *testing.F) {
	f.Add(testDERName("CN", "Intel SGX PCK Platform CA", "O", "Intel Corporation"))
	f.Add(testPrintableName("CN", " a  b ", "O", "\"q\""))
	f.Fuzz(func(_ *testing.T, der []byte) {
		_, _ = javaX500String(der)
	})
}
