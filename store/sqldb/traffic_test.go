package sqldb

import (
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
)

const noRecordInTrafficErr = "failed to query bucket traffic table: record not found"

func TestSpDBImpl_CheckQuotaAndAddReadRecordSuccess1(t *testing.T) {
	newRecord := &corespdb.ReadRecord{
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        28,
		ReadTimestampUs: 2,
	}

	quota := &corespdb.BucketQuota{
		ChargedQuotaSize: 20,
		FreeQuotaSize:    10,
	}

	b := BucketTrafficTable{
		BucketID:                     2,
		BucketName:                   "mockBucketName",
		ReadConsumedSize:             0,
		FreeQuotaConsumedSize:        10,
		FreeQuotaSize:                25,
		ChargedQuotaSize:             30,
		MonthlyFreeQuotaConsumedSize: 0,
		MonthlyQuotaSize:             20,
		ModifiedTime:                 time.Now(),
	}

	yearMonth := TimestampYearMonth(b.ModifiedTime.Unix())
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "year_month", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time", "monthly_free_quota_consumed_size", "monthly_quota_size",
	}).AddRow(b.BucketID, yearMonth, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime, b.MonthlyFreeQuotaConsumedSize, b.MonthlyQuotaSize))

	mock.ExpectExec("UPDATE `bucket_traffic` SET `charged_quota_size`=?,`modified_time`=? WHERE `bucket_id` = ? ").
		WithArgs(20, sqlmock.AnyArg(), newRecord.BucketID).
		WillReturnResult(sqlmock.NewResult(1, 1))

	mock.ExpectExec("UPDATE `bucket_traffic` SET  `read_consumed_size`=?,`free_quota_consumed_size`=?,`monthly_free_quota_consumed_size`=?,`free_quota_size`=?,`monthly_quota_size`=?,`modified_time`=?  WHERE `bucket_id` = ? ").
		WithArgs(20, 10, 8, 25, 12, sqlmock.AnyArg(), newRecord.BucketID).
		WillReturnResult(sqlmock.NewResult(1, 1))

	mock.ExpectCommit()

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `read_record` (`bucket_id`,`object_id`,`user_address`,`read_timestamp_us`,`bucket_name`,`object_name`,`read_size`) VALUES (?,?,?,?,?,?,?)").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err := s.CheckQuotaAndAddReadRecord(newRecord, quota)
	assert.Nil(t, err)
}

func TestSpDBImpl_CheckQuotaAndAddReadRecordSuccess2(t *testing.T) {
	t.Log("Success case description: check quota, no error")
	record := &corespdb.ReadRecord{
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
		ReadTimestampUs: 1,
	}
	quota := &corespdb.BucketQuota{
		ChargedQuotaSize: 30,
		FreeQuotaSize:    30,
	}
	b := BucketTrafficTable{
		BucketID:                     2,
		BucketName:                   "mockBucketName",
		ReadConsumedSize:             29,
		FreeQuotaConsumedSize:        24,
		FreeQuotaSize:                25,
		ChargedQuotaSize:             30,
		MonthlyFreeQuotaConsumedSize: 0,
		MonthlyQuotaSize:             20,
		ModifiedTime:                 time.Now(),
	}

	yearMonth := TimestampYearMonth(b.ModifiedTime.Unix())
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "year_month", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time", "monthly_free_quota_consumed_size", "monthly_quota_size",
	}).AddRow(b.BucketID, yearMonth, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime, b.MonthlyFreeQuotaConsumedSize, b.MonthlyQuotaSize))

	mock.ExpectExec("UPDATE `bucket_traffic` SET `read_consumed_size`=?,`free_quota_consumed_size`=?,`monthly_free_quota_consumed_size`=?,`free_quota_size`=?,`monthly_quota_size`=?,`modified_time`=? WHERE `bucket_id` = ? ").
		WithArgs(30, 24, 0, 25, 20, sqlmock.AnyArg(), record.BucketID).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `read_record` (`bucket_id`,`object_id`,`user_address`,`read_timestamp_us`,`bucket_name`,`object_name`,`read_size`) VALUES (?,?,?,?,?,?,?)").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	err := s.CheckQuotaAndAddReadRecord(record, quota)
	assert.Nil(t, err)
}

func TestSpDBImpl_CheckQuotaAndAddReadRecordFailure1(t *testing.T) {
	t.Log("Failure case description: mock get bucket traffic returns error")
	record := &corespdb.ReadRecord{
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
		ReadTimestampUs: 1,
	}
	quota := &corespdb.BucketQuota{
		ChargedQuotaSize: 20,
		FreeQuotaSize:    10,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").
		WillReturnError(mockDBInternalError)
	err := s.CheckQuotaAndAddReadRecord(record, quota)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
}

func TestSpDBImpl_CheckQuotaAndAddReadRecordFailure2(t *testing.T) {
	t.Log("Failure case description: mock get bucket traffic no record")
	record := &corespdb.ReadRecord{
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
		ReadTimestampUs: 1,
	}
	quota := &corespdb.BucketQuota{
		ChargedQuotaSize: 20,
		FreeQuotaSize:    10,
	}
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WillReturnError(gorm.ErrRecordNotFound)

	err := s.CheckQuotaAndAddReadRecord(record, quota)
	assert.Contains(t, err.Error(), noRecordInTrafficErr)
}

func TestSpDBImpl_CheckQuotaAndAddReadRecordFailure3(t *testing.T) {
	t.Log("Failure case description: ChargedQuotaSize mock update bucket traffic table returns error")
	record := &corespdb.ReadRecord{
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
		ReadTimestampUs: 1,
	}
	quota := &corespdb.BucketQuota{
		ChargedQuotaSize: 20,
		FreeQuotaSize:    10,
	}
	b := BucketTrafficTable{
		BucketID:              2,
		BucketName:            "mockBucketName",
		ReadConsumedSize:      10,
		FreeQuotaConsumedSize: 100,
		FreeQuotaSize:         25,
		ChargedQuotaSize:      30,
		ModifiedTime:          time.Now(),
	}

	yearMonth := TimestampYearMonth(b.ModifiedTime.Unix())
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "year_month", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time",
	}).AddRow(b.BucketID, yearMonth, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime))

	mock.ExpectExec("UPDATE `bucket_traffic` SET `charged_quota_size`=?,`modified_time`=?  WHERE `bucket_id` = ?").
		WillReturnError(mockDBInternalError)
	mock.ExpectRollback()
	mock.ExpectCommit()
	err := s.CheckQuotaAndAddReadRecord(record, quota)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
}

