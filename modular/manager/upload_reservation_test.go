package manager

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	"github.com/mocachain/moca-common/go/hash"
	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	coremodule "github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	"github.com/mocachain/moca-storage-provider/modular/uploader"
	"github.com/mocachain/moca-storage-provider/store/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

const uploadPayload = "aaaaaaaabbbbbbbbcccccccc" // three segments

// uploadBench is one object that two uploaders behind one manager store, with the records and the pieces in memory.
type uploadBench struct {
	manager   *ManageModular
	uploaders [2]coremodule.Uploader
	object    *storagetypes.ObjectInfo // as the requests have it
	onChain   *storagetypes.ObjectInfo

	mux       sync.Mutex
	recorded  bool
	state     types.TaskState
	integrity spdb.IntegrityMeta
	pieces    map[string]string

	onPut    func(piece string)          // runs before a piece is stored
	onBegin  func() error                // runs before a first request or a renewal reaches the manager
	onRecord func(types.TaskState)       // runs before a state is recorded
	onSign   func(context.Context) error // runs before the signer answers to a reject
	onReject func()                      // runs before the chain rejects the object
	onDelete func(context.Context) error // runs before a piece is deleted
}

type (
	benchClient struct {
		gfspclient.GfSpClientAPI
		*uploadBench
	}
	benchDB struct {
		spdb.SPDB
		*uploadBench
	}
	benchStore struct {
		piecestore.PieceStore
		*uploadBench
	}
)

func newUploadBench(t *testing.T) *uploadBench {
	var checksums [][]byte
	for i := 0; i < len(uploadPayload); i += 8 {
		checksums = append(checksums, hash.GenerateChecksum([]byte(uploadPayload[i:i+8])))
	}
	b := &uploadBench{
		manager: setup(t),
		object: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1), BucketName: "bucket", ObjectName: "object", PayloadSize: uint64(len(uploadPayload)),
			ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Checksums: [][]byte{hash.GenerateIntegrityHash(checksums)},
		},
		pieces: map[string]string{},
	}
	b.onChain = b.object
	ctrl := gomock.NewController(t)
	con := consensus.NewMockConsensus(ctrl)
	con.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").DoAndReturn(
		func(context.Context, string) (*storagetypes.ObjectInfo, error) {
			if b.onChain == nil {
				return nil, errors.New("No such object")
			}
			return b.onChain, nil
		}).AnyTimes()
	con.EXPECT().ListenRejectUnSealObject(gomock.Any(), uint64(1), gomock.Any()).DoAndReturn(
		func(context.Context, uint64, int) (bool, error) {
			b.onReject()
			b.onChain = nil
			return true, nil
		}).AnyTimes()
	vgm := vgmgr.NewMockVirtualGroupManager(ctrl)
	vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{}, nil).AnyTimes()

	b.manager.baseApp.SetConsensus(con)
	b.manager.baseApp.SetGfSpDB(benchDB{uploadBench: b})
	b.manager.virtualGroupManager = vgm
	b.manager.maxUploadObjectNumber = 8
	b.manager.uploadQueue = gfsptqueue.NewGfSpTQueue("upload", 8)
	b.manager.resumableUploadQueue = gfsptqueue.NewGfSpTQueue("resumable", 8)
	b.manager.uploadQueue.SetRetireTaskStrategy(b.manager.GCUploadObjectQueue)
	b.manager.resumableUploadQueue.SetRetireTaskStrategy(b.manager.GCResumableUploadObjectQueue)
	b.manager.replicateQueue = gfsptqueue.NewGfSpTQueueWithLimit("replicate", 8)

	for i := range b.uploaders {
		app := &gfspapp.GfSpBaseApp{}
		app.SetGfSpClient(benchClient{uploadBench: b})
		app.SetGfSpDB(benchDB{uploadBench: b})
		app.SetConsensus(con)
		app.SetPieceStore(benchStore{uploadBench: b})
		app.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
		cfg := &gfspconfig.GfSpConfig{Customize: &gfspconfig.Customize{NewStrategyTQueueFunc: gfsptqueue.NewGfSpTQueue}}
		module, err := uploader.NewUploadModular(app, cfg)
		require.NoError(t, err)
		b.uploaders[i] = module.(coremodule.Uploader)
	}
	return b
}

