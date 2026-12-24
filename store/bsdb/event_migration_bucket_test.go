package bsdb

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/forbole/juno/v4/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBsDBImpl_GetEventMigrationBucketByBucketID checks that the latest migration event is returned
// whether or not it has ended, and that a cancel, a reject and a completion all end it.
func TestBsDBImpl_GetEventMigrationBucketByBucketID(t *testing.T) {
	const (
		dstSPID  = uint32(3)
		createAt = int64(10)
	)
	endTables := []string{EventCancelMigrationTableName, EventRejectMigrateTableName, EventCompleteMigrationTableName}
	for _, endedBy := range append(endTables, "") { // empty means still active
		t.Run("ended by "+endedBy, func(t *testing.T) {
			s, mock := setupDBRegexp(t)
			mock.ExpectQuery(regexp.QuoteMeta("FROM `" + EventMigrationTableName + "`")).
				WillReturnRows(sqlmock.NewRows([]string{"dst_primary_sp_id", "create_at"}).AddRow(dstSPID, createAt))
			for _, table := range endTables {
				count := 0
				if table == endedBy {
					count = 1
				}
				mock.ExpectQuery(regexp.QuoteMeta("SELECT count(*) FROM `"+table+"` WHERE bucket_id = ? and create_at >= ?")).
					WithArgs(sqlmock.AnyArg(), createAt).
					WillReturnRows(sqlmock.NewRows([]string{"count(*)"}).AddRow(count))
				if table == endedBy {
					break
				}
			}

			event, err := s.GetEventMigrationBucketByBucketID(common.HexToHash("0x7"))
			require.NotNil(t, event)
			assert.Equal(t, dstSPID, event.DstPrimarySpId)
			if endedBy == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, ErrMigrationEnded)
			}
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
