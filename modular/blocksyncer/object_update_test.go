package blocksyncer

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/cosmos/gogoproto/proto"
	"github.com/forbole/juno/v4/common"
	"github.com/forbole/juno/v4/models"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"

	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

// The event that starts an update names the object by its id only, like the one of the chain.
func TestObjectUpdate(t *testing.T) {
	const alice, bob, sealer = "0x000000000000000000000000000000000000000A", "0x000000000000000000000000000000000000000b", "0x000000000000000000000000000000000000000C"
	id := sdkmath.NewUint(7)
	oldContent, newContent := [][]byte{{1}, {2}}, [][]byte{{3}, {4}}
	created := []proto.Message{
		&storagetypes.EventCreateBucket{BucketName: "bucket", BucketId: sdkmath.NewUint(1), Owner: alice},
		&storagetypes.EventCreateObject{
			BucketName: "bucket", BucketId: sdkmath.NewUint(1), ObjectName: "object", ObjectId: id, Creator: alice, Owner: alice,
			PayloadSize: 200_000, ContentType: "text/plain", Checksums: oldContent, Status: storagetypes.OBJECT_STATUS_CREATED,
		},
	}
	seal := func(group uint32, checksums [][]byte) *storagetypes.EventSealObject {
		return &storagetypes.EventSealObject{
			Operator: sealer, BucketName: "bucket", ObjectName: "object", ObjectId: id, Status: storagetypes.OBJECT_STATUS_SEALED,
			LocalVirtualGroupId: group, Checksums: checksums,
		}
	}
	start := func(size uint64) *storagetypes.EventUpdateObjectContent {
		return &storagetypes.EventUpdateObjectContent{Operator: bob, ObjectId: id, PayloadSize: size, Checksums: newContent, Version: 1}
	}
	newIndex := func(t *testing.T) (*testIndex, func() (models.Object, models.Bucket)) {
		index := newTestIndex(t, strictSQLMode, "bucket", "object", "object_id_map")
		index.migrateTables(t)
		return index, func() (models.Object, models.Bucket) {
			var objects []models.Object
			index.rows(t, bsdb.GetObjectsTableName("bucket"), &objects, "bucket_name = ?", "bucket")
			require.Len(t, objects, 1)
			var buckets []models.Bucket
			index.rows(t, bsdb.BucketTableName, &buckets, "bucket_name = ?", "bucket")
			require.Len(t, buckets, 1)
			return objects[0], buckets[0]
		}
	}

	for name, end := range map[string]proto.Message{
		"cancelled": &storagetypes.EventCancelUpdateObjectContent{Operator: bob, BucketName: "bucket", ObjectName: "object", ObjectId: id},
		"rejected":  &storagetypes.EventRejectSealObject{Operator: sealer, BucketName: "bucket", ObjectName: "object", ObjectId: id, ForUpdate: true},
	} {
		t.Run(name, func(t *testing.T) {
			index, rows := newIndex(t)
			require.NoError(t, index.indexBlock(t, append(created, seal(3, oldContent))...))
			before, bucket := rows()
			require.False(t, before.IsUpdating)

			require.NoError(t, index.indexBlock(t, start(5)))
			object, _ := rows()
			require.True(t, object.IsUpdating)
			require.Equal(t, common.HexToAddress(bob), object.Operator)

			require.NoError(t, index.indexBlock(t, end))
			object, after := rows()
			require.False(t, object.IsUpdating)
			require.Equal(t, int64(3), object.UpdateAt)
			require.Equal(t, bucket, after)
			object.Operator, object.UpdateAt, object.UpdateTime = before.Operator, before.UpdateAt, before.UpdateTime
			require.Equal(t, before, object)
		})
	}

	t.Run("sealed", func(t *testing.T) {
		index, rows := newIndex(t)
		require.NoError(t, index.indexBlock(t, append(created, seal(3, oldContent))...))
		require.NoError(t, index.indexBlock(t, start(150_000)))
		require.NoError(t, index.indexBlock(t, &storagetypes.EventUpdateObjectContentSuccess{
			Operator: sealer, BucketName: "bucket", ObjectName: "object", ObjectId: id, PrevPayloadSize: 200_000, NewPayloadSize: 150_000,
			NewChecksums: newContent, Version: 1, UpdatedAt: 2,
		}, seal(4, newContent)))
		object, bucket := rows()
		require.False(t, object.IsUpdating)
		require.Equal(t, int64(1), object.Version)
		require.Equal(t, uint64(150_000), object.PayloadSize)
		require.Empty(t, object.ContentType)
		require.Equal(t, newContent, [][]byte(object.CheckSums))
		require.Equal(t, int64(2), object.ContentUpdatedTime)
		require.Equal(t, uint32(4), object.LocalVirtualGroupId)
		require.Equal(t, "object", object.ObjectName)
		require.Equal(t, common.HexToAddress(alice), object.Creator)
		require.Equal(t, "150000", bucket.StorageSize.String())
		require.Equal(t, "150000", bucket.ChargeSize.String())
	})

	t.Run("to an empty object", func(t *testing.T) {
		index, rows := newIndex(t)
		require.NoError(t, index.indexBlock(t, append(created, seal(3, oldContent))...))
		require.NoError(t, index.indexBlock(t, start(0)))
		object, bucket := rows()
		require.False(t, object.IsUpdating)
		require.Equal(t, int64(1), object.Version)
		require.Zero(t, object.PayloadSize)
		require.Zero(t, object.LocalVirtualGroupId)
		require.Equal(t, newContent, [][]byte(object.CheckSums))
		require.Equal(t, common.HexToAddress(bob), object.Updater)
		require.Equal(t, int64(2), object.ContentUpdatedTime)
		require.Equal(t, storagetypes.OBJECT_STATUS_SEALED.String(), object.Status)
		require.Equal(t, "0", bucket.StorageSize.String())
		require.Equal(t, "128000", bucket.ChargeSize.String())

		require.NoError(t, index.indexBlock(t, &storagetypes.EventDeleteObject{BucketName: "bucket", ObjectName: "object", ObjectId: id}))
		object, bucket = rows()
		require.True(t, object.Removed)
		require.Equal(t, "0", bucket.ChargeSize.String())
	})

	t.Run("of an object from the same block", func(t *testing.T) {
		index, rows := newIndex(t)
		require.NoError(t, index.indexBlock(t, append(created, seal(3, oldContent), start(5))...))
		object, _ := rows()
		require.True(t, object.IsUpdating)
	})

	t.Run("of an object that is not in the index", func(t *testing.T) {
		index, rows := newIndex(t)
		require.NoError(t, index.indexBlock(t, append(created, seal(3, oldContent))...))
		before, bucket := rows()
		other := start(5)
		other.ObjectId = sdkmath.NewUint(8)
		require.NoError(t, index.indexBlock(t, other))
		object, after := rows()
		require.Equal(t, before, object)
		require.Equal(t, bucket, after)
	})
}
