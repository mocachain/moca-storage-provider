package executor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/0xPolygon/polygon-edge/bls"
	"github.com/mocachain/moca-common/go/hash"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	corercmgr "github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtual_types "github.com/mocachain/moca/v2/x/virtualgroup/types"
	"gorm.io/gorm"
)

const (
	mockBucketName = "mock-bucket-name"
	mockObjectName = "mock-object-name"
)

func mustMarshalBLSSignatures(t *testing.T, total int) [][]byte {
	t.Helper()

	signatures := make([][]byte, 0, total)
	for i := 0; i < total; i++ {
		key, err := bls.GenerateBlsKey()
		require.NoError(t, err)

		signature, err := key.Sign([]byte("seal-object"), []byte("test-domain"))
		require.NoError(t, err)

		raw, err := signature.Marshal()
		require.NoError(t, err)
		signatures = append(signatures, raw)
	}

	return signatures
}

func TestErrGfSpDBWithDetail(t *testing.T) {
	err := ErrGfSpDBWithDetail("test")
	assert.NotNil(t, err)
}

func TestErrPieceStoreWithDetail(t *testing.T) {
	err := ErrPieceStoreWithDetail("test")
	assert.NotNil(t, err)
}

func TestErrConsensusWithDetail(t *testing.T) {
	err := ErrConsensusWithDetail("test")
	assert.NotNil(t, err)
}

func TestValidateReplicateCardinality_RejectsMismatchedCollections(t *testing.T) {
	err := validateReplicateCardinality([]string{"secondary-1", "secondary-2"}, []uint32{1}, make([][]byte, 2))

	assert.ErrorIs(t, err, ErrReplicateIdsOutOfBounds)
}

func TestExecuteModular_HandleSealObjectTask(t *testing.T) {
	cases := []struct {
		name      string
		task      coretask.SealObjectTask
		fn        func() *ExecuteModular
		wantedErr error
	}{
		{
			name:      "dangling pointer",
			task:      &gfsptask.GfSpSealObjectTask{Task: &gfsptask.GfSpTask{}},
			fn:        func() *ExecuteModular { return setup(t) },
			wantedErr: ErrDanglingPointer,
		},
		{
			name: "invalid secondary sig",
			task: &gfsptask.GfSpSealObjectTask{
				Task:                &gfsptask.GfSpTask{MaxRetry: 1},
				ObjectInfo:          &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
				StorageParams:       &storagetypes.Params{},
				SecondarySignatures: [][]byte{[]byte("test")},
			},
			fn:        func() *ExecuteModular { return setup(t) },
			wantedErr: ErrUnsealed,
		},
		{
			name: "object is sealed",
			task: &gfsptask.GfSpSealObjectTask{
				Task:                &gfsptask.GfSpTask{MaxRetry: 1},
				ObjectInfo:          &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
				StorageParams:       &storagetypes.Params{},
				SecondarySignatures: mustMarshalBLSSignatures(t, 4),
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				e.maxListenSealRetry = 1
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().SealObject(gomock.Any(), gomock.Any()).Return("", mockErr).Times(2)
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().ListenObjectSeal(gomock.Any(), gomock.Any(), gomock.Any()).Return(true, nil).Times(1)
				e.baseApp.SetConsensus(m1)
				return e
			},
			wantedErr: ErrUnsealed,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			tt.fn().HandleSealObjectTask(context.TODO(), tt.task)
		})
	}
}

func TestExecuteModular_HandleSealObjectTask_SendsTheChecksumsOfAllPieces(t *testing.T) {
	e := setup(t)
	e.maxListenSealRetry = 1
	ctrl := gomock.NewController(t)
	pieceChecksums := func(redundancyIdx int32) [][]byte {
		return [][]byte{hash.GenerateChecksum([]byte{byte(redundancyIdx)})}
	}
	db := corespdb.NewMockSPDB(ctrl)
	db.EXPECT().GetPendingIntegrity(gomock.Any(), int32(piecestore.PrimarySPRedundancyIndex)).Return(
		&corespdb.IntegrityMeta{PieceChecksumList: pieceChecksums(piecestore.PrimarySPRedundancyIndex)}, nil)
	db.EXPECT().GetAllReplicatePieceChecksum(uint64(1), gomock.Any(), uint32(1)).DoAndReturn(
		func(_ uint64, redundancyIdx int32, _ uint32) ([][]byte, error) {
			return pieceChecksums(redundancyIdx), nil
		}).AnyTimes()
	e.baseApp.SetGfSpDB(db)
	e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	con := consensus.NewMockConsensus(ctrl)
	con.EXPECT().ListenObjectSeal(gomock.Any(), gomock.Any(), gomock.Any()).Return(true, nil)
	e.baseApp.SetConsensus(con)
	var sent [][]byte
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	client.EXPECT().SealObjectV2(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, msg *storagetypes.MsgSealObjectV2) (string, error) {
			sent = msg.GetExpectChecksums()
			return "hash", nil
		})
	e.baseApp.SetGfSpClient(client)

	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16}}
	task := &gfsptask.GfSpSealObjectTask{}
	task.InitSealObjectTask(1, &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 8}, params, 0,
		[]string{"sp0", "sp1", "sp2"}, mustMarshalBLSSignatures(t, 3), 0, 0, true)
	e.HandleSealObjectTask(context.Background(), task)

	assert.NoError(t, task.Error())
	var want [][]byte
	for redundancyIdx := int32(piecestore.PrimarySPRedundancyIndex); redundancyIdx < 3; redundancyIdx++ {
		want = append(want, hash.GenerateIntegrityHash(pieceChecksums(redundancyIdx)))
	}
	assert.Equal(t, want, sent)
}

func TestExecuteModular_sealObject(t *testing.T) {
	cases := []struct {
		name      string
		fn        func() *ExecuteModular
		wantedErr error
	}{
		{
			name: "object unsealed",
			fn: func() *ExecuteModular {
				e := setup(t)
				e.maxListenSealRetry = 1
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().SealObject(gomock.Any(), gomock.Any()).Return("", mockErr).Times(2)
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().ListenObjectSeal(gomock.Any(), gomock.Any(), gomock.Any()).Return(false, nil).Times(1)
				e.baseApp.SetConsensus(m1)
				return e
			},
			wantedErr: ErrUnsealed,
		},
		{
			name: "object is sealed",
			fn: func() *ExecuteModular {
				e := setup(t)
				e.maxListenSealRetry = 1
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().SealObject(gomock.Any(), gomock.Any()).Return("txHash", nil).Times(1)
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().ListenObjectSeal(gomock.Any(), gomock.Any(), gomock.Any()).Return(true, nil).Times(1)
				e.baseApp.SetConsensus(m1)
				return e
			},
			wantedErr: nil,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)}
			task := &gfsptask.GfSpUploadObjectTask{
				Task:                 &gfsptask.GfSpTask{MaxRetry: 1},
				VirtualGroupFamilyId: 1,
				ObjectInfo:           objectInfo,
				StorageParams:        &storagetypes.Params{},
			}
			sealMsg := &storagetypes.MsgSealObject{ObjectName: "mockObjectName"}
			err := tt.fn().sealObject(context.TODO(), task, sealMsg)
			assert.Equal(t, tt.wantedErr, err)
		})
	}
}

func TestExecuteModular_listenSealObject(t *testing.T) {
	cases := []struct {
		name      string
		fn        func() *ExecuteModular
		wantedErr error
	}{
		{
			name: "failed to listen object seal",
			fn: func() *ExecuteModular {
				e := setup(t)
				e.maxListenSealRetry = 1
				ctrl := gomock.NewController(t)
				m := consensus.NewMockConsensus(ctrl)
				m.EXPECT().ListenObjectSeal(gomock.Any(), gomock.Any(), gomock.Any()).Return(false, mockErr).Times(1)
				e.baseApp.SetConsensus(m)
				return e
			},
			wantedErr: mockErr,
		},
		{
			name: "object unsealed",
			fn: func() *ExecuteModular {
				e := setup(t)
				e.maxListenSealRetry = 1
				ctrl := gomock.NewController(t)
				m := consensus.NewMockConsensus(ctrl)
				m.EXPECT().ListenObjectSeal(gomock.Any(), gomock.Any(), gomock.Any()).Return(false, nil).Times(1)
				e.baseApp.SetConsensus(m)
				return e
			},
			wantedErr: ErrUnsealed,
		},
		{
			name: "object is sealed",
			fn: func() *ExecuteModular {
				e := setup(t)
				e.maxListenSealRetry = 1
				ctrl := gomock.NewController(t)
				m := consensus.NewMockConsensus(ctrl)
				m.EXPECT().ListenObjectSeal(gomock.Any(), gomock.Any(), gomock.Any()).Return(true, nil).Times(1)
				e.baseApp.SetConsensus(m)
				return e
			},
			wantedErr: nil,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)}
			task := &gfsptask.GfSpUploadObjectTask{
				Task:                 &gfsptask.GfSpTask{},
				VirtualGroupFamilyId: 1,
				ObjectInfo:           objectInfo,
				StorageParams:        &storagetypes.Params{},
			}
			err := tt.fn().listenSealObject(context.TODO(), task, objectInfo)
			assert.Equal(t, tt.wantedErr, err)
		})
	}
}