// uploadKind is one way to send the bytes of the object from an offset on.
type uploadKind struct {
	resumable, completed bool
	offset               uint64
	delegated            bool
}

var (
	atOnce      = uploadKind{}
	inOnePart   = uploadKind{resumable: true, completed: true}
	uploadKinds = map[string]uploadKind{"at once": atOnce, "in parts": inOnePart}
)

func (b *uploadBench) upload(ctx context.Context, uploader coremodule.Uploader, kind uploadKind, body io.Reader) error {
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 8}}
	if !kind.resumable {
		task := &gfsptask.GfSpUploadObjectTask{}
		task.InitUploadObjectTask(1, b.object, params, 2, kind.delegated)
		if err := uploader.PreUploadObject(ctx, task); err != nil {
			return err
		}
		return uploader.HandleUploadObjectTask(ctx, task, body)
	}
	task := &gfsptask.GfSpResumableUploadObjectTask{}
	task.InitResumableUploadObjectTask(1, b.object, params, 2, kind.completed, kind.offset, kind.delegated)
	if err := uploader.PreResumableUploadObject(ctx, task); err != nil {
		return err
	}
	return uploader.HandleResumableUploadObjectTask(ctx, task, body)
}

// open starts an upload and sends its first segment.
func (b *uploadBench) open(t *testing.T, uploader coremodule.Uploader, kind uploadKind, segment string) (*io.PipeWriter, <-chan error) {
	body, client := io.Pipe()
	result := make(chan error, 1)
	go func() { result <- b.upload(t.Context(), uploader, kind, body) }()
	_, err := io.WriteString(client, segment)
	require.NoError(t, err)
	synctest.Wait()
	return client, result
}

func (b *uploadBench) assertStored(t *testing.T) {
	synctest.Wait()
	b.mux.Lock()
	defer b.mux.Unlock()
	assert.Equal(t, map[string]string{"s1_s0": uploadPayload[:8], "s1_s1": uploadPayload[8:16], "s1_s2": uploadPayload[16:]}, b.pieces)
	assert.False(t, types.CheckAllowUploadStatus(b.state), "state %s", b.state)
}

func (b benchClient) RejectUnSealObject(ctx context.Context, _ *storagetypes.MsgRejectSealObject) (string, error) {
	if b.onSign != nil {
		if err := b.onSign(ctx); err != nil {
			return "", err
		}
	}
	return "tx", nil
}

func (b benchClient) CreateUploadObject(ctx context.Context, task coretask.UploadObjectTask) error {
	if b.onBegin != nil {
		if err := b.onBegin(); err != nil {
			return err
		}
	}
	return b.manager.HandleCreateUploadObjectTask(ctx, sentTask(task).(coretask.UploadObjectTask))
}

func (b benchClient) CreateResumableUploadObject(ctx context.Context, task coretask.ResumableUploadObjectTask) error {
	if b.onBegin != nil {
		if err := b.onBegin(); err != nil {
			return err
		}
	}
	return b.manager.HandleCreateResumableUploadObjectTask(ctx, sentTask(task).(coretask.ResumableUploadObjectTask))
}

func (b benchClient) ReportTask(ctx context.Context, task coretask.Task) error {
	switch t := sentTask(task).(type) {
	case *gfsptask.GfSpUploadObjectTask:
		return b.manager.HandleDoneUploadObjectTask(ctx, t)
	case *gfsptask.GfSpResumableUploadObjectTask:
		return b.manager.HandleDoneResumableUploadObjectTask(ctx, t)
	}
	return errors.New("unexpected task")
}

