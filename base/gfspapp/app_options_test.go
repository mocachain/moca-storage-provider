package gfspapp

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
	"github.com/mocachain/moca-storage-provider/base/types/gfsplimit"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/store/bsdb"
	"github.com/mocachain/moca-storage-provider/store/config"
	"github.com/mocachain/moca-storage-provider/store/sqldb"
)

func TestDefaultStaticOptionRejectsMissingGRPCTLS(t *testing.T) {
	g := setup(t)
	cfg := &gfspconfig.GfSpConfig{}
	err := DefaultStaticOption(g, cfg)
	assert.ErrorContains(t, err, "GRPCTLS.CACertFile is required")
}

func TestNewGfSpBaseAppRejectsLegacyFundingPrivateKey(t *testing.T) {
	_, err := NewGfSpBaseApp(&gfspconfig.GfSpConfig{
		SpAccount: gfspconfig.SpAccountConfig{FundingPrivateKey: "legacy-key"},
	})

	assert.ErrorContains(t, err, "FundingPrivateKey is not supported")
}

func TestNewGfSpBaseAppRejectsLegacyFundingEnvironment(t *testing.T) {
	for _, server := range []string{module.SignModularName, module.ManageModularName, module.BlockSyncerModularName} {
		t.Run(server, func(t *testing.T) {
			for _, value := range []string{"", "legacy-environment-sentinel"} {
				t.Setenv("SIGNER_FUNDING_PRIV_KEY", value)
				app, err := NewGfSpBaseApp(&gfspconfig.GfSpConfig{Server: []string{server}})
				require.Nil(t, app)
				require.ErrorContains(t, err, "SIGNER_FUNDING_PRIV_KEY is not supported")
				require.NotContains(t, err.Error(), "legacy-environment-sentinel")
			}
		})
	}
}

func TestValidateSignerAuthConfig(t *testing.T) {
	t.Run("signer requires allowed client URIs", func(t *testing.T) {
		err := validateSignerAuthConfig([]string{module.SignModularName}, gfspconfig.SignerAuthConfig{})
		assert.ErrorContains(t, err, "AllowedClientURIs")
	})

	t.Run("signer module name is case insensitive", func(t *testing.T) {
		err := validateSignerAuthConfig([]string{"Signer"}, gfspconfig.SignerAuthConfig{})
		assert.ErrorContains(t, err, "AllowedClientURIs")
	})

	t.Run("non-signer workload may omit allowed client URIs", func(t *testing.T) {
		err := validateSignerAuthConfig([]string{module.ManageModularName}, gfspconfig.SignerAuthConfig{})
		assert.NoError(t, err)
	})

	t.Run("client modules", func(t *testing.T) {
		cfg := gfspconfig.SignerAuthConfig{
			AllowedClientURIs: []string{"spiffe://sp/gateway"},
			ClientModules:     map[string][]string{"spiffe://sp/gateway": {module.GateModularName, "command"}},
		}
		assert.NoError(t, validateSignerAuthConfig([]string{module.SignModularName}, cfg))

		cfg.ClientModules = map[string][]string{"spiffe://sp/gatewy": {module.GateModularName}}
		assert.ErrorContains(t, validateSignerAuthConfig([]string{module.SignModularName}, cfg), "not in SignerAuth.AllowedClientURIs")

		cfg.ClientModules = map[string][]string{"spiffe://sp/gateway": {"gatewy"}}
		assert.ErrorContains(t, validateSignerAuthConfig([]string{module.SignModularName}, cfg), `lists "gatewy"`)
	})
}

func TestDefaultGfSpClientOption(t *testing.T) {
	g := setup(t)
	cfg := &gfspconfig.GfSpConfig{}
	err := DefaultGfSpClientOption(g, cfg)
	assert.Nil(t, err)
	assert.Equal(t, time.Minute, g.client.(*gfspclient.GfSpClient).HTTPClient(t.Context()).Timeout)

	cfg.Task.PeerRequestTimeout = 90
	assert.Nil(t, DefaultGfSpClientOption(g, cfg))
	assert.Equal(t, 90*time.Second, g.client.(*gfspclient.GfSpClient).HTTPClient(t.Context()).Timeout)
}

