package sqldb

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
)

func TestSpDBImpl_InsertAuthKeyV2Success(t *testing.T) {
	o := &corespdb.OffChainAuthKeyV2{
		UserAddress:  "mockUserAddress",
		Domain:       "mockDomain",
		PublicKey:    "mockPublicKey",
		ExpiryDate:   time.Now(),
		CreatedTime:  time.Now(),
		ModifiedTime: time.Now(),
	}
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectExec("\t\t\tINSERT INTO `off_chain_auth_key_v2` (`user_address`,`domain`,`public_key`,`expiry_date`,`created_time`,`modified_time`,`revoked_time`) VALUES (?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE `expiry_date`=IF(revoked_time IS NULL, VALUES(expiry_date), expiry_date),`modified_time`=IF(revoked_time IS NULL, VALUES(modified_time), modified_time)\n").
		WithArgs(o.UserAddress, o.Domain, o.PublicKey, o.ExpiryDate, o.CreatedTime, o.ModifiedTime, nil).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	mock.ExpectQuery("SELECT * FROM `off_chain_auth_key_v2` WHERE user_address = ? and domain =? and public_key=? ORDER BY `off_chain_auth_key_v2`.`user_address` LIMIT 1").
		WithArgs(o.UserAddress, o.Domain, o.PublicKey).WillReturnRows(sqlmock.NewRows([]string{"public_key"}).AddRow(o.PublicKey))
	err := s.InsertAuthKeyV2(o)
	assert.Nil(t, err)
}

func TestSpDBImpl_InsertAuthKeyV2Failure(t *testing.T) {
	o := &corespdb.OffChainAuthKeyV2{
		UserAddress:  "mockUserAddress",
		Domain:       "mockDomain",
		PublicKey:    " CurrentPublicKey",
		ExpiryDate:   time.Now(),
		CreatedTime:  time.Now(),
		ModifiedTime: time.Now(),
	}
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `off_chain_auth_key_v2` (`user_address`,`domain`,`public_key`,`expiry_date`,`created_time`,`modified_time`,`revoked_time`) VALUES (?,?,?,?,?,?,?)").
		WillReturnError(mockDBInternalError)
	mock.ExpectRollback()
	mock.ExpectCommit()
	err := s.InsertAuthKeyV2(o)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
}

