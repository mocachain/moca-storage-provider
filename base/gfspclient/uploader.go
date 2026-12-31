package gfspclient

import (
	"context"
	"io"
	"time"

	"google.golang.org/grpc"

	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
)

func (s *GfSpClient) UploadObject(ctx context.Context, task coretask.UploadObjectTask, stream io.Reader,
	opts ...grpc.DialOption,
) error {
	startTime := time.Now()
	conn, connErr := s.Connection(ctx, s.uploaderEndpoint, opts...)
	if connErr != nil {
		log.CtxErrorw(ctx, "client failed to connect uploader", "error", connErr)
		return ErrRPCUnknownWithDetail("client failed to connect uploader, error: ", connErr)
	}
	sendSize := 0
	defer func() {
		_ = conn.Close()
		if task != nil {
			taskInfo := safeInfoString(func() string { return task.Info() }, "unavailable")
			log.CtxDebugw(ctx, "succeed to send payload data", "info", taskInfo,
				"send_size", sendSize)
		} else {
			log.CtxDebugw(ctx, "finished to send payload data", "send_size", sendSize)
		}
	}()
	client, err := gfspserver.NewGfSpUploadServiceClient(conn).GfSpUploadObject(ctx)
	if err != nil {
		log.CtxErrorw(ctx, "failed to new uploader stream client", "error", err)
		return ErrRPCUnknownWithDetail("failed to new uploader stream client, error: ", err)
	}
	buf := make([]byte, DefaultStreamBufSize)
	metrics.PerfPutObjectTime.WithLabelValues("client_put_object_prepare_cost").Observe(time.Since(startTime).Seconds())
	metrics.PerfPutObjectTime.WithLabelValues("client_put_object_prepare_end").Observe(time.Since(time.Unix(task.GetCreateTime(), 0)).Seconds())
	for {
		startReadFromSDK := time.Now()
		n, streamErr := stream.Read(buf)
		metrics.PerfPutObjectTime.WithLabelValues("client_put_object_read_data_cost").Observe(time.Since(startReadFromSDK).Seconds())
		metrics.PerfPutObjectTime.WithLabelValues("client_put_object_read_data_end").Observe(time.Since(time.Unix(task.GetCreateTime(), 0)).Seconds())
		sendSize += n
		if streamErr != nil && streamErr != io.EOF {
			log.CtxErrorw(ctx, "failed to read upload data stream", "error", streamErr)
			return ErrExceptionsStream
		}
		if n != 0 {
			startSendUploader := time.Now()
			err = client.Send(&gfspserver.GfSpUploadObjectRequest{
				UploadObjectTask: task.(*gfsptask.GfSpUploadObjectTask),
				Payload:          buf[0:n],
			})
			metrics.PerfPutObjectTime.WithLabelValues("client_put_object_send_cost").Observe(time.Since(startSendUploader).Seconds())
			metrics.PerfPutObjectTime.WithLabelValues("client_put_object_send_end").Observe(time.Since(time.Unix(task.GetCreateTime(), 0)).Seconds())
			if err != nil && err != io.EOF {
				log.CtxErrorw(ctx, "failed to send the upload stream data", "error", err)
				return ErrRPCUnknownWithDetail("failed to send the upload stream data, error: ", err)
			}
		}
		// Send returns io.EOF when the uploader has ended the upload
		if streamErr == io.EOF || err == io.EOF {
			startCloseClient := time.Now()
			resp, closeErr := client.CloseAndRecv()
			metrics.PerfPutObjectTime.WithLabelValues("client_put_object_send_last_cost").Observe(time.Since(startCloseClient).Seconds())
			metrics.PerfPutObjectTime.WithLabelValues("client_put_object_send_last_end").Observe(time.Since(time.Unix(task.GetCreateTime(), 0)).Seconds())
			if closeErr != nil {
				log.CtxErrorw(ctx, "failed to close upload stream", "error", closeErr)
				return ErrRPCUnknownWithDetail("failed to new uploader stream client, error: ", closeErr)
			}
			if resp.GetErr() != nil {
				return resp.GetErr()
			}
			return nil
		}
	}
}

func (s *GfSpClient) ResumableUploadObject(ctx context.Context, task coretask.ResumableUploadObjectTask, stream io.Reader,
	opts ...grpc.DialOption,
) error {
	conn, connErr := s.Connection(ctx, s.uploaderEndpoint, opts...)
	if connErr != nil {
		log.CtxErrorw(ctx, "client failed to connect uploader", "error", connErr)
		return ErrRPCUnknownWithDetail("client failed to connect uploader, error: ", connErr)
	}
	sendSize := 0
	defer func() {
		conn.Close()
		if task != nil {
			taskInfo := safeInfoString(func() string { return task.Info() }, "info unavailable")
			log.CtxDebugw(ctx, "succeed to send payload data", "info", taskInfo,
				"send_size", sendSize)
		} else {
			log.CtxDebugw(ctx, "failed to send payload data", "send_size", sendSize)
		}
	}()
	client, err := gfspserver.NewGfSpUploadServiceClient(conn).GfSpResumableUploadObject(ctx)
	if err != nil {
		log.CtxErrorw(ctx, "failed to new uploader stream client", "error", err)
		return ErrRPCUnknownWithDetail("failed to new uploader stream client, error: ", err)
	}
	buf := make([]byte, DefaultStreamBufSize)
	for {
		n, streamErr := stream.Read(buf)
		sendSize += n
		if streamErr != nil && streamErr != io.EOF {
			log.CtxErrorw(ctx, "failed to read upload data stream", "error", streamErr)
			return ErrExceptionsStream
		}
		// A completed request at the payload end has no body and only finishes the upload.
		finishOnly := streamErr == io.EOF && sendSize == 0 && task.GetCompleted() &&
			task.GetResumeOffset() == task.GetObjectInfo().GetPayloadSize()
		if n != 0 || finishOnly {
			err = client.Send(&gfspserver.GfSpResumableUploadObjectRequest{
				ResumableUploadObjectTask: task.(*gfsptask.GfSpResumableUploadObjectTask),
				Payload:                   buf[0:n],
			})
			if err != nil && err != io.EOF {
				log.CtxErrorw(ctx, "failed to send the upload stream data", "error", err)
				return ErrRPCUnknownWithDetail("failed to send the upload stream data, error: ", err)
			}
		}
		// Send returns io.EOF when the uploader has ended the upload
		if streamErr == io.EOF || err == io.EOF {
			resp, closeErr := client.CloseAndRecv()
			if closeErr != nil {
				log.CtxErrorw(ctx, "failed to close upload stream", "error", closeErr)
				return ErrRPCUnknownWithDetail("failed to close upload stream, error: ", closeErr)
			}
			if resp.GetErr() != nil {
				return resp.GetErr()
			}
			return nil
		}
	}
}
