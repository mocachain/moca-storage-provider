package manager

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/0xPolygon/polygon-edge/bls"
	"github.com/cometbft/cometbft/votepool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"github.com/mocachain/moca-common/go/hash"
	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/store/sqldb"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

func TestRetryBackoffDurationSaturates(t *testing.T) {
	if got := retryBackoffDuration(1); got != 4*time.Second {
		t.Fatalf("first retry backoff = %s, want 4s", got)
	}
	if got := retryBackoffDuration(61); got <= 0 {
		t.Fatalf("large retry backoff wrapped to %s", got)
	}
	if got := retryBackoffDuration(62); got != maxRetryBackoffDuration {
		t.Fatalf("overflowing retry backoff = %s, want saturation at %s", got, maxRetryBackoffDuration)
	}
	if got := retryBackoffDuration(1000); got != maxRetryBackoffDuration {
		t.Fatalf("very large retry backoff = %s, want saturation at %s", got, maxRetryBackoffDuration)
	}
}

// uploadsIterator returns an iterator over uploads with the given object ids.
func uploadsIterator(objectIDs ...uint64) *TaskIterator {
	iter := &TaskIterator{prefetchFunc: func(*TaskIterator) ([]*spdb.UploadObjectMeta, error) { return nil, nil }}
	for _, id := range objectIDs {
		iter.cachedValueList = append(iter.cachedValueList, &spdb.UploadObjectMeta{ObjectID: id})
	}
	return iter
}

func TestRetryPassKeepsABackoffOnlyForFailedUploads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		backoffs := map[uint64]TaskRetryInfo{1: {TriedTimes: 1}, 2: {TriedTimes: 1}}
		retryPass(uploadsIterator(1, 2), backoffs, func(task *spdb.UploadObjectMeta) error {
			if task.ObjectID == 1 {
				return errors.New("still failing")
			}
			return nil
		})

		// upload 2 was retried one interval after upload 1
		assert.Equal(t, map[uint64]TaskRetryInfo{
			1: {TriedTimes: 2, NextExecutionTime: time.Now().Add(retryBackoffDuration(2) - retryIntervalSecond)},
		}, backoffs)
	})
}

func TestRetryPassMovesPastUploadsInBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		backoffs := map[uint64]TaskRetryInfo{
			1: {TriedTimes: 20, NextExecutionTime: start.Add(time.Hour)},
			2: {TriedTimes: 20, NextExecutionTime: start.Add(time.Hour)},
		}
		var retried []uint64
		retryPass(uploadsIterator(1, 2, 3), backoffs, func(task *spdb.UploadObjectMeta) error {
			retried = append(retried, task.ObjectID)
			return nil
		})

		assert.Equal(t, []uint64{3}, retried)
		assert.Equal(t, retryIntervalSecond, time.Since(start), "only a retried upload pauses the pass")
	})
}

func TestRetryBackoffDurationIsCapped(t *testing.T) {
	assert.Equal(t, 2048*time.Second, retryBackoffDuration(10))
	assert.Equal(t, time.Hour, retryBackoffDuration(11))
	assert.Equal(t, time.Hour, retryBackoffDuration(15))
}

func TestRejectUnsealIteratorReadsEveryUploadPastTheSealWindow(t *testing.T) {
	db := spdb.NewMockSPDB(gomock.NewController(t))
	windowStart := sqldb.GetCurrentUnixTime() - defaultRejectUnsealThresholdSecond
	db.EXPECT().GetUploadMetasToRejectUnsealByRangeTS(prefetchLimit, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ int, startTS, endTS int64) ([]*spdb.UploadObjectMeta, error) {
			assert.Zero(t, startTS)
			assert.InDelta(t, windowStart, endTS, 5)
			return nil, nil
		})

	assert.False(t, NewTaskIterator(db, retryRejectUnseal, defaultRejectUnsealThresholdSecond).Valid())
}

// staleUpload is an upload past the seal window, together with the chain state and the results
// that retryRejectUnsealTask gets for it. SP 1 is this SP, and GVG 5 of family 3 has the
// secondary SPs 2 and 4. The object has one piece with the segment size of its time, 16, and three
// with the current one, 4.
type staleUpload struct {
	object        *storagetypes.ObjectInfo
	shadow        *storagetypes.ShadowObjectInfo
	updatedAt     int64
	meta          *spdb.UploadObjectMeta
	familyPrimary uint32
	familyGVGs    []uint32
	secondaryKeys []*bls.PrivateKey
	objectErr     error
	integrityErr  error
	txErr         error
}

