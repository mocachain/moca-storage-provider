package gater

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"

	"github.com/mocachain/moca-common/go/redundancy"
	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/modular/downloader"
	"github.com/mocachain/moca-storage-provider/modular/executor"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	"github.com/mocachain/moca-storage-provider/util"
	"github.com/mocachain/moca/v2/sdk/keys"
	permissiontypes "github.com/mocachain/moca/v2/x/permission/types"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

// The peer tests run as sp 1. The object has id 7 and version 2, lies in bucket 5 and has three segments of
// 16, 16 and 8 bytes, each cut into 4 data and 2 parity pieces.
const (
	peerSelfSP   = uint32(1)
	peerBucketID = uint64(5)
)

var (
	// sp 1 is the primary sp
	peerGVGPrimary = &virtualgrouptypes.GlobalVirtualGroup{Id: 10, FamilyId: 3, PrimarySpId: 1, SecondarySpIds: []uint32{2, 3, 4, 5, 6, 7}}
	// sp 1 is the secondary sp of slot 2
	peerGVGSecondary = &virtualgrouptypes.GlobalVirtualGroup{Id: 11, FamilyId: 4, PrimarySpId: 2, SecondarySpIds: []uint32{3, 4, 1, 5, 6, 7}}
	// sp 1 is the primary sp and the secondary sp of slot 5
	peerGVGBoth = &virtualgrouptypes.GlobalVirtualGroup{Id: 12, FamilyId: 3, PrimarySpId: 1, SecondarySpIds: []uint32{2, 3, 4, 5, 6, 1}}
	// sp 1 has no slot
	peerGVGOther = &virtualgrouptypes.GlobalVirtualGroup{Id: 13, FamilyId: 4, PrimarySpId: 2, SecondarySpIds: []uint32{3, 4, 5, 6, 7, 8}}

	peerSegment    = []byte("0123456789abcdef")
	peerEndedError = &gfsperrors.GfSpError{CodeSpace: "metadata", HttpStatusCode: 406, InnerCode: 90011, Description: "the bucket is not in migration status"}
)

// peerChain is what the chain and the index answer in a peer test.
type peerChain struct {
	object *storagetypes.ObjectInfo
	bucket *storagetypes.BucketInfo
	gvg    *virtualgrouptypes.GlobalVirtualGroup
	// swapIns holds the swap in of a family by {family id, 0} and of a gvg by {0, gvg id}
	swapIns map[[2]uint32]*virtualgrouptypes.SwapInInfo
	// moves are the open migrations and swap outs that the index knows, indexErr is its answer if it is set
	moves    []peerMove
	indexErr error
	// signer is the sp whose operator signs the requests that a handler gets
	signer uint32
	// served holds the bytes that are counted as served per migration, countErr is the answer of the count if it is set
	served   map[spdb.BucketMigration]uint64
	countErr error
	// noQuota means that no quota is pre-deducted for the migration
	noQuota bool
	// empty means that the piece store answers with an empty piece
	empty bool
}

// peerMigrationBlock is the block in which every bucket migration started.
const peerMigrationBlock = uint64(500)

// peerMove is a bucket that migrates to an sp or, with bucket id 0, a gvg that sp 1 swaps out to an sp, alone or with
// its family.
type peerMove struct {
	bucketID uint64
	gvgID    uint32
	toSP     uint32
	family   bool
}

func newPeerChain(gvg *virtualgrouptypes.GlobalVirtualGroup) *peerChain {
	return &peerChain{
		object: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(7), Version: 2, BucketName: mockBucketName, ObjectName: mockObjectName, PayloadSize: 40,
			ObjectStatus: storagetypes.OBJECT_STATUS_SEALED, RedundancyType: storagetypes.REDUNDANCY_EC_TYPE, UpdatedAt: 100,
		},
		bucket:  &storagetypes.BucketInfo{Id: sdkmath.NewUint(peerBucketID), BucketName: mockBucketName},
		gvg:     gvg,
		swapIns: map[[2]uint32]*virtualgrouptypes.SwapInInfo{},
		served:  map[spdb.BucketMigration]uint64{},
	}
}

// peerRead is the read from the piece store that a peer test saw.
type peerRead struct {
	key            string
	offset, length uint64
	version        int64
	priority       coretask.TPriority
}

