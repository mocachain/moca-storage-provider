package http

import (
	"io"
	"net/http"
	"time"
)

// transferUnit is the part of a body that has to pass within the transfer timeout.
const transferUnit = 64 * 1024

// TransferTimeout returns a middleware that ends a request when its client takes longer than the
// timeout to send or to receive a transferUnit of the body. The time of the handler does not count.
func TransferTimeout(timeout time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn := http.NewResponseController(w)
			_ = conn.SetWriteDeadline(time.Time{})
			if r.Body != http.NoBody {
				_ = conn.SetReadDeadline(time.Now().Add(timeout))
				r.Body = &timedBody{ReadCloser: r.Body, conn: conn, timeout: timeout, left: timeout}
			}
			next.ServeHTTP(&timedWriter{ResponseWriter: w, conn: conn, timeout: timeout}, r)
			// the server writes the rest of the reply after the handler
			_ = conn.SetWriteDeadline(time.Now().Add(timeout))
		})
	}
}

type timedBody struct {
	io.ReadCloser
	conn    *http.ResponseController
	timeout time.Duration
	// left is the time that the client still has for the current transferUnit.
	left     time.Duration
	received int
}

func (b *timedBody) Read(p []byte) (int, error) {
	start := time.Now()
	_ = b.conn.SetReadDeadline(start.Add(b.left))
	n, err := b.ReadCloser.Read(p)
	b.left -= time.Since(start)
	if b.received += n; b.received >= transferUnit {
		b.received, b.left = 0, b.timeout
	}
	if err == io.EOF {
		// the server keeps reading to notice a closed connection
		_ = b.conn.SetReadDeadline(time.Time{})
	}
	return n, err
}

type timedWriter struct {
	http.ResponseWriter
	conn    *http.ResponseController
	timeout time.Duration
}

func (w *timedWriter) Write(p []byte) (int, error) {
	written := 0
	for {
		_ = w.conn.SetWriteDeadline(time.Now().Add(w.timeout))
		n, err := w.ResponseWriter.Write(p[written:min(written+transferUnit, len(p))])
		written += n
		if err != nil || written == len(p) {
			return written, err
		}
	}
}