// sentTask returns the copy of the task that the manager gets.
func sentTask(task coretask.Task) coretask.Task {
	switch t := task.(type) {
	case *gfsptask.GfSpUploadObjectTask:
		sent, inner := *t, *t.Task
		sent.Task = &inner
		return &sent
	case *gfsptask.GfSpResumableUploadObjectTask:
		sent, inner := *t, *t.Task
		sent.Task = &inner
		return &sent
	}
	return task
}

func (b benchClient) GetUploadObjectState(context.Context, uint64, ...grpc.DialOption) (int32, string, error) {
	b.mux.Lock()
	defer b.mux.Unlock()
	return int32(b.state), "", nil
}

func (b benchDB) InsertUploadProgress(*storagetypes.ObjectInfo, bool) error {
	b.mux.Lock()
	defer b.mux.Unlock()
	if b.recorded {
		return errors.New("Duplicate entry '1' for key 'PRIMARY'")
	}
	b.recorded = true
	return nil
}

func (b benchDB) GetUploadState(uint64) (types.TaskState, string, error) {
	b.mux.Lock()
	defer b.mux.Unlock()
	return b.state, "", nil
}

func (b benchDB) UpdateUploadProgress(meta *spdb.UploadObjectMeta) error {
	if b.onRecord != nil {
		b.onRecord(meta.TaskState)
	}
	b.mux.Lock()
	defer b.mux.Unlock()
	b.state = meta.TaskState
	return nil
}

func (b benchDB) GetPendingIntegrity(*storagetypes.ObjectInfo, int32) (*spdb.IntegrityMeta, error) {
	b.mux.Lock()
	defer b.mux.Unlock()
	if b.integrity.ObjectSize == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	meta := b.integrity
	return &meta, nil
}

func (b benchDB) SetPendingIntegrity(_ *storagetypes.ObjectInfo, meta *spdb.IntegrityMeta) error {
	b.mux.Lock()
	defer b.mux.Unlock()
	b.integrity = *meta
	return nil
}

func (b benchDB) AppendPendingPieceChecksum(_ *storagetypes.ObjectInfo, _ int32, checksum []byte, size uint64) error {
	b.mux.Lock()
	defer b.mux.Unlock()
	b.integrity.PieceChecksumList = append(b.integrity.PieceChecksumList, checksum)
	b.integrity.ObjectSize += size
	return nil
}

func (b benchDB) SetPendingIntegrityChecksum(_ *storagetypes.ObjectInfo, _ int32, checksum []byte) error {
	b.mux.Lock()
	defer b.mux.Unlock()
	b.integrity.IntegrityChecksum = checksum
	return nil
}

func (b benchDB) DropPendingIntegrity(*storagetypes.ObjectInfo, int32) error {
	return b.SetPendingIntegrity(nil, &spdb.IntegrityMeta{})
}

func (b benchStore) PutPiece(_ context.Context, key string, value []byte) error {
	if b.onPut != nil {
		b.onPut(string(value))
	}
	b.mux.Lock()
	defer b.mux.Unlock()
	b.pieces[key] = string(value)
	return nil
}

func (b benchStore) DeletePiece(ctx context.Context, key string) error {
	if b.onDelete != nil {
		if err := b.onDelete(ctx); err != nil {
			return err
		}
	}
	b.mux.Lock()
	defer b.mux.Unlock()
	delete(b.pieces, key)
	return nil
}

func TestUploadRefusesAnotherUploadOfTheObject(t *testing.T) {
	for firstName, first := range uploadKinds {
		for secondName, second := range uploadKinds {
			for i, where := range []string{"the same uploader", "another uploader"} {
				t.Run(secondName+" during one "+firstName+", "+where, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						b := newUploadBench(t)
						client, result := b.open(t, b.uploaders[0], first, uploadPayload[:8])

						err := b.upload(t.Context(), b.uploaders[i], second, strings.NewReader(strings.Repeat("x", 24)))
						assert.EqualValues(t, http.StatusNotAcceptable, gfsperrors.MakeGfSpError(err).GetHttpStatusCode(), "%v", err)

						_, _ = io.WriteString(client, uploadPayload[8:])
						client.Close()
						require.NoError(t, <-result)
						b.assertStored(t)
					})
				})
			}
		}
	}
}

