package sqldb

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
)

const (
	// SPDBSuccessCheckQuotaAndAddReadRecord defines the metrics label of successfully check and add read record
	SPDBSuccessCheckQuotaAndAddReadRecord = "check_and_add_read_record_success"
	// SPDBFailureCheckQuotaAndAddReadRecord defines the metrics label of unsuccessfully check and add read record
	SPDBFailureCheckQuotaAndAddReadRecord = "check_and_add_read_record_failure"
	// SPDBSuccessGetBucketTraffic defines the metrics label of successfully get bucket traffic
	SPDBSuccessGetBucketTraffic = "get_bucket_traffic_success"
	// SPDBFailureGetBucketTraffic defines the metrics label of unsuccessfully get bucket traffic
	SPDBFailureGetBucketTraffic = "get_bucket_traffic_failure"
	// SPDBSuccessGetReadRecord defines the metrics label of successfully get read record
	SPDBSuccessGetReadRecord = "get_read_record_success"
	// SPDBFailureGetReadRecord defines the metrics label of unsuccessfully get read record
	SPDBFailureGetReadRecord = "get_read_record_failure"
	// SPDBSuccessGetBucketReadRecord defines the metrics label of successfully get bucket read record
	SPDBSuccessGetBucketReadRecord = "get_bucket_read_record_success"
	// SPDBFailureGetBucketReadRecord defines the metrics label of unsuccessfully get bucket read record
	SPDBFailureGetBucketReadRecord = "get_bucket_read_record_failure"
	// SPDBSuccessGetObjectReadRecord defines the metrics label of successfully get object read record
	SPDBSuccessGetObjectReadRecord = "get_object_read_record_success"
	// SPDBFailureGetObjectReadRecord defines the metrics label of unsuccessfully get object read record
	SPDBFailureGetObjectReadRecord = "get_object_read_record_failure"
	// SPDBSuccessGetUserReadRecord defines the metrics label of successfully get user read record
	SPDBSuccessGetUserReadRecord = "get_user_read_record_success"
	// SPDBFailureGetUserReadRecord defines the metrics label of unsuccessfully get user read record
	SPDBFailureGetUserReadRecord = "get_user_read_record_failure"
)

const metaDeleteLimit = 100

// CheckQuotaAndAddReadRecord check current quota, and add read record
func (s *SpDBImpl) CheckQuotaAndAddReadRecord(record *corespdb.ReadRecord, quota *corespdb.BucketQuota) (err error) {
	startTime := time.Now()
	defer func() {
		if err != nil {
			metrics.SPDBCounter.WithLabelValues(SPDBFailureCheckQuotaAndAddReadRecord).Inc()
			metrics.SPDBTime.WithLabelValues(SPDBFailureCheckQuotaAndAddReadRecord).Observe(
				time.Since(startTime).Seconds())
			return
		}
		metrics.SPDBCounter.WithLabelValues(SPDBSuccessCheckQuotaAndAddReadRecord).Inc()
		metrics.SPDBTime.WithLabelValues(SPDBSuccessCheckQuotaAndAddReadRecord).Observe(
			time.Since(startTime).Seconds())
	}()

	err = s.updateConsumedQuota(record, quota)
	if err != nil {
		log.Errorw("failed to commit the transaction of updating bucketTraffic table, ", "error", err)
		return err
	}

	return addReadRecord(s.db, record)
}

func addReadRecord(db *gorm.DB, record *corespdb.ReadRecord) error {
	insertReadRecord := &ReadRecordTable{
		BucketID:        record.BucketID,
		ObjectID:        record.ObjectID,
		UserAddress:     record.UserAddress,
		ReadTimestampUs: record.ReadTimestampUs,
		BucketName:      record.BucketName,
		ObjectName:      record.ObjectName,
		ReadSize:        record.ReadSize,
	}
	result := db.Create(insertReadRecord)
	if result.Error != nil || result.RowsAffected != 1 {
		return fmt.Errorf("failed to insert read record table: %s", result.Error)
	}
	return nil
}

