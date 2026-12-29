package blocksyncer

import (
	"context"
	"math/big"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/cosmos/gogoproto/proto"
	"github.com/forbole/juno/v4/common"
	"github.com/forbole/juno/v4/parser"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

func createObject(bucket, name string, id uint64) *storagetypes.EventCreateObject {
	return &storagetypes.EventCreateObject{BucketName: bucket, ObjectName: name, ObjectId: sdkmath.NewUint(id)}
}

func deleteObject(bucket, name string, id uint64) *storagetypes.EventDeleteObject {
	return &storagetypes.EventDeleteObject{BucketName: bucket, ObjectName: name, ObjectId: sdkmath.NewUint(id)}
}

// folderRows returns the names of the files and folders that have a row, a folder as "dir a/".
func (i *testIndex) folderRows(t *testing.T, bucket string) []string {
	t.Helper()
	var nodes []bsdb.SlashPrefixTreeNode
	i.rows(t, bsdb.GetPrefixesTableName(bucket), &nodes, "bucket_name = ?", bucket)
	names := []string{}
	for _, node := range nodes {
		if node.IsFolder {
			node.FullName = "dir " + node.FullName
		}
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
	require.ElementsMatch(t, []string{"dir a/", "a/x"}, index.folderRows(t, "bucket"))

	reject.ForUpdate = false
	require.NoError(t, index.indexBlock(t, reject))
	require.Empty(t, index.folderRows(t, "bucket"))
}

func TestFolderRows(t *testing.T) {
	index := newTestIndex(t, strictSQLMode, "prefix_tree")
	index.migrateTables(t)

	type block = []proto.Message
	for _, tc := range []struct {
		bucket string // the case, and the bucket it uses
		blocks []block
		want   []string
	}{
		{"nested-folders", []block{
			{createObject("nested-folders", "a/b/x", 1), createObject("nested-folders", "a/y", 2)},
			{deleteObject("nested-folders", "a/b/x", 1)},
		}, []string{"dir a/", "a/y"}},
		{"last-file", []block{
			{createObject("last-file", "a/b/x", 1)},
			{deleteObject("last-file", "a/b/x", 1)},
		}, nil},
		{"same-folder-in-another-bucket", []block{
			{createObject("another-bucket", "a/x", 1), createObject("same-folder-in-another-bucket", "a/x", 2)},
			{deleteObject("another-bucket", "a/x", 1)},
		}, []string{"dir a/", "a/x"}},
		{"deleted-and-created-again", []block{
			{createObject("deleted-and-created-again", "a/x", 1)},
			{deleteObject("deleted-and-created-again", "a/x", 1), createObject("deleted-and-created-again", "a/x", 2)},
		}, []string{"dir a/", "a/x"}},
		{"replaced-in-one-block", []block{
			{createObject("replaced-in-one-block", "a/x", 1)},
			{createObject("replaced-in-one-block", "a/y", 2), deleteObject("replaced-in-one-block", "a/x", 1)},
		}, []string{"dir a/", "a/y"}},
		{"new-folder-in-one-block", []block{
			{createObject("new-folder-in-one-block", "a/x", 1), createObject("new-folder-in-one-block", "a/y", 2), deleteObject("new-folder-in-one-block", "a/x", 1)},
		}, []string{"dir a/", "a/y"}},
		{"names-in-another-case", []block{
			{createObject("names-in-another-case", "a/x", 1), createObject("names-in-another-case", "A/x", 2), createObject("names-in-another-case", "A/X", 3)},
			{deleteObject("names-in-another-case", "a/x", 1), deleteObject("names-in-another-case", "A/X", 3)},
		}, []string{"dir A/", "A/x"}},
		{"name-ends-with-a-slash", []block{
			{createObject("name-ends-with-a-slash", "a/", 1), createObject("name-ends-with-a-slash", "a/x", 2)},
			{deleteObject("name-ends-with-a-slash", "a/x", 2)},
		}, []string{"dir a/", "a/"}},
		{"name-starts-with-a-slash", []block{
			{createObject("name-starts-with-a-slash", "/x", 1), createObject("name-starts-with-a-slash", "/a/x", 2)},
			{deleteObject("name-starts-with-a-slash", "/x", 1)},
			{deleteObject("name-starts-with-a-slash", "/a/x", 2)},
		}, nil},
	} {
		t.Run(tc.bucket, func(t *testing.T) {
			for _, events := range tc.blocks {
				require.NoError(t, index.indexBlock(t, events...))
			}
			require.ElementsMatch(t, tc.want, index.folderRows(t, tc.bucket))
		})
	}
}

func TestFolderRowsOfARepeatedBlock(t *testing.T) {
	index := newTestIndex(t, strictSQLMode, "prefix_tree")
	index.migrateTables(t)

	require.NoError(t, index.db.Db.Exec("RENAME TABLE epoch TO epoch_away").Error)
	require.Error(t, index.indexBlock(t, createObject("bucket", "a/x", 1)))
	require.Empty(t, index.folderRows(t, "bucket"))

	require.NoError(t, index.db.Db.Exec("RENAME TABLE epoch_away TO epoch").Error)
	require.NoError(t, index.Process(uint64(index.height)))
	require.ElementsMatch(t, []string{"dir a/", "a/x"}, index.folderRows(t, "bucket"))
}

func TestSyncFolderRows(t *testing.T) {
	index := newTestIndex(t, strictSQLMode, "bucket", "object", "prefix_tree")
	index.migrateTables(t)
	require.NoError(t, index.indexBlock(t,
		createObject("bucket", "a/b/x", 1), createObject("bucket", "a/y", 2), createObject("bucket", "A/y", 3),
		createObject("bucket", "c/z", 4), deleteObject("bucket", "c/z", 4),
	))
	want := []string{"dir a/", "dir a/b/", "a/b/x", "a/y", "dir A/", "A/y"}
	require.ElementsMatch(t, want, index.folderRows(t, "bucket"))

	// rows that differ from the objects
	table := index.db.Db.Table(bsdb.GetPrefixesTableName("bucket")).Session(&gorm.Session{})
	require.NoError(t, table.Where("path_name IN ('a/', '/')").Delete(&bsdb.SlashPrefixTreeNode{}).Error)
	object := func(id int64) common.Hash { return common.BigToHash(big.NewInt(id)) }
	require.NoError(t, table.Create([]*bsdb.SlashPrefixTreeNode{
		// empty folders
		{BucketName: "bucket", IsFolder: true, PathName: "/", FullName: "c/", Name: "c/"},
		{BucketName: "bucket", IsFolder: true, PathName: "c/", FullName: "c/d/", Name: "d/"},
		{BucketName: "bucket", IsFolder: true, PathName: "c/d/", FullName: "c/d/e/", Name: "e/"},
		// two rows of one name
		{BucketName: "bucket", IsFolder: true, PathName: "/", FullName: "a/", Name: "a/"},
		{BucketName: "bucket", IsFolder: true, PathName: "/", FullName: "a/", Name: "a/"},
		{BucketName: "bucket", IsObject: true, PathName: "a/b/", FullName: "a/b/x", Name: "x", ObjectID: object(1), ObjectName: "a/b/x"},
		// files of an object that is deleted or not in the index
		{BucketName: "bucket", IsObject: true, PathName: "c/", FullName: "c/z", Name: "z", ObjectID: object(4), ObjectName: "c/z"},
		{BucketName: "bucket", IsObject: true, PathName: "a/", FullName: "a/y", Name: "y", ObjectID: object(5), ObjectName: "a/y"},
	}).Error)

	syncer := &BlockSyncerModular{parserCtx: &parser.Context{Database: index.DB}}
	require.NoError(t, syncer.syncFolderRows(context.Background()))
	require.ElementsMatch(t, want, index.folderRows(t, "bucket"))
	var files []bsdb.SlashPrefixTreeNode
	require.NoError(t, table.Where("full_name = 'a/y' AND is_object").Find(&files).Error)
	ids := map[string]common.Hash{}
	for _, file := range files {
		ids[file.FullName] = file.ObjectID
	}
	require.Equal(t, map[string]common.Hash{"a/y": object(2), "A/y": object(3)}, ids)

	require.NoError(t, table.Where("full_name = 'a/y'").Delete(&bsdb.SlashPrefixTreeNode{}).Error)
	require.NoError(t, syncer.syncFolderRows(context.Background()))
	require.Len(t, index.folderRows(t, "bucket"), len(want)-2, "the step runs once")
}
