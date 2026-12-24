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

// GetPrefixTreesByBucketAndPathName get prefix tree node by bucket name and path name
func (db *DB) GetPrefixTreesByBucketAndPathName(ctx context.Context, bucketName, pathName string) ([]*bsdb.SlashPrefixTreeNode, error) {
	var prefixTreeNode []*bsdb.SlashPrefixTreeNode
	shardTableName := bsdb.GetPrefixesTableName(bucketName)
	err := db.Db.WithContext(ctx).Table(shardTableName).
		Where("bucket_name = ? AND path_name = ?", bucketName, pathName).Find(&prefixTreeNode).Error
	return prefixTreeNode, err
}