// setupPeer returns a gateway of sp 1 that sees the chain, and the reads it makes.
func setupPeer(t *testing.T, chain *peerChain) (*GateModular, *[]peerRead) {
	g := setup(t)
	g.spID = peerSelfSP
	g.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	ctrl := gomock.NewController(t)

	consensusMock := consensus.NewMockConsensus(ctrl)
	consensusMock.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), mockBucketName, mockObjectName).DoAndReturn(
		func(context.Context, string, string) (*storagetypes.ObjectInfo, *virtualgrouptypes.GlobalVirtualGroup, error) {
			if chain.object.GetObjectStatus() != storagetypes.OBJECT_STATUS_SEALED {
				return chain.object, nil, nil
			}
			return chain.object, chain.gvg, nil
		}).AnyTimes()
	consensusMock.EXPECT().QueryBucketInfo(gomock.Any(), mockBucketName).Return(chain.bucket, nil).AnyTimes()
	consensusMock.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), chain.object.GetLatestUpdatedTime()).Return(
		&storagetypes.Params{VersionedParams: storagetypes.VersionedParams{
			MaxSegmentSize: 16, RedundantDataChunkNum: 4, RedundantParityChunkNum: 2,
		}}, nil).AnyTimes()
	consensusMock.EXPECT().QuerySwapInInfo(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, familyID, gvgID uint32) (*virtualgrouptypes.SwapInInfo, error) {
			if swapIn, ok := chain.swapIns[[2]uint32{familyID, gvgID}]; ok {
				return swapIn, nil
			}
			return nil, errors.New("swap in info not exist")
		}).AnyTimes()
	consensusMock.EXPECT().QuerySP(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, operator string) (*sptypes.StorageProvider, error) {
			return &sptypes.StorageProvider{Id: chain.signer, OperatorAddress: operator}, nil
		}).AnyTimes()
	g.baseApp.SetConsensus(consensusMock)
	g.spCachePool = NewSPCachePool(consensusMock)

	reads := &[]peerRead{}
	clientMock := gfspclient.NewMockGfSpClientAPI(ctrl)
	clientMock.EXPECT().VerifyMigrateGVGPermission(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, bucketID uint64, gvgID, spID uint32, primarySlot bool, _ ...grpc.DialOption) (*metadatatypes.GfSpVerifyMigrateGVGPermissionResponse, error) {
			if chain.indexErr != nil {
				return nil, chain.indexErr
			}
			permission := &metadatatypes.GfSpVerifyMigrateGVGPermissionResponse{Effect: permissiontypes.EFFECT_DENY}
			if bucketID != 0 {
				gvgID = 0
			}
			if slices.ContainsFunc(chain.moves, func(m peerMove) bool {
				return m.bucketID == bucketID && m.gvgID == gvgID && m.toSP == spID && (bucketID != 0 || m.family || !primarySlot)
			}) {
				permission.Effect = permissiontypes.EFFECT_ALLOW
				if bucketID != 0 {
					permission.StartBlock = peerMigrationBlock
				}
			}
			return permission, nil
		}).AnyTimes()
	clientMock.EXPECT().GetPiece(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, task coretask.DownloadPieceTask, _ ...grpc.DialOption) ([]byte, error) {
			*reads = append(*reads, peerRead{
				key: task.GetPieceKey(), offset: task.GetPieceOffset(), length: task.GetPieceLength(),
				version: task.GetObjectInfo().GetVersion(), priority: task.GetPriority(),
			})
			if chain.empty {
				return []byte{}, nil
			}
			return peerSegment, nil
		}).AnyTimes()
	g.baseApp.SetGfSpClient(clientMock)

	dbMock := spdb.NewMockSPDB(ctrl)
	dbMock.EXPECT().AddBucketMigrationServedBytes(gomock.Any(), gomock.Any()).DoAndReturn(
		func(migration spdb.BucketMigration, servedBytes uint64) (bool, error) {
			if chain.countErr != nil || chain.noQuota {
				return false, chain.countErr
			}
			chain.served[migration] += servedBytes
			return true, nil
		}).AnyTimes()
	g.baseApp.SetGfSpDB(dbMock)
	return g, reads
}

// migratingToSP8 lets bucket 5 migrate to sp 8.
func migratingToSP8(c *peerChain) {
	c.bucket.BucketStatus = storagetypes.BUCKET_STATUS_MIGRATING
	c.moves = []peerMove{{bucketID: peerBucketID, toSP: 8}}
}

