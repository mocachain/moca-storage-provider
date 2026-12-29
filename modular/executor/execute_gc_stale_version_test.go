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

const staleVersionTaskTime = int64(1000)

// staleVersionGC runs the gc stale version object task of a shadow integrity meta or an old version with two pieces
// of object 1, against the given object on chain, and returns what it changed. shadowVersion is the version of the
// shadow integrity meta that the SP has, and replacedAt the time in its record of the old version, or 0 without them.
func staleVersionGC(t *testing.T, redundancyIndex int32, version int64, object *storagetypes.ObjectInfo, shadowVersion, replacedAt int64) (changes []string, err error) {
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
	db.EXPECT().PromoteShadowObjectIntegrity(uint64(1), gomock.Any(), gomock.Any()).DoAndReturn(func(_ uint64, index int32, version int64) error {
		changes = append(changes, fmt.Sprintf("promote shadow integrity %d v%d", index, version))
		return nil
	}).AnyTimes()
	db.EXPECT().GetShadowObjectIntegrity(uint64(1), redundancyIndex).DoAndReturn(func(uint64, int32) (*corespdb.ShadowIntegrityMeta, error) {
		if shadowVersion == 0 {
			return nil, gorm.ErrRecordNotFound
		}
		return &corespdb.ShadowIntegrityMeta{Version: shadowVersion}, nil
	}).AnyTimes()
	db.EXPECT().GetOldVersion(uint64(1), redundancyIndex, version).DoAndReturn(func(uint64, int32, int64) (*corespdb.OldVersion, error) {
		if replacedAt == 0 {
			return nil, gorm.ErrRecordNotFound
		}
		return &corespdb.OldVersion{Version: version, ReplacedAt: replacedAt}, nil
	}).AnyTimes()
	db.EXPECT().DeleteOldVersion(uint64(1), gomock.Any(), gomock.Any()).DoAndReturn(func(_ uint64, index int32, version int64) error {
		changes = append(changes, fmt.Sprintf("delete old version %d v%d", index, version))
		return nil
	}).AnyTimes()
	db.EXPECT().DeleteShadowObjectIntegrity(uint64(1), gomock.Any(), gomock.Any()).DoAndReturn(func(_ uint64, index int32, version int64) error {
		changes = append(changes, fmt.Sprintf("delete shadow integrity %d v%d", index, version))
		return nil
	}).AnyTimes()

	task := &gfsptask.GfSpGCStaleVersionObjectTask{}
	task.InitGCStaleVersionObjectTask(0, 1, redundancyIndex, []byte("new"), [][]byte{[]byte("a"), []byte("b")}, version, 16, 0)
	task.SetCreateTime(staleVersionTaskTime)
	err = e.gcStaleVersionObjectFromShadowIntegrityMeta(context.Background(), task)
	return changes, err
}

func TestGCStaleVersionObject(t *testing.T) {
	const primary = piecestore.PrimarySPRedundancyIndex
	object := func(version int64, updating bool) *storagetypes.ObjectInfo {
		return &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), Version: version, IsUpdating: updating}
	}
	dropPrimary := []string{"delete segment 0 v2", "delete segment 1 v2", "delete old version -1 v2", "delete shadow integrity -1 v2"}
	cases := []struct {
		name            string
		redundancyIndex int32
		object          *storagetypes.ObjectInfo
		shadowVersion   int64
		replacedAt      int64
		want            []string
	}{
		{"the object is deleted", primary, nil, 2, 0, dropPrimary},
		{"a later version is sealed, this one was not", primary, object(3, false), 2, 0, dropPrimary},
		{"a later version is sealed, this one is an old version", primary, object(3, false), 0, staleVersionTaskTime - 1, dropPrimary},
		{"a later version is sealed, this one is an old version and the next update has a shadow integrity meta", primary, object(3, true), 4, staleVersionTaskTime - 1, dropPrimary},
		{"a later version is sealed, this one was replaced after the task was created", primary, object(3, false), 0, staleVersionTaskTime, nil},
		{"a later version is sealed, this one is deleted already", primary, object(3, false), 0, 0, nil},
		{"the update is cancelled", primary, object(1, false), 2, 0, dropPrimary},
		{"the update is not sealed yet", primary, object(1, true), 2, 0, nil},
		{"the version is sealed, primary", primary, object(2, false), 2, 0, []string{"promote shadow integrity -1 v2"}},
		{"the version is sealed and the object is updated again", primary, object(2, true), 2, 0, []string{"promote shadow integrity -1 v2"}},
		{"the version is sealed, secondary", 2, object(2, false), 2, 0, []string{"promote shadow integrity 2 v2"}},
		{
			"a later version is sealed, secondary", 2, object(3, false), 2, 0,
			[]string{"delete piece 0 of SP 2 v2", "delete piece 1 of SP 2 v2", "delete old version 2 v2", "delete shadow integrity 2 v2"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changes, err := staleVersionGC(t, tc.redundancyIndex, 2, tc.object, tc.shadowVersion, tc.replacedAt)
			assert.NoError(t, err)
			assert.Equal(t, tc.want, changes)
		})
	}
}