func TestSpDBImpl_GetAuthKeyV2Success1(t *testing.T) {
	t.Log("Success case description: query db and has data")
	var (
		userAddress = "mockUserAddress"
		domain      = "mockDomain"
		publicKey   = "mockPublicKey"
	)
	o := &corespdb.OffChainAuthKeyV2{
		UserAddress:  userAddress,
		Domain:       domain,
		PublicKey:    publicKey,
		ExpiryDate:   time.Now(),
		CreatedTime:  time.Now(),
		ModifiedTime: time.Now(),
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `off_chain_auth_key_v2` WHERE user_address = ? and domain =? and public_key=? ORDER BY `off_chain_auth_key_v2`.`user_address` LIMIT 1").
		WithArgs(userAddress, domain, publicKey).WillReturnRows(sqlmock.NewRows([]string{"user_address", "domain", "public_key", "expiry_date", "created_time", "modified_time"}).AddRow(o.UserAddress,
		o.Domain, o.PublicKey, o.ExpiryDate, o.CreatedTime, o.ModifiedTime))
	result, err := s.GetAuthKeyV2(userAddress, domain, publicKey)
	assert.Nil(t, err)
	assert.Equal(t, publicKey, result.PublicKey)
}

func TestSpDBImpl_GetAuthKeyV2Failure1(t *testing.T) {
	t.Log("failure case description: query db and return db error")
	var (
		userAddress = "mockUserAddress"
		domain      = "mockDomain"
		publicKey   = "mockPublicKey"
	)

	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `off_chain_auth_key_v2` WHERE user_address = ? and domain =? and public_key=? ORDER BY `off_chain_auth_key_v2`.`user_address` LIMIT 1").
		WithArgs(userAddress, domain, publicKey).WillReturnError(mockDBInternalError)
	result, err := s.GetAuthKeyV2(userAddress, domain, publicKey)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
	assert.Nil(t, result)
}

func TestSpDBImpl_GetAuthKeyV2Failure2(t *testing.T) {
	t.Log("failure case description: query db and has no data")
	var (
		userAddress = "mockUserAddress"
		domain      = "mockDomain"
		publicKey   = "mockPublicKey"
	)

	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `off_chain_auth_key_v2` WHERE user_address = ? and domain =? and public_key=? ORDER BY `off_chain_auth_key_v2`.`user_address` LIMIT 1").
		WithArgs(userAddress, domain, publicKey).WillReturnError(gorm.ErrRecordNotFound)
	result, err := s.GetAuthKeyV2(userAddress, domain, publicKey)
	assert.Nil(t, result)
	assert.Nil(t, err)
}

func TestSpDBImpl_ClearExpiredOffChainAuthKeysSuccess(t *testing.T) {
	t.Log("Success case description: delete data")

	s, mock := setupDB(t)
	modified := time.Now()
	mock.ExpectQuery("SELECT * FROM `off_chain_auth_key_v2` WHERE revoked_time is null and expiry_date < ? LIMIT 500").
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"user_address", "domain", "public_key", "modified_time"}).AddRow("address", "domain", "key", modified))
	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `off_chain_auth_key_v2` WHERE (user_address, domain, public_key, modified_time) in ((?,?,?,?))").
		WithArgs("address", "domain", "key", modified).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectQuery("SELECT * FROM `off_chain_auth_key_v2` WHERE revoked_time < ? LIMIT 500").
		WithArgs(sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"user_address"}))
	err := s.ClearExpiredOffChainAuthKeys()
	assert.Nil(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestSpDBImpl_ClearExpiredOffChainAuthKeysUnchanged: a full batch of rows that all changed since they were read ends the
// clean-up.
func TestSpDBImpl_ClearExpiredOffChainAuthKeysUnchanged(t *testing.T) {
	s, mock := setupDB(t)
	rows := sqlmock.NewRows([]string{"public_key"})
	for i := 0; i < authKeyClearBatch; i++ {
		rows.AddRow(strconv.Itoa(i))
	}
	mock.ExpectQuery("SELECT * FROM `off_chain_auth_key_v2` WHERE revoked_time is null and expiry_date < ? LIMIT 500").WillReturnRows(rows)
	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `off_chain_auth_key_v2` WHERE (user_address, domain, public_key, modified_time) in ((?,?,?,?)" +
		strings.Repeat(",(?,?,?,?)", authKeyClearBatch-1) + ")").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectQuery("SELECT * FROM `off_chain_auth_key_v2` WHERE revoked_time < ? LIMIT 500").
		WillReturnRows(sqlmock.NewRows([]string{"public_key"}))
	assert.NoError(t, s.ClearExpiredOffChainAuthKeys())
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSpDBImpl_ClearExpiredOffChainAuthKeysFailure(t *testing.T) {
	const expired = "SELECT * FROM `off_chain_auth_key_v2` WHERE revoked_time is null and expiry_date < ? LIMIT 500"
	s, mock := setupDB(t)
	mock.ExpectQuery(expired).WillReturnError(mockDBInternalError)
	assert.ErrorIs(t, s.ClearExpiredOffChainAuthKeys(), mockDBInternalError)

	mock.ExpectQuery(expired).WillReturnRows(sqlmock.NewRows([]string{"public_key"}).AddRow("key"))
	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `off_chain_auth_key_v2` WHERE (user_address, domain, public_key, modified_time) in ((?,?,?,?))").
		WillReturnError(mockDBInternalError)
	mock.ExpectRollback()
	assert.ErrorIs(t, s.ClearExpiredOffChainAuthKeys(), mockDBInternalError)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSpDBImpl_DeletedAuthKeyV2(t *testing.T) {
	s, mock := setupDB(t)
	expectDeleted := func() {
		mock.ExpectQuery("SELECT * FROM `off_chain_auth_key_v2` WHERE user_address = ? and domain =? and public_key=? ORDER BY `off_chain_auth_key_v2`.`user_address` LIMIT 1").
			WithArgs("address", "domain", "key").
			WillReturnRows(sqlmock.NewRows([]string{"public_key", "revoked_time"}).AddRow("key", time.Now()))
	}
	expectDeleted()
	key, err := s.GetAuthKeyV2("address", "domain", "key")
	assert.NoError(t, err)
	assert.Nil(t, key)

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `off_chain_auth_key_v2` (`user_address`,`domain`,`public_key`,`expiry_date`,`created_time`,`modified_time`,`revoked_time`) VALUES (?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE `expiry_date`=IF(revoked_time IS NULL, VALUES(expiry_date), expiry_date),`modified_time`=IF(revoked_time IS NULL, VALUES(modified_time), modified_time)").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	expectDeleted()
	err = s.InsertAuthKeyV2(&corespdb.OffChainAuthKeyV2{UserAddress: "address", Domain: "domain", PublicKey: "key"})
	assert.ErrorIs(t, err, ErrAuthKeyRevoked)
}

func TestSpDBImpl_DeleteAuthKeysV2(t *testing.T) {
	const upsert = "INSERT INTO `off_chain_auth_key_v2` (`user_address`,`domain`,`public_key`,`expiry_date`,`created_time`,`modified_time`,`revoked_time`) VALUES (?,?,?,?,?,?,?),(?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE `expiry_date`=VALUES(`expiry_date`),`modified_time`=VALUES(`modified_time`),`revoked_time`=VALUES(`revoked_time`)"
	s, mock := setupDB(t)
	mock.ExpectBegin()
	args := func(key string) []driver.Value {
		return []driver.Value{"address", "domain", key, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()}
	}
	mock.ExpectExec(upsert).WithArgs(append(args("KEY1"), args("key2")...)...).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()
	publicKeys := []string{"key2", "KEY1"}
	deleted, err := s.DeleteAuthKeysV2("address", "domain", publicKeys)
	assert.NoError(t, err)
	assert.True(t, deleted)
	assert.Equal(t, []string{"key2", "KEY1"}, publicKeys)

	mock.ExpectBegin()
	mock.ExpectExec(upsert).WillReturnError(mockDBInternalError)
	mock.ExpectRollback()
	deleted, err = s.DeleteAuthKeysV2("address", "domain", []string{"key1", "key2"})
	assert.ErrorIs(t, err, mockDBInternalError)
	assert.False(t, deleted)

	deleted, err = s.DeleteAuthKeysV2("address", "domain", nil)
	assert.NoError(t, err)
	assert.True(t, deleted)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// setupAuthKeyV2MySQL returns a store with an empty table on the MySQL server of MOCA_NONCE_TEST_DSN, and a function that
// registers a key.
func setupAuthKeyV2MySQL(t *testing.T) (*SpDBImpl, func(key string, expiry time.Time) error) {
	dsn := os.Getenv(authNonceTestDSNEnv)
	if dsn == "" {
		t.Skipf("set %s to run MySQL auth key store tests", authNonceTestDSNEnv)
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	connections, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = connections.Close() })
	table := &OffChainAuthKeyV2Table{}
	drop := func() { require.NoError(t, db.Migrator().DropTable(table)) }
	drop()
	t.Cleanup(drop)
	require.NoError(t, db.AutoMigrate(table))
	s := &SpDBImpl{db: db}
	return s, func(key string, expiry time.Time) error {
		now := time.Now()
		return s.InsertAuthKeyV2(&corespdb.OffChainAuthKeyV2{
			UserAddress: "address", Domain: "domain", PublicKey: key, ExpiryDate: expiry, CreatedTime: now, ModifiedTime: now,
		})
	}
}

// A deleted key can't be used or registered. The table is from before the revoked_time column.
func TestSpDBImpl_DeletedAuthKeyV2MySQL(t *testing.T) {
	s, register := setupAuthKeyV2MySQL(t)
	now := time.Now()
	require.NoError(t, s.db.Migrator().DropColumn(&OffChainAuthKeyV2Table{}, "revoked_time"))
	require.NoError(t, s.db.Table(OffChainAuthKeyV2TableName).Create(map[string]interface{}{
		"user_address": "address", "domain": "domain", "public_key": "old", "expiry_date": now.Add(time.Hour), "created_time": now, "modified_time": now,
	}).Error)
	require.NoError(t, s.db.AutoMigrate(&OffChainAuthKeyV2Table{}))

	require.NoError(t, register("new", now.Add(time.Hour)))
	require.NoError(t, register("new", now.Add(2*time.Hour)), "a key can be renewed")
	require.NoError(t, register("expired", now.Add(-time.Minute)))
	require.NoError(t, register("expired and deleted", now.Add(-time.Minute)))

	deletedKeys := []string{"new", "expired and deleted", "not registered", "new"}
	for i := 0; i < 2; i++ {
		deleted, err := s.DeleteAuthKeysV2("address", "domain", deletedKeys)
		require.NoError(t, err)
		require.True(t, deleted)
	}
	requireDeleted := func() {
		t.Helper()
		for _, publicKey := range deletedKeys {
			for _, expiry := range []time.Duration{time.Hour, 7 * 24 * time.Hour, 10 * 365 * 24 * time.Hour} {
				require.ErrorIs(t, register(publicKey, time.Now().Add(expiry)), ErrAuthKeyRevoked, publicKey)
			}
			key, err := s.GetAuthKeyV2("address", "domain", publicKey)
			require.NoError(t, err)
			require.Nil(t, key)
		}
		keys, err := s.ListAuthKeysV2("address", "domain")
		require.NoError(t, err)
		require.Equal(t, []string{"old"}, keys)
	}
	requireDeleted()

	// the clean-up keeps the rows of the deleted keys for eight days
	clear := func(sinceDeletion time.Duration) []string {
		t.Helper()
		deletedAt := time.Now().Add(-sinceDeletion)
		require.NoError(t, s.db.Model(&OffChainAuthKeyV2Table{}).Where("revoked_time is not null").
			Updates(map[string]interface{}{"expiry_date": deletedAt, "modified_time": deletedAt, "revoked_time": deletedAt}).Error)
		require.NoError(t, s.ClearExpiredOffChainAuthKeys())
		var stored []string
		require.NoError(t, s.db.Model(&OffChainAuthKeyV2Table{}).Order("public_key").Pluck("public_key", &stored).Error)
		return stored
	}
	require.Equal(t, []string{"expired and deleted", "new", "not registered", "old"}, clear(8*24*time.Hour))
	requireDeleted()
	require.Equal(t, []string{"old"}, clear(8*24*time.Hour+2*time.Hour))

	// a deletion counts for its account and domain
	other := &corespdb.OffChainAuthKeyV2{UserAddress: "address", Domain: "other", PublicKey: "new", ExpiryDate: now.Add(time.Hour), CreatedTime: now, ModifiedTime: now}
	require.NoError(t, s.InsertAuthKeyV2(other))

	// a key that is deleted right after its registration is saved
	require.NoError(t, s.db.Callback().Create().After("gorm:commit_or_rollback_transaction").Register("test:delete", func(tx *gorm.DB) {
		if key, ok := tx.Statement.Dest.(*OffChainAuthKeyV2Table); ok {
			_, err := s.DeleteAuthKeysV2(key.UserAddress, key.Domain, []string{key.PublicKey})
			require.NoError(t, err)
		}
	}))
	require.ErrorIs(t, register("at once", now.Add(time.Hour)), ErrAuthKeyRevoked)
}

// A key that is registered and deleted at the same time is deleted in the end.
func TestSpDBImpl_DeleteAuthKeysV2AtRegistrationMySQL(t *testing.T) {
	s, register := setupAuthKeyV2MySQL(t)
	for i := 0; i < 50; i++ {
		key := fmt.Sprintf("key%d", i)
		registered := make(chan error)
		go func() { registered <- register(key, time.Now().Add(time.Hour)) }()
		_, err := s.DeleteAuthKeysV2("address", "domain", []string{key})
		require.NoError(t, err)
		if err = <-registered; err != nil {
			require.ErrorIs(t, err, ErrAuthKeyRevoked)
		}
		stored, err := s.GetAuthKeyV2("address", "domain", key)
		require.NoError(t, err)
		require.Nil(t, stored)
		require.ErrorIs(t, register(key, time.Now().Add(time.Hour)), ErrAuthKeyRevoked)
	}
}

// Deletions of the same keys in any order, registrations and the clean-up don't fail each other.
func TestSpDBImpl_AuthKeysV2AtOnceMySQL(t *testing.T) {
	s, register := setupAuthKeyV2MySQL(t)
	const keyCount, rounds = 40, 30
	publicKeys := make([]string, keyCount)
	for i := range publicKeys {
		publicKeys[i] = fmt.Sprintf("%064x", i)
	}
	var workers sync.WaitGroup
	run := func(count int, work func(round int) error) {
		for i := 0; i < count; i++ {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for round := 0; round < rounds; round++ {
					assert.NoError(t, work(round))
				}
			}()
		}
	}
	run(8, func(round int) error {
		list := append([]string{}, publicKeys...)
		rand.Shuffle(keyCount, func(i, j int) { list[i], list[j] = list[j], list[i] })
		_, err := s.DeleteAuthKeysV2("address", fmt.Sprint(round), list[:keyCount/2])
		return err
	})
	run(4, func(round int) error {
		now := time.Now()
		err := s.InsertAuthKeyV2(&corespdb.OffChainAuthKeyV2{
			UserAddress: "address", Domain: fmt.Sprint(round), PublicKey: publicKeys[rand.Intn(keyCount)],
			ExpiryDate: now.Add(time.Duration(rand.Intn(3)-1) * time.Hour), CreatedTime: now, ModifiedTime: now,
		})
		if errors.Is(err, ErrAuthKeyRevoked) {
			return nil
		}
		return err
	})
	run(2, func(int) error { return s.ClearExpiredOffChainAuthKeys() })
	workers.Wait()

	require.NoError(t, register(publicKeys[0], time.Now().Add(time.Hour)))
	keys, err := s.ListAuthKeysV2("address", "domain")
	require.NoError(t, err)
	require.Equal(t, publicKeys[:1], keys)
}
