# Utility `commit`

The `commit` utility creates `CommitToGeneration` transaction with signed proof of possession (PoP) and
writes it's JSON to stdout.

## Command Line Options

```
  -height uint
        Height of generation period start
  -private-key string
        Waves private key in Base58 encoding
  -fee uint
        Transaction fee in wavelets (default: 0.1 Waves)
  -timestamp string
        Transaction timestamp. Accepts:
          (empty)       current time in UNIX milliseconds
          HH            today at the given hour, e.g. "14"
          HH:MM         today at the given hour and minute, e.g. "14:30"
          HH:MM:SS      today at the given time, e.g. "14:30:45"
          +<duration>   current time shifted forward, e.g. "+1h", "+30m"
          -<duration>   current time shifted backward, e.g. "-30m"
  -bind-pop-to-sender
        Bind the proof of possession to the sender's public key (default: false)
```

## Proof of possession forms

The proof of possession is a BLS signature of the message:

- `blsPublicKey || generationPeriodStart (4 bytes, big endian)` before the Finality Improvements rules;
- `blsPublicKey || generationPeriodStart (4 bytes, big endian) || senderPublicKey (32 bytes)` after.

The rules are switched on by feature 27 (Proven Inference). The node checks the
proof in the form required at the height of the block that contains the transaction, so a proof of the wrong form
makes the transaction invalid.

The utility does not connect to a node and cannot know which features are active, so the form is chosen with the
`-bind-pop-to-sender` flag. Set it if feature 27 is active at the height of the next block. You can
check this with the gRPC method `BlockchainApi.GetActivationStatus` of a Go node, or the REST endpoint
`/activation/status` of a Scala node. Without the flag the old, unbound form is produced. A transaction created
right before the activation height should be submitted before the activation, or recreated with the flag.

## Example

```bash
./commit -private-key <base58-private-key> -height 1000000
```

After feature 27 is activated:

```bash
./commit -private-key <base58-private-key> -height 1000000 -bind-pop-to-sender
```

The transaction JSON is written to stdout and can be piped to `convert` utility for signing and
later to the node broadcast endpoint:

```bash
./commit -private-key <base58-private-key> -height <height> | \
  ./convert -private-key <base58-private-key> -to-json | \
  curl -X POST -H 'Content-Type: application/json' --data-binary @- \
  https://<node-host>/transactions/broadcast
```

Add `-bind-pop-to-sender` to the `commit` command once feature 27 is active.
