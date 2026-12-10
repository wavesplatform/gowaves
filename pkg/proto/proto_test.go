package proto

import (
	"bytes"
	"encoding"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

type marshallable interface {
	io.WriterTo
	io.ReaderFrom
}

type comparable interface {
	Equal(comparable) bool
}

type testable interface {
	marshallable
}

type protocolMarshallingTest struct {
	testMessage testable
	testEncoded string
}

func (h *Header) Equal(d comparable) bool {
	p, ok := d.(*Header)
	if !ok {
		return false
	}
	return *h == *p
}

func (m *GetPeersMessage) Equal(d comparable) bool {
	p, ok := d.(*GetPeersMessage)
	if !ok {
		return false
	}

	return *m == *p
}

func (m *PeersMessage) Equal(d comparable) bool {
	p, ok := d.(*PeersMessage)
	if !ok {
		return false
	}

	if len(m.Peers) != len(p.Peers) {
		return false
	}

	for i := 0; i < len(m.Peers); i++ {
		if !m.Peers[i].Addr.Equal(p.Peers[i].Addr) {
			return false
		}
		if m.Peers[i].Port != p.Peers[i].Port {
			return false
		}
	}

	return true
}

func (m *GetSignaturesMessage) Equal(d comparable) bool {
	p, ok := d.(*GetSignaturesMessage)
	if !ok {
		return false
	}
	if len(m.Signatures) != len(p.Signatures) {
		return false
	}
	for i := 0; i < len(m.Signatures); i++ {
		if m.Signatures[i] != p.Signatures[i] {
			return false
		}
	}

	return true
}

func (m *SignaturesMessage) Equal(d comparable) bool {
	p, ok := d.(*SignaturesMessage)
	if !ok {
		return false
	}
	if len(m.Signatures) != len(p.Signatures) {
		return false
	}
	for i := 0; i < len(m.Signatures); i++ {
		if m.Signatures[i] != p.Signatures[i] {
			return false
		}
	}

	return true
}

func (m *GetBlockMessage) Equal(d comparable) bool {
	p, ok := d.(*GetBlockMessage)
	if !ok {
		return false
	}

	return *m == *p
}

func (m *BlockMessage) Equal(d comparable) bool {
	p, ok := d.(*BlockMessage)
	if !ok {
		return false
	}

	return bytes.Equal(m.BlockBytes, p.BlockBytes)
}

func (m *ScoreMessage) Equal(d comparable) bool {
	p, ok := d.(*ScoreMessage)
	if !ok {
		return false
	}
	return bytes.Equal(m.Score, p.Score)
}

func (m *TransactionMessage) Equal(d comparable) bool {
	p, ok := d.(*TransactionMessage)
	if !ok {
		return false
	}
	return bytes.Equal(m.Transaction, p.Transaction)
}

func makeDigest(b byte) crypto.Digest {
	var d crypto.Digest
	for i := range d {
		d[i] = b
	}
	return d
}

func makeSignature(b byte) crypto.Signature {
	var s crypto.Signature
	for i := range s {
		s[i] = b
	}
	return s
}

var tests = []protocolMarshallingTest{
	{
		&GetPeersMessage{},
		//P. Len |    Magic | ContentID | Payload Length | PayloadChecksum | Payload
		"00000009  12345678     01         00000000              ",
	},
	{
		&PeersMessage{[]PeerInfo{
			{net.IPv4(0x8e, 0x5d, 0x25, 0x79), 0x1ad4},
			{net.IPv4(0x34, 0x4d, 0x6f, 0xdb), 0x1acf},
			{net.IPv4(0x34, 0x1c, 0x42, 0xd9), 0x1acf},
			{net.IPv4(0x34, 0x1e, 0x2f, 0x43), 0x1acf},
			{net.IPv4(0x34, 0x33, 0x5c, 0xb6), 0x1acf},
		},
		},
		//P. Len |    Magic | ContentID | Payload Length | PayloadChecksum | Payload
		"00000039  12345678      02         0000002c      0b9ebfaf   00000005 8e5d2579 00001ad4 344d6fdb 00001acf 341c42d9 00001acf 341e2f43 00001acf 34335cb6 00001acf",
	},
	{
		&PeersMessage{[]PeerInfo{{net.IPv4(1, 2, 3, 4), 0x8888}}},
		//P. Len |    Magic | ContentID | Payload Length | PayloadChecksum | Payload
		"00000019  12345678      02         0000000c         648fa8c8     00000001 01020304 00008888",
	},
	{
		&GetSignaturesMessage{[]crypto.Signature{{0x01}}},
		//P. Len |    Magic | ContentID | Payload Length | PayloadChecksum | Payload
		"00000051  12345678      14         00000044      5474fb17   00000001 01000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000",
	},
	{
		&SignaturesMessage{[]crypto.Signature{{0x13}}},
		//P. Len |    Magic | ContentID | Payload Length | PayloadChecksum | Payload
		"00000051  12345678      15         00000044         5e0c8bee    00000001 13000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000",
	},
	{
		&GetBlockMessage{NewBlockIDFromSignature(crypto.Signature{0x15, 0x12})},
		//P. Len |    Magic | ContentID | Payload Length | PayloadChecksum | Payload
		"0000004d  12345678      16         00000040          01d5a895   15120000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000",
	},
	{
		&BlockMessage{[]byte{0x66, 0x42}},
		//P. Len |    Magic | ContentID | Payload Length | PayloadChecksum | Payload
		"0000000f  12345678       17         00000002      c2426c62   6642",
	},
	{
		&ScoreMessage{[]byte{0x66, 0x42}},
		//P. Len |    Magic | ContentID | Payload Length | PayloadChecksum | Payload
		"0000000f  12345678       18         00000002      c2426c62   6642",
	},
	{
		&ScoreMessage{[]byte{0x01, 0x47, 0x02, 0x0e, 0x5b, 0x00, 0x75, 0x7a, 0xbe}},
		//P. Len |    Magic | ContentID | Payload Length | PayloadChecksum | Payload
		"00000016  12345678       18         00000009      74580717   01 47 02 0e 5b 00 75 7a be",
	},
	{
		&TransactionMessage{[]byte{0x66, 0x42}},
		//P. Len |    Magic | ContentID | Payload Length | PayloadChecksum | Payload
		"0000000f  12345678       19         00000002      c2426c62   6642",
	},
	{
		&GetBlockIDsMessage{Blocks: []BlockID{
			NewBlockIDFromDigest(makeDigest(0x01)),
			NewBlockIDFromSignature(makeSignature(0x02)),
			NewBlockIDFromDigest(makeDigest(0x03)),
		}},
		// P. Len |    Magic | ContentID | Payload Length | PayloadChecksum | Payload
		//nolint:lll
		"00000094  12345678       20         00000087  20261ba5  00000003 200101010101010101010101010101010101010101010101010101010101010101 4002020202020202020202020202020202020202020202020202020202020202020202020202020202020202020202020202020202020202020202020202020202 200303030303030303030303030303030303030303030303030303030303030303",
	},
	{
		&GetBlockMessage{BlockID: NewBlockIDFromDigest(makeDigest(0x01))},
		"0000002d  12345678  16  00000020  f40ceaf8  0101010101010101010101010101010101010101010101010101010101010101",
	},
}

func TestProtocolMarshalling(t *testing.T) {
	for _, v := range tests {
		t.Run(fmt.Sprintf("%T", v.testMessage), func(t *testing.T) {
			trimmed := strings.ReplaceAll(v.testEncoded, " ", "")
			decoded, err := hex.DecodeString(trimmed)
			require.NoError(t, err)

			buf := new(bytes.Buffer)
			_, err = v.testMessage.WriteTo(buf)
			require.NoError(t, err)
			assert.Equal(t, decoded, buf.Bytes())

			tmt := reflect.TypeOf(v.testMessage).Elem()

			msg, ok := v.testMessage.(Message)
			require.True(t, ok)
			bts, err := msg.MarshalBinary()
			require.NoError(t, err)
			assert.ElementsMatch(t, decoded, bts)

			p := reflect.New(tmt)
			m, ok := reflect.TypeAssert[Message](p)
			require.True(t, ok)
			_, err = m.ReadFrom(buf)
			require.NoError(t, err)
			require.Equal(t, v.testMessage, m)

			msg2, ok := reflect.TypeAssert[Message](reflect.New(tmt))
			require.True(t, ok)
			err = msg2.UnmarshalBinary(decoded)
			require.NoError(t, err)
			assert.Equal(t, v.testMessage, msg2)
		})
	}
}

func TestTransactionMessageUnmarshalBinary(t *testing.T) {
	p := TransactionMessage{
		Transaction: []byte("transaction"),
	}

	bts, err := p.MarshalBinary()
	require.NoError(t, err)

	otherBts := make([]byte, len(bts)+100)
	copy(otherBts, bts)

	p2 := TransactionMessage{}
	err = p2.UnmarshalBinary(otherBts)
	require.NoError(t, err)
	assert.Equal(t, []byte("transaction"), []byte(p2.Transaction))
}

func TestPeerInfoMarshalJSON(t *testing.T) {
	p := PeerInfo{
		Addr: net.ParseIP("8.8.8.8"),
		Port: 80,
	}
	js, err := json.Marshal(p)
	require.Nil(t, err)
	assert.Equal(t, `"8.8.8.8:80"`, string(js))

	// test incorrect struct
	p = PeerInfo{}
	_, err = json.Marshal(p)
	require.NotNil(t, err)
}

func TestNewPeerInfoFromString(t *testing.T) {
	tests := []struct {
		in                      string
		out                     PeerInfo
		err                     string
		platformDependentErrMsg bool
	}{
		{in: "34.253.153.4:6868", out: PeerInfo{net.IPv4(34, 253, 153, 4).To4(), 6868}, err: ""},
		{
			in:  "34.444.153.4:6868",
			out: PeerInfo{},
			err: "failed to resolve host: failed to resolve host \"34.444.153.4\": lookup 34.444.153.4: no such host",
		},
		{
			in:                      "jfhasjdhfkmnn:6868",
			out:                     PeerInfo{},
			err:                     "failed to resolve host: failed to resolve host \"jfhasjdhfkmnn\": ",
			platformDependentErrMsg: true,
		},
		{
			in:  "localhost:6868",
			out: PeerInfo{net.IPv4(127, 0, 0, 1).To4(), 6868},
			err: "",
		},
		{
			in:  "127.0.0.1:6868",
			out: PeerInfo{net.IPv4(127, 0, 0, 1).To4(), 6868},
			err: "",
		},
		{
			in:  fmt.Sprintf("34.44.153.4:%d", math.MaxUint16+1),
			out: PeerInfo{},
			err: fmt.Sprintf("invalid port \"%d\"", math.MaxUint16+1),
		},
		{
			in:  fmt.Sprintf("34.44.153.4:%d", -42),
			out: PeerInfo{},
			err: fmt.Sprintf("invalid port \"%d\"", -42),
		},
		{in: "34.44.153.4:bugaga", out: PeerInfo{}, err: "invalid port \"bugaga\""},
		{in: "34.44.153.4:0", out: PeerInfo{}, err: "invalid port \"0\""},
		{in: "34.44.153.4:", out: PeerInfo{}, err: "invalid port \"\""},
		{
			in:  "34.44.153.4",
			out: PeerInfo{},
			err: "failed to split host and port: address 34.44.153.4: missing port in address",
		},
		{
			in:  "34.44.153.4:42:",
			out: PeerInfo{},
			err: "failed to split host and port: address 34.44.153.4:42:: too many colons in address",
		},
	}
	for i, tc := range tests {
		t.Run(fmt.Sprintf("case_%d", i), func(t *testing.T) {
			t.Run("NewPeerInfoFromString", func(t *testing.T) {
				rs, err := NewPeerInfoFromString(tc.in)
				if tc.err != "" {
					if tc.platformDependentErrMsg {
						assert.ErrorContains(t, err, tc.err)
					} else {
						assert.EqualError(t, err, tc.err)
					}
				} else {
					require.NoError(t, err)
					assert.Equal(t, tc.out, rs)
				}
			})
			t.Run("NewPeerInfosFromString", func(t *testing.T) {
				rs, err := NewPeerInfosFromString(tc.in)
				if tc.err != "" {
					if tc.platformDependentErrMsg {
						assert.ErrorContains(t, err, tc.err)
					} else {
						assert.EqualError(t, err, tc.err)
					}
				} else {
					require.NoError(t, err)
					assert.Len(t, rs, 1)
					res := rs[0]
					assert.Equal(t, tc.out, res)
				}
			})
		})
	}
}

func TestPeerInfoUnmarshalJSON(t *testing.T) {
	p := new(PeerInfo)
	err := json.Unmarshal([]byte(`"/159.65.239.245:6868"`), p)
	require.Nil(t, err)
	assert.Equal(t, "159.65.239.245", p.Addr.String())
	assert.Equal(t, uint16(6868), p.Port)
}

func TestPeerInfoUnmarshalJSONWithoutSlash(t *testing.T) {
	p := new(PeerInfo)
	err := json.Unmarshal([]byte(`"159.65.239.245:6868"`), p)
	require.Nil(t, err)
	assert.Equal(t, "159.65.239.245", p.Addr.String())
	assert.Equal(t, uint16(6868), p.Port)
}

func TestPeerInfoUnmarshalJSONWithoutPort(t *testing.T) {
	p := new(PeerInfo)
	err := json.Unmarshal([]byte(`"/159.65.239.245"`), p)
	require.Nil(t, err)
	assert.Equal(t, "159.65.239.245", p.Addr.String())
	assert.Equal(t, uint16(0), p.Port)
}

func TestPeerInfoUnmarshalJSONNotAvailable(t *testing.T) {
	p := new(PeerInfo)
	err := json.Unmarshal([]byte(`"N/A"`), p)
	require.Nil(t, err)
	assert.Equal(t, &PeerInfo{}, p)
}

func TestHandshakeReadFrom(t *testing.T) {
	b := []byte{6, 119, 97, 118, 101, 115, 84, 0, 0, 0, 0, 0, 0, 0, 13, 0, 0, 0, 2, 11, 78, 111, 100, 101, 45, 53, 49, 52, 49, 55, 56, 0, 0, 0, 0, 0, 7, 216, 130, 0, 0, 0, 0 /*timestamp*/, 0, 0, 0, 0, 0, 0, 0, 0}
	h := Handshake{}
	_, err := h.ReadFrom(bytes.NewReader(b))
	require.NoError(t, err)
	assert.Equal(t, "wavesT", h.AppName)
	assert.Equal(t, NewVersion(0, 13, 2), h.Version)
	assert.Equal(t, "Node-514178", h.NodeName)
	assert.Empty(t, h.DeclaredAddr)
}

func TestHandshakeReadFrom2(t *testing.T) {
	b := []byte{
		6, 119, 97, 118, 101, 115, 84, // app name
		0, 0, 0, 0, 0, 0, 0, 15, 0, 0, 0, 2, // version
		23, 116, 101, 115, 116, 110, 111, 100, 101, 49, 46, 119, 97, 118, 101, 115, 110, 111, 100, 101, 46, 110, 101, 116, // node name
		0, 0, 0, 0, 0, 9, 101, 17, // nonce
		0, 0, 0, 8 /*length*/, 217, 100, 219, 251, 0, 0, 26, 207,
		0, 0, 0, 0, 0, 0, 0, 1, // timestamp
	}
	h := Handshake{}
	_, err := h.ReadFrom(bytes.NewReader(b))
	require.NoError(t, err)
	assert.Equal(t, "wavesT", h.AppName)
	assert.Equal(t, NewVersion(0, 15, 2), h.Version)
	assert.Equal(t, "testnode1.wavesnode.net", h.NodeName)
	assert.EqualValues(t, 615697, h.NodeNonce)
	require.NoError(t, err)

	assert.Equal(t, NewHandshakeTCPAddr(net.IPv4(217, 100, 219, 251), 6863), h.DeclaredAddr)
	assert.EqualValues(t, 1, h.Timestamp)

	buf := new(bytes.Buffer)
	_, _ = h.WriteTo(buf)
	require.Equal(t, b, buf.Bytes())
}

func TestHandshakeRoundTrip(t *testing.T) {
	buf := new(bytes.Buffer)

	h1 := Handshake{
		AppName:      "wavesT",
		Version:      NewVersion(0, 15, 2),
		NodeName:     "testnode1.wavesnode.net",
		NodeNonce:    615697,
		DeclaredAddr: NewHandshakeTCPAddr(net.IPv4(217, 100, 219, 251), 6863),
		Timestamp:    222233,
	}

	_, _ = h1.WriteTo(buf)

	h2 := Handshake{}
	_, _ = h2.ReadFrom(buf)
	assert.Equal(t, h1, h2)
}

func TestTransactionMessageMarshalRoundTrip(t *testing.T) {
	bts := []byte{
		0, 0, 1, 42, // total length
		18, 52, 86, 120, // magic
		25,          // transaction marker
		0, 0, 1, 29, // payload length
		208, 57, 41, 65, 4, 119, 220, 26, 37, 147, 197, 72, 109, 170, 147, 83, 220, 218, 17, 212, 125, 39, 185, 131, 203, 69, 8, 149, 185, 215, 35, 33, 52, 201, 186, 41, 33, 5, 224, 50, 154, 110, 14, 167, 44, 2, 106, 176, 54, 15, 65, 224, 128, 42, 203, 173, 248, 58, 234, 2, 226, 79, 100, 91, 156, 240, 21, 122, 6, 4, 136, 194, 176, 221, 33, 193, 126, 39, 31, 18, 42, 194, 241, 210, 179, 65, 245, 146, 6, 241, 229, 173, 11, 254, 121, 119, 248, 63, 231, 108, 128, 69, 1, 252, 128, 182, 134, 205, 22, 113, 112, 222, 246, 195, 232, 27, 191, 145, 230, 69, 162, 55, 112, 210, 135, 135, 126, 165, 69, 100, 184, 192, 145, 75, 122, 1, 252, 128, 182, 134, 205, 22, 113, 112, 222, 246, 195, 232, 27, 191, 145, 230, 69, 162, 55, 112, 210, 135, 135, 126, 165, 69, 100, 184, 192, 145, 75, 122, 0, 0, 1, 105, 6, 165, 214, 102, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 76, 75, 64, 1, 87, 243, 56, 252, 214, 234, 246, 38, 66, 79, 1, 239, 32, 122, 48, 14, 249, 87, 62, 63, 29, 174, 141, 205, 109, 0, 69, 100, 50, 99, 99, 55, 101, 100, 99, 52, 53, 51, 52, 100, 98, 101, 56, 53, 101, 56, 100, 99, 55, 52, 51, 55, 101, 54, 101, 101, 100, 50, 54, 52, 56, 55, 57, 54, 50, 48, 100, 51, 50, 52, 102, 52, 98, 57, 98, 55, 52, 101, 99, 52, 50, 56, 98, 99, 51, 51, 102, 101, 98, 49, 52, 32, 62, 133, 252, 18}

	m := TransactionMessage{}
	require.NoError(t, m.UnmarshalBinary(bts))

	bts2, err := m.MarshalBinary()
	require.NoError(t, err)
	assert.Equal(t, bts, bts2)
}

func TestU8String(t *testing.T) {
	s := NewU8String("bla bla")

	buf := new(bytes.Buffer)

	_, _ = s.WriteTo(buf)

	s2 := NewU8String("")
	_, _ = s2.ReadFrom(buf)
	assert.Equal(t, s, s2)
}

func TestHandshakeTCPAddr_ReadWrite(t *testing.T) {
	tests := []HandshakeTCPAddr{{}, NewHandshakeTCPAddr(net.IPv4(127, 0, 0, 1), 6868)}
	for _, v := range tests {
		t.Run(fmt.Sprintf("%T", v), func(t *testing.T) {
			buf := new(bytes.Buffer)
			a := HandshakeTCPAddr{}
			_, err := v.WriteTo(buf)
			require.NoError(t, err)

			_, err = a.ReadFrom(buf)
			require.NoError(t, err)

			require.Equal(t, v, a)
			require.Equal(t, v.Port, a.Port)
		})
	}
}

func TestHandshakeTCPAddr_Empty(t *testing.T) {
	a := HandshakeTCPAddr{}
	require.True(t, a.Empty())
	b := NewHandshakeTCPAddr(net.IPv4(127, 0, 0, 1), 10)
	require.False(t, b.Empty())
}

func TestHandshakeTCPAddrCastToTCPAddr(t *testing.T) {
	ha := NewHandshakeTCPAddr(net.IPv4(1, 1, 1, 1), 8080)
	ca := net.TCPAddr(ha)
	assert.Equal(t, "1.1.1.1:8080", ca.String())
	a := net.Addr(&ca)
	assert.Equal(t, "1.1.1.1:8080", a.String())
	ta, ok := a.(*net.TCPAddr)
	assert.True(t, ok)
	assert.Equal(t, "1.1.1.1:8080", ta.String())
}

func TestNewVersionFromString(t *testing.T) {
	v, err := NewVersionFromString("1.2.3")
	require.NoError(t, err)
	assert.Equal(t, NewVersion(1, 2, 3), v)
	v, err = NewVersionFromString("1.2")
	require.NoError(t, err)
	assert.Equal(t, NewVersion(1, 2, 0), v)
	v, err = NewVersionFromString("1")
	require.NoError(t, err)
	assert.Equal(t, NewVersion(1, 0, 0), v)
	_, err = NewVersionFromString("")
	assert.Error(t, err)
	_, err = NewVersionFromString("1.2.3.4")
	assert.Error(t, err)
	_, err = NewVersionFromString("1234567890.5555555555.9999999999")
	assert.Error(t, err)
	_, err = NewVersionFromString("-1234.-4567.-8900")
	assert.Error(t, err)
}

func TestVersionsSort(t *testing.T) {
	versions := []Version{
		NewVersion(0, 16, 1),
		NewVersion(0, 13, 4),
		NewVersion(0, 16, 5),
		NewVersion(0, 15, 5),
		NewVersion(0, 16, 1),
		NewVersion(1, 0, 0),
		NewVersion(1, 2, 3),
	}
	v := ByVersion(versions)
	sort.Sort(v)
	expected := []Version{
		NewVersion(0, 13, 4),
		NewVersion(0, 15, 5),
		NewVersion(0, 16, 1),
		NewVersion(0, 16, 1),
		NewVersion(0, 16, 5),
		NewVersion(1, 0, 0),
		NewVersion(1, 2, 3),
	}
	assert.Equal(t, expected, []Version(v))
}

func TestGetSignaturesMessageRoundTrip(t *testing.T) {
	msg := GetSignaturesMessage{Signatures: []crypto.Signature{{0x1}, {0x2}}}
	msgBytes, err := msg.MarshalBinary()
	assert.NoError(t, err)
	var res GetSignaturesMessage
	err = res.UnmarshalBinary(msgBytes)
	assert.NoError(t, err)
	assert.Equal(t, res, msg)
}

func TestGetBlockIdsMessageRoundTrip(t *testing.T) {
	id0 := NewBlockIDFromSignature(crypto.Signature{0x1})
	id1 := NewBlockIDFromSignature(crypto.Signature{0x2})
	id2 := NewBlockIDFromDigest(crypto.Digest{0x3})
	msg := GetBlockIDsMessage{Blocks: []BlockID{id0, id1, id2}}
	msgBytes, err := msg.MarshalBinary()
	assert.NoError(t, err)
	var res GetBlockIDsMessage
	err = res.UnmarshalBinary(msgBytes)
	assert.NoError(t, err)
	assert.Equal(t, res, msg)
}

func TestBlockIdsMessageRoundTrip(t *testing.T) {
	id0 := NewBlockIDFromSignature(crypto.Signature{0x1})
	id1 := NewBlockIDFromSignature(crypto.Signature{0x2})
	id2 := NewBlockIDFromDigest(crypto.Digest{0x3})
	msg := BlockIDsMessage{Blocks: []BlockID{id0, id1, id2}}
	msgBytes, err := msg.MarshalBinary()
	assert.NoError(t, err)
	var res BlockIDsMessage
	err = res.UnmarshalBinary(msgBytes)
	assert.NoError(t, err)
	assert.Equal(t, res, msg)
}

// TestPayloadDecodersRoundTrip covers the decoders that take their payload through payloadOf.
func TestPayloadDecodersRoundTrip(t *testing.T) {
	payload := BytesPayload{0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10}
	microBlockBody := BytesPayload(bytes.Repeat([]byte{0x5a}, crypto.SignatureSize*2+1))
	id0 := NewBlockIDFromSignature(crypto.Signature{0x1})
	id1 := NewBlockIDFromDigest(crypto.Digest{0x2})
	peers := PeerInfos{{Addr: net.ParseIP("127.0.0.1"), Port: 6868}, {Addr: net.ParseIP("10.0.0.2"), Port: 6869}}
	signatures := Signatures{crypto.Signature{0x1}, crypto.Signature{0x2}}
	for _, tc := range []struct {
		name string
		msg  Message
		res  func() Message
	}{
		{"PeersMessage", &PeersMessage{Peers: peers},
			func() Message { return &PeersMessage{} }},
		{"GetSignaturesMessage", &GetSignaturesMessage{Signatures: signatures},
			func() Message { return &GetSignaturesMessage{} }},
		{"SignaturesMessage", &SignaturesMessage{Signatures: signatures},
			func() Message { return &SignaturesMessage{} }},
		{"ScoreMessage", &ScoreMessage{Score: payload},
			func() Message { return &ScoreMessage{} }},
		{"TransactionMessage", &TransactionMessage{Transaction: payload},
			func() Message { return &TransactionMessage{} }},
		{"MicroBlockMessage", &MicroBlockMessage{Body: microBlockBody},
			func() Message { return &MicroBlockMessage{} }},
		{"MicroBlockRequestMessage", &MicroBlockRequestMessage{TotalBlockSig: id0},
			func() Message { return &MicroBlockRequestMessage{} }},
		{"MicroBlockInvMessage", &MicroBlockInvMessage{Body: payload},
			func() Message { return &MicroBlockInvMessage{} }},
		{"GetBlockIDsMessage", &GetBlockIDsMessage{Blocks: []BlockID{id0, id1}},
			func() Message { return &GetBlockIDsMessage{} }},
		{"BlockIDsMessage", &BlockIDsMessage{Blocks: []BlockID{id0, id1}},
			func() Message { return &BlockIDsMessage{} }},
		{"BlockSnapshotMessage", &BlockSnapshotMessage{Bytes: payload},
			func() Message { return &BlockSnapshotMessage{} }},
		{"MicroBlockSnapshotMessage", &MicroBlockSnapshotMessage{Bytes: payload},
			func() Message { return &MicroBlockSnapshotMessage{} }},
		{"BlockMessage", &BlockMessage{BlockBytes: payload},
			func() Message { return &BlockMessage{} }},
		{"EndorseBlockMessage", &EndorseBlockMessage{Bytes: payload},
			func() Message { return &EndorseBlockMessage{} }},
		{"PBBlockMessage", &PBBlockMessage{PBBlockBytes: payload},
			func() Message { return &PBBlockMessage{} }},
		{"PBTransactionMessage", &PBTransactionMessage{Transaction: payload},
			func() Message { return &PBTransactionMessage{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msgBytes, err := tc.msg.MarshalBinary()
			require.NoError(t, err)

			res := tc.res()
			require.NoError(t, res.UnmarshalBinary(msgBytes))
			assert.Equal(t, tc.msg, res)

			// Trailing bytes after the frame must not leak into the payload.
			withTail := append(bytes.Clone(msgBytes), 0xde, 0xad, 0xbe, 0xef)
			res = tc.res()
			require.NoError(t, res.UnmarshalBinary(withTail))
			assert.Equal(t, tc.msg, res)

			// The decoded message must not alias the input buffer.
			for i := range withTail {
				withTail[i] = 0xff
			}
			assert.Equal(t, tc.msg, res)

			// Round trip through the generic decoder.
			decoded, err := UnmarshalMessage(msgBytes)
			require.NoError(t, err)
			assert.Equal(t, tc.msg, decoded)
		})
	}
}

// TestBlockIDsDecodersStopAtFrameEnd checks that the block ID decoders do not read past the declared payload:
// the payload ends in the middle of the last block ID, and the bytes after the frame would complete it.
func TestBlockIDsDecodersStopAtFrameEnd(t *testing.T) {
	id := NewBlockIDFromDigest(crypto.Digest{0x3})
	idBytes := id.Bytes()
	full := append([]byte{0x00, 0x00, 0x00, 0x01, byte(len(idBytes))}, idBytes...)
	truncated := full[:len(full)-1]
	for _, tc := range []struct {
		name string
		id   PeerMessageID
		msg  Message
	}{
		{"GetBlockIDsMessage", ContentIDGetBlockIDs, &GetBlockIDsMessage{}},
		{"BlockIDsMessage", ContentIDBlockIDs, &BlockIDsMessage{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := frameWithPayload(t, tc.id, truncated)
			data := append(bytes.Clone(frame), full[len(full)-1:]...)
			assert.ErrorContains(t, tc.msg.UnmarshalBinary(data), "block IDs count 1 exceeds payload of 32 bytes")
		})
	}
}

// blockIDsCountCases are block ID list payloads whose declared count cannot fit in the remaining bytes.
// Each encoded block ID takes at least 1 + crypto.DigestSize bytes.
func blockIDsCountCases() []struct {
	name    string
	payload []byte
	errText string
} {
	idBytes := NewBlockIDFromDigest(crypto.Digest{0x3}).Bytes()
	oneID := append([]byte{byte(len(idBytes))}, idBytes...)
	countPrefix := func(count uint32) []byte {
		return binary.BigEndian.AppendUint32(nil, count)
	}
	return []struct {
		name    string
		payload []byte
		errText string
	}{
		{"MaxCountEmptyRemainder", countPrefix(math.MaxUint32),
			"block IDs count 4294967295 exceeds payload of 0 bytes"},
		{"CountTwoDataForOne", append(countPrefix(2), oneID...),
			"block IDs count 2 exceeds payload of 33 bytes"},
		{"CountOneDataOneByteShort", append(countPrefix(1), oneID[:len(oneID)-1]...),
			"block IDs count 1 exceeds payload of 32 bytes"},
	}
}

// TestUnmarshalBlockIDsCountExceedsPayload checks that unmarshalBlockIDs rejects a count that the payload cannot
// hold before allocating the result slice.
func TestUnmarshalBlockIDsCountExceedsPayload(t *testing.T) {
	for _, tc := range blockIDsCountCases() {
		t.Run(tc.name, func(t *testing.T) {
			ids, err := unmarshalBlockIDs(tc.payload)
			assert.Nil(t, ids)
			assert.ErrorContains(t, err, tc.errText)
		})
	}
}

// TestUnmarshalBlockIDsMalformedIDs checks inputs whose count passes the minimum size bound
// but whose block IDs are malformed: the per-ID checks must still reject them.
func TestUnmarshalBlockIDsMalformedIDs(t *testing.T) {
	sigID := NewBlockIDFromSignature(crypto.Signature{0x1}).Bytes()
	countPrefix := func(count uint32) []byte {
		return binary.BigEndian.AppendUint32(nil, count)
	}
	for _, tc := range []struct {
		name    string
		payload []byte
		errText string
	}{
		// 64 + 2 bytes pass the bound for two IDs (2*33 = 66), but the second ID has only its length byte.
		{"SecondIDMissingBytes", append(append(append(countPrefix(2), byte(len(sigID))), sigID...), byte(len(sigID))),
			"message too short 66"},
		// 97 bytes pass the bound for two IDs, but the second ID declares 64 bytes and only 31 remain.
		{"SecondIDShortBytes", append(append(append(countPrefix(2), byte(len(sigID))), sigID...),
			append([]byte{byte(len(sigID))}, bytes.Repeat([]byte{0x7}, 31)...)...), "message too short 97"},
		{"ZeroLengthID", append(countPrefix(1), bytes.Repeat([]byte{0x0}, 1+crypto.DigestSize)...),
			"bad block ID bytes"},
		{"UnsupportedIDLength", append(append(countPrefix(1), 10), bytes.Repeat([]byte{0x7}, crypto.DigestSize)...),
			"bad block ID bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ids, err := unmarshalBlockIDs(tc.payload)
			assert.Nil(t, ids)
			assert.ErrorContains(t, err, tc.errText)
		})
	}
}

// TestUnmarshalMessageBlockIDsCountExceedsPayload sends block ID list messages with an oversized count through
// the generic decoder. The MaxCountEmptyRemainder case is a 21-byte frame: the header with checksum followed by
// a 4-byte count only.
func TestUnmarshalMessageBlockIDsCountExceedsPayload(t *testing.T) {
	for _, id := range []PeerMessageID{ContentIDGetBlockIDs, ContentIDBlockIDs} {
		for _, tc := range blockIDsCountCases() {
			t.Run(fmt.Sprintf("ContentID-0x%02x/%s", byte(id), tc.name), func(t *testing.T) {
				_, err := UnmarshalMessage(frameWithPayload(t, id, tc.payload))
				assert.ErrorContains(t, err, tc.errText)
			})
		}
	}
}

// TestParseMessageWrappedLengthNoPanic feeds ParseMessage a header whose total length Length+msgLenSize wraps
// around in uint32 arithmetic. Header.Validate accepts the header, the total length check must reject it.
func TestParseMessageWrappedLengthNoPanic(t *testing.T) {
	const payloadLength = 0xFFFFFFF0
	data := make([]byte, headerSizeWithPayload)
	// Header.Validate expects headerSizeWithPayload+payloadLength-msgLenSize = 0xFFFFFFFD, adding msgLenSize to it
	// wraps to 1 in uint32.
	binary.BigEndian.PutUint32(data[0:4], 0xFFFFFFFD)
	binary.BigEndian.PutUint32(data[4:8], headerMagic)
	data[HeaderContentIDPosition] = byte(ContentIDGetBlock)
	binary.BigEndian.PutUint32(data[9:headerSizeWithoutPayload], payloadLength)
	var (
		m   GetBlockMessage
		err error
	)
	require.NotPanics(t, func() { err = m.UnmarshalBinary(data) })
	assert.ErrorContains(t, err, "expected data at least 4294967297, found 17")
}

// wrappedLengthHeader returns a 17-byte header (with checksum, without payload) declaring the given payload length
// and a message length computed in uint32 arithmetic, as a wrapping validator would expect it.
func wrappedLengthHeader(id PeerMessageID, payloadLength uint32) []byte {
	data := make([]byte, headerSizeWithPayload)
	binary.BigEndian.PutUint32(data[0:4], headerSizeWithPayload+payloadLength-msgLenSize)
	binary.BigEndian.PutUint32(data[4:8], headerMagic)
	data[HeaderContentIDPosition] = byte(id)
	binary.BigEndian.PutUint32(data[9:headerSizeWithoutPayload], payloadLength)
	return data
}

func TestHeaderValidateWrappedLength(t *testing.T) {
	for _, tc := range []struct {
		payloadLength uint32
		ok            bool
	}{
		{payloadLength: 1, ok: true},
		{payloadLength: math.MaxUint32 - headerSizeWithPayload + msgLenSize, ok: true},      // Length == math.MaxUint32.
		{payloadLength: math.MaxUint32 - headerSizeWithPayload + msgLenSize + 1, ok: false}, // Length wraps to 0.
		{payloadLength: math.MaxUint32, ok: false},                                          // Length wraps to 12.
	} {
		t.Run(fmt.Sprintf("%#x", tc.payloadLength), func(t *testing.T) {
			var h Header
			require.NoError(t, h.UnmarshalBinary(wrappedLengthHeader(ContentIDBlock, tc.payloadLength)))
			err := h.Validate(ContentIDBlock)
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, "incorrect message length in header")
			}
		})
	}
}

