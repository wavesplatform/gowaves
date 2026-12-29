package ride

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
)

func TestConcatStrings(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("abc"), rideString("def")}, false, rideString("abcdef")},
		{[]rideType{rideString("abc"), rideString("")}, false, rideString("abc")},
		{[]rideType{rideString(""), rideString("def")}, false, rideString("def")},
		{[]rideType{rideString(""), rideString("")}, false, rideString("")},
		// The result is limited to 32,767 bytes, as in Scala.
		{[]rideType{rideString(strings.Repeat("a", 32766)), rideString("b")}, false,
			rideString(strings.Repeat("a", 32766) + "b")},
		{[]rideType{rideString(strings.Repeat("a", 32767)), rideString("b")}, true, nil},
		// The limit is in bytes: 10,922 three-byte runes plus "b" are 32,767 bytes, plus "bb" are 32,768.
		{[]rideType{rideString(strings.Repeat("冬", 10922)), rideString("b")}, false,
			rideString(strings.Repeat("冬", 10922) + "b")},
		{[]rideType{rideString(strings.Repeat("冬", 10922)), rideString("bb")}, true, nil},
		{[]rideType{rideString("abc")}, true, nil},
		{[]rideType{rideString("abc"), rideInt(0)}, true, nil},
		{[]rideType{rideString("abc"), rideString("def"), rideString("ghi")}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{}, true, nil},
	} {
		r, err := concatStrings(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestTakeString(t *testing.T) {
	env := NewMockEnvironment(t)
	env.EXPECT().takeString(mock.Anything, mock.Anything).RunAndReturn(takeRideString).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("abc"), rideInt(2)}, false, rideString("ab")},
		{[]rideType{rideString("abc"), rideInt(4)}, false, rideString("abc")},
		{[]rideType{rideString("abc"), rideInt(0)}, false, rideString("")},
		{[]rideType{rideString("abc"), rideInt(-4)}, false, rideString("")},
		{[]rideType{rideString(""), rideInt(0)}, false, rideString("")},
		{[]rideType{rideString(""), rideInt(3)}, false, rideString("")},
		{[]rideType{rideString("abc")}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideString("DRAGORION : Cradle of Many Strings\n[MYTHIC]🔶🔶🔶🔶🔶\n\nCeli, child of the first light. One of the main characters of the story, she is the first to see the vision of Cloudscape and its inhabitants from the Earth's dimension after the great destruction.\n\nDragorion - avatars sung into being by Eneria to bring sleep to the people of Cloudscape. They speak in dreams as lullabies, symphonies, hymns, arias and melodies. ~Legendarium\n\n©️Art of Monztre\n"), rideInt(50)}, false, rideString("DRAGORION : Cradle of Many Strings\n[MYTHIC]🔶🔶🔶🔶🔶\n\n")},
		// scala tests from https://github.com/wavesplatform/Waves/pull/3367
		{[]rideType{rideString("x冬x"), rideInt(2)}, false, rideString("x冬")}, // the result is `x?` but it should be `x冬`
	} {
		r, err := takeString(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestIncorrectTakeString(t *testing.T) {
	env := NewMockEnvironment(t)
	env.EXPECT().takeString(mock.Anything, mock.Anything).RunAndReturn(takeRideStringWrong).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("abc"), rideInt(2)}, false, rideString("ab")},
		{[]rideType{rideString("abc"), rideInt(4)}, false, rideString("abc")},
		{[]rideType{rideString("abc"), rideInt(0)}, false, rideString("")},
		{[]rideType{rideString("abc"), rideInt(-4)}, false, rideString("")},
		{[]rideType{rideString(""), rideInt(0)}, false, rideString("")},
		{[]rideType{rideString(""), rideInt(3)}, false, rideString("")},
		{[]rideType{rideString("abc")}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideString("DRAGORION : Cradle of Many Strings\n[MYTHIC]🔶🔶🔶🔶🔶\n\nCeli, child of the first light. One of the main characters of the story, she is the first to see the vision of Cloudscape and its inhabitants from the Earth's dimension after the great destruction.\n\nDragorion - avatars sung into being by Eneria to bring sleep to the people of Cloudscape. They speak in dreams as lullabies, symphonies, hymns, arias and melodies. ~Legendarium\n\n©️Art of Monztre\n"), rideInt(50)}, false, rideString("DRAGORION : Cradle of Many Strings\n[MYTHIC]🔶🔶🔶?")},
	} {
		r, err := takeString(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestDropString(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("abcde"), rideInt(2)}, false, rideString("cde")},
		{[]rideType{rideString("abcde"), rideInt(4)}, false, rideString("e")},
		{[]rideType{rideString("abc"), rideInt(0)}, false, rideString("abc")},
		{[]rideType{rideString("abc"), rideInt(-4)}, false, rideString("abc")},
		{[]rideType{rideString(""), rideInt(0)}, false, rideString("")},
		{[]rideType{rideString(""), rideInt(3)}, false, rideString("")},
		{[]rideType{rideString("abc")}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
		// scala tests from https://github.com/wavesplatform/Waves/pull/3367
		{[]rideType{rideString("x冬x"), rideInt(2)}, false, rideString("x")},
	} {
		r, err := dropString(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestSizeString(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("Hello")}, false, rideInt(5)},
		{[]rideType{rideString("Привет")}, false, rideInt(6)},
		{[]rideType{rideString("世界")}, false, rideInt(2)},
		{[]rideType{rideString("")}, false, rideInt(0)},
		{[]rideType{rideString(""), rideInt(3)}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
		// scala tests from https://github.com/wavesplatform/Waves/pull/3367
		{[]rideType{rideString("x冬x")}, false, rideInt(3)},
	} {
		r, err := sizeString(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestIndexOfSubstring(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString("brown")}, false, rideInt(6)},
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString("cafe")}, false, rideUnit{}},
		{[]rideType{rideString("")}, true, nil},
		{[]rideType{rideString(""), rideInt(3)}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
		// scala tests from https://github.com/wavesplatform/Waves/pull/3367
		{[]rideType{rideString("x冬xqweqwe"), rideString("we")}, false, rideInt(4)},          // unicode indexOf
		{[]rideType{takeRideString("世界x冬x", 4), takeRideString("冬", 1)}, false, rideInt(3)}, // unicode indexOf
		{[]rideType{rideString("x冬xqweqwe"), rideString("ww")}, false, rideUnit{}},          // unicode indexOf (not present)
		{[]rideType{rideString(""), rideString("x冬x")}, false, rideUnit{}},                  // unicode indexOf from empty string
	} {
		r, err := indexOfSubstring(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestIndexOfSubstringWithOffset(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString("brown"), rideInt(0)}, false, rideInt(6)},
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("bebe"), rideInt(10)}, false, rideInt(25)},
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString("brown"), rideInt(10)}, false, rideUnit{}},
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString("fox"), rideInt(1000)}, false, rideUnit{}},
		{[]rideType{rideString("")}, true, nil},
		{[]rideType{rideString(""), rideInt(3)}, true, nil},
		{[]rideType{rideString(""), rideString(""), rideInt(3), rideInt(0)}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
		// Scala tests from https://github.com/wavesplatform/Waves/pull/3367.
		// Unicode indexOf with zero offset.
		{[]rideType{rideString("x冬xqweqwe"), rideString("x冬xqw"), rideInt(0)}, false, rideInt(0)},
		// Unicode indexOf with start offset.
		{[]rideType{rideString("冬weqwe"), rideString("we"), rideInt(2)}, false, rideInt(4)},
		// Unicode indexOf from empty string with offset.
		{[]rideType{rideString(""), rideString("x冬x"), rideInt(1)}, false, rideUnit{}},
	} {
		r, err := indexOfSubstringWithOffset(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestStringToBytes(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("Hello")}, false, rideByteVector("Hello")},
		{[]rideType{rideString("Привет")}, false, rideByteVector("Привет")},
		{[]rideType{rideString("世界")}, false, rideByteVector("世界")},
		{[]rideType{rideString("")}, false, rideByteVector{}},
		{[]rideType{rideString(""), rideInt(3)}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
	} {
		r, err := stringToBytes(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestDropRightString(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("abcde"), rideInt(2)}, false, rideString("abc")},
		{[]rideType{rideString("abcde"), rideInt(4)}, false, rideString("a")},
		{[]rideType{rideString("abcde"), rideInt(6)}, false, rideString("")},
		{[]rideType{rideString("abc"), rideInt(0)}, false, rideString("abc")},
		{[]rideType{rideString("abc"), rideInt(-4)}, false, rideString("abc")},
		{[]rideType{rideString(""), rideInt(0)}, false, rideString("")},
		{[]rideType{rideString(""), rideInt(3)}, false, rideString("")},
		{[]rideType{rideString("abc")}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
		// scala tests from https://github.com/wavesplatform/Waves/pull/3367
		{[]rideType{rideString("x冬x"), rideInt(2)}, false, rideString("x")},
	} {
		r, err := dropRightString(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestTakeRightString(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("abcde"), rideInt(2)}, false, rideString("de")},
		{[]rideType{rideString("abcde"), rideInt(4)}, false, rideString("bcde")},
		{[]rideType{rideString("abcde"), rideInt(6)}, false, rideString("abcde")},
		{[]rideType{rideString("abc"), rideInt(0)}, false, rideString("")},
		{[]rideType{rideString("abc"), rideInt(-4)}, false, rideString("")},
		{[]rideType{rideString(""), rideInt(0)}, false, rideString("")},
		{[]rideType{rideString(""), rideInt(3)}, false, rideString("")},
		{[]rideType{rideString("abc")}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
		// scala tests from https://github.com/wavesplatform/Waves/pull/3367
		{[]rideType{rideString("x冬x"), rideInt(2)}, false, rideString("冬x")},
	} {
		r, err := takeRightString(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestSplitString(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("abcdefg"), rideString("")}, false, rideList{rideString("a"), rideString("b"), rideString("c"), rideString("d"), rideString("e"), rideString("f"), rideString("g")}},
		{[]rideType{rideString("one two three four"), rideString(" ")}, false, rideList{rideString("one"), rideString("two"), rideString("three"), rideString("four")}},
		{[]rideType{rideString(""), rideString(" ")}, false, rideList{rideString("")}},
		{[]rideType{rideString(" "), rideString(" ")}, false, rideList{rideString(""), rideString("")}},
		{[]rideType{rideString(""), rideString("")}, false, rideList{}},
		{[]rideType{rideString(" "), rideString("")}, false, rideList{rideString(" ")}},
		{[]rideType{rideString("abc"), rideInt(0)}, true, nil},
		{[]rideType{rideString("abc")}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
		// scala tests from https://github.com/wavesplatform/Waves/pull/3367
		{[]rideType{rideString("strx冬x1;🤦;🤦strx冬x2;🤦strx冬x3"), rideString(";🤦")}, false, rideList{rideString("strx冬x1"), rideString(""), rideString("strx冬x2"), rideString("strx冬x3")}},
	} {
		r, err := splitString(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func BenchmarkSplitString(b *testing.B) {
	item := strings.Repeat("x", 31)
	list := make([]string, 1000)
	for i := range 1000 {
		list[i] = item
	}
	s := strings.Join(list, ",")
	args := []rideType{rideString(s), rideString(",")}

	for b.Loop() {
		r, err := splitString(nil, args...)
		require.NoError(b, err)
		require.NotNil(b, r)
	}
}

func TestSplit(t *testing.T) {
	for _, test := range []struct {
		s, sep    string
		len, size int
		fail      bool
		r         rideType
	}{
		{"1,2,3", ",", 5, 5, false, rideList{rideString("1"), rideString("2"), rideString("3")}},
		{"1,2,3", ",", 5, 3, false, rideList{rideString("1"), rideString("2"), rideString("3")}},
		{"1,2,3", ",", 3, 3, true, nil},
		{"1,2,3", ",", 5, 2, true, nil},
	} {
		r, err := split(test.s, test.sep, test.len, test.size)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func BenchmarkSplitStringV6(b *testing.B) {
	item := strings.Repeat("x", 24)
	list := make([]string, 20)
	for i := range 20 {
		list[i] = item
	}
	s := strings.Join(list, ",")
	args := []rideType{rideString(s), rideString(",")}

	for b.Loop() {
		r, err := splitStringV6(nil, args...)
		require.NoError(b, err)
		require.NotNil(b, r)
	}
}

func BenchmarkSplitString4C(b *testing.B) {
	item := strings.Repeat("x", 59)
	list := make([]string, 100)
	for i := range 100 {
		list[i] = item
	}
	s := strings.Join(list, ",")
	args := []rideType{rideString(s), rideString(",")}

	for b.Loop() {
		r, err := splitString4C(nil, args...)
		require.NoError(b, err)
		require.NotNil(b, r)
	}
}

func TestParseInt(t *testing.T) {
	for i, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("123345")}, false, rideInt(123345)},
		{[]rideType{rideString("0")}, false, rideInt(0)},
		{[]rideType{rideString(fmt.Sprint(math.MaxInt64))}, false, rideInt(math.MaxInt64)},
		{[]rideType{rideString(fmt.Sprint(math.MinInt64))}, false, rideInt(math.MinInt64)},
		{[]rideType{rideString("")}, false, rideUnit{}},
		{[]rideType{rideString("123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890")}, false, rideUnit{}},
		{[]rideType{rideString("abc")}, false, rideUnit{}},
		{[]rideType{rideString("⓪①②③④⑤⑥⑦⑧⑨⑩⑪⑫⑬⑭⑮⑯⑰⑱⑲⑳")}, false, rideUnit{}},
		{[]rideType{rideString("ⅠⅡⅢⅣⅤⅥⅦⅧⅨⅩ")}, false, rideUnit{}},
		{[]rideType{rideString("ⅰⅱⅲⅳⅴⅵⅶⅷⅸⅹ")}, false, rideUnit{}},
		{[]rideType{rideString("⁰¹²³⁴⁵⁶⁷⁸⁹")}, false, rideUnit{}},
		{[]rideType{rideString("₀₁₂₃₄₅₆₇₈₉")}, false, rideUnit{}},
		{[]rideType{rideString("𝟎𝟏𝟐𝟑𝟒𝟓𝟔𝟕𝟖𝟗")}, false, rideUnit{}},
		{[]rideType{rideString("𝟘𝟙𝟚𝟛𝟜𝟝𝟞𝟟𝟠𝟡")}, false, rideUnit{}},
		{[]rideType{rideString("𝟢𝟣𝟤𝟥𝟦𝟧𝟨𝟩𝟪𝟫")}, false, rideUnit{}},
		{[]rideType{rideString("𝟬𝟭𝟮𝟯𝟰𝟱𝟲𝟳𝟴𝟵")}, false, rideUnit{}},
		{[]rideType{rideString("𝟶𝟷𝟸𝟹𝟺𝟻𝟼𝟽𝟾𝟿")}, false, rideUnit{}},
		{[]rideType{rideString("０１２３４５６７８９")}, false, rideInt(123456789)},
		{[]rideType{rideString("٠١٢٣٤٥٦٧٨٩")}, false, rideInt(123456789)},
		{[]rideType{rideString("۰۱۲۳۴۵۶۷۸۹")}, false, rideInt(123456789)},
		{[]rideType{rideString("०१२३४५६७८९")}, false, rideInt(123456789)},
		{[]rideType{rideString("০১২৩৪৫৬৭৮৯")}, false, rideInt(123456789)},
		{[]rideType{rideString("๐๑๒๓๔๕๖๗๘๙")}, false, rideInt(123456789)},
		{[]rideType{rideString("௦௧௨௩௪௫௬௭௮௯")}, false, rideInt(123456789)},
		{[]rideType{rideString("၀၁၂၃၄၅၆၇၈၉")}, false, rideInt(123456789)},
		{[]rideType{rideString("០១២៣៤៥៦៧៨៩")}, false, rideInt(123456789)},
		{[]rideType{rideString("１２３")}, false, rideInt(123)},
		{[]rideType{rideString("１００")}, false, rideInt(100)},
		{[]rideType{rideString("-１２３")}, false, rideInt(-123)},
		{[]rideType{rideString("+１２３")}, false, rideInt(123)},
		{[]rideType{rideString("0１２３456")}, false, rideInt(123456)},
		{[]rideType{rideString("１２٣٤")}, false, rideInt(1234)},
		{[]rideType{rideString("١٢٣")}, false, rideInt(123)},
		{[]rideType{rideString("-١٢٣")}, false, rideInt(-123)},
		{[]rideType{rideString("-۱۲۳")}, false, rideInt(-123)},
		{[]rideType{rideString("abc"), rideInt(0)}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
	} {
		t.Run(fmt.Sprintf("test_%d", i+1), func(t *testing.T) {
			r, err := parseInt(nil, test.args...)
			if test.fail {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, test.r, r)
			}
		})
	}
}

func TestParseIntValue(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("123345")}, false, rideInt(123345)},
		{[]rideType{rideString("0")}, false, rideInt(0)},
		{[]rideType{rideString(fmt.Sprint(math.MaxInt64))}, false, rideInt(math.MaxInt64)},
		{[]rideType{rideString(fmt.Sprint(math.MinInt64))}, false, rideInt(math.MinInt64)},
		{[]rideType{rideString("")}, true, nil},
		{[]rideType{rideString("123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890")}, true, nil},
		{[]rideType{rideString("abc")}, true, nil},
		{[]rideType{rideString("abc"), rideInt(0)}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
	} {
		r, err := parseIntValue(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestLastIndexOfSubstring(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("bebe")}, false, rideInt(25)},
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString("cafe")}, false, rideUnit{}},
		{[]rideType{rideString("")}, true, nil},
		{[]rideType{rideString(""), rideInt(3)}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
	} {
		r, err := lastIndexOfSubstring(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestLastIndexOfSubstringWithOffset(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("bebe"), rideInt(30)}, false, rideInt(25)},
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("bebe"), rideInt(25)}, false, rideInt(25)},
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("bebe"), rideInt(10)}, false, rideInt(5)},
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("bebe"), rideInt(5)}, false, rideInt(5)},
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("bebe"), rideInt(4)}, false, rideUnit{}},
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("bebe"), rideInt(0)}, false, rideUnit{}},
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("bebe"), rideInt(-2)}, false, rideUnit{}},
		{[]rideType{rideString("aaa"), rideString("a"), rideInt(0)}, false, rideInt(0)},
		{[]rideType{rideString("aaa"), rideString("b"), rideInt(0)}, false, rideUnit{}},
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("dead"), rideInt(11)}, false, rideInt(10)},
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("dead"), rideInt(10)}, false, rideInt(10)},
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("dead"), rideInt(9)}, false, rideUnit{}},
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString("brown"), rideInt(12)}, false, rideInt(6)},
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString("fox"), rideInt(14)}, false, rideInt(12)},
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString("fox"), rideInt(13)}, false, rideInt(12)},
		{[]rideType{rideString("")}, true, nil},
		{[]rideType{rideString(""), rideInt(3)}, true, nil},
		{[]rideType{rideString(""), rideString(""), rideInt(3), rideInt(0)}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
	} {
		r, err := lastIndexOfSubstringWithOffset(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestMkStringLoose(t *testing.T) {
	for _, test := range []struct {
		list      []rideType
		sep       string
		size, len int
		fail      bool
		r         string
	}{
		{[]rideType{rideString("1"), rideString("2"), rideString("3")}, ",", 5, 5, false, "1,2,3"},
		{[]rideType{rideString("1"), rideInt(2), rideString("3")}, ",", 5, 5, false, "1,2,3"},
		{[]rideType{rideString("1"), rideString("2"), rideBoolean(true)}, ",", 5, 5, true, ""},
		{[]rideType{rideString("1"), rideString("2"), rideString("3")}, ",", 3, 5, false, "1,2,3"},
		{[]rideType{rideString("1"), rideString("2"), rideString("3")}, ",", 2, 5, true, ""},
		{[]rideType{rideString("1"), rideString("2"), rideString("3")}, ",", 3, 3, true, ""},
		{[]rideType{rideString("abcd")}, "", 5, 4, false, "abcd"},
		{[]rideType{rideString("abcd")}, ",,", 5, 4, false, "abcd"},
		{[]rideType{rideString("abcde")}, "", 5, 4, true, ""},
		{[]rideType{rideString("abcde")}, ",", 5, 4, true, ""},
		{[]rideType{rideInt(12345)}, ",", 5, 4, true, ""},
	} {
		r, err := mkString(test.list, test.sep, test.size, test.len, looseStringList)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}

	}
}

func TestMkStringStrict(t *testing.T) {
	for _, test := range []struct {
		list      []rideType
		sep       string
		size, len int
		fail      bool
		r         string
	}{
		{[]rideType{rideString("1"), rideString("2"), rideString("3")}, ",", 5, 5, false, "1,2,3"},
		{[]rideType{rideString("1"), rideInt(2), rideString("3")}, ",", 5, 5, true, ""},
		{[]rideType{rideString("1"), rideString("2"), rideBoolean(true)}, ",", 5, 5, true, ""},
		{[]rideType{rideString("1"), rideString("2"), rideString("3")}, ",", 3, 5, false, "1,2,3"},
		{[]rideType{rideString("1"), rideString("2"), rideString("3")}, ",", 2, 5, true, ""},
		{[]rideType{rideString("1"), rideString("2"), rideString("3")}, ",", 3, 3, true, ""},
	} {
		r, err := mkString(test.list, test.sep, test.size, test.len, strictStringList)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}

	}
}

