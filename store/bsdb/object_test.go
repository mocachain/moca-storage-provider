package bsdb

import (
	"errors"
	"fmt"
	"math/big"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/forbole/juno/v4/common"
	"github.com/stretchr/testify/assert"
)

func Test_GetObjectsTableName(t *testing.T) {
	objectTableName := GetObjectsTableName("ot005test-bucket")
	assert.Equal(t, "objects_62", objectTableName)
}

// ListObjectsByIDs backs an unauthenticated batch endpoint, so the per-object
// query must constrain results to publicly-readable objects.
func TestBsDBImpl_ListObjectsByIDs_FiltersToPublicRead(t *testing.T) {
	s, mock := setupDBRegexp(t)
	// The object id is first resolved to its bucket name.
	mock.ExpectQuery(`object_id_map`).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_name"}).AddRow("public-bucket"))
	// The per-object query must carry the visibility constraint.
	mock.ExpectQuery(`VISIBILITY_TYPE_PUBLIC_READ`).
		WillReturnRows(sqlmock.NewRows([]string{"object_name"}).AddRow("public-object"))

	objects, err := s.ListObjectsByIDs([]common.Hash{common.HexToHash("0x1")}, false, false)
	assert.NoError(t, err)
	assert.Len(t, objects, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Internal lookups (GetObjectByID for recovery/GC) pass includePrivate=true and
// must resolve private objects: no visibility constraint in the query.
func TestBsDBImpl_ListObjectsByIDs_IncludePrivateSkipsVisibilityFilter(t *testing.T) {
	s, mock := setupDBRegexp(t)
	mock.ExpectQuery(`object_id_map`).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_name"}).AddRow("private-bucket"))
	mock.ExpectQuery(`object_id = \? AND removed = \? LIMIT \?$`).
		WillReturnRows(sqlmock.NewRows([]string{"object_name"}).AddRow("private-object"))

	objects, err := s.ListObjectsByIDs([]common.Hash{common.HexToHash("0x1")}, false, true)
	assert.NoError(t, err)
	assert.Len(t, objects, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// A range of several blocks is cut at DeletedObjectsDefaultSize objects, in the order of block and object id.
func TestBsDBImpl_ListDeletedObjectsByBlockNumberRange_CutsSeveralBlocks(t *testing.T) {
	s, mock := setupDBRegexp(t)
	for shard := 0; shard < ObjectsNumberOfShards; shard++ {
		rows := sqlmock.NewRows([]string{"object_id", "update_at"})
		for i := 0; i < 20; i++ {
			rows.AddRow(common.BigToHash(big.NewInt(int64(shard*20+i))).Bytes(), 9-shard%2)
		}
		mock.ExpectQuery(fmt.Sprintf("FROM `objects_%02d` WHERE .* LIMIT \\?$", shard)).
			WithArgs(8, 9, true, DeletedObjectsDefaultSize).WillReturnRows(rows)
	}

	objects, err := s.ListDeletedObjectsByBlockNumberRange(8, 9, true)
	assert.NoError(t, err)
	assert.Equal(t, DeletedObjectsDefaultSize, len(objects))
	assert.Equal(t, int64(8), objects[0].UpdateAt)
	assert.Equal(t, int64(20), objects[0].ObjectID.Big().Int64())
	assert.Equal(t, int64(9), objects[len(objects)-1].UpdateAt)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// A range of one block is listed without a limit.
func TestBsDBImpl_ListDeletedObjectsByBlockNumberRange_OneBlockIsWhole(t *testing.T) {
	s, mock := setupDBRegexp(t)
	for shard := 0; shard < ObjectsNumberOfShards; shard++ {
		rows := sqlmock.NewRows([]string{"object_id", "update_at"})
		for i := 0; i < 20; i++ {
			rows.AddRow(common.BigToHash(big.NewInt(int64(shard*20+i))).Bytes(), 9)
		}
		mock.ExpectQuery(fmt.Sprintf("FROM `objects_%02d` WHERE .* asc$", shard)).WithArgs(9, 9, true).WillReturnRows(rows)
	}

	objects, err := s.ListDeletedObjectsByBlockNumberRange(9, 9, true)
	assert.NoError(t, err)
	assert.Equal(t, 20*ObjectsNumberOfShards, len(objects))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// A shard that cannot be read fails the list. An incomplete list would look like a block range without more objects.
func TestBsDBImpl_ListDeletedObjectsByBlockNumberRange_FailedShard(t *testing.T) {
	s, mock := setupDBRegexp(t)
	mock.ExpectQuery("FROM `objects_00`").WillReturnError(errors.New("read timeout"))

	objects, err := s.ListDeletedObjectsByBlockNumberRange(8, 9, true)
	assert.ErrorContains(t, err, "read timeout")
	assert.Nil(t, objects)
}
