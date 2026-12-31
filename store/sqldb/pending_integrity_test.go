package sqldb

import (
	"database/sql/driver"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
	"github.com/mocachain/moca-common/go/hash"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/util"
)

const (
	mockSelectIntegrity       = "SELECT * FROM `integrity_meta_00` WHERE object_id = ? and redundancy_index = ? ORDER BY `integrity_meta_00`.`object_id` LIMIT 1"
	mockSelectShadowIntegrity = "SELECT * FROM `shadow_integrity_meta` WHERE object_id = ? and redundancy_index = ? ORDER BY `shadow_integrity_meta`.`object_id` LIMIT 1"
	mockInsertIntegrity       = "INSERT INTO `integrity_meta_00` (`object_id`,`redundancy_index`,`integrity_checksum`,`piece_checksum_list`,`object_size`,`version`) VALUES (?,?,?,?,?,?) " +
		"ON DUPLICATE KEY UPDATE `integrity_checksum`=VALUES(`integrity_checksum`),`piece_checksum_list`=VALUES(`piece_checksum_list`),`object_size`=VALUES(`object_size`),`version`=VALUES(`version`)"
	mockLockIntegrity        = "SELECT * FROM `integrity_meta_00` WHERE object_id = ? FOR UPDATE"
	mockInsertFirstIntegrity = "INSERT INTO `integrity_meta_00` (`object_id`,`redundancy_index`,`integrity_checksum`,`piece_checksum_list`,`object_size`,`version`) VALUES (?,?,?,?,?,?) " +
		"ON DUPLICATE KEY UPDATE `object_id`=`object_id`"
	mockInsertFirstShadowIntegrity = "INSERT INTO `shadow_integrity_meta` (`object_id`,`redundancy_index`,`integrity_checksum`,`piece_checksum_list`,`version`,`object_size`) VALUES (?,?,?,?,?,?) " +
		"ON DUPLICATE KEY UPDATE `object_id`=`object_id`"
	mockLockShadowIntegrity   = "SELECT * FROM `shadow_integrity_meta` WHERE object_id = ? and redundancy_index = ? LIMIT 1 FOR UPDATE"
	mockInsertOldVersion      = "INSERT INTO `old_version` (`object_id`,`redundancy_index`,`version`,`piece_count`,`replaced_at`) VALUES (?,?,?,?,?) ON DUPLICATE KEY UPDATE `id`=`id`"
	mockInsertShadowIntegrity = "INSERT INTO `shadow_integrity_meta` (`object_id`,`redundancy_index`,`integrity_checksum`,`piece_checksum_list`,`version`,`object_size`) VALUES (?,?,?,?,?,?) " +
		"ON DUPLICATE KEY UPDATE `integrity_checksum`=VALUES(`integrity_checksum`),`piece_checksum_list`=VALUES(`piece_checksum_list`),`version`=VALUES(`version`),`object_size`=VALUES(`object_size`)"
)

var mockIntegrityColumns = []string{"object_id", "redundancy_index", "integrity_checksum", "piece_checksum_list", "version", "object_size"}

// expectPromoteShadowIntegrity expects the transaction that makes the shadow integrity meta info of version 2 that a
// secondary SP has of object 10 for redundancy index 2 the one of the object. replacedList is the piece checksum list
// of the integrity meta info of the object, which has no version, or "" if the SP has none.
func expectPromoteShadowIntegrity(mock sqlmock.Sqlmock, replacedList string, integrityChecksum, pieceChecksumList string, objectSize int) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT * FROM `shadow_integrity_meta` WHERE object_id = ? and redundancy_index = ? and version = ? LIMIT 1 FOR UPDATE").WithArgs(10, 2, 2).
		WillReturnRows(sqlmock.NewRows(mockIntegrityColumns).AddRow(10, 2, integrityChecksum, pieceChecksumList, 2, objectSize))
	expectReplaceIntegrity(mock, replacedList, integrityChecksum, pieceChecksumList, objectSize)
	mock.ExpectExec("DELETE FROM `shadow_integrity_meta` WHERE (`shadow_integrity_meta`.`object_id`,`shadow_integrity_meta`.`redundancy_index`) IN ((?,?))").
		WithArgs(10, 2).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
}