// TestPeerPiece holds the rule of peer_piece.go: which piece another sp gets for a migration, a swap out and a
// recovery, and when it gets none.
func TestPeerPiece(t *testing.T) {
	const (
		segmentKey = "s7_s0_v2"
		ownECKey   = "e7_s0_p2_v2"
	)
	// sp 1 swaps out its family 3, with the gvgs 10 and 12, to sp 8, and its secondary slots in the gvgs 11 and 12 to sp 9
	swapOut := func(c *peerChain) {
		c.moves = []peerMove{{gvgID: 10, toSP: 8, family: true}, {gvgID: 12, toSP: 8, family: true}, {gvgID: 11, toSP: 9}, {gvgID: 12, toSP: 9}}
	}
	swapIn := func(familyID, gvgID, successor, target uint32) func(c *peerChain) {
		return func(c *peerChain) {
			c.swapIns[[2]uint32{familyID, gvgID}] = &virtualgrouptypes.SwapInInfo{SuccessorSpId: successor, TargetSpId: target}
		}
	}
	both := func(fns ...func(c *peerChain)) func(c *peerChain) {
		return func(c *peerChain) {
			for _, fn := range fns {
				fn(c)
			}
		}
	}

	cases := []struct {
		name  string
		gvg   *virtualgrouptypes.GlobalVirtualGroup
		chain func(c *peerChain)
		// named changes the object that the request names, which is the object on chain otherwise
		named func(o *storagetypes.ObjectInfo)

		caller uint32
		// a migration asks for the slot with a gvg task for the bucket or, with bucket id 0, for the gvg
		migrate  bool
		bucketID uint64
		gvgID    uint32
		// both kinds of request
		slot    int32
		segment uint32

		want     peerRead
		wantEC   bool // the answer is the EC piece of the slot, encoded from the segment
		wantCode int32
	}{
		// a bucket migrates to sp 8
		{name: "bucket migration: the destination copies a segment", gvg: peerGVGPrimary, chain: migratingToSP8,
			caller: 8, migrate: true, bucketID: peerBucketID, gvgID: 10, slot: -1, segment: 2,
			want: peerRead{key: "s7_s2_v2", length: 8}},
		{name: "bucket migration from an sp with two slots: the destination asks for the secondary slot", gvg: peerGVGBoth, chain: migratingToSP8,
			caller: 8, migrate: true, bucketID: peerBucketID, gvgID: 12, slot: 5,
			want: peerRead{key: "e7_s0_p5_v2", length: 4}},
		{name: "bucket migration while the object is updated: the sealed version is copied", gvg: peerGVGPrimary,
			chain:  both(migratingToSP8, func(c *peerChain) { c.object.IsUpdating = true }),
			caller: 8, migrate: true, bucketID: peerBucketID, gvgID: 10, slot: -1,
			want: peerRead{key: segmentKey, length: 16}},
		{name: "bucket migration: the version of a running update is refused", gvg: peerGVGPrimary,
			chain: both(migratingToSP8, func(c *peerChain) { c.object.IsUpdating = true }), named: func(o *storagetypes.ObjectInfo) { o.Version = 3 },
			caller: 8, migrate: true, bucketID: peerBucketID, gvgID: 10, slot: -1,
			wantCode: ErrObjectChanged.GetInnerCode()},
		{name: "bucket migration: the version before an update is refused", gvg: peerGVGPrimary, chain: migratingToSP8,
			named:  func(o *storagetypes.ObjectInfo) { o.Version = 1 },
			caller: 8, migrate: true, bucketID: peerBucketID, gvgID: 10, slot: -1,
			wantCode: ErrObjectChanged.GetInnerCode()},
		{name: "bucket migration: another object id is refused", gvg: peerGVGPrimary, chain: migratingToSP8,
			named:  func(o *storagetypes.ObjectInfo) { o.Id = sdkmath.NewUint(99) },
			caller: 8, migrate: true, bucketID: peerBucketID, gvgID: 10, slot: -1,
			wantCode: ErrObjectChanged.GetInnerCode()},
		{name: "bucket migration: an object of another bucket is refused", gvg: peerGVGPrimary,
			chain:  func(c *peerChain) { c.moves = []peerMove{{bucketID: 6, toSP: 8}} },
			caller: 8, migrate: true, bucketID: 6, gvgID: 10, slot: -1,
			wantCode: ErrNoPermission.GetInnerCode()},
		{name: "bucket migration to another sp is refused", gvg: peerGVGPrimary, chain: migratingToSP8,
			caller: 9, migrate: true, bucketID: peerBucketID, gvgID: 10, slot: -1,
			wantCode: ErrNoPermission.GetInnerCode()},
		{name: "bucket migration that ended is refused with the answer of the index", gvg: peerGVGPrimary,
			chain:  both(migratingToSP8, func(c *peerChain) { c.indexErr = peerEndedError }),
			caller: 8, migrate: true, bucketID: peerBucketID, gvgID: 10, slot: -1,
			wantCode: peerEndedError.GetInnerCode()},
		{name: "bucket migration that ended on chain is refused while the index still has it", gvg: peerGVGPrimary,
			chain:  both(migratingToSP8, func(c *peerChain) { c.bucket.BucketStatus = storagetypes.BUCKET_STATUS_CREATED }),
			caller: 8, migrate: true, bucketID: peerBucketID, gvgID: 10, slot: -1,
			wantCode: ErrNoPermission.GetInnerCode()},
		{name: "bucket migration: a slot of another sp is refused", gvg: peerGVGPrimary, chain: migratingToSP8,
			caller: 8, migrate: true, bucketID: peerBucketID, gvgID: 10, slot: 3,
			wantCode: ErrInvalidRedundancyIndex.GetInnerCode()},
		{name: "bucket migration: an object that is not sealed is refused", gvg: peerGVGPrimary,
			chain:  both(migratingToSP8, func(c *peerChain) { c.object.ObjectStatus = storagetypes.OBJECT_STATUS_CREATED }),
			caller: 8, migrate: true, bucketID: peerBucketID, gvgID: 10, slot: -1,
			wantCode: ErrNotSealedState.GetInnerCode()},

		// sp 1 leaves: a swap out of its family and one of its secondary slots are open for different successors
		{name: "swap out of a family: the successor copies a segment", gvg: peerGVGPrimary, chain: swapOut,
			caller: 8, migrate: true, gvgID: 10, slot: -1,
			want: peerRead{key: segmentKey, length: 16}},
		{name: "swap out of a gvg: the successor copies the EC piece of the slot", gvg: peerGVGSecondary, chain: swapOut,
			caller: 9, migrate: true, gvgID: 11, slot: 2,
			want: peerRead{key: ownECKey, length: 4}},
		{name: "swap out of a family: the successor of the gvg swap out is refused", gvg: peerGVGPrimary, chain: swapOut,
			caller: 9, migrate: true, gvgID: 10, slot: -1,
			wantCode: ErrNoPermission.GetInnerCode()},
		{name: "swap out of a gvg: the successor of the family swap out is refused", gvg: peerGVGSecondary, chain: swapOut,
			caller: 8, migrate: true, gvgID: 11, slot: 2,
			wantCode: ErrNoPermission.GetInnerCode()},
		{name: "swap out by an sp with two slots in the gvg: the family successor copies a segment", gvg: peerGVGBoth, chain: swapOut,
			caller: 8, migrate: true, gvgID: 12, slot: -1,
			want: peerRead{key: segmentKey, length: 16}},
		{name: "swap out by an sp with two slots in the gvg: the family successor asks for the secondary slot", gvg: peerGVGBoth, chain: swapOut,
			caller: 8, migrate: true, gvgID: 12, slot: 5,
			want: peerRead{key: "e7_s0_p5_v2", length: 4}},
		{name: "swap out by an sp with two slots in the gvg: the gvg successor copies the EC piece of the slot", gvg: peerGVGBoth, chain: swapOut,
			caller: 9, migrate: true, gvgID: 12, slot: 5,
			want: peerRead{key: "e7_s0_p5_v2", length: 4}},
		{name: "swap out by an sp with two slots in the gvg: the gvg successor asks for a segment and is refused", gvg: peerGVGBoth, chain: swapOut,
			caller: 9, migrate: true, gvgID: 12, slot: -1,
			wantCode: ErrNoPermission.GetInnerCode()},
		{name: "swap out: an object of another gvg is refused", gvg: peerGVGPrimary, chain: swapOut,
			caller: 9, migrate: true, gvgID: 11, slot: -1,
			wantCode: ErrNoPermission.GetInnerCode()},
		{name: "swap out to another sp is refused", gvg: peerGVGPrimary, chain: swapOut,
			caller: 7, migrate: true, gvgID: 10, slot: -1,
			wantCode: ErrNoPermission.GetInnerCode()},
		{name: "swap out: a slot that this sp does not hold is refused", gvg: peerGVGSecondary, chain: swapOut,
			caller: 9, migrate: true, gvgID: 11, slot: -1,
			wantCode: ErrInvalidRedundancyIndex.GetInnerCode()},

		// an sp of the gvg lost a piece
		{name: "recovery of a segment: the primary sp asks a secondary sp for its EC piece", gvg: peerGVGSecondary,
			caller: 2, slot: -1,
			want: peerRead{key: ownECKey, length: 4}},
		{name: "recovery of an EC piece: a secondary sp asks the primary sp for a data piece", gvg: peerGVGPrimary,
			caller: 3, slot: 1,
			want: peerRead{key: segmentKey, offset: 4, length: 4}},
		{name: "recovery of an EC piece: a secondary sp asks the primary sp for the last data piece", gvg: peerGVGPrimary,
			caller: 5, slot: 3,
			want: peerRead{key: segmentKey, length: 16}, wantEC: true},
		{name: "recovery of an EC piece: a secondary sp asks the primary sp for a parity piece", gvg: peerGVGPrimary,
			caller: 7, slot: 5, segment: 2,
			want: peerRead{key: "s7_s2_v2", length: 8}, wantEC: true},
		{name: "recovery of an EC piece: a secondary sp asks another secondary sp for its EC piece", gvg: peerGVGSecondary,
			caller: 5, slot: 3,
			want: peerRead{key: ownECKey, length: 4}},
		{name: "recovery by an sp with two slots: it asks itself for its secondary slot", gvg: peerGVGBoth,
			caller: 1, slot: 5,
			want: peerRead{key: segmentKey, length: 16}, wantEC: true},
		{name: "recovery by an sp with two slots: it asks itself for a piece of the segment", gvg: peerGVGBoth,
			caller: 1, slot: -1,
			want: peerRead{key: "e7_s0_p5_v2", length: 4}},
		{name: "recovery while the object is updated: the sealed version is read", gvg: peerGVGSecondary,
			chain:  func(c *peerChain) { c.object.IsUpdating = true },
			caller: 2, slot: -1,
			want: peerRead{key: ownECKey, length: 4}},

		// sp 8 swaps in for an sp that left
		{name: "swap in of a family: the successor asks a secondary sp", gvg: peerGVGSecondary, chain: swapIn(4, 0, 8, 2),
			caller: 8, slot: -1,
			want: peerRead{key: ownECKey, length: 4}},
		{name: "swap in of a gvg: the successor asks the primary sp", gvg: peerGVGPrimary, chain: swapIn(0, 10, 8, 4),
			caller: 8, slot: 2,
			want: peerRead{key: segmentKey, offset: 8, length: 4}},
		{name: "swap in of a gvg next to one of its family: the gvg successor asks a secondary sp", gvg: peerGVGSecondary,
			chain:  both(swapIn(4, 0, 9, 2), swapIn(0, 11, 8, 5)),
			caller: 8, slot: 3,
			want: peerRead{key: ownECKey, length: 4}},
		{name: "swap in of a gvg next to one of its family: the family successor asks a secondary sp", gvg: peerGVGSecondary,
			chain:  both(swapIn(4, 0, 9, 2), swapIn(0, 11, 8, 5)),
			caller: 9, slot: -1,
			want: peerRead{key: ownECKey, length: 4}},
		{name: "swap in of the secondary slot of an sp with two slots: the successor asks that sp", gvg: peerGVGBoth,
			chain:  swapIn(0, 12, 8, 1),
			caller: 8, slot: 5,
			want: peerRead{key: segmentKey, length: 16}, wantEC: true},

		// no recovery
		{name: "recovery: another object id is refused", gvg: peerGVGSecondary,
			named:  func(o *storagetypes.ObjectInfo) { o.Id = sdkmath.NewUint(99) },
			caller: 2, slot: -1,
			wantCode: ErrObjectChanged.GetInnerCode()},
		{name: "recovery: another version is refused", gvg: peerGVGPrimary,
			named:  func(o *storagetypes.ObjectInfo) { o.Version = 1 },
			caller: 3, slot: 1,
			wantCode: ErrObjectChanged.GetInnerCode()},
		{name: "recovery: the slot of another sp is refused", gvg: peerGVGSecondary,
			chain:  swapIn(0, 11, 8, 6),
			caller: 5, slot: 4,
			wantCode: ErrRecoverySP.GetInnerCode()},
		{name: "recovery: a secondary sp that asks for the segment is refused", gvg: peerGVGSecondary,
			chain:  swapIn(4, 0, 8, 2),
			caller: 5, slot: -1,
			wantCode: ErrRecoverySP.GetInnerCode()},
		{name: "recovery: an sp without a slot or a swap in is refused", gvg: peerGVGSecondary,
			caller: 9, slot: 3,
			wantCode: ErrRecoverySP.GetInnerCode()},
		{name: "swap in of a gvg: another slot than the reserved one is refused", gvg: peerGVGPrimary, chain: swapIn(0, 10, 8, 4),
			caller: 8, slot: 3,
			wantCode: ErrRecoverySP.GetInnerCode()},
		{name: "swap in of a family: a secondary slot is refused", gvg: peerGVGPrimary, chain: swapIn(3, 0, 8, 1),
			caller: 8, slot: 2,
			wantCode: ErrRecoverySP.GetInnerCode()},
		{name: "recovery: this sp has no slot in the gvg", gvg: peerGVGOther,
			caller: 2, slot: -1,
			wantCode: ErrRecoverySP.GetInnerCode()},
		{name: "recovery: this sp holds only the primary slot and is asked for an EC piece of its own", gvg: peerGVGPrimary,
			caller: 1, slot: -1,
			wantCode: ErrRecoverySP.GetInnerCode()},
		{name: "recovery: a slot that the gvg does not have is refused", gvg: peerGVGPrimary,
			caller: 3, slot: 6,
			wantCode: executor.ErrRecoveryPieceIndex.GetInnerCode()},
		{name: "recovery: an object without EC pieces is refused", gvg: peerGVGSecondary,
			chain:  func(c *peerChain) { c.object.RedundancyType = storagetypes.REDUNDANCY_REPLICA_TYPE },
			caller: 2, slot: -1,
			wantCode: ErrRecoveryRedundancyType.GetInnerCode()},
		{name: "recovery: an object that is not sealed is refused", gvg: peerGVGSecondary,
			chain:  func(c *peerChain) { c.object.ObjectStatus = storagetypes.OBJECT_STATUS_CREATED },
			caller: 2, slot: -1,
			wantCode: ErrNotSealedState.GetInnerCode()},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			chain := newPeerChain(tt.gvg)
			if tt.chain != nil {
				tt.chain(chain)
			}
			g, reads := setupPeer(t, chain)
			named := *chain.object
			if tt.named != nil {
				tt.named(&named)
			}

			var (
				data []byte
				err  error
			)
			if tt.migrate {
				data, err = g.peerMigrationPiece(context.Background(), tt.caller,
					&gfsptask.GfSpMigrateGVGTask{BucketId: tt.bucketID, SrcGvg: &virtualgrouptypes.GlobalVirtualGroup{Id: tt.gvgID}},
					&gfsptask.GfSpMigratePieceTask{ObjectInfo: &named, SegmentIdx: tt.segment, RedundancyIdx: tt.slot})
			} else {
				data, err = g.peerRecoveryPiece(context.Background(), tt.caller,
					&gfsptask.GfSpRecoverPieceTask{ObjectInfo: &named, SegmentIdx: tt.segment, EcIdx: tt.slot})
			}

			if tt.wantCode != 0 {
				require.Error(t, err)
				assert.Equal(t, tt.wantCode, gfsperrors.MakeGfSpError(err).GetInnerCode(), err.Error())
				assert.Empty(t, *reads, "a refused request reads no piece")
				assert.Empty(t, chain.served)
				return
			}
			require.NoError(t, err)
			wantServed := map[spdb.BucketMigration]uint64{}
			if tt.migrate && tt.bucketID != 0 {
				wantServed[spdb.BucketMigration{BucketID: tt.bucketID, DstSPID: tt.caller, StartBlock: peerMigrationBlock}] = uint64(len(data))
			}
			assert.Equal(t, wantServed, chain.served, "only the piece of a migrating bucket is counted, for its migration")
			tt.want.version, tt.want.priority = 2, recoveryReadPriority
			if tt.migrate {
				tt.want.priority = migrationReadPriority
			}
			assert.Equal(t, []peerRead{tt.want}, *reads)
			want := peerSegment
			if tt.wantEC {
				pieces, encodeErr := redundancy.EncodeRawSegment(peerSegment, 4, 2)
				require.NoError(t, encodeErr)
				want = pieces[tt.slot]
			}
			assert.Equal(t, want, data)
		})
	}
}

