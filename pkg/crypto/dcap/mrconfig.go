package dcap

import (
	"errors"
	"fmt"
)

const (
	dstackMrConfigFields  = 7
	dstackMrConfigVersion = 3
	dstackComposeHashSize = 32
)

// ParseDstackMrConfig reads a dstack MR config document as Scala DstackMrConfig.parse does and returns its compose
// hash and key provider ID. The document is an object of exactly seven members: version 3, the strings app_id,
// instance_id and key_provider, an empty init_script_hashes array, a 32-byte hex compose_hash and a non-empty hex
// key_provider_id.
func ParseDstackMrConfig(doc []byte) ([]byte, []byte, error) {
	v, err := parseJSON(doc)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid dstack MR config JSON: %w", err)
	}
	if !v.isObject() || v.size() != dstackMrConfigFields {
		return nil, nil, errors.New("expected a dstack MR config object with seven fields")
	}
	version, err := jsonInteger(v.get("version"), "version")
	if err != nil {
		return nil, nil, err
	}
	if version != dstackMrConfigVersion {
		return nil, nil, errors.New("unsupported dstack MR config version")
	}
	for _, name := range []string{"app_id", "instance_id", "key_provider"} {
		if _, tErr := jsonText(v.get(name), name); tErr != nil {
			return nil, nil, tErr
		}
	}
	if scripts := v.get("init_script_hashes"); !scripts.isArray() || scripts.size() != 0 {
		return nil, nil, errors.New("expected empty dstack init_script_hashes")
	}
	compose, err := jsonHex(v.get("compose_hash"), "compose_hash")
	if err != nil {
		return nil, nil, err
	}
	if len(compose) != dstackComposeHashSize {
		return nil, nil, errors.New("invalid dstack compose hash")
	}
	kms, err := jsonHex(v.get("key_provider_id"), "key_provider_id")
	if err != nil {
		return nil, nil, err
	}
	if len(kms) == 0 {
		return nil, nil, errors.New("invalid dstack key provider ID")
	}
	return compose, kms, nil
}
