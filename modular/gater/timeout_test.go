package gater

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testTimeout = 400 * time.Millisecond
	// testLimit is far above the timeouts of the test server.
	testLimit = 10 * time.Second
	bodyPart  = 64 * 1024
)

// dialServer starts the server of a gateway with short timeouts and connects to it.
func dialServer(t *testing.T, handler http.HandlerFunc) (net.Conn, *bufio.Reader) {
	t.Helper()
	g := &GateModular{readHeaderTimeout: testTimeout, transferTimeout: testTimeout, idleTimeout: testLimit}
	server := g.newHTTPServer(handler)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	conn, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(testLimit)))
	return conn, bufio.NewReader(conn)
}

func TestServer_ClosesAConnectionWithSlowHeaders(t *testing.T) {
	conn, reader := dialServer(t, func(http.ResponseWriter, *http.Request) {})
	_, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: a\r\n")
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, reader)
	assert.NoError(t, err, "the server has to close the connection before the client gives up")
}

func TestServer_Upload(t *testing.T) {
	const parts = 10
	for name, tt := range map[string]struct {
		part     int
		pause    time.Duration
		complete bool
	}{
		"slow but moving":      {bodyPart, testTimeout / 5, true},
		"stalled":              {bodyPart, testLimit, false},
		"a few bytes per part": {1, testTimeout / 5, false},
	} {
		t.Run(name, func(t *testing.T) {
			result := make(chan error, 1)
			conn, _ := dialServer(t, func(_ http.ResponseWriter, r *http.Request) {
				_, err := io.Copy(io.Discard, r.Body)
				result <- err
			})
			go func() {
				_, _ = fmt.Fprintf(conn, "PUT / HTTP/1.1\r\nHost: a\r\nContent-Length: %d\r\n\r\n", parts*tt.part)
				for range parts {
					if _, err := io.WriteString(conn, strings.Repeat("x", tt.part)); err != nil {
						return
					}
					time.Sleep(tt.pause)
				}
			}()
			select {
			case err := <-result:
				assert.Equal(t, tt.complete, err == nil, "%v", err)
			case <-time.After(testLimit / 2):
				t.Fatal("the upload is still open")
			}
		})
	}
}

func TestServer_Download(t *testing.T) {
	const (
		size  = 32 * 1024 * 1024
		parts = 16
	)
	for name, moving := range map[string]bool{"slow but moving": true, "stalled": false} {
		t.Run(name, func(t *testing.T) {
			result := make(chan error, 1)
			conn, reader := dialServer(t, func(w http.ResponseWriter, _ *http.Request) {
				_, err := w.Write(make([]byte, size))
				result <- err
			})
			_, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: a\r\n\r\n")
			require.NoError(t, err)
			for i := 0; moving && i < parts; i++ {
				_, err = io.CopyN(io.Discard, reader, size/parts)
				require.NoError(t, err)
				time.Sleep(testTimeout / 5)
			}
			select {
			case err := <-result:
				assert.Equal(t, moving, err == nil, "%v", err)
			case <-time.After(testLimit / 2):
				t.Fatal("the download is still open")
			}
		})
	}
}

// TestServer_SlowHandler checks that the time of the handler and the time between two requests of a
// connection do not count.
func TestServer_SlowHandler(t *testing.T) {
	conn, reader := dialServer(t, func(w http.ResponseWriter, r *http.Request) {
		for range 2 {
			time.Sleep(testTimeout * 5 / 4)
			_, err := io.CopyN(io.Discard, r.Body, bodyPart)
			assert.NoError(t, err)
		}
		time.Sleep(testTimeout * 5 / 4)
		w.WriteHeader(http.StatusAccepted)
	})
	for range 2 {
		_, err := fmt.Fprintf(conn, "PUT / HTTP/1.1\r\nHost: a\r\nContent-Length: %d\r\n\r\n%s", 2*bodyPart, strings.Repeat("x", 2*bodyPart))
		require.NoError(t, err)
		resp, err := http.ReadResponse(reader, nil)
		require.NoError(t, err)
		assert.Equal(t, http.StatusAccepted, resp.StatusCode)
		time.Sleep(testTimeout * 5 / 4)
	}
}
