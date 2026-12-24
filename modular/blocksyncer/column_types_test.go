package blocksyncer

import (
	"bytes"
	"context"
	"math"
	"math/big"
	"strings"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/forbole/juno/v4/common"
	"github.com/forbole/juno/v4/models"
	"github.com/lib/pq"
	gnfdcommon "github.com/mocachain/moca/v2/types/common"
	"github.com/mocachain/moca/v2/types/resource"
	permissiontypes "github.com/mocachain/moca/v2/x/permission/types"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/schema"

	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

// TestIndexColumnTypes indexes a value for each column that is declared in this repository,
// into tables that were created with the juno models.
func TestIndexColumnTypes(t *testing.T) {
	const size = 70_000
	policyID := func(id int64) common.Hash { return common.BigToHash(big.NewInt(id)) }
	putPolicy := func(id uint64, principal *permissiontypes.Principal, statement *permissiontypes.Statement) proto.Message {
		return &permissiontypes.EventPutPolicy{
			PolicyId:     sdkmath.NewUint(id),
			Principal:    principal,
			ResourceType: resource.RESOURCE_TYPE_BUCKET,
			ResourceId:   sdkmath.NewUint(1),
			Statements:   []*permissiontypes.Statement{statement},
		}
	}
	account := permissiontypes.NewPrincipalWithAccount(sdk.AccAddress(make([]byte, 20)))

	limit := &permissiontypes.Statement{LimitSize: &gnfdcommon.UInt64Value{Value: math.MaxUint64}}
	names := &permissiontypes.Statement{}
	for len(names.Resources) < size/1000 {
		names.Resources = append(names.Resources, "grn:o::bucket/"+strings.Repeat("a", 1000))
	}
	group := &permissiontypes.Principal{
		Type:  permissiontypes.PRINCIPAL_TYPE_GNFD_GROUP,
		Value: "0x" + strings.Repeat("0", size) + "1f",
	}
	provider := &sptypes.EventCreateStorageProvider{
		SpId:         1,
		TotalDeposit: &sdk.Coin{Denom: "amoca", Amount: sdkmath.NewInt(1)},
		Endpoint:     "https://sp.example.com/" + strings.Repeat("e", size),
		Description: sptypes.Description{
			Moniker:         strings.Repeat("m", sptypes.MaxMonikerLength),
			Identity:        strings.Repeat("i", sptypes.MaxIdentityLength),
			Website:         strings.Repeat("w", sptypes.MaxWebsiteLength),
			SecurityContact: strings.Repeat("s", size),
			Details:         strings.Repeat("d", sptypes.MaxDetailsLength),
		},
	}
	object := &storagetypes.EventCreateObject{BucketName: "bucket", ObjectName: "object", BucketId: sdkmath.NewUint(1), ObjectId: sdkmath.NewUint(1)}
	for len(object.Checksums) < size/64 {
		object.Checksums = append(object.Checksums, bytes.Repeat([]byte{0xab}, 32))
	}

	// with and without the strict mode of MySQL
	for name, sqlMode := range map[string]string{"strict": strictSQLMode, "not strict": "NO_ENGINE_SUBSTITUTION"} {
		t.Run(name, func(t *testing.T) {
			index := newTestIndex(t, sqlMode, "permission", "storage_provider", "object")
			require.NoError(t, index.db.PrepareTables(context.Background(), []schema.Tabler{
				&models.Statements{}, &models.StorageProvider{}, &models.Object{},
			}))
			index.migrateTables(t)

			t.Run("size limit of a statement", func(t *testing.T) {
				require.NoError(t, index.indexBlock(t, putPolicy(1, account, limit)))
				var got []bsdb.Statement
				index.rows(t, "statements", &got, "policy_id = ?", policyID(1))
				require.Len(t, got, 1)
				require.Equal(t, uint64(math.MaxUint64), got[0].LimitSize)
			})
			t.Run("resources of a statement", func(t *testing.T) {
				require.NoError(t, index.indexBlock(t, putPolicy(2, account, names)))
				var got []bsdb.Statement
				index.rows(t, "statements", &got, "policy_id = ?", policyID(2))
				require.Len(t, got, 1)
				require.Equal(t, pq.StringArray(names.Resources), got[0].Resources)
			})
			t.Run("group id of a policy", func(t *testing.T) {
				require.NoError(t, index.indexBlock(t, putPolicy(3, group, limit)))
				var got []bsdb.Permission
				index.rows(t, "permission", &got, "policy_id = ?", policyID(3))
				require.Len(t, got, 1)
				require.Equal(t, "31", got[0].PrincipalValue)
			})
			t.Run("storage provider", func(t *testing.T) {
				require.NoError(t, index.indexBlock(t, provider))
				var got []bsdb.StorageProvider
				index.rows(t, "storage_providers", &got, "sp_id = ?", 1)
				require.Len(t, got, 1)
				require.Equal(t, provider.Endpoint, got[0].Endpoint)
				require.Equal(t, provider.Description, sptypes.Description{
					Moniker: got[0].Moniker, Identity: got[0].Identity, Website: got[0].Website,
					SecurityContact: got[0].SecurityContact, Details: got[0].Details,
				})
			})
			t.Run("checksums of an object", func(t *testing.T) {
				require.NoError(t, index.indexBlock(t, object))
				var got []bsdb.Object
				index.rows(t, bsdb.GetObjectsTableName("bucket"), &got, "object_name = ?", "object")
				require.Len(t, got, 1)
				require.Equal(t, pq.ByteaArray(object.Checksums), got[0].Checksums)
			})
		})
	}
}
