package object

import (
	"context"

	"github.com/forbole/juno/v4/modules"
	"gorm.io/gorm/schema"

	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/database"
)

const (
	ModuleName = "object"
)

var (
	_ modules.Module              = &Module{}
	_ modules.PrepareTablesModule = &Module{}
)

// Module represents the object module
type Module struct {
	db *database.DB
}

// NewModule builds a new Module instance
func NewModule(db *database.DB) *Module {
	return &Module{
		db: db,
	}
}

// Name implements modules.Module
func (m *Module) Name() string {
	return ModuleName
}

// PrepareTables implements
func (m *Module) PrepareTables() error {
	return m.db.PrepareTables(context.TODO(), []schema.Tabler{&database.Object{}})
}

// AutoMigrate implements
func (m *Module) AutoMigrate() error {
	if err := m.db.AutoMigrate(context.TODO(), []schema.Tabler{&database.Object{}}); err != nil {
		return err
	}
	return m.db.WidenObjectChecksums(context.TODO())
}