// getUpdatedConsumedQuota compute the updated quota of traffic table by the incoming read cost and the newest record.
// it returns the updated consumed free quota,consumed charged quota and remained free quota
func getUpdatedConsumedQuotaV2(recordQuotaCost, freeQuotaRemain, consumeFreeQuota, consumeChargedQuota, chargedQuota, monthlyFreeQuotaRemain, consumeMonthlyFreeQuota uint64) (uint64, uint64, uint64, uint64, uint64, error) {
	log.Debugw("quota info", "freeQuotaRemain", freeQuotaRemain, "consumeFreeQuota", consumeFreeQuota, "consumeChargedQuota", consumeChargedQuota, "chargedQuota", chargedQuota, "monthlyFreeQuotaRemain", monthlyFreeQuotaRemain, "consumeMonthlyFreeQuota", consumeMonthlyFreeQuota)
	chargedQuotaRemain := uint64(0)
	if chargedQuota > consumeChargedQuota {
		chargedQuotaRemain = chargedQuota - consumeChargedQuota
	}
	if chargedQuotaRemain >= recordQuotaCost {
		consumeChargedQuota += recordQuotaCost
		return consumeFreeQuota, consumeChargedQuota, consumeMonthlyFreeQuota, freeQuotaRemain, monthlyFreeQuotaRemain, nil
	}
	if chargedQuotaRemain > 0 {
		consumeChargedQuota += chargedQuotaRemain
		recordQuotaCost -= chargedQuotaRemain
	}

	if monthlyFreeQuotaRemain >= recordQuotaCost {
		consumeMonthlyFreeQuota += recordQuotaCost
		monthlyFreeQuotaRemain -= recordQuotaCost
		return consumeFreeQuota, consumeChargedQuota, consumeMonthlyFreeQuota, freeQuotaRemain, monthlyFreeQuotaRemain, nil
	}

	if monthlyFreeQuotaRemain > 0 {
		consumeMonthlyFreeQuota += monthlyFreeQuotaRemain
		recordQuotaCost -= monthlyFreeQuotaRemain
		monthlyFreeQuotaRemain = 0
	}

	if freeQuotaRemain >= recordQuotaCost {
		freeQuotaRemain -= recordQuotaCost
		consumeFreeQuota += recordQuotaCost
		return consumeFreeQuota, consumeChargedQuota, consumeMonthlyFreeQuota, freeQuotaRemain, monthlyFreeQuotaRemain, nil
	}

	return 0, 0, 0, 0, 0, ErrCheckQuotaEnough
}

// updateConsumedQuota update the consumed quota of BucketTraffic table in the transaction way
func (s *SpDBImpl) updateConsumedQuota(record *corespdb.ReadRecord, quota *corespdb.BucketQuota) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		return consumeQuota(tx, TimestampYearMonth(record.ReadTimestampUs), record, quota)
	})
	if err != nil {
		log.CtxErrorw(context.Background(), "updated quota transaction fail", "error", err)
	}
	return err
}

