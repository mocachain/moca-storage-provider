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
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/modular/manager"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

func TestGCWorker_checkGVGMatchSP(t *testing.T) {
	const self, other = uint32(1), uint32(9)
	group := func(primary uint32, secondaries ...uint32) *virtualgrouptypes.GlobalVirtualGroup {
		return &virtualgrouptypes.GlobalVirtualGroup{Id: 3, FamilyId: 2, PrimarySpId: primary, SecondarySpIds: secondaries}
	}
	noSwapIn := errors.New("swap in info not exist")
	cases := []struct {
		name       string
		index      int32
		local      *virtualgrouptypes.GlobalVirtualGroup
		chain      *virtualgrouptypes.GlobalVirtualGroup // nil if the chain must not be asked
		chainErr   error
		swapIn     *virtualgrouptypes.SwapInInfo
		swapInErr  error
		recovering *corespdb.RecoverGVGStats // nil if the recovery progress must not be read
		statsErr   error
		unit       *corespdb.MigrateGVGUnitMeta // the migrate unit of the slot, nil if there is none
		unitErr    error
		wantDelete bool
	}{
		{name: "primary, held here", index: -1, local: group(self, other)},
		{name: "secondary, held here", index: 1, local: group(other, 8, self)},
		{name: "primary, blank in the index", index: -1, local: group(0), chain: group(self, other)},
		{name: "secondary, blank in the index", index: 1, local: group(0), chain: group(other, 8, self)},
		{name: "secondary, short list in the index", index: 1, local: group(other, 8), chain: group(other, 8, self)},
		{name: "secondary, short list on the chain", index: 1, local: group(other, 8, 7), chain: group(other, 8)},
		{name: "secondary, index below the primary", index: -2, local: group(other, 8), chain: group(other, 8)},
		{name: "chain not reachable", index: -1, local: group(other), chain: group(other), chainErr: mockErr},
		{name: "swap in not readable", index: -1, local: group(other), chain: group(other), swapInErr: mockErr},
		{name: "primary, swap in pending", index: -1, local: group(other), chain: group(other), swapIn: &virtualgrouptypes.SwapInInfo{SuccessorSpId: self, TargetSpId: other}},
		{name: "secondary, swap in pending", index: 0, local: group(8, other), chain: group(8, other), swapIn: &virtualgrouptypes.SwapInInfo{SuccessorSpId: self, TargetSpId: other}},
		{name: "swap in of another sp", index: 0, local: group(8, other), chain: group(8, other), swapIn: &virtualgrouptypes.SwapInInfo{SuccessorSpId: 7, TargetSpId: other}, wantDelete: true},
		{name: "primary, held by another sp", index: -1, local: group(other), chain: group(other), swapInErr: noSwapIn, statsErr: gorm.ErrRecordNotFound, wantDelete: true},
		{name: "secondary, held by another sp", index: 0, local: group(0), chain: group(self, other), swapInErr: noSwapIn, statsErr: gorm.ErrRecordNotFound, wantDelete: true},
		{name: "primary, in recovery", index: -1, local: group(other), chain: group(other), swapInErr: noSwapIn, recovering: &corespdb.RecoverGVGStats{RedundancyIndex: -1}},
		{name: "secondary, in recovery", index: 0, local: group(8, other), chain: group(8, other), swapInErr: noSwapIn, recovering: &corespdb.RecoverGVGStats{RedundancyIndex: 0}},
		{name: "another slot in recovery", index: 0, local: group(8, other), chain: group(8, other), swapInErr: noSwapIn, recovering: &corespdb.RecoverGVGStats{RedundancyIndex: 1}, wantDelete: true},
		{name: "primary, swap out to this sp", index: -1, local: group(other), chain: group(other), swapInErr: noSwapIn, statsErr: gorm.ErrRecordNotFound, unit: &corespdb.MigrateGVGUnitMeta{SrcSPID: other, DestSPID: self}},
		{name: "secondary, swap out to this sp", index: 0, local: group(8, other), chain: group(8, other), swapInErr: noSwapIn, statsErr: gorm.ErrRecordNotFound, unit: &corespdb.MigrateGVGUnitMeta{SrcSPID: other, DestSPID: self}},
		{name: "swap out of an sp that held the slot before", index: 0, local: group(8, other), chain: group(8, other), swapInErr: noSwapIn, statsErr: gorm.ErrRecordNotFound, unit: &corespdb.MigrateGVGUnitMeta{SrcSPID: 7, DestSPID: self}, wantDelete: true},
		{name: "migrate unit not readable", index: 0, local: group(8, other), chain: group(8, other), swapInErr: noSwapIn, statsErr: gorm.ErrRecordNotFound, unitErr: mockErr},
		{name: "recovery progress not readable", index: 0, local: group(8, other), chain: group(8, other), swapInErr: noSwapIn, statsErr: mockErr},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			e := setup(t)
			e.spID = self
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			client.EXPECT().GetBucketInfoByBucketName(gomock.Any(), gomock.Any()).Return(
				&metadatatypes.Bucket{BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)}}, nil)
			client.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(tt.local, nil)
			e.baseApp.SetGfSpClient(client)
			chain := consensus.NewMockConsensus(ctrl)
			object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), ObjectStatus: storagetypes.OBJECT_STATUS_SEALED}
			if tt.chain != nil {
				chain.EXPECT().QueryBucketInfo(gomock.Any(), gomock.Any()).Return(&storagetypes.BucketInfo{Id: sdkmath.NewUint(1)}, nil)
				chain.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), gomock.Any(), gomock.Any()).Return(object, tt.chain, tt.chainErr)
			}
			if tt.swapIn != nil || tt.swapInErr != nil {
				familyID, gvgID := uint32(0), uint32(3)
				if tt.index == -1 {
					familyID, gvgID = 2, 0
				}
				chain.EXPECT().QuerySwapInInfo(gomock.Any(), familyID, gvgID).Return(tt.swapIn, tt.swapInErr)
			}
			e.baseApp.SetConsensus(chain)
			db := corespdb.NewMockSPDB(ctrl)
			if tt.recovering != nil || tt.statsErr != nil {
				db.EXPECT().GetRecoverGVGStats(uint32(3)).Return(tt.recovering, tt.statsErr)
			}
			if tt.unit == nil && tt.unitErr == nil {
				tt.unitErr = gorm.ErrRecordNotFound
			}
			db.EXPECT().QueryMigrateGVGUnit(manager.MakeGVGMigrateKey(3, 2, tt.index)).Return(tt.unit, tt.unitErr).AnyTimes()
			e.baseApp.SetGfSpDB(db)

			err := NewGCWorker(e).checkGVGMatchSP(context.Background(), object, tt.index)
			assert.Equal(t, tt.wantDelete, err == ErrInvalidRedundancyIndex)
		})
	}
}

