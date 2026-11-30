// Package gentest contains test structs for the generated CBOR encoders and decoders. The generated code in
// cbor_gen.go is the golden output of the generator, it is checked against the generator output by the cborgen
// tests and against fxamacker/cbor by the tests of this package.
package gentest

import (
	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/ast"
)

//go:generate go run ../../.. -types allRequired,allOmitEmpty,mixed,wideKeys,single

const tailSize = 12

type status byte

type amount uint64

type delta int32

type digest [3]byte

// allRequired has a field of every supported kind without omitempty.
type allRequired struct {
	U8      uint8              `cbor:"0,keyasint"`
	U16     uint16             `cbor:"1,keyasint"`
	U32     uint32             `cbor:"2,keyasint"`
	U64     uint64             `cbor:"3,keyasint"`
	I8      int8               `cbor:"4,keyasint"`
	I16     int16              `cbor:"5,keyasint"`
	I32     int32              `cbor:"6,keyasint"`
	I64     int64              `cbor:"7,keyasint"`
	Flag    bool               `cbor:"8,keyasint"`
	Status  status             `cbor:"9,keyasint"`
	Amount  amount             `cbor:"10,keyasint"`
	Delta   delta              `cbor:"11,keyasint"`
	Height  proto.Height       `cbor:"12,keyasint"`
	Version ast.LibraryVersion `cbor:"13,keyasint"`
	PK      crypto.PublicKey   `cbor:"14,keyasint"`
	Addr    proto.WavesAddress `cbor:"15,keyasint"`
	Tail    [tailSize]byte     `cbor:"16,keyasint"`
	Small   digest             `cbor:"17,keyasint"`
	Skipped uint64             `cbor:"-"`
}

// allOmitEmpty has a field of every supported kind with omitempty. The fixed-size arrays are never empty, so
// they are always written.
type allOmitEmpty struct {
	U8      uint8              `cbor:"0,keyasint,omitempty"`
	U16     uint16             `cbor:"1,keyasint,omitempty"`
	U32     uint32             `cbor:"2,keyasint,omitempty"`
	U64     uint64             `cbor:"3,keyasint,omitempty"`
	I8      int8               `cbor:"4,keyasint,omitempty"`
	I16     int16              `cbor:"5,keyasint,omitempty"`
	I32     int32              `cbor:"6,keyasint,omitempty"`
	I64     int64              `cbor:"7,keyasint,omitempty"`
	Flag    bool               `cbor:"8,keyasint,omitempty"`
	Status  status             `cbor:"9,keyasint,omitempty"`
	Height  proto.Height       `cbor:"10,keyasint,omitempty"`
	Version ast.LibraryVersion `cbor:"11,keyasint,omitempty"`
	PK      crypto.PublicKey   `cbor:"12,keyasint,omitempty"`
	ID      *crypto.Digest     `cbor:"13,keyasint,omitempty"`
	Small   *digest            `cbor:"14,keyasint,omitempty"`
}

// mixed resembles the leasing record: mandatory and omittable fields interleaved, with gaps in the keys.
type mixed struct {
	SenderPK     crypto.PublicKey   `cbor:"0,keyasint"`
	Recipient    proto.WavesAddress `cbor:"1,keyasint"`
	Amount       uint64             `cbor:"2,keyasint"`
	OriginHeight uint64             `cbor:"3,keyasint,omitempty"`
	Status       status             `cbor:"4,keyasint"`
	OriginID     *crypto.Digest     `cbor:"5,keyasint,omitempty"`
	CancelHeight uint64             `cbor:"7,keyasint,omitempty"`
	CancelID     *crypto.Digest     `cbor:"8,keyasint,omitempty"`
}

// wideKeys has keys that need a two-byte head.
type wideKeys struct {
	A uint64 `cbor:"23,keyasint"`
	B bool   `cbor:"24,keyasint,omitempty"`
	C int64  `cbor:"200,keyasint"`
	D digest `cbor:"254,keyasint"`
}

// single resembles the asset balance record.
type single struct {
	Balance uint64 `cbor:"0,keyasint"`
}
