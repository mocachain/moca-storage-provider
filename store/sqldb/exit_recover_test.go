package sqldb

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"

	"github.com/mocachain/moca-storage-provider/core/spdb"
)

func TestSpDBImpl_ListRecoverGVGStats(t *testing.T) {
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `recover_gvg_stats` ORDER BY virtual_group_id asc").
		WillReturnRows(sqlmock.NewRows([]string{"virtual_group_id", "virtual_group_family_id", "redundancy_index", "start_after", "next_start_after", "limit", "status", "object_count"}).
			AddRow(1, 7, -1, 10, 20, 50, 1, 3).
			AddRow(2, 0, 2, 0, 0, 50, 0, 0))

	stats, err := s.ListRecoverGVGStats()

	assert.NoError(t, err)
	assert.Equal(t, []*spdb.RecoverGVGStats{
		{VirtualGroupID: 1, VirtualGroupFamilyID: 7, RedundancyIndex: -1, StartAfter: 10, NextStartAfter: 20, Limit: 50, Status: spdb.Processed, ObjectCount: 3},
		{VirtualGroupID: 2, RedundancyIndex: 2, Limit: 50, Status: spdb.Processing},
	}, stats)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSpDBImpl_DeleteRecoverFailedObjectsByGVG(t *testing.T) {
	s, mock := setupDB(t)
	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `recover_failed_object` WHERE virtual_group_id = ?").
		WithArgs(1).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	assert.NoError(t, s.DeleteRecoverFailedObjectsByGVG(1))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSpDBImpl_GetRecoverFailedObjects(t *testing.T) {
	s, mock := setupDB(t)
	mock.ExpectQuery("SELECT * FROM `recover_failed_object` WHERE virtual_group_id IN (?,?) AND retry <= ? ORDER BY object_id asc LIMIT 50").
		WithArgs(5, 6, 4).
		WillReturnRows(sqlmock.NewRows([]string{"object_id", "virtual_group_id", "redundancy_index", "retry"}).AddRow(91, 6, -1, 2))

	failed, err := s.GetRecoverFailedObjects([]uint32{5, 6}, 4, 50)

	assert.NoError(t, err)
	assert.Equal(t, []*spdb.RecoverFailedObject{{ObjectID: 91, VirtualGroupID: 6, RedundancyIndex: -1, RetryTime: 2}}, failed)
	assert.NoError(t, mock.ExpectationsWereMet())
}