func TestSpDBImpl_CheckQuotaAndAddReadRecordFailure4(t *testing.T) {
	t.Log("Failure case description:  mock update bucket traffic table returns error")
	record := &corespdb.ReadRecord{
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
		ReadTimestampUs: 1,
	}
	quota := &corespdb.BucketQuota{
		ChargedQuotaSize: 20,
		FreeQuotaSize:    10,
	}
	b := BucketTrafficTable{
		BucketID:              2,
		BucketName:            "mockBucketName",
		ReadConsumedSize:      10,
		FreeQuotaConsumedSize: 100,
		FreeQuotaSize:         25,
		ChargedQuotaSize:      30,
		ModifiedTime:          time.Now(),
	}
	yearMonth := TimestampYearMonth(b.ModifiedTime.Unix())
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "year_month", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time",
	}).AddRow(b.BucketID, yearMonth, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime))

	mock.ExpectExec("UPDATE `bucket_traffic` SET `charged_quota_size`=?,`modified_time`=? WHERE `bucket_id` = ?").
		WithArgs(20, sqlmock.AnyArg(), record.BucketID).
		WillReturnResult(sqlmock.NewResult(1, 1))

	mock.ExpectExec("UPDATE `bucket_traffic` SET `read_consumed_size`=?,`free_quota_consumed_size`=?,`monthly_free_quota_consumed_size`=?,`free_quota_size`=?,`monthly_quota_size`=?,`modified_time`=? WHERE `bucket_id` = ? ").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), record.BucketID).
		WillReturnError(mockDBInternalError)

	mock.ExpectRollback()
	mock.ExpectCommit()
	err := s.CheckQuotaAndAddReadRecord(record, quota)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
}

func TestSpDBImpl_CheckQuotaAndAddReadRecordFailure5(t *testing.T) {
	t.Log("Failure case description:  mock update bucket traffic table returns error")
	record := &corespdb.ReadRecord{
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
		ReadTimestampUs: 1,
	}
	quota := &corespdb.BucketQuota{
		ChargedQuotaSize: 20,
		FreeQuotaSize:    10,
	}
	b := BucketTrafficTable{
		BucketID:              2,
		BucketName:            "mockBucketName",
		ReadConsumedSize:      10,
		FreeQuotaConsumedSize: 100,
		FreeQuotaSize:         25,
		ChargedQuotaSize:      30,
		ModifiedTime:          time.Now(),
	}
	yearMonth := TimestampYearMonth(b.ModifiedTime.Unix())
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "year_month", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time",
	}).AddRow(b.BucketID, yearMonth, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime))

	mock.ExpectExec("UPDATE `bucket_traffic` SET `charged_quota_size`=?,`modified_time`=? WHERE `bucket_id` = ?").
		WithArgs(20, sqlmock.AnyArg(), record.BucketID).
		WillReturnResult(sqlmock.NewResult(1, 1))

	mock.ExpectExec("UPDATE `bucket_traffic` SET `read_consumed_size`=?,`free_quota_consumed_size`=?,`monthly_free_quota_consumed_size`=?,`free_quota_size`=?,`monthly_quota_size`=?,`modified_time`=? WHERE `bucket_id` = ? ").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), record.BucketID).
		WillReturnError(mockDBInternalError)

	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `read_record` (`bucket_id`,`object_id`,`user_address`,`read_timestamp_us`,`bucket_name`,`object_name`,`read_size`) VALUES (?,?,?,?,?,?,?)").
		WillReturnError(mockDBInternalError)
	mock.ExpectRollback()
	mock.ExpectCommit()
	err := s.CheckQuotaAndAddReadRecord(record, quota)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
}

func TestSpDBImpl_CheckQuotaAndAddReadRecordFailure6(t *testing.T) {
	t.Log("Failure case description: check quota not enough")
	record := &corespdb.ReadRecord{
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        25,
		ReadTimestampUs: 1,
	}
	quota := &corespdb.BucketQuota{
		ChargedQuotaSize: 20,
		FreeQuotaSize:    30,
	}
	b := BucketTrafficTable{
		BucketID:              2,
		BucketName:            "mockBucketName",
		ReadConsumedSize:      60,
		FreeQuotaConsumedSize: 25,
		FreeQuotaSize:         3,
		ChargedQuotaSize:      30,
		ModifiedTime:          time.Now(),
	}
	yearMonth := TimestampYearMonth(b.ModifiedTime.Unix())
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "year_month", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time",
	}).AddRow(b.BucketID, yearMonth, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime))

	mock.ExpectExec("UPDATE `bucket_traffic` SET `charged_quota_size`=?,`modified_time`=? WHERE `bucket_id` = ?").
		WithArgs(20, sqlmock.AnyArg(), record.BucketID).
		WillReturnResult(sqlmock.NewResult(1, 1))

	mock.ExpectExec("UPDATE `bucket_traffic` SET `read_consumed_size`=?,`free_quota_consumed_size`=?,`free_quota_size`=?,`modified_time`=? WHERE `bucket_id` = ? ").
		WithArgs(sqlmock.AnyArg(), 101, 24, sqlmock.AnyArg(), record.BucketID).
		WillReturnResult(sqlmock.NewResult(1, 1))

	mock.ExpectCommit()
	err := s.CheckQuotaAndAddReadRecord(record, quota)
	assert.Equal(t, ErrCheckQuotaEnough, err)
}

