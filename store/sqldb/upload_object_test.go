package sqldb

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	storetypes "github.com/mocachain/moca-storage-provider/store/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"
)

const (
	mockCountUploadProgress  = "SELECT count(*) FROM `upload_object_progress` WHERE object_id = ? and object_updated_at = ?"
	mockDeleteUploadProgress = "DELETE FROM `upload_object_progress` WHERE `upload_object_progress`.`object_id` = ?"
	mockInsertUploadProgress = "INSERT INTO `upload_object_progress` (`task_state`,`global_virtual_group_id`,`task_state_description`,`error_description`,`secondary_endpoints`,`secondary_signatures`,`create_timestamp_second`,`update_timestamp_second`,`is_agent_upload`,`object_updated_at`,`object_id`) VALUES (?,?,?,?,?,?,?,?,?,?,?)"
)

func TestSpDBImpl_InsertUploadProgress(t *testing.T) {
	object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(10), Version: 3, IsUpdating: true, UpdatedAt: 77}
	cases := []struct {
		name       string
		sameUpdate int
		insertErr  error
	}{
		{"deletes what an earlier upload left", 0, nil},
		{"keeps the progress of the same update", 1, &mysql.MySQLError{Number: uint16(ErrDuplicateEntryCode), Message: "Duplicate entry"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, mock := setupDB(t)
			mock.ExpectQuery(mockCountUploadProgress).WithArgs(10, 77).WillReturnRows(sqlmock.NewRows([]string{"count(*)"}).AddRow(tc.sameUpdate))
			if tc.sameUpdate == 0 {
				mock.ExpectBegin()
				mock.ExpectExec(mockDeleteUploadProgress).WithArgs(10).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
				mock.ExpectBegin()
				mock.ExpectExec("DELETE FROM `shadow_integrity_meta` WHERE version = ? AND (`shadow_integrity_meta`.`object_id`,`shadow_integrity_meta`.`redundancy_index`) IN ((?,?))").
					WithArgs(3, 10, -1).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			}
			mock.ExpectBegin()
			insert := mock.ExpectExec(mockInsertUploadProgress)
			if tc.insertErr == nil {
				insert.WillReturnResult(sqlmock.NewResult(1, 1))
				mock.ExpectCommit()
			} else {
				insert.WillReturnError(tc.insertErr)
				mock.ExpectRollback()
			}
			err := s.InsertUploadProgress(object, false)
			if tc.insertErr == nil {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, "Duplicate entry")
			}
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSpDBImpl_InsertUploadProgressFailure(t *testing.T) {
	s, mock := setupDB(t)
	mock.ExpectQuery(mockCountUploadProgress).WillReturnRows(sqlmock.NewRows([]string{"count(*)"}).AddRow(1))
	mock.ExpectBegin()
	mock.ExpectExec(mockInsertUploadProgress).WillReturnError(mockDBInternalError)
	mock.ExpectRollback()
	err := s.InsertUploadProgress(&storagetypes.ObjectInfo{Id: sdkmath.NewUint(10)}, false)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
}

func TestSpDBImpl_DeleteUploadProgressSuccess(t *testing.T) {
	objectID := uint64(10)
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `upload_object_progress` WHERE `upload_object_progress`.`object_id` = ?").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	err := s.DeleteUploadProgress(objectID)
	assert.Nil(t, err)
}

func TestSpDBImpl_DeleteUploadProgressFailure(t *testing.T) {
	objectID := uint64(10)
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `upload_object_progress` WHERE `upload_object_progress`.`object_id` = ?").
		WillReturnError(mockDBInternalError)
	mock.ExpectCommit()
	err := s.DeleteUploadProgress(objectID)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
}

func TestSpDBImpl_UpdateUploadProgressSuccess1(t *testing.T) {
	t.Log("Success case description: SecondaryEndpoints is not equal to 0")
	uploadMeta := &corespdb.UploadObjectMeta{
		ObjectID:             10,
		TaskState:            storetypes.TaskState_TASK_STATE_ALLOC_SECONDARY_DONE,
		GlobalVirtualGroupID: 1,
		SecondaryEndpoints:   []string{"a", "b"},
		SecondarySignatures:  [][]byte{[]byte("mock")},
		ErrorDescription:     "no error",
	}
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `upload_object_progress` SET `task_state`=?,`global_virtual_group_id`=?,`task_state_description`=?,`error_description`=?,`secondary_endpoints`=?,`secondary_signatures`=?,`update_timestamp_second`=? WHERE object_id = ?").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	err := s.UpdateUploadProgress(uploadMeta)
	assert.Nil(t, err)
}

func TestSpDBImpl_UpdateUploadProgressSuccess2(t *testing.T) {
	t.Log("Success case description: SecondaryEndpoints is equal to 0")
	uploadMeta := &corespdb.UploadObjectMeta{
		ObjectID:             10,
		TaskState:            storetypes.TaskState_TASK_STATE_ALLOC_SECONDARY_DONE,
		GlobalVirtualGroupID: 1,
		SecondarySignatures:  [][]byte{[]byte("mock")},
		ErrorDescription:     "no error",
	}
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `upload_object_progress` SET `task_state`=?,`task_state_description`=?,`error_description`=?,`update_timestamp_second`=? WHERE object_id = ?").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	err := s.UpdateUploadProgress(uploadMeta)
	assert.Nil(t, err)
}

func TestSpDBImpl_UpdateUploadProgressFailure1(t *testing.T) {
	t.Log("Failure case description: SecondaryEndpoints is not equal to 0 returns error")
	uploadMeta := &corespdb.UploadObjectMeta{
		ObjectID:             10,
		TaskState:            storetypes.TaskState_TASK_STATE_ALLOC_SECONDARY_DONE,
		GlobalVirtualGroupID: 1,
		SecondaryEndpoints:   []string{"a", "b"},
		SecondarySignatures:  [][]byte{[]byte("mock")},
		ErrorDescription:     "no error",
	}
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `upload_object_progress` SET `task_state`=?,`global_virtual_group_id`=?,`task_state_description`=?,`error_description`=?,`secondary_endpoints`=?,`secondary_signatures`=?,`update_timestamp_second`=? WHERE object_id = ?").
		WillReturnError(mockDBInternalError)
	mock.ExpectRollback()
	mock.ExpectCommit()
	err := s.UpdateUploadProgress(uploadMeta)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
}

func TestSpDBImpl_UpdateUploadProgressFailure2(t *testing.T) {
	t.Log("Failure case description: SecondaryEndpoints is equal to 0 returns error")
	uploadMeta := &corespdb.UploadObjectMeta{
		ObjectID:             10,
		TaskState:            storetypes.TaskState_TASK_STATE_ALLOC_SECONDARY_DONE,
		GlobalVirtualGroupID: 1,
		SecondarySignatures:  [][]byte{[]byte("mock")},
		ErrorDescription:     "no error",
	}
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `upload_object_progress` SET `task_state`=?,`task_state_description`=?,`error_description`=?,`update_timestamp_second`=? WHERE object_id = ?").
		WillReturnError(mockDBInternalError)
	mock.ExpectRollback()
	mock.ExpectCommit()
	err := s.UpdateUploadProgress(uploadMeta)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
}

func TestSpDBImpl_GetUploadStateSuccess(t *testing.T) {
	objectID := uint64(1)
	u := &UploadObjectProgressTable{
		ObjectID:              objectID,
		TaskState:             2,
		GlobalVirtualGroupID:  1,
		TaskStateDescription:  "mockTaskStateDescription",
		ErrorDescription:      "no error",
		SecondaryEndpoints:    "mockEndpoint",
		SecondarySignatures:   "mockSig",
		CreateTimestampSecond: 1,
		UpdateTimestampSecond: 1,
	}
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `upload_object_progress` WHERE object_id = ? ORDER BY `upload_object_progress`.`object_id` LIMIT 1").
		WithArgs(objectID).WillReturnRows(sqlmock.NewRows([]string{
		"object_id", "task_state", "global_virtual_group_id", "task_state_description",
		"error_description", "secondary_endpoints", "secondary_signatures", "create_timestamp_second", "update_timestamp_second",
	}).
		AddRow(u.ObjectID, u.TaskState, u.GlobalVirtualGroupID, u.TaskStateDescription, u.ErrorDescription, u.SecondaryEndpoints,
			u.SecondarySignatures, u.CreateTimestampSecond, u.UpdateTimestampSecond))
	result1, result2, err := s.GetUploadState(objectID)
	assert.Nil(t, err)
	assert.Equal(t, storetypes.TaskState(2), result1)
	assert.Equal(t, "no error", result2)
}

func TestSpDBImpl_GetUploadStateFailure(t *testing.T) {
	objectID := uint64(1)
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `upload_object_progress` WHERE object_id = ? ORDER BY `upload_object_progress`.`object_id` LIMIT 1").
		WillReturnError(mockDBInternalError)
	result1, result2, err := s.GetUploadState(objectID)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
	assert.Equal(t, storetypes.TaskState(0), result1)
	assert.Equal(t, "failed to query upload table", result2)
}

func TestSpDBImpl_GetUploadProgress(t *testing.T) {
	const query = "SELECT * FROM `upload_object_progress` WHERE object_id = ? LIMIT 1"
	s, mock := setupDB(t)
	mock.ExpectQuery(query).WithArgs(uint64(10)).WillReturnRows(sqlmock.NewRows([]string{
		"object_id", "task_state", "global_virtual_group_id", "secondary_endpoints", "secondary_signatures",
		"error_description", "create_timestamp_second", "is_agent_upload", "object_updated_at",
	}).AddRow(10, 6, 7, "sp2,sp4", "0a,0b", "expired", 2, true, 3))
	progress, err := s.GetUploadProgress(10)
	assert.NoError(t, err)
	assert.Equal(t, &corespdb.UploadObjectMeta{
		ObjectID: 10, TaskState: 6, GlobalVirtualGroupID: 7, SecondaryEndpoints: []string{"sp2", "sp4"},
		SecondarySignatures: [][]byte{{0x0a}, {0x0b}}, ErrorDescription: "expired", CreateTimeStampSecond: 2,
		IsAgentUpload: true, ObjectUpdatedAt: 3,
	}, progress)

	for _, dbErr := range []error{gorm.ErrRecordNotFound, mockDBInternalError} {
		mock.ExpectQuery(query).WillReturnError(dbErr)
		_, err = s.GetUploadProgress(10)
		assert.ErrorIs(t, err, dbErr)
	}
}

func TestSpDBImpl_GetUploadMetasToRejectUnsealByRangeTSReadsTheSealFields(t *testing.T) {
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `upload_object_progress` WHERE create_timestamp_second > ? and create_timestamp_second <= ? ORDER BY create_timestamp_second ASC LIMIT 2").
		WithArgs(int64(1), int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{
			"object_id", "global_virtual_group_id", "secondary_endpoints", "secondary_signatures",
			"create_timestamp_second", "is_agent_upload", "object_updated_at",
		}).
			AddRow(10, 7, "sp2,sp4", "0a,0b", 2, true, 9).
			AddRow(11, 0, "", "not hex", 3, false, 0))

	result, err := s.GetUploadMetasToRejectUnsealByRangeTS(2, 1, 5)
	assert.NoError(t, err)
	assert.Len(t, result, 2)
	assert.Equal(t, &corespdb.UploadObjectMeta{
		ObjectID: 10, GlobalVirtualGroupID: 7, SecondaryEndpoints: []string{"sp2", "sp4"},
		SecondarySignatures: [][]byte{{0x0a}, {0x0b}}, CreateTimeStampSecond: 2, IsAgentUpload: true, ObjectUpdatedAt: 9,
	}, result[0])
	assert.Equal(t, uint64(11), result[1].ObjectID)
}

// The manager knows by the start of the upload and the time of its update whether a listed upload is still the one of the object.
func TestSpDBImpl_GetUploadMetasReadTheStartAndTheUpdateTime(t *testing.T) {
	const (
		byState   = "SELECT * FROM `upload_object_progress` WHERE task_state IN (?,?) ORDER BY update_timestamp_second DESC LIMIT 1"
		byStartTS = "SELECT * FROM `upload_object_progress` WHERE task_state IN (?,?,?) and create_timestamp_second > ? ORDER BY create_timestamp_second ASC LIMIT 1"
		byRangeTS = "SELECT * FROM `upload_object_progress` WHERE create_timestamp_second > ? and create_timestamp_second <= ? ORDER BY create_timestamp_second ASC LIMIT 1"
	)
	for name, tt := range map[string]struct {
		query string
		list  func(s *SpDBImpl) ([]*corespdb.UploadObjectMeta, error)
	}{
		"replicate": {byState, func(s *SpDBImpl) ([]*corespdb.UploadObjectMeta, error) {
			return s.GetUploadMetasToReplicate(1, 1000)
		}},
		"seal": {byState, func(s *SpDBImpl) ([]*corespdb.UploadObjectMeta, error) {
			return s.GetUploadMetasToSeal(1, 1000)
		}},
		"replicate by start": {byStartTS, func(s *SpDBImpl) ([]*corespdb.UploadObjectMeta, error) {
			return s.GetUploadMetasToReplicateByStartTS(1, 0)
		}},
		"seal by start": {byStartTS, func(s *SpDBImpl) ([]*corespdb.UploadObjectMeta, error) {
			return s.GetUploadMetasToSealByStartTS(1, 0)
		}},
		"reject by range": {byRangeTS, func(s *SpDBImpl) ([]*corespdb.UploadObjectMeta, error) {
			return s.GetUploadMetasToRejectUnsealByRangeTS(1, 0, 50)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s, mock := setupDB(t)
			mock.ExpectQuery(tt.query).WillReturnRows(sqlmock.NewRows([]string{
				"object_id", "secondary_signatures", "create_timestamp_second", "update_timestamp_second", "object_updated_at",
			}).AddRow(10, "0a,0b", 41, GetCurrentUnixTime(), 43))
			result, err := tt.list(s)
			assert.NoError(t, err)
			if assert.Len(t, result, 1) {
				assert.Equal(t, int64(41), result[0].CreateTimeStampSecond)
				assert.Equal(t, int64(43), result[0].ObjectUpdatedAt)
			}
		})
	}
}

func TestSpDBImpl_GetUploadMetasToReplicateSuccess1(t *testing.T) {
	t.Log("Success case description: not expired")
	var (
		limit         = 1
		timeoutSecond = GetCurrentUnixTime()
		u             = &UploadObjectProgressTable{
			ObjectID:              10,
			TaskState:             2,
			GlobalVirtualGroupID:  1,
			TaskStateDescription:  "mockTaskStateDescription",
			ErrorDescription:      "no error",
			SecondaryEndpoints:    "mockEndpoint",
			SecondarySignatures:   "mockSig",
			CreateTimestampSecond: 1,
			UpdateTimestampSecond: 1,
		}
	)
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `upload_object_progress` WHERE task_state IN (?,?) ORDER BY update_timestamp_second DESC LIMIT 1").
		WillReturnRows(sqlmock.NewRows([]string{
			"object_id", "task_state", "global_virtual_group_id", "task_state_description",
			"error_description", "secondary_endpoints", "secondary_signatures", "create_timestamp_second", "update_timestamp_second",
		}).AddRow(
			u.ObjectID, u.TaskState, u.GlobalVirtualGroupID, u.TaskStateDescription, u.ErrorDescription, u.SecondaryEndpoints,
			u.SecondarySignatures, u.CreateTimestampSecond, u.UpdateTimestampSecond))
	result, err := s.GetUploadMetasToReplicate(limit, timeoutSecond)
	assert.Nil(t, err)
	assert.Equal(t, 1, len(result))
	assert.Equal(t, u.CreateTimestampSecond, result[0].CreateTimeStampSecond)
}

func TestSpDBImpl_GetUploadMetasToReplicateSuccess2(t *testing.T) {
	t.Log("Success case description: expired")
	var (
		limit         = 1
		timeoutSecond = int64(1)
		u             = &UploadObjectProgressTable{
			ObjectID:              10,
			TaskState:             2,
			GlobalVirtualGroupID:  1,
			TaskStateDescription:  "mockTaskStateDescription",
			ErrorDescription:      "no error",
			SecondaryEndpoints:    "mockEndpoint",
			SecondarySignatures:   "mockSig",
			CreateTimestampSecond: 1,
			UpdateTimestampSecond: 1,
		}
	)
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `upload_object_progress` WHERE task_state IN (?,?) ORDER BY update_timestamp_second DESC LIMIT 1").
		WillReturnRows(sqlmock.NewRows([]string{
			"object_id", "task_state", "global_virtual_group_id", "task_state_description",
			"error_description", "secondary_endpoints", "secondary_signatures", "create_timestamp_second", "update_timestamp_second",
		}).AddRow(
			u.ObjectID, u.TaskState, u.GlobalVirtualGroupID, u.TaskStateDescription, u.ErrorDescription, u.SecondaryEndpoints,
			u.SecondarySignatures, u.CreateTimestampSecond, u.UpdateTimestampSecond))
	result, err := s.GetUploadMetasToReplicate(limit, timeoutSecond)
	assert.Nil(t, err)
	assert.Equal(t, 0, len(result))
}

func TestSpDBImpl_GetUploadMetasToReplicateFailure(t *testing.T) {
	var (
		limit         = 1
		timeoutSecond = int64(1)
	)
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `upload_object_progress` WHERE task_state IN (?,?) ORDER BY update_timestamp_second DESC LIMIT 1").
		WillReturnError(mockDBInternalError)
	result, err := s.GetUploadMetasToReplicate(limit, timeoutSecond)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
	assert.Nil(t, result)
}

func TestSpDBImpl_GetUploadMetasToSealSuccess1(t *testing.T) {
	t.Log("Success case description: not expired")
	var (
		limit         = 1
		timeoutSecond = GetCurrentUnixTime()
		u             = &UploadObjectProgressTable{
			ObjectID:              10,
			TaskState:             2,
			GlobalVirtualGroupID:  1,
			TaskStateDescription:  "mockTaskStateDescription",
			ErrorDescription:      "no error",
			SecondaryEndpoints:    "mockEndpoint",
			SecondarySignatures:   "6e340b9cffb37a989ca544e6bb780a2c78901d3fb33738768511a30617afa01d",
			CreateTimestampSecond: 1,
			UpdateTimestampSecond: 1,
		}
	)
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `upload_object_progress` WHERE task_state IN (?,?) ORDER BY update_timestamp_second DESC LIMIT 1").
		WillReturnRows(sqlmock.NewRows([]string{
			"object_id", "task_state", "global_virtual_group_id", "task_state_description",
			"error_description", "secondary_endpoints", "secondary_signatures", "create_timestamp_second", "update_timestamp_second",
		}).AddRow(
			u.ObjectID, u.TaskState, u.GlobalVirtualGroupID, u.TaskStateDescription, u.ErrorDescription, u.SecondaryEndpoints,
			u.SecondarySignatures, u.CreateTimestampSecond, u.UpdateTimestampSecond))
	result, err := s.GetUploadMetasToSeal(limit, timeoutSecond)
	assert.Nil(t, err)
	assert.Equal(t, 1, len(result))
	assert.Equal(t, u.CreateTimestampSecond, result[0].CreateTimeStampSecond)
}

func TestSpDBImpl_GetUploadMetasToSealSuccess2(t *testing.T) {
	t.Log("Success case description: expired")
	var (
		limit         = 1
		timeoutSecond = int64(1)
		u             = &UploadObjectProgressTable{
			ObjectID:              10,
			TaskState:             2,
			GlobalVirtualGroupID:  1,
			TaskStateDescription:  "mockTaskStateDescription",
			ErrorDescription:      "no error",
			SecondaryEndpoints:    "mockEndpoint",
			SecondarySignatures:   "6e340b9cffb37a989ca544e6bb780a2c78901d3fb33738768511a30617afa01d",
			CreateTimestampSecond: 1,
			UpdateTimestampSecond: 1,
		}
	)
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `upload_object_progress` WHERE task_state IN (?,?) ORDER BY update_timestamp_second DESC LIMIT 1").
		WillReturnRows(sqlmock.NewRows([]string{
			"object_id", "task_state", "global_virtual_group_id", "task_state_description",
			"error_description", "secondary_endpoints", "secondary_signatures", "create_timestamp_second", "update_timestamp_second",
		}).AddRow(
			u.ObjectID, u.TaskState, u.GlobalVirtualGroupID, u.TaskStateDescription, u.ErrorDescription, u.SecondaryEndpoints,
			u.SecondarySignatures, u.CreateTimestampSecond, u.UpdateTimestampSecond))
	result, err := s.GetUploadMetasToSeal(limit, timeoutSecond)
	assert.Nil(t, err)
	assert.Equal(t, 0, len(result))
}

func TestSpDBImpl_GetUploadMetasToSealFailure1(t *testing.T) {
	t.Log("Failure case description: mock query db returns error")
	var (
		limit         = 1
		timeoutSecond = int64(1)
	)
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `upload_object_progress` WHERE task_state IN (?,?) ORDER BY update_timestamp_second DESC LIMIT 1").
		WillReturnError(mockDBInternalError)
	result, err := s.GetUploadMetasToSeal(limit, timeoutSecond)
	assert.Contains(t, err.Error(), mockDBInternalError.Error())
	assert.Nil(t, result)
}

func TestSpDBImpl_GetUploadMetasToSealFailure2(t *testing.T) {
	t.Log("Failure case description: convert string to bytes slice returns error")
	var (
		limit         = 1
		timeoutSecond = GetCurrentUnixTime()
		u             = &UploadObjectProgressTable{
			ObjectID:              10,
			TaskState:             2,
			GlobalVirtualGroupID:  1,
			TaskStateDescription:  "mockTaskStateDescription",
			ErrorDescription:      "no error",
			SecondaryEndpoints:    "mockEndpoint",
			SecondarySignatures:   "mockSig",
			CreateTimestampSecond: 1,
			UpdateTimestampSecond: 1,
		}
	)
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `upload_object_progress` WHERE task_state IN (?,?) ORDER BY update_timestamp_second DESC LIMIT 1").
		WillReturnRows(sqlmock.NewRows([]string{
			"object_id", "task_state", "global_virtual_group_id", "task_state_description",
			"error_description", "secondary_endpoints", "secondary_signatures", "create_timestamp_second", "update_timestamp_second",
		}).AddRow(
			u.ObjectID, u.TaskState, u.GlobalVirtualGroupID, u.TaskStateDescription, u.ErrorDescription, u.SecondaryEndpoints,
			u.SecondarySignatures, u.CreateTimestampSecond, u.UpdateTimestampSecond))
	result, err := s.GetUploadMetasToSeal(limit, timeoutSecond)
	assert.Equal(t, err.Error(), "encoding/hex: invalid byte: U+006D 'm'")
	assert.Nil(t, result)
}

func agentUploadProgressRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"object_id", "task_state", "global_virtual_group_id", "task_state_description", "error_description",
		"secondary_endpoints", "secondary_signatures", "create_timestamp_second", "update_timestamp_second", "is_agent_upload",
	}).AddRow(10, int32(storetypes.TaskState_TASK_STATE_SEAL_OBJECT_ERROR), 1, "mockTaskStateDescription", "no error",
		"mockEndpoint", "6e340b9cffb37a989ca544e6bb780a2c78901d3fb33738768511a30617afa01d",
		GetCurrentUnixTime(), GetCurrentUnixTime(), true)
}

func TestSpDBImpl_GetUploadMetasToReplicateKeepsAgentUpload(t *testing.T) {
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `upload_object_progress` WHERE task_state IN (?,?) ORDER BY update_timestamp_second DESC LIMIT 1").
		WillReturnRows(agentUploadProgressRows())
	result, err := s.GetUploadMetasToReplicate(1, GetCurrentUnixTime())
	assert.Nil(t, err)
	assert.Equal(t, 1, len(result))
	assert.True(t, result[0].IsAgentUpload)
}

func TestSpDBImpl_GetUploadMetasToSealByStartTSKeepsAgentUpload(t *testing.T) {
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `upload_object_progress` WHERE task_state IN (?,?,?) and create_timestamp_second > ? ORDER BY create_timestamp_second ASC LIMIT 1").
		WillReturnRows(agentUploadProgressRows())
	result, err := s.GetUploadMetasToSealByStartTS(1, 0)
	assert.Nil(t, err)
	assert.Equal(t, 1, len(result))
	assert.True(t, result[0].IsAgentUpload)
}
