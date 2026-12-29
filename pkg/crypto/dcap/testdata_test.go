package dcap_test

import (
	"crypto/x509"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// isCRLFixture reports whether a DER fixture holds a CRL, judging by its path.
// The only certificate with "crl" in its name is the issuer of crl-without-number.der.
func isCRLFixture(path string) bool {
	name := filepath.Base(path)
	if filepath.Base(filepath.Dir(path)) == "crl-renewal" {
		// The CRLs of hearth/crl-renewal/ whose names do not say so (see hearth/README.md).
		switch name {
		case "initial.der", "renewed.der", "signer-revoked.der":
			return true
		}
	}
	return strings.Contains(name, "crl") && !strings.Contains(name, "issuer")
}

func TestDERFixturesParse(t *testing.T) {
	var certs, crls int
	err := filepath.WalkDir("testdata", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".der" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		t.Run(path, func(t *testing.T) {
			if isCRLFixture(path) {
				crls++
				_, pErr := x509.ParseRevocationList(data)
				assert.NoError(t, pErr)
				return
			}
			certs++
			_, pErr := x509.ParseCertificate(data)
			assert.NoError(t, pErr)
		})
		return nil
	})
	require.NoError(t, err)
	assert.Positive(t, certs)
	assert.Positive(t, crls)
	assert.Equal(t, 44, certs+crls)
}

func TestCRLWithoutNumberFixture(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "hearth", "crl-without-number.der"))
	require.NoError(t, err)
	crl, err := x509.ParseRevocationList(data)
	require.NoError(t, err)
	assert.Nil(t, crl.Number)

	data, err = os.ReadFile(filepath.Join("testdata", "hearth", "crl-without-number-issuer.der"))
	require.NoError(t, err)
	issuer, err := x509.ParseCertificate(data)
	require.NoError(t, err)
	assert.Equal(t, issuer.RawSubject, crl.RawIssuer)
}
