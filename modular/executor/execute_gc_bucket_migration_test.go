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

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

// A bucket that has migrated to another SP has objects in two virtual groups. The object of the second group has a
// lower id than the object of the first group. The task lists the objects of each group from the first id.
func TestGCBucketMigrationTaskListsEachGroupFromItsFirstObject(t *testing.T) {
	e := setup(t)
	e.spID = gcSelf
	e.gcWorker = NewGCWorker(e)
	e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	ctrl := gomock.NewController(t)

	groups := []*virtualgrouptypes.GlobalVirtualGroup{
		{Id: 20, FamilyId: gcFamilyID, PrimarySpId: gcOtherSP},
		{Id: 21, FamilyId: gcFamilyID, PrimarySpId: gcOtherSP},
	}
	objectsOfGroup := map[uint32][]uint64{20: {50}, 21: {7}}
	object := func(id uint64) *storagetypes.ObjectInfo {
		info := gcObject(id, storagetypes.OBJECT_STATUS_SEALED, false)
		info.ObjectName = fmt.Sprint(id)
		return info
	}
	bucketInfo := &storagetypes.BucketInfo{Id: sdkmath.NewUint(gcBucketID), GlobalVirtualGroupFamilyId: gcFamilyID}

	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	client.EXPECT().ListGlobalVirtualGroupsByBucket(gomock.Any(), gcBucketID).Return(groups, nil)
	client.EXPECT().ListObjectsByGVGAndBucketForGC(gomock.Any(), gomock.Any(), gcBucketID, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, gvgID uint32, _ uint64, startAfter uint64, _ uint32, _ ...interface{}) ([]*metadatatypes.ObjectDetails, error) {
			var objects []*metadatatypes.ObjectDetails
			for _, id := range objectsOfGroup[gvgID] {
				if id > startAfter {
					objects = append(objects, &metadatatypes.ObjectDetails{Object: &metadatatypes.Object{
						ObjectInfo: object(id),
					}})
				}
			}
			return objects, nil
		}).AnyTimes()
	client.EXPECT().GetBucketInfoByBucketName(gomock.Any(), mockBucketName).Return(
		&metadatatypes.Bucket{BucketInfo: bucketInfo}, nil).AnyTimes()
	client.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gcBucketID, gomock.Any()).Return(groups[0], nil).AnyTimes()
	e.baseApp.SetGfSpClient(client)

	chain := consensus.NewMockConsensus(ctrl)
	chain.EXPECT().QueryBucketInfoById(gomock.Any(), gcBucketID).Return(bucketInfo, nil)
	chain.EXPECT().QueryBucketInfo(gomock.Any(), mockBucketName).Return(bucketInfo, nil).AnyTimes()
	chain.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), mockBucketName, "50").Return(object(50), groups[0], nil)
	chain.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), mockBucketName, "7").Return(object(7), groups[1], nil)
	chain.EXPECT().QuerySwapInInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errors.New("swap in info not exist")).AnyTimes()
	chain.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(&storagetypes.Params{
		VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16},
	}, nil).AnyTimes()
	e.baseApp.SetConsensus(chain)

	var deleted []string
	pieceStore := piecestore.NewMockPieceStore(ctrl)
	pieceStore.EXPECT().DeletePiece(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, key string) error {
		deleted = append(deleted, key)
		return nil
	}).AnyTimes()
	e.baseApp.SetPieceStore(pieceStore)
	db := corespdb.NewMockSPDB(ctrl)
	db.EXPECT().DeleteObjectIntegrity(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().GetRecoverGVGStats(gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	db.EXPECT().QueryMigrateGVGUnit(gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
	e.baseApp.SetGfSpDB(db)

	e.HandleGCBucketMigrationBucket(context.Background(), &gfsptask.GfSpGCBucketMigrationTask{Task: &gfsptask.GfSpTask{}, BucketId: gcBucketID})

	assert.Equal(t, []string{"s50_s0", "s7_s0"}, deleted)
}
