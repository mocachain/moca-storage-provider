package blocksyncer

import (
	"context"
	"fmt"
	"slices"

	"github.com/forbole/juno/v4/models"
	"gorm.io/gorm"

	db "github.com/mocachain/moca-storage-provider/modular/blocksyncer/database"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/prefixtree"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

// syncFolderRows syncs the file and folder rows once with the objects: it adds the rows that the
// objects need and deletes the empty folders.
func (b *BlockSyncerModular) syncFolderRows(ctx context.Context) error {
	database := db.Cast(b.parserCtx.Database)
	record, err := database.GetDataMigrationRecord(ctx, bsdb.ProcessKeySyncFolderRows)
	if err != nil || (record != nil && record.IsCompleted) {
		return err
	}
	exec := func(statements db.SQLStatements) error {
		for chunk := range slices.Chunk(statements, CommitNumber) {
			sql, vars := flattenSQL(chunk)
			if err := database.Db.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return tx.Exec(sql, vars...).Error }); err != nil {
				return err
			}
		}
		return nil
	}

	log.Info("start to sync the folder rows")
	tree := prefixtree.NewModule(database)
	for shard := range ObjectsNumberOfShards {
		var objects []*models.Object
		err := database.Db.WithContext(ctx).Table(fmt.Sprintf("%s_%02d", bsdb.ObjectTableName, shard)).
			Select("id", "bucket_name", "object_name", "object_id").Where("removed = false").
			FindInBatches(&objects, 1000, func(*gorm.DB, int) error {
				var statements db.SQLStatements
				for _, object := range objects {
					statements = append(statements, tree.CreateObject(ctx, object.BucketName, object.ObjectName, object.ObjectID)...)
				}
				return exec(statements)
			}).Error
		if err != nil {
			return err
		}

		// a folder comes after the folders in it, whose names are longer
		var folders []*bsdb.SlashPrefixTreeNode
		err = database.Db.WithContext(ctx).Table(bsdb.GetPrefixesTableNameByShardNumber(shard)).
			Where("is_folder = true").Order("CHAR_LENGTH(full_name) DESC").Find(&folders).Error
		if err != nil {
			return err
		}
		var statements db.SQLStatements
		for _, folder := range folders {
			statements.Add(database.DeletePrefixTreeNode(ctx, folder))
		}
		if err := exec(statements); err != nil {
			return err
		}
	}
	log.Info("succeed to sync the folder rows")
	return database.UpdateDataMigrationRecord(ctx, bsdb.ProcessKeySyncFolderRows, true)
}
