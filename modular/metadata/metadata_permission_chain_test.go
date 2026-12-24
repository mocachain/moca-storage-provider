package metadata

import (
	"context"
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/forbole/juno/v4/common"
	"github.com/mocachain/moca/v2/types/resource"
	permtypes "github.com/mocachain/moca/v2/x/permission/types"
	"github.com/mocachain/moca/v2/x/storage/keeper"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

const (
	policyTestOwner    = "0x11E0A11A7A01E2E757447B52FBD7152004AC699D"
	policyTestOperator = "0x11E0A11A7A01E2E757447B52FBD7152004AC699e"
	policyTestBucket   = "barry"
)

// spEffect asks the metadata service whether the operator may do the action. The operator's
// policy on the bucket has the statements.
func spEffect(t *testing.T, statements []*permtypes.Statement, action permtypes.ActionType, objectName string) permtypes.Effect {
	policyID := common.HexToHash("0x2")
	stored := make([]*bsdb.Statement, 0, len(statements))
	for _, s := range statements {
		actionValue := 0
		for _, a := range s.Actions {
			actionValue |= 1 << bsdb.ActionTypeMap[a]
		}
		stored = append(stored, &bsdb.Statement{
			PolicyID: policyID, Effect: s.Effect.String(), ActionValue: actionValue, Resources: s.Resources,
		})
	}

	db := bsdb.NewMockBSDB(gomock.NewController(t))
	db.EXPECT().GetBucketByName(policyTestBucket, true).Return(&bsdb.Bucket{
		BucketName: policyTestBucket,
		BucketID:   common.HexToHash("0x1"),
		Owner:      common.HexToAddress(policyTestOwner),
		Visibility: storagetypes.VISIBILITY_TYPE_PRIVATE.String(),
	}, nil)
	db.EXPECT().GetObjectByName(objectName, policyTestBucket, true).Return(&bsdb.Object{
		BucketName: policyTestBucket,
		ObjectName: objectName,
		BucketID:   common.HexToHash("0x1"),
		ObjectID:   common.HexToHash("0x4"),
		Owner:      common.HexToAddress(policyTestOwner),
		Visibility: storagetypes.VISIBILITY_TYPE_INHERIT.String(),
	}, nil).AnyTimes()
	db.EXPECT().GetPermissionByResourceAndPrincipal(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(resourceType, _, _ string, _ common.Hash) (*bsdb.Permission, error) {
			if resourceType != resource.RESOURCE_TYPE_BUCKET.String() {
				return nil, nil
			}
			return &bsdb.Permission{PolicyID: policyID}, nil
		}).AnyTimes()
	db.EXPECT().GetPermissionsByResourceAndPrincipleType(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	db.EXPECT().GetStatementsByPolicyID([]common.Hash{policyID}, false).Return(stored, nil).AnyTimes()
	db.EXPECT().GetStatementsByPolicyID([]common.Hash{}, false).Return(nil, nil).AnyTimes()

	a := setup(t)
	a.baseApp.SetGfBsDB(db)
	resp, err := a.GfSpVerifyPermission(context.Background(), &storagetypes.QueryVerifyPermissionRequest{
		Operator: policyTestOperator, BucketName: policyTestBucket, ObjectName: objectName, ActionType: action,
	})
	require.NoError(t, err)
	return resp.Effect
}

// chainEffect asks the permission check of the linked chain version the same question as spEffect.
func chainEffect(t *testing.T, statements []*permtypes.Statement, action permtypes.ActionType, objectName string) permtypes.Effect {
	permKeeper := storagetypes.NewMockPermissionKeeper(gomock.NewController(t))
	permKeeper.EXPECT().GetPolicyForAccount(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ sdk.Context, _ math.Uint, resourceType resource.ResourceType, _ sdk.AccAddress) (*permtypes.Policy, bool) {
			return &permtypes.Policy{Statements: statements}, resourceType == resource.RESOURCE_TYPE_BUCKET
		}).AnyTimes()
	permKeeper.EXPECT().GetPolicyGroupForResource(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, false).AnyTimes()

	k := keeper.NewKeeper(nil, nil, nil, nil, nil, permKeeper, nil, nil, "")
	ctx := sdk.Context{}.WithBlockTime(time.Now())
	operator := sdk.MustAccAddressFromHex(policyTestOperator)
	bucketInfo := &storagetypes.BucketInfo{
		BucketName: policyTestBucket, Owner: policyTestOwner, Visibility: storagetypes.VISIBILITY_TYPE_PRIVATE,
	}
	if objectName == "" {
		return k.VerifyBucketPermission(ctx, bucketInfo, operator, action, nil)
	}
	objectInfo := &storagetypes.ObjectInfo{
		BucketName: policyTestBucket, ObjectName: objectName, Owner: policyTestOwner, Visibility: storagetypes.VISIBILITY_TYPE_INHERIT,
	}
	return k.VerifyObjectPermission(ctx, bucketInfo, objectInfo, operator, action)
}

func TestMetadataModular_ObjectCheckMatchesChain(t *testing.T) {
	statement := func(effect permtypes.Effect, resources ...string) *permtypes.Statement {
		return &permtypes.Statement{Effect: effect, Actions: []permtypes.ActionType{permtypes.ACTION_GET_OBJECT}, Resources: resources}
	}
	const allow, deny = permtypes.EFFECT_ALLOW, permtypes.EFFECT_DENY

	tests := []struct {
		name       string
		statements []*permtypes.Statement
		object     string
		want       permtypes.Effect
	}{
		{"the name", []*permtypes.Statement{statement(allow, "grn:o::barry/photo.png")}, "photo.png", allow},
		{"a dot is not a wildcard", []*permtypes.Statement{statement(allow, "grn:o::barry/photo.png")}, "photoXpng", deny},
		{"a longer name", []*permtypes.Statement{statement(allow, "grn:o::barry/photo.png")}, "photo.png.bak", deny},
		{"star", []*permtypes.Statement{statement(allow, "grn:o::barry/a*")}, "archive.zip", allow},
		{"star, another name", []*permtypes.Statement{statement(allow, "grn:o::barry/a*")}, "secret.txt", deny},
		{"question mark", []*permtypes.Statement{statement(allow, "grn:o::barry/file?.txt")}, "file1.txt", allow},
		{"deny on the whole bucket", []*permtypes.Statement{statement(allow, "grn:o::barry/*"), statement(deny)}, "photo.png", deny},
		{"allow without resources", []*permtypes.Statement{statement(allow)}, "photo.png", deny},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, chainEffect(t, tt.statements, permtypes.ACTION_GET_OBJECT, tt.object))
			require.Equal(t, tt.want, spEffect(t, tt.statements, permtypes.ACTION_GET_OBJECT, tt.object))
		})
	}
}

