---
title: Signer
---

# Signer

Signer uses the SP's private keys to sign the message, the messages to form a transaction and sign the transaction to broadcast it to Moca BlockChain, or the messages exchanged between SPs.

Signer is an abstract interface to handle the signature of SP and on moca chain operator. It holds all private keys of one SP. Considering the SP account's sequence number, it must be a singleton.

```go
type Signer interface {
    Modular
    // SignCreateBucketApproval signs the MsgCreateBucket for asking create bucket approval.
    SignCreateBucketApproval(ctx context.Context, bucket *storagetypes.MsgCreateBucket) ([]byte, error)
    // SignMigrateBucketApproval signs the MsgMigrateBucket for asking migrate bucket approval
    SignMigrateBucketApproval(ctx context.Context, bucket *storagetypes.MsgMigrateBucket) ([]byte, error)
    // SignCreateObjectApproval signs the MsgCreateObject for asking create object approval.
    SignCreateObjectApproval(ctx context.Context, task *storagetypes.MsgCreateObject) ([]byte, error)
    // SignReplicatePieceApproval signs the ApprovalReplicatePieceTask for asking replicate pieces to secondary SPs.
    SignReplicatePieceApproval(ctx context.Context, task task.ApprovalReplicatePieceTask) ([]byte, error)
    // SignReceivePieceTask signs the ReceivePieceTask for replicating pieces data between SPs.
    SignReceivePieceTask(ctx context.Context, task task.ReceivePieceTask) ([]byte, error)
    // SignSecondarySealBls signs the secondary bls for sealing object.
    SignSecondarySealBls(ctx context.Context, objectID uint64, gvgId uint32, hash [][]byte) ([]byte, error)
    // SignRecoveryPieceTask signs the RecoveryPieceTask for recovering piece data
    SignRecoveryPieceTask(ctx context.Context, task task.RecoveryPieceTask) ([]byte, error)
    // SignP2PPingMsg signs the ping msg for p2p node probing.
    SignP2PPingMsg(ctx context.Context, ping *gfspp2p.GfSpPing) ([]byte, error)
    // SignP2PPongMsg signs the pong msg for p2p to response ping msg.
    SignP2PPongMsg(ctx context.Context, pong *gfspp2p.GfSpPong) ([]byte, error)
    // SealObject signs the MsgSealObject and broadcast the tx to moca.
    SealObject(ctx context.Context, object *storagetypes.MsgSealObject) (string, error)
    // RejectUnSealObject signs the MsgRejectSealObject and broadcast the tx to moca.
    RejectUnSealObject(ctx context.Context, object *storagetypes.MsgRejectSealObject) (string, error)
    // DiscontinueBucket signs the MsgDiscontinueBucket and broadcast the tx to moca.
    DiscontinueBucket(ctx context.Context, bucket *storagetypes.MsgDiscontinueBucket) (string, error)
    // CreateGlobalVirtualGroup signs the MsgCreateGlobalVirtualGroup and broadcast the tx to moca.
    CreateGlobalVirtualGroup(ctx context.Context, gvg *virtualgrouptypes.MsgCreateGlobalVirtualGroup) error
    // SignMigratePiece signs the GfSpMigratePieceTask for migrating piece
    SignMigratePiece(ctx context.Context, task *gfsptask.GfSpMigratePieceTask) ([]byte, error)
    // CompleteMigrateBucket signs the MsgCompleteMigrateBucket and broadcast the tx to moca.
    CompleteMigrateBucket(ctx context.Context, migrateBucket *storagetypes.MsgCompleteMigrateBucket) (string, error)
    // SignSecondarySPMigrationBucket signs secondary sp bls for bucket migration
    SignSecondarySPMigrationBucket(ctx context.Context, signDoc *storagetypes.SecondarySpMigrationBucketSignDoc) ([]byte, error)
    // SwapOut signs the MsgSwapOut and broadcast the tx to moca.
    SwapOut(ctx context.Context, swapOut *virtualgrouptypes.MsgSwapOut) (string, error)
    // SignSwapOut signs the MsgSwapOut for asking swap out approval.
    SignSwapOut(ctx context.Context, swapOut *virtualgrouptypes.MsgSwapOut) ([]byte, error)
    // CompleteSwapOut signs the MsgCompleteSwapOut and broadcast the tx to moca.
    CompleteSwapOut(ctx context.Context, completeSwapOut *virtualgrouptypes.MsgCompleteSwapOut) (string, error)
    // SPExit signs the MsgStorageProviderExit and broadcast the tx to moca.
    SPExit(ctx context.Context, spExit *virtualgrouptypes.MsgStorageProviderExit) (string, error)
    // CompleteSPExit signs the MsgCompleteStorageProviderExit and broadcast the tx to moca.
    CompleteSPExit(ctx context.Context, completeSPExit *virtualgrouptypes.MsgCompleteStorageProviderExit) (string, error)
    // UpdateSPPrice signs the MsgUpdateSpStoragePrice and  broadcast the tx to moca.
    UpdateSPPrice(ctx context.Context, price *sptypes.MsgUpdateSpStoragePrice) (string, error)
}
```

