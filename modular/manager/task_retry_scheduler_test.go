package manager

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/mocachain/moca-storage-provider/core/spdb"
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