// consumeQuota does what updateConsumedQuota does to the traffic db, in the transaction tx, to the traffic of the month.
func consumeQuota(tx *gorm.DB, yearMonth string, record *corespdb.ReadRecord, quota *corespdb.BucketQuota) error {
	var bucketTraffic BucketTrafficTable
	var err error
	if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("bucket_id = ? and month = ?", record.BucketID, yearMonth).First(&bucketTraffic).Error; err != nil {
		return fmt.Errorf("failed to query bucket traffic table: %v", err)
	}

	// if charged quota changed, update the new value
	if bucketTraffic.ChargedQuotaSize != quota.ChargedQuotaSize {
		result := tx.Model(&bucketTraffic).
			Updates(BucketTrafficTable{
				ChargedQuotaSize: quota.ChargedQuotaSize,
				ModifiedTime:     time.Now(),
			})

		if result.Error != nil {
			return fmt.Errorf("failed to update bucket traffic table: %s", result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("update traffic of %s has affected more than one rows %d, "+
				"update charged quota %d", bucketTraffic.BucketName, result.RowsAffected, quota.ChargedQuotaSize)
		}
		log.CtxDebugw(context.Background(), "updated quota", "charged quota", quota.ChargedQuotaSize)
	}

	// compute the new consumed quota size to be updated by the newest record and the read cost size
	updatedConsumedFreeQuota, updatedConsumedChargedQuota, updatedConsumedMonthlyFreeQuota, updatedRemainedFreeQuota, updatedRemainedMonthlyFreeQuota, err := getUpdatedConsumedQuotaV2(record.ReadSize,
		bucketTraffic.FreeQuotaSize, bucketTraffic.FreeQuotaConsumedSize,
		bucketTraffic.ReadConsumedSize, quota.ChargedQuotaSize, bucketTraffic.MonthlyQuotaSize, bucketTraffic.MonthlyFreeQuotaConsumedSize)
	if err != nil {
		return err
	}

	// it is needed to add select items if you need to update a value to zero in gorm db
	err = tx.Model(&bucketTraffic).
		Select("read_consumed_size", "free_quota_consumed_size", "free_quota_size", "monthly_free_quota_consumed_size", "monthly_quota_size", "modified_time").Updates(BucketTrafficTable{
		ReadConsumedSize:             updatedConsumedChargedQuota,
		FreeQuotaConsumedSize:        updatedConsumedFreeQuota,
		FreeQuotaSize:                updatedRemainedFreeQuota,
		MonthlyFreeQuotaConsumedSize: updatedConsumedMonthlyFreeQuota,
		MonthlyQuotaSize:             updatedRemainedMonthlyFreeQuota,
		ModifiedTime:                 time.Now(),
	}).Error
	if err != nil {
		return fmt.Errorf("failed to update bucket traffic table: %v", err)
	}

	return nil
}

// lockTraffic locks the oldest traffic of a bucket until the end of the transaction. The transactions that add a month or
// give quota back call it first, so they take turns: the next one sees a month that this one adds.
func lockTraffic(tx *gorm.DB, bucketID uint64) error {
	var oldest BucketTrafficTable
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("bucket_id = ?", bucketID).Order("month").Take(&oldest).Error
}

// lockLatestTraffic reads the traffic of the newest month of a bucket into traffic, and locks it like lockTraffic.
func lockLatestTraffic(tx *gorm.DB, bucketID uint64, traffic *BucketTrafficTable) error {
	if err := lockTraffic(tx, bucketID); err != nil {
		return err
	}
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("bucket_id = ?", bucketID).Order("month DESC").Take(traffic).Error
}

// returnQuotaOfAnEarlierMonth gives quota that a bucket has consumed in an earlier month back to latest, its newest
// traffic, locked with lockLatestTraffic, and returns how much. The charged quota and the monthly free quota of that month
// are over, so only free quota goes back, at most what the bucket has consumed of it in that month.
func returnQuotaOfAnEarlierMonth(tx *gorm.DB, latest *BucketTrafficTable, month string, quota uint64) (uint64, error) {
	var traffic BucketTrafficTable
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("bucket_id = ? and month = ?", latest.BucketID, month).Take(&traffic).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if quota = min(quota, traffic.FreeQuotaConsumedSize); quota == 0 {
		return 0, nil
	}
	err = tx.Model(&traffic).Select("free_quota_consumed_size", "modified_time").
		Updates(BucketTrafficTable{FreeQuotaConsumedSize: traffic.FreeQuotaConsumedSize - quota, ModifiedTime: time.Now()}).Error
	if err != nil {
		return 0, err
	}
	return quota, tx.Model(latest).Updates(BucketTrafficTable{FreeQuotaSize: latest.FreeQuotaSize + quota, ModifiedTime: time.Now()}).Error
}

// InitBucketTraffic init the bucket traffic table
func (s *SpDBImpl) InitBucketTraffic(record *corespdb.ReadRecord, quota *corespdb.BucketQuota) error {
	bucketID := record.BucketID
	bucketName := record.BucketName
	yearMonth := TimestampYearMonth(record.ReadTimestampUs)
	// if not created, init the bucket id in transaction
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var insertBucketTraffic *BucketTrafficTable
		var bucketTraffic BucketTrafficTable
		result := tx.Where("bucket_id = ?", bucketID).First(&bucketTraffic)
		if result.Error != nil {
			if !errors.Is(result.Error, gorm.ErrRecordNotFound) {
				return result.Error
			} else {
				// If the record of this bucket id does not exist, then the free quota consumed is initialized to 0
				insertBucketTraffic = &BucketTrafficTable{
					BucketID:                     bucketID,
					Month:                        yearMonth,
					FreeQuotaSize:                quota.FreeQuotaSize,
					FreeQuotaConsumedSize:        0,
					BucketName:                   bucketName,
					ReadConsumedSize:             0,
					ChargedQuotaSize:             quota.ChargedQuotaSize,
					MonthlyQuotaSize:             quota.MonthlyFreeQuotaSize,
					MonthlyFreeQuotaConsumedSize: 0,
					ModifiedTime:                 time.Now(),
				}
			}
		} else {
			// If the record of this bucket id already exist, then read the record of the newest month
			// and use the free quota consumed of this record to init free quota item
			var newestTraffic BucketTrafficTable
			if queryErr := lockLatestTraffic(tx, bucketID, &newestTraffic); queryErr != nil {
				return queryErr
			}

			insertBucketTraffic = &BucketTrafficTable{
				BucketID:                     bucketID,
				Month:                        yearMonth,
				FreeQuotaSize:                newestTraffic.FreeQuotaSize,
				FreeQuotaConsumedSize:        0,
				BucketName:                   bucketName,
				ReadConsumedSize:             0,
				ChargedQuotaSize:             quota.ChargedQuotaSize,
				MonthlyQuotaSize:             quota.MonthlyFreeQuotaSize,
				MonthlyFreeQuotaConsumedSize: 0,
				ModifiedTime:                 time.Now(),
			}
		}
		result = tx.Create(insertBucketTraffic)
		if result.Error != nil && MysqlErrCode(result.Error) != ErrDuplicateEntryCode {
			return fmt.Errorf("failed to create bucket traffic table: %s", result.Error)
		}

		return nil
	})
	if err != nil {
		log.CtxErrorw(context.Background(), "init traffic table error ", "bucket name", bucketName, "error", err)
	}
	return err
}

