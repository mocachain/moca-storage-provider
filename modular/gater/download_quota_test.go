package gater

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/modular/downloader"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

// droppedConnection takes a number of bytes and fails after them.
type droppedConnection struct {
	http.ResponseWriter
	takes int
}

func (c *droppedConnection) Write(p []byte) (int, error) {
	if len(p) <= c.takes {
		c.takes -= len(p)
		return len(p), nil
	}
	n := c.takes
	c.takes = 0
	return n, errors.New("broken pipe")
}

func TestGateModular_downloadObject_RefundsUnusedQuota(t *testing.T) {
	const (
		segmentSize = 10
		payloadSize = 25 // three pieces
		connected   = payloadSize
	)
	unreadable := downloader.ErrPieceStoreWithDetail("mock error")
	cases := []struct {
		name       string
		pieceErrs  map[int]error // by the number of the piece
		takes      int           // bytes that reach the client before the connection drops
		wantErr    error
		wantRefund uint64
	}{
		{name: "complete download", takes: connected},
		{name: "connection drops in the first piece", takes: 7, wantErr: ErrReplyData, wantRefund: 18},
		{name: "connection drops in the last piece", takes: 24, wantErr: ErrReplyData, wantRefund: 1},
		{name: "first piece is recovered", pieceErrs: map[int]error{0: unreadable}, takes: connected, wantErr: unreadable, wantRefund: 25},
		{name: "second piece is recovered", pieceErrs: map[int]error{1: unreadable}, takes: connected, wantErr: unreadable, wantRefund: 15},
		{name: "last piece is recovered", pieceErrs: map[int]error{2: unreadable}, takes: connected, wantErr: unreadable, wantRefund: 5},
		{name: "downloader is busy", pieceErrs: map[int]error{0: downloader.ErrExceedRequest}, takes: connected, wantErr: downloader.ErrExceedRequest, wantRefund: 25},
		{name: "no quota left", pieceErrs: map[int]error{0: downloader.ErrExceedBucketQuota}, takes: connected, wantErr: downloader.ErrExceedBucketQuota},
		{name: "account is frozen", pieceErrs: map[int]error{0: downloader.ErrAccountFrozen}, takes: connected, wantErr: downloader.ErrAccountFrozen},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			g := setup(t)
			ctrl := gomock.NewController(t)
			g.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
			consensusMock := consensus.NewMockConsensus(ctrl)
			consensusMock.EXPECT().QueryObjectInfo(gomock.Any(), mockBucketName, mockObjectName).Return(&storagetypes.ObjectInfo{
				Id: sdkmath.NewUint(1), BucketName: mockBucketName, ObjectName: mockObjectName, PayloadSize: payloadSize,
			}, nil)
			consensusMock.EXPECT().QueryBucketInfo(gomock.Any(), mockBucketName).Return(&storagetypes.BucketInfo{Id: sdkmath.NewUint(2)}, nil)
			consensusMock.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(&storagetypes.Params{
				VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: segmentSize},
			}, nil)
			g.baseApp.SetConsensus(consensusMock)

			var refund uint64
			pieces := 0
			clientMock := gfspclient.NewMockGfSpClientAPI(ctrl)
			clientMock.EXPECT().GetPiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, task coretask.DownloadPieceTask, _ ...grpc.DialOption) ([]byte, error) {
					err := tt.pieceErrs[pieces]
					pieces++
					if err != nil {
						return nil, err
					}
					return make([]byte, task.GetPieceLength()), nil
				}).AnyTimes()
			clientMock.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			clientMock.EXPECT().RecoupQuota(gomock.Any(), uint64(2), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, _, quota uint64, _ string, _ ...grpc.DialOption) error {
					refund += quota
					return nil
				}).AnyTimes()
			g.baseApp.SetGfSpClient(clientMock)

			response := httptest.NewRecorder()
			err := g.downloadObject(&droppedConnection{ResponseWriter: response, takes: tt.takes}, &RequestContext{
				g: g, ctx: context.Background(), request: httptest.NewRequest(http.MethodGet, "/", nil),
				bucketName: mockBucketName, objectName: mockObjectName,
			})
			assert.Equal(t, tt.wantErr, err)
			assert.Equal(t, tt.wantRefund, refund)
			if tt.wantErr != nil {
				assert.Empty(t, response.Header().Get(ContentLengthHeader), "the error has its own length")
			}
		})
	}
}