func TestDefaultGfSpDBOptionSuccess1(t *testing.T) {
	t.Log("Success case description: customize spdb is not nil")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := spdb.NewMockSPDB(ctrl)
	cfg := &gfspconfig.GfSpConfig{Customize: &gfspconfig.Customize{GfSpDB: m}}
	err := DefaultGfSpDBOption(g, cfg)
	assert.Nil(t, err)
}

func TestDefaultGfSpDBOptionFailure1(t *testing.T) {
	t.Log("Failure case description: set os env")
	g := setup(t)
	cfg := &gfspconfig.GfSpConfig{
		Server:    []string{module.BlockSyncerModularName, module.ApprovalModularName},
		Customize: &gfspconfig.Customize{GfSpDB: nil},
	}
	_ = os.Setenv(sqldb.SpDBUser, "mockUser")
	_ = os.Setenv(sqldb.SpDBPasswd, "mockPassword")
	_ = os.Setenv(sqldb.SpDBAddress, "mockAddress")
	_ = os.Setenv(sqldb.SpDBDatabase, "mockDatabase")
	defer os.Unsetenv(sqldb.SpDBUser)
	defer os.Unsetenv(sqldb.SpDBPasswd)
	defer os.Unsetenv(sqldb.SpDBAddress)
	defer os.Unsetenv(sqldb.SpDBDatabase)
	assert.Panics(t, func() {
		_ = DefaultGfSpDBOption(g, cfg)
	})
}

func TestDefaultGfSpDBOptionGateway(t *testing.T) {
	t.Log("Case description: a gateway that runs without other modules opens the sp db")
	g := setup(t)
	cfg := &gfspconfig.GfSpConfig{
		Server:    []string{module.GateModularName},
		Customize: &gfspconfig.Customize{GfSpDB: nil},
	}
	cfg.SpDB.Address = "mockAddress"
	spdbOnce = sync.Once{}
	defer func() { spdbOnce = sync.Once{} }()
	assert.Panics(t, func() {
		_ = DefaultGfSpDBOption(g, cfg)
	})
}

func Test_defaultGfSpDB(t *testing.T) {
	cfg := &config.SQLDBConfig{
		User:                "",
		Passwd:              "",
		Address:             "",
		Database:            "",
		ConnMaxLifetime:     0,
		ConnMaxIdleTime:     0,
		MaxIdleConns:        0,
		MaxOpenConns:        0,
		EnableTracePutEvent: true,
	}
	defaultGfSpDB(cfg)
	assert.Equal(t, "storage_provider_db", cfg.Database)
}

func TestDefaultGfBsDBOptionFailure(t *testing.T) {
	t.Log("Failure case description: customize bsdb is nil, cannot link to db")
	g := setup(t)
	cfg := &gfspconfig.GfSpConfig{
		Server: []string{module.ApprovalModularName, module.MetadataModularName},
	}
	_ = os.Setenv(bsdb.BsDBUser, mockUser)
	_ = os.Setenv(bsdb.BsDBPasswd, mockPassword)
	_ = os.Setenv(bsdb.BsDBAddress, mockAddress)
	_ = os.Setenv(bsdb.BsDBDatabase, mockDatabase)
	_ = os.Setenv(bsdb.BsDBSwitchedUser, mockUser)
	_ = os.Setenv(bsdb.BsDBSwitchedPasswd, mockUser)
	_ = os.Setenv(bsdb.BsDBSwitchedAddress, mockUser)
	_ = os.Setenv(bsdb.BsDBSwitchedDatabase, mockUser)
	defer os.Unsetenv(bsdb.BsDBUser)
	defer os.Unsetenv(bsdb.BsDBPasswd)
	defer os.Unsetenv(bsdb.BsDBAddress)
	defer os.Unsetenv(bsdb.BsDBDatabase)
	defer os.Unsetenv(bsdb.BsDBSwitchedUser)
	defer os.Unsetenv(bsdb.BsDBSwitchedPasswd)
	defer os.Unsetenv(bsdb.BsDBSwitchedAddress)
	defer os.Unsetenv(bsdb.BsDBSwitchedDatabase)
	assert.Panics(t, func() {
		_ = DefaultGfBsDBOption(g, cfg)
	})
}

func Test_defaultGfBsDB(t *testing.T) {
	cfg := &config.SQLDBConfig{
		User:            "",
		Passwd:          "",
		Address:         "",
		Database:        "",
		ConnMaxLifetime: 0,
		ConnMaxIdleTime: 0,
		MaxIdleConns:    0,
		MaxOpenConns:    0,
	}
	defaultGfBsDB(cfg)
	assert.Equal(t, "block_syncer", cfg.Database)
}