func newStaleUpload(t *testing.T) *staleUpload {
	u := &staleUpload{
		object: &storagetypes.ObjectInfo{
			Id: sdkmath.NewUint(1), BucketName: "bucket", ObjectName: "object", PayloadSize: 10,
			CreateAt: 100, ObjectStatus: storagetypes.OBJECT_STATUS_CREATED, Checksums: [][]byte{[]byte("c0"), []byte("c1"), []byte("c2")},
		},
		meta:          &spdb.UploadObjectMeta{ObjectID: 1, GlobalVirtualGroupID: 5, SecondaryEndpoints: []string{"sp2", "sp4"}},
		updatedAt:     100,
		familyPrimary: 1,
		familyGVGs:    []uint32{5},
	}
	for range u.meta.SecondaryEndpoints {
		key, err := bls.GenerateBlsKey()
		require.NoError(t, err)
		u.secondaryKeys = append(u.secondaryKeys, key)
	}
	u.sign(t, u.object.Checksums)
	return u
}

// sign stores the secondary signatures over checksums in the upload progress.
func (u *staleUpload) sign(t *testing.T, checksums [][]byte) {
	signHash := storagetypes.NewSecondarySpSealObjectSignDoc("", 5, u.object.Id,
		storagetypes.GenerateHash(checksums)).GetBlsSignHash()
	u.meta.SecondarySignatures = nil
	for _, key := range u.secondaryKeys {
		sig, err := key.Sign(signHash[:], votepool.DST)
		require.NoError(t, err)
		sigBytes, err := sig.Marshal()
		require.NoError(t, err)
		u.meta.SecondarySignatures = append(u.meta.SecondarySignatures, sigBytes)
	}
}

// retry runs retryRejectUnsealTask and returns the kinds of the calls it made, without repeats.
func (u *staleUpload) retry(t *testing.T) ([]string, error) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	chain := consensus.NewMockConsensus(ctrl)
	db := spdb.NewMockSPDB(ctrl)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	m.baseApp.SetConsensus(chain)
	m.baseApp.SetGfSpDB(db)
	m.baseApp.SetGfSpClient(client)
	m.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})

	chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").Return(u.object, u.objectErr).AnyTimes()
	chain.EXPECT().QueryBucketInfo(gomock.Any(), "bucket").
		Return(&storagetypes.BucketInfo{GlobalVirtualGroupFamilyId: 3}, nil).AnyTimes()
	chain.EXPECT().QueryVirtualGroupFamily(gomock.Any(), uint32(3)).Return(&virtualgrouptypes.GlobalVirtualGroupFamily{
		Id: 3, PrimarySpId: u.familyPrimary, GlobalVirtualGroupIds: u.familyGVGs,
	}, nil).AnyTimes()
	chain.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{Id: 1}, nil).AnyTimes()
	chain.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), uint32(5)).
		Return(&virtualgrouptypes.GlobalVirtualGroup{Id: 5, SecondarySpIds: []uint32{2, 4}}, nil).AnyTimes()
	for i, spID := range []uint32{2, 4} {
		chain.EXPECT().QuerySPByID(gomock.Any(), spID).
			Return(&sptypes.StorageProvider{Id: spID, BlsKey: u.secondaryKeys[i].PublicKey().Marshal()}, nil).AnyTimes()
	}
	chain.EXPECT().QueryStorageParams(gomock.Any()).
		Return(&storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 4}}, nil).AnyTimes()
	chain.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), u.updatedAt).
		Return(&storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16}}, nil).AnyTimes()
	chain.EXPECT().QueryShadowObjectInfo(gomock.Any(), "bucket", "object").Return(u.shadow, nil).AnyTimes()
	db.EXPECT().GetPendingIntegrity(gomock.Any(), int32(piecestore.PrimarySPRedundancyIndex)).
		Return(&spdb.IntegrityMeta{PieceChecksumList: [][]byte{[]byte("p0")}}, u.integrityErr).AnyTimes()
	db.EXPECT().GetAllReplicatePieceChecksum(uint64(1), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ uint64, redundancyIdx int32, pieceCount uint32) ([][]byte, error) {
			if pieceCount != 1 {
				return nil, gorm.ErrRecordNotFound
			}
			return [][]byte{{byte(redundancyIdx)}}, nil
		}).AnyTimes()

	var calls []string
	record := func(call string) {
		if len(calls) == 0 || calls[len(calls)-1] != call {
			calls = append(calls, call)
		}
	}
	client.EXPECT().SealObject(gomock.Any(), gomock.Any()).
		DoAndReturn(func(any, any) (string, error) { record("seal"); return "", u.txErr }).AnyTimes()
	client.EXPECT().SealObjectV2(gomock.Any(), gomock.Any()).
		DoAndReturn(func(any, any) (string, error) { record("seal v2"); return "", u.txErr }).AnyTimes()
	client.EXPECT().RejectUnSealObject(gomock.Any(), gomock.Any()).
		DoAndReturn(func(any, any) (string, error) { record("reject"); return "", u.txErr }).AnyTimes()
	db.EXPECT().DeleteUploadProgress(uint64(1)).
		DoAndReturn(func(uint64) error { record("delete progress"); return nil }).AnyTimes()

	err := NewTaskRetryScheduler(m).retryRejectUnsealTask(u.meta)
	return calls, err
}