// TestReadMessageFromWrappedLength checks that the stream decoding path used by pkg/networking rejects a header whose
// message length matches the wrapped uint32 sum of header and payload lengths.
func TestReadMessageFromWrappedLength(t *testing.T) {
	for _, payloadLength := range []uint32{math.MaxUint32 - headerSizeWithPayload + msgLenSize + 1, math.MaxUint32} {
		t.Run(fmt.Sprintf("%#x", payloadLength), func(t *testing.T) {
			_, _, err := ReadMessageFrom(bytes.NewReader(wrappedLengthHeader(ContentIDBlock, payloadLength)))
			assert.ErrorContains(t, err, "message header is not valid: invalid header: incorrect message length")
		})
	}
}

// TestPayloadDecodersWrappedLengthNoPanic feeds 17-byte frames (header with checksum, no payload) whose declared
// payload length makes headerSizeWithPayload+payloadLength wrap around in uint32 arithmetic.
func TestPayloadDecodersWrappedLengthNoPanic(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   PeerMessageID
		msg  func() Message
	}{
		{"PeersMessage", ContentIDPeers, func() Message { return &PeersMessage{} }},
		{"GetSignaturesMessage", ContentIDGetSignatures, func() Message { return &GetSignaturesMessage{} }},
		{"SignaturesMessage", ContentIDSignatures, func() Message { return &SignaturesMessage{} }},
		{"ScoreMessage", ContentIDScore, func() Message { return &ScoreMessage{} }},
		{"TransactionMessage", ContentIDTransaction, func() Message { return &TransactionMessage{} }},
	} {
		for _, payloadLength := range []uint32{1, 0xFFFFFFEF, 0xFFFFFFF0, math.MaxUint32} {
			t.Run(fmt.Sprintf("%s/%#x", tc.name, payloadLength), func(t *testing.T) {
				data := make([]byte, headerSizeWithPayload)
				binary.BigEndian.PutUint32(data[0:4], headerSizeWithPayload-msgLenSize+payloadLength)
				binary.BigEndian.PutUint32(data[4:8], headerMagic)
				data[HeaderContentIDPosition] = byte(tc.id)
				binary.BigEndian.PutUint32(data[9:headerSizeWithoutPayload], payloadLength)
				var err error
				require.NotPanics(t, func() { err = tc.msg().UnmarshalBinary(data) })
				assert.ErrorContains(t, err, "message frame is too short")
			})
		}
	}
}

