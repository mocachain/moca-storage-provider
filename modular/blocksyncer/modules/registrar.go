package registrar

import (
	"context"

	tmctypes "github.com/cometbft/cometbft/rpc/core/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/forbole/juno/v4/common"
	"github.com/forbole/juno/v4/modules"
	"github.com/forbole/juno/v4/modules/epoch"
	"github.com/forbole/juno/v4/modules/messages"
	"github.com/forbole/juno/v4/modules/registrar"

	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/database"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/bucket"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/events"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/general"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/group"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/object"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/objectidmap"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/payment"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/permission"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/prefixtree"
	sp "github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/storage_provider"
	virtualgroup "github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/virtual_group"
)

// EventModule turns an event into the statements that index it.
type EventModule interface {
	ExtractEventStatements(ctx context.Context, block *tmctypes.ResultBlock, txHash common.Hash, event sdk.Event) (database.SQLStatements, error)
}

var (
	_ registrar.Registrar = &BlockSyncerRegistrar{}

	_ EventModule = &bucket.Module{}
	_ EventModule = &object.Module{}
	_ EventModule = &payment.Module{}
	_ EventModule = &permission.Module{}
	_ EventModule = &group.Module{}
	_ EventModule = &sp.Module{}
	_ EventModule = &prefixtree.Module{}
	_ EventModule = &virtualgroup.Module{}
	_ EventModule = &events.Module{}
	_ EventModule = &objectidmap.Module{}
	_ EventModule = &general.Module{}
)

// BlockSyncerRegistrar represents the modules.Registrar that allows to register all modules that are supported by blocksyncer
type BlockSyncerRegistrar struct {
	parser messages.MessageAddressesParser
}

// NewBlockSyncerRegistrar allows to build a new Registrar instance
func NewBlockSyncerRegistrar(parser messages.MessageAddressesParser) *BlockSyncerRegistrar {
	return &BlockSyncerRegistrar{
		parser: parser,
	}
}

// BuildModules implements modules.Registrar
func (r *BlockSyncerRegistrar) BuildModules(ctx registrar.Context) modules.Modules {
	db := database.Cast(ctx.Database)

	return modules.Modules{
		epoch.NewModule(db),
		bucket.NewModule(db),
		object.NewModule(db),
		payment.NewModule(db),
		permission.NewModule(db),
		group.NewModule(db),
		sp.NewModule(db),
		prefixtree.NewModule(db),

		// vg related module
		virtualgroup.NewModule(db),
		// vg event module
		events.NewModule(db),
		objectidmap.NewModule(db),
		general.NewModule(db),
	}
}
