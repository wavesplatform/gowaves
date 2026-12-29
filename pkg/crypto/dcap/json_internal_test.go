package dcap

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseJSONMissing(t *testing.T) {
	for _, in := range []string{"", " ", "\t\r\n ", "\n\n"} {
		v, err := parseJSON([]byte(in))
		require.NoError(t, err, "%q", in)
		require.NotNil(t, v)
		assert.True(t, v.isMissing(), "%q", in)
		_, err = jsonText(v, "x")
		assert.Error(t, err)
		_, err = jsonInteger(v, "x")
		assert.Error(t, err)
		assert.False(t, v.isObject())
		assert.True(t, v.get("a").isMissing())
	}
}

func TestParseJSONAccepted(t *testing.T) {
	for _, in := range []string{
		`{}`, `[]`, ` { } `, "\t[\r\n]\n", `null`, `true`, `false`, `"x"`, `0`, `-0`, `1.0`, `1e2`, `1E+2`, `-1.5e-3`,
		`0.5`, `-0.5`, `1e007`, `{"a":1,"b":[true,false,null,"s",{"c":{}}]}`, `{"a":{"a":1}}`,
		`"\u0000"`, "\"\x7f\"", `"é😀"`, `"\ud800"`, `"\udc00"`, `"\ud800\ud800"`, `"\udc00\ud800"`,
		`"\" \\ \/ \b \f \n \r \t \uABCD \uabcd"`,
		`{"\ud800":1,"\udc00":2}`, `{"\ud800\udc00":1,"\ud800":2}`, `{"\udc00\ud800":1,"\ud800\udc00":2}`,
		`{"a":1,"A":2}`, `{"":1}`,
		strings.Repeat("9", 32), "-" + strings.Repeat("9", 32), "1e" + strings.Repeat("1", 31),
		"1." + strings.Repeat("1", 31), "1.5e" + strings.Repeat("1", 30), "-1.5e-" + strings.Repeat("1", 30),
		strings.Repeat("[", jsonMaxDepth) + strings.Repeat("]", jsonMaxDepth),
		strings.Repeat(`{"a":`, jsonMaxDepth) + "1" + strings.Repeat("}", jsonMaxDepth),
		strings.Repeat(`[{"a":`, jsonMaxDepth/2) + "1" + strings.Repeat("}]", jsonMaxDepth/2),
	} {
		_, err := parseJSON([]byte(in))
		assert.NoError(t, err, "%q", in)
	}
}

func TestParseJSONRejected(t *testing.T) {
	for _, in := range []string{
		// Whitespace other than space, tab, CR and LF.
		"\x00{}", "{}\x00", "\v{}", "\f{}", "\u00a0{}", "{}\u00a0", "[1,\v2]", "{\f}",
		// BOM, comments, single quotes, unquoted names, trailing commas, NaN, trailing content.
		"\xef\xbb\xbf{}", `{} // x`, `/* x */{}`, `# x` + "\n{}", `{'a':1}`, `['a']`, `{a:1}`, `[1,]`, `{"a":1,}`, `[,]`,
		`NaN`, `[NaN]`, `Infinity`, `-Infinity`, `{} {}`, `{}x`, `1 2`, `"a""b"`, `{}}`, `[]]`, `1x`, `truex`,
		`[true"a"]`, `tru`, `nul`, `True`, `{"a" 1}`, `{"a":}`, `{,}`, `[1 2]`, `{"a":1 "b":2}`, `{1:1}`,
		`[`, `{`, `{"a":1`, `[1`, `"abc`, `"\`, `"\u12`,
		// Invalid UTF-8, overlong forms, encoded surrogates.
		"\"\xff\"", "\"\xc0\xaf\"", "\"\xe0\x80\xaf\"", "\"\xed\xa0\x80\"", "\"\xed\xbf\xbf\"", "\"\xe2\x82\"",
		"\"\xf4\x90\x80\x80\"", "{}\xff", "\xff",
		// Duplicate keys, also through escapes.
		`{"a":1,"a":2}`, `{"a":1,"\u0061":2}`, `{"😀":1,"\ud83d\ude00":2}`, `{"\ud800":1,"\ud800":2}`,
		`{"a":{"b":1,"b":1}}`, `[{"a":1,"a":1}]`,
		// Raw control characters in strings.
		"\"\x01\"", "\"\x1f\"", "\"\t\"", "\"\n\"", "\"\x00\"", "{\"\x01\":1}",
		// Escapes other than \" \\ \/ \b \f \n \r \t \uXXXX.
		`"\a"`, `"\'"`, `"\x41"`, `"\u12"`, `"\u12g4"`, `"\U0041"`, `"\0"`, `"\ "`, `"\e"`,
		// Numbers.
		`01`, `-01`, `00`, `-00`, `+1`, `.5`, `1.`, `-`, `-.5`, `1e`, `1e+`, `1E-`, `--1`, `1.e2`, `0x10`, `1..2`,
		`[01]`, `{"a":+1}`, `-a`,
		strings.Repeat("9", 33), "-" + strings.Repeat("9", 33), "1e" + strings.Repeat("1", 32),
		"1." + strings.Repeat("1", 32), "1.5e" + strings.Repeat("1", 31), "[" + strings.Repeat("1", 33) + "]",
		// Nesting.
		strings.Repeat("[", jsonMaxDepth+1) + strings.Repeat("]", jsonMaxDepth+1),
		strings.Repeat(`{"a":`, jsonMaxDepth+1) + "1" + strings.Repeat("}", jsonMaxDepth+1),
		strings.Repeat("[", jsonMaxDepth+1),
		strings.Repeat(`[{"a":`, jsonMaxDepth/2) + "[]" + strings.Repeat("}]", jsonMaxDepth/2),
	} {
		_, err := parseJSON([]byte(in))
		assert.ErrorIs(t, err, errInvalidJSON, "%q", in)
	}
}

