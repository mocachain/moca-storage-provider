package gfsptask

import (
	"testing"

	"github.com/stretchr/testify/assert"

	coretask "github.com/mocachain/moca-storage-provider/core/task"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

// TestEstimateLimit_PerSegment checks that the memory of a task that works segment by
// segment does not grow with the object.
func TestEstimateLimit_PerSegment(t *testing.T) {
	const segment = 16 << 20
	params := &storagetypes.Params{
		VersionedParams: storagetypes.VersionedParams{
			MaxSegmentSize: segment, RedundantDataChunkNum: 4, RedundantParityChunkNum: 2,
		},
		MaxPayloadSize: 64 << 30,
	}
	tasks := map[string]struct {
		factor int64
		task   func(*storagetypes.ObjectInfo) coretask.Task
	}{
		"upload": {2, func(o *storagetypes.ObjectInfo) coretask.Task {
			return &GfSpUploadObjectTask{Task: &GfSpTask{}, ObjectInfo: o, StorageParams: params}
		}},
		"resumable upload": {2, func(o *storagetypes.ObjectInfo) coretask.Task {
			return &GfSpResumableUploadObjectTask{Task: &GfSpTask{}, ObjectInfo: o, StorageParams: params}
		}},
		"replication of whole copies": {1, func(o *storagetypes.ObjectInfo) coretask.Task {
			o.RedundancyType = storagetypes.REDUNDANCY_REPLICA_TYPE
			return &GfSpReplicatePieceTask{Task: &GfSpTask{}, ObjectInfo: o, StorageParams: params}
		}},
	}
	for name, tc := range tasks {
		t.Run(name, func(t *testing.T) {
			for payloadSize, held := range map[uint64]int64{
				10:          10,
				segment:     segment,
				segment + 1: segment,
				8 << 30:     segment,
				64 << 30:    segment,
			} {
				task := tc.task(&storagetypes.ObjectInfo{PayloadSize: payloadSize})
				assert.Equal(t, tc.factor*held, task.EstimateLimit().GetMemoryLimit(), "object of %d bytes", payloadSize)
			}
		})
	}
}

// TestGfSpRecoverPieceTask_EstimateLimit checks that a recovery counts all pieces of one
// segment twice: as they arrive, and as the rebuilt segment with its parity.
func TestGfSpRecoverPieceTask_EstimateLimit(t *testing.T) {
	const segment = 16 << 20
	cases := []struct {
		name                     string
		payloadSize              uint64
		dataChunks, parityChunks uint32
		want                     int64
	}{
		{"small object", 10, 4, 2, 2 * 6 * 3},
		{"one segment", segment, 4, 2, 3 * segment},
		{"large object", 64 << 30, 4, 2, 3 * segment},
		{"one data and one parity chunk", 64 << 30, 1, 1, 4 * segment},
		{"no redundancy params", 10, 0, 0, 2 * 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task := &GfSpRecoverPieceTask{
				Task:       &GfSpTask{},
				ObjectInfo: &storagetypes.ObjectInfo{PayloadSize: tc.payloadSize},
				StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{
					MaxSegmentSize: segment, RedundantDataChunkNum: tc.dataChunks, RedundantParityChunkNum: tc.parityChunks,
				}},
			}
			assert.Equal(t, tc.want, task.EstimateLimit().GetMemoryLimit())
		})
	}
}

func TestGfSpChallengePieceTask_EstimateLimit(t *testing.T) {
	const segment = 16 << 20
	cases := []struct {
		name          string
		payloadSize   uint64
		dataChunks    uint32
		segmentIdx    uint32
		redundancyIdx int32
		want          int64
	}{
		{"segment of a small object", 10, 4, 0, -1, 10},
		{"full segment", 8<<30 + 8, 4, 0, -1, segment},
		{"last segment", 8<<30 + 8, 4, 512, -1, 8},
		{"EC piece of a small object", 10, 4, 0, 1, 3},
		{"full EC piece", 8<<30 + 8, 4, 0, 1, segment / 4},
		{"last EC piece", 8<<30 + 8, 4, 512, 1, 2},
		{"last EC piece with one data chunk", 8<<30 + 8, 1, 512, 1, 8},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := &GfSpChallengePieceTask{
				Task:       &GfSpTask{},
				ObjectInfo: &storagetypes.ObjectInfo{PayloadSize: tc.payloadSize},
				StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{
					MaxSegmentSize: segment, RedundantDataChunkNum: tc.dataChunks,
				}},
				SegmentIdx:    tc.segmentIdx,
				RedundancyIdx: tc.redundancyIdx,
			}
			assert.Equal(t, tc.want, m.EstimateLimit().GetMemoryLimit())
		})
	}
}
