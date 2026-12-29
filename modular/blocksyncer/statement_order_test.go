package blocksyncer

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/cosmos/gogoproto/proto"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"

	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/modules/bucket"
	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

// The charge size of a copied empty object is read from its new row.
func TestCopiesOfAnEmptyObject(t *testing.T) {
	const copies = 20
	bucketID, objectID := sdkmath.NewUint(1), sdkmath.NewUint(100)

	index := newTestIndex(t, strictSQLMode, "bucket", "object", "object_id_map")
	index.migrateTables(t)
	require.NoError(t, index.indexBlock(t,
		&storagetypes.EventCreateBucket{BucketName: "bucket", BucketId: bucketID},
		&storagetypes.EventCreateObject{BucketName: "bucket", BucketId: bucketID, ObjectName: "object", ObjectId: objectID},
	))
	var events []proto.Message
	for i := uint64(1); i <= copies; i++ {
		events = append(events, &storagetypes.EventCopyObject{
			SrcBucketName: "bucket", SrcObjectName: "object", SrcObjectId: objectID,
			DstBucketName: "bucket", DstObjectName: "copy", DstObjectId: objectID.AddUint64(i),
		})
	}
	require.NoError(t, index.indexBlock(t, events...))

	var got []bsdb.Bucket
	index.rows(t, bsdb.BucketTableName, &got, "bucket_name = ?", "bucket")
	require.Len(t, got, 1)
	require.Equal(t, int64(copies*128000), got[0].ChargeSize.IntPart())
}

// The status bits of a bucket are set and cleared one by one, also in the block that creates the bucket.
func TestStatusBitsOfABucket(t *testing.T) {
	const name = "bucket"
	limited, disabled := int(bucket.OffChainStatusIsLimited), int(bucket.OffChainStatusSpAsDelegatedAgentDisabled)
	toggle := func(on bool) proto.Message {
		return &storagetypes.EventToggleSPAsDelegatedAgent{BucketName: name, SpAsDelegatedAgentDisabled: on}
	}
	limit := func(on bool) proto.Message {
		return &storagetypes.EventBucketFlowRateLimitStatus{BucketName: name, IsLimited: on}
	}
	index := newTestIndex(t, strictSQLMode, "bucket", "payment")
	index.migrateTables(t)
	create := &storagetypes.EventCreateBucket{BucketName: name, BucketId: sdkmath.NewUint(1)}
	for i, block := range []struct {
		events []proto.Message
		status int
	}{
		{[]proto.Message{create, toggle(true), limit(true)}, limited | disabled},
		{[]proto.Message{toggle(false), limit(true)}, limited},
		{[]proto.Message{toggle(true), limit(false)}, disabled},
		{[]proto.Message{limit(true), toggle(false), limit(false)}, 0},
	} {
		require.NoError(t, index.indexBlock(t, block.events...))
		var got []bsdb.Bucket
		index.rows(t, bsdb.BucketTableName, &got, "bucket_name = ?", name)
		require.Len(t, got, 1)
		require.Equal(t, block.status, got[0].OffChainStatus, "block %d", i+1)
		require.Equal(t, int64(i+1), got[0].UpdateAt)
	}
}
