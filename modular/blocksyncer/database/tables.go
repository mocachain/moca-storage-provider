package database

import (
	"context"
	"fmt"

	"github.com/forbole/juno/v4/models"
	"github.com/lib/pq"
)

// The types below define tables with the columns of the juno models. A column that
// has another type here is declared again.

// Object defines the tables of the objects.
type Object struct {
	models.Object
	CheckSums pq.ByteaArray `gorm:"column:checksums;type:mediumtext"`
}

// Statements defines the statements table.
type Statements struct {
	models.Statements
	Resources pq.StringArray `gorm:"column:resources;type:mediumtext"`
	// AutoMigrate does not tell bigint and bigint unsigned apart, so the type is decimal.
	LimitSize uint64 `gorm:"column:limit_size;type:decimal(20,0)"`
}

// StorageProvider defines the storage_providers table.
type StorageProvider struct {
	models.StorageProvider
	Endpoint        string `gorm:"column:endpoint;type:mediumtext"`
	Identity        string `gorm:"column:identity;type:varchar(3000)"`
	Website         string `gorm:"column:website;type:varchar(140)"`
	SecurityContact string `gorm:"column:security_contact;type:mediumtext"`
	Details         string `gorm:"column:details;type:varchar(280)"`
}

// WidenObjectChecksums changes the checksums column of object tables that still have the
// juno type. AutoMigrate does not get there: it stops at the unique index on object_id.
func (db *DB) WidenObjectChecksums(ctx context.Context) error {
	q := db.Db.WithContext(ctx)
	var tables []string
	if err := q.Raw("SELECT table_name FROM information_schema.columns WHERE table_schema = DATABASE()" +
		" AND table_name LIKE 'objects\\_%' AND column_name = 'checksums' AND data_type = 'text'").Scan(&tables).Error; err != nil {
		return err
	}
	for _, table := range tables {
		if err := q.Exec(fmt.Sprintf("ALTER TABLE `%s` MODIFY COLUMN `checksums` mediumtext", table)).Error; err != nil {
			return err
		}
	}
	return nil
}
