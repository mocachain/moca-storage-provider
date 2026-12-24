package bsdb

import (
	"errors"
	"time"

	"github.com/forbole/juno/v4/common"
	"gorm.io/gorm"
)

// ListMigrateBucketEvents list migrate bucket events
func (b *BsDBImpl) ListMigrateBucketEvents(spID uint32, filters ...func(*gorm.DB) *gorm.DB) ([]*EventMigrationBucket, []*EventCompleteMigrationBucket, []*EventCancelMigrationBucket, []*EventRejectMigrateBucket, error) {
	var (
		events         []*EventMigrationBucket
		completeEvents []*EventCompleteMigrationBucket
		cancelEvents   []*EventCancelMigrationBucket
		rejectEvents   []*EventRejectMigrateBucket
		err            error
	)
	startTime := time.Now()
	methodName := currentFunction()
	defer func() {
		if err != nil {
			MetadataDatabaseFailureMetrics(err, startTime, methodName)
		} else {
			MetadataDatabaseSuccessMetrics(startTime, methodName)
		}
	}()

	err = b.db.Table((&EventMigrationBucket{}).TableName()).
		Select("*").
		Where("dst_primary_sp_id = ?", spID).
		Scopes(filters...).
		Find(&events).Error
	if err != nil {
		return nil, nil, nil, nil, err
	}

	err = b.db.Table((&EventCompleteMigrationBucket{}).TableName()).
		Select("*").
		Scopes(filters...).
		Find(&completeEvents).Error
	if err != nil {
		return events, nil, nil, nil, err
	}

	err = b.db.Table((&EventCancelMigrationBucket{}).TableName()).
		Select("*").
		Scopes(filters...).
		Find(&cancelEvents).Error
	if err != nil {
		return events, nil, nil, nil, err
	}

	err = b.db.Table((&EventRejectMigrateBucket{}).TableName()).
		Select("*").
		Scopes(filters...).
		Find(&rejectEvents).Error
	if err != nil {
		return events, nil, nil, nil, err
	}

	return events, completeEvents, cancelEvents, rejectEvents, err
}

// ListCompleteMigrationBucket list migrate bucket events
func (b *BsDBImpl) ListCompleteMigrationBucket(srcSpID uint32, filters ...func(*gorm.DB) *gorm.DB) ([]*EventCompleteMigrationBucket, error) {
	var (
		completeEvents []*EventCompleteMigrationBucket
		err            error
	)
	startTime := time.Now()
	methodName := currentFunction()
	defer func() {
		if err != nil {
			MetadataDatabaseFailureMetrics(err, startTime, methodName)
		} else {
			MetadataDatabaseSuccessMetrics(startTime, methodName)
		}
	}()

	err = b.db.Table((&EventCompleteMigrationBucket{}).TableName()).
		Select("*").
		Where("src_primary_sp_id = ?", srcSpID).
		Scopes(filters...).
		Find(&completeEvents).Error
	if err != nil {
		return nil, err
	}

	return completeEvents, err
}

// GetMigrateBucketEventByBucketID get migrate bucket event by bucket id
func (b *BsDBImpl) GetMigrateBucketEventByBucketID(bucketID common.Hash) (*EventCompleteMigrationBucket, error) {
	var (
		completeEvents *EventCompleteMigrationBucket
		err            error
	)

	err = b.db.Table((&EventCompleteMigrationBucket{}).TableName()).
		Select("*").
		Where("bucket_id = ?", bucketID).
		Order("create_time desc").
		Take(&completeEvents).Error

	return completeEvents, err
}

// GetMigrateBucketCancelEventByBucketID get migrate bucket event by bucket id
func (b *BsDBImpl) GetMigrateBucketCancelEventByBucketID(bucketID common.Hash) (*EventCancelMigrationBucket, error) {
	var (
		cancelEvents *EventCancelMigrationBucket
		err          error
	)

	err = b.db.Table((&EventCancelMigrationBucket{}).TableName()).
		Select("*").
		Where("bucket_id = ?", bucketID).
		Order("create_time desc").
		Take(&cancelEvents).Error

	return cancelEvents, err
}

// ErrMigrationEnded is returned together with the latest migration event of a bucket when that
// migration was cancelled, rejected or completed.
var ErrMigrationEnded = errors.New("the bucket migration has ended")

// GetEventMigrationBucketByBucketID returns the latest migration event of the bucket, and ErrMigrationEnded
// next to it if the migration is over.
func (b *BsDBImpl) GetEventMigrationBucketByBucketID(bucketID common.Hash) (*EventMigrationBucket, error) {
	var event *EventMigrationBucket
	err := b.db.Table((&EventMigrationBucket{}).TableName()).
		Select("*").
		Where("bucket_id = ?", bucketID).
		Order("create_time desc").
		Take(&event).Error
	if err != nil {
		return nil, err
	}

	for _, table := range []string{EventCancelMigrationTableName, EventRejectMigrateTableName, EventCompleteMigrationTableName} {
		var ends int64
		if err = b.db.Table(table).Where("bucket_id = ? and create_at >= ?", bucketID, event.CreateAt).Count(&ends).Error; err != nil {
			return nil, err
		}
		if ends > 0 {
			return event, ErrMigrationEnded
		}
	}
	return event, nil
}