func TestSpDBImpl_CheckQuotaAndAddReadRecordFailure7(t *testing.T) {
	t.Log("Failure case description: ChargedQuotaSize mock update bucket traffic table returns error")
	record := &corespdb.ReadRecord{
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
		ReadTimestampUs: 1,
	}
	quota := &corespdb.BucketQuota{
		ChargedQuotaSize: 20,
		FreeQuotaSize:    10,
	}
	b := BucketTrafficTable{
		BucketID:              2,
		BucketName:            "mockBucketName",
		ReadConsumedSize:      10,
		FreeQuotaConsumedSize: 100,
		FreeQuotaSize:         25,
		ChargedQuotaSize:      30,
		ModifiedTime:          time.Now(),
	}
	yearMonth := TimestampYearMonth(b.ModifiedTime.Unix())
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "year_month", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time",
	}).AddRow(b.BucketID, yearMonth, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime))

	mock.ExpectExec("UPDATE `bucket_traffic` SET `charged_quota_size`=?,`modified_time`=?  WHERE `bucket_id` = ?").
		WithArgs(20, sqlmock.AnyArg(), record.BucketID).
		WillReturnResult(sqlmock.NewResult(2, 2))
	mock.ExpectRollback()
	mock.ExpectCommit()
	err := s.CheckQuotaAndAddReadRecord(record, quota)
	assert.Contains(t, err.Error(), "has affected more than one rows")
}

// expectTrafficLock is the lock of lockTraffic.
func expectTrafficLock(mock sqlmock.Sqlmock, bucketID uint64) {
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? ORDER BY month LIMIT 1 FOR UPDATE").WithArgs(bucketID).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_id"}).AddRow(bucketID))
}

func TestSpDBImpl_UpdateExtraQuotaSuccess(t *testing.T) {
	extraQuota := uint64(20)

	b := BucketTrafficTable{
		BucketID:                     2,
		BucketName:                   "mockBucketName",
		ReadConsumedSize:             10,
		FreeQuotaConsumedSize:        30,
		FreeQuotaSize:                0,
		ChargedQuotaSize:             10,
		MonthlyQuotaSize:             20,
		MonthlyFreeQuotaConsumedSize: 0,
		ModifiedTime:                 time.Now(),
	}

	yearMonth := TimestampYearMonth(b.ModifiedTime.Unix())
	s, mock := setupDB(t)

	mock.ExpectBegin()
	expectTrafficLock(mock, 2)
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "year_month", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time", "monthly_free_quota_consumed_size", "monthly_quota_size",
	}).AddRow(b.BucketID, yearMonth, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime, b.MonthlyFreeQuotaConsumedSize, b.MonthlyQuotaSize))

	mock.ExpectExec("UPDATE `bucket_traffic` SET `read_consumed_size`=?,`free_quota_consumed_size`=?,`monthly_free_quota_consumed_size`=?,`free_quota_size`=?,`monthly_quota_size`=?,`modified_time`=? WHERE `bucket_id` = ? ").
		WithArgs(0, 20, 0, 10, sqlmock.AnyArg(), sqlmock.AnyArg(), b.BucketID).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err := s.UpdateExtraQuota(b.BucketID, extraQuota, GetCurrentYearMonth())
	assert.Nil(t, err)
}

func TestSpDBImpl_UpdateExtraQuotaSuccess2(t *testing.T) {
	extraQuota := uint64(20)

	b := BucketTrafficTable{
		BucketID:                     2,
		BucketName:                   "mockBucketName",
		ReadConsumedSize:             10,
		FreeQuotaConsumedSize:        30,
		FreeQuotaSize:                10,
		ChargedQuotaSize:             0,
		MonthlyQuotaSize:             20,
		MonthlyFreeQuotaConsumedSize: 10,
		ModifiedTime:                 time.Now(),
	}

	yearMonth := TimestampYearMonth(b.ModifiedTime.Unix())
	s, mock := setupDB(t)

	mock.ExpectBegin()
	expectTrafficLock(mock, 2)
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "year_month", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time", "monthly_free_quota_consumed_size", "monthly_quota_size",
	}).AddRow(b.BucketID, yearMonth, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime, b.MonthlyFreeQuotaConsumedSize, b.MonthlyQuotaSize))

	mock.ExpectExec("UPDATE `bucket_traffic` SET `read_consumed_size`=?,`free_quota_consumed_size`=?,`monthly_free_quota_consumed_size`=?,`free_quota_size`=?,`monthly_quota_size`=?,`modified_time`=? WHERE `bucket_id` = ? ").
		WithArgs(0, 30, 0, 10, sqlmock.AnyArg(), sqlmock.AnyArg(), b.BucketID).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err := s.UpdateExtraQuota(b.BucketID, extraQuota, GetCurrentYearMonth())
	assert.Nil(t, err)
}