// A bucket with two objects has migrated to another SP.
func TestExecuteModular_HandleGCBucketMigrationBucket(t *testing.T) {
	cases := []struct {
		name          string
		firstErr      error // result of the chain query for the first object
		paramsErr     error // result of the first query for the storage params
		deleteErr     error // result of the delete of the first object's piece
		integrityErr  error // result of the delete of the first object's checksums
		updating      bool  // the chain has the first object as being updated
		indexStatus   storagetypes.BucketStatus
		chainStatus   storagetypes.BucketStatus
		wantChecked   int // the number of objects that are looked at
		wantDeleted   []string
		wantChecksums []uint64 // the objects whose checksums are deleted
		wantFinished  bool
	}{
		{name: "all objects checked", wantChecked: 2, wantDeleted: []string{"s1_s0", "s2_s0"}, wantChecksums: []uint64{1, 2}, wantFinished: true},
		{name: "first object not checked", firstErr: mockErr, wantChecked: 2, wantDeleted: []string{"s2_s0"}, wantChecksums: []uint64{2}},
		{name: "first object not deleted", paramsErr: mockErr, wantChecked: 2, wantDeleted: []string{"s2_s0"}, wantChecksums: []uint64{2}},
		{name: "piece of the first object not deleted", deleteErr: mockErr, wantChecked: 2, wantDeleted: []string{"s2_s0"}, wantChecksums: []uint64{2}},
		{name: "checksums of the first object not deleted", integrityErr: mockErr, wantChecked: 2, wantDeleted: []string{"s1_s0", "s2_s0"}, wantChecksums: []uint64{2}},
		{name: "first object is being updated", updating: true, wantChecked: 2, wantDeleted: []string{"s1_s0", "s2_s0"}, wantChecksums: []uint64{1, 2}, wantFinished: true},
		{name: "bucket migrates again", indexStatus: storagetypes.BUCKET_STATUS_MIGRATING, chainStatus: storagetypes.BUCKET_STATUS_MIGRATING},
		{name: "bucket migrates again, the index does not have it yet", chainStatus: storagetypes.BUCKET_STATUS_MIGRATING},
		{name: "bucket migrates again after the start of the run", indexStatus: storagetypes.BUCKET_STATUS_MIGRATING, wantChecked: 1},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			const bucketID, familyID, self, other = uint64(5), uint32(2), uint32(1), uint32(9)
			ctrl := gomock.NewController(t)
			e := setup(t)
			e.spID = self
			e.gcWorker = NewGCWorker(e)
			e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
			bucket := &storagetypes.BucketInfo{Id: sdkmath.NewUint(bucketID), GlobalVirtualGroupFamilyId: familyID, BucketStatus: tt.chainStatus}
			indexBucket := *bucket
			indexBucket.BucketStatus = tt.indexStatus
			group := &virtualgrouptypes.GlobalVirtualGroup{Id: 3, FamilyId: familyID, PrimarySpId: other}
			var objects []*metadatatypes.ObjectDetails
			for id := uint64(1); id <= 2; id++ {
				objects = append(objects, &metadatatypes.ObjectDetails{Object: &metadatatypes.Object{ObjectInfo: &storagetypes.ObjectInfo{
					Id: sdkmath.NewUint(id), ObjectName: fmt.Sprint(id), PayloadSize: 1, ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
				}}})
			}

			var last coretask.GCBucketMigrationTask
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, task coretask.Task) error {
				last = task.(coretask.GCBucketMigrationTask)
				return nil
			}).AnyTimes()
			client.EXPECT().ListGlobalVirtualGroupsByBucket(gomock.Any(), bucketID).Return([]*virtualgrouptypes.GlobalVirtualGroup{group}, nil)
			client.EXPECT().ListObjectsByGVGAndBucketForGC(gomock.Any(), group.Id, bucketID, uint64(0), gomock.Any()).Return(objects, nil).Times(min(tt.wantChecked, 1))
			client.EXPECT().GetBucketInfoByBucketName(gomock.Any(), gomock.Any()).Return(&metadatatypes.Bucket{BucketInfo: &indexBucket}, nil).Times(tt.wantChecked)
			client.EXPECT().GetGlobalVirtualGroup(gomock.Any(), bucketID, gomock.Any()).Return(group, nil).Times(tt.wantChecked)
			e.baseApp.SetGfSpClient(client)

			chain := consensus.NewMockConsensus(ctrl)
			chain.EXPECT().QueryBucketInfoById(gomock.Any(), bucketID).Return(bucket, nil)
			chain.EXPECT().QueryBucketInfo(gomock.Any(), gomock.Any()).Return(bucket, nil).AnyTimes()
			first := *objects[0].Object.ObjectInfo
			first.IsUpdating = tt.updating
			chain.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), gomock.Any(), "1").Return(&first, group, tt.firstErr).AnyTimes()
			chain.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), gomock.Any(), "2").Return(objects[1].Object.ObjectInfo, group, nil).AnyTimes()
			chain.EXPECT().QuerySwapInInfo(gomock.Any(), familyID, uint32(0)).Return(nil, errors.New("swap in info not exist")).AnyTimes()
			params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16}}
			firstParams := chain.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(params, tt.paramsErr).MaxTimes(1)
			chain.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(params, nil).AnyTimes().After(firstParams)
			e.baseApp.SetConsensus(chain)

			var deleted []string
			var checksums []uint64
			store := piecestore.NewMockPieceStore(ctrl)
			store.EXPECT().DeletePiece(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, key string) error {
				if key == "s1_s0" && tt.deleteErr != nil {
					return tt.deleteErr
				}
				deleted = append(deleted, key)
				return nil
			}).AnyTimes()
			e.baseApp.SetPieceStore(store)
			db := corespdb.NewMockSPDB(ctrl)
			db.EXPECT().DeleteObjectIntegrity(gomock.Any(), int32(piecestore.PrimarySPRedundancyIndex)).DoAndReturn(func(objectID uint64, _ int32) error {
				if objectID == 1 && tt.integrityErr != nil {
					return tt.integrityErr
				}
				checksums = append(checksums, objectID)
				return nil
			}).AnyTimes()
			db.EXPECT().GetRecoverGVGStats(group.Id).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
			db.EXPECT().QueryMigrateGVGUnit(gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
			e.baseApp.SetGfSpDB(db)

			e.HandleGCBucketMigrationBucket(context.Background(), &gfsptask.GfSpGCBucketMigrationTask{Task: &gfsptask.GfSpTask{}, BucketId: bucketID})
			assert.Equal(t, tt.wantDeleted, deleted)
			assert.Equal(t, tt.wantChecksums, checksums)
			assert.Equal(t, tt.wantFinished, last.GetFinished())
			assert.Equal(t, tt.wantFinished, last.Error() == nil)
		})
	}
}
