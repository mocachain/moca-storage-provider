package gfspapp

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
	utilgrpc "github.com/mocachain/moca-storage-provider/util/grpc"
)

var (
	ErrUploadObjectDangling  = gfsperrors.Register(BaseCodeSpace, http.StatusBadRequest, 991101, "OoooH... request lost")
	ErrUploadExhaustResource = gfsperrors.Register(BaseCodeSpace, http.StatusBadRequest, 991102, "server overload, try again later")
	ErrExceptionsStream      = gfsperrors.Register(BaseCodeSpace, http.StatusBadRequest, 991103, "stream closed abnormally")
	ErrUploadNoPayload       = gfsperrors.Register(BaseCodeSpace, http.StatusBadRequest, 991104, "the upload request has no payload data")
)

var _ gfspserver.GfSpUploadServiceServer = &GfSpBaseApp{}

// uploadPayload reads the payload of an upload from the messages of its request stream.
type uploadPayload[M interface{ GetPayload() []byte }] struct {
	recv    func() (M, error)
	current []byte // unread payload of the last message
	size    int    // payload bytes received
}

// first receives the first message, which carries the upload task.
func (p *uploadPayload[M]) first() (M, error) {
	msg, err := p.next()
	if err == io.EOF {
		err = ErrUploadNoPayload
	}
	return msg, err
}

func (p *uploadPayload[M]) next() (M, error) {
	msg, err := p.recv()
	if err == nil {
		p.current = msg.GetPayload()
		p.size += len(p.current)
	} else if err != io.EOF {
		log.Errorw("failed to receive upload stream data", "error", err)
		err = ErrExceptionsStream
	}
	return msg, err
}

// Read implements io.Reader. It returns io.EOF when the client has sent everything.
func (p *uploadPayload[M]) Read(b []byte) (int, error) {
	for len(p.current) == 0 {
		if _, err := p.next(); err != nil {
			return 0, err
		}
	}
	n := copy(b, p.current)
	p.current = p.current[n:]
	return n, nil
}

func (g *GfSpBaseApp) GfSpUploadObject(stream gfspserver.GfSpUploadService_GfSpUploadObjectServer) (err error) {
	var (
		span    rcmgr.ResourceScopeSpan
		task    *gfsptask.GfSpUploadObjectTask
		resp    = &gfspserver.GfSpUploadObjectResponse{}
		payload = &uploadPayload[*gfspserver.GfSpUploadObjectRequest]{recv: stream.Recv}
		ctx     = stream.Context()
	)
	startTime := time.Now()
	defer func() {
		if span != nil {
			span.Done()
		}
		if task != nil {
			g.uploader.PostUploadObject(ctx, task)
			log.CtxDebugw(ctx, "finished to receive object stream data", "info", task.Info(),
				"receive_size", payload.size, "error", err)
		} else {
			log.CtxDebugw(ctx, "finished to receive object stream data", "receive_size", payload.size,
				"error", err)
		}
		if err != nil {
			resp.Err = gfsperrors.MakeGfSpError(err)
			metrics.ReqCounter.WithLabelValues(UploaderFailurePutObject).Inc()
			metrics.ReqTime.WithLabelValues(UploaderFailurePutObject).Observe(time.Since(startTime).Seconds())
		} else {
			metrics.ReqCounter.WithLabelValues(UploaderSuccessPutObject).Inc()
			metrics.ReqTime.WithLabelValues(UploaderSuccessPutObject).Observe(time.Since(startTime).Seconds())
		}

		if closeErr := stream.SendAndClose(resp); closeErr != nil {
			log.CtxErrorw(ctx, "failed to close upload object stream", "error", closeErr)
		}
	}()
	defer utilgrpc.FailOnPanic(&err, ErrExceptionsStream)

	req, err := payload.first()
	if err != nil {
		log.CtxErrorw(ctx, "failed to receive object", "error", err)
		return err
	}
	task = req.GetUploadObjectTask()
	if task == nil {
		log.CtxError(ctx, "[BUG] failed to receive object, upload task pointer dangling!!!")
		return ErrUploadObjectDangling
	}
	ctx = log.WithValue(ctx, log.CtxKeyTask, task.Key().String())
	span, err = g.uploader.ReserveResource(ctx, task.EstimateLimit().ScopeStat())
	if err != nil {
		log.CtxErrorw(ctx, "failed to reserve resource", "error", err)
		return ErrUploadExhaustResource
	}
	// a registered task always reaches the handler, which reports how it ended
	err = g.uploader.PreUploadObject(context.WithoutCancel(ctx), task)
	task.AppendLog(fmt.Sprintf("uploader-prepare-upload-task-cost:%d", time.Now().UnixMilli()-startTime.UnixMilli()))
	if err != nil {
		log.CtxErrorw(ctx, "failed to pre upload object", "error", err)
		return err
	}
	err = g.uploader.HandleUploadObjectTask(ctx, task, payload)
	if err != nil {
		log.CtxErrorw(ctx, "failed to upload object data", "error", err)
		return err
	}
	log.CtxDebug(ctx, "succeed to upload object")
	return nil
}