func TestDefaultGfSpPieceStoreOptionSuccess1(t *testing.T) {
	t.Log("Success case description: customize piece store is not nil")
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := piecestore.NewMockPieceStore(ctrl)
	cfg := &gfspconfig.GfSpConfig{
		Customize: &gfspconfig.Customize{PieceStore: m},
	}
	err := DefaultGfSpPieceStoreOption(g, cfg)
	assert.Nil(t, err)
}

func TestDefaultGfSpPieceStoreOptionSuccess2(t *testing.T) {
	t.Log("Success case description: use default config to new piece store")
	g := setup(t)
	cfg := &gfspconfig.GfSpConfig{
		Server:    []string{module.ApprovalModularName, module.DownloadModularName},
		Customize: &gfspconfig.Customize{PieceStore: nil},
	}
	err := DefaultGfSpPieceStoreOption(g, cfg)
	assert.Nil(t, err)
}

// func TestDefaultGfSpPieceStoreOptionFailure(t *testing.T) {
// 	t.Log("Failure case description: invalid piece store config would panic")
// 	var testOnce sync.Once
// 	testOnce.Do(func() {
// 		g := setup(t)
// 		cfg := &gfspconfig.GfSpConfig{
// 			Server:     []string{module.DownloadModularName},
// 			Customize:  &gfspconfig.Customize{PieceStore: nil},
// 			PieceStore: storage.PieceStoreConfig{Shards: 257},
// 		}
// 		assert.Panics(t, func() {
// 			_ = DefaultGfSpPieceStoreOption(g, cfg)
// 		})
// 	})
// }

func TestDefaultGfSpPieceOpOption(t *testing.T) {
	g := setup(t)
	ctrl := gomock.NewController(t)
	m := piecestore.NewMockPieceOp(ctrl)
	cases := []struct {
		name string
		cfg  *gfspconfig.GfSpConfig
	}{
		{
			name: "1",
			cfg:  &gfspconfig.GfSpConfig{Customize: &gfspconfig.Customize{PieceOp: m}},
		},
		{
			name: "2",
			cfg:  &gfspconfig.GfSpConfig{Customize: &gfspconfig.Customize{PieceOp: nil}},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := DefaultGfSpPieceOpOption(g, tt.cfg)
			assert.Nil(t, err)
		})
	}
}

func TestDefaultGfSpTQueueOption(t *testing.T) {
	g := setup(t)
	cfg := &gfspconfig.GfSpConfig{Customize: &gfspconfig.Customize{
		NewStrategyTQueueFunc:          nil,
		NewStrategyTQueueWithLimitFunc: nil,
		NewVirtualGroupManagerFunc:     nil,
	}}
	err := DefaultGfSpTQueueOption(g, cfg)
	assert.Nil(t, err)
}

func TestDefaultGfSpResourceManagerOption(t *testing.T) {
	g := setup(t)
	cases := []struct {
		name string
		cfg  *gfspconfig.GfSpConfig
	}{
		{
			name: "1",
			cfg: &gfspconfig.GfSpConfig{
				Customize: &gfspconfig.Customize{
					RcLimiter: nil,
				},
				Rcmgr: gfspconfig.RcmgrConfig{
					DisableRcmgr: false,
					GfSpLimiter:  nil,
				},
			},
		},
		{
			name: "2",
			cfg: &gfspconfig.GfSpConfig{
				Customize: &gfspconfig.Customize{
					RcLimiter: nil,
				},
				Rcmgr: gfspconfig.RcmgrConfig{
					DisableRcmgr: true,
					GfSpLimiter: &gfsplimit.GfSpLimiter{
						System: &gfsplimit.GfSpLimit{
							Memory: 1,
						},
					},
				},
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := DefaultGfSpResourceManagerOption(g, tt.cfg)
			assert.Nil(t, err)
		})
	}
}

func TestDefaultGfSpConsensusOptionSuccess1(t *testing.T) {
	g := setup(t)
	ctrl := gomock.NewController(t)
	mockConsensus := consensus.NewMockConsensus(ctrl)
	cfg := &gfspconfig.GfSpConfig{
		Customize: &gfspconfig.Customize{Consensus: mockConsensus},
	}
	err := DefaultGfSpConsensusOption(g, cfg)
	assert.Nil(t, err)
}