// TestBlockDecodersDeclaredLengthExceedsFrame feeds 17-byte frames (header with checksum, no payload) whose declared
// payload length is larger than the frame, including values that wrap headerSizeWithPayload+payloadLength in uint32.
// The decoders must return an error before allocating or slicing the payload.
func TestBlockDecodersDeclaredLengthExceedsFrame(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   PeerMessageID
		msg  func() Message
	}{
		{"BlockMessage", ContentIDBlock, func() Message { return &BlockMessage{} }},
		{"EndorseBlockMessage", ContentIDEndorseBlock, func() Message { return &EndorseBlockMessage{} }},
		{"PBBlockMessage", ContentIDPBBlock, func() Message { return &PBBlockMessage{} }},
		{"PBTransactionMessage", ContentIDPBTransaction, func() Message { return &PBTransactionMessage{} }},
		{"BlockSnapshotMessage", ContentIDBlockSnapshot, func() Message { return &BlockSnapshotMessage{} }},
		{"MicroBlockSnapshotMessage", ContentIDMicroBlockSnapshot,
			func() Message { return &MicroBlockSnapshotMessage{} }},
	} {
		for _, payloadLength := range []uint32{1, 0xFFFFFFEF, math.MaxUint32} {
			t.Run(fmt.Sprintf("%s/%#x", tc.name, payloadLength), func(t *testing.T) {
				data := make([]byte, headerSizeWithPayload)
				binary.BigEndian.PutUint32(data[0:4], headerSizeWithPayload-msgLenSize+payloadLength)
				binary.BigEndian.PutUint32(data[4:8], headerMagic)
				data[HeaderContentIDPosition] = byte(tc.id)
				binary.BigEndian.PutUint32(data[9:headerSizeWithoutPayload], payloadLength)
				var err error
				require.NotPanics(t, func() { err = tc.msg().UnmarshalBinary(data) })
				assert.ErrorContains(t, err, "message frame is too short")
			})
		}
	}
}