func (g *GfSpBaseApp) GfSpResumableUploadObject(stream gfspserver.GfSpUploadService_GfSpResumableUploadObjectServer) (err error) {
	var (
		span    rcmgr.ResourceScopeSpan
		task    *gfsptask.GfSpResumableUploadObjectTask
		resp    = &gfspserver.GfSpResumableUploadObjectResponse{}
		payload = &uploadPayload[*gfspserver.GfSpResumableUploadObjectRequest]{recv: stream.Recv}
		ctx     = stream.Context()
	)
	defer func() {
		if span != nil {
			span.Done()
		}
		if task != nil {
			g.uploader.PostResumableUploadObject(ctx, task)
			log.CtxDebugw(ctx, "finished to receive object stream data", "info", task.Info(),
				"receive_size", payload.size, "error", err)
		} else {
			log.CtxDebugw(ctx, "finished to receive object stream data", "receive_size", payload.size,
				"error", err)
		}
		if err != nil {
			resp.Err = gfsperrors.MakeGfSpError(err)
		}

		if closeErr := stream.SendAndClose(resp); closeErr != nil {
			log.CtxErrorw(ctx, "failed to close upload object stream", "error", closeErr)
		}
	}()
	defer utilgrpc.FailOnPanic(&err, ErrExceptionsStream)

	req, err := payload.first()
	if err != nil {
		log.CtxErrorw(ctx, "failed to receive object", "error", err)
		return err
	}
	task = req.GetResumableUploadObjectTask()
	if task == nil {
		log.CtxError(ctx, "[BUG] failed to receive resumable object, upload task pointer dangling!!!")
		return ErrUploadObjectDangling
	}
	ctx = log.WithValue(ctx, log.CtxKeyTask, task.Key().String())
	span, err = g.uploader.ReserveResource(ctx, task.EstimateLimit().ScopeStat())
	if err != nil {
		log.CtxErrorw(ctx, "failed to reserve resource", "error", err)
		return ErrUploadExhaustResource
	}
	// a registered task always reaches the handler, which reports how it ended
	err = g.uploader.PreResumableUploadObject(context.WithoutCancel(ctx), task)
	if err != nil {
		log.CtxErrorw(ctx, "failed to pre resumable upload object", "error", err)
		return err
	}
	err = g.uploader.HandleResumableUploadObjectTask(ctx, task, payload)
	if err != nil {
		log.CtxErrorw(ctx, "failed to resumable upload object data", "error", err)
		return err
	}
	log.CtxDebug(ctx, "succeed to resumable upload object")
	return nil
}

// gRPCUploadStream for mock use
// Note: gRPCUploadStream interface is forbidden to be used in non-UT code
//
// nolint:unused
//
//go:generate mockgen -source=./upload_server.go -destination=./upload_server_mock.go -package=gfspapp
type gRPCUploadStream interface {
	gfspserver.GfSpUploadService_GfSpUploadObjectServer
}

// gRPCResumableUploadStream for mock use
// Note: gRPCResumableUploadStream interface is forbidden to be used in non-UT code
//
// nolint:unused
type gRPCResumableUploadStream interface {
	gfspserver.GfSpUploadService_GfSpResumableUploadObjectServer
}
