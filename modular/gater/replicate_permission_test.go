package gater

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"

	"github.com/mocachain/moca-common/go/redundancy"
	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	permissiontypes "github.com/mocachain/moca/v2/x/permission/types"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

func TestExpectedSecondarySPRejectsOutOfRangeRedundancyIndex(t *testing.T) {
	gvg := &virtualgrouptypes.GlobalVirtualGroup{SecondarySpIds: []uint32{7}}

	_, err := expectedSecondarySP(gvg, 1)

	require.Error(t, err)
}

const (
	replicateSenderSPID  = uint32(2)
	replicateFamilyID    = uint32(3)
	replicateGVGID       = uint32(4)
	replicateParamChange = int64(1000) // time at which the segment size changed from 8 to 16
)

// replicateCase is one replicate request and what the chain knows about its object. SP 2 sends the piece.
type replicateCase struct {
	object       storagetypes.ObjectInfo
	shadow       *storagetypes.ShadowObjectInfo
	bucket       storagetypes.BucketInfo
	groupFamily  uint32
	migrateTo    uint32
	migrateErr   error
	secondaries  []uint32 // secondary SPs of the group that a sealed object has now
	otherSigner  bool     // the task is signed by an SP that is not the primary of the group
	task         gfsptask.GfSpReceivePieceTask
	body         []byte
	receivedTask coretask.ReceivePieceTask // task that the receiver got, nil if the request was refused
}

// newReplicateCase returns the replicate of segment 1 of a new object of 40 bytes, in segments of 16 bytes.
func newReplicateCase() *replicateCase {
	c := &replicateCase{
		object: storagetypes.ObjectInfo{
			BucketName: mockBucketName, ObjectName: mockObjectName, Id: sdkmath.NewUint(9),
			PayloadSize: 40, CreateAt: replicateParamChange, Checksums: [][]byte{{0}, {1}, {2}},
		},
		bucket:      storagetypes.BucketInfo{BucketName: mockBucketName, Id: sdkmath.NewUint(8), GlobalVirtualGroupFamilyId: replicateFamilyID},
		groupFamily: replicateFamilyID,
		body:        []byte("1234"),
	}
	c.sendObject(c.object)
	return c
}

func (c *replicateCase) sendObject(object storagetypes.ObjectInfo) {
	c.task = gfsptask.GfSpReceivePieceTask{}
	c.task.InitReceivePieceTask(replicateGVGID, &object, &storagetypes.Params{}, 0, 1, 1, int64(len(c.body)), false)
}

func (c *replicateCase) seal() {
	c.object.ObjectStatus = storagetypes.OBJECT_STATUS_SEALED
	c.sendObject(c.object)
}

func (c *replicateCase) migrate() {
	c.seal()
	c.bucket.BucketStatus = storagetypes.BUCKET_STATUS_MIGRATING
	c.groupFamily, c.migrateTo = replicateFamilyID+1, replicateSenderSPID
	c.secondaries = []uint32{6, replicateSenderSPID}
	c.task.SetBucketMigration(true)
}

func (c *replicateCase) finish() {
	c.task.SetSegmentIdx(0)
	c.task.SetFinished(true)
	c.body = nil
}