func TestMicroBlockMessageTooSmallPayload(t *testing.T) {
	body := bytes.Repeat([]byte{0x5a}, crypto.SignatureSize*2)
	frame := frameWithPayload(t, ContentIDMicroblock, body)
	for name, data := range map[string][]byte{
		"ExactFrame":   frame,
		"TrailingData": append(bytes.Clone(frame), 0xde, 0xad, 0xbe, 0xef),
	} {
		t.Run(name, func(t *testing.T) {
			var m MicroBlockMessage
			assert.EqualError(t, m.UnmarshalBinary(data), "invalid micro block size")
		})
	}
}

func TestVersion_Cmp(t *testing.T) {
	require.Equal(t, 0, NewVersion(1, 2, 1).Cmp(NewVersion(1, 2, 1)))
	require.Equal(t, 1, NewVersion(2, 2, 1).Cmp(NewVersion(1, 2, 1)))
	require.Equal(t, -1, NewVersion(1, 2, 0).Cmp(NewVersion(1, 2, 1)))
}

func TestVersion_CmpMinor(t *testing.T) {
	// Check equals.
	require.Equal(t, 0, NewVersion(1, 2, 0).CmpMinor(NewVersion(1, 2, 0)))
	// Check patch version has no effect.
	require.Equal(t, 0, NewVersion(1, 2, 0).CmpMinor(NewVersion(1, 2, 3)))
	// Check diff only 1 version
	require.Equal(t, 1, NewVersion(1, 2, 0).CmpMinor(NewVersion(1, 1, 0)))
	// Check totally different.
	require.Equal(t, 2, NewVersion(1, 3, 0).CmpMinor(NewVersion(1, 1, 0)))
	// Check major.
	require.Equal(t, 2, NewVersion(0, 1, 0).CmpMinor(NewVersion(1, 1, 0)))
}

