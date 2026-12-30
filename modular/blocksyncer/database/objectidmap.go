package database

import (
	"context"

	"github.com/forbole/juno/v4/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

// CreateObjectIDMap create object id map table entry
func (db *DB) CreateObjectIDMap(ctx context.Context, objectIDMap *bsdb.ObjectIDMap) (string, []interface{}) {
	stat := db.Db.Session(&gorm.Session{DryRun: true}).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "object_id"}},
		UpdateAll: true,
	}).Create(objectIDMap).Statement
	return stat.SQL.String(), stat.Vars
}

// GetBucketNameByObjectID returns the name of the bucket of an object, or "" if the index does not have the object.
func (db *DB) GetBucketNameByObjectID(ctx context.Context, objectID common.Hash) (string, error) {
	var objects []bsdb.ObjectIDMap
	if err := db.Db.WithContext(ctx).Where("object_id = ?", objectID).Limit(1).Find(&objects).Error; err != nil || len(objects) == 0 {
		return "", err
	}
	return objects[0].BucketName, nil
}
