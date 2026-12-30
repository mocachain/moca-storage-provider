package sqldb

import (
	"time"
)

// OffChainAuthKeyV2Table table schema
type OffChainAuthKeyV2Table struct {
	UserAddress string `gorm:"primary_key"`
	Domain      string `gorm:"primary_key"`
	PublicKey   string `gorm:"primary_key"`

	ExpiryDate   time.Time `gorm:"index:idx_revoked_expiry,priority:2"`
	CreatedTime  time.Time
	ModifiedTime time.Time
	// RevokedTime is the time at which the user deleted the key, null if the key was not deleted
	RevokedTime *time.Time `gorm:"index:idx_revoked_expiry,priority:1"`
}

// TableName is used to set OffChainAuthKeyV2 Schema's table name in database
func (OffChainAuthKeyV2Table) TableName() string {
	return OffChainAuthKeyV2TableName
}
