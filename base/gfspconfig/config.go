package gfspconfig

import (
	"fmt"
	"os"

	"github.com/pelletier/go-toml/v2"

	"github.com/mocachain/moca-storage-provider/base/types/gfsplimit"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	corercmgr "github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretaskqueue "github.com/mocachain/moca-storage-provider/core/taskqueue"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	mwhttp "github.com/mocachain/moca-storage-provider/pkg/middleware/http"
	storeconfig "github.com/mocachain/moca-storage-provider/store/config"
	"github.com/mocachain/moca-storage-provider/store/piecestore/storage"
)

type Option = func(cfg *GfSpConfig) error

const DefaultMaxEvmGasPriceWei uint64 = 20_000_000_000

// DefaultEvmGasMarginPercent is the share added to an EVM transaction's gas estimate.
const DefaultEvmGasMarginPercent uint64 = 25

// DefaultEvmReceiptPollIntervalMs is the time between two queries for the receipt of a sent EVM transaction.
const DefaultEvmReceiptPollIntervalMs uint64 = 300

// MaxEvmReceiptPollIntervalMs bounds EvmReceiptPollIntervalMs. The wait for a receipt ends after five minutes.
const MaxEvmReceiptPollIntervalMs uint64 = 10_000

// DefaultEvmSealsInFlight is how many seals may wait for their receipts at a time.
const DefaultEvmSealsInFlight uint64 = 8

// MaxEvmSealsInFlight bounds EvmSealsInFlight. Every open seal is checked before the account sends again after a stop.
const MaxEvmSealsInFlight uint64 = 64

// DefaultDelegatedTxWindowHours is the time in which the delegated creates and updates are counted.
const DefaultDelegatedTxWindowHours uint64 = 24

// MaxDelegatedTxWindowHours bounds DelegatedTxWindowHours.
const MaxDelegatedTxWindowHours uint64 = 24

// DefaultDelegatedTxPerAccount is how many delegated creates and updates an account gets in the window.
const DefaultDelegatedTxPerAccount uint64 = 1000

// DefaultDelegatedTxTotal is how many delegated creates and updates the operator account sends in the window: about one
// in each block of a day.
const DefaultDelegatedTxTotal uint64 = 100_000

// MaxDelegatedTxTotal bounds DelegatedTxTotal. The signer keeps an entry in memory for each of them.
const MaxDelegatedTxTotal uint64 = 200_000

// MaxEvmGasMarginPercent bounds EvmGasMarginPercent. Above 100% the fee market's
// minimum charge (half the gas limit) exceeds the gas the transaction uses.
const MaxEvmGasMarginPercent uint64 = 100

// Customize defines the interface for developer to customize own implement, the GfSp base
// app will call the customized implement.
type Customize struct {
	GfSpDB                         spdb.SPDB
	PieceStore                     piecestore.PieceStore
	PieceOp                        piecestore.PieceOp
	Rcmgr                          corercmgr.ResourceManager
	RcLimiter                      corercmgr.Limiter
	Consensus                      consensus.Consensus
	NewTQueueFunc                  coretaskqueue.NewTQueue
	NewTQueueWithLimit             coretaskqueue.NewTQueueWithLimit
	NewStrategyTQueueFunc          coretaskqueue.NewTQueueOnStrategy
	NewStrategyTQueueWithLimitFunc coretaskqueue.NewTQueueOnStrategyWithLimit
	NewVirtualGroupManagerFunc     vgmgr.NewVirtualGroupManager
}

// GfSpConfig defines the GfSp configuration.
type GfSpConfig struct {
	Env         string   `comment:"optional"`
	AppID       string   `comment:"optional"`
	Server      []string `comment:"optional"`
	GRPCAddress string   `comment:"optional"`
	// EnableGRPCReflection registers the grpc server reflection service, it exposes
	// the full service schema to every caller that can reach the port.
	EnableGRPCReflection bool `comment:"optional"`
	GRPCTLS              GRPCTLSConfig
	SignerAuth           SignerAuthConfig
	Customize            *Customize `comment:"optional"`
	SpDB                 storeconfig.SQLDBConfig
	BsDB                 storeconfig.SQLDBConfig
	PieceStore           storage.PieceStoreConfig
	Chain                ChainConfig
	SpAccount            SpAccountConfig
	Endpoint             EndpointConfig
	Approval             ApprovalConfig
	Bucket               BucketConfig
	Gateway              GatewayConfig
	Executor             ExecutorConfig
	P2P                  P2PConfig
	Parallel             ParallelConfig
	Task                 TaskConfig
	Monitor              MonitorConfig
	Rcmgr                RcmgrConfig `comment:"optional"`
	Log                  LogConfig
	BlockSyncer          BlockSyncerConfig
	APIRateLimiter       mwhttp.RateLimiterConfig
	Manager              ManagerConfig
	GC                   GCConfig
	Quota                QuotaConfig
}