// A piece of a migrating bucket is not given out if it cannot be counted as served, or if no quota is pre-deducted for
// the migration.
func TestPeerPiece_ServedBytesNotCounted(t *testing.T) {
	down := errors.New("the database does not answer")
	for name, tt := range map[string]struct {
		chain   func(c *peerChain)
		wantErr error
	}{
		"the count fails":          {chain: func(c *peerChain) { c.countErr = down }, wantErr: down},
		"no quota is pre-deducted": {chain: func(c *peerChain) { c.noQuota = true }, wantErr: ErrNoPermission},
	} {
		t.Run(name, func(t *testing.T) {
			chain := newPeerChain(peerGVGPrimary)
			migratingToSP8(chain)
			tt.chain(chain)
			g, _ := setupPeer(t, chain)

			data, err := g.peerMigrationPiece(context.Background(), 8,
				&gfsptask.GfSpMigrateGVGTask{BucketId: peerBucketID, SrcGvg: peerGVGPrimary},
				&gfsptask.GfSpMigratePieceTask{ObjectInfo: chain.object, RedundancyIdx: -1})
			require.ErrorIs(t, err, tt.wantErr)
			assert.Nil(t, data)
		})
	}
}

// An empty piece is an error of the piece store, for a bucket migration and for a swap out.
func TestPeerPiece_EmptyPiece(t *testing.T) {
	for name, bucketID := range map[string]uint64{"bucket migration": peerBucketID, "swap out": 0} {
		t.Run(name, func(t *testing.T) {
			chain := newPeerChain(peerGVGPrimary)
			chain.empty = true
			migratingToSP8(chain)
			chain.moves = append(chain.moves, peerMove{gvgID: peerGVGPrimary.GetId(), toSP: 8, family: true})
			g, reads := setupPeer(t, chain)

			data, err := g.peerMigrationPiece(context.Background(), 8,
				&gfsptask.GfSpMigrateGVGTask{BucketId: bucketID, SrcGvg: peerGVGPrimary},
				&gfsptask.GfSpMigratePieceTask{ObjectInfo: chain.object, RedundancyIdx: -1})
			require.Equal(t, downloader.ErrPieceStoreWithDetail("the stored piece is empty, object_id: 7"), err)
			assert.Nil(t, data)
			assert.Len(t, *reads, 1)
			assert.Empty(t, chain.served)
		})
	}
}

