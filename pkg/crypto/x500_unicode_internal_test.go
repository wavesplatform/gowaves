package crypto

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestJavaUnicodeTablesGolden pins, for every code point that is not a surrogate, the per code point results of
// JavaUpperCase, javaLowerCase, javaNFKD and isJavaCased. The digests were computed by JDK 21 (Temurin 21.0.13)
// with String.toUpperCase(Locale.US), String.toLowerCase(Locale.US), Normalizer.normalize(s, NFKD) and
// ConditionalSpecialCasing.isCased. Name equality is consensus critical, and these functions use the Unicode
// tables of the Go toolchain and golang.org/x/text, so a toolchain or dependency update that changes any result
// fails this test.
func TestJavaUnicodeTablesGolden(t *testing.T) {
	require.NotNil(t, unicode15)
	require.NotEmpty(t, unicode15.R16)
	const (
		upperDigest = "296b28aa0650e0d5c99513a2932b893e5ac0a906c66110b612c97f99f53d0e1b"
		lowerDigest = "f3dd729a98986f0428a25b0689ae4dfdfa4231f75cd796ffdfaeeb0fc9d30444"
		nfkdDigest  = "3103539be84594a6cdc85847ff570bdaa69d1cce213e80e3a17b7e5fde0aecd5"
		casedDigest = "94551f6617ee55be6e57f14083134dfbe89778ad7fc7b2d03f2f44c2f146436d"
	)
	upper, lower, nfkd, cased := sha256.New(), sha256.New(), sha256.New(), sha256.New()
	for c := rune(0); c <= 0x10ffff; c++ {
		if 0xd800 <= c && c <= 0xdfff {
			continue
		}
		s := string(c)
		prefix := strconv.FormatInt(int64(c), 16) + "\t"
		_, _ = upper.Write([]byte(prefix + JavaUpperCase(s) + "\n"))
		_, _ = lower.Write([]byte(prefix + javaLowerCase(s) + "\n"))
		_, _ = nfkd.Write([]byte(prefix + javaNFKD(s) + "\n"))
		_, _ = cased.Write([]byte(prefix + strconv.FormatBool(isJavaCased(int(c))) + "\n"))
	}
	assert.Equal(t, upperDigest, hex.EncodeToString(upper.Sum(nil)), "JavaUpperCase")
	assert.Equal(t, lowerDigest, hex.EncodeToString(lower.Sum(nil)), "javaLowerCase")
	assert.Equal(t, nfkdDigest, hex.EncodeToString(nfkd.Sum(nil)), "javaNFKD")
	assert.Equal(t, casedDigest, hex.EncodeToString(cased.Sum(nil)), "isJavaCased")
}
