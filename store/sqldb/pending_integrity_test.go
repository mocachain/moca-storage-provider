package sqldb

import (
	"encoding/hex"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/mocachain/moca-common/go/hash"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"

	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/util"
)

const (
	mockSelectIntegrity       = "SELECT * FROM `integrity_meta_00` WHERE object_id = ? and redundancy_index = ? ORDER BY `integrity_meta_00`.`object_id` LIMIT 1"
	mockSelectShadowIntegrity = "SELECT * FROM `shadow_integrity_meta` WHERE object_id = ? and redundancy_index = ? ORDER BY `shadow_integrity_meta`.`object_id` LIMIT 1"
	mockInsertIntegrity       = "INSERT INTO `integrity_meta_00` (`object_id`,`redundancy_index`,`integrity_checksum`,`piece_checksum_list`,`object_size`) VALUES (?,?,?,?,?) " +
		"ON DUPLICATE KEY UPDATE `integrity_checksum`=VALUES(`integrity_checksum`),`piece_checksum_list`=VALUES(`piece_checksum_list`),`object_size`=VALUES(`object_size`)"
	mockInsertShadowIntegrity = "INSERT INTO `shadow_integrity_meta` (`object_id`,`redundancy_index`,`integrity_checksum`,`piece_checksum_list`,`version`,`object_size`) VALUES (?,?,?,?,?,?) " +
		"ON DUPLICATE KEY UPDATE `integrity_checksum`=VALUES(`integrity_checksum`),`piece_checksum_list`=VALUES(`piece_checksum_list`),`version`=VALUES(`version`),`object_size`=VALUES(`object_size`)"
)

var mockIntegrityColumns = []string{"object_id", "redundancy_index", "integrity_checksum", "piece_checksum_list", "version", "object_size"}