func TestExecuteModular_HandleReceivePieceTask(t *testing.T) {
	cases := []struct {
		name string
		task coretask.ReceivePieceTask
		fn   func() *ExecuteModular
	}{
		{
			name: "task pointer dangling",
			task: &gfsptask.GfSpReceivePieceTask{},
			fn:   func() *ExecuteModular { return setup(t) },
		},
		{
			name: "failed to get object info",
			task: &gfsptask.GfSpReceivePieceTask{
				Task:          &gfsptask.GfSpTask{},
				ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
				StorageParams: &storagetypes.Params{MaxPayloadSize: 10},
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetObjectByID(gomock.Any(), gomock.Any()).Return(nil, mockErr).Times(1)
				e.baseApp.SetGfSpClient(m)
				return e
			},
		},
		{
			name: "failed to confirm receive task, object is unsealed",
			task: &gfsptask.GfSpReceivePieceTask{
				Task:          &gfsptask.GfSpTask{},
				ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
				StorageParams: &storagetypes.Params{MaxPayloadSize: 10},
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetObjectByID(gomock.Any(), gomock.Any()).Return(&storagetypes.ObjectInfo{
					ObjectStatus: storagetypes.OBJECT_STATUS_CREATED,
				}, nil).Times(1)
				e.baseApp.SetGfSpClient(m)
				return e
			},
		},
		{
			name: "failed to get bucket by bucket name",
			task: &gfsptask.GfSpReceivePieceTask{
				Task:          &gfsptask.GfSpTask{},
				ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
				StorageParams: &storagetypes.Params{MaxPayloadSize: 10},
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetObjectByID(gomock.Any(), gomock.Any()).Return(&storagetypes.ObjectInfo{
					ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
				}, nil).Times(1)
				m.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, mockErr).Times(1)
				e.baseApp.SetGfSpClient(m)
				return e
			},
		},
		{
			name: "failed to get global virtual group",
			task: &gfsptask.GfSpReceivePieceTask{
				Task:          &gfsptask.GfSpTask{},
				ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
				StorageParams: &storagetypes.Params{MaxPayloadSize: 10},
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetObjectByID(gomock.Any(), gomock.Any()).Return(&storagetypes.ObjectInfo{
					ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
				}, nil).Times(1)
				m.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), gomock.Any()).Return(&metadatatypes.Bucket{
					BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
				}, nil).Times(1)
				m.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, mockErr).Times(1)
				e.baseApp.SetGfSpClient(m)
				return e
			},
		},
		{
			name: "replicate idx out of bounds",
			task: &gfsptask.GfSpReceivePieceTask{
				Task:          &gfsptask.GfSpTask{},
				ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
				StorageParams: &storagetypes.Params{MaxPayloadSize: 10},
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetObjectByID(gomock.Any(), gomock.Any()).Return(&storagetypes.ObjectInfo{
					ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
				}, nil).Times(1)
				m.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), gomock.Any()).Return(&metadatatypes.Bucket{
					BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
				}, nil).Times(1)
				m.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(&virtual_types.GlobalVirtualGroup{
					SecondarySpIds: []uint32{},
				}, nil).Times(1)
				e.baseApp.SetGfSpClient(m)
				return e
			},
		},
		{
			name: "failed to get sp id",
			task: &gfsptask.GfSpReceivePieceTask{
				Task:          &gfsptask.GfSpTask{},
				ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
				StorageParams: &storagetypes.Params{MaxPayloadSize: 10},
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetObjectByID(gomock.Any(), gomock.Any()).Return(&storagetypes.ObjectInfo{
					ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
				}, nil).Times(1)
				m.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), gomock.Any()).Return(&metadatatypes.Bucket{
					BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
				}, nil).Times(1)
				m.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(&virtual_types.GlobalVirtualGroup{
					SecondarySpIds: []uint32{1},
				}, nil).Times(1)
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(nil, mockErr).Times(1)
				e.baseApp.SetConsensus(m1)
				return e
			},
		},
		{
			name: "success",
			task: &gfsptask.GfSpReceivePieceTask{
				Task:          &gfsptask.GfSpTask{},
				ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
				StorageParams: &storagetypes.Params{MaxPayloadSize: 10},
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetObjectByID(gomock.Any(), gomock.Any()).Return(&storagetypes.ObjectInfo{
					ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
				}, nil).Times(1)
				m.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), gomock.Any()).Return(&metadatatypes.Bucket{
					BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
				}, nil).Times(1)
				m.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(&virtual_types.GlobalVirtualGroup{
					SecondarySpIds: []uint32{1},
				}, nil).Times(1)
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{Id: 1}, nil).Times(1)
				e.baseApp.SetConsensus(m1)
				return e
			},
		},
		{
			name: "failed to delete integrity, REDUNDANCY_EC_TYPE and failed to delete piece data",
			task: &gfsptask.GfSpReceivePieceTask{
				Task: &gfsptask.GfSpTask{},
				ObjectInfo: &storagetypes.ObjectInfo{
					Id:             sdkmath.NewUint(1),
					RedundancyType: storagetypes.REDUNDANCY_EC_TYPE,
				},
				StorageParams: &storagetypes.Params{MaxPayloadSize: 10},
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetObjectByID(gomock.Any(), gomock.Any()).Return(&storagetypes.ObjectInfo{
					ObjectStatus: storagetypes.OBJECT_STATUS_SEALED, Id: sdkmath.NewUint(1),
				}, nil).Times(1)
				m.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), gomock.Any()).Return(&metadatatypes.Bucket{
					BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
				}, nil).Times(1)
				m.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(&virtual_types.GlobalVirtualGroup{
					SecondarySpIds: []uint32{2},
				}, nil).Times(1)
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{Id: 1}, nil).Times(1)
				e.baseApp.SetConsensus(m1)

				m2 := corespdb.NewMockSPDB(ctrl)
				m2.EXPECT().DeleteObjectIntegrity(gomock.Any(), gomock.Any()).Return(mockErr).Times(1)
				e.baseApp.SetGfSpDB(m2)

				m3 := piecestore.NewMockPieceOp(ctrl)
				m3.EXPECT().SegmentPieceCount(gomock.Any(), gomock.Any()).Return(uint32(1)).Times(1)
				m3.EXPECT().ECPieceKey(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("test").Times(1)
				e.baseApp.SetPieceOp(m3)

				m4 := piecestore.NewMockPieceStore(ctrl)
				m4.EXPECT().DeletePiece(gomock.Any(), gomock.Any()).Return(mockErr).Times(1)
				e.baseApp.SetPieceStore(m4)
				return e
			},
		},
		{
			name: "non REDUNDANCY_EC_TYPE and succeed to delete piece data",
			task: &gfsptask.GfSpReceivePieceTask{
				Task: &gfsptask.GfSpTask{},
				ObjectInfo: &storagetypes.ObjectInfo{
					Id:             sdkmath.NewUint(1),
					RedundancyType: storagetypes.REDUNDANCY_REPLICA_TYPE,
				},
				StorageParams: &storagetypes.Params{MaxPayloadSize: 10},
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetObjectByID(gomock.Any(), gomock.Any()).Return(&storagetypes.ObjectInfo{
					ObjectStatus: storagetypes.OBJECT_STATUS_SEALED, Id: sdkmath.NewUint(1),
				}, nil).Times(1)
				m.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), gomock.Any()).Return(&metadatatypes.Bucket{
					BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
				}, nil).Times(1)
				m.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(&virtual_types.GlobalVirtualGroup{
					SecondarySpIds: []uint32{2},
				}, nil).Times(1)
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{Id: 1}, nil).Times(1)
				e.baseApp.SetConsensus(m1)

				m2 := spdb.NewMockSPDB(ctrl)
				m2.EXPECT().DeleteObjectIntegrity(gomock.Any(), gomock.Any()).Return(nil).Times(1)
				e.baseApp.SetGfSpDB(m2)

				m3 := piecestore.NewMockPieceOp(ctrl)
				m3.EXPECT().SegmentPieceCount(gomock.Any(), gomock.Any()).Return(uint32(1)).Times(1)
				m3.EXPECT().SegmentPieceKey(gomock.Any(), gomock.Any(), gomock.Any()).Return("test").Times(1)
				e.baseApp.SetPieceOp(m3)

				m4 := piecestore.NewMockPieceStore(ctrl)
				m4.EXPECT().DeletePiece(gomock.Any(), gomock.Any()).Return(nil).Times(1)
				e.baseApp.SetPieceStore(m4)
				return e
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			tt.fn().HandleReceivePieceTask(context.TODO(), tt.task)
		})
	}
}

func TestExecuteModular_HandleReceivePieceTask_MismatchOfAnUpdateKeepsTheSealedIntegrity(t *testing.T) {
	e := setup(t)
	e.spID = 1
	ctrl := gomock.NewController(t)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	client.EXPECT().GetObjectByID(gomock.Any(), uint64(1)).Return(&storagetypes.ObjectInfo{
		Id: sdkmath.NewUint(1), PayloadSize: 20, ObjectStatus: storagetypes.OBJECT_STATUS_SEALED, Version: 3,
	}, nil)
	client.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), gomock.Any()).Return(
		&metadatatypes.Bucket{BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)}}, nil)
	client.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(
		&virtual_types.GlobalVirtualGroup{PrimarySpId: 3, SecondarySpIds: []uint32{2, 1}}, nil)
	e.baseApp.SetGfSpClient(client)
	upload := &storagetypes.ObjectInfo{
		Id: sdkmath.NewUint(1), PayloadSize: 20, ObjectStatus: storagetypes.OBJECT_STATUS_SEALED, IsUpdating: true, Version: 3,
	}
	// DeleteObjectIntegrity has no expectation: a call of it fails the test
	db := corespdb.NewMockSPDB(ctrl)
	db.EXPECT().DropPendingIntegrity(upload, int32(0)).Return(nil)
	e.baseApp.SetGfSpDB(db)
	e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	store := piecestore.NewMockPieceStore(ctrl)
	store.EXPECT().DeletePiece(gomock.Any(), "e1_s0_p0_v3").Return(nil)
	store.EXPECT().DeletePiece(gomock.Any(), "e1_s1_p0_v3").Return(nil)
	e.baseApp.SetPieceStore(store)

	task := &gfsptask.GfSpReceivePieceTask{
		Task:       &gfsptask.GfSpTask{},
		ObjectInfo: upload,
		StorageParams: &storagetypes.Params{
			VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16},
			MaxPayloadSize:  1 << 20,
		},
	}
	e.HandleReceivePieceTask(context.Background(), task)
	assert.Equal(t, ErrSecondaryMismatch, task.Error())
}

// The object in the index is compared with the version that the task has received.
func TestExecuteModular_HandleReceivePieceTask_ComparesTheVersion(t *testing.T) {
	for name, tc := range map[string]struct {
		sealed    int64
		updating  bool
		wantErr   error
		wantGroup bool
	}{
		"update is not sealed":                {sealed: 0, updating: true, wantErr: ErrUnsealed},
		"index has not seen the update":       {sealed: 0, wantErr: ErrUnsealed},
		"sealed":                              {sealed: 1, wantGroup: true},
		"sealed, the next update has started": {sealed: 1, updating: true, wantGroup: true},
		"a later version is sealed":           {sealed: 2},
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			e.spID = 1
			ctrl := gomock.NewController(t)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			e.baseApp.SetGfSpClient(client)
			// neither has an expectation: nothing is deleted
			e.baseApp.SetGfSpDB(corespdb.NewMockSPDB(ctrl))
			e.baseApp.SetPieceStore(piecestore.NewMockPieceStore(ctrl))
			client.EXPECT().GetObjectByID(gomock.Any(), uint64(1)).Return(&storagetypes.ObjectInfo{
				Id: sdkmath.NewUint(1), PayloadSize: 20, ObjectStatus: storagetypes.OBJECT_STATUS_SEALED,
				Version: tc.sealed, IsUpdating: tc.updating, LocalVirtualGroupId: 5,
			}, nil)
			if tc.wantGroup {
				client.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), gomock.Any()).Return(
					&metadatatypes.Bucket{BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)}}, nil)
				client.EXPECT().GetGlobalVirtualGroup(gomock.Any(), uint64(1), uint32(5)).Return(
					&virtual_types.GlobalVirtualGroup{PrimarySpId: 3, SecondarySpIds: []uint32{1, 2}}, nil)
			}

			task := &gfsptask.GfSpReceivePieceTask{
				Task: &gfsptask.GfSpTask{},
				ObjectInfo: &storagetypes.ObjectInfo{
					Id: sdkmath.NewUint(1), PayloadSize: 20, ObjectStatus: storagetypes.OBJECT_STATUS_SEALED, IsUpdating: true, Version: 1,
				},
				StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16}},
			}
			e.HandleReceivePieceTask(t.Context(), task)
			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, task.Error())
			} else {
				assert.NoError(t, task.Error())
			}
			assert.Equal(t, tc.wantErr == nil, task.GetSealed())
		})
	}
}

