package sqldb

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	commonhttp "github.com/mocachain/moca-common/go/http"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/pkg/log"
)

// ErrAuthKeyRevoked is returned for the registration of a public key that the user has deleted.
var ErrAuthKeyRevoked = errors.New("the public key was deleted by the user")

const (
	// deletedAuthKeyKeepTime is how long the row of a deleted key stays. A registration that the gateway would have
	// accepted at the deletion has expired by then. The hour is for clocks that differ.
	deletedAuthKeyKeepTime = commonhttp.MaxExpiryAgeInSec*time.Second + corespdb.AuthKeyIssueAllowance + time.Hour
	// authKeyClearBatch is the number of rows that one statement of the clean-up removes.
	authKeyClearBatch = 500
)

// authKeyV2Columns are the columns of the primary key of OffChainAuthKeyV2Table.
var authKeyV2Columns = []clause.Column{{Name: "user_address"}, {Name: "domain"}, {Name: "public_key"}}

// InsertAuthKeyV2 insert a new record into OffChainAuthKeyV2, it refuses a deleted key with ErrAuthKeyRevoked
func (s *SpDBImpl) InsertAuthKeyV2(newRecord *corespdb.OffChainAuthKeyV2) error {
	result := &OffChainAuthKeyV2Table{
		UserAddress:  newRecord.UserAddress,
		Domain:       newRecord.Domain,
		PublicKey:    newRecord.PublicKey,
		ExpiryDate:   newRecord.ExpiryDate,
		CreatedTime:  newRecord.CreatedTime,
		ModifiedTime: newRecord.ModifiedTime,
	}

	// the row of a deleted key stays as it is
	err := s.db.Table((&OffChainAuthKeyV2Table{}).TableName()).Clauses(clause.OnConflict{
		Columns: authKeyV2Columns,
		DoUpdates: clause.Assignments(map[string]interface{}{
			"expiry_date":   gorm.Expr("IF(revoked_time IS NULL, VALUES(expiry_date), expiry_date)"),
			"modified_time": gorm.Expr("IF(revoked_time IS NULL, VALUES(modified_time), modified_time)"),
		}),
	}).Create(result).Error
	if err != nil {
		return fmt.Errorf("failed to insert record in OffChainAuthKeyV2Table: %s", err)
	}
	// read after the write, so a key that is deleted before the write or right after it is refused
	stored, err := s.queryAuthKeyV2(newRecord.UserAddress, newRecord.Domain, newRecord.PublicKey)
	if err != nil {
		return err
	}
	if stored != nil && stored.RevokedTime != nil {
		return ErrAuthKeyRevoked
	}
	return nil
}

// queryAuthKeyV2 returns the row of a public key, also if the key was deleted, or nil if there is none
func (s *SpDBImpl) queryAuthKeyV2(userAddress string, domain string, publicKey string) (*OffChainAuthKeyV2Table, error) {
	queryKeyReturn := &OffChainAuthKeyV2Table{}
	result := s.db.First(queryKeyReturn, "user_address = ? and domain =? and public_key=?", userAddress, domain, publicKey)

	if result.Error != nil {
		if errIsNotFound(result.Error) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to query OffChainAuthKey table: %s", result.Error)
	}
	return queryKeyReturn, nil
}

// GetAuthKeyV2 get OffChainAuthKeyV2 from OffChainAuthKeyV2Table
func (s *SpDBImpl) GetAuthKeyV2(userAddress string, domain string, publicKey string) (*corespdb.OffChainAuthKeyV2, error) {
	queryKeyReturn, err := s.queryAuthKeyV2(userAddress, domain, publicKey)
	if err != nil || queryKeyReturn == nil || queryKeyReturn.RevokedTime != nil {
		return nil, err
	}
	return &corespdb.OffChainAuthKeyV2{
		UserAddress:  queryKeyReturn.UserAddress,
		Domain:       queryKeyReturn.Domain,
		PublicKey:    queryKeyReturn.PublicKey,
		ExpiryDate:   queryKeyReturn.ExpiryDate,
		CreatedTime:  queryKeyReturn.CreatedTime,
		ModifiedTime: queryKeyReturn.ModifiedTime,
	}, nil
}