func TestGetBlockMessage_MarshalBinary(t *testing.T) {
	t.Run("parse signature from huge byte array", func(t *testing.T) {
		b := GetBlockMessage{
			BlockID: NewBlockIDFromSignature(crypto.MustSignatureFromBase58("2Br31FjkXETUiFanHyeN2GzinXvmN1vkVwRDkjzSHrcbFhU4aYwyvrXxkGkkprQ5h1UuaFeVQC1jexdsYbrqTtS9")),
		}

		rs, err := b.MarshalBinary()
		require.NoError(t, err)

		//
		buf := make([]byte, 1000)
		copy(buf, rs)

		b2 := GetBlockMessage{}
		err = b2.UnmarshalBinary(buf)
		require.NoError(t, err)

		require.Equal(t, b, b2)
	})
	t.Run("parse block id from huge byte array", func(t *testing.T) {
		b := GetBlockMessage{
			BlockID: NewBlockIDFromDigest(crypto.MustDigestFromBase58("3Janbh2r7ZQjiUM3sWVswVGHWyQB2TPxm348QvuX5v6c")),
		}

		rs, err := b.MarshalBinary()
		require.NoError(t, err)

		b2 := GetBlockMessage{}

		buf := make([]byte, 1000)
		copy(buf, rs)

		err = b2.UnmarshalBinary(buf)
		require.NoError(t, err)

		require.Equal(t, b, b2)
	})
}