// Validate checks configuration values that are invalid for every application mode.
func (cfg *GfSpConfig) Validate() error {
	if cfg.SpAccount.FundingPrivateKey != "" {
		return fmt.Errorf("FundingPrivateKey is not supported; the signer uses OperatorPrivateKey for funding operations")
	}
	if _, present := os.LookupEnv("SIGNER_FUNDING_PRIV_KEY"); present {
		return fmt.Errorf("SIGNER_FUNDING_PRIV_KEY is not supported; remove it from the environment; the signer uses OperatorPrivateKey for funding operations")
	}
	if mode := cfg.Gateway.PeerApprovalAuthMode; mode != "" && mode != "disabled" && mode != "permissive" && mode != "required" {
		return fmt.Errorf("Gateway.PeerApprovalAuthMode must be disabled, permissive, or required")
	}
	return nil
}

// GRPCTLSConfig defines the mutual TLS files used by internal gRPC clients and servers.
type GRPCTLSConfig struct {
	CACertFile string `comment:"required"`
	CertFile   string `comment:"required"`
	KeyFile    string `comment:"required"`
}

// SignerAuthConfig defines the mTLS client identities allowed to invoke the signer service.
type SignerAuthConfig struct {
	AllowedClientURIs []string `comment:"required for signer"`
	// ClientModules limits a client in AllowedClientURIs to the sign requests of the modules it
	// runs, such as 'manager' or 'gateway'; 'command' stands for the moca-sp operator commands.
	// A client that is not listed may send every sign request.
	ClientModules map[string][]string `toml:",omitempty" comment:"optional"`
}

// Apply sets the customized implement to the GfSp configuration, it will be called
// before init GfSp base app.
func (cfg *GfSpConfig) Apply(opts ...Option) error {
	for _, opt := range opts {
		if err := opt(cfg); err != nil {
			return err
		}
	}
	return nil
}

// redactedValue replaces secret values when rendering the configuration.
const redactedValue = "[REDACTED]"

// String returns the detail GfSp configuration, every secret value is redacted
// because the rendered configuration is written to the log on startup.
func (cfg *GfSpConfig) String() string {
	redacted := *cfg
	redacted.Customize = nil
	redacted.SpAccount = redactSpAccount(cfg.SpAccount)
	redacted.P2P.P2PPrivateKey = redactSecret(cfg.P2P.P2PPrivateKey)
	redacted.SpDB.Passwd = redactSecret(cfg.SpDB.Passwd)
	redacted.BsDB.Passwd = redactSecret(cfg.BsDB.Passwd)
	bz, err := toml.Marshal(&redacted)
	if err != nil {
		return ""
	}
	return string(bz)
}

func redactSpAccount(account SpAccountConfig) SpAccountConfig {
	account.OperatorPrivateKey = redactSecret(account.OperatorPrivateKey)
	account.FundingPrivateKey = redactSecret(account.FundingPrivateKey)
	account.SealPrivateKey = redactSecret(account.SealPrivateKey)
	account.ApprovalPrivateKey = redactSecret(account.ApprovalPrivateKey)
	account.GcPrivateKey = redactSecret(account.GcPrivateKey)
	account.BlsPrivateKey = redactSecret(account.BlsPrivateKey)
	return account
}

// redactSecret hides a configured secret and keeps an unset one visibly unset.
func redactSecret(secret string) string {
	if secret == "" {
		return ""
	}
	return redactedValue
}