func TestParseJSONStrings(t *testing.T) {
	for _, test := range []struct {
		in       string
		expected string
	}{
		{`"abc"`, "abc"},
		{`"\" \\ \/ \b \f \n \r \t"`, "\" \\ / \b \f \n \r \t"},
		{`"\u0041\u00e9\u20AC"`, "Aé€"},
		{`"\ud83d\ude00"`, "😀"},
		{`"\ud800"`, "\xed\xa0\x80"},
		{`"\udfff"`, "\xed\xbf\xbf"},
		{`"\ud800x"`, "\xed\xa0\x80x"},
		{`"\ud800\ud800"`, "\xed\xa0\x80\xed\xa0\x80"},
		{`"\ud800\ud83d\ude00"`, "\xed\xa0\x80😀"},
		{`"\udc00\ud800"`, "\xed\xb0\x80\xed\xa0\x80"},
		{`"\ud800\u0041"`, "\xed\xa0\x80A"},
		{"\"\x7f\"", "\x7f"},
		{`"\u0000"`, "\x00"},
	} {
		v, err := parseJSON([]byte(test.in))
		require.NoError(t, err, test.in)
		s, err := jsonText(v, "x")
		require.NoError(t, err, test.in)
		assert.Equal(t, test.expected, s, test.in)
	}
}

func TestParseJSONTree(t *testing.T) {
	v, err := parseJSON([]byte(`{"b":[1,"x",null],"a":{"c":true},"n":null,"f":false}`))
	require.NoError(t, err)
	assert.True(t, v.isObject())
	assert.Equal(t, 4, v.size())
	names := make([]string, 0, len(v.members))
	for _, m := range v.members {
		names = append(names, m.name)
	}
	assert.Equal(t, []string{"b", "a", "n", "f"}, names)

	b := v.get("b")
	assert.True(t, b.isArray())
	assert.Equal(t, 3, b.size())
	assert.Equal(t, jsonNumber, b.items[0].kind)
	assert.Equal(t, jsonString, b.items[1].kind)
	assert.Equal(t, jsonNull, b.items[2].kind)

	c := v.get("a").get("c")
	assert.Equal(t, jsonBool, c.kindOf())
	assert.True(t, c.boolean)
	assert.Equal(t, jsonBool, v.get("f").kindOf())
	assert.False(t, v.get("f").boolean)

	assert.Equal(t, jsonNull, v.get("n").kindOf())
	assert.False(t, v.get("n").isMissing())
	assert.True(t, v.get("x").isMissing())
	assert.True(t, v.get("b").get("x").isMissing(), "lookup in an array")
	assert.True(t, v.get("x").get("y").get("z").isMissing(), "lookup in a missing value")
	assert.True(t, v.get("a").get("c").get("x").isMissing(), "lookup in a boolean")
	assert.Equal(t, 0, v.get("x").size())
	assert.Equal(t, 0, v.get("n").size())
}

func mustParseJSON(t *testing.T, in string) *jsonValue {
	t.Helper()
	v, err := parseJSON([]byte(in))
	require.NoError(t, err, in)
	return v
}

func TestJSONInteger(t *testing.T) {
	for _, test := range []struct {
		in       string
		expected int
		ok       bool
	}{
		{`0`, 0, true},
		{`-0`, 0, true},
		{`7`, 7, true},
		{`2147483647`, 2147483647, true},
		{`2147483648`, 0, false},
		{`-1`, 0, false},
		{`-2147483648`, 0, false},
		{`1.0`, 0, false},
		{`1e2`, 0, false},
		{`1E2`, 0, false},
		{`0.0`, 0, false},
		{`-0.0`, 0, false},
		{strings.Repeat("9", 32), 0, false},
		{`"1"`, 0, false},
		{`null`, 0, false},
		{`true`, 0, false},
		{`[1]`, 0, false},
		{`{}`, 0, false},
		{``, 0, false},
	} {
		n, err := jsonInteger(mustParseJSON(t, test.in), "version")
		if test.ok {
			require.NoError(t, err, test.in)
			assert.Equal(t, test.expected, n, test.in)
		} else {
			assert.EqualError(t, err, "invalid DCAP version", test.in)
		}
	}
}