func withBytes(t *testing.T, b encoding.BinaryMarshaler, f func(bts []byte)) {
	bts, err := b.MarshalBinary()
	require.NoError(t, err)
	f(bts)
}

// check that there is no panic, if payload is less than declared
func TestParsePacked(t *testing.T) {
	b := GetBlockMessage{
		BlockID: NewBlockIDFromDigest(crypto.MustDigestFromBase58("3Janbh2r7ZQjiUM3sWVswVGHWyQB2TPxm348QvuX5v6c")),
	}
	withBytes(t, &b, func(bts []byte) {
		bts = bts[:18:18]
		b2 := GetBlockMessage{}
		err := b2.UnmarshalBinary(bts)
		require.EqualError(t, err, "GetBlockMessage: expected data at least 49, found 18")
	})
}

func TestPeersMessage_Marshalling(t *testing.T) {
	t.Run("Test overflow", func(t *testing.T) {
		p := PeersMessage{}
		for i := range uint16(1100) {
			p.Peers = append(p.Peers, PeerInfo{
				Addr: net.ParseIP("127.0.0.1"),
				Port: i,
			})
		}

		buf := &bytes.Buffer{}
		_, _ = p.WriteTo(buf)

		p2 := PeersMessage{}
		require.NoError(t, p2.UnmarshalBinary(buf.Bytes()))
	})
}