type ChainConfig struct {
	ChainID                              string   `comment:"required"`
	ChainAddress                         []string `comment:"required"`
	RpcAddress                           []string `comment:"required"`
	MaxEvmGasPriceWei                    uint64   `comment:"optional; the most an EVM transaction pays for a unit of gas, in wei, 0 means 20 gwei"`
	EvmGasMarginPercent                  uint64   `comment:"optional; percent added to each EVM transaction's gas estimate, at most 100, default 25"`
	EvmReceiptPollIntervalMs             uint64   `comment:"optional; milliseconds between two queries for the receipt of a sent EVM transaction, at most 10000, default 300"`
	EvmSealsInFlight                     uint64   `comment:"optional; how many seals may wait for their receipts at a time, at most 64, 1 sends a seal only after the receipt of the one before, default 8"`
	DelegatedTxWindowHours               uint64   `comment:"optional; the hours in which DelegatedTxPerAccount and DelegatedTxTotal are counted, 1 for an hour, 24 for a day, at most 24, default 24"`
	DelegatedTxPerAccount                uint64   `comment:"optional; how many delegated creates and updates of one account the operator account sends in the window, at most DelegatedTxTotal, default 1000"`
	DelegatedTxTotal                     uint64   `comment:"optional; how many delegated creates and updates the operator account sends in the window, at most 200000, default 100000"`
	SealGasLimit                         uint64   `comment:"optional; upper bound for the estimated gas limit"`
	SealFeeAmount                        uint64   `comment:"optional"`
	RejectSealGasLimit                   uint64   `comment:"optional; upper bound for the estimated gas limit"`
	RejectSealFeeAmount                  uint64   `comment:"optional"`
	DiscontinueBucketGasLimit            uint64   `comment:"optional; upper bound for the estimated gas limit"`
	DiscontinueBucketFeeAmount           uint64   `comment:"optional"`
	CreateGlobalVirtualGroupGasLimit     uint64   `comment:"optional; upper bound for the estimated gas limit"`
	CreateGlobalVirtualGroupFeeAmount    uint64   `comment:"optional"`
	CompleteMigrateBucketGasLimit        uint64   `comment:"optional; upper bound for the estimated gas limit"`
	CompleteMigrateBucketFeeAmount       uint64   `comment:"optional"`
	UpdateSPPriceGasLimit                uint64   `comment:"optional; upper bound for the estimated gas limit"`
	UpdateSPPriceFeeAmount               uint64   `comment:"optional"`
	SwapOutGasLimit                      uint64   `comment:"optional; upper bound for the estimated gas limit"`
	SwapOutFeeAmount                     uint64   `comment:"optional"`
	CompleteSwapOutGasLimit              uint64   `comment:"optional; upper bound for the estimated gas limit"`
	CompleteSwapOutFeeAmount             uint64   `comment:"optional"`
	SPExitGasLimit                       uint64   `comment:"optional; upper bound for the estimated gas limit"`
	SPExitFeeAmount                      uint64   `comment:"optional"`
	CompleteSPExitGasLimit               uint64   `comment:"optional; upper bound for the estimated gas limit"`
	CompleteSPExitFeeAmount              uint64   `comment:"optional"`
	RejectMigrateBucketGasLimit          uint64   `comment:"optional; upper bound for the estimated gas limit"`
	RejectMigrateBucketFeeAmount         uint64   `comment:"optional"`
	DepositGasLimit                      uint64   `comment:"optional; upper bound for the estimated gas limit"`
	DepositFeeAmount                     uint64   `comment:"optional"`
	DeleteGlobalVirtualGroupGasLimit     uint64   `comment:"optional; upper bound for the estimated gas limit"`
	DeleteGlobalVirtualGroupFeeAmount    uint64   `comment:"optional"`
	DelegateCreateObjectGasLimit         uint64   `comment:"optional; upper bound for the estimated gas limit"`
	DelegateCreateObjectFeeAmount        uint64   `comment:"optional"`
	DelegateUpdateObjectContentGasLimit  uint64   `comment:"optional; upper bound for the estimated gas limit"`
	DelegateUpdateObjectContentFeeAmount uint64   `comment:"optional"`
	ReserveSwapInGasLimit                uint64   `comment:"optional; upper bound for the estimated gas limit"`
	ReserveSwapInFeeAmount               uint64   `comment:"optional"`
	CompleteSwapInGasLimit               uint64   `comment:"optional; upper bound for the estimated gas limit"`
	CompleteSwapInFeeAmount              uint64   `comment:"optional"`
	CancelSwapInGasLimit                 uint64   `comment:"optional; upper bound for the estimated gas limit"`
	CancelSwapInFeeAmount                uint64   `comment:"optional"`
}

