package bsdb

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// The swap outs, completions and cancels of an sp are listed in the order of the chain: a caller that keeps the last one
// of a family or gvg has the latest.
func TestBsDBImpl_ListSwapOutEventsInOrder(t *testing.T) {
	s, mock := setupDBRegexp(t)
	for _, query := range []string{
		"FROM `" + EventSwapOutTableName + "` WHERE storage_provider_id = ?",
		"FROM `" + EventCompleteSwapOutTableName + "` WHERE src_storage_provider_id = ?",
		"FROM `" + EventCancelSwapOutTableName + "` WHERE storage_provider_id = ?",
	} {
		mock.ExpectQuery(regexp.QuoteMeta(query+" and create_at <= ? ORDER BY create_at, id")).WithArgs(uint32(1), uint64(50)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "create_at"}).AddRow(9, 10).AddRow(3, 40))
	}

	events, completed, cancelled, err := s.ListSwapOutEvents(50, 1)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Equal(t, []int64{10, 40}, []int64{events[0].CreateAt, events[1].CreateAt})
	require.Equal(t, []int64{10, 40}, []int64{completed[0].CreateAt, completed[1].CreateAt})
	require.Equal(t, []int64{10, 40}, []int64{cancelled[0].CreateAt, cancelled[1].CreateAt})
}
