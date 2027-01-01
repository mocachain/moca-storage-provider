# Changelog

## Unreleased

BUGFIXES

* [#310](https://github.com/mocachain/moca-storage-provider/pull/310)  fix(gfspapp): set the context of the app before its signal handler starts
* [#309](https://github.com/mocachain/moca-storage-provider/pull/309)  fix(blocksyncer): index the start and the end of an object update
* [#304](https://github.com/mocachain/moca-storage-provider/pull/304)  fix(gc): clean up deleted objects by their id, from a saved block
* [#297](https://github.com/mocachain/moca-storage-provider/pull/297)  fix(spdb): keep the checksums and pieces of an object with its version; `[GC] GCStaleVersionKeepTime` (default 3600 seconds)
* [#291](https://github.com/mocachain/moca-storage-provider/pull/291)  fix(p2p): check the sender of approval and ping messages in one place
* [#289](https://github.com/mocachain/moca-storage-provider/pull/289)  fix(bsdb): evaluate permission policies with the chain's Policy.Eval
* [#287](https://github.com/mocachain/moca-storage-provider/pull/287)  fix(gater): check and charge every download the same way
* [#286](https://github.com/mocachain/moca-storage-provider/pull/286)  fix(blocksyncer): store every member of a group renewal
* [#284](https://github.com/mocachain/moca-storage-provider/pull/284)  fix(gfspapp): add the recovery interceptors to the gRPC server
* [#283](https://github.com/mocachain/moca-storage-provider/pull/283)  fix(uploader): handle objects without checksums
* [#282](https://github.com/mocachain/moca-storage-provider/pull/282)  fix(blocksyncer): keep an expiration at the Unix epoch apart from no expiration
* [#281](https://github.com/mocachain/moca-storage-provider/pull/281)  fix(manager): retry every upload past the seal window and cap the backoff
* [#280](https://github.com/mocachain/moca-storage-provider/pull/280)  fix(bsdb): compare object, group and folder names byte by byte
* [#279](https://github.com/mocachain/moca-storage-provider/pull/279)  fix(manager): complete a family swap out after its last group
* [#278](https://github.com/mocachain/moca-storage-provider/pull/278)  fix(executor): check the group on the chain before the cleanup of a slot
* [#277](https://github.com/mocachain/moca-storage-provider/pull/277)  fix(gater): use the chain's visibility rule for objects
* [#276](https://github.com/mocachain/moca-storage-provider/pull/276)  fix(bsdb): look up a public object by name with the shared visibility filter
* [#275](https://github.com/mocachain/moca-storage-provider/pull/275)  fix(gfspvgmgr): keep the group manager working after a failed query or deposit
* [#274](https://github.com/mocachain/moca-storage-provider/pull/274)  fix(gfsptask): size tasks by segment and wait before a refused task is offered again
* [#273](https://github.com/mocachain/moca-storage-provider/pull/273)  fix(executor): count the pieces of a mismatched object by segment size
* [#272](https://github.com/mocachain/moca-storage-provider/pull/272)  fix(executor): send every checksum when a seal of a delegated upload is retried
* [#271](https://github.com/mocachain/moca-storage-provider/pull/271)  fix(sqldb): keep the agent-upload flag on replicate and seal metas read back
* [#270](https://github.com/mocachain/moca-storage-provider/pull/270)  fix(rpc): close idle chain connections before the node does
* [#265](https://github.com/mocachain/moca-storage-provider/pull/265)  fix(p2p): use only the TCP transport for the libp2p host
* [#247](https://github.com/mocachain/moca-storage-provider/pull/247)  fix(dockerup): the docker-compose `init` service now generates the SP configs and creates their databases
* [#231](https://github.com/mocachain/moca-storage-provider/pull/231)  fix(signer): end EVM pending rows and blocked outcomes the chain decides, so one unconfirmed transaction no longer stops every other transaction of the key. A transaction included with a failure code and no receipt is deleted (the operation may be signed again); a used nonce with nothing found, or a transaction dropped from the mempool and refused, becomes `blocked_unknown` for that operation only and the key signs from the chain nonce; a `blocked_unknown` outcome is settled when its receipt appears or another transaction of the signer uses its nonce. The checks change nothing unless the EVM RPC serves the signer's EVM chain id, and use Cosmos transactions only from a CometBFT RPC serving its chain; receipts are read before the optional Cosmos index, so an index error does not keep an outcome a receipt settles. `signer-evm resolve` also recognises a failed original without a receipt. The receipt read of a pending row is bounded
* [#234](https://github.com/mocachain/moca-storage-provider/pull/234)  fix(manager): report a failed swap-out send instead of treating it as already on chain
* [#233](https://github.com/mocachain/moca-storage-provider/pull/233)  fix(signer): every EVM transaction method now returns a signing failure (a call the node cannot estimate, or one estimated above its `*GasLimit`) at once with `failed to sign EVM tx: <reason>`, as DiscontinueBucket and UpdateSPPrice already did, instead of estimating the call three times back to back and reporting `failed to broadcast`; nonce refusals are still retried
* [#230](https://github.com/mocachain/moca-storage-provider/pull/230)  fix(gfspapp): stop within a bounded time on SIGTERM, SIGINT or SIGHUP. The gRPC server waited forever for open streams, so a stopped storage provider kept running until its supervisor sent SIGKILL (after 10s with Docker, 30s on Kubernetes, 90s with systemd). The gRPC stop now closes the remaining connections after 10s and waits at most 2s more for call handlers (one that ignores cancellation is left behind), the module stop is bounded at 30s (its timeout was 30 nanoseconds and never applied), the whole stop exits after 45s at the latest, and a second signal exits at once. The last log lines are flushed before exit, for at most 2s, so a stalled log writer cannot keep the process alive. docs/stopping.md lists the supervisor settings

* [#229](https://github.com/mocachain/moca-storage-provider/pull/229)  fix(signer): send every EVM transaction with the node's gas estimate plus `[Chain] EvmGasMarginPercent` (default 25%) instead of the fixed per-type `*GasLimit`; those settings become upper bounds (a transaction estimated above its bound is refused before sending) with defaults raised to about twice the gas measured on moca v2 (seal 1,000,000; the old defaults such as 1,200 for a seal were left over from fixed-gas pricing). A call the node cannot estimate, for example one that would revert, is no longer signed or broadcast, and every EVM method returns the node's reason (or the estimate and the bound) to the caller. Operators with an explicit `*GasLimit` below the measured usage (for example `SealGasLimit = 180000`) must raise or remove it. Requires a moca v2 chain that includes mocachain/moca#593 (cosmos/evm with the snapshotmulti fix; v2.0.0-rc0 does not have it), including the node in `[Chain] RpcAddress`: without it every seal fails to estimate and is refused, so upgrade the chain nodes first, then the gas-limit settings, then the SP (see docs/modules/signer.md). Pins moca main (b399ee03) and the matching mocachain/cosmos-evm replace
* [#220](https://github.com/mocachain/moca-storage-provider/pull/220)  fix(executor): log task info instead of the whole task after sealing
* [#219](https://github.com/mocachain/moca-storage-provider/pull/219)  fix(executor): record a secondary signature parse failure on the task
* [#217](https://github.com/mocachain/moca-storage-provider/pull/217)  fix(downloader): report the piece store read error on object download
* [#193](https://github.com/mocachain/moca-storage-provider/pull/193)  fix(blocksyncer): keep the block prefetch bounded after a restart so a block that repeatedly fails to export cannot exhaust memory

FEATURES

* [#311](https://github.com/mocachain/moca-storage-provider/pull/311)  feat(signer): limit the delegated creates and updates that the operator account sends; `[Chain] DelegatedTxWindowHours`, `DelegatedTxPerAccount` and `DelegatedTxTotal` (defaults 24, 1000 and 100000)
* [#308](https://github.com/mocachain/moca-storage-provider/pull/308)  feat(manager): plan and take over swap outs from the index
* [#307](https://github.com/mocachain/moca-storage-provider/pull/307)  feat(manager): drive a bucket migration by its saved state
* [#306](https://github.com/mocachain/moca-storage-provider/pull/306)  feat(gfspclient): requests between storage providers with the data of the chain; `[Task] PeerRequestTimeout` (default 60 seconds)
* [#305](https://github.com/mocachain/moca-storage-provider/pull/305)  feat(manager): hand out tasks from their queues, in turns between accounts; `[Parallel] MaxUploadingParallelPerAccount` (default half of `GlobalMaxUploadingParallel`), a negative upload limit stops the start, `GlobalBackupTaskParallel` is not read
* [#303](https://github.com/mocachain/moca-storage-provider/pull/303)  feat(uploader): reserve an object for one upload at a time
* [#300](https://github.com/mocachain/moca-storage-provider/pull/300)  feat(ratelimit): look up the limit of a request by its route
* [#299](https://github.com/mocachain/moca-storage-provider/pull/299)  feat(manager): verify a swap-in recovery and follow its reservation
* [#298](https://github.com/mocachain/moca-storage-provider/pull/298)  feat(signer): list the senders of sign requests, and keep a record of a deleted account key; `[SignerAuth] ClientModules`
* [#296](https://github.com/mocachain/moca-storage-provider/pull/296)  feat(signer): send EIP-1559 transactions with the maximum price as fee cap
* [#292](https://github.com/mocachain/moca-storage-provider/pull/292)  feat(gater): timeout settings, limits by matched route and bucket host routing; `[Gateway] ReadHeaderTimeout`, `TransferTimeout` and `IdleTimeout` (defaults 10, 180 and 120 seconds)
* [#175](https://github.com/mocachain/moca-storage-provider/pull/175)  feat(gater): a signed request carrying `X-Gnfd-Nonce` (32 hexadecimal characters) is accepted once until its signed expiry, across all gateway instances: the gateway claims the account/nonce pair in the new SPDB table `auth_nonce_claims` (created at startup, expired claims removed hourly), claims nothing for an expiry that has passed or lies more than 7 days ahead, and fails closed when SPDB is unavailable, with gateway errors 50046-50049; a signed GET these checks refuse is not served, even for a public object. `[Gateway] RequireAuthNonce` (default false) rejects signed requests without a nonce; enable it only after every signed client sends one. Pre-signed GET URLs without a nonce keep working; one with a nonce is single-use, for a public object too, since the gateway authenticates the URL before the public read, and takes its nonce and expiry from the signed query only. Pins moca-common with the nonce header in request signing (MOCA-881)

IMPROVEMENTS

* [#295](https://github.com/mocachain/moca-storage-provider/pull/295)  refactor(blocksyncer): write policies, folders and copied objects in SQL
* [#293](https://github.com/mocachain/moca-storage-provider/pull/293)  refactor(gater): one rule for the pieces that other storage providers read
* [#290](https://github.com/mocachain/moca-storage-provider/pull/290)  perf(signer): send seals while earlier ones wait for their block; `[Chain] EvmSealsInFlight` (default 8, 1 sends one at a time)
* [#288](https://github.com/mocachain/moca-storage-provider/pull/288)  perf(signer): send the next seal sooner after the one before it; `[Chain] EvmReceiptPollIntervalMs` (default 300)
* [#261](https://github.com/mocachain/moca-storage-provider/pull/261)  build(docker): build the image from the committed go.mod and go.sum
* [#257](https://github.com/mocachain/moca-storage-provider/pull/257)  build: bump the Go toolchain to 1.26.12
* [#255](https://github.com/mocachain/moca-storage-provider/pull/255)  ci: move the GitHub Actions workflows off deprecated Node runtimes to the newest node24 releases and pin every action to a full commit SHA; the buf setup and lint actions become `bufbuild/buf-action`
* [#249](https://github.com/mocachain/moca-storage-provider/pull/249)  chore: ignore `.release-env`, the file the release workflow writes before `make release`, so release builds no longer stamp the version as modified (`+dirty`) and a local `make release` cannot leave the file for `git add`
* [#253](https://github.com/mocachain/moca-storage-provider/pull/253)  ci(goreleaser): build and publish the tag being released, also when another tag points at the same commit
* [#252](https://github.com/mocachain/moca-storage-provider/pull/252)  build(deps): depend on moca v2.0.0-rc8 and mocachain/cosmos-evm v0.6.6-moca.1, the cosmos-evm fork that moca requires
* [#251](https://github.com/mocachain/moca-storage-provider/pull/251)  build(deps): depend on moca v2.0.0-rc7 (moca-cosmos-sdk v1.4.0-rc2, moca-cometbft v1.3.0-rc2) and align the shared replaces with its go.mod: mocachain/cosmos-evm v0.6.6-moca.0 and cosmossdk.io/store at the moca-cosmos-sdk v1.4.0-rc2 commit; otel, golang.org/x/*, klauspost/compress and testify move up to the versions moca requires
* [#244](https://github.com/mocachain/moca-storage-provider/pull/244)  build: bump the Go toolchain to 1.26.11 (Go 1.26.11 carries security fixes to cgo, the go command, the compiler, the linker and net/http) across go.mod, the build Dockerfile, the README requirement and the CI workflow go-version pins; both stages of the build Dockerfile move from golang:1.26.10-bookworm to golang:1.26.11-trixie, matching the trixie-based Dockerfile.release (#214); goreleaser-cross has no v1.26.11 image yet, so the release targets keep goreleaser-cross:v1.26.10 and set GOTOOLCHAIN=go1.26.11 inside it, as #201 did for 1.26.10
* [#242](https://github.com/mocachain/moca-storage-provider/pull/242)  build(deps): bump github.com/ulule/limiter/v3 from v3.11.1 to v3.11.2
* [#240](https://github.com/mocachain/moca-storage-provider/pull/240)  ci: check out before setup-go in the build-test, unit-test, gosec and p2p-test workflows; p2p-test now restores the Go module and build cache instead of downloading every module on each run, and the other three, which already restore the shared cache in their own step, no longer run setup-go's failing built-in restore (`cache: false`)
* [#238](https://github.com/mocachain/moca-storage-provider/pull/238)  ci(e2e): run the SP e2e cases in parallel on prebuilt binaries: a build job builds moca-sp with the Build Test Go cache and copies mocad out of `ghcr.io/mocachain/mocad:main`, a clients job builds moca-cmd and the moca-go-sdk e2e test binary once per moca-cmd and moca-go-sdk commit, and one job per case (storage, fee-reclaim, delegated, sp-exit, go-sdk) runs on them; the SP Exit E2E and SP E2E with Go-SDK workflows fold into e2e-test.yml, and a green run takes about 10-12 minutes instead of 26-58
* [#235](https://github.com/mocachain/moca-storage-provider/pull/235)  build(deps): depend on moca v2.0.0-rc1 (a plain require of the tag; the moca/v2 self-replace and the placeholder `v2.0.0` require are dropped) and align the shared replaces with moca v2.0.0-rc1's go.mod: mocachain/cosmos-evm v0.6.3-moca.0 (the tagged snapshotmulti fix, replacing the 5127a378 pseudo-version), the moca-cosmos-sdk api, client/v2, math, x/circuit and x/nft modules at 176ec71f8cf4, cosmos/keyring v1.2.0 for 99designs/keyring, gin v1.9.1 and cosmos/ics23 v0.10.0; the go directive becomes 1.26.10, and grpc (v1.84.0), otel (v1.45.0) and golang.org/x/* move up to the versions moca v2.0.0-rc1 requires
* [#226](https://github.com/mocachain/moca-storage-provider/pull/226)  ci(e2e): `make test` and the unit-test workflow now run the `test/e2e/piecestore` and `test/e2e/spworkflow` Go packages from an explicit list instead of dropping every path containing `e2e` (the S3, OSS, MinIO and B2 piece store cases skip without credentials), the go-sdk e2e fails when no test ran or any was skipped, the e2e script runs with `set -euo pipefail` and waits for `make proto-gen` before building the chain
* [#224](https://github.com/mocachain/moca-storage-provider/pull/224)  test(e2e): the SP exit e2e now proves the exit: it waits for the exiting SP's family and secondary GVGs to be swapped out to a successor, for the SP to drain out of every group and leave the SP set, then checks sha256 of every object served by the remaining SPs and the successor's migrated pieces; the e2e retry helper now treats a `run command error:` or no-balance message printed by moca-cmd as a failure, bucket create asserts the owner and name and every upload is checked sealed
* [#223](https://github.com/mocachain/moca-storage-provider/pull/223)  test(blocksyncer): make every BlockSyncer e2e verify step assert the rows and fields its block writes, so none passes against an empty table, and run all blocksyncer test packages from bs_test.sh
* [#221](https://github.com/mocachain/moca-storage-provider/pull/221)  chore(ci): start the runner's MySQL with systemd so the workflows run on the Ubuntu 26.04 runner image
* [#218](https://github.com/mocachain/moca-storage-provider/pull/218)  chore(ci): run the SP e2e, Go-SDK e2e and SP exit e2e workflows on Node.js 24 instead of the end-of-life 14.x, which only installs ethers and generates the test private key
* [#214](https://github.com/mocachain/moca-storage-provider/pull/214)  chore(build): run the goreleaser release image (Dockerfile.release) on debian:trixie-slim (glibc 2.41) instead of debian:bookworm-slim (glibc 2.36), so the image's glibc is not older than the Ubuntu 24.04 goreleaser-cross:v1.26.10 build image (glibc 2.39)
* [#209](https://github.com/mocachain/moca-storage-provider/pull/209)  chore(build): build the release binaries with goreleaser-cross:v1.26.10 directly now that the 1.26.10 cross image is published, dropping the temporary GOTOOLCHAIN override added in #201
* [#201](https://github.com/mocachain/moca-storage-provider/pull/201)  chore(build): bump the Go toolchain to 1.26.10 (latest 1.26 patch release) across the build Dockerfile, the CI workflow go-version pins, and the goreleaser release builds
* [#193](https://github.com/mocachain/moca-storage-provider/pull/193)  chore(blocksyncer): redact the password from the DSN startup log

## v1.7.0

BUGFIXES

* [#14](https://github.com/mocachain/moca-storage-provider/pull/14)  fix: evm chain id read from the configuration file env.info

FEATURES

* [#9](https://github.com/mocachain/moca-storage-provider/pull/8)  feat: use evm type tx call sealObject
