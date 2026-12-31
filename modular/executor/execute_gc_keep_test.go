package executor

import (
	"context"
	"errors"
	"fmt"
	"sort"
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
	"github.com/mocachain/moca-storage-provider/modular/manager"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

const (
	gcSelf     = uint32(1)
	gcOtherSP  = uint32(9)
	gcObjectID = uint64(7)
	gcBucketID = uint64(5)
	gcFamilyID = uint32(11)
)

// gcCase is one object as the chain, the metadata index and the tables of this SP hold it when the gc tasks run.
type gcCase struct {
	name string
	// keptBy names the check that keeps the pieces of the object. It is empty if the object has no pieces to keep.
	keptBy string

	chain    *storagetypes.ObjectInfo // the object on the chain, nil: the chain has no such object
	chainErr error                    // the chain doesn't answer
	index    *storagetypes.ObjectInfo // the object in the index, nil: the index has no such object
	deleted  *storagetypes.ObjectInfo // another object that the index lists as deleted

	bucketStatus storagetypes.BucketStatus
	gvg          *virtualgrouptypes.GlobalVirtualGroup // the gvg of the object, on the chain and in the index
	chainGVG     *virtualgrouptypes.GlobalVirtualGroup // the gvg on the chain, nil: the same as in the index
	migrating    bool                                  // the chain has the bucket as migrating, the index doesn't yet
	swapIn       *virtualgrouptypes.SwapInInfo         // the swap-in of the gvg or its family on the chain, nil: none
	migrated     bool                                  // the gc task of a migrated bucket runs too
	recovery     *corespdb.RecoverGVGStats             // the progress record of a recovery of the gvg, nil: none
	unit         *corespdb.MigrateGVGUnitMeta          // the migrate unit of a swap-out to this SP, nil: none

	integrity []int32 // the redundancy indexes of the integrity metas of the object
	pieces    []int32 // the redundancy indexes of the piece checksums of the object

	want []string // what the gc tasks delete, sorted
}

func gcObject(id uint64, status storagetypes.ObjectStatus, updating bool) *storagetypes.ObjectInfo {
	return &storagetypes.ObjectInfo{
		Id: sdkmath.NewUint(id), BucketName: mockBucketName, ObjectName: mockObjectName, PayloadSize: 1,
		LocalVirtualGroupId: 3, ObjectStatus: status, IsUpdating: updating,
	}
}

// gcGVG returns a gvg of the family of the bucket with the primary SP and with the SP at index 2 of the secondary SPs.
func gcGVG(primary, secondary uint32) *virtualgrouptypes.GlobalVirtualGroup {
	return &virtualgrouptypes.GlobalVirtualGroup{
		Id: 20, FamilyId: gcFamilyID, PrimarySpId: primary, SecondarySpIds: []uint32{3, 4, secondary, 5, 6, 8},
	}
}

// runGCTasks runs the gc zombie piece task, the gc object task and, for a migrated bucket, the gc bucket migration
// task on the case, and returns what they delete.
func runGCTasks(t *testing.T, c gcCase) []string {
	t.Helper()
	ctrl := gomock.NewController(t)
	deleted := map[string]struct{}{}
	record := func(format string, args ...interface{}) { deleted[fmt.Sprintf(format, args...)] = struct{}{} }
	noSuchObject := errors.New("No such object")

	e := setup(t)
	e.spID = gcSelf
	e.gcWorker = NewGCWorker(e)
	e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})

	var deletedObjects []*metadatatypes.Object
	for _, objectInfo := range []*storagetypes.ObjectInfo{c.chain, c.deleted} {
		if objectInfo != nil {
			deletedObjects = append(deletedObjects, &metadatatypes.Object{ObjectInfo: objectInfo})
		}
	}
	var gvgs []*virtualgrouptypes.GlobalVirtualGroup
	var gvgObjects []*metadatatypes.ObjectDetails
	if c.gvg != nil && c.index != nil {
		gvgs = append(gvgs, c.gvg)
		gvgObjects = append(gvgObjects, &metadatatypes.ObjectDetails{Object: &metadatatypes.Object{ObjectInfo: c.index}})
	}
	bucketInfo := &storagetypes.BucketInfo{
		Id: sdkmath.NewUint(gcBucketID), BucketStatus: c.bucketStatus, GlobalVirtualGroupFamilyId: gcFamilyID,
	}

	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	client.EXPECT().GetObjectByID(gomock.Any(), gcObjectID).DoAndReturn(
		func(context.Context, uint64, ...interface{}) (*storagetypes.ObjectInfo, error) {
			if c.index == nil {
				return nil, gfspclient.ErrNoSuchObject
			}
			return c.index, nil
		}).AnyTimes()
	client.EXPECT().GetBucketInfoByBucketName(gomock.Any(), mockBucketName).Return(
		&metadatatypes.Bucket{BucketInfo: bucketInfo}, nil).AnyTimes()
	client.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gcBucketID, gomock.Any()).Return(c.gvg, nil).AnyTimes()
	client.EXPECT().ListDeletedObjectsByBlockNumberRange(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(),
		gomock.Any()).Return(deletedObjects, uint64(10), nil).AnyTimes()
	client.EXPECT().ListGlobalVirtualGroupsByBucket(gomock.Any(), gcBucketID).Return(gvgs, nil).AnyTimes()
	client.EXPECT().ListObjectsByGVGAndBucketForGC(gomock.Any(), gomock.Any(), gcBucketID, gomock.Any(),
		gomock.Any()).Return(gvgObjects, nil).AnyTimes()
	e.baseApp.SetGfSpClient(client)

	chain := consensus.NewMockConsensus(ctrl)
	chain.EXPECT().QueryObjectInfoByID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, objectID string) (*storagetypes.ObjectInfo, error) {
			if c.chainErr != nil {
				return nil, c.chainErr
			}
			if c.chain == nil || objectID != c.chain.Id.String() {
				return nil, noSuchObject
			}
			return c.chain, nil
		}).AnyTimes()
	chain.EXPECT().QuerySwapInInfo(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, uint32, uint32) (*virtualgrouptypes.SwapInInfo, error) {
			if c.chainErr != nil {
				return nil, c.chainErr
			}
			if c.swapIn == nil {
				return nil, errors.New("swap in info not exist")
			}
			return c.swapIn, nil
		}).AnyTimes()
	chainBucket := *bucketInfo
	if c.migrating {
		chainBucket.BucketStatus = storagetypes.BUCKET_STATUS_MIGRATING
	}
	chain.EXPECT().QueryBucketInfo(gomock.Any(), mockBucketName).Return(&chainBucket, c.chainErr).AnyTimes()
	chain.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), mockBucketName, mockObjectName).DoAndReturn(
		func(context.Context, string, string) (*storagetypes.ObjectInfo, *virtualgrouptypes.GlobalVirtualGroup, error) {
			switch {
			case c.chainErr != nil:
				return nil, nil, c.chainErr
			case c.chain == nil:
				return nil, nil, noSuchObject
			case c.chain.ObjectStatus != storagetypes.OBJECT_STATUS_SEALED:
				return c.chain, nil, nil
			case c.chainGVG != nil:
				return c.chain, c.chainGVG, nil
			default:
				return c.chain, c.gvg, nil
			}
		}).AnyTimes()
	chain.EXPECT().QueryBucketInfoById(gomock.Any(), gcBucketID).Return(bucketInfo, c.chainErr).AnyTimes()
	chain.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(&storagetypes.Params{
		VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16},
	}, nil).AnyTimes()
	e.baseApp.SetConsensus(chain)

	pieceStore := piecestore.NewMockPieceStore(ctrl)
	pieceStore.EXPECT().DeletePiece(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, key string) error {
		record("piece %s", key)
		return nil
	}).AnyTimes()
	pieceStore.EXPECT().DeletePiecesByPrefix(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, prefix string) (uint64, error) {
			record("pieces %s*", prefix)
			return 0, nil
		}).AnyTimes()
	e.baseApp.SetPieceStore(pieceStore)

	var integrityMetas []*corespdb.IntegrityMeta
	for _, redundancyIndex := range c.integrity {
		integrityMetas = append(integrityMetas, &corespdb.IntegrityMeta{
			ObjectID: gcObjectID, RedundancyIndex: redundancyIndex, PieceChecksumList: [][]byte{{1}},
		})
	}
	var pieceMetas []*corespdb.GCPieceMeta
	for _, redundancyIndex := range c.pieces {
		pieceMetas = append(pieceMetas, &corespdb.GCPieceMeta{ObjectID: gcObjectID, RedundancyIndex: redundancyIndex})
	}
	db := corespdb.NewMockSPDB(ctrl)
	db.EXPECT().ListIntegrityMetaByObjectIDRange(gomock.Any(), gomock.Any(), gomock.Any()).Return(integrityMetas, nil).AnyTimes()
	db.EXPECT().ListReplicatePieceChecksumByObjectIDRange(gomock.Any(), gomock.Any()).Return(pieceMetas, nil).AnyTimes()
	db.EXPECT().DeleteObjectIntegrity(gomock.Any(), gomock.Any()).DoAndReturn(func(objectID uint64, redundancyIndex int32) error {
		if redundancyIndex == corespdb.AllRedundancyIndexes {
			record("integrity metas of %d", objectID)
		} else {
			record("integrity meta %d/%d", objectID, redundancyIndex)
		}
		return nil
	}).AnyTimes()
	db.EXPECT().DeleteReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(objectID uint64, segmentIndex uint32, redundancyIndex int32) error {
			record("piece checksum %d/%d/%d", objectID, segmentIndex, redundancyIndex)
			return nil
		}).AnyTimes()
	db.EXPECT().GetRecoverGVGStats(gomock.Any()).DoAndReturn(func(uint32) (*corespdb.RecoverGVGStats, error) {
		if c.recovery == nil {
			return nil, gorm.ErrRecordNotFound
		}
		return c.recovery, nil
	}).AnyTimes()
	db.EXPECT().QueryMigrateGVGUnit(gomock.Any()).DoAndReturn(func(key string) (*corespdb.MigrateGVGUnitMeta, error) {
		if c.unit == nil || key != manager.MakeGVGMigrateKey(c.gvg.Id, c.gvg.FamilyId, c.unit.RedundancyIndex) {
			return nil, gorm.ErrRecordNotFound
		}
		return c.unit, nil
	}).AnyTimes()
	e.baseApp.SetGfSpDB(db)

	ctx := context.Background()
	e.HandleGCZombiePieceTask(ctx, &gfsptask.GfSpGCZombiePieceTask{Task: &gfsptask.GfSpTask{}, EndObjectId: 100})
	e.HandleGCObjectTask(ctx, &gfsptask.GfSpGCObjectTask{Task: &gfsptask.GfSpTask{}, StartBlockNumber: 1, EndBlockNumber: 10})
	if c.migrated {
		e.HandleGCBucketMigrationBucket(ctx, &gfsptask.GfSpGCBucketMigrationTask{Task: &gfsptask.GfSpTask{}, BucketId: gcBucketID})
	}

	var got []string
	for item := range deleted {
		got = append(got, item)
	}
	sort.Strings(got)
	return got
}

