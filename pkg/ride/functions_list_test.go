package ride

import (
	stderrs "errors"
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/ride/ast"
	ridec "github.com/wavesplatform/gowaves/pkg/ride/compiler"
)

func TestListRemoveByIndex(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideList{rideInt(1), rideInt(2), rideInt(3)}, rideInt(0)}, false, rideList{rideInt(2), rideInt(3)}},
		{[]rideType{rideList{rideInt(1), rideInt(2), rideInt(3)}, rideInt(1)}, false, rideList{rideInt(1), rideInt(3)}},
		{[]rideType{rideList{rideInt(1), rideInt(2), rideInt(3)}, rideInt(2)}, false, rideList{rideInt(1), rideInt(2)}},
		{[]rideType{rideList{rideInt(1), rideString("two"), rideBoolean(true)}, rideInt(2)}, false, rideList{rideInt(1), rideString("two")}},
		{[]rideType{rideString("abc"), rideInt(0)}, true, nil},
		{[]rideType{rideList{}, rideInt(0)}, true, nil},
		{[]rideType{rideList{rideString("a")}, rideInt(-1)}, true, nil},
		{[]rideType{rideList{rideString("a")}, rideInt(1)}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x")}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
	} {
		r, err := listRemoveByIndex(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestReplaceByIndex(t *testing.T) {
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideList{rideInt(1), rideInt(2), rideInt(3)}, rideInt(0), rideInt(5)}, false,
			rideList{rideInt(5), rideInt(2), rideInt(3)}},
		{[]rideType{rideList{rideInt(1), rideInt(2), rideInt(3)}, rideInt(1), rideInt(5)}, false,
			rideList{rideInt(1), rideInt(5), rideInt(3)}},
		{[]rideType{rideList{rideInt(1), rideInt(2), rideInt(3)}, rideInt(2), rideInt(5)}, false,
			rideList{rideInt(1), rideInt(2), rideInt(5)}},
		{[]rideType{rideList{rideInt(1), rideString("two"), rideBoolean(true)}, rideInt(2), rideString("three")},
			false, rideList{rideInt(1), rideString("two"), rideString("three")}},
		{[]rideType{rideString("abc"), rideInt(0), rideString("def")}, true, nil},
		{[]rideType{rideList{}, rideInt(0), rideUnit{}}, true, nil},
		{[]rideType{rideList{rideString("a")}, rideInt(-1), rideString("b")}, true, nil},
		{[]rideType{rideList{rideString("a")}, rideInt(1), rideString("b")}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideInt(1), rideString("x"), rideInt(0)}, true, nil},
		{[]rideType{rideInt(1)}, true, nil},
		{[]rideType{}, true, nil},
	} {
		r, err := listReplaceByIndex(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestFill(t *testing.T) {
	for i, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideInt(1), rideInt(0)}, false, rideList{rideInt(0)}},
		{[]rideType{rideInt(3), rideString("test")}, false,
			rideList{rideString("test"), rideString("test"), rideString("test")}},
		{[]rideType{rideInt(2), rideList{rideString("x"), rideString("y"), rideString("z")}}, false,
			rideList{
				rideList{rideString("x"), rideString("y"), rideString("z")},
				rideList{rideString("x"), rideString("y"), rideString("z")},
			}},

		{[]rideType{rideInt(-1), rideString("a")}, true, nil},
		{[]rideType{rideInt(0), rideString("a")}, true, nil},
		{[]rideType{rideInt(1001), rideString("a")}, true, nil},

		{[]rideType{rideList{}, rideUnit{}}, true, nil},
		{[]rideType{rideString("abc"), rideInt(0), rideString("def")}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{}, true, nil},
	} {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			r, err := fillList(nil, test.args...)
			if test.fail {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, test.r, r)
			}
		})
	}
}

func TestMedianInt(t *testing.T) {
	ints := func(values ...int64) rideList {
		r := make(rideList, len(values))
		for i, v := range values {
			r[i] = rideInt(v)
		}
		return r
	}
	oneToThousand := make(rideList, maxListSize)
	for i := range oneToThousand {
		oneToThousand[i] = rideInt(i + 1)
	}
	for _, test := range []struct {
		name string
		list rideList
		r    rideInt
	}{
		// Cases from the Scala node tests (IntegrationTest, "List[Int] median - ...").
		{"single", ints(7), 7},
		{"single zero", ints(0), 0},
		{"single max", ints(math.MaxInt64), math.MaxInt64},
		{"single min", ints(math.MinInt64), math.MinInt64},
		{"even mixed sign", ints(3, -8), -3},
		{"even near max", ints(math.MaxInt64, math.MaxInt64-2), math.MaxInt64 - 1},
		{"zero and min", ints(0, math.MinInt64), math.MinInt64 / 2},
		// Overflow-prone sums.
		{"max max", ints(math.MaxInt64, math.MaxInt64), math.MaxInt64},
		{"min min", ints(math.MinInt64, math.MinInt64), math.MinInt64},
		{"min max", ints(math.MinInt64, math.MaxInt64), -1},
		{"near min", ints(math.MinInt64, math.MinInt64+2), math.MinInt64 + 1},
		{"max max min min", ints(math.MaxInt64, math.MinInt64, math.MaxInt64, math.MinInt64), -1},
		// Non-overflowing inputs that already matched Scala.
		{"one to four", ints(1, 2, 3, 4), 2},
		{"negative even", ints(-4, -1, -3, -2), -3},
		{"odd", ints(5, -7, 1), 1},
		{"one to thousand", oneToThousand, 500},
	} {
		t.Run(test.name, func(t *testing.T) {
			orig := make(rideList, len(test.list))
			copy(orig, test.list)
			r, err := median(nil, test.list)
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
			assert.Equal(t, orig, test.list, "argument list must stay unchanged")
		})
	}
	_, err := median(nil, rideList{})
	assert.EqualError(t, err, "median: invalid list size 0")
}

func TestMedianIntInScript(t *testing.T) {
	const scriptTmpl = `
		{-# STDLIB_VERSION %d #-}
		{-# CONTENT_TYPE EXPRESSION #-}
		{-# SCRIPT_TYPE ACCOUNT #-}
		median([7]) == 7 &&
		median([1, 2, 3, 4]) == 2 &&
		median([3, -8]) == -3 &&
		median([9223372036854775807, 9223372036854775805]) == 9223372036854775806 &&
		median([9223372036854775807, 9223372036854775807]) == 9223372036854775807`
	for v := ast.LibV4; v <= ast.CurrentMaxLibraryVersion(); v++ {
		t.Run(fmt.Sprintf("libV%d", v), func(t *testing.T) {
			tree, errs := ridec.CompileToTree(fmt.Sprintf(scriptTmpl, v))
			require.NoError(t, stderrs.Join(errs...))
			require.Equal(t, v, tree.LibVersion)
			env := newTestEnv(t).withLibVersion(v).withComplexityLimit(10_000).toEnv()
			r, err := CallVerifier(env, tree)
			require.NoError(t, err)
			assert.True(t, r.Result())
		})
	}
}