// GetBucketTraffic return bucket traffic info by the year and month info
// year_month is the query bucket quota's month, like "2023-03"
func (s *SpDBImpl) GetBucketTraffic(bucketID uint64, yearMonth string) (traffic *corespdb.BucketTraffic, err error) {
	var (
		result      *gorm.DB
		queryReturn BucketTrafficTable
	)

	startTime := time.Now()
	defer func() {
		if err != nil {
			metrics.SPDBCounter.WithLabelValues(SPDBFailureGetBucketTraffic).Inc()
			metrics.SPDBTime.WithLabelValues(SPDBFailureGetBucketTraffic).Observe(
				time.Since(startTime).Seconds())
			return
		}
		metrics.SPDBCounter.WithLabelValues(SPDBSuccessGetBucketTraffic).Inc()
		metrics.SPDBTime.WithLabelValues(SPDBSuccessGetBucketTraffic).Observe(
			time.Since(startTime).Seconds())
	}()

	result = s.db.Where("bucket_id = ? and month = ?", bucketID, yearMonth).First(&queryReturn)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		err = result.Error
		return nil, err
	}
	if result.Error != nil {
		err = fmt.Errorf("failed to query bucket traffic table: %s", result.Error)
		return nil, err
	}

	return &corespdb.BucketTraffic{
		BucketID:                     queryReturn.BucketID,
		YearMonth:                    queryReturn.Month,
		FreeQuotaSize:                queryReturn.FreeQuotaSize,
		FreeQuotaConsumedSize:        queryReturn.FreeQuotaConsumedSize,
		BucketName:                   queryReturn.BucketName,
		ReadConsumedSize:             queryReturn.ReadConsumedSize,
		ChargedQuotaSize:             queryReturn.ChargedQuotaSize,
		MonthlyFreeQuotaConsumedSize: queryReturn.MonthlyFreeQuotaConsumedSize,
		MonthlyFreeQuotaSize:         queryReturn.MonthlyQuotaSize,
		ModifyTime:                   queryReturn.ModifiedTime.Unix(),
	}, nil
}

// ListBucketTraffic return bucket traffic info by the year and month info
// year_month is the query bucket quota's month, like "2023-03"
// Support paging query
func (s *SpDBImpl) ListBucketTraffic(yearMonth string, offset, limit int) (traffics []*corespdb.BucketTraffic, err error) {
	var (
		dbResult *gorm.DB
		result   []BucketTrafficTable
	)

	startTime := time.Now()
	defer func() {
		if err != nil {
			metrics.SPDBCounter.WithLabelValues(SPDBFailureGetBucketTraffic).Inc()
			metrics.SPDBTime.WithLabelValues(SPDBFailureGetBucketTraffic).Observe(
				time.Since(startTime).Seconds())
			return
		}
		metrics.SPDBCounter.WithLabelValues(SPDBSuccessGetBucketTraffic).Inc()
		metrics.SPDBTime.WithLabelValues(SPDBSuccessGetBucketTraffic).Observe(
			time.Since(startTime).Seconds())
	}()

	dbResult = s.db.Where("month = ?", yearMonth).Offset(offset).Limit(limit).Find(&result)
	if errors.Is(dbResult.Error, gorm.ErrRecordNotFound) {
		err = dbResult.Error
		return nil, err
	}
	if dbResult.Error != nil {
		err = fmt.Errorf("failed to query bucket traffic table: %s", dbResult.Error)
		return nil, err
	}

	for _, res := range result {
		traffics = append(traffics, &corespdb.BucketTraffic{
			BucketID:                     res.BucketID,
			YearMonth:                    res.Month,
			FreeQuotaSize:                res.FreeQuotaSize,
			FreeQuotaConsumedSize:        res.FreeQuotaConsumedSize,
			BucketName:                   res.BucketName,
			ReadConsumedSize:             res.ReadConsumedSize,
			ChargedQuotaSize:             res.ChargedQuotaSize,
			MonthlyFreeQuotaConsumedSize: res.MonthlyFreeQuotaConsumedSize,
			MonthlyFreeQuotaSize:         res.MonthlyQuotaSize,
			ModifyTime:                   res.ModifiedTime.Unix(),
		})
	}
	return
}

func (s *SpDBImpl) GetBucketTrafficCount(yearMonth string) (count int64, err error) {
	var dbResult *gorm.DB

	startTime := time.Now()
	defer func() {
		if err != nil {
			metrics.SPDBCounter.WithLabelValues(SPDBFailureGetBucketTraffic).Inc()
			metrics.SPDBTime.WithLabelValues(SPDBFailureGetBucketTraffic).Observe(
				time.Since(startTime).Seconds())
			return
		}
		metrics.SPDBCounter.WithLabelValues(SPDBSuccessGetBucketTraffic).Inc()
		metrics.SPDBTime.WithLabelValues(SPDBSuccessGetBucketTraffic).Observe(
			time.Since(startTime).Seconds())
	}()

	dbResult = s.db.Model(&BucketTrafficTable{}).Where("month = ?", yearMonth).Count(&count)
	if dbResult.Error != nil {
		err = fmt.Errorf("failed to query bucket traffic table: %s", dbResult.Error)
		return 0, err
	}
	return
}