// expectReplaceIntegrity expects the statements that make version 2 the integrity meta info of the object.
func expectReplaceIntegrity(mock sqlmock.Sqlmock, replacedList string, integrityChecksum, pieceChecksumList string, objectSize int) {
	stored := sqlmock.NewRows(mockIntegrityColumns)
	if replacedList != "" {
		mock.ExpectQuery(mockLockIntegrity).WithArgs(10).WillReturnRows(stored.AddRow(10, 2, "", replacedList, nil, 0))
		mock.ExpectExec(mockInsertOldVersion).
			WithArgs(10, 2, 1, len(util.SplitByComma(replacedList)), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	} else {
		mock.ExpectQuery(mockLockIntegrity).WithArgs(10).WillReturnRows(sqlmock.NewRows(mockIntegrityColumns))
		mock.ExpectExec(mockInsertFirstIntegrity).WithArgs(10, 2, integrityChecksum, pieceChecksumList, objectSize, 2).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(mockLockIntegrity).WithArgs(10).WillReturnRows(stored.AddRow(10, 2, integrityChecksum, pieceChecksumList, 2, objectSize))
	}
	mock.ExpectExec(mockInsertIntegrity).WithArgs(10, 2, integrityChecksum, pieceChecksumList, objectSize, 2).WillReturnResult(sqlmock.NewResult(0, 2))
}

func mockPendingObject(updating bool) *storagetypes.ObjectInfo {
	return &storagetypes.ObjectInfo{Id: sdkmath.NewUint(10), Version: 3, IsUpdating: updating}
}

func TestSpDBImpl_SetPendingIntegrity(t *testing.T) {
	meta := &corespdb.IntegrityMeta{ObjectID: 10, RedundancyIndex: 2, PieceChecksumList: [][]byte{[]byte("a")}, ObjectSize: 1}
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectExec(mockInsertIntegrity).WithArgs(10, 2, "", "61", 1, 3).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	assert.NoError(t, s.SetPendingIntegrity(mockPendingObject(false), meta))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSpDBImpl_SetPendingIntegrityOfUpdate(t *testing.T) {
	meta := &corespdb.IntegrityMeta{ObjectID: 10, RedundancyIndex: 2, PieceChecksumList: [][]byte{[]byte("a")}, ObjectSize: 1}
	cases := []struct {
		name          string
		shadowVersion int64
	}{
		{"no shadow row", 0},
		{"replaces the row of the same version", 3},
		{"keeps the row of the sealed version as the row of the object", 2},
		{"records the row of a version before the sealed one as an old version", 1},
		{"leaves the row of a later version", 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, mock := setupDB(t)
			stored := sqlmock.NewRows(mockIntegrityColumns)
			if tc.shadowVersion != 0 {
				stored.AddRow(10, 2, "6f", "6f6c64", tc.shadowVersion, 7)
			} else {
				stored.AddRow(10, 2, "", "61", 3, 1)
			}
			mock.ExpectBegin()
			mock.ExpectExec(mockInsertFirstShadowIntegrity).WithArgs(10, 2, "", "61", 3, 1).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery(mockLockShadowIntegrity).WithArgs(10, 2).WillReturnRows(stored)
			switch tc.shadowVersion {
			case 4:
				mock.ExpectRollback()
				assert.ErrorIs(t, s.SetPendingIntegrity(mockPendingObject(true), meta), errLaterUpdate)
				assert.NoError(t, mock.ExpectationsWereMet())
				return
			case 2:
				expectReplaceIntegrity(mock, "61,62", "6f", "6f6c64", 7)
			case 1:
				mock.ExpectExec(mockInsertOldVersion).WithArgs(10, 2, 1, 1, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
			}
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
		assert.Equal(t, &corespdb.IntegrityMeta{ObjectID: 10, RedundancyIndex: 2, IntegrityChecksum: []byte{}, PieceChecksumList: [][]byte{[]byte("a")}, ObjectSize: 1, Version: 3}, meta)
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
			shadowRow := func() *sqlmock.Rows {
				return sqlmock.NewRows(mockIntegrityColumns).AddRow(10, 2, "", "61", tc.shadowVersion, 1)
			}
			mock.ExpectQuery(mockSelectShadowIntegrity).WillReturnRows(shadowRow())
			mock.ExpectBegin()
			mock.ExpectExec(mockInsertFirstShadowIntegrity).WithArgs(10, 2, "", tc.wantList, 3, tc.wantSize).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery(mockLockShadowIntegrity).WithArgs(10, 2).WillReturnRows(shadowRow())
			if tc.shadowVersion == 2 {
				expectReplaceIntegrity(mock, "", "", "61", 1)
			}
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
		true:  "UPDATE `shadow_integrity_meta` SET `integrity_checksum`=? WHERE object_id = ? and redundancy_index = ? and version = ?",
	}
	for updating, update := range updates {
		s, mock := setupDB(t)
		mock.ExpectBegin()
		args := []driver.Value{"63", 10, 2}
		if updating {
			args = append(args, 3)
		}
		mock.ExpectExec(update).WithArgs(args...).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()
		assert.NoError(t, s.SetPendingIntegrityChecksum(mockPendingObject(updating), 2, []byte("c")))
		assert.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestSpDBImpl_DropPendingIntegrity(t *testing.T) {
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `integrity_meta_00` WHERE (`integrity_meta_00`.`object_id`,`integrity_meta_00`.`redundancy_index`) IN ((?,?))").
		WithArgs(10, -1).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	assert.NoError(t, s.DropPendingIntegrity(&storagetypes.ObjectInfo{Id: sdkmath.NewUint(10)}, -1))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSpDBImpl_GetSealedIntegrity(t *testing.T) {
	sealedList := [][]byte{hash.GenerateChecksum([]byte("a")), hash.GenerateChecksum([]byte("b"))}
	sealed := hash.GenerateIntegrityHash(sealedList)
	object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(10), Version: 2, Checksums: [][]byte{nil, nil, nil, sealed}}
	sealedRow, otherRow := util.BytesSliceToString(sealedList), util.BytesSliceToString(sealedList[:1])
	cases := []struct {
		name          string
		row           string
		shadowRow     string
		shadowVersion int64
		promotes      bool
		rowAfter      string
	}{
		{"the row of the object", sealedRow, "", 0, false, ""},
		{"the shadow row, which becomes the row of the object", otherRow, sealedRow, 2, true, sealedRow},
		{"the shadow row of an object without a row", "", sealedRow, 2, true, sealedRow},
		{"another caller has made the shadow row the row of the object", otherRow, "", 0, false, sealedRow},
		{"the shadow row of an update with the same data that is not sealed", otherRow, sealedRow, 3, false, otherRow},
		{"no row of the sealed object", otherRow, otherRow, 2, false, otherRow},
		{"no row", "", "", 0, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, mock := setupDB(t)
			row := func(list string) *sqlmock.Rows {
				rows := sqlmock.NewRows(mockIntegrityColumns[:4])
				if list != "" {
					rows.AddRow(10, 2, "", list)
				}
				return rows
			}
			mock.ExpectQuery(mockSelectIntegrity).WillReturnRows(row(tc.row))
			if tc.row != sealedRow {
				for range 2 {
					shadowRows := sqlmock.NewRows(mockIntegrityColumns)
					if tc.shadowRow != "" {
						shadowRows.AddRow(10, 2, "", tc.shadowRow, tc.shadowVersion, 7)
					}
					mock.ExpectQuery(mockSelectShadowIntegrity).WillReturnRows(shadowRows)
					if !tc.promotes {
						break
					}
				}
				if tc.promotes {
					expectPromoteShadowIntegrity(mock, tc.row, "", sealedRow, 7)
				}
				mock.ExpectQuery(mockSelectIntegrity).WillReturnRows(row(tc.rowAfter))
			}
			meta, err := s.GetSealedIntegrity(object, 2)
			if tc.row == sealedRow || tc.rowAfter == sealedRow {
				require.NoError(t, err)
				assert.Equal(t, sealed, meta.IntegrityChecksum)
				assert.Equal(t, sealedList, meta.PieceChecksumList)
			} else {
				assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
			}
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSetSealedIntegrityEndsAfterDeadlocks(t *testing.T) {
	store, mock := setupDB(t)
	deadlock := &mysql.MySQLError{Number: uint16(ErrDeadlockCode)}
	for range integrityTransactionAttempts {
		mock.ExpectBegin()
		mock.ExpectQuery(mockLockIntegrity).WithArgs(10).WillReturnError(deadlock)
		mock.ExpectRollback()
	}

	err := store.SetSealedIntegrity(&corespdb.IntegrityMeta{ObjectID: 10, RedundancyIndex: 2, Version: 2})

	require.ErrorIs(t, err, deadlock)
	require.NoError(t, mock.ExpectationsWereMet())
}