func TestUploadAfterTheClientOfAnotherOneLeft(t *testing.T) {
	for firstName, first := range uploadKinds {
		for secondName, second := range uploadKinds {
			t.Run(secondName+" after one "+firstName, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					b := newUploadBench(t)
					client, result := b.open(t, b.uploaders[0], first, uploadPayload[:8])
					time.AfterFunc(100*time.Millisecond, func() { client.CloseWithError(errors.New("connection reset")) })

					require.NoError(t, b.upload(t.Context(), b.uploaders[1], second, strings.NewReader(uploadPayload)))
					require.Error(t, <-result)
					b.assertStored(t)
				})
			})
		}
	}
}

// TestUploadLosesTheObjectWhenItStops: an upload that brings no piece for a minute does not block the next one, and
// writes nothing when it goes on.
func TestUploadLosesTheObjectWhenItStops(t *testing.T) {
	for firstName, first := range uploadKinds {
		for secondName, second := range uploadKinds {
			t.Run(secondName+" after one "+firstName, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					b := newUploadBench(t)
					client, result := b.open(t, b.uploaders[0], first, uploadPayload[:8])
					time.Sleep(62 * time.Second)

					require.NoError(t, b.upload(t.Context(), b.uploaders[0], second, strings.NewReader(uploadPayload)))
					synctest.Wait()
					b.manager.replicateQueue.PopByKey(gfsptask.GfSpReplicatePieceTaskKey("bucket", "object", "1"))
					_, _ = io.WriteString(client, "xxxxxxxx")
					client.Close()
					require.Error(t, <-result)
					b.assertStored(t)
				})
			})
		}
	}
}

// TestFailedUploadKeepsTheObjectUntilItIsRecorded: the error of an upload that fails at the end of its reservation takes a
// while to be recorded. The next upload gets the object after that, and its state stays.
func TestFailedUploadKeepsTheObjectUntilItIsRecorded(t *testing.T) {
	for firstName, first := range uploadKinds {
		for secondName, second := range uploadKinds {
			t.Run(secondName+" after one "+firstName, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					b := newUploadBench(t)
					b.onRecord = func(state types.TaskState) {
						if state == types.TaskState_TASK_STATE_UPLOAD_OBJECT_ERROR {
							time.Sleep(30 * time.Second)
						}
					}
					client, result := b.open(t, b.uploaders[0], first, uploadPayload[:8])
					time.Sleep(59 * time.Second)
					client.CloseWithError(errors.New("connection reset"))
					time.Sleep(5 * time.Second)

					err := b.upload(t.Context(), b.uploaders[1], second, strings.NewReader(uploadPayload))
					assert.EqualValues(t, http.StatusNotAcceptable, gfsperrors.MakeGfSpError(err).GetHttpStatusCode(), "%v", err)
					require.Error(t, <-result)
					synctest.Wait()

					require.NoError(t, b.upload(t.Context(), b.uploaders[1], second, strings.NewReader(uploadPayload)))
					b.assertStored(t)
				})
			})
		}
	}
}

func TestUploadWhoseUploaderGaveUp(t *testing.T) {
	b := newUploadBench(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	task := &gfsptask.GfSpUploadObjectTask{Task: &gfsptask.GfSpTask{Address: "a"}, ObjectInfo: b.object}
	assert.ErrorIs(t, b.manager.HandleCreateUploadObjectTask(ctx, task), context.Canceled)
	assert.Zero(t, b.manager.uploadQueue.Len())
}

func TestSlowUploadKeepsTheObject(t *testing.T) {
	for name, kind := range uploadKinds {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newUploadBench(t)
				client, result := b.open(t, b.uploaders[0], kind, uploadPayload[:8])
				for i := 8; i < len(uploadPayload); i += 8 {
					time.Sleep(5 * time.Minute)
					_, _ = io.WriteString(client, uploadPayload[i:i+8])
				}
				client.Close()
				require.NoError(t, <-result)
				b.assertStored(t)
			})
		})
	}
}

func TestUploadInPartsOneAfterTheOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newUploadBench(t)
		start := time.Now()
		for i, part := range []string{uploadPayload[:8], uploadPayload[8:16], uploadPayload[16:]} {
			kind := uploadKind{resumable: true, completed: i == 2, offset: uint64(i) * 8}
			require.NoError(t, b.upload(t.Context(), b.uploaders[i%2], kind, strings.NewReader(part)))
		}
		assert.Zero(t, time.Since(start))
		b.assertStored(t)
	})
}

// TestUploadOfASealedObject: a request that read the object info before the object was sealed stores nothing.
func TestUploadOfAnUploadedObject(t *testing.T) {
	for name, kind := range uploadKinds {
		for _, state := range []types.TaskState{types.TaskState_TASK_STATE_UPLOAD_OBJECT_DONE, types.TaskState_TASK_STATE_REPLICATE_OBJECT_DOING} {
			t.Run(name+", "+state.String(), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					b := newUploadBench(t)
					b.recorded, b.state = true, state
					err := b.upload(t.Context(), b.uploaders[0], kind, strings.NewReader(uploadPayload))
					assert.ErrorIs(t, err, uploader.ErrInvalidUploadRequest)
					assert.Empty(t, b.pieces)
				})
			})
		}
	}
}

func TestUploadOfASealedObject(t *testing.T) {
	for name, kind := range uploadKinds {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newUploadBench(t)
				sealed := *b.object
				sealed.ObjectStatus = storagetypes.OBJECT_STATUS_SEALED
				b.onChain = &sealed
				err := b.upload(t.Context(), b.uploaders[0], kind, strings.NewReader(uploadPayload))
				assert.ErrorIs(t, err, uploader.ErrInvalidUploadRequest)
				assert.Empty(t, b.pieces)

				update := *b.object
				update.ObjectStatus, update.IsUpdating, update.Version = storagetypes.OBJECT_STATUS_SEALED, true, 1
				b.object = &update
				assert.NoError(t, b.upload(t.Context(), b.uploaders[0], kind, strings.NewReader(uploadPayload)))
			})
		})
	}
}

// TestUploadWhoseWriteOutlivesTheReservation: the store returns after another upload has got the object and stored it.
func TestUploadWhoseWriteOutlivesTheReservation(t *testing.T) {
	for name, kind := range uploadKinds {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newUploadBench(t)
				stored := make(chan struct{})
				var hangs atomic.Bool
				b.onPut = func(string) {
					if hangs.CompareAndSwap(false, true) {
						<-stored
					}
				}
				client, result := b.open(t, b.uploaders[0], kind, uploadPayload[:8])
				time.Sleep(62 * time.Second)

				require.NoError(t, b.upload(t.Context(), b.uploaders[1], uploadKind{resumable: true}, strings.NewReader(uploadPayload[:8])))
				close(stored)
				synctest.Wait()
				client.CloseWithError(errors.New("connection reset"))
				require.Error(t, <-result)

				rest := uploadKind{resumable: true, completed: true, offset: 8}
				require.NoError(t, b.upload(t.Context(), b.uploaders[1], rest, strings.NewReader(uploadPayload[8:])))
				assert.Len(t, b.integrity.PieceChecksumList, 3)
				b.assertStored(t)
			})
		})
	}
}

// TestUploadRenewsAgainAfterAnError: one call to the manager fails while the upload runs.
func TestUploadRenewsAgainAfterAnError(t *testing.T) {
	for name, kind := range uploadKinds {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newUploadBench(t)
				calls := 0
				b.onBegin = func() error {
					if calls++; calls == 3 {
						return errors.New("rpc error: code = Unavailable desc = connection refused")
					}
					return nil
				}
				require.NoError(t, b.upload(t.Context(), b.uploaders[0], kind, strings.NewReader(uploadPayload)))
				assert.Greater(t, calls, 3)
				b.assertStored(t)
			})
		})
	}
}