func TestExecuteModular_HandleReceivePieceTask_DeletesEveryPieceOfAMismatch(t *testing.T) {
	ecPieces, segments := []string{"e1_s0_p0", "e1_s1_p0", "e1_s2_p0"}, []string{"s1_s0", "s1_s1", "s1_s2"}
	const ec, replica = storagetypes.REDUNDANCY_EC_TYPE, storagetypes.REDUNDANCY_REPLICA_TYPE
	cases := []struct {
		name       string
		redundancy storagetypes.RedundancyType
		gvg        virtual_types.GlobalVirtualGroup
		want       []string
	}{
		{"EC, not in the group", ec, virtual_types.GlobalVirtualGroup{PrimarySpId: 3, SecondarySpIds: []uint32{2, 4}}, ecPieces},
		{"EC, at another position", ec, virtual_types.GlobalVirtualGroup{PrimarySpId: 3, SecondarySpIds: []uint32{2, 1}}, ecPieces},
		{"replica, not in the group", replica, virtual_types.GlobalVirtualGroup{PrimarySpId: 3, SecondarySpIds: []uint32{2, 4}}, segments},
		{"replica, at another position", replica, virtual_types.GlobalVirtualGroup{PrimarySpId: 3, SecondarySpIds: []uint32{2, 1}}, nil},
		{"replica, primary", replica, virtual_types.GlobalVirtualGroup{PrimarySpId: 1, SecondarySpIds: []uint32{2, 4}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t)
			e.spID = 1
			ctrl := gomock.NewController(t)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			object := &storagetypes.ObjectInfo{
				Id: sdkmath.NewUint(1), PayloadSize: 40, ObjectStatus: storagetypes.OBJECT_STATUS_SEALED, RedundancyType: tc.redundancy,
			}
			client.EXPECT().GetObjectByID(gomock.Any(), uint64(1)).Return(object, nil)
			client.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), gomock.Any()).Return(
				&metadatatypes.Bucket{BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)}}, nil)
			client.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(&tc.gvg, nil)
			e.baseApp.SetGfSpClient(client)
			db := corespdb.NewMockSPDB(ctrl)
			db.EXPECT().DeleteObjectIntegrity(uint64(1), int32(0)).Return(nil)
			e.baseApp.SetGfSpDB(db)
			e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
			var deleted []string
			store := piecestore.NewMockPieceStore(ctrl)
			store.EXPECT().DeletePiece(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, key string) error {
				deleted = append(deleted, key)
				return nil
			}).AnyTimes()
			e.baseApp.SetPieceStore(store)

			task := &gfsptask.GfSpReceivePieceTask{
				Task:       &gfsptask.GfSpTask{},
				ObjectInfo: object,
				StorageParams: &storagetypes.Params{
					VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16},
					MaxPayloadSize:  1 << 20,
				},
			}
			e.HandleReceivePieceTask(context.Background(), task)
			assert.Equal(t, ErrSecondaryMismatch, task.Error())
			assert.Equal(t, tc.want, deleted)
		})
	}
}

func TestExecuteModular_HandleGCObjectTask(t *testing.T) {
	cases := []struct {
		name string
		task coretask.GCObjectTask
		fn   func() *ExecuteModular
	}{
		{
			name: "failed to query deleted object list",
			task: &gfsptask.GfSpGCObjectTask{
				Task: &gfsptask.GfSpTask{},
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().ListDeletedObjectsByBlockNumberRange(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(),
					gomock.Any()).Return(nil, uint64(0), mockErr).Times(1)
				m.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).Times(1)
				e.baseApp.SetGfSpClient(m)
				return e
			},
		},
		{
			name: "metadata is not latest",
			task: &gfsptask.GfSpGCObjectTask{
				Task:             &gfsptask.GfSpTask{},
				StartBlockNumber: 1,
				EndBlockNumber:   2,
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().ListDeletedObjectsByBlockNumberRange(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(),
					gomock.Any()).Return(nil, uint64(0), nil).Times(1)
				m.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).Times(1)
				e.baseApp.SetGfSpClient(m)
				return e
			},
		},
		{
			name: "no waiting gc objects",
			task: &gfsptask.GfSpGCObjectTask{
				Task: &gfsptask.GfSpTask{},
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().ListDeletedObjectsByBlockNumberRange(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(),
					gomock.Any()).Return(nil, uint64(0), nil).Times(1)
				m.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).Times(1)
				e.baseApp.SetGfSpClient(m)
				return e
			},
		},
		{
			name: "skips deletion when object still exists on chain",
			task: &gfsptask.GfSpGCObjectTask{Task: &gfsptask.GfSpTask{}},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)}
				client := gfspclient.NewMockGfSpClientAPI(ctrl)
				client.EXPECT().ListDeletedObjectsByBlockNumberRange(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]*metadatatypes.Object{{ObjectInfo: objectInfo}}, uint64(0), nil)
				client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil)
				e.baseApp.SetGfSpClient(client)
				chain := consensus.NewMockConsensus(ctrl)
				chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").Return(objectInfo, nil)
				e.baseApp.SetConsensus(chain)
				return e
			},
		},
		{
			name: "succeed to gc an object",
			task: &gfsptask.GfSpGCObjectTask{
				Task:               &gfsptask.GfSpTask{},
				CurrentBlockNumber: 0,
			},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				waitingGCObjects := []*metadatatypes.Object{
					{
						ObjectInfo: &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
					},
				}
				m.EXPECT().ListDeletedObjectsByBlockNumberRange(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(),
					gomock.Any()).Return(waitingGCObjects, uint64(0), nil).AnyTimes()
				m.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").Return(nil, errors.New("No such object")).Times(1)
				e.baseApp.SetConsensus(m1)

				m2 := piecestore.NewMockPieceOp(ctrl)
				e.baseApp.SetPieceOp(m2)

				m3 := piecestore.NewMockPieceStore(ctrl)
				m3.EXPECT().DeletePiecesByPrefix(gomock.Any(), gomock.Any()).Return(uint64(0), nil).Times(2)
				e.baseApp.SetPieceStore(m3)

				m4 := corespdb.NewMockSPDB(ctrl)
				m4.EXPECT().DeleteObjectIntegrity(gomock.Any(), gomock.Any()).Return(nil).Times(1)
				e.baseApp.SetGfSpDB(m4)
				return e
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			tt.fn().HandleGCObjectTask(context.TODO(), tt.task)
		})
	}
}

func TestExecuteModular_HandleGCZombiePieceTask(t *testing.T) {
	cases := []struct {
		name string
		task coretask.GCZombiePieceTask
		fn   func() *ExecuteModular
	}{
		{
			name: "succeed to gc an zombie piece",
			task: &gfsptask.GfSpGCZombiePieceTask{
				Task: &gfsptask.GfSpTask{},
			},
			fn: func() *ExecuteModular {
				e := setup(t)

				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				waitingIntegrityPieces := []*corespdb.IntegrityMeta{
					{
						ObjectID:          1,
						RedundancyIndex:   1,
						IntegrityChecksum: []byte("mock integrity checksum"),
						PieceChecksumList: [][]byte{{
							35, 13, 131, 88, 220, 142, 136, 144, 180, 197, 141, 238, 182, 41, 18, 238, 47,
							32, 53, 122, 233, 42, 92, 200, 97, 185, 142, 104, 254, 49, 172, 181,
						}},
					},
				}

				objectInfo := &storagetypes.ObjectInfo{
					ObjectStatus: storagetypes.OBJECT_STATUS_SEALED, Id: sdkmath.NewUint(1), BucketName: mockBucketName,
				}

				bucketInfo := &storagetypes.BucketInfo{Id: sdkmath.NewUint(1), BucketStatus: storagetypes.BUCKET_STATUS_CREATED}

				m.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
				m.EXPECT().GetObjectByID(gomock.Any(), gomock.Any()).Return(objectInfo, nil).AnyTimes()
				m.EXPECT().GetBucketInfoByBucketName(gomock.Any(), gomock.Any()).Return(&metadatatypes.Bucket{
					BucketInfo: bucketInfo,
				}, nil).AnyTimes()
				m.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(&virtual_types.GlobalVirtualGroup{
					PrimarySpId:    1,
					SecondarySpIds: []uint32{2, 3, 4, 5, 6, 7},
				}, nil).Times(1)
				e.baseApp.SetGfSpClient(m)

				resourceMock := corercmgr.NewMockResourceManager(ctrl)
				m1 := corercmgr.NewMockResourceScope(ctrl)
				resourceMock.EXPECT().OpenService(gomock.Any()).DoAndReturn(func(svc string) (corercmgr.ResourceScope, error) {
					return m1, nil
				}).Times(1)
				e.baseApp.SetResourceManager(resourceMock)

				consensusMock := consensus.NewMockConsensus(ctrl)
				consensusMock.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{Id: 1}, nil).Times(1)
				consensusMock.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{
					{Id: 1, Endpoint: "endpoint"},
				}, nil).Times(1)
				consensusMock.EXPECT().QueryBucketInfo(gomock.Any(), mockBucketName).Return(bucketInfo, nil).Times(1)
				consensusMock.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), gomock.Any(), gomock.Any()).Return(objectInfo, &virtual_types.GlobalVirtualGroup{
					PrimarySpId:    1,
					SecondarySpIds: []uint32{2, 3, 4, 5, 6, 7},
				}, nil).Times(1)
				consensusMock.EXPECT().QuerySwapInInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(&virtual_types.SwapInInfo{
					SuccessorSpId: 1, TargetSpId: 1,
				}, nil).Times(1)

				e.baseApp.SetConsensus(consensusMock)

				m2 := piecestore.NewMockPieceOp(ctrl)
				m2.EXPECT().ECPieceKey(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()
				e.baseApp.SetPieceOp(m2)

				m3 := piecestore.NewMockPieceStore(ctrl)
				m3.EXPECT().DeletePiece(gomock.Any(), gomock.Any()).Return(nil).Times(2)
				e.baseApp.SetPieceStore(m3)

				m4 := corespdb.NewMockSPDB(ctrl)
				m4.EXPECT().QueryMigrateGVGUnit(gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
				m4.EXPECT().DeleteObjectIntegrity(gomock.Any(), gomock.Any()).Return(nil).Times(1)
				m4.EXPECT().ListIntegrityMetaByObjectIDRange(gomock.Any(), gomock.Any(), gomock.Any()).Return(waitingIntegrityPieces, nil).AnyTimes()
				m4.EXPECT().ListReplicatePieceChecksumByObjectIDRange(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
				e.baseApp.SetGfSpDB(m4)

				e.statisticsOutputInterval = 1
				err := e.Start(t.Context())
				assert.Equal(t, nil, err)

				return e
			},
		},
		{
			name: "succeed to gc an zombie piece from piece hash",
			task: &gfsptask.GfSpGCZombiePieceTask{
				Task: &gfsptask.GfSpTask{},
			},
			fn: func() *ExecuteModular {
				e := setup(t)

				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				waitingGCPieces := []*corespdb.GCPieceMeta{
					{
						ObjectID:        1,
						SegmentIndex:    0,
						RedundancyIndex: 1,
						PieceChecksum:   "mock integrity checksum",
					},
				}

				objectInfo := &storagetypes.ObjectInfo{
					ObjectStatus: storagetypes.OBJECT_STATUS_SEALED, Id: sdkmath.NewUint(1), BucketName: mockBucketName,
				}

				bucketInfo := &storagetypes.BucketInfo{Id: sdkmath.NewUint(1), BucketStatus: storagetypes.BUCKET_STATUS_CREATED}

				m.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
				m.EXPECT().GetObjectByID(gomock.Any(), gomock.Any()).Return(objectInfo, nil).AnyTimes()
				m.EXPECT().GetBucketInfoByBucketName(gomock.Any(), gomock.Any()).Return(&metadatatypes.Bucket{
					BucketInfo: bucketInfo,
				}, nil).AnyTimes()
				m.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(&virtual_types.GlobalVirtualGroup{
					PrimarySpId:    1,
					SecondarySpIds: []uint32{2, 3, 4, 5, 6, 7},
				}, nil).Times(1)
				e.baseApp.SetGfSpClient(m)

				resourceMock := corercmgr.NewMockResourceManager(ctrl)
				m1 := corercmgr.NewMockResourceScope(ctrl)
				resourceMock.EXPECT().OpenService(gomock.Any()).DoAndReturn(func(svc string) (corercmgr.ResourceScope, error) {
					return m1, nil
				}).Times(1)
				e.baseApp.SetResourceManager(resourceMock)

				consensusMock := consensus.NewMockConsensus(ctrl)
				consensusMock.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{Id: 1}, nil).Times(1)
				consensusMock.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{
					{Id: 1, Endpoint: "endpoint"},
				}, nil).Times(1)
				consensusMock.EXPECT().QueryBucketInfo(gomock.Any(), mockBucketName).Return(bucketInfo, nil).Times(1)
				consensusMock.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), gomock.Any(), gomock.Any()).Return(objectInfo, &virtual_types.GlobalVirtualGroup{
					PrimarySpId:    1,
					SecondarySpIds: []uint32{2, 3, 4, 5, 6, 7},
				}, nil).Times(1)
				consensusMock.EXPECT().QuerySwapInInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(&virtual_types.SwapInInfo{
					SuccessorSpId: 1, TargetSpId: 1,
				}, nil).Times(1)
				e.baseApp.SetConsensus(consensusMock)

				m2 := piecestore.NewMockPieceOp(ctrl)
				m2.EXPECT().ECPieceKey(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()
				e.baseApp.SetPieceOp(m2)

				m3 := piecestore.NewMockPieceStore(ctrl)
				m3.EXPECT().DeletePiece(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
				e.baseApp.SetPieceStore(m3)

				m4 := corespdb.NewMockSPDB(ctrl)
				m4.EXPECT().QueryMigrateGVGUnit(gomock.Any()).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
				m4.EXPECT().ListIntegrityMetaByObjectIDRange(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
				m4.EXPECT().ListReplicatePieceChecksumByObjectIDRange(gomock.Any(), gomock.Any()).Return(waitingGCPieces, nil).AnyTimes()
				m4.EXPECT().DeleteReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
				e.baseApp.SetGfSpDB(m4)

				e.statisticsOutputInterval = 1
				err := e.Start(t.Context())
				assert.Equal(t, nil, err)

				return e
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			tt.fn().HandleGCZombiePieceTask(context.TODO(), tt.task)
		})
	}
}