func BenchmarkMakeStringV6(b *testing.B) {
	item := "123456"
	list := make([]rideType, 70)
	for i := range 70 {
		list[i] = rideString(item)
	}

	args := []rideType{rideList(list), rideString(",")}
	for b.Loop() {
		r, err := makeStringV6(nil, args...)
		require.NoError(b, err)
		require.NotEmpty(b, r)
	}
}

func BenchmarkMakeString2C(b *testing.B) {
	item := strings.Repeat("x", 59)
	list := make([]rideType, 100)
	for i := range 100 {
		list[i] = rideString(item)
	}
	args := []rideType{rideList(list), rideString(",")}

	for b.Loop() {
		r, err := makeString2C(nil, args...)
		require.NoError(b, err)
		require.NotEmpty(b, r)
	}
}

func TestMakeString(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideList{rideString("1"), rideString("2"), rideString("3")}, rideString(" ")}, false, rideString("1 2 3")},
		{[]rideType{rideList{rideString("one"), rideString("two"), rideString("three")}, rideString(", ")}, false, rideString("one, two, three")},
		{[]rideType{rideList{rideString("")}, rideString("")}, false, rideString("")},
		{[]rideType{rideList{}, rideString(",")}, false, rideString("")},
		{[]rideType{rideList{rideString("one"), rideInt(2), rideString("tree")}, rideString(", ")}, false, rideString("one, 2, tree")},
		{[]rideType{rideList{rideString("one"), rideBoolean(true), rideString("tree")}, rideString(", ")}, false, rideString("one, true, tree")},
		{[]rideType{rideString("")}, true, nil},
		{[]rideType{rideString(""), rideInt(3)}, true, nil},
		{[]rideType{rideString("1"), rideString("2"), rideString("3")}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
	} {
		r, err := makeString(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestMakeStringSingleElementLimit(t *testing.T) {
	type mkStringFunc func(environment, ...rideType) (rideType, error)
	for _, fn := range []struct {
		name   string
		f      mkStringFunc
		prefix string
		limit  int
	}{
		{"makeStringV6", makeStringV6, "makeStringV6", makeStringV6ResultLengthLimit},
		{"makeString2C", makeString2C, "makeString", makeString2CResultLengthLimit},
		{"makeString11C", makeString11C, "makeString", makeString11CResultLengthLimit},
	} {
		atLimit := strings.Repeat("x", fn.limit)
		overLimit := strings.Repeat("x", fn.limit+1)
		for _, test := range []struct {
			name string
			list rideList
			sep  string
			fail bool
			r    rideType
		}{
			{"at_limit_empty_sep", rideList{rideString(atLimit)}, "", false, rideString(atLimit)},
			{"at_limit_non_empty_sep", rideList{rideString(atLimit)}, ",,,", false, rideString(atLimit)},
			{"over_limit_empty_sep", rideList{rideString(overLimit)}, "", true, nil},
			{"over_limit_non_empty_sep", rideList{rideString(overLimit)}, ",", true, nil},
			{"empty_list", rideList{}, ",", false, rideString("")},
		} {
			t.Run(fn.name+"/"+test.name, func(t *testing.T) {
				r, err := fn.f(nil, test.list, rideString(test.sep))
				if test.fail {
					// The separator must not be counted for a single element.
					assert.EqualError(t, err, fmt.Sprintf("%s: result length %d exceeds maximum allowed %d",
						fn.prefix, fn.limit+1, fn.limit))
				} else {
					require.NoError(t, err)
					assert.Equal(t, test.r, r)
				}
			})
		}
	}
	// V4/V5 makeString accepts a single string of the maximum Ride string size.
	t.Run("makeString/single_max_string", func(t *testing.T) {
		s := strings.Repeat("x", proto.MaxDataEntryValueSize)
		r, err := makeString(nil, rideList{rideString(s)}, rideString(","))
		require.NoError(t, err)
		assert.Equal(t, rideString(s), r)
	})
	// V4/V5 makeString limit is 32,767 bytes (Scala DataEntryValueMax), not 32,768.
	t.Run("makeString/joined_over_limit", func(t *testing.T) {
		list := rideList{rideString(strings.Repeat("x", 16384)), rideString(strings.Repeat("x", 16383))}
		_, err := makeString(nil, list, rideString(","))
		assert.EqualError(t, err, "makeString: result length 32768 exceeds maximum allowed 32767")
		r, err := makeString(nil, list, rideString(""))
		require.NoError(t, err)
		rs, ok := r.(rideString)
		require.True(t, ok)
		assert.Len(t, string(rs), 32767)
	})
}

func TestMakeStringSeparatorLength(t *testing.T) {
	// Scala measures the separator with String.length (UTF-16 code units), elements in UTF-8 bytes.
	a := rideString(strings.Repeat("a", 250))
	b := rideString(strings.Repeat("b", 249))
	t.Run("two_byte_separator_at_limit", func(t *testing.T) {
		r, err := makeStringV6(nil, rideList{a, b}, rideString("ä"))
		require.NoError(t, err)
		assert.Equal(t, rideString(string(a)+"ä"+string(b)), r)
	})
	t.Run("two_byte_separator_over_limit", func(t *testing.T) {
		_, err := makeStringV6(nil, rideList{a, b, rideString("c")}, rideString("ä"))
		assert.EqualError(t, err, "makeStringV6: result length 502 exceeds maximum allowed 500")
	})
	t.Run("surrogate_pair_separator", func(t *testing.T) {
		// U+1F600 is 4 bytes in UTF-8 and 2 code units in UTF-16.
		_, err := makeStringV6(nil, rideList{a, rideString(strings.Repeat("b", 248))}, rideString("\U0001F600"))
		require.NoError(t, err)
		_, err = makeStringV6(nil, rideList{a, b}, rideString("\U0001F600"))
		assert.EqualError(t, err, "makeStringV6: result length 501 exceeds maximum allowed 500")
	})
	t.Run("result_bytes_over_max_string_size", func(t *testing.T) {
		// The UTF-16 length fits the limit, but the joined string is longer than a Ride string can be.
		list := rideList{rideString(strings.Repeat("x", 16000)), rideString(strings.Repeat("y", 16000))}
		sep := rideString(strings.Repeat("ä", 700)) // 700 code units, 1400 bytes.
		for _, f := range []func(environment, ...rideType) (rideType, error){makeString, makeString11C} {
			_, err := f(nil, list, sep)
			assert.EqualError(t, err, "makeString: result size 33400 bytes exceeds maximum allowed 32767")
		}
	})
}

func TestContains(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("ride"), rideString("ide")}, false, rideBoolean(true)},
		{[]rideType{rideString("string"), rideString("substring")}, false, rideBoolean(false)},
		{[]rideType{rideString(""), rideString("")}, false, rideBoolean(true)},
		{[]rideType{rideString("ride"), rideString("")}, false, rideBoolean(true)},
		{[]rideType{rideString(""), rideString("ride")}, false, rideBoolean(false)},
		{[]rideType{rideString(""), rideInt(3)}, true, nil},
		{[]rideType{rideString(""), rideString(""), rideInt(3), rideInt(0)}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
	} {
		r, err := contains(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestReplaceFirst(t *testing.T) {
	for i, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString("brown"), rideString("red")},
			false, rideString("quick red fox jumps over the lazy dog")},
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("bebe"), rideString("baby")},
			false, rideString("cafe baby dead beef cafe bebe")},
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString("red"), rideString("brown")},
			false, rideString("quick brown fox jumps over the lazy dog")},
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString(""), rideString(" ")},
			false, rideString(" quick brown fox jumps over the lazy dog")},
		{[]rideType{rideString("")}, true, nil},
		{[]rideType{rideString(""), rideInt(3)}, true, nil},
		{[]rideType{rideString("x"), rideString("y"), rideString("z"), rideInt(0)}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideString("x冬xqweqwe"), rideString("x冬xqw"), rideString("xxx")}, false,
			rideString("xxxeqwe")},
		{[]rideType{rideString("冬weqwe"), rideString("we"), rideString(" ")}, false, rideString("冬 qwe")},
		{[]rideType{rideString(""), rideString("x冬x"), rideString("xxx")}, false, rideString("")},
	} {
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			r, err := replaceFirst(nil, test.args...)
			if test.fail {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, test.r, r)
			}
		})
	}
}

