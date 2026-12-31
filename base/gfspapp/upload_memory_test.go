package gfspapp

import (
	"context"
	"io"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
)

func TestBufferOfAnOpenUpload(t *testing.T) {
	const open = 20
	heap := func() int64 {
		var stats runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&stats)
		return int64(stats.HeapAlloc)
	}
	for name, upload := range uploads {
		t.Run(name, func(t *testing.T) {
			received := make(chan struct{}, open)
			var clients []*gfspclient.GfSpClient
			for range open {
				clients = append(clients, newUploadServer(t, register, func(ctx context.Context, payload io.Reader) error {
					_, _ = payload.Read(make([]byte, 1))
					received <- struct{}{}
					<-ctx.Done()
					return ctx.Err()
				}))
			}
			before := heap()
			for _, client := range clients {
				body, w := io.Pipe()
				t.Cleanup(func() { _ = w.Close() })
				go func() { _ = upload(t.Context(), client, body) }()
				_, _ = w.Write([]byte("x"))
			}
			for range open {
				waitFor(t, received, "the uploader did not get the payload")
			}
			require.Less(t, (heap()-before)/open, int64(1<<20))
		})
	}
}