// signPeerTask signs the task of a request with the operator key of an sp and returns the header value for it.
func signPeerTask(t *testing.T, task interface {
	GetSignBytes() []byte
	SetSignature([]byte)
},
) string {
	km, err := keys.NewPrivateKeyManager(util.RandHexKey())
	require.NoError(t, err)
	signature, err := km.Sign(task.GetSignBytes())
	require.NoError(t, err)
	task.SetSignature(signature)
	msg, err := json.Marshal(task)
	require.NoError(t, err)
	return hex.EncodeToString(msg)
}

// TestPeerPiece_RecoveryHandler sends recovery requests of the secondary sp 3 to the primary sp 1.
func TestPeerPiece_RecoveryHandler(t *testing.T) {
	cases := []struct {
		name       string
		named      func(o *storagetypes.ObjectInfo)
		signer     uint32
		wantStatus int
		wantBody   string
		wantReads  []peerRead
	}{
		{name: "the sp of the slot gets the piece of the object on chain", signer: 3,
			wantStatus: http.StatusOK, wantBody: string(peerSegment),
			wantReads: []peerRead{{key: "s7_s0_v2", offset: 4, length: 4, version: 2, priority: recoveryReadPriority}}},
		{name: "a request that names another object id is refused", signer: 3,
			named:      func(o *storagetypes.ObjectInfo) { o.Id = sdkmath.NewUint(99) },
			wantStatus: http.StatusNotAcceptable, wantBody: ErrObjectChanged.GetDescription()},
		{name: "a request that names another version is refused", signer: 3,
			named:      func(o *storagetypes.ObjectInfo) { o.Version = 1 },
			wantStatus: http.StatusNotAcceptable, wantBody: ErrObjectChanged.GetDescription()},
		{name: "an sp of another slot is refused", signer: 4,
			wantStatus: int(ErrRecoverySP.GetHttpStatusCode()), wantBody: ErrRecoverySP.GetDescription()},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			chain := newPeerChain(peerGVGPrimary)
			chain.signer = tt.signer
			g, reads := setupPeer(t, chain)
			named := *chain.object
			if tt.named != nil {
				tt.named(&named)
			}
			task := &gfsptask.GfSpRecoverPieceTask{
				Task: &gfsptask.GfSpTask{UpdateTime: time.Now().Unix()}, ObjectInfo: &named, EcIdx: 1,
			}
			req := httptest.NewRequest(http.MethodGet, scheme+testDomain+RecoverObjectPiecePath, nil)
			req.Header.Set(GnfdRecoveryMsgHeader, signPeerTask(t, task))
			w := httptest.NewRecorder()
			mockGetRecoverDataHandlerRoute(t, g).ServeHTTP(w, req)

			assert.Equal(t, tt.wantStatus, w.Code)
			assert.Contains(t, w.Body.String(), tt.wantBody)
			assert.Equal(t, tt.wantReads, append([]peerRead(nil), *reads...))
		})
	}
}