func TestReplaceAll(t *testing.T) {
	for i, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString("brown"), rideString("red")},
			false, rideString("quick red fox jumps over the lazy dog")},
		{[]rideType{rideString("cafe bebe dead beef cafe bebe"), rideString("bebe"), rideString("baby")},
			false, rideString("cafe baby dead beef cafe baby")},
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString("red"), rideString("brown")},
			false, rideString("quick brown fox jumps over the lazy dog")},
		{[]rideType{rideString("quick brown fox jumps over the lazy dog"), rideString(""), rideString(" ")},
			false, rideString(" q u i c k   b r o w n   f o x   j u m p s   o v e r   t h e   l a z y   d o g ")},
		{[]rideType{rideString("")}, true, nil},
		{[]rideType{rideString(""), rideInt(3)}, true, nil},
		{[]rideType{rideString("x"), rideString("y"), rideString("z"), rideInt(0)}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideString("x冬xqweqwe"), rideString("x冬xqw"), rideString("xxx")}, false,
			rideString("xxxeqwe")},
		{[]rideType{rideString("冬weqwe"), rideString("we"), rideString(" ")}, false, rideString("冬 q ")},
		{[]rideType{rideString(""), rideString("x冬x"), rideString("xxx")}, false, rideString("")},
		{[]rideType{rideString("AAAAAAA"), rideString(""), rideString("B")}, false,
			rideString("BABABABABABABAB")},
	} {
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			r, err := replaceAll(nil, test.args...)
			if test.fail {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, test.r, r)
			}
		})
	}
}

