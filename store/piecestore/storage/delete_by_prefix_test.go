package storage

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/aliyun/aliyun-oss-go-sdk/oss"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bucketServer serves the list and delete requests of S3 and OSS for one bucket of 1-byte objects.
type bucketServer struct {
	keys     map[string]bool
	locked   string // key that cannot be deleted
	requests int
}

type xmlKey struct {
	Key  string
	Size int64 `xml:",omitempty"`
}

func (b *bucketServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.requests++
	if b.requests > 20 {
		http.Error(w, "too many requests", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet {
		query := r.URL.Query()
		limit, _ := strconv.Atoi(query.Get("max-keys"))
		var page struct {
			XMLName  xml.Name `xml:"ListBucketResult"`
			Contents []xmlKey
		}
		for key := range b.keys {
			if strings.HasPrefix(key, query.Get("prefix")) && key > query.Get("marker") {
				page.Contents = append(page.Contents, xmlKey{Key: key, Size: 1})
			}
		}
		sort.Slice(page.Contents, func(i, j int) bool { return page.Contents[i].Key < page.Contents[j].Key })
		page.Contents = page.Contents[:min(limit, len(page.Contents))]
		_ = xml.NewEncoder(w).Encode(page)
		return
	}

	var request struct {
		Object []xmlKey
	}
	if err := xml.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Object) > 1000 {
		http.Error(w, "<Error><Code>MalformedXML</Code></Error>", http.StatusBadRequest)
		return
	}
	var result struct {
		XMLName xml.Name `xml:"DeleteResult"`
		Deleted []xmlKey
		Error   []xmlKey
	}
	for _, object := range request.Object {
		if object.Key == b.locked {
			result.Error = append(result.Error, object)
			continue
		}
		delete(b.keys, object.Key)
		result.Deleted = append(result.Deleted, object)
	}
	_ = xml.NewEncoder(w).Encode(result)
}

// newBucketStore returns a store of the given type whose bucket holds 2500 objects under "s1_" and one under "s10_".
func newBucketStore(t *testing.T, storeType string) (*bucketServer, ObjectStorage) {
	bucket := &bucketServer{keys: map[string]bool{"s10_s0": true}}
	for i := 0; i < 2500; i++ {
		bucket.keys[fmt.Sprintf("s1_s%d", i)] = true
	}
	server := httptest.NewServer(bucket)
	t.Cleanup(server.Close)

	if storeType == OSSStore {
		client, err := oss.New(server.URL, mockAccessKey, mockSecretKey)
		require.NoError(t, err)
		ossBucket, err := client.Bucket("pieces")
		require.NoError(t, err)
		return bucket, &ossStore{client: client, bucket: ossBucket}
	}
	for _, env := range []string{AWSAccessKey, AWSSecretKey, MinioAccessKey, MinioSecretKey, B2AccessKey, B2SecretKey} {
		t.Setenv(env, mockAccessKey)
	}
	store, err := NewObjectStorage(ObjectStorageConfig{
		Storage: storeType, BucketURL: server.URL + "/pieces", IAMType: AKSKIAMType,
	})
	require.NoError(t, err)
	return bucket, store
}

func TestDeleteObjectsByPrefix(t *testing.T) {
	for _, storeType := range []string{S3Store, MinioStore, B2Store, LdfsStore, OSSStore} {
		t.Run(storeType, func(t *testing.T) {
			bucket, store := newBucketStore(t, storeType)
			size, err := store.DeleteObjectsByPrefix(context.Background(), "s1_")
			assert.NoError(t, err)
			assert.Equal(t, uint64(2500), size)
			assert.Equal(t, map[string]bool{"s10_s0": true}, bucket.keys)
		})
		t.Run(storeType+" with a key that cannot be deleted", func(t *testing.T) {
			bucket, store := newBucketStore(t, storeType)
			bucket.locked = "s1_s0"
			size, err := store.DeleteObjectsByPrefix(context.Background(), "s1_")
			assert.ErrorContains(t, err, "1 of 1000 objects not deleted")
			assert.Equal(t, uint64(2499), size)
			assert.Equal(t, map[string]bool{"s10_s0": true, "s1_s0": true}, bucket.keys)
		})
	}
}

func TestDeleteObjectsByPrefix_DiskStore(t *testing.T) {
	root := t.TempDir()
	store := &diskFileStore{root: root}
	require.NoError(t, os.WriteFile(filepath.Join(root, "s1_s0"), []byte("piece"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "s10_s0"), []byte("piece"), 0o600))
	// a directory that is not empty can't be removed
	require.NoError(t, os.MkdirAll(filepath.Join(root, "s1_s1", "file"), 0o700))

	size, err := store.DeleteObjectsByPrefix(context.Background(), "s1_")
	assert.ErrorContains(t, err, "s1_s1")
	assert.Equal(t, uint64(5), size)
	assert.NoFileExists(t, filepath.Join(root, "s1_s0"))
	assert.FileExists(t, filepath.Join(root, "s10_s0"))

	require.NoError(t, os.RemoveAll(filepath.Join(root, "s1_s1")))
	size, err = store.DeleteObjectsByPrefix(context.Background(), "s1_")
	assert.NoError(t, err)
	assert.Zero(t, size)
}
