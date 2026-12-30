package object

import (
	"context"

	"github.com/forbole/juno/v4/common"
	"github.com/forbole/juno/v4/models"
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
	db         *database.DB
	newObjects newObjects
}

// newObjects holds the buckets of the objects that one block creates. The database has them after the block.
type newObjects struct {
	height  int64
	buckets map[common.Hash]string
}

func (n *newObjects) add(height int64, object *models.Object) {
	if n.height != height || n.buckets == nil {
		n.height, n.buckets = height, make(map[common.Hash]string)
	}
	n.buckets[object.ObjectID] = object.BucketName
}

// bucketOf returns "" for an object that the block at the height does not create.
func (n *newObjects) bucketOf(height int64, objectID common.Hash) string {
	if n.height != height {
		return ""
	}
	return n.buckets[objectID]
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