func TestReplaceAllResultLimit(t *testing.T) {
	const limit = proto.MaxDataEntryValueSize // Scala DataEntryValueMax, 32,767 bytes.
	rep := strings.Repeat
	for _, test := range []struct {
		name     string
		s, o, n  string
		fail     bool
		expected string
	}{
		{"at_limit", rep("a", 100) + "x", "x", rep("b", limit-100), false,
			rep("a", 100) + rep("b", limit-100)},
		{"over_limit_by_one", rep("a", 100) + "x", "x", rep("b", limit-99), true, ""},
		{"100_max_replacements", rep("x", 100), "x", rep("b", limit), true, ""},
		{"empty_target_at_limit", rep("a", 16383), "", "B", false,
			"B" + strings.Join(strings.Split(rep("a", 16383), ""), "B") + "B"},
		{"empty_target_over_limit", rep("a", 16384), "", "B", true, ""},
		{"shrinking_replacement", rep("xy", 16383) + "x", "xy", "z", false, rep("z", 16383) + "x"},
		{"target_not_found", rep("a", limit), "zzz", rep("b", limit), false, rep("a", limit)},
		// The limit is in bytes: 10,923 three-byte runes are 32,769 bytes.
		{"multibyte_at_limit", rep("x", 10922) + "a", "x", "冬", false, rep("冬", 10922) + "a"},
		{"multibyte_over_limit", rep("x", 10923), "x", "冬", true, ""},
		// With an empty target the number of insertions is the rune count + 1, not the byte length + 1:
		// 8,191 three-byte runes (24,573 bytes) plus 8,192 insertions are 32,765 bytes.
		{"empty_target_multibyte_source_at_limit", rep("冬", 8191), "", "B", false,
			"B" + strings.Join(strings.Split(rep("冬", 8191), ""), "B") + "B"},
		{"empty_target_multibyte_source_over_limit", rep("冬", 8192), "", "B", true, ""},
		// Unlike replaceFirst, Scala always wraps the replaceAll result in CONST_STRING, so a source over the
		// limit (possible for strings created without the reduced limit) fails even if the target is not found.
		{"target_not_found_source_over_limit", rep("a", limit+1), "x", "b", true, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, err := replaceAll(nil, rideString(test.s), rideString(test.o), rideString(test.n))
			if test.fail {
				assert.ErrorContains(t, err, "replaceAll: length of result")
				assert.Nil(t, r)
				return
			}
			require.NoError(t, err)
			rs, ok := r.(rideString)
			require.True(t, ok)
			assert.LessOrEqual(t, len(rs), limit)
			assert.Equal(t, rideString(test.expected), rs)
		})
	}
}