func TestExecuteModular_HandleGCMetaTask(t *testing.T) {
	cases := []struct {
		name string
		task coretask.GCMetaTask
		fn   func() *ExecuteModular
	}{
		{
			name: "succeed to gc an meta task",
			task: &gfsptask.GfSpGCMetaTask{
				Task: &gfsptask.GfSpTask{},
			},
			fn: func() *ExecuteModular {
				e := setup(t)

				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)

				objectInfo := &storagetypes.ObjectInfo{
					ObjectStatus: storagetypes.OBJECT_STATUS_SEALED, Id: sdkmath.NewUint(1), BucketName: mockBucketName,
				}

				bucketInfo := &storagetypes.BucketInfo{Id: sdkmath.NewUint(1), BucketStatus: storagetypes.BUCKET_STATUS_CREATED}

				m.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
				m.EXPECT().GetObjectByID(gomock.Any(), gomock.Any()).Return(objectInfo, nil).AnyTimes()
				m.EXPECT().GetBucketInfoByBucketName(gomock.Any(), gomock.Any()).Return(&metadatatypes.Bucket{
					BucketInfo: bucketInfo,
				}, nil).AnyTimes()
				e.baseApp.SetGfSpClient(m)

				resourceMock := corercmgr.NewMockResourceManager(ctrl)
				m1 := corercmgr.NewMockResourceScope(ctrl)
				resourceMock.EXPECT().OpenService(gomock.Any()).DoAndReturn(func(svc string) (corercmgr.ResourceScope, error) {
					return m1, nil
				}).Times(1)
				e.baseApp.SetResourceManager(resourceMock)

				consensusMock := consensus.NewMockConsensus(ctrl)
				consensusMock.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{
					{Id: 1, Endpoint: "endpoint"},
				}, nil).Times(1)
				e.baseApp.SetConsensus(consensusMock)

				m2 := piecestore.NewMockPieceOp(ctrl)
				m2.EXPECT().ECPieceKey(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("test").AnyTimes()
				e.baseApp.SetPieceOp(m2)

				m4 := corespdb.NewMockSPDB(ctrl)
				m4.EXPECT().DeleteExpiredReadRecord(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
				m4.EXPECT().DeleteExpiredBucketTraffic(gomock.Any()).Return(nil).AnyTimes()
				e.baseApp.SetGfSpDB(m4)

				e.statisticsOutputInterval = 1
				err := e.Start(t.Context())
				assert.Equal(t, nil, err)

				return e
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			tt.fn().HandleGCMetaTask(context.TODO(), tt.task)
		})
	}
}

func TestExecuteModular_HandleRecoverPieceTaskFailure1(t *testing.T) {
	t.Log("Failure case description: ErrDanglingPointer")
	e := setup(t)
	task := &gfsptask.GfSpRecoverPieceTask{
		Task:          &gfsptask.GfSpTask{},
		StorageParams: &storagetypes.Params{},
	}
	e.HandleRecoverPieceTask(context.TODO(), task)
}

func TestExecuteModular_HandleRecoverPieceTaskFailure2(t *testing.T) {
	t.Log("Failure case description: ErrRecoveryRedundancyType")
	e := setup(t)
	task := &gfsptask.GfSpRecoverPieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:             sdkmath.NewUint(1),
			RedundancyType: storagetypes.REDUNDANCY_REPLICA_TYPE,
		},
		StorageParams: &storagetypes.Params{},
	}
	e.HandleRecoverPieceTask(context.TODO(), task)
}

func TestExecuteModular_HandleRecoverPieceTaskFailure3(t *testing.T) {
	t.Log("Failure case description: ErrRecoveryPieceIndex")
	e := setup(t)
	task := &gfsptask.GfSpRecoverPieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:             sdkmath.NewUint(1),
			RedundancyType: storagetypes.REDUNDANCY_EC_TYPE,
		},
		StorageParams: &storagetypes.Params{},
		EcIdx:         -2,
	}
	e.HandleRecoverPieceTask(context.TODO(), task)
}

func TestExecuteModular_recoverByPrimarySPSuccess(t *testing.T) {
	e := setup(t)

	ctrl := gomock.NewController(t)
	m := gfspclient.NewMockGfSpClientAPI(ctrl)
	m.EXPECT().GetBucketMeta(gomock.Any(), gomock.Any(), true).Return(&metadatatypes.VGFInfoBucket{
		BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
	}, nil, nil).Times(1)
	m.EXPECT().SignRecoveryTask(gomock.Any(), gomock.Any()).Return([]byte("mockSig"), nil).Times(1)
	m.EXPECT().GetPieceFromECChunks(gomock.Any(), gomock.Any(), gomock.Any()).Return(io.NopCloser(
		strings.NewReader("body")), nil).Times(1)
	e.baseApp.SetGfSpClient(m)

	m1 := consensus.NewMockConsensus(ctrl)
	m1.EXPECT().QueryVirtualGroupFamily(gomock.Any(), gomock.Any()).Return(&virtual_types.GlobalVirtualGroupFamily{
		PrimarySpId: 1,
	}, nil).Times(1)
	m1.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{
		{Id: 1, Endpoint: "endpoint"},
	}, nil).Times(1)
	e.baseApp.SetConsensus(m1)

	m2 := corespdb.NewMockSPDB(ctrl)
	m2.EXPECT().GetSealedIntegrity(gomock.Any(), gomock.Any()).Return(&corespdb.IntegrityMeta{
		PieceChecksumList: [][]byte{{
			35, 13, 131, 88, 220, 142, 136, 144, 180, 197, 141, 238, 182, 41, 18, 238, 47,
			32, 53, 122, 233, 42, 92, 200, 97, 185, 142, 104, 254, 49, 172, 181,
		}},
	}, nil).Times(1)
	e.baseApp.SetGfSpDB(m2)

	m3 := piecestore.NewMockPieceOp(ctrl)
	m3.EXPECT().ECPieceKey(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("test").Times(1)
	m3.EXPECT().ECPieceSize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(int64(len("body"))).Times(1)
	e.baseApp.SetPieceOp(m3)

	m4 := piecestore.NewMockPieceStore(ctrl)
	m4.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
	e.baseApp.SetPieceStore(m4)

	task := &gfsptask.GfSpRecoverPieceTask{
		Task:          &gfsptask.GfSpTask{},
		ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{},
	}
	err := e.recoverByPrimarySP(context.TODO(), task)
	assert.Nil(t, err)
}

// successorRecoverByPrimarySPFixture wires the mocks shared by the successor
// recovery tests: piece download succeeds and the successor branch reaches
// completeRecoveredObject with the accumulated checksums returned by the SPDB mock.
func successorRecoverByPrimarySPFixture(e *ExecuteModular, ctrl *gomock.Controller,
	segmentCount uint32, accumulated [][]byte) (*corespdb.MockSPDB, *consensus.MockConsensus) {
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	client.EXPECT().GetBucketMeta(gomock.Any(), gomock.Any(), true).Return(&metadatatypes.VGFInfoBucket{
		BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
	}, nil, nil).Times(1)
	client.EXPECT().SignRecoveryTask(gomock.Any(), gomock.Any()).Return([]byte("mockSig"), nil).Times(1)
	client.EXPECT().GetPieceFromECChunks(gomock.Any(), "endpoint", gomock.Any()).Return(
		io.NopCloser(strings.NewReader("body")), nil).Times(1)
	e.baseApp.SetGfSpClient(client)

	con := consensus.NewMockConsensus(ctrl)
	con.EXPECT().QueryVirtualGroupFamily(gomock.Any(), gomock.Any()).Return(&virtual_types.GlobalVirtualGroupFamily{PrimarySpId: 1}, nil).Times(1)
	con.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{{Id: 1, Endpoint: "endpoint"}}, nil).Times(1)
	e.baseApp.SetConsensus(con)

	pieceOp := piecestore.NewMockPieceOp(ctrl)
	pieceOp.EXPECT().ECPieceKey(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("test").Times(1)
	pieceOp.EXPECT().SegmentPieceCount(gomock.Any(), gomock.Any()).Return(segmentCount).Times(1)
	pieceOp.EXPECT().ECPieceSize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(int64(len("body"))).Times(1)
	e.baseApp.SetPieceOp(pieceOp)

	pieceStore := piecestore.NewMockPieceStore(ctrl)
	pieceStore.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
	e.baseApp.SetPieceStore(pieceStore)

	db := corespdb.NewMockSPDB(ctrl)
	db.EXPECT().GetSealedIntegrity(gomock.Any(), int32(0)).Return(nil, gorm.ErrRecordNotFound).Times(1)
	db.EXPECT().DeleteReplicatePieceChecksum(uint64(1), gomock.Any(), int32(0)).Return(nil).Times(1)
	db.EXPECT().SetReplicatePieceChecksum(uint64(1), gomock.Any(), int32(0), gomock.Any(), gomock.Any()).Return(nil).Times(1)
	db.EXPECT().GetAllReplicatePieceChecksumOptimized(uint64(1), int32(0), gomock.Any(), segmentCount).Return(accumulated, nil).MinTimes(1)
	e.baseApp.SetGfSpDB(db)

	return db, con
}

func successorRecoveryTask() *gfsptask.GfSpRecoverPieceTask {
	task := &gfsptask.GfSpRecoverPieceTask{
		Task:          &gfsptask.GfSpTask{},
		ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{},
	}
	task.SetBySuccessorSP(true)
	return task
}

