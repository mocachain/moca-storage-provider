package sqldb

// OldVersionTable table schema
type OldVersionTable struct {
	ID              uint64 `gorm:"primary_key;autoIncrement"`
	ObjectID        uint64 `gorm:"uniqueIndex:idx_old_version"`
	RedundancyIndex int32  `gorm:"uniqueIndex:idx_old_version"`
	Version         int64  `gorm:"uniqueIndex:idx_old_version"`
	PieceCount      uint32
	ReplacedAt      int64
}

// TableName is used to set OldVersionTable schema's table name in database
func (OldVersionTable) TableName() string {
	return OldVersionTableName
}