// TestReplaceAllScalaSizeEstimation ports the cases of Scala ReplaceAllTest (commit 1b7093338f, "Improve size
// estimation in replaceAll"). For a failing call, a non-zero size is the result size Scala reports in its error and
// Gowaves must report the same; zero means that the reported sizes differ between the nodes.
func TestReplaceAllScalaSizeEstimation(t *testing.T) {
	const limit = proto.MaxDataEntryValueSize // Scala DataEntryValueMax, 32,767 bytes.
	rep := strings.Repeat
	for _, test := range []struct {
		name     string
		s, o, n  string
		fail     bool
		size     int
		expected string
	}{
		{"huge_empty_target_expansion", rep("A", 65536), "", rep("B", 65536), true, 4295098368, ""},
		{"large_empty_target_expansion", rep("A", 32768), "", rep("B", 32768), true, 1073807360, ""},
		{"large_non_empty_target_expansion", rep("A", 32768), "A", rep("B", 32768), true, 1073741824, ""},
		{"non_overlapping_matches_at_limit", rep("a", 21845), "aa", "bbb", false, 0, rep("bbb", 10922) + "a"},
		{"target_not_found_max_replacement", "abc", "x", rep("z", limit), false, 0, "abc"},
		{"empty_target_at_limit", rep("a", 16383), "", "b", false, 0, rep("ba", 16383) + "b"},
		{"utf8_bytes_over_limit", rep("a", 16384), "a", "é", true, 32768, ""},
		// Java inserts the replacement between the UTF-16 code units of each emoji, and the broken surrogates
		// are encoded as '?', so Scala reports 70,006 bytes while Gowaves computes 50,006. Both reject.
		{"empty_target_surrogate_pairs", rep("😀", 5000), "", "é😀", true, 0, ""},
		{"surrogate_pair_replacement", rep("aaa", 6000), "aa", "😀😀", true, 72000, ""},
		// The two Scala cases with a lone surrogate as the target ("\ud83d" and "\ude00") are not ported:
		// a lone UTF-16 surrogate has no UTF-8 encoding, so a Go string cannot hold one.
	} {
		t.Run(test.name, func(t *testing.T) {
			r, err := replaceAll(nil, rideString(test.s), rideString(test.o), rideString(test.n))
			if test.fail {
				require.Error(t, err)
				assert.ErrorContains(t, err, "replaceAll: length of result")
				if test.size != 0 {
					assert.ErrorContains(t, err, fmt.Sprintf("(%d)", test.size))
				}
				assert.Nil(t, r)
				return
			}
			require.NoError(t, err)
			rs, ok := r.(rideString)
			require.True(t, ok)
			assert.LessOrEqual(t, len(rs), limit)
			assert.Equal(t, rideString(test.expected), rs)
		})
	}
}