func TestExecuteModular_recoverByPrimarySPSuccessorWithoutARecord(t *testing.T) {
	t.Log("a successor has no integrity record before the object is complete, so its piece is stored without a comparison")
	e := setup(t)
	ctrl := gomock.NewController(t)

	// two segments expected, one accumulated: recovery proceeds without assembly
	successorRecoverByPrimarySPFixture(e, ctrl, 2, [][]byte{hash.GenerateChecksum([]byte("body"))})

	err := e.recoverByPrimarySP(context.TODO(), successorRecoveryTask())
	assert.Nil(t, err)
}

func TestExecuteModular_checkRecoveredPieceOfSuccessor(t *testing.T) {
	piece, other := []byte("piece"), []byte("other")
	record := &corespdb.IntegrityMeta{PieceChecksumList: [][]byte{hash.GenerateChecksum(piece)}}
	onChain := hash.GenerateIntegrityHash(record.PieceChecksumList)
	cases := []struct {
		name      string
		record    *corespdb.IntegrityMeta
		recordErr error
		recovered []byte
		wantErr   error
	}{
		{name: "no record that matches the chain", recordErr: gorm.ErrRecordNotFound, recovered: other},
		{name: "same data as the record", record: record, recovered: piece},
		{name: "other data than the record", record: record, recovered: other, wantErr: ErrRecoveryPieceChecksum},
		{name: "record can't be read", recordErr: mockErr, recovered: piece,
			wantErr: ErrGfSpDBWithDetail("failed to get object integrity in db when recovery, error: " + mockErr.Error())},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			e := setup(t)
			db := corespdb.NewMockSPDB(gomock.NewController(t))
			task := successorRecoveryTask()
			task.ObjectInfo.Checksums = [][]byte{[]byte("primary"), onChain}
			db.EXPECT().GetSealedIntegrity(task.ObjectInfo, int32(0)).Return(tt.record, tt.recordErr).MinTimes(1)
			e.baseApp.SetGfSpDB(db)
			assert.Equal(t, tt.wantErr, e.checkRecoveredPiece(context.TODO(), task, tt.recovered))
		})
	}
}

func TestExecuteModular_recoverByPrimarySPKeepsAVerifiedPiece(t *testing.T) {
	e := setup(t)
	ctrl := gomock.NewController(t)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	client.EXPECT().GetBucketMeta(gomock.Any(), gomock.Any(), true).Return(&metadatatypes.VGFInfoBucket{
		BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
	}, nil, nil)
	client.EXPECT().SignRecoveryTask(gomock.Any(), gomock.Any()).Return([]byte("mockSig"), nil)
	client.EXPECT().GetPieceFromECChunks(gomock.Any(), "endpoint", gomock.Any()).Return(io.NopCloser(strings.NewReader("other")), nil)
	e.baseApp.SetGfSpClient(client)
	pieceOp := piecestore.NewMockPieceOp(ctrl)
	pieceOp.EXPECT().ECPieceSize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(int64(len("other")))
	pieceOp.EXPECT().ECPieceKey(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("test")
	e.baseApp.SetPieceOp(pieceOp)
	con := consensus.NewMockConsensus(ctrl)
	con.EXPECT().QueryVirtualGroupFamily(gomock.Any(), gomock.Any()).Return(&virtual_types.GlobalVirtualGroupFamily{PrimarySpId: 1}, nil)
	con.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{{Id: 1, Endpoint: "endpoint"}}, nil)
	e.baseApp.SetConsensus(con)
	checksums := [][]byte{hash.GenerateChecksum([]byte("body"))}
	db := corespdb.NewMockSPDB(ctrl)
	task := successorRecoveryTask()
	task.ObjectInfo.Checksums = [][]byte{[]byte("primary"), hash.GenerateIntegrityHash(checksums)}
	db.EXPECT().GetSealedIntegrity(task.ObjectInfo, int32(0)).Return(&corespdb.IntegrityMeta{PieceChecksumList: checksums}, nil).Times(2)
	e.baseApp.SetGfSpDB(db)
	// the store expects no call
	e.baseApp.SetPieceStore(piecestore.NewMockPieceStore(ctrl))

	assert.Equal(t, ErrRecoveryPieceChecksum, e.recoverByPrimarySP(context.TODO(), task))
}

// successorStore is what a successor SP has of an object with two pieces.
type successorStore struct {
	sync.Mutex
	good, pieces, rows [2]string
	record             *corespdb.IntegrityMeta

	putErr             error // after the piece is stored
	saveErr, deleteErr error // for the checksum of a piece
}

func (s *successorStore) isComplete() bool {
	s.Lock()
	defer s.Unlock()
	return s.record != nil
}

// newSuccessorStore connects the executor with a database and a piece store that keep their state. before runs before
// each step that the executor takes after the check of a piece.
func newSuccessorStore(t *testing.T, e *ExecuteModular, before func(step string)) *successorStore {
	s := &successorStore{good: [2]string{"good-0", "good-1"}}
	ctrl := gomock.NewController(t)
	db, store, chain := corespdb.NewMockSPDB(ctrl), piecestore.NewMockPieceStore(ctrl), consensus.NewMockConsensus(ctrl)
	e.baseApp.SetGfSpDB(db)
	e.baseApp.SetPieceStore(store)
	e.baseApp.SetConsensus(chain)
	e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})

	checksum := func(data string) []byte { return hash.GenerateChecksum([]byte(data)) }
	chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").DoAndReturn(func(context.Context, string) (*storagetypes.ObjectInfo, error) {
		before("ask the chain")
		return &storagetypes.ObjectInfo{Checksums: [][]byte{
			[]byte("primary"), hash.GenerateIntegrityHash([][]byte{checksum(s.good[0]), checksum(s.good[1])}),
		}}, nil
	}).AnyTimes()
	store.EXPECT().PutPiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, key string, data []byte) error {
		var segment int
		_, err := fmt.Sscanf(key, "e1_s%d_p0", &segment)
		assert.NoError(t, err)
		before("write " + string(data))
		s.Lock()
		defer s.Unlock()
		s.pieces[segment] = string(data)
		return s.putErr
	}).AnyTimes()
	db.EXPECT().GetSealedIntegrity(gomock.Any(), int32(0)).DoAndReturn(func(*storagetypes.ObjectInfo, int32) (*corespdb.IntegrityMeta, error) {
		s.Lock()
		defer s.Unlock()
		if s.record == nil {
			return nil, gorm.ErrRecordNotFound
		}
		return s.record, nil
	}).AnyTimes()
	db.EXPECT().SetReplicatePieceChecksum(uint64(1), gomock.Any(), int32(0), gomock.Any(), int64(0)).
		DoAndReturn(func(_ uint64, segment uint32, _ int32, checksum []byte, _ int64) error {
			before("save the checksum")
			s.Lock()
			defer s.Unlock()
			if s.saveErr == nil {
				s.rows[segment] = string(checksum)
			}
			return s.saveErr
		}).AnyTimes()
	db.EXPECT().DeleteReplicatePieceChecksum(uint64(1), gomock.Any(), int32(0)).DoAndReturn(func(_ uint64, segment uint32, _ int32) error {
		before("delete the checksum")
		s.Lock()
		defer s.Unlock()
		if s.deleteErr == nil {
			s.rows[segment] = ""
		}
		return s.deleteErr
	}).AnyTimes()
	db.EXPECT().GetAllReplicatePieceChecksumOptimized(uint64(1), int32(0), int64(0), uint32(2)).
		DoAndReturn(func(uint64, int32, int64, uint32) (checksums [][]byte, _ error) {
			s.Lock()
			defer s.Unlock()
			for _, row := range s.rows {
				if row != "" {
					checksums = append(checksums, []byte(row))
				}
			}
			return checksums, nil
		}).AnyTimes()
	db.EXPECT().DeleteAllReplicatePieceChecksum(uint64(1), int32(0), uint32(2)).DoAndReturn(func(uint64, int32, uint32) error {
		s.Lock()
		defer s.Unlock()
		s.rows = [2]string{}
		return nil
	}).AnyTimes()
	db.EXPECT().SetSealedIntegrity(gomock.Any()).DoAndReturn(func(meta *corespdb.IntegrityMeta) error {
		before("complete")
		s.Lock()
		defer s.Unlock()
		assert.Equal(t, s.good, s.pieces, "the object is complete with other pieces")
		s.record = meta
		return nil
	}).AnyTimes()
	return s
}

func recoverPiece(e *ExecuteModular, segment int, data string) error {
	task := successorRecoveryTask()
	task.SegmentIdx = uint32(segment)
	task.ObjectInfo.PayloadSize = 2
	task.StorageParams.VersionedParams.MaxSegmentSize = 1
	return e.storeRecoveredPiece(context.TODO(), task, e.baseApp.PieceOp().ECPieceKey(1, uint32(segment), 0, 0), []byte(data))
}

// recoverAll recovers the pieces again. The first round can end with other pieces of earlier runs.
func (s *successorStore) recoverAll(e *ExecuteModular) {
	for range 2 {
		for i, data := range s.good {
			_ = recoverPiece(e, i, data)
		}
	}
}

func TestExecuteModular_storeRecoveredPieceLateRun(t *testing.T) {
	e := setup(t)
	writing, goOn := make(chan struct{}), make(chan struct{})
	s := newSuccessorStore(t, e, func(step string) {
		if step == "write late" {
			close(writing)
			<-goOn
		}
	})

	// an earlier run has stored the first piece
	s.pieces[0], s.rows[0] = s.good[0], string(hash.GenerateChecksum([]byte(s.good[0])))

	var wg sync.WaitGroup
	wg.Go(func() { _ = recoverPiece(e, 0, "late") }) // an error if it is the last one, its pieces don't match the chain
	<-writing
	for i, data := range s.good {
		// the object can't be complete as long as the late piece is being written
		wg.Go(func() { _ = recoverPiece(e, i, data) })
	}
	time.Sleep(50 * time.Millisecond)
	assert.False(t, s.isComplete(), "the object is complete while a piece is being written")
	close(goOn)
	wg.Wait()

	s.recoverAll(e)
	assert.True(t, s.isComplete())
	assert.Equal(t, ErrRecoveryPieceChecksum, recoverPiece(e, 0, "other"))
	assert.Equal(t, s.good, s.pieces)
}

// An object is not completed between the check of a piece and its write.
func TestExecuteModular_storeRecoveredPieceAfterItsCheck(t *testing.T) {
	testPieceAfterItsCheck(t, func(e *ExecuteModular, _ *successorStore) {
		_ = recoverPiece(e, 0, "other") // an error if it is the last one, its pieces don't match the chain
	})
}

// testPieceAfterItsCheck lets writeOther replace the first piece, while another run recovers the second one.
func testPieceAfterItsCheck(t *testing.T, writeOther func(e *ExecuteModular, s *successorStore)) {
	e := setup(t)
	checked, goOn := make(chan struct{}), make(chan struct{})
	var reached atomic.Bool
	s := newSuccessorStore(t, e, func(step string) {
		if step == "delete the checksum" && reached.CompareAndSwap(false, true) {
			close(checked)
			<-goOn
		}
	})
	s.pieces = s.good
	for i, data := range s.good {
		s.rows[i] = string(hash.GenerateChecksum([]byte(data)))
	}

	var wg sync.WaitGroup
	wg.Go(func() { writeOther(e, s) })
	<-checked
	wg.Go(func() { _ = recoverPiece(e, 1, s.good[1]) })
	time.Sleep(50 * time.Millisecond)
	assert.False(t, s.isComplete(), "the object is complete while a piece is about to be written")
	close(goOn)
	wg.Wait()

	s.recoverAll(e)
	assert.True(t, s.isComplete())
	assert.Equal(t, s.good, s.pieces)
}