// TestRepeatedUploadKeepsTheFirst: the object is stored and waits for its seal. Whatever a second upload brings, its
// pieces and checksums stay.
func TestRepeatedUploadKeepsTheFirst(t *testing.T) {
	gone := errors.New("connection reset")
	for name, tc := range map[string]struct {
		body            string
		ends            error // what the client's side ends with
		atOnce, inParts error
	}{
		"one piece":                {uploadPayload[:8], gone, uploader.ErrClosedStream, uploader.ErrClosedStream},
		"another first piece":      {"xxxxxxxx" + uploadPayload[8:], nil, uploader.ErrInvalidIntegrity, uploader.ErrInvalidIntegrity},
		"another last piece":       {uploadPayload[:16] + "xxxxxxxx", nil, uploader.ErrInvalidIntegrity, uploader.ErrInvalidIntegrity},
		"a shorter last piece":     {uploadPayload[:20], nil, uploader.ErrInvalidIntegrity, uploader.ErrInvalidIntegrity},
		"more than the whole size": {uploadPayload + "x", nil, uploader.ErrPayloadSize, uploader.ErrPayloadSize},
		"the same":                 {uploadPayload, nil, nil, nil},
		// an upload in parts goes on after the pieces that are stored
		"fewer pieces": {uploadPayload[:16], nil, uploader.ErrInvalidIntegrity, nil},
		"no pieces":    {"", nil, uploader.ErrInvalidIntegrity, nil},
	} {
		for kindName, kind := range uploadKinds {
			t.Run(name+", "+kindName, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					b := newUploadBench(t)
					require.NoError(t, b.upload(t.Context(), b.uploaders[0], atOnce, strings.NewReader(uploadPayload)))
					synctest.Wait()
					b.manager.replicateQueue.PopByKey(gfsptask.GfSpReplicatePieceTaskKey("bucket", "object", "1"))
					b.state = types.TaskState_TASK_STATE_SEAL_OBJECT_ERROR
					first := b.integrity

					body, client := io.Pipe()
					go func() {
						_, _ = io.WriteString(client, tc.body)
						_ = client.CloseWithError(tc.ends)
					}()
					err := b.upload(t.Context(), b.uploaders[1], kind, body)
					_ = body.Close()
					if kind.resumable {
						assert.ErrorIs(t, err, tc.inParts)
					} else {
						assert.ErrorIs(t, err, tc.atOnce)
					}
					assert.Equal(t, first, b.integrity)
					assert.Equal(t, map[string]string{"s1_s0": uploadPayload[:8], "s1_s1": uploadPayload[8:16], "s1_s2": uploadPayload[16:]}, b.pieces)
				})
			})
		}
	}
}

// TestUploadAtOnceEndsTheOneInParts: an upload at once writes all pieces, so it ends the progress of an upload in parts.
func TestUploadAtOnceEndsTheOneInParts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newUploadBench(t)
		require.NoError(t, b.upload(t.Context(), b.uploaders[0], uploadKind{resumable: true}, strings.NewReader(uploadPayload[:8])))
		client, result := b.open(t, b.uploaders[0], atOnce, "xxxxxxxx")
		client.CloseWithError(errors.New("connection reset"))
		require.Error(t, <-result)

		err := b.upload(t.Context(), b.uploaders[0], uploadKind{resumable: true, completed: true, offset: 8}, strings.NewReader(uploadPayload[8:]))
		assert.ErrorIs(t, err, uploader.ErrInvalidResumeOffset)
		require.NoError(t, b.upload(t.Context(), b.uploaders[0], inOnePart, strings.NewReader(uploadPayload)))
		b.assertStored(t)
	})
}

func TestUploadStopsAfterTheDeclaredSize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newUploadBench(t)
		body := strings.NewReader(uploadPayload + "more and more")
		assert.ErrorIs(t, b.upload(t.Context(), b.uploaders[0], atOnce, body), uploader.ErrPayloadSize)
		assert.Equal(t, len("ore and more"), body.Len())
		assert.Empty(t, b.pieces)
		assert.Zero(t, b.manager.replicateQueue.Len())

		require.NoError(t, b.upload(t.Context(), b.uploaders[0], atOnce, strings.NewReader(uploadPayload)))
		b.assertStored(t)
	})
}