type SpAccountConfig struct {
	SpOperatorAddress  string `comment:"required"`
	OperatorPrivateKey string `comment:"required"`
	FundingPrivateKey  string `toml:",omitempty" comment:"deprecated; must be empty"`
	SealPrivateKey     string `comment:"required"`
	ApprovalPrivateKey string `comment:"required"`
	GcPrivateKey       string `comment:"required"`
	BlsPrivateKey      string `comment:"required"`
}

type EndpointConfig struct {
	ApproverEndpoint      string `comment:"required"`
	ManagerEndpoint       string `comment:"required"`
	DownloaderEndpoint    string `comment:"required"`
	ReceiverEndpoint      string `comment:"required"`
	MetadataEndpoint      string `comment:"required"`
	UploaderEndpoint      string `comment:"required"`
	P2PEndpoint           string `comment:"required"`
	SignerEndpoint        string `comment:"required"`
	AuthenticatorEndpoint string `comment:"required"`
}

type ApprovalConfig struct {
	BucketApprovalTimeoutHeight uint64 `comment:"optional"`
	ObjectApprovalTimeoutHeight uint64 `comment:"optional"`
	ReplicatePieceTimeoutHeight uint64 `comment:"optional"`
}

type BucketConfig struct {
	AccountBucketNumber    int64  `comment:"optional"`
	MaxListReadQuotaNumber int64  `comment:"optional"`
	MaxPayloadSize         uint64 `comment:"optional"`
}

type GatewayConfig struct {
	DomainName  string `comment:"required"`
	HTTPAddress string `comment:"required"`
	// StatusAllowedAccounts lists the accounts allowed to read the operational
	// status endpoint and the SP-wide bucket read quota list and count. A signature
	// only proves that some account made the request, and anyone can create an
	// account, so these endpoints stay closed until this is populated.
	StatusAllowedAccounts []string `comment:"optional"`
	// RequireAuthNonce rejects authenticated requests that do not carry the
	// signed nonce header once all clients send it.
	RequireAuthNonce     bool   `comment:"optional"`
	PeerApprovalAuthMode string `comment:"optional, default: required"`
	ReadHeaderTimeout    uint32 `comment:"optional; seconds a client may take to send the headers of a request, default 10"`
	TransferTimeout      uint32 `comment:"optional; seconds a client may take to send or to receive each 64 KiB of a body, default 180"`
	IdleTimeout          uint32 `comment:"optional; seconds a connection stays open between two requests, default 120, more than the proxy in front keeps it"`
}

type ExecutorConfig struct {
	MaxExecuteNumber                int64   `comment:"optional"`
	AskTaskInterval                 int     `comment:"optional"`
	AskReplicateApprovalTimeout     int64   `comment:"optional"`
	AskReplicateApprovalExFactor    float64 `comment:"optional"`
	ListenSealTimeoutHeight         int     `comment:"optional"`
	ListenSealRetryTimeout          int     `comment:"optional"`
	MaxListenSealRetry              int     `comment:"optional"`
	MaxObjectMigrationRetry         int     `comment:"optional"`
	ObjectMigrationRetryTimeout     int     `comment:"optional"`
	EnableSkipFailedToMigrateObject bool    `comment:"optional"`
	BucketTrafficKeepTimeDay        uint64  `comment:"optional"`
	ReadRecordKeepTimeDay           uint64  `comment:"optional"`
	ReadRecordDeleteLimit           uint64  `comment:"optional"`
}

type P2PConfig struct {
	P2PPrivateKey string   `comment:"optional"`
	P2PAddress    string   `comment:"optional"`
	P2PAntAddress string   `comment:"optional"`
	P2PBootstrap  []string `comment:"optional"`
	P2PPingPeriod int      `comment:"optional"`
}