// A refund that arrives in a month without a row goes to the row of the last month, which the next row starts from.
func TestSpDBImpl_UpdateExtraQuotaOfTheLastMonth(t *testing.T) {
	thisMonth, err := time.Parse("2006-01", GetCurrentYearMonth())
	require.NoError(t, err)
	lastMonth := TimeToYearMonth(thisMonth.AddDate(0, -1, 0))
	s, mock := setupDB(t)
	mock.ExpectBegin()
	expectTrafficLock(mock, 2)
	lastRow := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"bucket_id", "month", "read_consumed_size", "free_quota_consumed_size", "free_quota_size"}).AddRow(2, lastMonth, 15, 30, 10)
	}
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? ORDER BY month DESC LIMIT 1 FOR UPDATE").WithArgs(2).WillReturnRows(lastRow())
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? and month = ? LIMIT 1 FOR UPDATE").WithArgs(2, lastMonth).WillReturnRows(lastRow())
	mock.ExpectExec("UPDATE `bucket_traffic` SET `free_quota_consumed_size`=?,`modified_time`=? WHERE `bucket_id` = ? AND `month` = ?").
		WithArgs(10, sqlmock.AnyArg(), 2, lastMonth).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("UPDATE `bucket_traffic` SET `free_quota_size`=?,`modified_time`=? WHERE `bucket_id` = ? AND `month` = ?").
		WithArgs(30, sqlmock.AnyArg(), 2, lastMonth).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	require.NoError(t, s.UpdateExtraQuota(2, 20, lastMonth))
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestSpDBImpl_UpdateExtraQuotaCapsRefundAtConsumedFreeQuota covers a refund
// (extraQuota) larger than what free quota this bucket has actually consumed,
// with nothing owed on the charge or monthly-free tiers to absorb it first.
// The FreeQuota tier must cap the refund at consumedFreeQuota (5) instead of
// subtracting the full extraQuota (20) from it - which would underflow the
// uint64 counter and over-credit remainedFreeQuota by the uncapped amount.
func TestSpDBImpl_UpdateExtraQuotaCapsRefundAtConsumedFreeQuota(t *testing.T) {
	extraQuota := uint64(20)

	b := BucketTrafficTable{
		BucketID:                     2,
		BucketName:                   "mockBucketName",
		ReadConsumedSize:             0,
		FreeQuotaConsumedSize:        5,
		FreeQuotaSize:                10,
		ChargedQuotaSize:             0,
		MonthlyQuotaSize:             20,
		MonthlyFreeQuotaConsumedSize: 0,
		ModifiedTime:                 time.Now(),
	}

	yearMonth := TimestampYearMonth(b.ModifiedTime.Unix())
	s, mock := setupDB(t)

	mock.ExpectBegin()
	expectTrafficLock(mock, 2)
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "year_month", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time", "monthly_free_quota_consumed_size", "monthly_quota_size",
	}).AddRow(b.BucketID, yearMonth, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime, b.MonthlyFreeQuotaConsumedSize, b.MonthlyQuotaSize))

	// free_quota_consumed_size must land at 0 (not an underflowed near-2^64
	// value) and free_quota_size at 15 (10 + the capped 5, not 10 + 20).
	mock.ExpectExec("UPDATE `bucket_traffic` SET `read_consumed_size`=?,`free_quota_consumed_size`=?,`monthly_free_quota_consumed_size`=?,`free_quota_size`=?,`monthly_quota_size`=?,`modified_time`=? WHERE `bucket_id` = ? ").
		WithArgs(0, 0, 0, 15, sqlmock.AnyArg(), sqlmock.AnyArg(), b.BucketID).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err := s.UpdateExtraQuota(b.BucketID, extraQuota, GetCurrentYearMonth())
	assert.Nil(t, err)
}

func TestSpDBImpl_UpdateExtraQuotaFail(t *testing.T) {
	extraQuota := uint64(20)

	b := BucketTrafficTable{
		BucketID:              2,
		BucketName:            "mockBucketName",
		ReadConsumedSize:      10,
		FreeQuotaConsumedSize: 30,
		FreeQuotaSize:         10,
		ChargedQuotaSize:      0,
		ModifiedTime:          time.Now(),
	}

	yearMonth := TimestampYearMonth(b.ModifiedTime.Unix())
	s, mock := setupDB(t)

	mock.ExpectBegin()
	expectTrafficLock(mock, 2)
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "year_month", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time",
	}).AddRow(b.BucketID, yearMonth, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime))

	mock.ExpectExec("UPDATE `bucket_traffic` SET `read_consumed_size`=?,`free_quota_consumed_size`=?,`monthly_free_quota_consumed_size`=?,`free_quota_size`=?,`monthly_quota_size`=?,`modified_time`=?  WHERE `bucket_id` = ? ").
		WithArgs(0, 20, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), b.BucketID).
		WillReturnError(mockDBInternalError)
	mock.ExpectCommit()

	err := s.UpdateExtraQuota(b.BucketID, extraQuota, GetCurrentYearMonth())
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
}

func TestSpDBImpl_GetLatestBucketTrafficSuccess1(t *testing.T) {
	b := BucketTrafficTable{
		BucketID:              2,
		BucketName:            "mockBucketName",
		ReadConsumedSize:      0,
		FreeQuotaConsumedSize: 10,
		FreeQuotaSize:         25,
		ChargedQuotaSize:      30,
		ModifiedTime:          time.Now(),
	}

	yearMonth := TimestampYearMonth(b.ModifiedTime.Unix())
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? ORDER BY month DESC,`bucket_traffic`.`bucket_id` LIMIT 1").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time",
	}).AddRow(b.BucketID, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime))

	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "year_month", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time",
	}).AddRow(b.BucketID, yearMonth, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime))

	mock.ExpectExec("INSERT INTO `read_record` (`bucket_id`,`object_id`,`user_address`,`read_timestamp_us`,`bucket_name`,`object_name`,`read_size`) VALUES (?,?,?,?,?,?,?)").
		WillReturnResult(sqlmock.NewResult(1, 1))

	newTraffic, err := s.GetLatestBucketTraffic(b.BucketID)
	assert.Nil(t, err)
	assert.Equal(t, newTraffic.ReadConsumedSize, b.ReadConsumedSize)
}