func TestUploadOfOtherContentLeavesNoPieces(t *testing.T) {
	for name, kind := range uploadKinds {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newUploadBench(t)
				err := b.upload(t.Context(), b.uploaders[0], kind, strings.NewReader(strings.Repeat("x", len(uploadPayload))))
				assert.ErrorIs(t, err, uploader.ErrInvalidIntegrity)
				assert.Empty(t, b.pieces)

				require.NoError(t, b.upload(t.Context(), b.uploaders[0], kind, strings.NewReader(uploadPayload)))
				b.assertStored(t)
			})
		})
	}
}

// TestDelegatedUploadOfOtherContent: the chain has the checksums of the object, or gets them with the seal. Without them
// the first complete upload counts, whatever became of its replication.
func TestDelegatedUploadOfOtherContent(t *testing.T) {
	otherContent := strings.Repeat("x", len(uploadPayload))
	for name, kind := range uploadKinds {
		kind.delegated = true
		t.Run("checksums on chain, "+name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newUploadBench(t)
				err := b.upload(t.Context(), b.uploaders[0], kind, strings.NewReader(otherContent))
				assert.ErrorIs(t, err, uploader.ErrInvalidIntegrity)
				assert.Empty(t, b.pieces)

				require.NoError(t, b.upload(t.Context(), b.uploaders[0], kind, strings.NewReader(uploadPayload)))
				b.assertStored(t)
			})
		})
		t.Run("checksums with the seal, "+name+" after one that stopped", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newUploadBench(t)
				b.object.Checksums = nil
				stopped := uploadKind{resumable: true, delegated: true}
				require.NoError(t, b.upload(t.Context(), b.uploaders[0], stopped, strings.NewReader(otherContent[:16])))
				require.Len(t, b.integrity.PieceChecksumList, 2)
				if kind.resumable { // only the plain upload begins anew
					last := kind
					last.offset = 16
					require.NoError(t, b.upload(t.Context(), b.uploaders[0], last, strings.NewReader(uploadPayload[16:])))
					assert.Len(t, b.pieces, 3)
					return
				}
				require.NoError(t, b.upload(t.Context(), b.uploaders[0], kind, strings.NewReader(uploadPayload)))
				b.assertStored(t)
			})
		})
		for firstName, first := range uploadKinds {
			first.delegated = true
			t.Run("checksums with the seal, "+name+" after "+firstName, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					b := newUploadBench(t)
					b.object.Checksums = nil
					require.NoError(t, b.upload(t.Context(), b.uploaders[0], first, strings.NewReader(uploadPayload)))
					b.assertStored(t)
					stored, pieces := b.integrity, maps.Clone(b.pieces)
					fail := func() { // the replication or the seal fails for good
						b.manager.replicateQueue.PopByKey((&gfsptask.GfSpUploadObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: b.object}).Key())
						b.mux.Lock()
						defer b.mux.Unlock()
						b.state = types.TaskState_TASK_STATE_SEAL_OBJECT_ERROR
					}

					b.onReject = func() { t.Error("the object is rejected") }
					for _, content := range []string{uploadPayload[:16] + "xxxxxxxx", uploadPayload[:16], ""} {
						fail()
						err := b.upload(t.Context(), b.uploaders[0], kind, strings.NewReader(content))
						if kind.resumable && strings.HasPrefix(uploadPayload, content) {
							assert.NoError(t, err, "%q", content) // the object is complete with the pieces that it has
						} else {
							assert.ErrorIs(t, err, uploader.ErrInvalidIntegrity, "%q", content)
						}
						synctest.Wait()
						assert.Equal(t, stored, b.integrity)
						assert.Equal(t, pieces, b.pieces)
					}

					fail()
					require.NoError(t, b.upload(t.Context(), b.uploaders[0], kind, strings.NewReader(uploadPayload)))
					b.assertStored(t)
					assert.Equal(t, 1, b.manager.replicateQueue.Len())
				})
			})
		}
	}
}