// UpdateExtraQuota update the read consumed quota and free consumed quota in traffic db with the extra quota
func (s *SpDBImpl) UpdateExtraQuota(bucketID, extraQuota uint64, yearMonth string) error {
	log.CtxErrorw(context.Background(), "begin to update extra quota for traffic db", "extra quota", extraQuota)
	err := s.db.Transaction(extraQuotaUpdate(bucketID, extraQuota, yearMonth))
	if err != nil {
		log.CtxErrorw(context.Background(), "failed to update the table by extra quota ", "bucket id", bucketID, "error", err)
	}

	return err
}

// extraQuotaUpdate returns what UpdateExtraQuota does to the traffic db, to run in a transaction.
func extraQuotaUpdate(bucketID, extraQuota uint64, yearMonth string) func(tx *gorm.DB) error {
	return func(tx *gorm.DB) error {
		var bucketTraffic BucketTrafficTable
		var err error
		yearMonthOfNow := TimestampYearMonth(GetCurrentTimestampUs())

		// In most cases, the month of extra quota compensation should be the same as the current month,
		// if not, the current month is the next month of the compensation month: the quota was consumed at the last second of
		// August, for example, and comes back in September
		if IsNextMonth(yearMonthOfNow, yearMonth) {
			if err = lockLatestTraffic(tx, bucketID, &bucketTraffic); err != nil {
				return fmt.Errorf("failed to lock the bucket traffic: %v", err)
			}
			if _, err = returnQuotaOfAnEarlierMonth(tx, &bucketTraffic, yearMonth, extraQuota); err != nil {
				return fmt.Errorf("failed to return quota of the last month: %v", err)
			}
			return nil
		}
		if yearMonthOfNow != yearMonth {
			return fmt.Errorf("the month of record of traffic table is invalid %s", yearMonth)
		}
		if err = lockTraffic(tx, bucketID); err != nil {
			return fmt.Errorf("failed to lock the bucket traffic: %v", err)
		}
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("bucket_id = ? and month = ?", bucketID, yearMonth).First(&bucketTraffic).Error; err != nil {
			return fmt.Errorf("failed to query bucket traffic table: %v", err)
		}

		log.CtxDebugw(context.Background(), "updated read consumed quota with extra quota:", "month", yearMonth, "consumed:", bucketTraffic.ReadConsumedSize,
			"remained free quota", bucketTraffic.FreeQuotaSize, "extra", extraQuota)
		if err = returnConsumedQuota(tx, &bucketTraffic, extraQuota); err != nil {
			return fmt.Errorf("failed to update bucket traffic table: %v", err)
		}
		return nil
	}
}

// returnConsumedQuota takes extraQuota off the quota that is consumed in the month of bucketTraffic, a locked row.
func returnConsumedQuota(tx *gorm.DB, bucketTraffic *BucketTrafficTable, extraQuota uint64) error {
	consumedFreeQuota := bucketTraffic.FreeQuotaConsumedSize
	remainedFreeQuota := bucketTraffic.FreeQuotaSize
	consumedChargeQuota := bucketTraffic.ReadConsumedSize
	consumedMonthlyFreeQuota := bucketTraffic.MonthlyFreeQuotaConsumedSize
	monthlyFreeQuotaRemain := bucketTraffic.MonthlyQuotaSize
	log.Debugw("quota info", "consumedFreeQuota", consumedFreeQuota, "remainedFreeQuota", remainedFreeQuota, "consumedChargeQuota", consumedChargeQuota, "consumedMonthlyFreeQuota", consumedMonthlyFreeQuota, "monthlyFreeQuotaRemain", monthlyFreeQuotaRemain)
	// The priority of compensation is chargeQuota > monthlyFreeQuota > freeQuota
	// ChargeQuota
	if consumedChargeQuota >= extraQuota {
		consumedChargeQuota -= extraQuota
		extraQuota = 0
	} else if consumedChargeQuota > 0 {
		extraQuota -= consumedChargeQuota
		consumedChargeQuota = 0
	}
	// MonthlyFreeQuota
	if extraQuota > 0 && consumedMonthlyFreeQuota >= extraQuota {
		consumedMonthlyFreeQuota -= extraQuota
		monthlyFreeQuotaRemain += extraQuota
		extraQuota = 0
	} else if extraQuota > 0 && consumedMonthlyFreeQuota > 0 {
		extraQuota -= consumedMonthlyFreeQuota
		monthlyFreeQuotaRemain += consumedMonthlyFreeQuota
		consumedMonthlyFreeQuota = 0
	}
	// FreeQuota - last tier of the waterfall, so cap the refund at what was
	// actually consumed the same way the two tiers above do, instead of
	// crediting the full (possibly larger) extraQuota unconditionally: that
	// would underflow consumedFreeQuota (a uint64) and over-credit
	// remainedFreeQuota, the balance migrate_handler.go's quota check reads.
	if extraQuota > 0 && consumedFreeQuota >= extraQuota {
		consumedFreeQuota -= extraQuota
		remainedFreeQuota += extraQuota
	} else if extraQuota > 0 && consumedFreeQuota > 0 {
		remainedFreeQuota += consumedFreeQuota
		consumedFreeQuota = 0
	}
	log.Debugw("quota info", "consumedFreeQuota", consumedFreeQuota, "remainedFreeQuota", remainedFreeQuota, "consumedChargeQuota", consumedChargeQuota, "consumedMonthlyFreeQuota", consumedMonthlyFreeQuota, "monthlyFreeQuotaRemain", monthlyFreeQuotaRemain)
	return tx.Model(bucketTraffic).
		Select("read_consumed_size", "free_quota_consumed_size", "monthly_free_quota_consumed_size", "free_quota_size", "monthly_quota_size", "modified_time").Updates(BucketTrafficTable{
		ReadConsumedSize:             consumedChargeQuota,
		FreeQuotaConsumedSize:        consumedFreeQuota,
		MonthlyFreeQuotaConsumedSize: consumedMonthlyFreeQuota,
		FreeQuotaSize:                remainedFreeQuota,
		MonthlyQuotaSize:             monthlyFreeQuotaRemain,
		ModifiedTime:                 time.Now(),
	}).Error
}