func TestSpDBImpl_GetLatestBucketTrafficFailure1(t *testing.T) {
	b := BucketTrafficTable{
		BucketID:              2,
		BucketName:            "mockBucketName",
		ReadConsumedSize:      0,
		FreeQuotaConsumedSize: 10,
		FreeQuotaSize:         25,
		ChargedQuotaSize:      30,
		ModifiedTime:          time.Now(),
	}

	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? ORDER BY month DESC,`bucket_traffic`.`bucket_id` LIMIT 1").WillReturnError(gorm.ErrRecordNotFound)

	newTraffic, err := s.GetLatestBucketTraffic(b.BucketID)
	assert.Equal(t, err, gorm.ErrRecordNotFound)
	assert.Nil(t, newTraffic)
}

func TestSpDBImpl_GetLatestBucketTrafficFailure2(t *testing.T) {
	b := BucketTrafficTable{
		BucketID:              2,
		BucketName:            "mockBucketName",
		ReadConsumedSize:      0,
		FreeQuotaConsumedSize: 10,
		FreeQuotaSize:         25,
		ChargedQuotaSize:      30,
		ModifiedTime:          time.Now(),
	}

	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? ORDER BY month DESC,`bucket_traffic`.`bucket_id` LIMIT 1").WillReturnError(gorm.ErrInvalidDB)

	newTraffic, err := s.GetLatestBucketTraffic(b.BucketID)
	assert.True(t, strings.Contains(err.Error(), "failed to query bucket traffic table"))
	assert.Nil(t, newTraffic)
}

func TestSpDBImpl_UpdateBucketTrafficInsertSuccess(t *testing.T) {
	update := &corespdb.BucketTraffic{
		BucketID:              2,
		YearMonth:             "2023-09",
		BucketName:            "mockBucketName_t",
		ReadConsumedSize:      20,
		FreeQuotaConsumedSize: 20,
		FreeQuotaSize:         35,
		ChargedQuotaSize:      40,
		ModifyTime:            time.Now().Unix() + 100,
	}

	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").WithArgs(update.BucketID, update.YearMonth).WillReturnError(gorm.ErrRecordNotFound)
	mock.ExpectExec("INSERT INTO `bucket_traffic` (`bucket_id`,`month`,`bucket_name`,`read_consumed_size`,`free_quota_consumed_size`,`monthly_free_quota_consumed_size`,`free_quota_size`,`charged_quota_size`,`monthly_quota_size`,`modified_time`) VALUES (?,?,?,?,?,?,?,?,?,?)").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	err := s.UpdateBucketTraffic(update.BucketID, update)
	assert.Nil(t, err)
}

// TestSpDBImpl_UpdateBucketTrafficUpdateSuccess covers the update path (an
// existing row for this bucket/month), which the original insert-only test
// above doesn't exercise, and confirms the read is row-locked within the
// same transaction as the write.
func TestSpDBImpl_UpdateBucketTrafficUpdateSuccess(t *testing.T) {
	update := &corespdb.BucketTraffic{
		BucketID:              2,
		YearMonth:             "2023-09",
		BucketName:            "mockBucketName_t",
		ReadConsumedSize:      20,
		FreeQuotaConsumedSize: 20,
		FreeQuotaSize:         35,
		ChargedQuotaSize:      40,
		ModifyTime:            time.Now().Unix() + 100,
	}

	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ?  and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1 FOR UPDATE").
		WithArgs(update.BucketID, update.YearMonth).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_id", "month"}).AddRow(update.BucketID, update.YearMonth))
	mock.ExpectExec("UPDATE `bucket_traffic` SET `bucket_id`=?,`month`=?,`bucket_name`=?,`read_consumed_size`=?,`free_quota_consumed_size`=?,`free_quota_size`=?,`charged_quota_size`=?,`modified_time`=? WHERE bucket_id = ? and month = ?").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	err := s.UpdateBucketTraffic(update.BucketID, update)
	assert.Nil(t, err)
}

func TestSpDBImpl_InitBucketTrafficSuccess(t *testing.T) {
	quota := &corespdb.BucketQuota{
		ChargedQuotaSize: 20,
		FreeQuotaSize:    10,
	}

	record := &corespdb.ReadRecord{
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
		ReadTimestampUs: time.Now().Unix(),
	}
	b := BucketTrafficTable{
		BucketID:              2,
		BucketName:            "mockBucketName",
		ReadConsumedSize:      10,
		FreeQuotaConsumedSize: 100,
		FreeQuotaSize:         25,
		ChargedQuotaSize:      30,
		ModifiedTime:          time.Now(),
	}

	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1").
		WillReturnRows(sqlmock.NewRows([]string{
			"bucket_id", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
			"free_quota_size", "charged_quota_size", "modified_time",
		}).AddRow(b.BucketID, b.BucketName, b.ReadConsumedSize,
			b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime))

	expectTrafficLock(mock, 2)
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? ORDER BY month DESC LIMIT 1 FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"bucket_id", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
		"free_quota_size", "charged_quota_size", "modified_time",
	}).AddRow(b.BucketID, b.BucketName, b.ReadConsumedSize,
		b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime))

	mock.ExpectExec("INSERT INTO `bucket_traffic` (`bucket_id`,`month`,`bucket_name`,`read_consumed_size`,`free_quota_consumed_size`,`monthly_free_quota_consumed_size`,`free_quota_size`,`charged_quota_size`,`monthly_quota_size`,`modified_time`) VALUES (?,?,?,?,?,?,?,?,?,?)").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err := s.InitBucketTraffic(record, quota)
	assert.Nil(t, err)
}