// TestUploadStopsDeletingBeforeTheReservationEnds: the store hangs on the delete of a refused piece, after a renewal that
// took 29 seconds. The time for the delete counts from before the renewal, as the reservation may.
func TestUploadStopsDeletingBeforeTheReservationEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newUploadBench(t)
		b.onDelete = func(ctx context.Context) error {
			b.onBegin = nil
			<-ctx.Done()
			return ctx.Err()
		}
		var asked time.Time
		client, result := b.open(t, b.uploaders[0], atOnce, uploadPayload[:8])
		b.onBegin = func() error {
			asked = time.Now()
			time.Sleep(29 * time.Second)
			return nil
		}
		client.Close()
		require.ErrorIs(t, <-result, uploader.ErrInvalidIntegrity)
		assert.Equal(t, 45*time.Second, time.Since(asked))
	})
}

// TestRejectedUploadKeepsTheObject: no other upload begins until the chain has rejected the object.
func TestRejectedUploadKeepsTheObject(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newUploadBench(t)
		b.onSign = func(context.Context) error { time.Sleep(3 * time.Minute); return nil }
		b.onReject = func() { time.Sleep(50 * time.Second) }
		assert.ErrorIs(t, b.upload(t.Context(), b.uploaders[0], inOnePart, strings.NewReader(uploadPayload[:16])), uploader.ErrPayloadSize)

		start := time.Now()
		for time.Since(start) < 220*time.Second {
			err := b.upload(t.Context(), b.uploaders[1], atOnce, strings.NewReader(uploadPayload))
			require.EqualValues(t, http.StatusNotAcceptable, gfsperrors.MakeGfSpError(err).GetHttpStatusCode(), "%v", err)
			time.Sleep(5 * time.Second)
		}
		time.Sleep(20 * time.Second)
		assert.ErrorContains(t, b.upload(t.Context(), b.uploaders[1], atOnce, strings.NewReader(uploadPayload)), "No such object")
		assert.Zero(t, b.manager.uploadQueue.Len()+b.manager.resumableUploadQueue.Len())
	})
}

// TestRejectEndsWithTheReservation: the signer is no longer asked when the object is not reserved any more.
func TestRejectEndsWithTheReservation(t *testing.T) {
	errUnavailable := errors.New("unavailable")
	for name, tc := range map[string]struct {
		err     error         // of each renewal
		reserve time.Duration // that the manager takes for the reservation
		renew   time.Duration // that the manager takes for the first renewal, which works then
		wanted  time.Duration
	}{
		"the object is given to another upload":    {err: ErrRepeatedTask, wanted: 15 * time.Second},
		"the manager does not answer":              {err: errUnavailable, wanted: 55 * time.Second},
		"the manager takes a while":                {err: errUnavailable, reserve: 10 * time.Second, wanted: 45 * time.Second},
		"the manager takes a while with a renewal": {err: errUnavailable, renew: 10 * time.Second, wanted: 70 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newUploadBench(t)
				var signing, renewed atomic.Bool
				b.onBegin = func() error {
					if !signing.Load() {
						time.Sleep(tc.reserve)
						return nil
					}
					if tc.renew > 0 && renewed.CompareAndSwap(false, true) {
						time.Sleep(tc.renew)
						return nil
					}
					return tc.err
				}
				asked := make(chan time.Duration, 8)
				b.onSign = func(ctx context.Context) error {
					signing.Store(true)
					start := time.Now()
					<-ctx.Done()
					asked <- time.Since(start)
					return ctx.Err()
				}
				require.ErrorIs(t, b.upload(t.Context(), b.uploaders[0], inOnePart, strings.NewReader(uploadPayload[:16])), uploader.ErrPayloadSize)

				time.Sleep(5 * time.Minute)
				require.Len(t, asked, 1)
				assert.Equal(t, tc.wanted, <-asked)
				assert.NotNil(t, b.onChain)
			})
		})
	}
}