// An expired recovery request is refused, with or without an object.
func TestPeerPiece_RecoveryHandlerExpired(t *testing.T) {
	chain := newPeerChain(peerGVGPrimary)
	chain.signer = 3
	for _, named := range []*storagetypes.ObjectInfo{chain.object, nil} {
		g, reads := setupPeer(t, chain)
		task := &gfsptask.GfSpRecoverPieceTask{
			Task: &gfsptask.GfSpTask{UpdateTime: time.Now().Unix() - int64(MaxSpRequestExpiryAgeInSec) - 60}, ObjectInfo: named, EcIdx: 1,
		}
		req := httptest.NewRequest(http.MethodGet, scheme+testDomain+RecoverObjectPiecePath, nil)
		req.Header.Set(GnfdRecoveryMsgHeader, signPeerTask(t, task))
		w := httptest.NewRecorder()
		mockGetRecoverDataHandlerRoute(t, g).ServeHTTP(w, req)

		assert.Equal(t, int(ErrTaskMsgExpired.GetHttpStatusCode()), w.Code)
		assert.Contains(t, w.Body.String(), ErrTaskMsgExpired.GetDescription())
		assert.Empty(t, *reads)
	}
}

// TestPeerPiece_MigrationHandler sends migrate piece requests for bucket 5, which migrates from sp 1 to sp 8.
func TestPeerPiece_MigrationHandler(t *testing.T) {
	bucketTask := gfsptask.GfSpMigrateGVGTask{BucketId: peerBucketID, SrcGvg: peerGVGPrimary}
	cases := []struct {
		name       string
		chain      func(c *peerChain)
		named      func(o *storagetypes.ObjectInfo)
		gvgTask    gfsptask.GfSpMigrateGVGTask
		signer     uint32
		wantStatus int
		wantBody   string
		wantReads  []peerRead
	}{
		{name: "the destination gets the piece of the object on chain", gvgTask: bucketTask, signer: 8,
			wantStatus: http.StatusOK, wantBody: string(peerSegment),
			wantReads: []peerRead{{key: "s7_s0_v2", length: 16, version: 2, priority: migrationReadPriority}}},
		{name: "a request that names another object id is refused", gvgTask: bucketTask, signer: 8,
			named:      func(o *storagetypes.ObjectInfo) { o.Id = sdkmath.NewUint(99) },
			wantStatus: http.StatusNotAcceptable, wantBody: ErrObjectChanged.GetDescription()},
		{name: "a request that names another version is refused", gvgTask: bucketTask, signer: 8,
			named:      func(o *storagetypes.ObjectInfo) { o.Version = 1 },
			wantStatus: http.StatusNotAcceptable, wantBody: ErrObjectChanged.GetDescription()},
		{name: "an object of another bucket than the one that migrates is refused", signer: 8,
			chain:      func(c *peerChain) { c.moves = []peerMove{{bucketID: 6, toSP: 8}} },
			gvgTask:    gfsptask.GfSpMigrateGVGTask{BucketId: 6, SrcGvg: peerGVGPrimary},
			wantStatus: int(ErrNoPermission.GetHttpStatusCode()), wantBody: ErrNoPermission.GetDescription()},
		{name: "an object of another gvg than the one that is swapped out is refused", signer: 8,
			chain:      func(c *peerChain) { c.moves = []peerMove{{gvgID: 11, toSP: 8}} },
			gvgTask:    gfsptask.GfSpMigrateGVGTask{SrcGvg: peerGVGSecondary},
			wantStatus: int(ErrNoPermission.GetHttpStatusCode()), wantBody: ErrNoPermission.GetDescription()},
		{name: "an sp that the bucket does not migrate to is refused", gvgTask: bucketTask, signer: 9,
			wantStatus: int(ErrNoPermission.GetHttpStatusCode()), wantBody: ErrNoPermission.GetDescription()},
		{name: "the answer of the index for a migration that ended is passed on", gvgTask: bucketTask, signer: 8,
			chain:      func(c *peerChain) { c.indexErr = peerEndedError },
			wantStatus: http.StatusNotAcceptable, wantBody: peerEndedError.GetDescription()},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			chain := newPeerChain(peerGVGPrimary)
			migratingToSP8(chain)
			chain.signer = tt.signer
			if tt.chain != nil {
				tt.chain(chain)
			}
			g, reads := setupPeer(t, chain)
			named := *chain.object
			if tt.named != nil {
				tt.named(&named)
			}
			pieceMsg, err := json.Marshal(&gfsptask.GfSpMigratePieceTask{ObjectInfo: &named, RedundancyIdx: -1})
			require.NoError(t, err)
			tt.gvgTask.ExpireTime = time.Now().Unix() + 60
			req := httptest.NewRequest(http.MethodGet, scheme+testDomain+MigratePiecePath, nil)
			req.Header.Set(GnfdMigratePieceMsgHeader, hex.EncodeToString(pieceMsg))
			req.Header.Set(GnfdMigrateGVGMsgHeader, signPeerTask(t, &tt.gvgTask))
			w := httptest.NewRecorder()
			mockMigratePieceHandlerRoute(t, g).ServeHTTP(w, req)

			assert.Equal(t, tt.wantStatus, w.Code)
			assert.Contains(t, w.Body.String(), tt.wantBody)
			assert.Equal(t, tt.wantReads, append([]peerRead(nil), *reads...))
		})
	}
}

