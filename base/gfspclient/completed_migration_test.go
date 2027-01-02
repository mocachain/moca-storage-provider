package gfspclient

import (
	"context"
	"net"
	"testing"

	sdkmath "cosmossdk.io/math"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"

	"github.com/mocachain/moca-storage-provider/modular/metadata/types"
)

type completedMigrationServer struct {
	types.UnimplementedGfSpMetadataServiceServer
	resp *types.GfSpListCompleteMigrationBucketEventsResponse
}

func (s *completedMigrationServer) GfSpListCompleteMigrationBucketEvents(_ context.Context, req *types.GfSpListCompleteMigrationBucketEventsRequest) (
	*types.GfSpListCompleteMigrationBucketEventsResponse, error,
) {
	if req.GetBlockId() != 50 || req.GetSrcSpId() != 3 || !req.GetUntilLatest() {
		return nil, mockRPCErr
	}
	return s.resp, nil
}

// Each completed migration comes with the block of its event. A service that names no last block lists the events of the
// requested block.
func TestListCompleteMigrationBucketEvents(t *testing.T) {
	events := []*storagetypes.EventCompleteMigrationBucket{{BucketId: sdkmath.NewUint(7)}, {BucketId: sdkmath.NewUint(8)}}
	for _, tt := range []struct {
		name string
		resp *types.GfSpListCompleteMigrationBucketEventsResponse
		want []CompletedMigration
		last uint64
	}{
		{
			name: "up to the latest block",
			resp: &types.GfSpListCompleteMigrationBucketEventsResponse{CompleteEvents: events, LastBlockId: 90, CompleteBlocks: []uint64{60, 70}},
			want: []CompletedMigration{{BucketID: 7, Block: 60}, {BucketID: 8, Block: 70}}, last: 90,
		},
		{
			name: "of one block",
			resp: &types.GfSpListCompleteMigrationBucketEventsResponse{CompleteEvents: events},
			want: []CompletedMigration{{BucketID: 7, Block: 50}, {BucketID: 8, Block: 50}}, last: 50,
		},
		{name: "no event", resp: &types.GfSpListCompleteMigrationBucketEventsResponse{LastBlockId: 90}, last: 90},
		{name: "events without blocks", resp: &types.GfSpListCompleteMigrationBucketEventsResponse{CompleteEvents: events, LastBlockId: 90}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			listener, server := bufconn.Listen(bufSize), grpc.NewServer()
			types.RegisterGfSpMetadataServiceServer(server, &completedMigrationServer{resp: tt.resp})
			go func() { _ = server.Serve(listener) }()
			defer server.Stop()

			completed, last, err := mockBufClient().ListCompleteMigrationBucketEvents(t.Context(), 50, 3,
				grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
			require.ElementsMatch(t, tt.want, completed)
			require.Equal(t, tt.last, last)
			if tt.last == 0 {
				require.ErrorContains(t, err, "0 blocks for 2 events")
				return
			}
			require.NoError(t, err)
		})
	}
}