func TestExecuteModular_storeRecoveredPieceOfAnotherSlot(t *testing.T) {
	testPiecesOfAnotherSlot(t, func(e *ExecuteModular) error {
		task := successorRecoveryTask()
		task.EcIdx = 1
		return e.storeRecoveredPiece(t.Context(), task, "key", []byte("piece"))
	})
}

// testPiecesOfAnotherSlot lets run begin with the pieces of slot 1 while another run has the lock for slot 0.
func testPiecesOfAnotherSlot(t *testing.T, run func(e *ExecuteModular) error) {
	e := setup(t)
	e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	db := corespdb.NewMockSPDB(gomock.NewController(t))
	e.baseApp.SetGfSpDB(db)
	db.EXPECT().GetSealedIntegrity(gomock.Any(), int32(1)).Return(nil, mockErr).AnyTimes()

	first := copiedObject{objectID: 1, redundancyIdx: 0}
	defer e.migratedObjects.Lock(first)()
	defer e.copiedPieces.Lock(copiedPiece{copiedObject: first})()
	defer e.copiedObjects.Lock(first)()
	done := make(chan error, 1)
	go func() { done <- run(e) }()
	select {
	case err := <-done:
		assert.ErrorContains(t, err, mockErr.Error())
	case <-time.After(5 * time.Second):
		t.Error("the piece waits for another slot of the object")
	}
}

func TestExecuteModular_storeRecoveredPieceWithoutItsChecksum(t *testing.T) {
	testPieceWithoutItsChecksum(t, func(_ *testing.T, e *ExecuteModular, _ *successorStore) error {
		return recoverPiece(e, 0, "other")
	})
}

// testPieceWithoutItsChecksum lets writeOther replace the first piece by "other" and fail before its checksum is saved.
func testPieceWithoutItsChecksum(t *testing.T, writeOther func(t *testing.T, e *ExecuteModular, s *successorStore) error) {
	for name, fail := range map[string]func(s *successorStore, err error){
		"the store reports an error": func(s *successorStore, err error) { s.putErr = err },
		"the checksum is not saved":  func(s *successorStore, err error) { s.saveErr = err },
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			s := newSuccessorStore(t, e, func(string) {})
			assert.NoError(t, recoverPiece(e, 0, s.good[0]))
			fail(s, mockErr)
			assert.ErrorContains(t, writeOther(t, e, s), mockErr.Error())
			assert.Equal(t, "other", s.pieces[0])
			fail(s, nil)
			assert.NoError(t, recoverPiece(e, 1, s.good[1]))
			assert.False(t, s.isComplete(), "the checksum of the first piece is not the one of the stored piece")
			s.recoverAll(e)
			assert.True(t, s.isComplete())
			assert.Equal(t, s.good, s.pieces)
		})
	}
}

func TestExecuteModular_storeRecoveredPieceKeepsThePieceWithItsChecksum(t *testing.T) {
	e := setup(t)
	s := newSuccessorStore(t, e, func(string) {})
	assert.NoError(t, recoverPiece(e, 0, s.good[0]))
	s.deleteErr = mockErr
	assert.ErrorContains(t, recoverPiece(e, 0, "other"), mockErr.Error())
	s.deleteErr = nil
	assert.NoError(t, recoverPiece(e, 1, s.good[1]))
	assert.True(t, s.isComplete())
}

// Pieces of an object can be written while another run waits for the chain.
func TestExecuteModular_storeRecoveredPieceWhileTheChainIsAsked(t *testing.T) {
	e := setup(t)
	var asked atomic.Bool
	s := newSuccessorStore(t, e, func(step string) {
		if step != "ask the chain" || !asked.CompareAndSwap(false, true) {
			return
		}
		done := make(chan error, 1)
		go func() { done <- recoverPiece(e, 0, "good-0") }()
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("the piece waits for the chain")
		}
	})
	for i, data := range s.good {
		assert.NoError(t, recoverPiece(e, i, data))
	}
	assert.True(t, s.isComplete())
}

func TestExecuteModular_storeRecoveredPieceStoreHangs(t *testing.T) {
	for name, successor := range map[string]bool{"successor": true, "own piece": false} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := setup(t)
				ctrl := gomock.NewController(t)
				db, store := corespdb.NewMockSPDB(ctrl), piecestore.NewMockPieceStore(ctrl)
				e.baseApp.SetGfSpDB(db)
				e.baseApp.SetPieceStore(store)
				db.EXPECT().GetSealedIntegrity(gomock.Any(), int32(0)).
					Return(&corespdb.IntegrityMeta{PieceChecksumList: [][]byte{hash.GenerateChecksum([]byte("piece"))}}, nil).AnyTimes()
				if successor {
					db.EXPECT().DeleteReplicatePieceChecksum(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
				}
				store.EXPECT().PutPiece(gomock.Any(), "key", []byte("piece")).DoAndReturn(func(ctx context.Context, _ string, _ []byte) error {
					<-ctx.Done()
					return ctx.Err()
				})
				task := successorRecoveryTask()
				task.SetBySuccessorSP(successor)
				start := time.Now()
				assert.ErrorIs(t, e.storeRecoveredPiece(context.Background(), task, "key", []byte("piece")), context.DeadlineExceeded)
				assert.Equal(t, putPieceTimeout, time.Since(start))
			})
		})
	}
}

func TestExecuteModular_storeRecoveredPieceWhileTheObjectIsCompleted(t *testing.T) {
	testPieceWhileTheObjectIsCompleted(t, func(e *ExecuteModular, s *successorStore) {
		for i, data := range s.good {
			assert.NoError(t, recoverPiece(e, i, data))
		}
	})
}

// testPieceWhileTheObjectIsCompleted lets complete write the pieces, while another run brings another first piece.
func testPieceWhileTheObjectIsCompleted(t *testing.T, complete func(e *ExecuteModular, s *successorStore)) {
	e := setup(t)
	var wg sync.WaitGroup
	s := newSuccessorStore(t, e, func(step string) {
		if step == "complete" {
			wg.Go(func() { assert.Equal(t, ErrRecoveryPieceChecksum, recoverPiece(e, 0, "other")) })
			time.Sleep(50 * time.Millisecond)
		}
	})
	complete(e, s)
	wg.Wait()
	assert.True(t, s.isComplete())
	assert.Equal(t, s.good, s.pieces)
}

func TestExecuteModular_storeRecoveredPieceRunsTogether(t *testing.T) {
	for range 30 {
		e := setup(t)
		s := newSuccessorStore(t, e, func(string) { time.Sleep(time.Duration(rand.Intn(2000)) * time.Microsecond) })
		var wg sync.WaitGroup
		for run := range 12 {
			data := s.good[run%2]
			if run%3 == 0 {
				data = "other"
			}
			wg.Go(func() { _ = recoverPiece(e, run%2, data) })
		}
		wg.Wait()
		if s.isComplete() {
			require.Equal(t, s.good, s.pieces)
		}
		s.recoverAll(e)
		require.True(t, s.isComplete())
		require.Equal(t, s.good, s.pieces)
	}
}

func TestExecuteModular_recoverByPrimarySPSuccessorCompletesAgainstSealedChecksums(t *testing.T) {
	t.Log("a completed successor piece set must be validated against the sealed checksums before the integrity record is written")
	e := setup(t)
	ctrl := gomock.NewController(t)

	pieceChecksum := hash.GenerateChecksum([]byte("body"))
	db, con := successorRecoverByPrimarySPFixture(e, ctrl, 1, [][]byte{pieceChecksum})
	con.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").Return(&storagetypes.ObjectInfo{
		Id:        sdkmath.NewUint(1),
		Checksums: [][]byte{[]byte("primary-root"), hash.GenerateIntegrityHash([][]byte{pieceChecksum})},
	}, nil).Times(1)
	db.EXPECT().SetSealedIntegrity(&corespdb.IntegrityMeta{
		ObjectID: 1, IntegrityChecksum: hash.GenerateIntegrityHash([][]byte{pieceChecksum}), PieceChecksumList: [][]byte{pieceChecksum}, Version: 3,
	}).Return(nil).Times(1)
	db.EXPECT().DeleteAllReplicatePieceChecksum(uint64(1), int32(0), uint32(1)).Return(nil).Times(1)

	task := successorRecoveryTask()
	task.ObjectInfo.Version = 3
	err := e.recoverByPrimarySP(context.TODO(), task)
	assert.Nil(t, err)
}

func TestExecuteModular_recoverByPrimarySPSuccessorRejectsMismatchedSealedChecksums(t *testing.T) {
	t.Log("a completed successor piece set that does not match the sealed checksums must not become servable")
	e := setup(t)
	ctrl := gomock.NewController(t)

	db, con := successorRecoverByPrimarySPFixture(e, ctrl, 1, [][]byte{hash.GenerateChecksum([]byte("body"))})
	con.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").Return(&storagetypes.ObjectInfo{
		Id:        sdkmath.NewUint(1),
		Checksums: [][]byte{[]byte("primary-root"), []byte("checksum-sealed-on-chain")},
	}, nil).Times(1)
	// the accumulated checksums are dropped so the whole piece set is re-recovered
	db.EXPECT().DeleteAllReplicatePieceChecksum(uint64(1), int32(0), uint32(1)).Return(nil).Times(1)

	err := e.recoverByPrimarySP(context.TODO(), successorRecoveryTask())
	assert.ErrorIs(t, err, ErrRecoveryChainChecksum)
}

func TestExecuteModular_recoverBySecondarySPFailure1(t *testing.T) {
	e := setup(t)

	ctrl := gomock.NewController(t)
	m := gfspclient.NewMockGfSpClientAPI(ctrl)
	m.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), true).Return(nil, mockErr).Times(1)
	e.baseApp.SetGfSpClient(m)

	task := &gfsptask.GfSpRecoverPieceTask{
		Task:          &gfsptask.GfSpTask{},
		ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{},
	}
	err := e.recoverBySecondarySP(context.TODO(), task, true)
	assert.Equal(t, mockErr, err)
}

func TestExecuteModular_recoverBySecondarySPFailure2(t *testing.T) {
	e := setup(t)

	ctrl := gomock.NewController(t)
	m := gfspclient.NewMockGfSpClientAPI(ctrl)
	m.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), true).Return(
		&metadatatypes.Bucket{BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)}}, nil).Times(1)
	m.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(
		&virtual_types.GlobalVirtualGroup{SecondarySpIds: []uint32{1}}, nil).Times(1)
	e.baseApp.SetGfSpClient(m)

	m1 := consensus.NewMockConsensus(ctrl)
	m1.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{{Id: 1, Endpoint: "endpoint"}}, nil).Times(1)
	e.baseApp.SetConsensus(m1)

	task := &gfsptask.GfSpRecoverPieceTask{
		Task:          &gfsptask.GfSpTask{},
		ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{},
	}
	err := e.recoverBySecondarySP(context.TODO(), task, true)
	assert.Equal(t, ErrRecoveryPieceNotEnough, err)
}