func (c *replicateCase) run(t *testing.T) *httptest.ResponseRecorder {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	ctrl := gomock.NewController(t)

	chain := consensus.NewMockConsensus(ctrl)
	chain.EXPECT().QueryObjectInfo(gomock.Any(), mockBucketName, mockObjectName).Return(&c.object, nil).AnyTimes()
	chain.EXPECT().QueryShadowObjectInfo(gomock.Any(), mockBucketName, mockObjectName).Return(c.shadow, nil).AnyTimes()
	chain.EXPECT().QueryObjectInfoAndGVG(gomock.Any(), mockBucketName, mockObjectName).DoAndReturn(
		func(context.Context, string, string) (*storagetypes.ObjectInfo, *virtualgrouptypes.GlobalVirtualGroup, error) {
			object := c.object
			return &object, &virtualgrouptypes.GlobalVirtualGroup{Id: replicateGVGID + 1, PrimarySpId: 5, SecondarySpIds: c.secondaries}, nil
		}).AnyTimes()
	chain.EXPECT().QueryBucketInfo(gomock.Any(), mockBucketName).Return(&c.bucket, nil).AnyTimes()
	chain.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), replicateGVGID).Return(&virtualgrouptypes.GlobalVirtualGroup{
		Id: replicateGVGID, FamilyId: c.groupFamily, PrimarySpId: replicateSenderSPID, SecondarySpIds: []uint32{6, 7},
	}, nil).AnyTimes()
	chain.EXPECT().QuerySPByID(gomock.Any(), replicateSenderSPID).Return(&sptypes.StorageProvider{
		Id: replicateSenderSPID, OperatorAddress: crypto.PubkeyToAddress(key.PublicKey).Hex(),
	}, nil).AnyTimes()
	chain.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{Id: 7}, nil).AnyTimes()
	chain.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, timestamp int64) (*storagetypes.Params, error) {
			params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16, RedundantDataChunkNum: 4}}
			if timestamp < replicateParamChange {
				params.VersionedParams.MaxSegmentSize = 8
			}
			return params, nil
		}).AnyTimes()

	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	client.EXPECT().VerifyMigrateGVGPermission(gomock.Any(), uint64(8), gomock.Any(), gomock.Any(), false).DoAndReturn(
		func(_ context.Context, _ uint64, _, spID uint32, _ bool, _ ...grpc.DialOption) (*metadatatypes.GfSpVerifyMigrateGVGPermissionResponse, error) {
			effect := permissiontypes.EFFECT_DENY
			if spID == c.migrateTo {
				effect = permissiontypes.EFFECT_ALLOW
			}
			return &metadatatypes.GfSpVerifyMigrateGVGPermissionResponse{Effect: effect}, c.migrateErr
		}).AnyTimes()
	client.EXPECT().ReplicatePiece(gomock.Any(), gomock.Any(), c.body).DoAndReturn(
		func(_ context.Context, task coretask.ReceivePieceTask, _ []byte, _ ...grpc.DialOption) error {
			c.receivedTask = task
			return nil
		}).AnyTimes()
	client.EXPECT().DoneReplicatePiece(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, task coretask.ReceivePieceTask, _ ...grpc.DialOption) ([]byte, []byte, error) {
			c.receivedTask = task
			return nil, nil, nil
		}).AnyTimes()

	g := setup(t)
	g.baseApp.SetConsensus(chain)
	g.baseApp.SetGfSpClient(client)
	g.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})

	if c.otherSigner {
		key, err = crypto.GenerateKey()
		require.NoError(t, err)
	}
	signature, err := crypto.Sign(crypto.Keccak256(c.task.GetSignBytes()), key)
	require.NoError(t, err)
	c.task.SetSignature(signature)
	msg, err := json.Marshal(&c.task)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPut, scheme+testDomain+ReplicateObjectPiecePath, bytes.NewReader(c.body))
	req.Header.Set(GnfdReceiveMsgHeader, hex.EncodeToString(msg))
	router := mux.NewRouter()
	router.Path(ReplicateObjectPiecePath).HandlerFunc(g.replicateHandler)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestReplicateUsesTheObjectOnChain(t *testing.T) {
	cases := map[string]func(c *replicateCase){
		"new object": func(*replicateCase) {},
		"new object, all pieces sent": func(c *replicateCase) {
			c.finish()
		},
		"other redundancy type and size in the request": func(c *replicateCase) {
			object := c.object
			object.RedundancyType, object.PayloadSize = storagetypes.REDUNDANCY_REPLICA_TYPE, 1000
			c.sendObject(object)
		},
		"updated object": func(c *replicateCase) {
			c.seal()
			c.object.PayloadSize, c.object.IsUpdating = 1, true
			c.shadow = &storagetypes.ShadowObjectInfo{PayloadSize: 40, Version: 1, UpdatedAt: replicateParamChange, Checksums: c.object.Checksums}
			object := c.object
			object.PayloadSize, object.Version, object.UpdatedAt = 40, 1, replicateParamChange
			c.sendObject(object)
		},
		"delegated object without checksums on chain": func(c *replicateCase) {
			c.object.Checksums = nil
			c.task.IsAgentUploadTask = true
		},
		"object of older params": func(c *replicateCase) {
			c.object.CreateAt = replicateParamChange - 1
			c.sendObject(c.object)
			c.task.SetSegmentIdx(4)
			c.body = []byte("12")
		},
		"object of a migrating bucket": func(c *replicateCase) {
			c.migrate()
		},
		"empty object of a migrating bucket": func(c *replicateCase) {
			c.object.PayloadSize = 0
			c.migrate()
			c.finish()
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			c := newReplicateCase()
			change(c)
			w := c.run(t)
			assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.NotNil(t, c.receivedTask)

			got := c.receivedTask.GetObjectInfo()
			want := c.object
			if c.shadow != nil {
				want.PayloadSize, want.Version = c.shadow.PayloadSize, c.shadow.Version
			}
			assert.Equal(t, want.RedundancyType, got.RedundancyType)
			assert.Equal(t, want.PayloadSize, got.PayloadSize)
			assert.Equal(t, want.Version, got.Version)
			assert.Len(t, got.Checksums, 3)
			assert.NotZero(t, c.receivedTask.GetStorageParams().GetMaxSegmentSize())
		})
	}
}