// TestMetadataModular_BucketCheckMatchesChain compares the answers for actions on the bucket itself.
func TestMetadataModular_BucketCheckMatchesChain(t *testing.T) {
	resources := map[string][]string{
		"no resources":  nil,
		"whole bucket":  {"grn:o::barry/*"},
		"some objects":  {"grn:o::barry/photos/*"},
		"other bucket":  {"grn:o::other/*"},
		"several names": {"grn:o::barry/photos/*", "grn:o::barry/*"},
	}
	for name, resources := range resources {
		for _, effect := range []permtypes.Effect{permtypes.EFFECT_ALLOW, permtypes.EFFECT_DENY} {
			t.Run(effect.String()+" "+name, func(t *testing.T) {
				statements := []*permtypes.Statement{{
					Effect: effect, Actions: []permtypes.ActionType{permtypes.ACTION_TYPE_ALL}, Resources: resources,
				}}
				for _, action := range []permtypes.ActionType{
					permtypes.ACTION_UPDATE_BUCKET_INFO, permtypes.ACTION_DELETE_BUCKET, permtypes.ACTION_LIST_OBJECT, permtypes.ACTION_CREATE_OBJECT,
				} {
					require.Equal(t, chainEffect(t, statements, action, ""), spEffect(t, statements, action, ""), action.String())
				}
			})
		}
	}
}
