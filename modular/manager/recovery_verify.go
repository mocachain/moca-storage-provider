package manager

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Deletion is classified only at the chain-query adapter, never from store/index errors.
var errRecoveryObjectDeleted = errors.New("recovery object deleted on chain")

func (m *ManageModular) queryRecoveryObject(ctx context.Context, id string) (*storagetypes.ObjectInfo, error) {
	child, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	object, err := m.baseApp.Consensus().QueryObjectInfoByID(child, id)
	if err != nil {
		// Preserve the repository's chain-query contract until target-chain RPC
		// evidence supports a typed mapping. Transport failures are never deletion.
		code := status.Code(err)
		transport := errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || code == codes.Canceled || code == codes.DeadlineExceeded || code == codes.Unavailable
		if child.Err() == nil && !transport && (errors.Is(err, storagetypes.ErrNoSuchObject) || strings.Contains(err.Error(), "No such object")) {
			return nil, errRecoveryObjectDeleted
		}
		return nil, err
	}
	if child.Err() != nil {
		return nil, child.Err()
	}
	if object == nil || object.Id.IsNil() || object.Id.String() != id {
		return nil, fmt.Errorf("invalid chain object response")
	}
	return object, nil
}