type GCConfig struct {
	// gc object
	GCObjectTimeInterval      int    `comment:"optional"`
	GCObjectBlockInterval     uint64 `comment:"optional"`
	GCObjectSafeBlockDistance uint64 `comment:"optional"`

	// gc zombie
	EnableGCZombie                bool   `comment:"optional"`
	GCZombieSafeObjectIDDistance  uint64 `comment:"optional"`
	GCZombiePieceTimeInterval     int    `comment:"optional"`
	GCZombiePieceObjectIDInterval uint64 `comment:"optional"`

	// gc meta
	EnableGCMeta       bool `comment:"optional"`
	GCMetaTimeInterval int  `comment:"optional"`

	// GC stale version object
	EnableGCStaleVersionObject bool `comment:"optional"`
	GCStaleVersionTimeInterval int  `comment:"optional"`
	// GCStaleVersionKeepTime defines the seconds for which the pieces of the version that an update replaced are kept.
	GCStaleVersionKeepTime int `comment:"optional"`

	// GC expired off-chain-auth keys
	EnableGCExpiredOffChainAuthKeys       bool `comment:"optional"`
	GCExpiredOffChainAuthKeysTimeInterval int  `comment:"optional"`
}

type ParallelConfig struct {
	GlobalCreateBucketApprovalParallel int `comment:"optional"`
	GlobalCreateObjectApprovalParallel int `comment:"optional"`
	// upload + replicate + seal
	GlobalMaxUploadingParallel int `comment:"optional"`
	// upload + replicate + seal of the objects of one bucket owner
	MaxUploadingParallelPerAccount int `comment:"optional"`
	// only upload
	GlobalUploadObjectParallel        int    `comment:"optional"`
	GlobalReplicatePieceParallel      int    `comment:"optional"`
	GlobalSealObjectParallel          int    `comment:"optional"`
	GlobalReceiveObjectParallel       int    `comment:"optional"`
	GlobalRecoveryPieceParallel       int    `comment:"optional"`
	GlobalMigrateGVGParallel          int    `comment:"optional"`
	GlobalDownloadObjectTaskCacheSize int    `comment:"optional"`
	GlobalChallengePieceTaskCacheSize int    `comment:"optional"`
	GlobalSyncConsensusInfoInterval   uint64 `comment:"optional"`

	// gc
	GlobalGCObjectParallel             int `comment:"optional"`
	GlobalGCBucketMigrationParallel    int `comment:"optional"`
	GlobalGCZombieParallel             int `comment:"optional"`
	GlobalGCMetaParallel               int `comment:"optional"`
	GlobalGCStaleVersionObjectParallel int `comment:"optional"`

	UploadObjectParallelPerNode int `comment:"optional"`
	// objects of one owner that the SP rejects on chain at a time because their uploads were smaller than the payload size
	MaxRejectingParallelPerAccount      int   `comment:"optional"`
	ReceivePieceParallelPerNode         int   `comment:"optional"`
	DownloadObjectParallelPerNode       int   `comment:"optional"`
	ChallengePieceParallelPerNode       int   `comment:"optional"`
	AskReplicateApprovalParallelPerNode int   `comment:"optional"`
	QuerySPParallelPerNode              int64 `comment:"optional"`

	DiscontinueBucketEnabled       bool `comment:"required"`
	DiscontinueBucketTimeInterval  int  `comment:"optional"`
	DiscontinueBucketKeepAliveDays int  `comment:"required"`

	LoadReplicateTimeout int64 `comment:"optional"`
	LoadSealTimeout      int64 `comment:"optional"`
}

type TaskConfig struct {
	UploadTaskSpeed         int64 `comment:"optional"`
	DownloadTaskSpeed       int64 `comment:"optional"`
	ReplicateTaskSpeed      int64 `comment:"optional"`
	ReceiveTaskSpeed        int64 `comment:"optional"`
	SealObjectTaskTimeout   int64 `comment:"optional"`
	SealObjectTaskRetry     int64 `comment:"optional"`
	ReplicateTaskRetry      int64 `comment:"optional"`
	ReceiveConfirmTaskRetry int64 `comment:"optional"`
	// PeerRequestTimeout is the max number of seconds of an HTTP request to another SP, including its body.
	// The read of a piece for a recovery ends after 10 seconds.
	PeerRequestTimeout int64 `comment:"optional, default: 60"`

	// gc
	GcObjectTaskTimeout int64 `comment:"optional"`
	GcZombieTaskTimeout int64 `comment:"optional"`
	GcMetaTaskTimeout   int64 `comment:"optional"`
	GcObjectTaskRetry   int64 `comment:"optional"`
	GcZombieTaskRetry   int64 `comment:"optional"`
	GcMetaTaskRetry     int64 `comment:"optional"`
}