func TestReplaceFirstResultLimit(t *testing.T) {
	const limit = proto.MaxDataEntryValueSize // Scala DataEntryValueMax, 32,767 bytes.
	rep := strings.Repeat
	for _, test := range []struct {
		name     string
		s, o, n  string
		fail     bool
		expected string
	}{
		{"at_limit", "x" + rep("a", limit-2), "x", "bb", false, "bb" + rep("a", limit-2)},
		{"over_limit_by_one", "x" + rep("a", limit-2), "x", "bbb", true, ""},
		{"max_replacement_over_limit", "ax", "x", rep("b", limit), true, ""},
		{"target_not_found_large_replacement", rep("a", limit), "x", rep("b", limit), false, rep("a", limit)},
		{"empty_target_prepends_at_limit", rep("a", limit-1), "", "B", false, "B" + rep("a", limit-1)},
		{"empty_target_prepends_over_limit", rep("a", limit), "", "B", true, ""},
		// The limit is in bytes: 10,922 three-byte runes are 32,766 bytes.
		{"multibyte_at_limit", rep("冬", 10922), "冬", "冬a", false, "冬a" + rep("冬", 10921)},
		{"multibyte_over_limit", rep("冬", 10922), "冬", "冬ab", true, ""},
		// Scala returns the source unchanged if the target is not found, even if the source is over the limit
		// (possible for strings created without the reduced limit).
		{"target_not_found_source_over_limit", rep("a", limit+1), "x", "b", false, rep("a", limit+1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, err := replaceFirst(nil, rideString(test.s), rideString(test.o), rideString(test.n))
			if test.fail {
				assert.ErrorContains(t, err, "replaceFirst: length of result")
				assert.Nil(t, r)
				return
			}
			require.NoError(t, err)
			rs, ok := r.(rideString)
			require.True(t, ok)
			assert.Equal(t, rideString(test.expected), rs)
		})
	}
}