func TestLoadPeerObject_ChainErrors(t *testing.T) {
	named := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(7), BucketName: mockBucketName, ObjectName: mockObjectName}
	object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(7), BucketName: mockBucketName, ObjectStatus: storagetypes.OBJECT_STATUS_SEALED}
	cases := []struct {
		name  string
		named *storagetypes.ObjectInfo
		fn    func(m *consensus.MockConsensus)
	}{
		{name: "the request names no object", fn: func(*consensus.MockConsensus) {}},
		{name: "the object is not on chain", named: named, fn: func(m *consensus.MockConsensus) {
			m.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil, mockErr)
		}},
		{name: "the bucket query fails", named: named, fn: func(m *consensus.MockConsensus) {
			m.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), gomock.Any(), gomock.Any()).Return(object, peerGVGPrimary, nil)
			m.EXPECT().QueryBucketInfo(gomock.Any(), gomock.Any()).Return(nil, mockErr)
		}},
		{name: "the params query fails", named: named, fn: func(m *consensus.MockConsensus) {
			m.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), gomock.Any(), gomock.Any()).Return(object, peerGVGPrimary, nil)
			m.EXPECT().QueryBucketInfo(gomock.Any(), gomock.Any()).Return(&storagetypes.BucketInfo{}, nil)
			m.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(nil, mockErr)
		}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			g := setup(t)
			consensusMock := consensus.NewMockConsensus(gomock.NewController(t))
			tt.fn(consensusMock)
			g.baseApp.SetConsensus(consensusMock)
			o, err := g.loadPeerObject(context.Background(), tt.named)
			assert.Nil(t, o)
			assert.Equal(t, ErrInvalidHeader, err)
		})
	}
}

