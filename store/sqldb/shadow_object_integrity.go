package sqldb

import (
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/mocachain/moca-storage-provider/pkg/metrics"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/util"
)

const ListShadowIntegrityMetaDefaultSize = 5

// GetShadowObjectIntegrity returns the integrity hash info
func (s *SpDBImpl) GetShadowObjectIntegrity(objectID uint64, redundancyIndex int32) (meta *corespdb.ShadowIntegrityMeta, err error) {
	queryReturn := &ShadowIntegrityMetaTable{}
	result := s.db.Table(ShadowIntegrityMetaTableName).Model(&ShadowIntegrityMetaTable{}).
		Where("object_id = ? and redundancy_index = ?", objectID, redundancyIndex).
		First(queryReturn)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		err = result.Error
		return nil, err
	}
	if result.Error != nil {
		err = fmt.Errorf("failed to query integrity meta record: %s", result.Error)
		return nil, err
	}
	integrityChecksum, err := hex.DecodeString(queryReturn.IntegrityChecksum)
	if err != nil {
		return nil, err
	}

	meta = &corespdb.ShadowIntegrityMeta{
		ObjectID:          queryReturn.ObjectID,
		RedundancyIndex:   queryReturn.RedundancyIndex,
		IntegrityChecksum: integrityChecksum,
		Version:           queryReturn.Version,
		ObjectSize:        queryReturn.ObjectSize,
	}
	meta.PieceChecksumList, err = util.StringToBytesSlice(queryReturn.PieceChecksumList)
	if err != nil {
		return nil, err
	}
	return meta, nil
}

// newShadowIntegrityMetaTable returns the row of the shadow integrity meta info
func newShadowIntegrityMetaTable(meta *corespdb.ShadowIntegrityMeta) *ShadowIntegrityMetaTable {
	return &ShadowIntegrityMetaTable{
		ObjectID:          meta.ObjectID,
		RedundancyIndex:   meta.RedundancyIndex,
		PieceChecksumList: util.BytesSliceToString(meta.PieceChecksumList),
		IntegrityChecksum: hex.EncodeToString(meta.IntegrityChecksum),
		Version:           meta.Version,
		ObjectSize:        meta.ObjectSize,
	}
}

// toIntegrityMetaTable returns the row as the integrity meta info of the object
func (row *ShadowIntegrityMetaTable) toIntegrityMetaTable() *IntegrityMetaTable {
	return &IntegrityMetaTable{
		ObjectID:          row.ObjectID,
		RedundancyIndex:   row.RedundancyIndex,
		IntegrityChecksum: row.IntegrityChecksum,
		PieceChecksumList: row.PieceChecksumList,
		ObjectSize:        row.ObjectSize,
		Version:           &row.Version,
	}
}

// SetShadowObjectIntegrity puts(overwrites) integrity hash info to db
func (s *SpDBImpl) SetShadowObjectIntegrity(meta *corespdb.ShadowIntegrityMeta) (err error) {
	insertIntegrityMetaRecord := newShadowIntegrityMetaTable(meta)
	result := s.db.Table(ShadowIntegrityMetaTableName).Clauses(clause.OnConflict{UpdateAll: true}).Create(insertIntegrityMetaRecord)
	if result.Error != nil {
		err = fmt.Errorf("failed to insert integrity meta record: %s", result.Error)
		return err
	}
	return nil
}

// UpdateShadowIntegrityChecksum updates the integrity checksum of the shadow integrity hash info if it is of the version
func (s *SpDBImpl) UpdateShadowIntegrityChecksum(meta *corespdb.ShadowIntegrityMeta) (err error) {
	result := s.db.Table(ShadowIntegrityMetaTableName).
		Where("object_id = ? and redundancy_index = ? and version = ?", meta.ObjectID, meta.RedundancyIndex, meta.Version).
		Updates(&ShadowIntegrityMetaTable{
			IntegrityChecksum: hex.EncodeToString(meta.IntegrityChecksum),
		})
	if result.Error != nil {
		return fmt.Errorf("failed to update integrity checksum for integrity meta table: %s", result.Error)
	}
	return nil
}

// DeleteShadowObjectIntegrity deletes the shadow integrity hash info if it is of the version
func (s *SpDBImpl) DeleteShadowObjectIntegrity(objectID uint64, redundancyIndex int32, version int64) (err error) {
	err = s.db.Table(ShadowIntegrityMetaTableName).Where("version = ?", version).Delete(&ShadowIntegrityMetaTable{
		ObjectID:        objectID, // should be the primary key
		RedundancyIndex: redundancyIndex,
	}).Error
	return err
}

// ListShadowIntegrityMeta lists the shadow integrity metas that follow the object id and redundancy index, in that
// order and with the default limit.
func (s *SpDBImpl) ListShadowIntegrityMeta(afterObjectID uint64, afterRedundancyIndex int32) ([]*corespdb.ShadowIntegrityMeta, error) {
	var (
		shadowIntegrityMetas []*ShadowIntegrityMetaTable
		resIntegrityMetas    []*corespdb.ShadowIntegrityMeta
		err                  error
	)
	startTime := time.Now()
	defer func() {
		if err != nil {
			metrics.SPDBCounter.WithLabelValues(SPDBFailureListObjectIntegrity).Inc()
			metrics.SPDBTime.WithLabelValues(SPDBFailureListObjectIntegrity).Observe(
				time.Since(startTime).Seconds())
		} else {
			metrics.SPDBCounter.WithLabelValues(SPDBSuccessListObjectIntegrity).Inc()
			metrics.SPDBTime.WithLabelValues(SPDBSuccessListObjectIntegrity).Observe(
				time.Since(startTime).Seconds())
		}
	}()

	err = s.db.Table(ShadowIntegrityMetaTableName).
		Select("*").
		Where("object_id > ? or (object_id = ? and redundancy_index > ?)", afterObjectID, afterObjectID, afterRedundancyIndex).
		Limit(ListShadowIntegrityMetaDefaultSize).
		Order("object_id,redundancy_index asc").
		Find(&shadowIntegrityMetas).Error

	for _, sim := range shadowIntegrityMetas {
		integrityChecksum, err := hex.DecodeString(sim.IntegrityChecksum)
		if err != nil {
			return nil, err
		}
		meta := &corespdb.ShadowIntegrityMeta{
			ObjectID:          sim.ObjectID,
			RedundancyIndex:   sim.RedundancyIndex,
			IntegrityChecksum: integrityChecksum,
			Version:           sim.Version,
			ObjectSize:        sim.ObjectSize,
		}
		meta.PieceChecksumList, err = util.StringToBytesSlice(sim.PieceChecksumList)
		if err != nil {
			return nil, err
		}
		resIntegrityMetas = append(resIntegrityMetas, meta)
	}
	return resIntegrityMetas, err
}