type MonitorConfig struct {
	DisableMetrics     bool   `comment:"required"`
	DisablePProf       bool   `comment:"required"`
	DisableProbe       bool   `comment:"required"`
	MetricsHTTPAddress string `comment:"required"`
	PProfHTTPAddress   string `comment:"required"`
	ProbeHTTPAddress   string `comment:"required"`
}

type RcmgrConfig struct {
	DisableRcmgr bool `comment:"optional"`
	GfSpLimiter  *gfsplimit.GfSpLimiter
}

type LogConfig struct {
	Level string `comment:"optional"`
	Path  string `comment:"optional, default: ./logs"`
}

// DefaultConfig returns a GfSpConfig with safe defaults for fields that must not be empty.
func DefaultConfig() *GfSpConfig {
	return &GfSpConfig{
		Gateway: GatewayConfig{
			PeerApprovalAuthMode: "required",
		},
		Chain: ChainConfig{
			MaxEvmGasPriceWei:        DefaultMaxEvmGasPriceWei,
			EvmGasMarginPercent:      DefaultEvmGasMarginPercent,
			EvmReceiptPollIntervalMs: DefaultEvmReceiptPollIntervalMs,
			EvmSealsInFlight:         DefaultEvmSealsInFlight,
			DelegatedTxWindowHours:   DefaultDelegatedTxWindowHours,
			DelegatedTxPerAccount:    DefaultDelegatedTxPerAccount,
			DelegatedTxTotal:         DefaultDelegatedTxTotal,
		},
		Log: LogConfig{
			Path: "./logs",
		},
	}
}

type BlockSyncerConfig struct {
	Modules                []string         `comment:"required"`
	Workers                uint             `comment:"required"`
	CommitNumber           uint64           `comment:"optional"`
	BsDBWriteAddress       string           `comment:"optional"`
	DataMonitor            bool             `comment:"optional"`
	DataStatisticsDuration int64            `comment:"optinal"`
	ChainDataStorage       ChainDataStorage `comment:"optional"`
}

type ChainDataStorage struct {
	EnableStorage       bool   `comment:"optional"`
	MaximumStorageCount uint64 `comment:"required"`
}

type MetadataConfig struct {
	// IsMasterDB is used to determine if the master database (BsDBConfig) is currently being used.
	IsMasterDB                 bool  `comment:"required"`
	BsDBSwitchCheckIntervalSec int64 `comment:"optional"`
}

type ManagerConfig struct {
	EnableLoadTask                                 bool     `comment:"optional"`
	EnableHealthyChecker                           bool     `comment:"optional"`
	SubscribeSPExitEventIntervalMillisecond        uint     `comment:"optional"`
	SubscribeSwapOutExitEventIntervalMillisecond   uint     `comment:"optional"`
	SubscribeBucketMigrateEventIntervalMillisecond uint     `comment:"optional"`
	GVGPreferSPList                                []uint32 `comment:"optional"`
	SPBlackList                                    []uint32 `comment:"optional"`

	// EnableTaskRetryScheduler is used to enable task retry scheduler.
	EnableTaskRetryScheduler bool `comment:"optional"`

	// RejectUnsealThresholdSecond splits the uploads of the task retry scheduler by the age of their create_timestamp:
	// a younger upload is replicated and sealed again;
	// an older one is sealed if its secondary signatures are still valid, and rejected otherwise.
	RejectUnsealThresholdSecond uint64 `comment:"optional"`

	// EnableBucketMigrateCache is used to enable bucket migrate's bucket cache.
	EnableBucketMigrateCache bool `comment:"optional"`
}

type QuotaConfig struct {
	MonthlyFreeQuota uint64 `comment:"optional"`
}