// TestPeerPiece_Queries holds what a peer piece costs: three chain queries and, for a migration, one index query;
// one more chain query for a swap in successor, and one write of the served bytes for a migrating bucket.
func TestPeerPiece_Queries(t *testing.T) {
	onChain := newPeerChain(peerGVGPrimary)
	migratingToSP8(onChain)
	object := onChain.object
	permission := &metadatatypes.GfSpVerifyMigrateGVGPermissionResponse{
		Effect: permissiontypes.EFFECT_ALLOW, StartBlock: peerMigrationBlock,
	}
	load := func(m *consensus.MockConsensus) {
		m.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), gomock.Any(), gomock.Any()).Return(object, onChain.gvg, nil).Times(1)
		m.EXPECT().QueryBucketInfo(gomock.Any(), gomock.Any()).Return(onChain.bucket, nil).Times(1)
		m.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(&storagetypes.Params{
			VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16, RedundantDataChunkNum: 4, RedundantParityChunkNum: 2},
		}, nil).Times(1)
	}
	cases := []struct {
		name string
		fn   func(g *GateModular, chain *consensus.MockConsensus, client *gfspclient.MockGfSpClientAPI) ([]byte, error)
	}{
		{name: "migration", fn: func(g *GateModular, chain *consensus.MockConsensus, client *gfspclient.MockGfSpClientAPI) ([]byte, error) {
			load(chain)
			client.EXPECT().VerifyMigrateGVGPermission(gomock.Any(), peerBucketID, uint32(10), uint32(8), true).Return(permission, nil).Times(1)
			db := spdb.NewMockSPDB(gomock.NewController(t))
			db.EXPECT().AddBucketMigrationServedBytes(spdb.BucketMigration{BucketID: peerBucketID, DstSPID: 8, StartBlock: peerMigrationBlock},
				uint64(len(peerSegment))).Return(true, nil).Times(1)
			g.baseApp.SetGfSpDB(db)
			return g.peerMigrationPiece(context.Background(), 8,
				&gfsptask.GfSpMigrateGVGTask{BucketId: peerBucketID, SrcGvg: peerGVGPrimary},
				&gfsptask.GfSpMigratePieceTask{ObjectInfo: object, RedundancyIdx: -1})
		}},
		{name: "recovery", fn: func(g *GateModular, chain *consensus.MockConsensus, _ *gfspclient.MockGfSpClientAPI) ([]byte, error) {
			load(chain)
			return g.peerRecoveryPiece(context.Background(), 3, &gfsptask.GfSpRecoverPieceTask{ObjectInfo: object, EcIdx: 1})
		}},
		{name: "recovery by a swap in successor", fn: func(g *GateModular, chain *consensus.MockConsensus, _ *gfspclient.MockGfSpClientAPI) ([]byte, error) {
			load(chain)
			chain.EXPECT().QuerySwapInInfo(gomock.Any(), uint32(0), uint32(10)).Return(
				&virtualgrouptypes.SwapInInfo{SuccessorSpId: 8, TargetSpId: 3}, nil).Times(1)
			return g.peerRecoveryPiece(context.Background(), 8, &gfsptask.GfSpRecoverPieceTask{ObjectInfo: object, EcIdx: 1})
		}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			g := setup(t)
			g.spID = peerSelfSP
			g.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
			ctrl := gomock.NewController(t)
			chain, client := consensus.NewMockConsensus(ctrl), gfspclient.NewMockGfSpClientAPI(ctrl)
			client.EXPECT().GetPiece(gomock.Any(), gomock.Any()).Return(peerSegment, nil).Times(1)
			g.baseApp.SetConsensus(chain)
			g.baseApp.SetGfSpClient(client)
			data, err := tt.fn(g, chain, client)
			require.NoError(t, err)
			assert.Equal(t, peerSegment, data)
		})
	}
}
