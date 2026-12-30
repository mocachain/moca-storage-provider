package database

import (
	"context"
	"fmt"

	"github.com/forbole/juno/v4/common"
	"github.com/forbole/juno/v4/models"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

func (db *DB) SaveObject(ctx context.Context, object *models.Object) error {
	return nil
}

func (db *DB) UpdateObject(ctx context.Context, object *models.Object) error {
	return nil
}

func (db *DB) SaveObjectToSQL(ctx context.Context, object *models.Object) (string, []interface{}) {
	stat := db.Db.Session(&gorm.Session{DryRun: true}).Table(bsdb.GetObjectsTableName(object.BucketName)).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "object_id"}},
		UpdateAll: true,
	}).Create(object).Statement
	return stat.SQL.String(), stat.Vars
}

// CompleteCopiedObjectToSQL fills in what a copy takes from its source and from its bucket. An empty
// object needs no seal, so it is charged from here on.
func (db *DB) CompleteCopiedObjectToSQL(ctx context.Context, object *models.Object, srcBucketName string, srcObjectID common.Hash) (string, []interface{}) {
	sql := `UPDATE %s AS copy JOIN %s AS source ON source.object_id = ? JOIN buckets AS bucket ON bucket.bucket_name = copy.bucket_name SET
		copy.payload_size = source.payload_size, copy.content_type = source.content_type, copy.checksums = source.checksums,
		copy.redundancy_type = source.redundancy_type, copy.source_type = source.source_type,
		copy.bucket_id = bucket.bucket_id, copy.owner = bucket.owner,
		copy.status = IF(source.payload_size = 0, ?, copy.status),
		bucket.charge_size = bucket.charge_size + IF(source.payload_size = 0, 128000, 0)
		WHERE copy.object_id = ?`
	vars := []interface{}{srcObjectID, storagetypes.OBJECT_STATUS_SEALED.String(), object.ObjectID}
	return fmt.Sprintf(sql, bsdb.GetObjectsTableName(object.BucketName), bsdb.GetObjectsTableName(srcBucketName)), vars
}

func (db *DB) UpdateObjectToSQL(ctx context.Context, object *models.Object) (string, []interface{}) {
	stat := db.Db.Session(&gorm.Session{DryRun: true}).Table(bsdb.GetObjectsTableName(object.BucketName)).Where("object_id = ?", object.ObjectID).Updates(object).Statement
	return stat.SQL.String(), stat.Vars
}

// UpdateObjectColumnsToSQL writes the named columns of the object, also those with a zero value.
func (db *DB) UpdateObjectColumnsToSQL(ctx context.Context, object *models.Object, columns ...string) (string, []interface{}) {
	stat := db.Db.Session(&gorm.Session{DryRun: true}).Table(bsdb.GetObjectsTableName(object.BucketName)).
		Where("object_id = ?", object.ObjectID).Select(columns).Updates(object).Statement
	return stat.SQL.String(), stat.Vars
}

func (db *DB) UpdateObjectByBucketNameAndObjectNameToSQL(ctx context.Context, object *models.Object) (string, []interface{}) {
	stat := db.Db.Session(&gorm.Session{DryRun: true}).Table(bsdb.GetObjectsTableName(object.BucketName)).
		Where("bucket_name = ? AND removed=false", object.BucketName).Where(bsdb.ExactName("object_name", object.ObjectName)).Updates(object).Statement
	return stat.SQL.String(), stat.Vars
}