func TestChecksumReader(t *testing.T) {
	for i, tst := range []struct {
		data     []byte
		checksum [4]byte
	}{
		{[]byte{}, [4]byte{0xe, 0x57, 0x51, 0xc0}},
		{[]byte{0x00}, [4]byte{0x3, 0x17, 0xa, 0x2e}},
		{[]byte{0x00, 0x00, 0x00, 0x00}, [4]byte{0x11, 0xda, 0x6d, 0x1f}},
		{[]byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08}, [4]byte{0xea, 0x2d, 0x4b, 0xc2}},
		{[]byte("Test message"), [4]byte{0xb, 0x97, 0xbc, 0xad}},
	} {
		t.Run(fmt.Sprintf("case_%d", i), func(t *testing.T) {
			r, err := NewChecksumReader(bytes.NewReader(tst.data))
			require.NoError(t, err)
			bts, err := io.ReadAll(r)
			require.NoError(t, err)
			assert.Equal(t, tst.data, bts)

			d, err := crypto.FastHash(tst.data)
			require.NoError(t, err)
			assert.Equal(t, tst.checksum[:], d[:4])

			assert.Equal(t, tst.checksum, r.Checksum())
		})
	}
}

func TestTCPAddr_Empty(t *testing.T) {
	tcs := []struct {
		addr  TCPAddr
		empty bool
	}{
		{NewTCPAddrFromString("0.0.0.0:6868"), true},
		{NewTCPAddrFromString("0.0.0.0:0"), true},
		{NewTCPAddrFromString("127.0.0.1:6868"), false},
		{NewTCPAddrFromString("127.0.0.1"), true}, // no port, returns empty
		{NewTCPAddrFromString("fooo"), true},      // invalid address, returns empty
		{NewTCPAddrFromString(":6868"), true},     // no host is specified, returns empty
	}
	for i, tc := range tcs {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			assert.Equal(t, tc.empty, tc.addr.Empty())
		})
	}
}

func TestTCPAddr_EmptyNoPort(t *testing.T) {
	tcs := []struct {
		addr  TCPAddr
		empty bool
	}{
		{NewTCPAddrFromString(":6868"), false}, // no host is specified, host by default is 0.0.0.0
		{NewTCPAddrFromString("0.0.0.0:6868"), false},
		{NewTCPAddrFromString("127.0.0.1:6868"), false},
		{NewTCPAddrFromString("0.0.0.0:0"), true},
		{NewTCPAddrFromString("127.0.0.1"), true}, // no port, returns empty
		{NewTCPAddrFromString("fooo"), true},      // invalid address, returns empty

	}
	for i, tc := range tcs {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			assert.Equal(t, tc.empty, tc.addr.EmptyNoPort())
		})
	}
}

func Test_transformToStandardSig(t *testing.T) {
	//nolint:lll
	const (
		// 7YVPfMYcuKqfZJXH9kJdvMQWzeLkvurkqz2PQupW2UEc
		expectedHex1 = "0xa307e2c51d8e14c5243401956f8dfaa7deefd9a54fa2ab351820a01d4f1ac8d34cd7dd57c5f8440a8b14d80b32c1b12cb06111f9a72ee0ea739e36b3ec4dc1b31b"
		toTransform1 = "0x0000000000000000000000000000000000000000000000000000000000000000a307e2c51d8e14c5243401956f8dfaa7deefd9a54fa2ab351820a01d4f1ac8d300000000000000000000000000000000000000000000000000000000000000004cd7dd57c5f8440a8b14d80b32c1b12cb06111f9a72ee0ea739e36b3ec4dc1b31b"
		// Whu126znDdAm4bSrGdd6JdKaGUk62Rvt7kLLG1ZA6Kh — left padding has not only zeroes as above
		expectedHex2 = "0xa307e2c51d8e14c5243401956f8dfaa7deefd9a54fa2ab351820a01d4f1ac8d34cd7dd57c5f8440a8b14d80b32c1b12b6b0feee05677812633709540bc8402f41b"
		toTransform2 = "0x0000000000000000000000000000000000000000000000000000000000000000a307e2c51d8e14c5243401956f8dfaa7deefd9a54fa2ab351820a01d4f1ac8d300000000000000000000000000000000000000000000000000000000000000014cd7dd57c5f8440a8b14d80b32c1b12b6b0feee05677812633709540bc8402f41b"
	)
	t.Run("1", func(t *testing.T) {
		data, err := DecodeFromHexString(toTransform1)
		require.NoError(t, err)
		transformed := transformToStandardSig(data)
		require.Equal(t, expectedHex1, EncodeToHexString(transformed))
	})
	t.Run("2", func(t *testing.T) {
		data, err := DecodeFromHexString(toTransform2)
		require.NoError(t, err)
		transformed := transformToStandardSig(data)
		require.Equal(t, expectedHex2, EncodeToHexString(transformed))
	})
}

// acceptedContentIDs returns every content ID for which CreateMessageByContentID returns a message.
func acceptedContentIDs(t *testing.T) []PeerMessageID {
	t.Helper()
	var ids []PeerMessageID
	for i := range math.MaxUint8 + 1 {
		id := PeerMessageID(i)
		if _, err := CreateMessageByContentID(id); err == nil {
			ids = append(ids, id)
		}
	}
	require.NotEmpty(t, ids)
	return ids
}

