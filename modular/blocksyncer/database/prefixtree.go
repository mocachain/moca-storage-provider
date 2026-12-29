package database

import (
	"context"
	"fmt"

	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

// prefixTreeNodeByName finds the row of a node. It compares the name twice: through the index, and
// byte by byte, because the collation of the column may treat "A/" and "a/" as the same name.
const prefixTreeNodeByName = "bucket_name = ? AND full_name = ? AND CAST(full_name AS BINARY) = ? AND is_object = ?"

// CreatePrefixTreeNode adds the row of a file or folder if it does not exist.
func (db *DB) CreatePrefixTreeNode(ctx context.Context, node *bsdb.SlashPrefixTreeNode) (string, []interface{}) {
	sql := `INSERT INTO %[1]s (path_name, full_name, name, is_object, is_folder, bucket_name, object_id, object_name) SELECT ?, ?, ?, ?, ?, ?, ?, ? FROM DUAL WHERE NOT EXISTS (SELECT 1 FROM %[1]s WHERE ` + prefixTreeNodeByName + `)`
	vars := []interface{}{node.PathName, node.FullName, node.Name, node.IsObject, node.IsFolder, node.BucketName, node.ObjectID, node.ObjectName}
	vars = append(vars, node.BucketName, node.FullName, node.FullName, node.IsObject)
	return fmt.Sprintf(sql, bsdb.GetPrefixesTableName(node.BucketName)), vars
}

// DeletePrefixTreeNode deletes the row of a file, or the row of a folder if nothing is left in it.
func (db *DB) DeletePrefixTreeNode(ctx context.Context, node *bsdb.SlashPrefixTreeNode) (string, []interface{}) {
	sql := `DELETE FROM %[1]s WHERE ` + prefixTreeNodeByName
	vars := []interface{}{node.BucketName, node.FullName, node.FullName, node.IsObject}
	if node.IsFolder {
		// MySQL reads the table it deletes from only through a derived table, and LIMIT keeps it from being merged.
		// The folder "/" is listed in the root, which is its own path.
		sql += ` AND NOT EXISTS (SELECT 1 FROM (SELECT 1 FROM %[1]s WHERE bucket_name = ? AND path_name = ? AND CAST(path_name AS BINARY) = ? AND (is_object OR full_name <> '/') LIMIT 1) AS content)`
		vars = append(vars, node.BucketName, node.FullName, node.FullName)
	}
	return fmt.Sprintf(sql, bsdb.GetPrefixesTableName(node.BucketName)), vars
}

// DeleteFilesWithoutObject deletes the file rows of a shard whose object is not in the index.
func (db *DB) DeleteFilesWithoutObject(ctx context.Context, shard int) error {
	sql := `DELETE file FROM %s AS file LEFT JOIN %s AS object ON object.object_id = file.object_id AND NOT object.removed
		WHERE file.is_object AND object.object_id IS NULL`
	return db.Db.WithContext(ctx).Exec(fmt.Sprintf(sql, bsdb.GetPrefixesTableNameByShardNumber(shard), bsdb.GetObjectsTableNameByShardNumber(shard))).Error
}

// DeleteRepeatedNodes keeps one row of each file and folder of a shard, the first one.
func (db *DB) DeleteRepeatedNodes(ctx context.Context, shard int) error {
	sql := `DELETE node FROM %[1]s AS node LEFT JOIN
		(SELECT MIN(id) AS id FROM %[1]s GROUP BY bucket_name, CAST(full_name AS BINARY), is_object) AS first ON first.id = node.id
		WHERE first.id IS NULL`
	return db.Db.WithContext(ctx).Exec(fmt.Sprintf(sql, bsdb.GetPrefixesTableNameByShardNumber(shard))).Error
}

// DeleteEmptyFolders deletes the folders of a shard in which nothing is left. Each run deletes the innermost
// ones, until there are none.
func (db *DB) DeleteEmptyFolders(ctx context.Context, shard int) error {
	// the folder "/" is listed in the root, which is its own path
	sql := `DELETE folder FROM %[1]s AS folder LEFT JOIN %[1]s AS content FORCE INDEX (idx_bucket_path)
		ON content.bucket_name = folder.bucket_name AND content.path_name = folder.full_name
		AND CAST(content.path_name AS BINARY) = CAST(folder.full_name AS BINARY) AND (content.is_object OR content.full_name <> '/')
		WHERE folder.is_folder AND content.id IS NULL`
	for {
		res := db.Db.WithContext(ctx).Exec(fmt.Sprintf(sql, bsdb.GetPrefixesTableNameByShardNumber(shard)))
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
	}
}