// TestGCKeepsNeededPieces runs the gc tasks on an object in each state in which the SP still needs its pieces, and on
// objects that the SP no longer needs.
func TestGCKeepsNeededPieces(t *testing.T) {
	const (
		created = storagetypes.OBJECT_STATUS_CREATED
		sealed  = storagetypes.OBJECT_STATUS_SEALED
		primary = piecestore.PrimarySPRedundancyIndex
	)
	// a sealed update of the object, which is in another local virtual group
	updated := gcObject(gcObjectID, sealed, false)
	updated.Version, updated.LocalVirtualGroupId = 1, 4
	cases := []gcCase{
		{
			name:   "upload in progress",
			keptBy: "the chain has the object; it is not sealed and has no gvg, so no slot is compared",
			chain:  gcObject(gcObjectID, created, false), index: gcObject(gcObjectID, created, false),
			integrity: []int32{primary},
		},
		{
			name:   "delegated upload in progress",
			keptBy: "the chain has the object; it is not sealed, so no slot is compared",
			chain:  gcObject(gcObjectID, created, false), index: gcObject(gcObjectID, created, false),
			gvg: gcGVG(gcOtherSP, gcOtherSP), integrity: []int32{primary}, pieces: []int32{primary},
		},
		{
			name:   "sealed a moment ago, the index still has the object as created",
			keptBy: "the index says it is not sealed, so no slot is compared",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, created, false),
			gvg: gcGVG(gcOtherSP, gcOtherSP), integrity: []int32{2}, pieces: []int32{2},
		},
		{
			name:   "sealed a moment ago, the index does not have the object yet",
			keptBy: "the chain has the object, and the index has no gvg to compare the slot with",
			chain:  gcObject(gcObjectID, sealed, false), integrity: []int32{2}, pieces: []int32{2},
		},
		{
			name:   "update pending, the new version arrives for another slot",
			keptBy: "the chain has the object as being updated; the index does not",
			chain:  gcObject(gcObjectID, sealed, true), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(gcOtherSP, gcSelf), integrity: []int32{2}, pieces: []int32{4},
		},
		{
			name:   "update pending, this SP holds no slot of the sealed version",
			keptBy: "the chain has the object as being updated; the index does not",
			chain:  gcObject(gcObjectID, sealed, true), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(gcOtherSP, gcOtherSP), pieces: []int32{2},
		},
		{
			name:   "update pending, the index does not have the object",
			keptBy: "the chain has the object as being updated",
			chain:  gcObject(gcObjectID, sealed, true), gvg: gcGVG(gcOtherSP, gcOtherSP), pieces: []int32{2},
		},
		{
			name:   "update sealed into another gvg, the index does not have the seal yet",
			keptBy: "the chain has another version than the index",
			chain:  updated, index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(gcOtherSP, gcOtherSP), integrity: []int32{2}, pieces: []int32{2},
		},
		{
			name:   "update sealed into another gvg, the chain node is behind the seal",
			keptBy: "the chain has another version than the index",
			chain:  gcObject(gcObjectID, sealed, false), index: updated,
			gvg: gcGVG(gcOtherSP, gcOtherSP), integrity: []int32{2}, pieces: []int32{2},
		},
		{
			name:   "bucket is migrating away from this SP",
			keptBy: "the bucket is migrating",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING, gvg: gcGVG(gcOtherSP, gcOtherSP), migrated: true,
			integrity: []int32{primary, 2},
		},
		{
			name:   "bucket is migrating to this SP",
			keptBy: "the bucket is migrating",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			bucketStatus: storagetypes.BUCKET_STATUS_MIGRATING, gvg: gcGVG(gcOtherSP, gcOtherSP),
			integrity: []int32{primary}, pieces: []int32{primary, 2},
		},
		{
			name:   "bucket is migrating to this SP, the index does not have it yet",
			keptBy: "the chain has the bucket as migrating",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false), migrating: true,
			gvg: gcGVG(gcOtherSP, gcOtherSP), integrity: []int32{primary, 2}, pieces: []int32{2},
		},
		{
			name:   "bucket is migrating to this SP, the index has neither the migration nor the object yet",
			keptBy: "the chain has the bucket as migrating",
			chain:  gcObject(gcObjectID, sealed, false), migrating: true,
			gvg: gcGVG(gcOtherSP, gcOtherSP), integrity: []int32{primary, 2}, pieces: []int32{2},
		},
		{
			name:   "bucket has migrated to this SP, the index still has the gvg from before",
			keptBy: "the chain has the object in a gvg where this SP holds the slot",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(gcOtherSP, gcOtherSP), chainGVG: gcGVG(gcSelf, 3), migrated: true, integrity: []int32{primary},
		},
		{
			name:   "bucket has migrated and this SP got a secondary slot, the index still has the gvg from before",
			keptBy: "the chain has the object in a gvg where this SP holds the slot",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(gcSelf, gcOtherSP), chainGVG: gcGVG(gcOtherSP, gcSelf), integrity: []int32{2}, pieces: []int32{2},
		},
		{
			name:   "object is created again under the same name, the index still has the one before",
			keptBy: "the chain has another object under this name",
			chain:  gcObject(8, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(gcOtherSP, gcOtherSP), integrity: []int32{2},
		},
		{
			name:   "swap-in of a secondary slot to this SP is pending",
			keptBy: "the chain has a swap-in from the holder of the slot to this SP",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(3, gcOtherSP), swapIn: &virtualgrouptypes.SwapInInfo{SuccessorSpId: gcSelf, TargetSpId: gcOtherSP},
			integrity: []int32{2}, pieces: []int32{2},
		},
		{
			name:   "swap-in of the primary slot to this SP is pending",
			keptBy: "the chain has a swap-in from the holder of the slot to this SP",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(gcOtherSP, 3), swapIn: &virtualgrouptypes.SwapInInfo{SuccessorSpId: gcSelf, TargetSpId: gcOtherSP},
			integrity: []int32{primary},
		},
		{
			name:   "swap-out of this SP is pending",
			keptBy: "this SP still holds the slot",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(3, gcSelf), swapIn: &virtualgrouptypes.SwapInInfo{SuccessorSpId: gcOtherSP, TargetSpId: gcSelf},
			integrity: []int32{2},
		},
		{
			name:   "swap-out of a secondary slot to this SP is pending",
			keptBy: "this SP has a migrate unit of the slot from its holder",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(3, gcOtherSP), unit: &corespdb.MigrateGVGUnitMeta{RedundancyIndex: 2, SrcSPID: gcOtherSP, DestSPID: gcSelf},
			integrity: []int32{2}, pieces: []int32{2},
		},
		{
			name:   "swap-out of a family to this SP is pending",
			keptBy: "this SP has a migrate unit of the slot from its holder",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(gcOtherSP, 3), unit: &corespdb.MigrateGVGUnitMeta{RedundancyIndex: primary, SrcSPID: gcOtherSP, DestSPID: gcSelf},
			integrity: []int32{primary},
		},
		{
			name:   "recovery of a slot that this SP has no reservation for",
			keptBy: "this SP has a progress record of the slot",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(3, gcOtherSP), recovery: &corespdb.RecoverGVGStats{RedundancyIndex: 2},
			integrity: []int32{2}, pieces: []int32{2},
		},
		{
			name:   "recovery of a piece of this SP",
			keptBy: "this SP holds the slot",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(3, gcSelf), integrity: []int32{2}, pieces: []int32{2},
		},
		{
			name:   "this SP holds two slots of the gvg",
			keptBy: "this SP holds both slots",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(gcSelf, gcSelf), migrated: true, integrity: []int32{primary, 2},
		},
		{
			name:   "object is created again under the same name",
			keptBy: "pieces are deleted by object id, and the chain has the id of the new object",
			chain:  gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			deleted: gcObject(6, sealed, false), gvg: gcGVG(gcSelf, 3), integrity: []int32{primary},
			want: []string{"integrity metas of 6", "pieces e6_*", "pieces s6_*"},
		},
		{
			name:     "chain doesn't answer",
			keptBy:   "nothing is deleted without an answer of the chain",
			chainErr: errors.New("connection refused"), index: gcObject(gcObjectID, sealed, false),
			deleted: gcObject(6, sealed, false), gvg: gcGVG(gcOtherSP, gcOtherSP), migrated: true,
			integrity: []int32{primary, 2}, pieces: []int32{2},
		},
		{
			name:   "chain node is behind and does not have the object yet",
			keptBy: "the index has the object, and this SP holds the slot",
			index:  gcObject(gcObjectID, sealed, false), gvg: gcGVG(3, gcSelf), integrity: []int32{2}, pieces: []int32{2},
		},
		{
			name:    "object is deleted",
			deleted: gcObject(gcObjectID, sealed, false), gvg: gcGVG(3, gcSelf), integrity: []int32{2}, pieces: []int32{2},
			want: []string{"integrity metas of 7", "piece checksum 7/0/2", "piece e7_s0_p2", "pieces e7_*", "pieces s7_*"},
		},
		{
			name:    "object is deleted, and its local virtual group with it",
			deleted: gcObject(gcObjectID, sealed, false), integrity: []int32{2},
			want: []string{"integrity metas of 7", "pieces e7_*", "pieces s7_*"},
		},
		{
			name:  "another SP holds the secondary slot",
			chain: gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(3, gcOtherSP), integrity: []int32{2}, pieces: []int32{2},
			want: []string{"integrity meta 7/2", "piece checksum 7/0/2", "piece e7_s0_p2", "piece e7_s1_p2"},
		},
		{
			name:  "another SP holds the slot that this SP took over before",
			chain: gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(3, gcOtherSP), unit: &corespdb.MigrateGVGUnitMeta{RedundancyIndex: 2, SrcSPID: 4, DestSPID: gcSelf},
			integrity: []int32{2},
			want:      []string{"integrity meta 7/2", "piece e7_s0_p2", "piece e7_s1_p2"},
		},
		{
			name:  "bucket has migrated to another SP",
			chain: gcObject(gcObjectID, sealed, false), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(gcOtherSP, 3), migrated: true, integrity: []int32{primary},
			want: []string{"integrity meta 7/-1", "piece s7_s0", "piece s7_s1"},
		},
		{
			name:  "bucket has migrated to another SP, where the object is being updated",
			chain: gcObject(gcObjectID, sealed, true), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(gcOtherSP, 3), migrated: true, pieces: []int32{2},
			want: []string{"integrity meta 7/-1", "piece s7_s0"},
		},
		{
			name:  "bucket has migrated to another SP, where the object got another version",
			chain: updated, index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(gcOtherSP, 3), migrated: true, pieces: []int32{2},
			want: []string{"integrity meta 7/-1", "piece s7_s0"},
		},
		{
			name:  "another SP holds the primary slot, and this SP gets a piece of an update for a secondary one",
			chain: gcObject(gcObjectID, sealed, true), index: gcObject(gcObjectID, sealed, false),
			gvg: gcGVG(gcOtherSP, 3), integrity: []int32{primary, 2}, pieces: []int32{4},
			want: []string{"integrity meta 7/-1", "piece s7_s0", "piece s7_s1"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, runGCTasks(t, c), "kept by: %s", c.keptBy)
		})
	}
}
