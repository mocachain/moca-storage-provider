package storage

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aliyun/aliyun-oss-go-sdk/oss"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readerFunc calls the func at the first read of a body without bytes.
type readerFunc func()

func (f readerFunc) Read([]byte) (int, error) {
	f()
	return 0, io.EOF
}

// TestDiskFileStore_EndedContext: a write whose context ends before all bytes are there leaves the stored object as it is.
func TestDiskFileStore_EndedContext(t *testing.T) {
	root := t.TempDir()
	store := &diskFileStore{root: root}
	require.NoError(t, store.PutObject(context.Background(), "s1_s0", strings.NewReader("first")))

	ctx, cancel := context.WithCancel(context.Background())
	assert.ErrorIs(t, store.PutObject(ctx, "s1_s0", io.MultiReader(strings.NewReader("second"), readerFunc(cancel))), context.Canceled)
	assert.ErrorIs(t, store.DeleteObject(ctx, "s1_s0"), context.Canceled)

	stored, err := os.ReadFile(filepath.Join(root, "s1_s0"))
	require.NoError(t, err)
	assert.Equal(t, "first", string(stored))
	files, err := os.ReadDir(root)
	require.NoError(t, err)
	assert.Len(t, files, 1)
}

// TestOSSStore_EndedContext: a request to a server that does not answer ends with its context.
func TestOSSStore_EndedContext(t *testing.T) {
	received := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		received <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()
	client, err := oss.New(server.URL, mockAccessKey, mockSecretKey)
	require.NoError(t, err)
	bucket, err := client.Bucket("pieces")
	require.NoError(t, err)
	store := &ossStore{client: client, bucket: bucket}

	for name, request := range map[string]func(context.Context) error{
		"put":    func(ctx context.Context) error { return store.PutObject(ctx, "s1_s0", strings.NewReader("piece")) },
		"delete": func(ctx context.Context) error { return store.DeleteObject(ctx, "s1_s0") },
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				<-received
				cancel()
			}()
			assert.ErrorIs(t, request(ctx), context.Canceled)
		})
	}
}