// zeroPayloadFrame builds a 13-byte frame with zero payload length and no checksum:
// 00 00 00 09 12 34 56 78 <id> 00 00 00 00.
func zeroPayloadFrame(t *testing.T, id PeerMessageID) []byte {
	t.Helper()
	h, err := NewHeader(id, nil)
	require.NoError(t, err)
	frame, err := h.MarshalBinary()
	require.NoError(t, err)
	require.Len(t, frame, int(headerSizeWithoutPayload))
	return frame
}

// frameWithPayload builds a valid frame (17-byte header with correct checksum followed by the payload).
func frameWithPayload(t *testing.T, id PeerMessageID, payload []byte) []byte {
	t.Helper()
	h, err := NewHeader(id, payload)
	require.NoError(t, err)
	frame, err := h.MarshalBinary()
	require.NoError(t, err)
	require.Len(t, frame, int(headerSizeWithPayload))
	return append(frame, payload...)
}

// withSpareCapacity copies data into a slice that has extra capacity filled with non-zero junk,
// so that slicing beyond len(data) does not panic by itself but reads garbage.
func withSpareCapacity(data []byte, spare int) []byte {
	buf := bytes.Repeat([]byte{0xAB}, len(data)+spare)
	copy(buf, data)
	return buf[:len(data)]
}

// payloadRequiredContentIDs are the content IDs whose decoders take the payload through payloadOf
// and therefore must reject a 13-byte frame without the payload checksum.
var payloadRequiredContentIDs = map[PeerMessageID]struct{}{
	ContentIDPeers:              {},
	ContentIDGetSignatures:      {},
	ContentIDSignatures:         {},
	ContentIDScore:              {},
	ContentIDTransaction:        {},
	ContentIDMicroblock:         {},
	ContentIDMicroblockRequest:  {},
	ContentIDInvMicroblock:      {},
	ContentIDGetBlockIDs:        {},
	ContentIDBlockIDs:           {},
	ContentIDBlockSnapshot:      {},
	ContentIDMicroBlockSnapshot: {},
	ContentIDBlock:              {},
	ContentIDEndorseBlock:       {},
	ContentIDPBBlock:            {},
	ContentIDPBTransaction:      {},
}

func TestUnmarshalMessageShortFrameNoPanic(t *testing.T) {
	for _, id := range acceptedContentIDs(t) {
		t.Run(fmt.Sprintf("ID=%d", id), func(t *testing.T) {
			frame := zeroPayloadFrame(t, id)
			_, payloadRequired := payloadRequiredContentIDs[id]
			unmarshal := func(t *testing.T, data []byte) {
				var err error
				require.NotPanics(t, func() { _, err = UnmarshalMessage(data) })
				if payloadRequired {
					require.Error(t, err, "13-byte frame must be rejected")
				}
			}
			t.Run("ZeroPayloadExactCapacity", func(t *testing.T) {
				data := frame[:len(frame):len(frame)]
				require.Equal(t, len(data), cap(data))
				unmarshal(t, data)
			})
			t.Run("ZeroPayloadSpareCapacity", func(t *testing.T) {
				data := make([]byte, len(frame), 64)
				copy(data, frame)
				unmarshal(t, data)
				unmarshal(t, withSpareCapacity(frame, 64))
			})
			t.Run("DeclaredPayloadLongerThanData", func(t *testing.T) {
				// Large enough to pass every decoder's own payload size check (e.g. the 129-byte micro block minimum),
				// so that a truncated frame is rejected by the frame length check and not by later content validation.
				const declared = 200
				// The payload starts with a big-endian count of 65536: more items than any truncated frame can hold,
				// yet small enough that count-prefixed decoders do not allocate gigabytes before failing.
				filler := append([]byte{0x00, 0x01, 0x00, 0x00}, bytes.Repeat([]byte{0x01}, declared-4)...)
				full := frameWithPayload(t, id, filler)
				for _, n := range []int{int(headerSizeWithPayload), int(headerSizeWithPayload) + 1,
					int(headerSizeWithPayload) + declared/2, len(full) - 1} {
					for _, data := range [][]byte{full[:n:n], withSpareCapacity(full[:n], 2*declared)} {
						var err error
						require.NotPanics(t, func() { _, err = UnmarshalMessage(data) }, "truncated to %d bytes", n)
						// Spare capacity must not be read as payload: a truncated frame is always an error.
						require.Error(t, err, "truncated to %d bytes, cap %d", n, cap(data))
						if payloadRequired {
							assert.ErrorContains(t, err, "message frame is too short", "truncated to %d bytes", n)
						}
					}
				}
			})
		})
	}
}

func TestReadMessageFromShortFrameNoPanic(t *testing.T) {
	for _, id := range acceptedContentIDs(t) {
		t.Run(fmt.Sprintf("ID=%d", id), func(t *testing.T) {
			frames := map[string][]byte{
				"ZeroPayload":     zeroPayloadFrame(t, id),
				"OneBytePayload":  frameWithPayload(t, id, []byte{0x01}),
				"FourBytePayload": frameWithPayload(t, id, []byte{0x00, 0x00, 0x00, 0x01}),
			}
			for name, frame := range frames {
				t.Run(name, func(t *testing.T) {
					require.NotPanics(t, func() { _, _, _ = ReadMessageFrom(bytes.NewReader(frame)) })
				})
			}
		})
	}
}

func TestPayloadOf(t *testing.T) {
	makeData := func(n int) []byte {
		data := make([]byte, n)
		for i := range data {
			data[i] = byte(i)
		}
		return data
	}
	for _, tc := range []struct {
		name       string
		dataLen    int
		payloadLen uint32
		ok         bool
	}{
		{name: "13BytesZeroPayload", dataLen: 13, payloadLen: 0, ok: false},
		{name: "13BytesWithPayload", dataLen: 13, payloadLen: 4, ok: false},
		{name: "17BytesZeroPayload", dataLen: 17, payloadLen: 0, ok: true},
		{name: "ExactFit", dataLen: 17 + 10, payloadLen: 10, ok: true},
		{name: "ExtraTrailingBytes", dataLen: 17 + 12, payloadLen: 10, ok: true},
		{name: "OneByteShort", dataLen: 17 + 9, payloadLen: 10, ok: false},
		{name: "MaxPayloadLength", dataLen: 17 + 10, payloadLen: math.MaxUint32, ok: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := makeData(tc.dataLen)
			h := Header{payloadLength: tc.payloadLen}
			var (
				payload []byte
				err     error
			)
			require.NotPanics(t, func() { payload, err = payloadOf(data, h) })
			if !tc.ok {
				require.Error(t, err)
				assert.Nil(t, payload)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, data[headerSizeWithPayload:headerSizeWithPayload+tc.payloadLen], payload)
			assert.Len(t, payload, int(tc.payloadLen))
			assert.Equal(t, len(payload), cap(payload), "payload capacity must not extend past the frame")
		})
	}
	t.Run("SpareCapacityNotReadAsPayload", func(t *testing.T) {
		data := make([]byte, 17+5, 64)
		_, err := payloadOf(data, Header{payloadLength: 10})
		require.Error(t, err)
	})
}
