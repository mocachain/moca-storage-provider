package storage

import (
	"context"
	"errors"

	"github.com/mocachain/moca-storage-provider/pkg/log"
)

// deletePageSize is the number of keys that S3 and OSS list or delete in one request at most.
const deletePageSize = 1000

// deleteByPrefix deletes the objects under prefix page by page and returns the size of the deleted ones. It goes on after a
// page that could not be deleted completely, and returns its error at the end. deleteKeys returns the keys that it deleted,
// also with an error.
func deleteByPrefix(ctx context.Context, prefix string,
	listPage func(ctx context.Context, prefix, marker, delimiter string, limit int64) ([]Object, error),
	deleteKeys func(ctx context.Context, keys []string) ([]string, error),
) (uint64, error) {
	var (
		marker      string
		deletedSize uint64
		errs        error
	)
	for {
		objs, err := listPage(ctx, prefix, marker, "", deletePageSize)
		if err != nil {
			log.CtxErrorw(ctx, "failed to list objects to delete", "prefix", prefix, "marker", marker, "error", err)
			return deletedSize, errors.Join(errs, err)
		}
		if len(objs) == 0 {
			return deletedSize, errs
		}

		sizes := make(map[string]uint64, len(objs))
		keys := make([]string, 0, len(objs))
		for _, obj := range objs {
			keys = append(keys, obj.Key())
			sizes[obj.Key()] = uint64(obj.Size())
		}
		marker = keys[len(keys)-1]
		deleted, err := deleteKeys(ctx, keys)
		for _, key := range deleted {
			deletedSize += sizes[key]
		}
		if err != nil {
			log.CtxErrorw(ctx, "failed to delete a page of objects", "prefix", prefix, "last_key", marker, "error", err)
			errs = errors.Join(errs, err)
		}
	}
}
