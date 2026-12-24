package sqldb

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/DATA-DOG/go-sqlmock"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/assert"

	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
)

const (
	mockSelectIntegrity       = "SELECT * FROM `integrity_meta_00` WHERE object_id = ? and redundancy_index = ? ORDER BY `integrity_meta_00`.`object_id` LIMIT 1"
	mockSelectShadowIntegrity = "SELECT * FROM `shadow_integrity_meta` WHERE object_id = ? and redundancy_index = ? ORDER BY `shadow_integrity_meta`.`object_id` LIMIT 1"
	mockInsertIntegrity       = "INSERT INTO `integrity_meta_00` (`object_id`,`redundancy_index`,`integrity_checksum`,`piece_checksum_list`,`object_size`) VALUES (?,?,?,?,?) " +
		"ON DUPLICATE KEY UPDATE `integrity_checksum`=VALUES(`integrity_checksum`),`piece_checksum_list`=VALUES(`piece_checksum_list`),`object_size`=VALUES(`object_size`)"
	mockInsertShadowIntegrity = "INSERT INTO `shadow_integrity_meta` (`object_id`,`redundancy_index`,`integrity_checksum`,`piece_checksum_list`,`version`,`object_size`) VALUES (?,?,?,?,?,?)"
)

var mockIntegrityColumns = []string{"object_id", "redundancy_index", "integrity_checksum", "piece_checksum_list", "version", "object_size"}

func mockPendingObject(updating bool) *storagetypes.ObjectInfo {
	return &storagetypes.ObjectInfo{Id: sdkmath.NewUint(10), Version: 3, IsUpdating: updating}
}

func TestSpDBImpl_SetPendingIntegrity(t *testing.T) {
	meta := &corespdb.IntegrityMeta{ObjectID: 10, RedundancyIndex: 2, PieceChecksumList: [][]byte{[]byte("a")}, ObjectSize: 1}
	for updating, insert := range map[bool]string{false: mockInsertIntegrity, true: mockInsertShadowIntegrity} {
		s, mock := setupDB(t)
		mock.ExpectBegin()
		mock.ExpectExec(insert).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()
		assert.NoError(t, s.SetPendingIntegrity(mockPendingObject(updating), meta))
		assert.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestSpDBImpl_GetPendingIntegrity(t *testing.T) {
	for updating, query := range map[bool]string{false: mockSelectIntegrity, true: mockSelectShadowIntegrity} {
		s, mock := setupDB(t)
		mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows(mockIntegrityColumns).AddRow(10, 2, "", "61", 3, 1))
		meta, err := s.GetPendingIntegrity(mockPendingObject(updating), 2)
		assert.NoError(t, err)
		assert.Equal(t, &corespdb.IntegrityMeta{ObjectID: 10, RedundancyIndex: 2, IntegrityChecksum: []byte{}, PieceChecksumList: [][]byte{[]byte("a")}, ObjectSize: 1}, meta)
	}
}

func TestSpDBImpl_AppendPendingPieceChecksum(t *testing.T) {
	updates := map[bool]string{
		false: "UPDATE `integrity_meta_00` SET `piece_checksum_list`=?,`object_size`=? WHERE object_id = ? and redundancy_index = ?",
		true:  "UPDATE `shadow_integrity_meta` SET `piece_checksum_list`=?,`object_size`=? WHERE object_id = ? and redundancy_index = ?",
	}
	for updating, query := range map[bool]string{false: mockSelectIntegrity, true: mockSelectShadowIntegrity} {
		s, mock := setupDB(t)
		mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows(mockIntegrityColumns).AddRow(10, 2, "", "61", 3, 1))
		mock.ExpectBegin()
		mock.ExpectExec(updates[updating]).WithArgs("61,62", 3, 10, 2).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()
		assert.NoError(t, s.AppendPendingPieceChecksum(mockPendingObject(updating), 2, []byte("b"), 2))
		assert.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestSpDBImpl_SetPendingIntegrityChecksum(t *testing.T) {
	updates := map[bool]string{
		false: "UPDATE `integrity_meta_00` SET `integrity_checksum`=? WHERE object_id = ? and redundancy_index = ?",
		true:  "UPDATE `shadow_integrity_meta` SET `integrity_checksum`=? WHERE object_id = ? and redundancy_index = ?",
	}
	for updating, update := range updates {
		s, mock := setupDB(t)
		mock.ExpectBegin()
		mock.ExpectExec(update).WithArgs("63", 10, 2).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()
		assert.NoError(t, s.SetPendingIntegrityChecksum(mockPendingObject(updating), 2, []byte("c")))
		assert.NoError(t, mock.ExpectationsWereMet())
	}
}
