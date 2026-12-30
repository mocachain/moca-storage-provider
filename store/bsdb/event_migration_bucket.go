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

// ErrMigrationEnded is returned together with the latest migration event of a bucket when that
// migration was cancelled, rejected or completed.
var ErrMigrationEnded = errors.New("the bucket migration has ended")

// migrationEndTables are the tables with the events that end the migration of a bucket.
var migrationEndTables = []string{EventCompleteMigrationTableName, EventCancelMigrationTableName, EventRejectMigrateTableName}

// lastMigrationEnd returns the block of the latest event that ended a migration of the bucket, or 0 if there is none.
func (b *BsDBImpl) lastMigrationEnd(bucketID common.Hash) (int64, error) {
	var last int64
	for _, table := range migrationEndTables {
		var block int64
		if err := b.db.Table(table).Select("COALESCE(MAX(create_at), 0)").Where("bucket_id = ?", bucketID).Scan(&block).Error; err != nil {
			return 0, err
		}
		last = max(last, block)
	}
	return last, nil
}

// GetEventMigrationBucketByBucketID returns the latest migration event of the bucket, and ErrMigrationEnded
// next to it if the migration is over.
func (b *BsDBImpl) GetEventMigrationBucketByBucketID(bucketID common.Hash) (*EventMigrationBucket, error) {
	event, err := b.latestBucketMigration(bucketID)
	if err != nil {
		return nil, err
	}

	last, err := b.lastMigrationEnd(bucketID)
	if err != nil {
		return nil, err
	}
	ended := last > event.CreateAt
	if last == event.CreateAt {
		active, err := b.GetActiveBucketMigrationAt(bucketID, last)
		if err != nil {
			return nil, err
		}
		ended = active == nil
	}
	if ended {
		return event, ErrMigrationEnded
	}
	return event, nil
}

// GetActiveBucketMigrationAt returns the migration of the bucket that is active at the end of the block, or nil if
// there is none. The migrations of a bucket follow one another, so one is active if more of them have started than
// ended up to the block. This also holds when a migration ends and the next one starts in the same block: the index
// has no order for events in different tables.
func (b *BsDBImpl) GetActiveBucketMigrationAt(bucketID common.Hash, block int64) (*EventMigrationBucket, error) {
	count := func(table string) (n int64, err error) {
		err = b.db.Table(table).Where("bucket_id = ?", bucketID).Scopes(CreateAtFilter(block)).Count(&n).Error
		return n, err
	}
	active, err := count(EventMigrationTableName)
	if err != nil {
		return nil, err
	}
	for _, table := range migrationEndTables {
		ended, err := count(table)
		if err != nil {
			return nil, err
		}
		active -= ended
	}
	if active <= 0 {
		return nil, nil
	}
	return b.latestBucketMigration(bucketID, CreateAtFilter(block))
}

func (b *BsDBImpl) latestBucketMigration(bucketID common.Hash, filters ...func(*gorm.DB) *gorm.DB) (*EventMigrationBucket, error) {
	var event *EventMigrationBucket
	err := b.db.Table(EventMigrationTableName).
		Select("*").
		Where("bucket_id = ?", bucketID).
		Scopes(filters...).
		Order("create_at desc, id desc").
		Take(&event).Error
	if err != nil {
		return nil, err
	}
	return event, nil
}