// ClearExpiredOffChainAuthKeys will clear those expired off chain auth keys from OffChainAuthKeyV2Table. The row of a
// deleted key is removed deletedAuthKeyKeepTime after the deletion.
func (s *SpDBImpl) ClearExpiredOffChainAuthKeys() error {
	now := time.Now()
	expired, err := s.clearAuthKeysV2("revoked_time is null and expiry_date < ?", now)
	if err != nil {
		return err
	}
	deleted, err := s.clearAuthKeysV2("revoked_time < ?", now.Add(-deletedAuthKeyKeepTime))
	if err != nil {
		return err
	}
	log.Infow("ClearExpiredOffChainAuthKeys successfully.", "removed rows are ", expired+deleted)

	return nil
}

// clearAuthKeysV2 removes the rows that match a condition. It reads them without a lock and removes each one by its
// primary key, if it hasn't changed since. It ends when a batch removes nothing.
func (s *SpDBImpl) clearAuthKeysV2(condition string, before time.Time) (int64, error) {
	var removed int64
	for {
		var rows []*OffChainAuthKeyV2Table
		if err := s.db.Where(condition, before).Limit(authKeyClearBatch).Find(&rows).Error; err != nil {
			return removed, err
		}
		if len(rows) == 0 {
			return removed, nil
		}
		keys := make([][]interface{}, 0, len(rows))
		for _, row := range rows {
			keys = append(keys, []interface{}{row.UserAddress, row.Domain, row.PublicKey, row.ModifiedTime})
		}
		result := s.db.Where("(user_address, domain, public_key, modified_time) in ?", keys).Delete(&OffChainAuthKeyV2Table{})
		if result.Error != nil {
			return removed, result.Error
		}
		removed += result.RowsAffected
		if len(rows) < authKeyClearBatch || result.RowsAffected == 0 {
			return removed, nil
		}
	}
}

// ListAuthKeysV2 list user public keys that are neither deleted nor expired
func (s *SpDBImpl) ListAuthKeysV2(userAddress string, domain string) ([]string, error) {
	var (
		result     *gorm.DB
		publicKeys []string
	)
	var results []*OffChainAuthKeyV2Table

	result = s.db.Table(OffChainAuthKeyV2TableName).Where("user_address = ? and domain =? and revoked_time is null and expiry_date > ?", userAddress, domain, time.Now()).Find(&results)

	if result.Error != nil {
		if errIsNotFound(result.Error) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to query ListAuthKeysV2 table: %s", result.Error)
	}

	for _, res := range results {
		publicKeys = append(publicKeys, res.PublicKey)
	}

	return publicKeys, nil
}

// DeleteAuthKeysV2 delete user public keys. Each key has a row that is marked as revoked afterwards, also a key that was
// not registered. The rows are written in the order of the primary key.
func (s *SpDBImpl) DeleteAuthKeysV2(userAddress string, domain string, publicKeys []string) (bool, error) {
	if len(publicKeys) == 0 {
		return true, nil
	}
	now := time.Now()
	rows := make([]*OffChainAuthKeyV2Table, 0, len(publicKeys))
	sorted := slices.SortedFunc(slices.Values(publicKeys), func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	for _, publicKey := range sorted {
		rows = append(rows, &OffChainAuthKeyV2Table{
			UserAddress:  userAddress,
			Domain:       domain,
			PublicKey:    publicKey,
			ExpiryDate:   now,
			CreatedTime:  now,
			ModifiedTime: now,
			RevokedTime:  &now,
		})
	}
	result := s.db.Clauses(clause.OnConflict{
		Columns:   authKeyV2Columns,
		DoUpdates: clause.AssignmentColumns([]string{"expiry_date", "modified_time", "revoked_time"}),
	}).Create(rows)
	if result.Error != nil {
		return false, result.Error
	}
	return true, nil
}
