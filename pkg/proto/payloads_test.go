package proto //nolint:testpackage // White-box tests of the unexported payload decoding helpers.

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

const (
	// maxBoundedAllocBytes is the allocation budget for decoding a few dozen bytes of hostile input.
	maxBoundedAllocBytes = 1 << 20 // 1 MiB.
	// maxBoundedAllocs is the allocation count budget for the same.
	maxBoundedAllocs = 100
	// boundedAllocRuns is the number of measured runs, kept small because an unbounded decoder allocates
	// hundreds of GiB on each run.
	boundedAllocRuns = 3
)

// requireBoundedAllocs fails the test if f allocates more than the budget per run,
// measured with testing.AllocsPerRun and runtime.MemStats.TotalAlloc.
func requireBoundedAllocs(t *testing.T, f func()) {
	t.Helper()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	allocs := testing.AllocsPerRun(boundedAllocRuns, f)
	runtime.ReadMemStats(&after)
	// AllocsPerRun makes one warm-up call before the measured runs.
	allocated := (after.TotalAlloc - before.TotalAlloc) / (boundedAllocRuns + 1)
	assert.LessOrEqual(t, allocated, uint64(maxBoundedAllocBytes),
		"decoder allocated %d bytes per run, limit is %d", allocated, maxBoundedAllocBytes)
	assert.LessOrEqual(t, allocs, float64(maxBoundedAllocs),
		"decoder made %.0f allocations per run, limit is %d", allocs, maxBoundedAllocs)
}

// TestReadMessageFromOversizedCountBoundedAlloc sends a 21-byte frame (header with checksum followed by a
// 4-byte count of 0xFFFFFFFF) through the stream decoder. The decoder must return an error without allocating
// memory for the declared number of elements.
func TestReadMessageFromOversizedCountBoundedAlloc(t *testing.T) {
	// The content IDs whose stream payload starts with a uint32 element count.
	countListContentIDs := []PeerMessageID{
		ContentIDPeers,
		ContentIDGetSignatures,
		ContentIDSignatures,
		ContentIDGetBlockIDs,
		ContentIDBlockIDs,
	}
	for _, id := range countListContentIDs {
		t.Run(fmt.Sprintf("ContentID-0x%02x", byte(id)), func(t *testing.T) {
			frame := frameWithPayload(t, id, binary.BigEndian.AppendUint32(nil, math.MaxUint32))
			require.Len(t, frame, 21)
			var err error
			requireBoundedAllocs(t, func() {
				_, _, err = ReadMessageFrom(bytes.NewReader(frame))
			})
			assert.ErrorContains(t, err, "failed to read payload")
		})
	}
}

// TestCountListReadFromOversizedCount feeds each count-prefixed stream reader a count of 0xFFFFFFFF followed by
// EOF, or by a single element and EOF. The reader must fail on the missing data without allocating memory for
// the declared count.
func TestCountListReadFromOversizedCount(t *testing.T) {
	idBytes := NewBlockIDFromDigest(crypto.Digest{0x3}).Bytes()
	peerInfo, err := (&PeerInfo{Addr: net.IPv4(127, 0, 0, 1), Port: 6868}).MarshalBinary()
	require.NoError(t, err)
	payloads := []struct {
		name    string
		new     func() Payload
		element []byte // A single valid encoded list element.
	}{
		{"Signatures", func() Payload { return &Signatures{} }, bytes.Repeat([]byte{0x5}, crypto.SignatureSize)},
		{"BlockIDsPayload", func() Payload { return &BlockIDsPayload{} }, append([]byte{byte(len(idBytes))}, idBytes...)},
		{"PeerInfos", func() Payload { return &PeerInfos{} }, peerInfo},
	}
	for _, pc := range payloads {
		countPrefix := binary.BigEndian.AppendUint32(nil, math.MaxUint32)
		inputs := []struct {
			name string
			data []byte
		}{
			{"CountThenEOF", countPrefix},
			{"CountOneElementThenEOF", append(countPrefix, pc.element...)},
		}
		for _, in := range inputs {
			t.Run(pc.name+"/"+in.name, func(t *testing.T) {
				var (
					n       int64
					readErr error
				)
				requireBoundedAllocs(t, func() {
					n, readErr = pc.new().ReadFrom(bytes.NewReader(in.data))
				})
				require.Error(t, readErr)
				assert.ErrorIs(t, readErr, io.EOF)
				assert.Equal(t, int64(len(in.data)), n)
			})
		}
	}
}

// TestCountListRoundTrip writes count-prefixed list payloads with WriteTo and reads them back with ReadFrom.
// The lengths include lists longer than the readers' initial capacity cap, so the slices have to grow.
func TestCountListRoundTrip(t *testing.T) {
	lengths := []int{0, 1, 3, maxInitialListCapacity, maxInitialListCapacity + 1, 2*maxInitialListCapacity + 7}
	makeSignatures := func(l int) Payload {
		s := make(Signatures, l)
		for i := range s {
			binary.BigEndian.PutUint32(s[i][:4], uint32(i))
		}
		return &s
	}
	makeBlockIDs := func(l int) Payload {
		ids := make(BlockIDsPayload, l)
		for i := range ids {
			if i%2 == 0 {
				var sig crypto.Signature
				binary.BigEndian.PutUint32(sig[:4], uint32(i))
				ids[i] = NewBlockIDFromSignature(sig)
			} else {
				var d crypto.Digest
				binary.BigEndian.PutUint32(d[:4], uint32(i))
				ids[i] = NewBlockIDFromDigest(d)
			}
		}
		return &ids
	}
	makePeerInfos := func(l int) Payload {
		ps := make(PeerInfos, l)
		for i := range ps {
			ps[i] = PeerInfo{Addr: net.IPv4(10, byte(i>>16), byte(i>>8), byte(i)), Port: uint16(i)}
		}
		return &ps
	}
	payloads := []struct {
		name  string
		make  func(int) Payload
		empty func() Payload
	}{
		{"Signatures", makeSignatures, func() Payload { return &Signatures{} }},
		{"BlockIDsPayload", makeBlockIDs, func() Payload { return &BlockIDsPayload{} }},
		{"PeerInfos", makePeerInfos, func() Payload { return &PeerInfos{} }},
	}
	for _, pc := range payloads {
		for _, l := range lengths {
			t.Run(fmt.Sprintf("%s/%d", pc.name, l), func(t *testing.T) {
				in := pc.make(l)
				buf := new(bytes.Buffer)
				wn, err := in.WriteTo(buf)
				require.NoError(t, err)
				require.Equal(t, int64(buf.Len()), wn)

				out := pc.empty()
				rn, err := out.ReadFrom(bytes.NewReader(buf.Bytes()))
				require.NoError(t, err)
				assert.Equal(t, wn, rn)
				assert.Equal(t, in, out)
			})
		}
	}
}