func TestDefaultGfSpConsensusOptionSuccess2(t *testing.T) {
	g := setup(t)
	cfg := &gfspconfig.GfSpConfig{Customize: &gfspconfig.Customize{Consensus: nil}}
	err := DefaultGfSpConsensusOption(g, cfg)
	assert.Nil(t, err)
}

func TestDefaultGfSpModuleOptionSuccess(t *testing.T) {
	g := setup(t)
	mockRegisterModular(t)
	defer ClearRegisterModules()
	cfg := &gfspconfig.GfSpConfig{
		Server: []string{
			module.ApprovalModularName, module.AuthenticationModularName, module.DownloadModularName,
			module.GateModularName, module.ManageModularName, module.P2PModularName, module.ReceiveModularName,
			module.SignModularName, module.UploadModularName, module.ExecuteModularName, module.GateModularName,
		},
	}
	err := DefaultGfSpModuleOption(g, cfg)
	assert.Nil(t, err)
}

func TestDefaultGfSpModuleOptionFailure(t *testing.T) {
	g := setup(t)
	mock := mockApproverFailure{t: t}
	RegisterModular(module.ApprovalModularName, module.ApprovalModularDescription, mock.new)
	defer ClearRegisterModules()
	cfg := &gfspconfig.GfSpConfig{Server: []string{module.ApprovalModularName}}
	err := DefaultGfSpModuleOption(g, cfg)
	assert.Equal(t, errors.New("mock error"), err)
}

func TestDefaultGfSpMetricOption(t *testing.T) {
	g := setup(t)
	cfg := &gfspconfig.GfSpConfig{
		Monitor: gfspconfig.MonitorConfig{
			DisableMetrics: true,
		},
	}
	err := DefaultGfSpMetricOption(g, cfg)
	assert.Nil(t, err)
}

func TestDefaultGfSpPProfOption(t *testing.T) {
	g := setup(t)
	cfg := &gfspconfig.GfSpConfig{
		Monitor: gfspconfig.MonitorConfig{
			DisablePProf: true,
		},
	}
	err := DefaultGfSpPProfOption(g, cfg)
	assert.Nil(t, err)
}

func TestDefaultGfSpPProfOptionRejectsRoutableAddress(t *testing.T) {
	for _, address := range []string{"0.0.0.0:24368", ":24368", "10.0.0.5:24368", "[::]:24368"} {
		g := setup(t)
		cfg := &gfspconfig.GfSpConfig{
			Monitor: gfspconfig.MonitorConfig{PProfHTTPAddress: address},
		}
		err := DefaultGfSpPProfOption(g, cfg)
		assert.ErrorContains(t, err, "not a loopback address", "address %s must be rejected", address)
	}
}

func TestDefaultGfSpPProfOptionAcceptsLoopbackAddress(t *testing.T) {
	for _, address := range []string{"", "localhost:24368", "Localhost:24368", "127.0.0.1:24368", "[::1]:24368"} {
		g := setup(t)
		cfg := &gfspconfig.GfSpConfig{
			Monitor: gfspconfig.MonitorConfig{PProfHTTPAddress: address},
		}
		err := DefaultGfSpPProfOption(g, cfg)
		assert.NoError(t, err, "address %s must be accepted", address)
	}
}

func TestNewGfSpBaseAppFailure1(t *testing.T) {
	t.Log("Failure case description: missing gRPC TLS configuration")
	cfg := &gfspconfig.GfSpConfig{Customize: nil}
	result, err := NewGfSpBaseApp(cfg)
	assert.Nil(t, result)
	assert.ErrorContains(t, err, "GRPCTLS.CACertFile is required")
}

func TestNewGfSpBaseAppFailure2(t *testing.T) {
	t.Log("Failure case description: repeated set piece store")
	ctrl := gomock.NewController(t)
	m := piecestore.NewMockPieceStore(ctrl)
	cfg := &gfspconfig.GfSpConfig{
		Customize: &gfspconfig.Customize{
			PieceStore: m,
		},
	}
	result, err := NewGfSpBaseApp(cfg, gfspconfig.CustomizePieceStore(m))
	assert.Equal(t, errors.New("repeated set piece store"), err)
	assert.Nil(t, result)
}