func TestReplaceResultLength(t *testing.T) {
	for _, test := range []struct {
		name                    string
		sLen, count, oLen, nLen int
		expected                int
		ok                      bool
	}{
		{"no_occurrences", 10, 0, 3, 100, 10, true},
		{"same_length", 10, 2, 3, 3, 10, true},
		{"shrinking", 10, 2, 3, 1, 6, true},
		{"shrinking_to_empty", 9, 3, 3, 0, 0, true},
		{"growing", 10, 2, 1, 4, 16, true},
		{"empty_target", 5, 6, 0, 1, 11, true},
		{"exactly_max_int", math.MaxInt - 2, 1, 0, 2, math.MaxInt, true},
		{"overflow_by_one", math.MaxInt - 1, 1, 0, 2, 0, false},
		{"overflow_by_count", 0, math.MaxInt/2 + 1, 0, 2, 0, false},
		{"exactly_max_int_by_count", 1, math.MaxInt / 2, 0, 2, math.MaxInt, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			l, ok := replaceResultLength(test.sLen, test.count, test.oLen, test.nLen)
			assert.Equal(t, test.ok, ok)
			assert.Equal(t, test.expected, l)
		})
	}
}

func TestDigitsStringNormalization(t *testing.T) {
	for i, test := range []struct {
		s string
		e string
	}{
		{"", ""},
		{"123", "123"},
		{"１２３", "123"},
		{"-１２３", "-123"},
		{"+１２３", "+123"},
		{"0１２３456", "0123456"},
	} {
		t.Run(fmt.Sprintf("test_%d", i+1), func(t *testing.T) {
			n, err := normalizeDigits(test.s)
			require.NoError(t, err)
			require.Equal(t, test.e, n)
		})
	}
}

// strictStringList is the reference implementation of the list check of mkStringStrict.
func strictStringList(list []rideType) ([]string, int, error) {
	parts := make([]string, len(list))
	pl := 0
	for i, item := range list {
		rs, ok := item.(rideString)
		if !ok {
			return nil, 0, errors.Errorf("unexpected list item type '%s'", item.instanceOf())
		}
		str := string(rs)
		parts[i] = str
		pl += len(str)
	}
	return parts, pl, nil
}