func TestRetryRejectUnsealTask(t *testing.T) {
	errTx := errors.New("node unavailable")
	delegated := func(t *testing.T, u *staleUpload) {
		u.object.Checksums = nil
		u.meta.IsAgentUpload = true
		u.sign(t, [][]byte{
			hash.GenerateIntegrityHash([][]byte{[]byte("p0")}),
			hash.GenerateIntegrityHash([][]byte{{0}}), hash.GenerateIntegrityHash([][]byte{{1}}),
		})
	}
	// update turns the upload into the content of an update that began the given time ago. The
	// stored secondary signatures stay those of the sealed content.
	update := func(u *staleUpload, age time.Duration) {
		u.object.ObjectStatus = storagetypes.OBJECT_STATUS_SEALED
		u.object.IsUpdating = true
		u.shadow = &storagetypes.ShadowObjectInfo{
			Id: u.object.Id, PayloadSize: 10, Version: 2, UpdatedAt: time.Now().Add(-age).Unix(),
			Checksums: [][]byte{[]byte("n0"), []byte("n1"), []byte("n2")},
		}
		u.updatedAt = u.shadow.UpdatedAt
	}
	cases := []struct {
		name    string
		change  func(t *testing.T, u *staleUpload)
		want    []string
		wantErr error
	}{
		{"replicated", func(*testing.T, *staleUpload) {}, []string{"seal", "delete progress"}, nil},
		{"replicated, delegated", delegated, []string{"seal v2", "delete progress"}, nil},
		{"replicated, seal fails", func(_ *testing.T, u *staleUpload) { u.txErr = errTx }, []string{"seal"}, errTx},
		{"not replicated", func(_ *testing.T, u *staleUpload) { u.meta.SecondarySignatures = nil }, []string{"reject", "delete progress"}, nil},
		{"not replicated, reject fails", func(_ *testing.T, u *staleUpload) {
			u.meta.SecondarySignatures = nil
			u.txErr = errTx
		}, []string{"reject"}, errTx},
		{"secondary sp replaced", func(t *testing.T, u *staleUpload) {
			key, err := bls.GenerateBlsKey()
			require.NoError(t, err)
			u.secondaryKeys[1] = key
		}, []string{"reject", "delete progress"}, nil},
		{"gvg deleted", func(_ *testing.T, u *staleUpload) { u.familyGVGs = nil }, []string{"reject", "delete progress"}, nil},
		{"delegated, piece checksums gone", func(t *testing.T, u *staleUpload) {
			delegated(t, u)
			u.integrityErr = gorm.ErrRecordNotFound
		}, []string{"reject", "delete progress"}, nil},
		{"bucket served by another sp", func(_ *testing.T, u *staleUpload) { u.familyPrimary = 9 }, []string{"delete progress"}, nil},
		{"object sealed", func(_ *testing.T, u *staleUpload) {
			u.object.ObjectStatus = storagetypes.OBJECT_STATUS_SEALED
		}, []string{"delete progress"}, nil},
		{"update, replicated", func(t *testing.T, u *staleUpload) {
			update(u, 48*time.Hour)
			u.sign(t, u.shadow.Checksums)
		}, []string{"seal", "delete progress"}, nil},
		{"update, replicated, delegated", func(t *testing.T, u *staleUpload) {
			update(u, 48*time.Hour)
			delegated(t, u)
		}, []string{"seal v2", "delete progress"}, nil},
		{"update, not replicated", func(_ *testing.T, u *staleUpload) { update(u, 48*time.Hour) }, []string{"reject", "delete progress"}, nil},
		{"update began in the seal window", func(_ *testing.T, u *staleUpload) { update(u, time.Minute) }, nil, nil},
		{"object deleted", func(_ *testing.T, u *staleUpload) {
			u.objectErr = errors.New("rpc error: code = Unknown desc = No such object: unknown request")
		}, []string{"delete progress"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := newStaleUpload(t)
				tc.change(t, u)

				calls, err := u.retry(t)

				assert.ErrorIs(t, err, tc.wantErr)
				assert.Equal(t, tc.want, calls)
			})
		})
	}
}
