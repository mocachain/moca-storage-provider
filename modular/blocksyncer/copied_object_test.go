package blocksyncer

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/forbole/juno/v4/common"
	"github.com/forbole/juno/v4/models"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"

	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

func TestCopiedObject(t *testing.T) {
	const alice, bob = "0x000000000000000000000000000000000000000A", "0x000000000000000000000000000000000000000b"
	index := newTestIndex(t, strictSQLMode, "bucket", "object", "object_id_map")
	index.migrateTables(t)

	source := &storagetypes.EventCreateObject{
		BucketName: "source", BucketId: sdkmath.NewUint(1), ObjectName: "object", ObjectId: sdkmath.NewUint(1),
		Creator: alice, Owner: alice, PayloadSize: 5, ContentType: "text/plain", Checksums: [][]byte{{1}, {2}},
		Visibility: storagetypes.VISIBILITY_TYPE_PUBLIC_READ,
	}
	copyTo := func(bucket string, id uint64) *storagetypes.EventCopyObject {
		return &storagetypes.EventCopyObject{
			Operator: alice, SrcBucketName: "source", SrcObjectName: source.ObjectName, SrcObjectId: source.ObjectId,
			DstBucketName: bucket, DstObjectName: "copy", DstObjectId: sdkmath.NewUint(id),
		}
	}
	object := func(t *testing.T, bucket, name string) models.Object {
		var objects []models.Object
		index.rows(t, bsdb.GetObjectsTableName(bucket), &objects, "bucket_name = ? AND object_name = ?", bucket, name)
		require.Len(t, objects, 1, name)
		return objects[0]
	}
	require.NoError(t, index.indexBlock(t,
		&storagetypes.EventCreateBucket{BucketName: "source", BucketId: sdkmath.NewUint(1), Owner: alice},
		&storagetypes.EventCreateBucket{BucketName: "target", BucketId: sdkmath.NewUint(2), Owner: bob},
		source,
		&storagetypes.EventCreateObject{BucketName: "target", BucketId: sdkmath.NewUint(2), ObjectName: "first", ObjectId: sdkmath.NewUint(2)},
	))

	t.Run("in another bucket", func(t *testing.T) {
		require.NoError(t, index.indexBlock(t, copyTo("target", 3)))
		copied := object(t, "target", "copy")
		require.Equal(t, common.HexToHash("2"), copied.BucketID)
		require.Equal(t, common.HexToAddress(bob), copied.Owner)
		require.Equal(t, common.HexToAddress(alice), copied.Creator)
		require.Equal(t, storagetypes.VISIBILITY_TYPE_PRIVATE.String(), copied.Visibility)
		require.Equal(t, storagetypes.OBJECT_STATUS_CREATED.String(), copied.Status)
		require.Equal(t, source.PayloadSize, copied.PayloadSize)
		require.Equal(t, source.ContentType, copied.ContentType)
		require.Equal(t, source.Checksums, [][]byte(copied.CheckSums))
	})
	t.Run("keeps the other objects", func(t *testing.T) {
		object(t, "source", "object")
		object(t, "target", "first")
	})
	t.Run("in a bucket with the name of a deleted one", func(t *testing.T) {
		require.NoError(t, index.indexBlock(t,
			&storagetypes.EventDeleteBucket{BucketName: "target", BucketId: sdkmath.NewUint(2), Owner: bob},
			&storagetypes.EventCreateBucket{BucketName: "target", BucketId: sdkmath.NewUint(6), Owner: alice},
		))
		empty := *source
		empty.ObjectName, empty.ObjectId, empty.PayloadSize = "empty object", sdkmath.NewUint(7), 0
		copied := copyTo("target", 8)
		copied.SrcObjectName, copied.SrcObjectId, copied.DstObjectName = empty.ObjectName, empty.ObjectId, "copy of an empty object"
		require.NoError(t, index.indexBlock(t, &empty, copied))
		row := object(t, "target", copied.DstObjectName)
		require.Equal(t, common.HexToHash("6"), row.BucketID)
		require.Equal(t, common.HexToAddress(alice), row.Owner)
		var buckets []models.Bucket
		index.rows(t, bsdb.BucketTableName, &buckets, "bucket_name = ?", "target")
		require.Len(t, buckets, 1)
		require.Equal(t, common.HexToHash("6"), buckets[0].BucketID)
		require.Equal(t, "128000", buckets[0].ChargeSize.String())
	})
	t.Run("of an object from the same block", func(t *testing.T) {
		source.ObjectName, source.ObjectId = "another object", sdkmath.NewUint(4)
		require.NoError(t, index.indexBlock(t, source, copyTo("source", 5)))
		require.Equal(t, source.PayloadSize, object(t, "source", "copy").PayloadSize)
	})
}
