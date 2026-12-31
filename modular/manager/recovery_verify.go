package manager

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/mocachain/moca-common/go/hash"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"

	"github.com/mocachain/moca-storage-provider/store/piecestore/storage"
	"github.com/mocachain/moca-storage-provider/util"
)

const (
	// recoveryObjectQueryTimeout bounds one chain query for an object under recovery
	recoveryObjectQueryTimeout = 10 * time.Second
	// recoveryPieceReadTimeout bounds one read of a stored piece during verification
	recoveryPieceReadTimeout = 30 * time.Second
)

// errNothingToRecover means that the chain no longer has the object, deletes it soon, or has it without content
var errNothingToRecover = errors.New("object deleted, discontinued or empty on chain")

// queryRecoveryObject reads the object from the chain, errNothingToRecover if it is gone, discontinued or empty.
func (m *ManageModular) queryRecoveryObject(objectID uint64) (*storagetypes.ObjectInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), recoveryObjectQueryTimeout)
	defer cancel()
	object, err := m.baseApp.Consensus().QueryObjectInfoByID(ctx, util.Uint64ToString(objectID))
	if err != nil && isNotFound(err) {
		return nil, errNothingToRecover
	}
	if err == nil && (object.GetObjectStatus() == storagetypes.OBJECT_STATUS_DISCONTINUED || object.GetPayloadSize() == 0) {
		return nil, errNothingToRecover
	}
	return object, err
}

// holdsPiece reports whether the stored piece has the expected checksum. A missing or damaged piece
// is not held; any other piece store error is returned.
func (m *ManageModular) holdsPiece(key string, checksum []byte) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), recoveryPieceReadTimeout)
	defer cancel()
	data, err := m.baseApp.PieceStore().GetPiece(ctx, key, 0, -1)
	if err != nil {
		if isPieceLost(err) {
			return false, nil
		}
		return false, err
	}
	return bytes.Equal(hash.GenerateChecksum(data), checksum), nil
}

// isPieceLost reports whether a piece store error means that the piece is missing or damaged.
func isPieceLost(err error) bool {
	return errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, storage.ErrNoSuchObject) ||
		errors.Is(err, storage.ErrInvalidChecksum) ||
		errors.Is(err, storage.ErrChecksumMismatch) ||
		strings.Contains(err.Error(), s3.ErrCodeNoSuchKey)
}