func TestSpDBImpl_InitBucketTrafficFailure(t *testing.T) {
	quota := &corespdb.BucketQuota{
		ChargedQuotaSize: 20,
		FreeQuotaSize:    10,
	}

	record := &corespdb.ReadRecord{
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
		ReadTimestampUs: time.Now().Unix(),
	}

	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1").
		WillReturnError(gorm.ErrRecordNotFound)

	mock.ExpectExec("INSERT INTO `bucket_traffic` (`bucket_id`,`month`,`bucket_name`,`read_consumed_size`,`free_quota_consumed_size`,`monthly_free_quota_consumed_size`,`free_quota_size`,`charged_quota_size`,`monthly_quota_size`,`modified_time`) VALUES (?,?,?,?,?,?,?,?,?,?)").
		WillReturnError(mockDBInternalError)

	mock.ExpectRollback()
	mock.ExpectCommit()
	err := s.InitBucketTraffic(record, quota)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
}

func TestSpDBImpl_InitBucketTrafficFailure2(t *testing.T) {
	quota := &corespdb.BucketQuota{
		ChargedQuotaSize: 20,
		FreeQuotaSize:    10,
	}
	record := &corespdb.ReadRecord{
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
		ReadTimestampUs: time.Now().Unix(),
	}

	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1").
		WillReturnError(gorm.ErrNotImplemented)
	mock.ExpectRollback()
	mock.ExpectCommit()
	err := s.InitBucketTraffic(record, quota)
	assert.Contains(t, err.Error(), gorm.ErrNotImplemented.Error())
}

func TestSpDBImpl_GetBucketTrafficSuccess(t *testing.T) {
	bucketID := uint64(2)
	yearMonth := TimestampYearMonth(time.Now().Unix())
	b := BucketTrafficTable{
		BucketID:              bucketID,
		Month:                 yearMonth,
		BucketName:            "mockBucketName",
		ReadConsumedSize:      10,
		FreeQuotaConsumedSize: 100,
		FreeQuotaSize:         25,
		ChargedQuotaSize:      30,
		ModifiedTime:          time.Now(),
	}

	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1").
		WillReturnRows(sqlmock.NewRows([]string{
			"bucket_id", "year_month", "bucket_name", "read_consumed_size", "free_quota_consumed_size",
			"free_quota_size", "charged_quota_size", "modified_time",
		}).AddRow(b.BucketID, b.Month, b.BucketName, b.ReadConsumedSize,
			b.FreeQuotaConsumedSize, b.FreeQuotaSize, b.ChargedQuotaSize, b.ModifiedTime))
	result, err := s.GetBucketTraffic(bucketID, yearMonth)
	assert.Nil(t, err)
	assert.Equal(t, "mockBucketName", result.BucketName)
}

func TestSpDBImpl_GetBucketTrafficFailure1(t *testing.T) {
	t.Log("Failure case description: no record")
	bucketID := uint64(2)
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1").
		WillReturnError(gorm.ErrRecordNotFound)
	result, err := s.GetBucketTraffic(bucketID, TimestampYearMonth(time.Now().Unix()))
	assert.Equal(t, gorm.ErrRecordNotFound, err)
	assert.Nil(t, result)
}

func TestSpDBImpl_GetBucketTrafficFailure2(t *testing.T) {
	t.Log("Failure case description: query db returns error")
	bucketID := uint64(2)
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `bucket_traffic` WHERE bucket_id = ? and month = ? ORDER BY `bucket_traffic`.`bucket_id` LIMIT 1").
		WillReturnError(mockDBInternalError)
	result, err := s.GetBucketTraffic(bucketID, TimestampYearMonth(time.Now().Unix()))
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
	assert.Nil(t, result)
}

