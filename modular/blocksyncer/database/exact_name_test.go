package database_test

import (
	"cmp"
	"context"
	"os"
	"testing"

	"github.com/forbole/juno/v4/common"
	junodatabase "github.com/forbole/juno/v4/database"
	junomysql "github.com/forbole/juno/v4/database/mysql"
	"github.com/forbole/juno/v4/models"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/database"
	"github.com/mocachain/moca-storage-provider/modular/blocksyncer/test"
	"github.com/mocachain/moca-storage-provider/store/bsdb"
	"github.com/mocachain/moca-storage-provider/store/config"
)

const (
	bucket = "test-bucket"
	upper  = "photos/A.jpg"
	lower  = "photos/a.jpg"
	folder = "PHOTOS/a.jpg"
	accent = "photos/á.jpg"
)

// newNameTestDB returns the reader and the writer of a new database with the default collation of
// MySQL 8.0, which ignores case and accents. It holds four objects whose names it takes for equal.
func newNameTestDB(t *testing.T) (*bsdb.BsDBImpl, *database.DB) {
	t.Helper()
	cfg := &gfspconfig.GfSpConfig{BsDB: config.SQLDBConfig{
		User:    cmp.Or(os.Getenv("BLOCKSYNCER_TEST_DB_USER"), "root"),
		Passwd:  cmp.Or(os.Getenv("BLOCKSYNCER_TEST_DB_PASSWORD"), "root"),
		Address: cmp.Or(os.Getenv("BLOCKSYNCER_TEST_DB_ADDRESS"), "127.0.0.1:3306"),
	}}
	cfg.BsDB.Database = test.CreateDatabase(t, cfg.BsDB.User, cfg.BsDB.Passwd, cfg.BsDB.Address, "names")
	reader, err := bsdb.NewBsDB(cfg)
	require.NoError(t, err)
	db, err := bsdb.InitDB(&cfg.BsDB)
	require.NoError(t, err)
	require.NoError(t, db.Exec("ALTER DATABASE CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci").Error)

	objects, prefixes := bsdb.GetObjectsTableName(bucket), bsdb.GetPrefixesTableName(bucket)
	require.NoError(t, db.Table(objects).AutoMigrate(&models.Object{}))
	require.NoError(t, db.Table(prefixes).AutoMigrate(&bsdb.SlashPrefixTreeNode{}))
	require.NoError(t, db.AutoMigrate(&models.Bucket{}, &models.Group{}))
	for i, name := range []string{upper, lower, folder, accent} {
		id := common.Hash{31: byte(i + 1)}
		require.NoError(t, db.Table(objects).Create(&models.Object{BucketName: bucket, ObjectName: name, ObjectID: id}).Error)
		require.NoError(t, db.Table(prefixes).Create(&bsdb.SlashPrefixTreeNode{
			BucketName: bucket, PathName: name[:7], FullName: name, Name: name[7:], IsObject: true, ObjectID: id, ObjectName: name,
		}).Error)
	}
	return reader, &database.DB{Database: &junomysql.Database{Impl: junodatabase.Impl{Db: db}}}
}

func TestObjectLookupsByExactName(t *testing.T) {
	reader, _ := newNameTestDB(t)

	for _, name := range []string{upper, lower, folder, accent} {
		object, err := reader.GetObjectByName(name, bucket, true)
		require.NoError(t, err)
		require.Equal(t, name, object.ObjectName)
	}
	_, err := reader.GetObjectByName("photos/à.jpg", bucket, true)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	for prefix, want := range map[string][]string{"photos/": {upper, lower, accent}, "photos/a": {lower}, "photos/á": {accent}, "PHOTOS/": {folder}, "photos/_": nil} {
		for _, delimiter := range []string{"", "/"} {
			results, err := reader.ListObjectsByBucketName(bucket, "", prefix, delimiter, 10, false, true)
			require.NoError(t, err)
			var names []string
			for _, result := range results {
				names = append(names, result.ObjectName)
			}
			require.ElementsMatch(t, want, names, "prefix %q, delimiter %q", prefix, delimiter)
		}
	}
}

func TestIndexUpdatesByExactName(t *testing.T) {
	ctx := context.Background()
	reader, db := newNameTestDB(t)
	run := func(sql string, vars []interface{}) {
		t.Helper()
		require.NoError(t, db.Db.Exec(sql, vars...).Error)
	}

	run(db.UpdateObjectByBucketNameAndObjectNameToSQL(ctx, &models.Object{BucketName: bucket, ObjectName: lower, UpdateAt: 7}))
	for name, want := range map[string]int64{upper: 0, lower: 7, folder: 0, accent: 0} {
		object, err := reader.GetObjectByName(name, bucket, true)
		require.NoError(t, err)
		require.Equal(t, want, object.UpdateAt, name)
	}

	for i, name := range []string{"Group", "group"} {
		require.NoError(t, db.Db.Create(&models.Group{GroupID: common.Hash{byte(i)}, GroupName: name}).Error)
	}
	run(db.UpdateGroupByOwnerAndNameToSQL(ctx, &models.Group{GroupName: "group", UpdateAt: 7}))
	var updated []string
	require.NoError(t, db.Db.Table("groups").Where("update_at = 7").Pluck("group_name", &updated).Error)
	require.Equal(t, []string{"group"}, updated)

	prefixes := func(column, name string) (count int64) {
		t.Helper()
		require.NoError(t, db.Db.Table(bsdb.GetPrefixesTableName(bucket)).Where(bsdb.ExactName(column, name)).Count(&count).Error)
		return count
	}
	run(db.DeletePrefixTreeNode(ctx, &bsdb.SlashPrefixTreeNode{BucketName: bucket, FullName: lower, IsObject: true}))
	for path, want := range map[string]int64{"photos/": 2, "PHOTOS/": 1, "Photos/": 0} {
		require.Equal(t, want, prefixes("path_name", path), path)
	}

	for _, name := range []string{"photos/", "PHOTOS/", "photos/"} {
		run(db.CreatePrefixTreeNode(ctx, &bsdb.SlashPrefixTreeNode{BucketName: bucket, FullName: name, IsFolder: true}))
	}
	for name, want := range map[string]int64{"photos/": 1, "PHOTOS/": 1, "Photos/": 0} {
		require.Equal(t, want, prefixes("full_name", name), name)
	}
}