// GetLatestBucketTraffic return the latest bucket traffic info of the bucket
func (s *SpDBImpl) GetLatestBucketTraffic(bucketID uint64) (traffic *corespdb.BucketTraffic, err error) {
	var (
		result      *gorm.DB
		queryReturn BucketTrafficTable
	)

	startTime := time.Now()
	defer func() {
		if err != nil {
			metrics.SPDBCounter.WithLabelValues(SPDBFailureGetBucketTraffic).Inc()
			metrics.SPDBTime.WithLabelValues(SPDBFailureGetBucketTraffic).Observe(
				time.Since(startTime).Seconds())
			return
		}
		metrics.SPDBCounter.WithLabelValues(SPDBSuccessGetBucketTraffic).Inc()
		metrics.SPDBTime.WithLabelValues(SPDBSuccessGetBucketTraffic).Observe(
			time.Since(startTime).Seconds())
	}()

	result = s.db.Where("bucket_id = ?", bucketID).Order("month DESC").Limit(1).First(&queryReturn)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		err = result.Error
		return nil, err
	}
	if result.Error != nil {
		err = fmt.Errorf("failed to query bucket traffic table: %s", result.Error)
		return nil, err
	}

	return &corespdb.BucketTraffic{
		BucketID:              queryReturn.BucketID,
		YearMonth:             queryReturn.Month,
		FreeQuotaSize:         queryReturn.FreeQuotaSize,
		FreeQuotaConsumedSize: queryReturn.FreeQuotaConsumedSize,
		BucketName:            queryReturn.BucketName,
		ReadConsumedSize:      queryReturn.ReadConsumedSize,
		ChargedQuotaSize:      queryReturn.ChargedQuotaSize,
		ModifyTime:            queryReturn.ModifiedTime.Unix(),
	}, nil
}

// UpdateBucketTraffic update the bucket traffic in traffic db with the new traffic
func (s *SpDBImpl) UpdateBucketTraffic(bucketID uint64, update *corespdb.BucketTraffic) (err error) {
	// Read and write in the same transaction, with the read row-locked: without
	// this, two concurrent callers (e.g. a retried bucket-migration quota sync)
	// can both read the same pre-update row, decide needInsert the same way, and
	// race each other's write - matching UpdateExtraQuota's pattern above.
	return s.db.Transaction(func(tx *gorm.DB) error {
		var (
			result      *gorm.DB
			queryReturn BucketTrafficTable
			needInsert  = false
		)

		result = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("bucket_id = ? and month = ?", bucketID, update.YearMonth).First(&queryReturn)

		if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return result.Error
		}
		if result.Error != nil {
			needInsert = errors.Is(result.Error, gorm.ErrRecordNotFound)
		}

		updateRecord := &BucketTrafficTable{
			BucketID:              update.BucketID,
			Month:                 update.YearMonth,
			FreeQuotaSize:         update.FreeQuotaSize,
			FreeQuotaConsumedSize: update.FreeQuotaConsumedSize,
			BucketName:            update.BucketName,
			ReadConsumedSize:      update.ReadConsumedSize,
			ChargedQuotaSize:      update.ChargedQuotaSize,
			ModifiedTime:          time.Now(),
		}

		if needInsert {
			result = tx.Create(updateRecord)
			if result.Error != nil || result.RowsAffected != 1 {
				return fmt.Errorf("failed to insert record in bucket traffic table: %s", result.Error)
			}
		} else { // update
			result = tx.Model(&BucketTrafficTable{}).
				Where("bucket_id = ? and month = ?", bucketID, update.YearMonth).Updates(updateRecord)
			if result.Error != nil {
				return fmt.Errorf("failed to update record in bucket traffic table: %s", result.Error)
			}
		}
		return nil
	})
}