func TestSpDBImpl_GetReadRecordSuccess1(t *testing.T) {
	t.Log("Success case description: limit num is less than or equal to 0")
	timeRange := &corespdb.TrafficTimeRange{
		StartTimestampUs: 1,
		EndTimestampUs:   2,
		LimitNum:         0,
	}
	ta := &ReadRecordTable{
		ReadRecordID:    1,
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		ReadTimestampUs: 1,
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `read_record` WHERE read_timestamp_us >= ? and read_timestamp_us < ?").
		WillReturnRows(sqlmock.NewRows([]string{
			"read_record_id", "bucket_id", "object_id", "user_address", "read_timestamp_us",
			"bucket_name", "object_name", "read_size",
		}).AddRow(ta.ReadRecordID, ta.BucketID, ta.ObjectID, ta.UserAddress,
			ta.ReadTimestampUs, ta.BucketName, ta.ObjectName, ta.ReadSize))
	result, err := s.GetReadRecord(timeRange)
	assert.Nil(t, err)
	assert.Equal(t, 1, len(result))
}

func TestSpDBImpl_GetReadRecordSuccess2(t *testing.T) {
	t.Log("Success case description: limit num is greater than 0")
	timeRange := &corespdb.TrafficTimeRange{
		StartTimestampUs: 1,
		EndTimestampUs:   2,
		LimitNum:         1,
	}
	ta := &ReadRecordTable{
		ReadRecordID:    1,
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		ReadTimestampUs: 1,
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `read_record` WHERE read_timestamp_us >= ? and read_timestamp_us < ? LIMIT 1").
		WillReturnRows(sqlmock.NewRows([]string{
			"read_record_id", "bucket_id", "object_id", "user_address", "read_timestamp_us",
			"bucket_name", "object_name", "read_size",
		}).AddRow(ta.ReadRecordID, ta.BucketID, ta.ObjectID, ta.UserAddress,
			ta.ReadTimestampUs, ta.BucketName, ta.ObjectName, ta.ReadSize))
	result, err := s.GetReadRecord(timeRange)
	assert.Nil(t, err)
	assert.Equal(t, 1, len(result))
}

func TestSpDBImpl_GetReadRecordFailure1(t *testing.T) {
	t.Log("Failure case description: no record")
	timeRange := &corespdb.TrafficTimeRange{
		StartTimestampUs: 1,
		EndTimestampUs:   2,
		LimitNum:         1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `read_record` WHERE read_timestamp_us >= ? and read_timestamp_us < ? LIMIT 1").
		WillReturnError(gorm.ErrRecordNotFound)
	result, err := s.GetReadRecord(timeRange)
	assert.Equal(t, gorm.ErrRecordNotFound, err)
	assert.Nil(t, result)
}

func TestSpDBImpl_GetReadRecordFailure2(t *testing.T) {
	t.Log("Failure case description: mock query db returns error")
	timeRange := &corespdb.TrafficTimeRange{
		StartTimestampUs: 1,
		EndTimestampUs:   2,
		LimitNum:         1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `read_record` WHERE read_timestamp_us >= ? and read_timestamp_us < ? LIMIT 1").
		WillReturnError(mockDBInternalError)
	result, err := s.GetReadRecord(timeRange)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
	assert.Nil(t, result)
}

func TestSpDBImpl_GetBucketReadRecordSuccess1(t *testing.T) {
	t.Log("Success case description: limit num is less than or equal to 0")
	bucketID := uint64(2)
	timeRange := &corespdb.TrafficTimeRange{
		StartTimestampUs: 1,
		EndTimestampUs:   2,
		LimitNum:         0,
	}
	ta := &ReadRecordTable{
		ReadRecordID:    1,
		BucketID:        bucketID,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		ReadTimestampUs: 1,
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `read_record` WHERE read_timestamp_us >= ? and read_timestamp_us < ? and bucket_id = ? ORDER BY read_timestamp_us ASC LIMIT 100").
		WillReturnRows(sqlmock.NewRows([]string{
			"read_record_id", "bucket_id", "object_id", "user_address", "read_timestamp_us",
			"bucket_name", "object_name", "read_size",
		}).AddRow(ta.ReadRecordID, ta.BucketID, ta.ObjectID, ta.UserAddress,
			ta.ReadTimestampUs, ta.BucketName, ta.ObjectName, ta.ReadSize))
	result, err := s.GetBucketReadRecord(bucketID, timeRange)
	assert.Nil(t, err)
	assert.Equal(t, 1, len(result))
}

func TestSpDBImpl_GetBucketReadRecordSuccess2(t *testing.T) {
	t.Log("Success case description: limit num is greater than 0")
	bucketID := uint64(2)
	timeRange := &corespdb.TrafficTimeRange{
		StartTimestampUs: 1,
		EndTimestampUs:   2,
		LimitNum:         1,
	}
	ta := &ReadRecordTable{
		ReadRecordID:    1,
		BucketID:        bucketID,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		ReadTimestampUs: 1,
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `read_record` WHERE read_timestamp_us >= ? and read_timestamp_us < ? and bucket_id = ? ORDER BY read_timestamp_us ASC LIMIT 1").
		WillReturnRows(sqlmock.NewRows([]string{
			"read_record_id", "bucket_id", "object_id", "user_address", "read_timestamp_us",
			"bucket_name", "object_name", "read_size",
		}).AddRow(ta.ReadRecordID, ta.BucketID, ta.ObjectID, ta.UserAddress,
			ta.ReadTimestampUs, ta.BucketName, ta.ObjectName, ta.ReadSize))
	result, err := s.GetBucketReadRecord(bucketID, timeRange)
	assert.Nil(t, err)
	assert.Equal(t, 1, len(result))
}

func TestSpDBImpl_GetBucketReadRecordFailure(t *testing.T) {
	t.Log("Failure case description: mock query db returns error")
	objectID := uint64(3)
	timeRange := &corespdb.TrafficTimeRange{
		StartTimestampUs: 1,
		EndTimestampUs:   2,
		LimitNum:         1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `read_record` WHERE read_timestamp_us >= ? and read_timestamp_us < ? and bucket_id = ? ORDER BY read_timestamp_us ASC LIMIT 1").
		WillReturnError(mockDBInternalError)
	result, err := s.GetBucketReadRecord(objectID, timeRange)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
	assert.Equal(t, []*corespdb.ReadRecord(nil), result)
}

func TestSpDBImpl_GetObjectReadRecordSuccess1(t *testing.T) {
	t.Log("Success case description: limit num is less than or equal to 0")
	objectID := uint64(3)
	timeRange := &corespdb.TrafficTimeRange{
		StartTimestampUs: 1,
		EndTimestampUs:   2,
		LimitNum:         0,
	}
	ta := &ReadRecordTable{
		ReadRecordID:    1,
		BucketID:        2,
		ObjectID:        objectID,
		UserAddress:     "mockUserAddress",
		ReadTimestampUs: 1,
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `read_record` WHERE read_timestamp_us >= ? and read_timestamp_us < ? and object_id = ? ORDER BY read_timestamp_us ASC LIMIT 100").
		WillReturnRows(sqlmock.NewRows([]string{
			"read_record_id", "bucket_id", "object_id", "user_address", "read_timestamp_us",
			"bucket_name", "object_name", "read_size",
		}).AddRow(ta.ReadRecordID, ta.BucketID, ta.ObjectID, ta.UserAddress,
			ta.ReadTimestampUs, ta.BucketName, ta.ObjectName, ta.ReadSize))
	result, err := s.GetObjectReadRecord(objectID, timeRange)
	assert.Nil(t, err)
	assert.Equal(t, 1, len(result))
}

func TestSpDBImpl_GetObjectReadRecordSuccess2(t *testing.T) {
	t.Log("Success case description: limit num is greater than 0")
	objectID := uint64(3)
	timeRange := &corespdb.TrafficTimeRange{
		StartTimestampUs: 1,
		EndTimestampUs:   2,
		LimitNum:         1,
	}
	ta := &ReadRecordTable{
		ReadRecordID:    1,
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     "mockUserAddress",
		ReadTimestampUs: 1,
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `read_record` WHERE read_timestamp_us >= ? and read_timestamp_us < ? and object_id = ? ORDER BY read_timestamp_us ASC LIMIT 1").
		WillReturnRows(sqlmock.NewRows([]string{
			"read_record_id", "bucket_id", "object_id", "user_address", "read_timestamp_us",
			"bucket_name", "object_name", "read_size",
		}).AddRow(ta.ReadRecordID, ta.BucketID, ta.ObjectID, ta.UserAddress,
			ta.ReadTimestampUs, ta.BucketName, ta.ObjectName, ta.ReadSize))
	result, err := s.GetObjectReadRecord(objectID, timeRange)
	assert.Nil(t, err)
	assert.Equal(t, 1, len(result))
}

func TestSpDBImpl_GetObjectReadRecordFailure(t *testing.T) {
	t.Log("Failure case description: mock query db returns error")
	objectID := uint64(3)
	timeRange := &corespdb.TrafficTimeRange{
		StartTimestampUs: 1,
		EndTimestampUs:   2,
		LimitNum:         1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `read_record` WHERE read_timestamp_us >= ? and read_timestamp_us < ? and object_id = ? ORDER BY read_timestamp_us ASC LIMIT 1").
		WillReturnError(mockDBInternalError)
	result, err := s.GetObjectReadRecord(objectID, timeRange)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
	assert.Equal(t, []*corespdb.ReadRecord(nil), result)
}

func TestSpDBImpl_GetUserReadRecordSuccess1(t *testing.T) {
	t.Log("Success case description: limit num is less than or equal to 0")
	userAddress := "mockUserAddress"
	timeRange := &corespdb.TrafficTimeRange{
		StartTimestampUs: 1,
		EndTimestampUs:   2,
		LimitNum:         0,
	}
	ta := &ReadRecordTable{
		ReadRecordID:    1,
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     userAddress,
		ReadTimestampUs: 1,
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `read_record` WHERE read_timestamp_us >= ? and read_timestamp_us < ? and user_address = ?").
		WillReturnRows(sqlmock.NewRows([]string{
			"read_record_id", "bucket_id", "object_id", "user_address", "read_timestamp_us",
			"bucket_name", "object_name", "read_size",
		}).AddRow(ta.ReadRecordID, ta.BucketID, ta.ObjectID, ta.UserAddress,
			ta.ReadTimestampUs, ta.BucketName, ta.ObjectName, ta.ReadSize))
	result, err := s.GetUserReadRecord(userAddress, timeRange)
	assert.Nil(t, err)
	assert.Equal(t, 1, len(result))
}

func TestSpDBImpl_GetUserReadRecordSuccess2(t *testing.T) {
	t.Log("Success case description: limit num is greater than 0")
	userAddress := "mockUserAddress"
	timeRange := &corespdb.TrafficTimeRange{
		StartTimestampUs: 1,
		EndTimestampUs:   2,
		LimitNum:         1,
	}
	ta := &ReadRecordTable{
		ReadRecordID:    1,
		BucketID:        2,
		ObjectID:        3,
		UserAddress:     userAddress,
		ReadTimestampUs: 1,
		BucketName:      "mockBucketName",
		ObjectName:      "mockObjectName",
		ReadSize:        1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `read_record` WHERE read_timestamp_us >= ? and read_timestamp_us < ? and user_address = ? LIMIT 1").
		WillReturnRows(sqlmock.NewRows([]string{
			"read_record_id", "bucket_id", "object_id", "user_address", "read_timestamp_us",
			"bucket_name", "object_name", "read_size",
		}).AddRow(ta.ReadRecordID, ta.BucketID, ta.ObjectID, ta.UserAddress,
			ta.ReadTimestampUs, ta.BucketName, ta.ObjectName, ta.ReadSize))
	result, err := s.GetUserReadRecord(userAddress, timeRange)
	assert.Nil(t, err)
	assert.Equal(t, 1, len(result))
}

func TestSpDBImpl_GetUserReadRecordFailure(t *testing.T) {
	t.Log("Failure case description: mock query db returns error")
	userAddress := "mockUserAddress"
	timeRange := &corespdb.TrafficTimeRange{
		StartTimestampUs: 1,
		EndTimestampUs:   2,
		LimitNum:         1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `read_record` WHERE read_timestamp_us >= ? and read_timestamp_us < ? and user_address = ? LIMIT 1").
		WillReturnError(mockDBInternalError)
	result, err := s.GetUserReadRecord(userAddress, timeRange)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
	assert.Equal(t, []*corespdb.ReadRecord(nil), result)
}
