package conn

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/valyala/bytebufferpool"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/util/byte_helpers"
)

// check on calling close method spawned goroutines exited
func TestConnectionImpl_Close(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:")
	require.NoError(t, err)

	sendData := []byte{42, 21}

	go func() {
		for {
			conn, err := listener.Accept()
			require.NoError(t, err)
			out := make([]byte, len(sendData))
			_, err = conn.Read(out)
			require.NoError(t, err)
			require.Equal(t, sendData, out)
			_ = conn.Close()
		}
	}()

	c, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	params := wrapParams{
		conn:         c,
		toRemoteCh:   make(chan []byte, 1),
		fromRemoteCh: make(chan *bytebufferpool.ByteBuffer, 1),
		errCh:        make(chan error, 2),
		sendFunc:     sendToRemote,
		receiveFunc:  receiveFromRemote,
		logger:       slog.New(slog.DiscardHandler),
	}

	conn := wrapConnection(context.Background(), params)
	require.NoError(t, err)
	params.toRemoteCh <- sendData
	<-time.After(10 * time.Millisecond)
	require.NoError(t, conn.Close())
	<-time.After(10 * time.Millisecond)
	assert.True(t, conn.sendClosed.Load())
	assert.True(t, conn.receiveClosed.Load())
}

func TestRecvFromRemote_Transaction(t *testing.T) {
	messBytes := byte_helpers.TransferWithSig.MessageBytes
	fromRemoteCh := make(chan *bytebufferpool.ByteBuffer, 2)

	now := time.Now()
	nowFn := func() time.Time { return now }
	filter := func(headerBytes proto.Header) bool { return false }

	rdr := NewMockDeadlineReader(t)
	rdr.EXPECT().Read(mock.Anything).RunAndReturn(bytes.NewReader(messBytes).Read).Maybe()
	setDeadlineCallCount := 0
	rdr.EXPECT().SetReadDeadline(mock.Anything).RunAndReturn(func(tm time.Time) error {
		setDeadlineCallCount++
		if setDeadlineCallCount%2 == 1 {
			assert.Equal(t, now.Add(MaxConnIdleIODuration), tm)
		} else {
			assert.Equal(t, now.Add(maxConnIODurationPerMessage), tm)
		}
		return nil
	}).Maybe()

	err := receiveFromRemote(rdr, fromRemoteCh, filter, "test", nowFn, slog.New(slog.DiscardHandler))
	require.ErrorIs(t, err, io.EOF)
	assert.Equal(t, 3, setDeadlineCallCount)

	bb := <-fromRemoteCh
	assert.Equal(t, messBytes, bb.Bytes())
}

type headerOnlyReader struct {
	*bytes.Reader
}

func (headerOnlyReader) SetReadDeadline(time.Time) error { return nil }

func TestRecvFromRemote_MessageSizeLimit(t *testing.T) {
	const headerLen = 17 // Header with payload: length, magic, content ID, payload length, payload checksum.
	for _, test := range []struct {
		name          string
		payloadLength uint32
		tooLong       bool
	}{
		{name: "wraps to header size", payloadLength: 0xFFFFFFEF, tooLong: true},
		{name: "max uint32", payloadLength: 0xFFFFFFFF, tooLong: true},
		{name: "max message size payload", payloadLength: maxMessageSize, tooLong: true},
		{name: "one byte over boundary", payloadLength: maxMessageSize - headerLen + 1, tooLong: true},
		{name: "exactly at boundary", payloadLength: maxMessageSize - headerLen, tooLong: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			hdr := make([]byte, headerLen)
			binary.BigEndian.PutUint32(hdr[0:4], test.payloadLength+headerLen-4) // Length field, may wrap.
			binary.BigEndian.PutUint32(hdr[4:8], 0x12345678)                     // Magic.
			hdr[8] = byte(proto.ContentIDBlock)
			binary.BigEndian.PutUint32(hdr[9:13], test.payloadLength)
			// Payload checksum bytes [13:17] are left zero, the payload itself is never sent.

			rdr := headerOnlyReader{Reader: bytes.NewReader(hdr)}
			fromRemoteCh := make(chan *bytebufferpool.ByteBuffer, 1)
			skip := func(proto.Header) bool { return false }
			err := receiveFromRemote(rdr, fromRemoteCh, skip, "test", time.Now, slog.New(slog.DiscardHandler))
			require.Error(t, err)
			if test.tooLong {
				assert.ErrorContains(t, err, "received too long message")
			} else {
				assert.NotContains(t, err.Error(), "received too long message")
				assert.ErrorIs(t, err, io.EOF)
			}
		})
	}
}
