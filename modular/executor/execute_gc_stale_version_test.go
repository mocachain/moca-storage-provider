package executor

import (
	"context"
	"errors"
	"fmt"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

// staleVersionGC runs the gc stale version object task of a shadow integrity meta with two pieces of object 1,
// against the given object on chain and the given integrity metas of the object, and returns what it changed.
func staleVersionGC(t *testing.T, redundancyIndex int32, version int64, object *storagetypes.ObjectInfo,
	integrityMetas ...*corespdb.IntegrityMeta,
) (changes []string, err error) {
	t.Helper()
	e := setup(t)
	ctrl := gomock.NewController(t)
	chain := consensus.NewMockConsensus(ctrl)
	e.baseApp.SetConsensus(chain)
	if object == nil {
		chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").Return(nil, errors.New("No such object"))
	} else {
		chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").Return(object, nil)
	}
	pieceOp := piecestore.NewMockPieceOp(ctrl)
	e.baseApp.SetPieceOp(pieceOp)
	pieceOp.EXPECT().SegmentPieceKey(uint64(1), gomock.Any(), gomock.Any()).DoAndReturn(func(_ uint64, segment uint32, version int64) string {
		return fmt.Sprintf("segment %d v%d", segment, version)
	}).AnyTimes()
	pieceOp.EXPECT().ECPieceKey(uint64(1), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ uint64, segment, index uint32, version int64) string {
		return fmt.Sprintf("piece %d of SP %d v%d", segment, index, version)
	}).AnyTimes()
	pieces := piecestore.NewMockPieceStore(ctrl)
	e.baseApp.SetPieceStore(pieces)
	pieces.EXPECT().DeletePiece(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, key string) error {
		changes = append(changes, "delete "+key)
		return nil
	}).AnyTimes()
	db := corespdb.NewMockSPDB(ctrl)
	e.baseApp.SetGfSpDB(db)
	db.EXPECT().GetObjectIntegrity(uint64(1), gomock.Any()).DoAndReturn(func(_ uint64, index int32) (*corespdb.IntegrityMeta, error) {
		for _, meta := range integrityMetas {
			if meta.RedundancyIndex == index {
				return meta, nil
			}
		}
		return nil, gorm.ErrRecordNotFound
	}).AnyTimes()
	db.EXPECT().ListIntegrityMetaByObjectIDRange(int64(1), int64(2), true).Return(integrityMetas, nil).AnyTimes()
	db.EXPECT().DeleteObjectIntegrity(uint64(1), gomock.Any()).DoAndReturn(func(_ uint64, index int32) error {
		changes = append(changes, fmt.Sprintf("delete integrity %d", index))
		return nil
	}).AnyTimes()
	db.EXPECT().SetObjectIntegrity(gomock.Any()).DoAndReturn(func(meta *corespdb.IntegrityMeta) error {
		changes = append(changes, fmt.Sprintf("set integrity %d to %s", meta.RedundancyIndex, meta.IntegrityChecksum))
		return nil
	}).AnyTimes()
	db.EXPECT().DeleteShadowObjectIntegrity(uint64(1), gomock.Any(), gomock.Any()).DoAndReturn(func(_ uint64, index int32, version int64) error {
		changes = append(changes, fmt.Sprintf("delete shadow integrity %d v%d", index, version))
		return nil
	}).AnyTimes()

	task := &gfsptask.GfSpGCStaleVersionObjectTask{}
	task.InitGCStaleVersionObjectTask(0, 1, redundancyIndex, []byte("new"), [][]byte{[]byte("a"), []byte("b")}, version, 16, 0)
	err = e.gcStaleVersionObjectFromShadowIntegrityMeta(context.Background(), task)
	return changes, err
}

func TestGCStaleVersionObject(t *testing.T) {
	const primary = piecestore.PrimarySPRedundancyIndex
	object := func(version int64, updating bool) *storagetypes.ObjectInfo {
		return &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), Version: version, IsUpdating: updating}
	}
	oldPrimary := &corespdb.IntegrityMeta{ObjectID: 1, RedundancyIndex: primary, PieceChecksumList: [][]byte{[]byte("o")}}
	oldSecondary := &corespdb.IntegrityMeta{ObjectID: 1, RedundancyIndex: 2, PieceChecksumList: [][]byte{[]byte("o")}}
	dropPrimary := []string{"delete segment 0 v2", "delete segment 1 v2", "delete shadow integrity -1 v2"}
	cases := []struct {
		name            string
		redundancyIndex int32
		object          *storagetypes.ObjectInfo
		integrityMetas  []*corespdb.IntegrityMeta
		want            []string
	}{
		{"the object is deleted", primary, nil, nil, dropPrimary},
		{"a later version is sealed", primary, object(3, false), nil, dropPrimary},
		{"the update is cancelled", primary, object(1, false), nil, dropPrimary},
		{"the update is not sealed yet", primary, object(1, true), nil, nil},
		{
			"the version is sealed, primary", primary, object(2, false), []*corespdb.IntegrityMeta{oldPrimary, oldSecondary},
			[]string{"delete segment 0 v1", "delete integrity -1", "set integrity -1 to new", "delete shadow integrity -1 v2"},
		},
		{
			"the version is sealed and the object is updated again", primary, object(2, true), []*corespdb.IntegrityMeta{oldPrimary},
			[]string{"delete segment 0 v1", "delete integrity -1", "set integrity -1 to new", "delete shadow integrity -1 v2"},
		},
		{
			"the version is sealed, secondary", 2, object(2, false), []*corespdb.IntegrityMeta{oldPrimary, oldSecondary},
			[]string{"delete piece 0 of SP 2 v1", "delete integrity 2", "set integrity 2 to new", "delete shadow integrity 2 v2"},
		},
		{
			"the version is sealed, secondary without integrity meta", 2, object(2, false), []*corespdb.IntegrityMeta{oldPrimary},
			[]string{"set integrity 2 to new", "delete shadow integrity 2 v2"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changes, err := staleVersionGC(t, tc.redundancyIndex, 2, tc.object, tc.integrityMetas...)
			assert.NoError(t, err)
			assert.Equal(t, tc.want, changes)
		})
	}
}

func TestGCStaleVersionObject_PrimaryWithoutIntegrityMeta(t *testing.T) {
	object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), Version: 2}
	changes, err := staleVersionGC(t, piecestore.PrimarySPRedundancyIndex, 2, object)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	assert.Empty(t, changes)
}
