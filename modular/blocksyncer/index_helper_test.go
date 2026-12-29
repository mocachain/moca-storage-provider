package blocksyncer

import (
	"fmt"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	coretypes "github.com/cometbft/cometbft/rpc/core/types"
	tmtypes "github.com/cometbft/cometbft/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/forbole/juno/v4/common"
	junodatabase "github.com/forbole/juno/v4/database"
	databaseconfig "github.com/forbole/juno/v4/database/config"
	"github.com/forbole/juno/v4/modules"
	junoregistrar "github.com/forbole/juno/v4/modules/registrar"
	"github.com/stretchr/testify/require"

	blocksyncerdb "github.com/mocachain/moca-storage-provider/modular/blocksyncer/database"
	registrar "github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/test"
)

// strictSQLMode is the default sql_mode of MySQL 8: a value that does not fit is an error.
const strictSQLMode = "ONLY_FULL_GROUP_BY,STRICT_TRANS_TABLES,NO_ZERO_IN_DATE,NO_ZERO_DATE,ERROR_FOR_DIVISION_BY_ZERO,NO_ENGINE_SUBSTITUTION"

// testIndex indexes made-up blocks into a MySQL database of its own.
type testIndex struct {
	*Impl
	db     *blocksyncerdb.DB
	height int64
}

// newTestIndex creates an empty database and an indexer with the named modules.
func newTestIndex(t *testing.T, sqlMode string, moduleNames ...string) *testIndex {
	t.Helper()

	user := envOrDefault("BLOCKSYNCER_TEST_DB_USER", "root")
	password := envOrDefault("BLOCKSYNCER_TEST_DB_PASSWORD", "root")
	address := envOrDefault("BLOCKSYNCER_TEST_DB_ADDRESS", "127.0.0.1:3306")
	name := test.CreateDatabase(t, user, password, address, "block_syncer")
	database, err := blocksyncerdb.BlockSyncerDBBuilder(&junodatabase.Context{Cfg: databaseconfig.Config{
		Type: databaseconfig.MySQL,
		DSN: fmt.Sprintf("%s:%s@tcp(%s)/%s?parseTime=true&multiStatements=true&loc=Local&interpolateParams=true&sql_mode=%s",
			user, password, address, name, url.QueryEscape("'"+sqlMode+"'")),
	}})
	require.NoError(t, err)
	t.Cleanup(func() {
		if db, err := blocksyncerdb.Cast(database).Db.DB(); err == nil {
			_ = db.Close()
		}
	})

	all := registrar.NewBlockSyncerRegistrar(nil).BuildModules(junoregistrar.Context{Database: database})
	var used []modules.Module
	for _, moduleName := range append([]string{"epoch"}, moduleNames...) {
		module, found := all.FindByName(moduleName)
		require.True(t, found, moduleName)
		used = append(used, module)
	}

	previousRealTime, previousCatchEnd := RealTimeStart, CatchEndBlock
	previousBlocks, previousEvents, previousTxs, previousTxHashes := blockMap, eventMap, txMap, txHashMap
	RealTimeStart, CatchEndBlock = &atomic.Bool{}, &atomic.Int64{}
	blockMap, eventMap, txMap, txHashMap = new(sync.Map), new(sync.Map), new(sync.Map), new(sync.Map)
	t.Cleanup(func() {
		RealTimeStart, CatchEndBlock = previousRealTime, previousCatchEnd
		blockMap, eventMap, txMap, txHashMap = previousBlocks, previousEvents, previousTxs, previousTxHashes
	})

	return &testIndex{
		Impl: Cast(NewIndexer(nil, nil, database, used, "test", CommitNumber, false)),
		db:   blocksyncerdb.Cast(database),
	}
}

// migrateTables creates or updates the tables in the same two steps as the start of the block syncer.
func (i *testIndex) migrateTables(t *testing.T) {
	t.Helper()
	for _, module := range i.Modules {
		require.NoError(t, module.(prepareTablesModule).PrepareTables())
	}
	for _, module := range i.Modules {
		require.NoError(t, module.(prepareTablesModule).AutoMigrate())
	}
}

// indexBlock indexes the next block, which has the given events.
func (i *testIndex) indexBlock(t *testing.T, events ...proto.Message) error {
	t.Helper()

	results := &coretypes.ResultBlockResults{}
	for _, event := range events {
		typed, err := sdk.TypedEventToEvent(event)
		require.NoError(t, err)
		results.FinalizeBlockEvents = append(results.FinalizeBlockEvents, abci.Event(typed))
	}

	i.height++
	key := fmt.Sprintf("%s-%d", i.GetServiceName(), i.height)
	blockMap.Store(key, &coretypes.ResultBlock{Block: &tmtypes.Block{Header: tmtypes.Header{Height: i.height, Time: time.Unix(i.height, 0)}}})
	eventMap.Store(key, results)
	txMap.Store(key, map[common.Hash][]abci.Event{})
	txHashMap.Store(key, tmtypes.Txs{})
	return i.Process(uint64(i.height))
}

// rows loads the rows of a table that match the query, in the order they were inserted.
func (i *testIndex) rows(t *testing.T, table string, dest interface{}, query string, args ...interface{}) {
	t.Helper()
	require.NoError(t, i.db.Db.Table(table).Where(query, args...).Order("id").Find(dest).Error)
}