// DeleteExpiredBucketTraffic deletes traffic of the months before yearMonth, at most metaDeleteLimit rows. It keeps the
// month of an open pre-deduction, whose quota can still come back.
func (s *SpDBImpl) DeleteExpiredBucketTraffic(yearMonth string) (err error) {
	var bucketTraffic []BucketTrafficTable
	preDeducted := s.db.Model(&MigrateBucketProgressTable{}).Select("1").
		Where("migrate_bucket_progress.bucket_id = bucket_traffic.bucket_id AND pre_deducted_month = month AND migration_state = ?", preDeductedState)
	err = s.db.Where("month < ? AND NOT EXISTS (?)", yearMonth, preDeducted).Limit(metaDeleteLimit).Find(&bucketTraffic).Error
	if err == nil && len(bucketTraffic) > 0 {
		// by key only: the statement must not lock a migrate progress after the traffic
		err = s.db.Delete(&bucketTraffic).Error
	}
	if err != nil {
		return fmt.Errorf("failed to delete bucket traffic record in bucket traffic table: %s, year_month:%s", err, yearMonth)
	}
	return nil
}

// GetReadRecord return record list by time range
func (s *SpDBImpl) GetReadRecord(timeRange *corespdb.TrafficTimeRange) (records []*corespdb.ReadRecord, err error) {
	var (
		result       *gorm.DB
		queryReturns []ReadRecordTable
	)
	startTime := time.Now()
	defer func() {
		if err != nil {
			metrics.SPDBCounter.WithLabelValues(SPDBFailureGetReadRecord).Inc()
			metrics.SPDBTime.WithLabelValues(SPDBFailureGetReadRecord).Observe(
				time.Since(startTime).Seconds())
			return
		}
		metrics.SPDBCounter.WithLabelValues(SPDBSuccessGetReadRecord).Inc()
		metrics.SPDBTime.WithLabelValues(SPDBSuccessGetReadRecord).Observe(
			time.Since(startTime).Seconds())
	}()

	if timeRange.LimitNum <= 0 {
		result = s.db.Where("read_timestamp_us >= ? and read_timestamp_us < ?", timeRange.StartTimestampUs, timeRange.EndTimestampUs).
			Find(&queryReturns)
	} else {
		result = s.db.Where("read_timestamp_us >= ? and read_timestamp_us < ?", timeRange.StartTimestampUs, timeRange.EndTimestampUs).
			Limit(timeRange.LimitNum).Find(&queryReturns)
	}
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		err = result.Error
		return nil, err
	}
	if result.Error != nil {
		err = fmt.Errorf("failed to read record table: %s", result.Error)
		return records, err
	}
	for _, record := range queryReturns {
		records = append(records, &corespdb.ReadRecord{
			BucketID:        record.BucketID,
			ObjectID:        record.ObjectID,
			UserAddress:     record.UserAddress,
			BucketName:      record.BucketName,
			ObjectName:      record.ObjectName,
			ReadSize:        record.ReadSize,
			ReadTimestampUs: record.ReadTimestampUs,
		})
	}
	return records, nil
}

// GetBucketReadRecord return bucket record list by time range
func (s *SpDBImpl) GetBucketReadRecord(bucketID uint64, timeRange *corespdb.TrafficTimeRange) (records []*corespdb.ReadRecord, err error) {
	var (
		result       *gorm.DB
		queryReturns []ReadRecordTable
	)
	startTime := time.Now()
	defer func() {
		if err != nil {
			metrics.SPDBCounter.WithLabelValues(SPDBFailureGetBucketReadRecord).Inc()
			return
		}
		metrics.SPDBCounter.WithLabelValues(SPDBSuccessGetBucketReadRecord).Inc()
		metrics.SPDBTime.WithLabelValues(SPDBSuccessGetBucketReadRecord).Observe(
			time.Since(startTime).Seconds())
	}()

	if timeRange.LimitNum <= 0 {
		result = s.db.Where("read_timestamp_us >= ? and read_timestamp_us < ? and bucket_id = ?",
			timeRange.StartTimestampUs, timeRange.EndTimestampUs, bucketID).
			Order("read_timestamp_us ASC").Limit(100).Find(&queryReturns)
	} else {
		result = s.db.Where("read_timestamp_us >= ? and read_timestamp_us < ? and bucket_id = ?",
			timeRange.StartTimestampUs, timeRange.EndTimestampUs, bucketID).
			Order("read_timestamp_us ASC").Limit(timeRange.LimitNum).Find(&queryReturns)
	}
	if result.Error != nil {
		err = fmt.Errorf("failed to query read record table: %s", result.Error)
		return records, err
	}
	for _, record := range queryReturns {
		records = append(records, &corespdb.ReadRecord{
			BucketID:        record.BucketID,
			ObjectID:        record.ObjectID,
			UserAddress:     record.UserAddress,
			BucketName:      record.BucketName,
			ObjectName:      record.ObjectName,
			ReadSize:        record.ReadSize,
			ReadTimestampUs: record.ReadTimestampUs,
		})
	}
	return records, nil
}

