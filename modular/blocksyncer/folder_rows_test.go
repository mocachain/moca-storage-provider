package blocksyncer

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"

	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

func createObject(bucket, name string, id uint64) *storagetypes.EventCreateObject {
	return &storagetypes.EventCreateObject{BucketName: bucket, ObjectName: name, ObjectId: sdkmath.NewUint(id)}
}

// folderRows returns the full names of the file and folder rows of a bucket. A folder row ends with "/".
func (i *testIndex) folderRows(t *testing.T, bucket string) []string {
	t.Helper()
	var nodes []bsdb.SlashPrefixTreeNode
	i.rows(t, bsdb.GetPrefixesTableName(bucket), &nodes, "bucket_name = ?", bucket)
	names := []string{}
	for _, node := range nodes {
		names = append(names, node.FullName)
	}
	return names
}

func TestFolderRowsOfARejectedObject(t *testing.T) {
	index := newTestIndex(t, strictSQLMode, "prefix_tree")
	index.migrateTables(t)
	reject := &storagetypes.EventRejectSealObject{BucketName: "bucket", ObjectName: "a/x", ObjectId: sdkmath.NewUint(1), ForUpdate: true}

	require.NoError(t, index.indexBlock(t, createObject("bucket", "a/x", 1)))
	require.NoError(t, index.indexBlock(t, reject))
	require.ElementsMatch(t, []string{"a/", "a/x"}, index.folderRows(t, "bucket"))

	reject.ForUpdate = false
	require.NoError(t, index.indexBlock(t, reject))
	require.Empty(t, index.folderRows(t, "bucket"))
}