func TestJSONInt64(t *testing.T) {
	for _, test := range []struct {
		in       string
		expected int64
		ok       bool
	}{
		{`9223372036854775807`, 9223372036854775807, true},
		{`-9223372036854775808`, -9223372036854775808, true},
		{`-1`, -1, true},
		{`-0`, 0, true},
		{`9223372036854775808`, 0, false},
		{`-9223372036854775809`, 0, false},
		{`1.5`, 0, false},
		{`"1"`, 0, false},
	} {
		n, ok := mustParseJSON(t, test.in).int64Value()
		assert.Equal(t, test.ok, ok, test.in)
		assert.Equal(t, test.expected, n, test.in)
	}
	_, ok := (*jsonValue)(nil).int64Value()
	assert.False(t, ok)
}

func TestJSONText(t *testing.T) {
	s, err := jsonText(mustParseJSON(t, `"TDX"`), "id")
	require.NoError(t, err)
	assert.Equal(t, "TDX", s)
	for _, in := range []string{`1`, `null`, `true`, `[]`, `{}`, ``, `["a"]`} {
		_, err = jsonText(mustParseJSON(t, in), "id")
		assert.EqualError(t, err, "invalid DCAP id", in)
	}
}

func TestJSONHex(t *testing.T) {
	for _, test := range []struct {
		in       string
		expected []byte
	}{
		{`""`, []byte{}},
		{`"00ff"`, []byte{0x00, 0xff}},
		{`"ABcd"`, []byte{0xab, 0xcd}},
		{`"b0C06F000000"`, []byte{0xb0, 0xc0, 0x6f, 0, 0, 0}},
	} {
		b, err := jsonHex(mustParseJSON(t, test.in), "fmspc")
		require.NoError(t, err, test.in)
		assert.Equal(t, test.expected, b, test.in)
	}
	for _, in := range []string{`"abc"`, `"zz"`, `"0x00"`, `" 00"`, `"é0"`, `"\ud800"`, `12`, `null`, ``, `["00"]`} {
		_, err := jsonHex(mustParseJSON(t, in), "fmspc")
		assert.EqualError(t, err, "invalid DCAP fmspc", in)
	}
}

func TestJSONArrays(t *testing.T) {
	v := mustParseJSON(t, `{"a":[1,2],"e":[],"n":null,"o":{},"s":"x"}`)

	items, err := jsonArrayItems(v.get("a"), "a")
	require.NoError(t, err)
	assert.Len(t, items, 2)
	items, err = jsonOptionalArray(v.get("a"), "a")
	require.NoError(t, err)
	assert.Len(t, items, 2)

	items, err = jsonArrayItems(v.get("e"), "e")
	require.NoError(t, err)
	assert.Empty(t, items)

	items, err = jsonOptionalArray(v.get("missing"), "missing")
	require.NoError(t, err)
	assert.Empty(t, items)
	_, err = jsonArrayItems(v.get("missing"), "missing")
	assert.EqualError(t, err, "invalid DCAP missing")

	for _, name := range []string{"n", "o", "s"} {
		_, err = jsonArrayItems(v.get(name), name)
		assert.EqualError(t, err, "invalid DCAP "+name)
		_, err = jsonOptionalArray(v.get(name), name)
		assert.EqualError(t, err, "invalid DCAP "+name)
	}
}

func jsonFixtures(t testing.TB) map[string][]byte {
	fixtures := make(map[string][]byte)
	err := filepath.WalkDir("testdata", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".json" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		fixtures[path] = data
		return nil
	})
	require.NoError(t, err)
	return fixtures
}

func TestParseJSONFixtures(t *testing.T) {
	fixtures := jsonFixtures(t)
	require.NotEmpty(t, fixtures)
	for path, data := range fixtures {
		v, err := parseJSON(data)
		require.NoError(t, err, path)
		assert.True(t, v.isObject(), path)
	}
}

// FuzzParseJSON checks that the reader does not panic and accepts nothing that is not JSON:
// every non-blank document it accepts is also valid for encoding/json, which is more lenient.
func FuzzParseJSON(f *testing.F) {
	for _, data := range jsonFixtures(f) {
		f.Add(data)
	}
	for _, s := range []string{``, `{"a":[1,-0,1.5e3,"\ud800\udc00",null,true]}`, `{"a":1,"a":2}`, `"\ud800"`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		v, err := parseJSON(data)
		if err != nil {
			return
		}
		if !v.isMissing() && !json.Valid(data) {
			t.Fatalf("accepted invalid JSON %q", data)
		}
		v.get("a").get("b")
		_ = v.size()
		_, _ = v.int64Value()
		_, _ = jsonText(v, "x")
		_, _ = jsonInteger(v, "x")
		_, _ = jsonHex(v, "x")
		_, _ = jsonOptionalArray(v, "x")
	})
}
