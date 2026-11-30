// Package records contains test structs for the generator loader.
package records

import "github.com/wavesplatform/gowaves/pkg/crypto"

type status byte

type record struct {
	Amount  uint64           `cbor:"0,keyasint"`
	Delta   int64            `cbor:"1,keyasint,omitempty"`
	Status  status           `cbor:"2,keyasint"`
	Key     crypto.PublicKey `cbor:"3,keyasint,omitempty"`
	ID      *crypto.Digest   `cbor:"5,keyasint,omitempty"`
	Flag    bool             `cbor:"6,keyasint,omitempty"`
	Ignored uint32           `cbor:"-"`
	hidden  uint32
}

type badRecord struct {
	A uint64 `cbor:"1,keyasint"`
	B uint64 `cbor:"0,keyasint"`
}

type alias = record

const notAType = 1