// expectPromoteShadowIntegrity expects what promoteShadowIntegrity does with the shadow integrity meta info of
// version 2 that a secondary SP has of object 10 for redundancy index 2. replacedList is the piece checksum list of
// the integrity meta info of the object, or "" if the SP has none.
func expectPromoteShadowIntegrity(mock sqlmock.Sqlmock, replacedList string, integrityChecksum, pieceChecksumList string, objectSize int) {
	replaced := sqlmock.NewRows(mockIntegrityColumns[:4])
	if replacedList != "" {
		replaced.AddRow(10, 2, "", replacedList)
	}
	mock.ExpectQuery("SELECT * FROM `integrity_meta_00` WHERE object_id = ? AND redundancy_index <> ? LIMIT 1").WithArgs(10, -1).WillReturnRows(replaced)
	if replacedList != "" {
		mock.ExpectBegin()
		mock.ExpectExec("INSERT INTO `old_version` (`object_id`,`redundancy_index`,`version`,`piece_count`,`replaced_at`) VALUES (?,?,?,?,?) ON DUPLICATE KEY UPDATE `id`=`id`").
			WithArgs(10, 2, 1, len(util.SplitByComma(replacedList)), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()
	}
	mock.ExpectBegin()
	mock.ExpectExec(mockInsertIntegrity).WithArgs(10, 2, integrityChecksum, pieceChecksumList, objectSize).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `shadow_integrity_meta` WHERE version = ? AND (`shadow_integrity_meta`.`object_id`,`shadow_integrity_meta`.`redundancy_index`) IN ((?,?))").
		WithArgs(2, 10, 2).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
}

func mockPendingObject(updating bool) *storagetypes.ObjectInfo {
	return &storagetypes.ObjectInfo{Id: sdkmath.NewUint(10), Version: 3, IsUpdating: updating}
}

func TestSpDBImpl_SetPendingIntegrity(t *testing.T) {
	meta := &corespdb.IntegrityMeta{ObjectID: 10, RedundancyIndex: 2, PieceChecksumList: [][]byte{[]byte("a")}, ObjectSize: 1}
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectExec(mockInsertIntegrity).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	assert.NoError(t, s.SetPendingIntegrity(mockPendingObject(false), meta))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSpDBImpl_SetPendingIntegrityOfUpdate(t *testing.T) {
	meta := &corespdb.IntegrityMeta{ObjectID: 10, RedundancyIndex: 2, PieceChecksumList: [][]byte{[]byte("a")}, ObjectSize: 1}
	cases := []struct {
		name          string
		shadowVersion int64
		keepsSealed   bool
	}{
		{"no shadow row", 0, false},
		{"replaces the row of the same version", 3, false},
		{"keeps the row of the sealed version as the row of the object", 2, true},
		{"replaces the row of a version before the sealed one", 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, mock := setupDB(t)
			rows := sqlmock.NewRows(mockIntegrityColumns)
			if tc.shadowVersion != 0 {
				rows.AddRow(10, 2, "6f", "6f6c64", tc.shadowVersion, 7)
			}
			mock.ExpectQuery(mockSelectShadowIntegrity).WillReturnRows(rows)
			if tc.keepsSealed {
				expectPromoteShadowIntegrity(mock, "61,62", "6f", "6f6c64", 7)
			}
			mock.ExpectBegin()
			// MySQL reports two affected rows when the insert replaces a row.
			mock.ExpectExec(mockInsertShadowIntegrity).WithArgs(10, 2, "", "61", 3, 1).WillReturnResult(sqlmock.NewResult(0, 2))
			mock.ExpectCommit()
			assert.NoError(t, s.SetPendingIntegrity(mockPendingObject(true), meta))
			assert.NoError(t, mock.ExpectationsWereMet())
		})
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

func TestSpDBImpl_GetPendingIntegrityOfUpdateSkipsOtherVersion(t *testing.T) {
	s, mock := setupDB(t)
	mock.ExpectQuery(mockSelectShadowIntegrity).WillReturnRows(sqlmock.NewRows(mockIntegrityColumns).AddRow(10, 2, "", "61", 2, 1))
	_, err := s.GetPendingIntegrity(mockPendingObject(true), 2)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestSpDBImpl_AppendPendingPieceChecksum(t *testing.T) {
	s, mock := setupDB(t)
	mock.ExpectQuery(mockSelectIntegrity).WillReturnRows(sqlmock.NewRows(mockIntegrityColumns).AddRow(10, 2, "", "61", 3, 1))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `integrity_meta_00` SET `piece_checksum_list`=?,`object_size`=? WHERE object_id = ? and redundancy_index = ?").
		WithArgs("61,62", 3, 10, 2).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	assert.NoError(t, s.AppendPendingPieceChecksum(mockPendingObject(false), 2, []byte("b"), 2))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSpDBImpl_AppendPendingPieceChecksumOfUpdate(t *testing.T) {
	cases := []struct {
		name          string
		shadowVersion int64
		wantList      string
		wantSize      int
	}{
		{"appends to the row of the same version", 3, "61,62", 3},
		{"starts again after the row of the sealed version", 2, "62", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, mock := setupDB(t)
			for range 2 {
				mock.ExpectQuery(mockSelectShadowIntegrity).WillReturnRows(sqlmock.NewRows(mockIntegrityColumns).AddRow(10, 2, "", "61", tc.shadowVersion, 1))
			}
			if tc.shadowVersion == 2 {
				expectPromoteShadowIntegrity(mock, "", "", "61", 1)
			}
			mock.ExpectBegin()
			mock.ExpectExec(mockInsertShadowIntegrity).WithArgs(10, 2, "", tc.wantList, 3, tc.wantSize).WillReturnResult(sqlmock.NewResult(0, 2))
			mock.ExpectCommit()
			assert.NoError(t, s.AppendPendingPieceChecksum(mockPendingObject(true), 2, []byte("b"), 2))
			assert.NoError(t, mock.ExpectationsWereMet())
		})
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

func TestSpDBImpl_GetSealedIntegrity(t *testing.T) {
	sealedList := [][]byte{hash.GenerateChecksum([]byte("a")), hash.GenerateChecksum([]byte("b"))}
	sealed := hash.GenerateIntegrityHash(sealedList)
	sealedRow, otherRow := util.BytesSliceToString(sealedList), util.BytesSliceToString(sealedList[:1])
	cases := []struct {
		name      string
		row       string
		shadowRow string
		found     bool
	}{
		{"the row of the object", sealedRow, "", true},
		{"the shadow row, which becomes the row of the object", otherRow, sealedRow, true},
		{"the shadow row of an object without a row", "", sealedRow, true},
		{"no row of the sealed object", otherRow, otherRow, false},
		{"no row", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, mock := setupDB(t)
			rows, shadowRows := sqlmock.NewRows(mockIntegrityColumns[:4]), sqlmock.NewRows(mockIntegrityColumns)
			if tc.row != "" {
				rows.AddRow(10, 2, "", tc.row)
			}
			if tc.shadowRow != "" {
				shadowRows.AddRow(10, 2, "", tc.shadowRow, 2, 7)
			}
			mock.ExpectQuery(mockSelectIntegrity).WillReturnRows(rows)
			if tc.row != sealedRow {
				mock.ExpectQuery(mockSelectShadowIntegrity).WillReturnRows(shadowRows)
			}
			if tc.found && tc.row != sealedRow {
				expectPromoteShadowIntegrity(mock, tc.row, hex.EncodeToString(sealed), sealedRow, 7)
			}
			meta, err := s.GetSealedIntegrity(10, 2, sealed)
			if tc.found {
				assert.NoError(t, err)
				assert.Equal(t, sealed, meta.IntegrityChecksum)
				assert.Equal(t, sealedList, meta.PieceChecksumList)
			} else {
				assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
			}
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