func TestReplicateOfAMigrationUsesTheSealedObject(t *testing.T) {
	c := newReplicateCase()
	c.migrate()
	c.object.IsUpdating = true
	c.shadow = &storagetypes.ShadowObjectInfo{PayloadSize: 1, Version: 1, UpdatedAt: replicateParamChange, Checksums: [][]byte{{3}, {4}, {5}}}

	w := c.run(t)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, c.receivedTask)
	got := c.receivedTask.GetObjectInfo()
	assert.False(t, got.GetIsUpdating())
	assert.Equal(t, int64(0), got.GetVersion())
	assert.Equal(t, uint64(40), got.GetPayloadSize())
	assert.Equal(t, [][]byte{{0}, {1}, {2}}, got.GetChecksums())
}

func TestReplicateComparesThePieceWithTheObject(t *testing.T) {
	cases := map[string]struct {
		change func(c *replicateCase)
		want   string
	}{
		"segment after the last one": {func(c *replicateCase) { c.task.SetSegmentIdx(3) }, ErrInvalidHeader.GetDescription()},
		"group of another family":    {func(c *replicateCase) { c.groupFamily++ }, ErrPrimaryMismatch.GetDescription()},
		"another object of the same name": {func(c *replicateCase) {
			object := c.object
			object.Id = sdkmath.NewUint(5)
			c.sendObject(object)
		}, ErrObjectChanged.GetDescription()},
		"another version": {func(c *replicateCase) {
			object := c.object
			object.Version = 1
			c.sendObject(object)
		}, ErrObjectChanged.GetDescription()},
		"bucket does not migrate": {func(c *replicateCase) {
			c.migrate()
			c.bucket.BucketStatus = storagetypes.BUCKET_STATUS_CREATED
		}, ErrPrimaryMismatch.GetDescription()},
		"bucket migrates to another sp": {func(c *replicateCase) {
			c.migrate()
			c.migrateTo++
		}, ErrPrimaryMismatch.GetDescription()},
		"destination of the bucket is unknown": {func(c *replicateCase) {
			c.migrate()
			c.migrateErr = ErrNoPermission
		}, ErrNoPermission.GetDescription()},
		"destination without the slot of the piece": {func(c *replicateCase) {
			c.migrate()
			c.secondaries = []uint32{replicateSenderSPID, 7}
		}, ErrInvalidRedundancyIndex.GetDescription()},
		"signer is not the primary sp": {func(c *replicateCase) { c.otherSigner = true }, ErrPrimaryMismatch.GetDescription()},
		"piece of another sp":          {func(c *replicateCase) { c.task.RedundancyIdx = 0 }, ErrSecondaryMismatch.GetDescription()},
		"expired task": {func(c *replicateCase) {
			c.task.SetUpdateTime(time.Now().Unix() - int64(MaxSpRequestExpiryAgeInSec) - 1)
		}, ErrTaskMsgExpired.GetDescription()},
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			c := newReplicateCase()
			tt.change(c)
			w := c.run(t)
			assert.Contains(t, w.Body.String(), tt.want)
			assert.Nil(t, c.receivedTask)
		})
	}
}

func TestReplicateAcceptsEveryPieceOfAnObject(t *testing.T) {
	for _, size := range []uint64{1, 3, 4, 15, 16, 17, 33, 40} {
		payload := bytes.Repeat([]byte("a"), int(size))
		for segment := uint64(0); segment*16 < size; segment++ {
			data := payload[segment*16 : min(size, (segment+1)*16)]
			pieces, err := redundancy.EncodeRawSegment(data, 4, 2)
			require.NoError(t, err)
			for redundancyType, body := range map[storagetypes.RedundancyType][]byte{
				storagetypes.REDUNDANCY_EC_TYPE:      pieces[1],
				storagetypes.REDUNDANCY_REPLICA_TYPE: data,
			} {
				c := newReplicateCase()
				c.object.PayloadSize, c.object.RedundancyType = size, redundancyType
				c.sendObject(c.object)
				c.task.SetSegmentIdx(uint32(segment))
				c.body = body
				assert.Equal(t, http.StatusOK, c.run(t).Code, "size %d, segment %d, %s", size, segment, redundancyType)

				c.body = append(body[:len(body):len(body)], 'a')
				c.receivedTask = nil
				assert.Contains(t, c.run(t).Body.String(), ErrExceptionStream.GetDescription())
				assert.Nil(t, c.receivedTask)
			}
		}
	}
}

func TestReplicateReadsNoPieceAfterTheLastOne(t *testing.T) {
	c := newReplicateCase()
	c.finish()
	c.body = []byte("1")
	assert.Contains(t, c.run(t).Body.String(), ErrExceptionStream.GetDescription())
	assert.Nil(t, c.receivedTask)
}