Signer interface inherits [Modular interface](./common/lifecycle_modular.md#modular-interface), so Signer module can be managed by lifecycle and resource manager.

In terms of the functions provided by Signer module, there are ten methods. You can rewrite these methods to meet your own requirements.

## Gas of EVM transactions

Every EVM transaction the signer sends carries an estimated gas limit, not a fixed one.
Before signing, the signer asks the node to estimate the exact call
(`eth_estimateGas`) and adds `[Chain] EvmGasMarginPercent` (default 25, at most 100).

- The per-type `[Chain] *GasLimit` settings (`SealGasLimit`, `CreateGlobalVirtualGroupGasLimit`
  and so on) are upper bounds. A transaction whose estimate is above its bound is not sent,
  and the error names both numbers; the margin never raises a limit above its bound. An unset
  bound takes the default, about twice the largest gas measured on a moca v2 network
  (a seal uses 432k to 473k gas).
- A call the node cannot estimate, for example because it would revert, is not signed or
  sent, and the request fails with the node's reason. The fee for a reverted transaction is
  not spent, and no pending transaction is recorded for it.
- The margin is cheap: the fee market charges the larger of the gas used and half the gas
  limit, so a margin up to 100% is not charged.

### Gas price

EVM transactions are sent as EIP-1559 transactions with `[Chain] MaxEvmGasPriceWei` (default
20000000000, which is 20 gwei) as the most they pay for a unit of gas, and without a tip. The
chain charges the base fee of the block, so a higher maximum costs nothing while the base fee
is low.

- A transaction that waits for its block stays valid while the base fee rises, up to the maximum.
- The account needs a balance of at least `MaxEvmGasPriceWei` times the gas limit of the
  transaction, although less is charged: 0.011 MOCA for a seal with a gas limit of 550,000.
- While the base fee is above the maximum the node refuses the transactions. Requests fail,
  transactions that are recorded already stay open and are sent again, and the signer goes on
  when the base fee has fallen. Each refused send logs an error with the fee cap of the transaction
  and raises the counter `request_qps{request_qps="signer_base_fee_above_max"}`. Set an alert on it.
- A raised maximum counts after a restart. Open transactions with the old maximum are then given
  up as `blocked_unknown(dropped)` if the node still refuses them, and later transactions go on.

### Waiting for the block

An account sends its next transaction when the one before it is in a block, except for seals
([below](#seals-in-flight)). The signer asks the node for the receipt every
`[Chain] EvmReceiptPollIntervalMs` milliseconds (default 300, at most 10000), for the first time one
interval after sending. A longer interval means fewer queries and more time between two transactions.

### Seals in flight

The seal account sends the next seal while earlier ones still wait for their block, at the nonces
N, N+1, N+2 and so on. `[Chain] EvmSealsInFlight` (default 8, at most 64) is how many may wait at a
time; 1 sends a seal only after the receipt of the one before.

- Each seal is recorded in the SP DB before it is sent, as a row in state `optimistic`. An object has
  at most one seal in flight.
- One loop per signer asks for the receipts, oldest nonce first, every `EvmReceiptPollIntervalMs`. While
  no block comes that is one query per interval, however many seals wait.
- A seal that reverts in its block has used its nonce: its request gets the error, and the seals behind
  it go on.
- The account stops sending when the node refuses a nonce, when the answer to a send stays unknown, when
  the oldest seal has no receipt for 10 seconds, when a row was resolved by hand, and after a restart or a
  new lease with open rows. The signer then settles every open row from its receipt or from the
  [chain evidence](../signer-evm-disposition.md#automatic-disposition-by-the-signer), or sends the same
  bytes again, in the order of the nonces. When no row is open it reads the account nonce from the chain
  and goes on.
- A rejected seal is sent in the same way. At most half of `EvmSealsInFlight` are rejected seals, so that seals
  always find room.
- The transactions go to the first `[Chain] RpcAddress`, which should name one node. A node refuses a
  nonce until it has the one before, so with several nodes behind the address the account stops and
  settles its open rows each time a seal reaches another node first.
- When the oldest seal becomes `blocked_unknown(dropped)`, the seals behind it become
  `blocked_unknown(nonce_gap)`: up to `EvmSealsInFlight` objects at a time. Each is released when a later
  transaction of the account has used its nonce, so they stay blocked while the account sends nothing.

The operator and gc accounts always wait for the receipt.

Versions without `EvmSealsInFlight` do not know the state `optimistic`: they refuse to seal or
reject the objects of such rows again and cannot remove the rows. Before going back to one, set `EvmSealsInFlight = 1`,
restart, and wait until `moca-sp signer-evm list` shows no optimistic row. If rows are left, a later
upgrade settles them.

### Delegated creates and updates

For a delegated upload or a folder, the operator account sends the create or update transaction and pays
for it. Three settings limit how many it sends:

| Setting | Default | Meaning |
| --- | --- | --- |
| `[Chain] DelegatedTxWindowHours` | 24 | The hours in which both limits are counted: 1 for an hour, 24 for a day, at most 24 |
| `[Chain] DelegatedTxPerAccount` | 1000 | Creates and updates for one account within the window, at most `DelegatedTxTotal` |
| `[Chain] DelegatedTxTotal` | 100000 | Creates and updates for all accounts within the window, at most 200000. The default is about one in each block of a day |

- With a shorter window, set the two limits for it as well.
- Above a limit the client gets status 429, with code 120023 for the account and 120024 for the storage
  provider. The account can still create or update the object with a transaction of its own.
- Each request that reaches the signer counts, also one whose transaction fails.
- The count is in the memory of the signer: it covers all gateways, and starts again when the signer does.
- Each refusal raises the counter `request_qps`, with the label `signer_delegated_account_limit` or
  `signer_delegated_total_limit`. Set an alert on the second one.

### Chain requirement and rollout order

Estimating storage calls needs a moca v2 chain that includes
[mocachain/moca#593](https://github.com/mocachain/moca/pull/593), which builds against
cosmos/evm v0.6.3 with the snapshotmulti fix from mocachain/cosmos-evm. On a v2 node without
it, `eth_estimateGas` fails with `snapshot index 0 out of bound` for every storage call that
mints or burns an object, bucket or group NFT, every seal included. The signer then refuses
those transactions before sending them, so the SP stops sealing however high its `*GasLimit`
bounds are. moca v2.0.0-rc0 does not include the fix.

Deploy in this order:

1. Upgrade the chain to a moca v2 build that includes the fix. The node the signer estimates
   against, the first entry of `[Chain] RpcAddress`, must run it as well. On each node,
   `mocad version --long` must list
   `github.com/cosmos/evm@v0.6.3 => github.com/mocachain/cosmos-evm@<version>`; a plain
   `github.com/cosmos/evm@v0.6.3` line means the node does not have the fix.
2. Raise or remove every explicit `*GasLimit` below the gas its transaction uses, for example
   `SealGasLimit = 180000`; otherwise that transaction is refused.
3. Deploy this SP version.


## Who may send a sign request

Every `GfSpSign` call needs a client certificate with a URI SAN in
`SignerAuth.AllowedClientURIs`. The signer also knows which modules send each sign request
type; the table is `signRequestSenders` in `base/gfspapp/signer_auth.go`:

| Sender | Sign request types |
| --- | --- |
| `approver` | CreateBucketInfo, MigrateBucketInfo, CreateObjectInfo, GfspBucketMigrateInfo |
| `gateway` | SignSecondarySpMigrationBucket, SignSwapOut, DelegateCreateObject, DelegateUpdateObjectContent |
| `manager` | SealObjectInfo, SealObjectInfoV2, RejectObjectInfo, DiscontinueBucketInfo, CreateGlobalVirtualGroup, Deposit, DeleteGlobalVirtualGroup, CompleteMigrateBucket, RejectMigrateBucket, GfspBucketMigrateInfo, PeerApprovalRequest, SwapOut, CompleteSwapOut, ReserveSwapIn, CompleteSwapIn, CompleteSpExit |
| `p2p` | PingMsg, PongMsg, GfspReplicatePieceApprovalTask |
| `receiver` | SignSecondarySealBls |
| `taskexecutor` | SealObjectInfo, SealObjectInfoV2, GfspReceivePieceTask, GfspRecoverPieceTask, GfspMigrateGvgTask |
| `uploader` | RejectObjectInfo |
| `command` (the `moca-sp` operator commands) | SpExit, SpStoragePrice, ReserveSwapIn, CancelSwapIn, CompleteSwapOut, CompleteSwapIn, CompleteSpExit |

No module sends `GfspMigratePieceTask`.
A request type that `signRequestSenders` doesn't list is refused for every client.
`SignerAuth.ClientModules` maps a client URI to the modules that client runs. The signer then
accepts from that client only the request types of those modules.

- **All modules in one process, one certificate** (localup, the all-in-one deployment): leave
  `ClientModules` unset. The one client may send every request type, as before. To keep the
  `command` requests away from the process certificate, issue a second certificate for the
  operator commands, list it with `['command']`, and list the process certificate with its
  seven modules.
- **One certificate per workload**: list each client with the modules of its `Server` setting
  that appear in the table.
- **Upgrades**: without `ClientModules` nothing changes. With it, upgrade the signer workload
  first, because the table ships with the signer.

A refused request fails with gRPC `PermissionDenied` naming the request type, is logged with
the client URIs, and is counted in the `request_qps` metric under `signer_refused`.

## Request content checks

The chain derives the storage provider from the transaction sender, which is always the
signer's own key, so a request cannot act for another SP. The signer checks the content that
the chain does not check and that spends this SP's funds, in `modular/signer/signer.go`:

- A GVG deposit, on create or top-up, uses the chain's deposit denom and is at most the stake
  of a full family (`validateGVGDeposit`).
- A top-up goes to a GVG whose primary SP is this SP (`checkDepositTarget`).

## SignReplicatePieceApproval

The second params of SignReplicatePieceApproval is a task interface, the corresponding interface definition is shown below:

- [ApprovalReplicatePieceTask](./common/task.md#approvalreplicatepiecetask)

The corresponding `protobuf` definition is shown below:

- [GfSpReplicatePieceApprovalTask](./common/proto.md#gfspreplicatepieceapprovaltask-proto)

## SignReceivePieceTask

The second params of SignReceivePieceTask is a task interface, the corresponding interface definition is shown below:

- [ReceivePieceTask](./common/task.md#approvalreplicatepiecetask)

The corresponding `protobuf` definition is shown below:

- [GfSpReceivePieceTask](./common/proto.md#gfspreceivepiecetask-proto)

## SignP2PPingMsg

The corresponding `protobuf` definition is shown below:

- [GfSpPing](./common/proto.md#gfspping-proto)

## SignP2PPongMsg

The corresponding `protobuf` definition is shown below:

- [GfSpPong](./common/proto.md#gfsppong-proto)

## SealObject

The corresponding `protobuf` definition is shown below:

- [MsgSealObject](./common/proto.md#msgsealobject)

## RejectUnSealObject

The corresponding `protobuf` definition is shown below:

- [MsgRejectSealObject](./common/proto.md#msgrejectsealobject-proto)

## DiscontinueBucket

The corresponding `protobuf` definition is shown below:

- [MsgDiscontinueBucket](./common/proto.md#msgdiscontinuebucket)

## CreateGlobalVirtualGroup

The corresponding `protobuf` definition is shown below:

- [MsgCreateGlobalVirtualGroup](./common/proto.md#msgcreateglobalvirtualgroup)

## CompleteMigrateBucket

The corresponding `protobuf` definition is shown below:

- [MsgCompleteMigrateBucket](./common/proto.md#msgcompletemigratebucket)

## UpdateSPPrice

The corresponding `protobuf` definition is shown below:

- [MsgUpdateSpStoragePrice](./common/proto.md#msgupdatespstorageprice)

## SwapOut

The corresponding `protobuf` definition is shown below:

- [MsgSwapOut](./common/proto.md#msgswapout)

## CompleteSwapOut

The corresponding `protobuf` definition is shown below:

- [MsgCompleteSwapOut](./common/proto.md#msgcompleteswapout)

## SPExit

The corresponding `protobuf` definition is shown below:

- [MsgStorageProviderExit](./common/proto.md#msgstorageproviderexit)

## CompleteSPExit

The corresponding `protobuf` definition is shown below:

- [MsgCompleteStorageProviderExit](./common/proto.md#msgcompletestorageproviderexit)

## GfSp Framework Signer Code

Signer module code implementation: [Signer](https://github.com/mocachain/moca-storage-provider/tree/master/modular/signer)