func TestExecuteModular_recoverBySecondarySPCancelsAndJoinsWorkersBeforePersisting(t *testing.T) {
	e := setup(t)
	ctrl := gomock.NewController(t)
	secondStarted := make(chan struct{})
	cancellationObserved := make(chan struct{})
	releaseSecond := make(chan struct{})
	persisted := make(chan struct{}, 1)
	result := make(chan error, 1)
	pieceData := []byte("abc")

	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	client.EXPECT().GetBucketByBucketName(gomock.Any(), mockBucketName, true).Return(
		&metadatatypes.Bucket{BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)}}, nil).Times(1)
	client.EXPECT().GetGlobalVirtualGroup(gomock.Any(), uint64(1), uint32(1)).Return(
		&virtual_types.GlobalVirtualGroup{SecondarySpIds: []uint32{1, 2}}, nil).Times(1)
	client.EXPECT().SignRecoveryTask(gomock.Any(), gomock.Any()).Return([]byte("signature"), nil).Times(1)
	client.EXPECT().GetPieceFromECChunks(gomock.Any(), "secondary-1", gomock.Any()).DoAndReturn(
		func(context.Context, string, coretask.RecoveryPieceTask) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(string(pieceData))), nil
		}).Times(1)
	client.EXPECT().GetPieceFromECChunks(gomock.Any(), "secondary-2", gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ string, _ coretask.RecoveryPieceTask) (io.ReadCloser, error) {
			close(secondStarted)
			select {
			case <-ctx.Done():
				close(cancellationObserved)
				<-releaseSecond
				return nil, ctx.Err()
			case <-releaseSecond:
				return nil, context.Canceled
			}
		}).Times(1)
	e.baseApp.SetGfSpClient(client)

	con := consensus.NewMockConsensus(ctrl)
	con.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{
		{Id: 1, Endpoint: "secondary-1"},
		{Id: 2, Endpoint: "secondary-2"},
	}, nil).Times(1)
	e.baseApp.SetConsensus(con)

	db := corespdb.NewMockSPDB(ctrl)
	db.EXPECT().GetSealedIntegrity(gomock.Any(), int32(0)).Return(&corespdb.IntegrityMeta{
		PieceChecksumList: [][]byte{hash.GenerateChecksum(pieceData)},
	}, nil).Times(1)
	e.baseApp.SetGfSpDB(db)

	pieceOp := piecestore.NewMockPieceOp(ctrl)
	pieceOp.EXPECT().SegmentPieceSize(uint64(3), uint32(0), uint64(3)).Return(int64(3)).Times(1)
	pieceOp.EXPECT().ECPieceSize(uint64(3), uint32(0), uint64(3), uint32(1)).Return(int64(3)).Times(1)
	pieceOp.EXPECT().SegmentPieceKey(uint64(1), uint32(0), int64(1)).Return("recovered-piece").Times(1)
	e.baseApp.SetPieceOp(pieceOp)

	pieceStore := piecestore.NewMockPieceStore(ctrl)
	pieceStore.EXPECT().PutPiece(gomock.Any(), "recovered-piece", pieceData).DoAndReturn(
		func(context.Context, string, []byte) error {
			persisted <- struct{}{}
			return nil
		}).Times(1)
	e.baseApp.SetPieceStore(pieceStore)

	task := &gfsptask.GfSpRecoverPieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:                  sdkmath.NewUint(1),
			BucketName:          mockBucketName,
			LocalVirtualGroupId: 1,
			PayloadSize:         uint64(len(pieceData)),
			Version:             1,
		},
		StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{
			MaxSegmentSize:          uint64(len(pieceData)),
			RedundantDataChunkNum:   1,
			RedundantParityChunkNum: 1,
		}},
	}

	go func() { result <- e.recoverBySecondarySP(context.Background(), task, false) }()

	select {
	case <-secondStarted:
	case <-time.After(time.Second):
		close(releaseSecond)
		t.Fatal("second recovery worker did not start")
	}

	select {
	case <-cancellationObserved:
	case <-time.After(time.Second):
		close(releaseSecond)
		<-result
		t.Fatal("remaining recovery worker did not receive cancellation")
	}

	select {
	case <-persisted:
		close(releaseSecond)
		t.Fatal("recovery persisted data before the canceled worker completed")
	default:
	}

	close(releaseSecond)
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("recovery did not finish after the canceled worker completed")
	}
	select {
	case <-persisted:
	default:
		t.Fatal("recovery did not persist the decoded data")
	}
}

func TestExecuteModular_getECPieceBySegment(t *testing.T) {
	cases := []struct {
		name          string
		redundancyIdx int32
		objectInfo    *storagetypes.ObjectInfo
		params        *storagetypes.Params
		fn            func() *ExecuteModular
		wantedIsErr   bool
		wantedErrStr  string
	}{
		{
			name:          "invalid redundancyIdx",
			redundancyIdx: -1,
			objectInfo:    &storagetypes.ObjectInfo{},
			params:        &storagetypes.Params{},
			fn:            func() *ExecuteModular { return setup(t) },
			wantedIsErr:   true,
			wantedErrStr:  "invalid redundancyIdx",
		},
		{
			name:          "no error",
			redundancyIdx: 1,
			objectInfo:    &storagetypes.ObjectInfo{},
			params:        &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{RedundantDataChunkNum: 4}},
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := piecestore.NewMockPieceOp(ctrl)
				m.EXPECT().ECPieceSize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(int64(1)).Times(1)
				e.baseApp.SetPieceOp(m)
				return e
			},
			wantedIsErr: false,
		},
		{
			name:          "no error",
			redundancyIdx: 4,
			objectInfo:    &storagetypes.ObjectInfo{},
			params: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{
				RedundantDataChunkNum:   4,
				RedundantParityChunkNum: 2,
			}},
			fn:          func() *ExecuteModular { return setup(t) },
			wantedIsErr: false,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			result, err := tt.fn().getECPieceBySegment(context.TODO(), tt.redundancyIdx, tt.objectInfo, tt.params,
				[]byte("test"), 1)
			if tt.wantedIsErr {
				assert.Contains(t, err.Error(), tt.wantedErrStr)
				assert.Nil(t, result)
			} else {
				assert.Nil(t, err)
				assert.NotNil(t, result)
			}
		})
	}
}

func TestExecuteModular_getECPieceBySegment_DataShardBounds(t *testing.T) {
	for _, tc := range []struct {
		name          string
		redundancyIdx int32
		want          []byte
	}{
		{name: "interior data shard", redundancyIdx: 1, want: []byte("23")},
		{name: "final data shard", redundancyIdx: 3, want: []byte("67")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t)
			ctrl := gomock.NewController(t)
			pieceOp := piecestore.NewMockPieceOp(ctrl)
			pieceOp.EXPECT().ECPieceSize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(int64(2)).Times(1)
			e.baseApp.SetPieceOp(pieceOp)

			piece, err := e.getECPieceBySegment(context.TODO(), tc.redundancyIdx, &storagetypes.ObjectInfo{},
				&storagetypes.Params{VersionedParams: storagetypes.VersionedParams{RedundantDataChunkNum: 4}}, []byte("01234567"), 0)

			assert.NoError(t, err)
			assert.Equal(t, tc.want, piece)
		})
	}
}

func TestExecuteModular_checkRecoveryChecksum(t *testing.T) {
	cases := []struct {
		name         string
		fn           func() *ExecuteModular
		wantedIsErr  bool
		wantedErrStr string
	}{
		{
			name: "failed to get object integrity hash",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := corespdb.NewMockSPDB(ctrl)
				m.EXPECT().GetSealedIntegrity(gomock.Any(), gomock.Any()).Return(nil, mockErr).Times(1)
				e.baseApp.SetGfSpDB(m)
				return e
			},
			wantedIsErr:  true,
			wantedErrStr: "failed to get object integrity hash in db",
		},
		{
			name: "check integrity hash of recovery data err",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := corespdb.NewMockSPDB(ctrl)
				m.EXPECT().GetSealedIntegrity(gomock.Any(), gomock.Any()).Return(&corespdb.IntegrityMeta{
					PieceChecksumList: [][]byte{[]byte("a")},
				}, nil).Times(1)
				e.baseApp.SetGfSpDB(m)
				return e
			},
			wantedIsErr:  true,
			wantedErrStr: ErrRecoveryPieceChecksum.Error(),
		},
		{
			name: "success",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := corespdb.NewMockSPDB(ctrl)
				m.EXPECT().GetSealedIntegrity(gomock.Any(), gomock.Any()).Return(&corespdb.IntegrityMeta{
					PieceChecksumList: [][]byte{[]byte("test")},
				}, nil).Times(1)
				e.baseApp.SetGfSpDB(m)
				return e
			},
			wantedIsErr: false,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.fn().checkRecoveryChecksum(context.TODO(), &gfsptask.GfSpRecoverPieceTask{
				Task: &gfsptask.GfSpTask{},
				ObjectInfo: &storagetypes.ObjectInfo{
					ObjectName: "mockObjectName",
					Id:         sdkmath.NewUint(1),
				},
			}, []byte{116, 101, 115, 116})
			if tt.wantedIsErr {
				assert.Contains(t, err.Error(), tt.wantedErrStr)
			} else {
				assert.Nil(t, err)
			}
		})
	}
}

func TestExecuteModular_checkRecoveryChecksum_RejectsOutOfRangeSegmentIndex(t *testing.T) {
	e := setup(t)
	ctrl := gomock.NewController(t)
	db := corespdb.NewMockSPDB(ctrl)
	e.baseApp.SetGfSpDB(db)
	db.EXPECT().GetSealedIntegrity(gomock.Any(), gomock.Any()).Return(&corespdb.IntegrityMeta{
		PieceChecksumList: [][]byte{[]byte("test")},
	}, nil).Times(1)
	task := &gfsptask.GfSpRecoverPieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			ObjectName: "mockObjectName",
			Id:         sdkmath.NewUint(1),
		},
		SegmentIdx: 1,
	}

	assert.NotPanics(t, func() {
		err := e.checkRecoveryChecksum(context.TODO(), task, []byte("test"))
		assert.ErrorIs(t, err, ErrRecoveryPieceChecksum)
	})
}

func TestExecuteModular_doRecoveryPiece(t *testing.T) {
	cases := []struct {
		name        string
		fn          func() *ExecuteModular
		wantedIsErr bool
		wantedErr   error
	}{
		{
			name: "failed to get piece from ec chunks",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetPieceFromECChunks(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, mockErr).Times(1)
				e.baseApp.SetGfSpClient(m)
				return e
			},
			wantedIsErr: true,
			wantedErr:   mockErr,
		},
		{
			name: "failed to read recovery piece data from sp",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				e.baseApp.SetGfSpClient(m)

				m1 := gfspclient.NewMockstdLib(ctrl)
				m1.EXPECT().Read(gomock.Any()).Return(0, mockErr).Times(1)
				m1.EXPECT().Close().AnyTimes()
				m.EXPECT().GetPieceFromECChunks(gomock.Any(), gomock.Any(), gomock.Any()).Return(m1, nil).Times(1)
				return e
			},
			wantedIsErr: true,
			wantedErr:   mockErr,
		},
		{
			name: "success",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				e.baseApp.SetGfSpClient(m)
				m.EXPECT().GetPieceFromECChunks(gomock.Any(), gomock.Any(), gomock.Any()).Return(io.NopCloser(
					strings.NewReader("body")), nil).Times(1)
				return e
			},
			wantedIsErr: false,
		},
		{
			name: "the reply is longer than the piece",
			fn: func() *ExecuteModular {
				e := setup(t)
				m := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
				e.baseApp.SetGfSpClient(m)
				m.EXPECT().GetPieceFromECChunks(gomock.Any(), gomock.Any(), gomock.Any()).Return(io.NopCloser(
					strings.NewReader("body+")), nil).Times(1)
				return e
			},
			wantedIsErr: true,
			wantedErr:   &http.MaxBytesError{Limit: 4},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			e := tt.fn()
			e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
			result, err := e.doRecoveryPiece(context.TODO(), &gfsptask.GfSpRecoverPieceTask{
				Task: &gfsptask.GfSpTask{},
				ObjectInfo: &storagetypes.ObjectInfo{
					ObjectName:  "mockObjectName",
					Id:          sdkmath.NewUint(1),
					PayloadSize: 40,
				},
				StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{
					MaxSegmentSize: 16, RedundantDataChunkNum: 4,
				}},
			}, "mockEndpoint")
			if tt.wantedIsErr {
				assert.Equal(t, tt.wantedErr, err)
				assert.Nil(t, result)
			} else {
				assert.Nil(t, err)
				assert.NotNil(t, result)
			}
		})
	}
}

