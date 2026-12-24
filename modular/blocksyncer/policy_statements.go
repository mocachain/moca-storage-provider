package blocksyncer

import (
	"context"
	"fmt"
	"strings"

	storagetypes "github.com/mocachain/moca/v2/x/storage/types"

	db "github.com/mocachain/moca-storage-provider/modular/blocksyncer/database"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/permission"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

// syncPolicyStatements syncs the principal and the statements of every policy once with the chain. If the
// index is behind the chain, the events that follow write the policy again.
func (b *BlockSyncerModular) syncPolicyStatements(ctx context.Context) error {
	database := db.Cast(b.parserCtx.Database)
	record, err := database.GetDataMigrationRecord(ctx, bsdb.ProcessKeySyncPolicyStatements)
	if err != nil || (record != nil && record.IsCompleted) {
		return err
	}
	epoch, err := database.GetEpoch(ctx)
	if err != nil {
		return err
	}
	policyIDs, err := database.GetPolicyIDs(ctx)
	if err != nil {
		return err
	}
	log.Infow("start to sync the policy statements", "policies", len(policyIDs))
	policies, chain := permission.NewModule(database), b.baseApp.Consensus()
	for _, id := range policyIDs {
		height, err := chain.CurrentHeight(ctx)
		if err != nil {
			return err
		}
		if height < uint64(epoch.BlockHeight) {
			return fmt.Errorf("the chain node is at height %d, the index at %d", height, epoch.BlockHeight)
		}
		policy, err := chain.QueryPolicyByID(ctx, id.Big().String())
		var statements db.SQLStatements
		if err == nil {
			statements, err = policies.SyncPolicy(ctx, id, policy)
		} else if strings.Contains(err.Error(), storagetypes.ErrNoSuchPolicy.Error()) {
			statements, err = policies.RemovePolicy(ctx, id, epoch.UpdateTime), nil
		}
		if err != nil {
			return err
		}
		if err = database.ExecStatements(ctx, statements); err != nil {
			return err
		}
	}
	log.Info("succeed to sync the policy statements")
	return database.UpdateDataMigrationRecord(ctx, bsdb.ProcessKeySyncPolicyStatements, true)
}
