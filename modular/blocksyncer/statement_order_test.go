package blocksyncer

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/cosmos/gogoproto/proto"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"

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