func TestExecuteModular_getObjectSecondaryEndpoints(t *testing.T) {
	cases := []struct {
		name        string
		fn          func() *ExecuteModular
		wantedIsErr bool
		wantedErr   error
	}{
		{
			name: "failed to GetBucketByBucketName",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), true).Return(nil, mockErr).Times(1)
				e.baseApp.SetGfSpClient(m)
				return e
			},
			wantedIsErr: true,
			wantedErr:   mockErr,
		},
		{
			name: "failed to GetGlobalVirtualGroup",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), true).Return(
					&metadatatypes.Bucket{BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)}}, nil).Times(1)
				m.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, mockErr).Times(1)
				e.baseApp.SetGfSpClient(m)
				return e
			},
			wantedIsErr: true,
			wantedErr:   mockErr,
		},
		{
			name: "failed to ListSPs",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), true).Return(
					&metadatatypes.Bucket{BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)}}, nil).Times(1)
				m.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(
					&virtual_types.GlobalVirtualGroup{SecondarySpIds: []uint32{1}}, nil).Times(1)
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().ListSPs(gomock.Any()).Return(nil, mockErr).Times(1)
				e.baseApp.SetConsensus(m1)
				return e
			},
			wantedIsErr: true,
			wantedErr:   mockErr,
		},
		{
			name: "success",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), true).Return(
					&metadatatypes.Bucket{BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)}}, nil).Times(1)
				m.EXPECT().GetGlobalVirtualGroup(gomock.Any(), gomock.Any(), gomock.Any()).Return(
					&virtual_types.GlobalVirtualGroup{SecondarySpIds: []uint32{1}}, nil).Times(1)
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{{Id: 1, Endpoint: "endpoint"}}, nil).Times(1)
				e.baseApp.SetConsensus(m1)
				return e
			},
			wantedIsErr: false,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			result1, result2, err := tt.fn().getObjectSecondaryEndpoints(context.TODO(), &storagetypes.ObjectInfo{
				BucketName: "mockBucketName", LocalVirtualGroupId: 1,
			})
			if tt.wantedIsErr {
				assert.Equal(t, tt.wantedErr, err)
				assert.Nil(t, result1)
				assert.Equal(t, 0, result2)
			} else {
				assert.Nil(t, err)
				assert.Equal(t, []string{"endpoint"}, result1)
				assert.Equal(t, 1, result2)
			}
		})
	}
}

func TestExecuteModular_getBucketPrimarySPEndpoint(t *testing.T) {
	cases := []struct {
		name        string
		fn          func() *ExecuteModular
		wantedIsErr bool
		wantedErr   error
	}{
		{
			name: "failed to GetBucketMeta",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetBucketMeta(gomock.Any(), gomock.Any(), true).Return(nil, nil, mockErr).Times(1)
				e.baseApp.SetGfSpClient(m)
				return e
			},
			wantedIsErr: true,
			wantedErr:   mockErr,
		},
		{
			name: "failed to GetBucketPrimarySPID",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetBucketMeta(gomock.Any(), gomock.Any(), true).Return(&metadatatypes.VGFInfoBucket{
					BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
				}, nil, nil).Times(1)
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().QueryVirtualGroupFamily(gomock.Any(), gomock.Any()).Return(nil, mockErr).Times(1)
				e.baseApp.SetConsensus(m1)
				return e
			},
			wantedIsErr: true,
			wantedErr:   mockErr,
		},
		{
			name: "failed to ListSPs",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetBucketMeta(gomock.Any(), gomock.Any(), true).Return(&metadatatypes.VGFInfoBucket{
					BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
				}, nil, nil).Times(1)
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().QueryVirtualGroupFamily(gomock.Any(), gomock.Any()).Return(&virtual_types.GlobalVirtualGroupFamily{
					PrimarySpId: 1,
				}, nil).Times(1)
				m1.EXPECT().ListSPs(gomock.Any()).Return(nil, mockErr).Times(1)
				e.baseApp.SetConsensus(m1)
				return e
			},
			wantedIsErr: true,
			wantedErr:   mockErr,
		},
		{
			name: "ErrPrimaryNotFound",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetBucketMeta(gomock.Any(), gomock.Any(), true).Return(&metadatatypes.VGFInfoBucket{
					BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
				}, nil, nil).Times(1)
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().QueryVirtualGroupFamily(gomock.Any(), gomock.Any()).Return(&virtual_types.GlobalVirtualGroupFamily{
					PrimarySpId: 1,
				}, nil).Times(1)
				m1.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{{Id: 2}}, nil).Times(1)
				e.baseApp.SetConsensus(m1)
				return e
			},
			wantedIsErr: true,
			wantedErr:   ErrPrimaryNotFound,
		},
		{
			name: "success",
			fn: func() *ExecuteModular {
				e := setup(t)
				ctrl := gomock.NewController(t)
				m := gfspclient.NewMockGfSpClientAPI(ctrl)
				m.EXPECT().GetBucketMeta(gomock.Any(), gomock.Any(), true).Return(&metadatatypes.VGFInfoBucket{
					BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(1)},
				}, nil, nil).Times(1)
				e.baseApp.SetGfSpClient(m)

				m1 := consensus.NewMockConsensus(ctrl)
				m1.EXPECT().QueryVirtualGroupFamily(gomock.Any(), gomock.Any()).Return(&virtual_types.GlobalVirtualGroupFamily{
					PrimarySpId: 1,
				}, nil).Times(1)
				m1.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{
					{Id: 1, Endpoint: "endpoint"},
				}, nil).Times(1)
				e.baseApp.SetConsensus(m1)
				return e
			},
			wantedIsErr: false,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			result, err := tt.fn().getBucketPrimarySPEndpoint(context.TODO(), "bucketName")
			if tt.wantedIsErr {
				assert.Equal(t, tt.wantedErr, err)
				assert.Empty(t, result)
			} else {
				assert.Nil(t, err)
				assert.NotEmpty(t, result)
			}
		})
	}
}

func TestCheckRecoveryPieceLength(t *testing.T) {
	cases := []struct {
		name        string
		pieceSize   int
		dataShards  uint32
		segmentSize int64
		wantErr     error
	}{
		{
			// 1,077,936,128 * 4 = 2^32 + 16 MiB, which wraps to exactly 16 MiB in uint32.
			name:        "uint32 overflow wraps onto full segment size",
			pieceSize:   1_077_936_128,
			dataShards:  4,
			segmentSize: 16_777_216,
			wantErr:     ErrRecoveryPieceLength,
		},
		{
			// (2^32 + 4) wraps to 4, the lower bound of the window.
			name:        "uint32 overflow wraps onto window lower bound",
			pieceSize:   1_073_741_825,
			dataShards:  4,
			segmentSize: 4,
			wantErr:     ErrRecoveryPieceLength,
		},
		{
			// (2^32 + 8) wraps to 8, the upper bound of the window.
			name:        "uint32 overflow wraps onto window upper bound",
			pieceSize:   1_073_741_826,
			dataShards:  4,
			segmentSize: 4,
			wantErr:     ErrRecoveryPieceLength,
		},
		{
			name:        "full segment",
			pieceSize:   4_194_304,
			dataShards:  4,
			segmentSize: 16_777_216,
		},
		{
			// ceil(1,000,001 / 4) * 4 = 1,000,004, within the padding tolerance.
			name:        "tail segment with padding",
			pieceSize:   250_001,
			dataShards:  4,
			segmentSize: 1_000_001,
		},
		{
			// 4,194,305 * 4 = segmentSize + dataShards, the largest accepted product.
			name:        "padding at window upper bound",
			pieceSize:   4_194_305,
			dataShards:  4,
			segmentSize: 16_777_216,
		},
		{
			name:        "piece too short",
			pieceSize:   4_194_303,
			dataShards:  4,
			segmentSize: 16_777_216,
			wantErr:     ErrRecoveryPieceLength,
		},
		{
			name:        "piece beyond padding tolerance",
			pieceSize:   4_194_306,
			dataShards:  4,
			segmentSize: 16_777_216,
			wantErr:     ErrRecoveryPieceLength,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := checkRecoveryPieceLength(tt.pieceSize, tt.dataShards, tt.segmentSize)
			if tt.wantErr == nil {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestExecuteModular_HandleSealObjectTask_RecordsSignatureParseFailure(t *testing.T) {
	valid := mustMarshalBLSSignatures(t, 1)[0]
	invalidPoint := make([]byte, len(valid))
	for i := range invalidPoint {
		invalidPoint[i] = 0xff
	}
	for name, signatures := range map[string][][]byte{
		"short":         {[]byte("test")},
		"empty later":   {valid, {}},
		"invalid point": {valid, invalidPoint},
	} {
		t.Run(name, func(t *testing.T) {
			task := &gfsptask.GfSpSealObjectTask{
				Task:                &gfsptask.GfSpTask{MaxRetry: 1},
				ObjectInfo:          &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1)},
				StorageParams:       &storagetypes.Params{},
				SecondarySignatures: signatures,
			}
			setup(t).HandleSealObjectTask(context.TODO(), task)
			assert.Equal(t, ErrInvalidSecondaryBlsSignature, task.Error())
		})
	}
}

func TestExecuteModular_makeCheckSumsForAgentUpload_UsesTheChecksumsOfTheUpload(t *testing.T) {
	e := setup(t)
	ctrl := gomock.NewController(t)
	object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 8, Version: 2, IsUpdating: true}
	uploaded, replicated := [][]byte{hash.GenerateChecksum([]byte("new"))}, [][]byte{hash.GenerateChecksum([]byte("new piece"))}
	db := corespdb.NewMockSPDB(ctrl)
	e.baseApp.SetGfSpDB(db)
	db.EXPECT().GetPendingIntegrity(object, int32(piecestore.PrimarySPRedundancyIndex)).Return(&corespdb.IntegrityMeta{PieceChecksumList: uploaded}, nil).Times(2)
	db.EXPECT().GetAllReplicatePieceChecksum(uint64(1), int32(0), uint32(1)).Return(replicated, nil)
	pieceOp := piecestore.NewMockPieceOp(ctrl)
	e.baseApp.SetPieceOp(pieceOp)
	pieceOp.EXPECT().SegmentPieceCount(uint64(8), uint64(16)).Return(uint32(1))

	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16}}
	checksums, err := e.makeCheckSumsForAgentUpload(context.Background(), object, 1, params)
	assert.NoError(t, err)
	assert.Equal(t, [][]byte{hash.GenerateIntegrityHash(uploaded), hash.GenerateIntegrityHash(replicated)}, checksums)

	object.PayloadSize = 40
	pieceOp.EXPECT().SegmentPieceCount(uint64(40), uint64(16)).Return(uint32(3))
	_, err = e.makeCheckSumsForAgentUpload(context.Background(), object, 1, params)
	assert.ErrorContains(t, err, "the checksums of 1 segments, the object has 3 segments")
}