// GetObjectReadRecord return object record list by time range
func (s *SpDBImpl) GetObjectReadRecord(objectID uint64, timeRange *corespdb.TrafficTimeRange) (records []*corespdb.ReadRecord, err error) {
	var (
		result       *gorm.DB
		queryReturns []ReadRecordTable
	)
	startTime := time.Now()
	defer func() {
		if err != nil {
			metrics.SPDBCounter.WithLabelValues(SPDBFailureGetObjectReadRecord).Inc()
			return
		}
		metrics.SPDBCounter.WithLabelValues(SPDBSuccessGetObjectReadRecord).Inc()
		metrics.SPDBTime.WithLabelValues(SPDBSuccessGetObjectReadRecord).Observe(
			time.Since(startTime).Seconds())
	}()

	if timeRange.LimitNum <= 0 {
		result = s.db.Where("read_timestamp_us >= ? and read_timestamp_us < ? and object_id = ?",
			timeRange.StartTimestampUs, timeRange.EndTimestampUs, objectID).
			Order("read_timestamp_us ASC").Limit(100).Find(&queryReturns)
	} else {
		result = s.db.Where("read_timestamp_us >= ? and read_timestamp_us < ? and object_id = ?",
			timeRange.StartTimestampUs, timeRange.EndTimestampUs, objectID).
			Order("read_timestamp_us ASC").Limit(timeRange.LimitNum).Find(&queryReturns)
	}
	if result.Error != nil {
		err = fmt.Errorf("failed to query read record table: %s", result.Error)
		return records, err
	}
	for _, record := range queryReturns {
		records = append(records, &corespdb.ReadRecord{
			BucketID:        record.BucketID,
			ObjectID:        record.ObjectID,
			UserAddress:     record.UserAddress,
			BucketName:      record.BucketName,
			ObjectName:      record.ObjectName,
			ReadSize:        record.ReadSize,
			ReadTimestampUs: record.ReadTimestampUs,
		})
	}
	return records, nil
}

// GetUserReadRecord return user record list by time range
func (s *SpDBImpl) GetUserReadRecord(userAddress string, timeRange *corespdb.TrafficTimeRange) (records []*corespdb.ReadRecord, err error) {
	var (
		result       *gorm.DB
		queryReturns []ReadRecordTable
	)
	startTime := time.Now()
	defer func() {
		if err != nil {
			metrics.SPDBCounter.WithLabelValues(SPDBFailureGetUserReadRecord).Inc()
			return
		}
		metrics.SPDBCounter.WithLabelValues(SPDBSuccessGetUserReadRecord).Inc()
		metrics.SPDBTime.WithLabelValues(SPDBSuccessGetUserReadRecord).Observe(
			time.Since(startTime).Seconds())
	}()

	if timeRange.LimitNum <= 0 {
		result = s.db.Where("read_timestamp_us >= ? and read_timestamp_us < ? and user_address = ?",
			timeRange.StartTimestampUs, timeRange.EndTimestampUs, userAddress).
			Find(&queryReturns)
	} else {
		result = s.db.Where("read_timestamp_us >= ? and read_timestamp_us < ? and user_address = ?",
			timeRange.StartTimestampUs, timeRange.EndTimestampUs, userAddress).
			Limit(timeRange.LimitNum).Find(&queryReturns)
	}
	if result.Error != nil {
		err = fmt.Errorf("failed to query read record table: %s", result.Error)
		return records, err
	}
	for _, record := range queryReturns {
		records = append(records, &corespdb.ReadRecord{
			BucketID:        record.BucketID,
			ObjectID:        record.ObjectID,
			UserAddress:     record.UserAddress,
			BucketName:      record.BucketName,
			ObjectName:      record.ObjectName,
			ReadSize:        record.ReadSize,
			ReadTimestampUs: record.ReadTimestampUs,
		})
	}
	return records, nil
}

// DeleteExpiredReadRecord delete all read record before ts(ts is UnixMicro)
func (s *SpDBImpl) DeleteExpiredReadRecord(ts, limit uint64) (err error) {
	var readRecords []ReadRecordTable
	result := s.db.Where("read_timestamp_us < ?", ts).Limit(int(limit)).Find(&readRecords).Delete(&readRecords)
	if result.Error != nil {
		return fmt.Errorf("failed to delete read record in read record table: %s, ts:%d", result.Error, ts)
	}
	return nil
}
