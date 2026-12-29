# node - Waves node implemented in Go

## Usage

```
usage: node [flags]
  -log-level          Logging level. Supported levels: DEBUG, INFO, WARN, ERROR, FATAL. Default logging level INFO.
  -state-path         Path to node's state directory
  -blockchain-type    Blockchain type: mainnet/testnet/stagenet
  -cfg-path           Path to configuration JSON file, only for custom blockchain
  -peers              Addresses of peers to connect to
  -declared-address   Address to listen on
  -api-address        Address for REST API
  -grpc-address       Address for gRPC API
  -enable-grpc-api    Enables or disables gRPC API
  -build-extended-api Builds extended API. Note that state must be reimported in case it wasn't imported with similar flag set
  -serve-extended-api Serves extended API requests since the very beginning. The default behavior is to import until first block close to current time, and start serving at this point
  -seed               Seed for miner
  -vote               Comma-separated IDs of features the miner votes for, for example "25,26". The node doesn't start with a vote for an unknown or not implemented feature
  -binds-address      Bind address for incoming connections. If empty, will be same as declared address
```
Parameter `-state-path` has no default value, so you have to provide the path to node state directory.

By default, most parameters have values for MainNet. 

To start a node on MainNet execute the following command.

```bash
./node -state-path [path to node state directory]
``` 

To start a TestNet node use the command below.

```bash
./node -state-path [path to node state directory] -peers 52.51.92.182:6863,52.231.205.53:6863,52.30.47.67:6863,52.28.66.217:6863 -blockchain-type testnet
``` 

## Custom blockchain settings

To run a node on a custom blockchain pass the path to a JSON file with its settings in the parameter `-cfg-path`.

The optional setting `hearth_registry_address` is the address of the account that records the work of generators for Work Boost, a part of feature 27 "Proven Inference".
The account keeps the work in integer data entries `work:<period start height>:<generator address>` and `work:total:<period start height>`.
When the feature is active, the generating balance is increased by `balance * 2 * work / total work`, where the work is taken from the previous generation period.
Without the address Work Boost has no effect.
The built-in settings of TestNet and StageNet set the address, the built-in settings of MainNet do not.
The address must belong to the same network, otherwise the settings are not loaded. All nodes of the network, including Scala nodes, must use the same address.

Features 28 "Ride V10" and 29 "Work Boost" no longer exist, they are parts of feature 27 "Proven Inference". Remove them from `preactivated_features` of custom settings and from the `-vote` parameter: the node stops when it creates the state with an unknown pre-activated feature and doesn't start with a vote for one.

Feature 27 also activates feature 25 "Deterministic Finality" with Ride V9, if feature 25 is not active yet or is scheduled for a later height.
A custom blockchain that activates feature 25 or 27 must set `generation_period`, the length of a generation period in blocks, to a value greater than 0, and `max_endorsements`, the maximum number of block endorsements.

Feature 27 resets the block reward to 30 WAVES at its activation, or at the first rewarded block if feature 14 "Block Reward" is activated later. So `initial_block_reward` is not used if feature 27 is pre-activated. The reward stays votable.
At 30 WAVES or more `dao_address` gets 20 WAVES, `xtn_buyback_address` gets 2 WAVES and the miner gets the rest. Below 30 WAVES the miner keeps up to 8 WAVES, 10/11 of the remainder goes to `dao_address` and 1/11 to `xtn_buyback_address`.
The share of an address that is not set, or of `xtn_buyback_address` after the buy-back ceases, goes to the miner.
These rules don't require features 19, 20 and 26, and the reward boost of feature 23 stops when feature 27 is activated. The minimal XTN buy-back period of feature 21 is counted from the earlier activation of features 19 and 27.

Feature 27 lowers the number of votes that approves a feature. From its activation the threshold is two thirds of the voting window, rounded down, but at least 1 and not more than the configured threshold.
The window is `features_voting_period` and the configured threshold is `votes_for_feature_activation`, both are doubled after `double_features_periods_after_height`. On MainNet the threshold becomes 6666 votes of 10000 blocks instead of 8000.

## Running node on Linux

The easiest way to run node on Linux is to install it from DEB package. 
Download relevant DEB package from the [Releases](https://github.com/wavesplatform/gowaves/releases) page and install it with one of the following commands.

```bash
sudo dpkg -i gowaves-mainnet-v0.10.0.deb

sudo dpkg -i gowaves-testnet-v0.10.0.deb
 
sudo dpkg -i gowaves-stagenet-v0.10.0.deb
```

Corresponding `systemd` will be created. 
To start and stop, for example, the MainNet service use:

```bash
sudo systemctl start gowaves-mainnet.service

sudo systemctl stop gowaves-mainnet.service
```

To check the logs use `journalctl` utility.

```bash
sudo journalctl -u gowaves-mainnet.service -f
```

## Building DEB packages

To build DEB packages execute the command:

```bash
make release-node
```

The DEB files are placed in the `build/dist` folder.
For example, DEB package for MainNet will be named `gowaves-mainnet-0.10.0.deb`.
