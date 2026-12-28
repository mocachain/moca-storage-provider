package blocksyncer

import (
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"

	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

const (
	owner = "0x0000000000000000000000000000000000000001"
	alice = "0x000000000000000000000000000000000000000A"
	bob   = "0x000000000000000000000000000000000000000b"
)

// memberDetails returns the members of an event, which stay until second 1000.
func memberDetails(members ...string) []*storagetypes.EventGroupMemberDetail {
	expiration := time.Unix(1000, 0)
	var details []*storagetypes.EventGroupMemberDetail
	for _, member := range members {
		details = append(details, &storagetypes.EventGroupMemberDetail{Member: member, ExpirationTime: &expiration})
	}
	return details
}

func updateMembers(add []string, remove ...string) *storagetypes.EventUpdateGroupMember {
	return &storagetypes.EventUpdateGroupMember{
		Operator: owner, Owner: owner, GroupName: "group", GroupId: sdkmath.NewUint(1),
		MembersToAdd: memberDetails(add...), MembersToDelete: remove,
	}
}

func renewMembers(members ...string) *storagetypes.EventRenewGroupMember {
	event := &storagetypes.EventRenewGroupMember{
		Operator: owner, Owner: owner, GroupName: "group", GroupId: sdkmath.NewUint(1), Members: memberDetails(members...),
	}
	for _, member := range event.Members {
		expiration := time.Unix(2000, 0)
		member.ExpirationTime = &expiration
	}
	return event
}

// groupRows returns the rows of the group and its members that are not removed, by account.
func (i *testIndex) groupRows(t *testing.T) map[string]bsdb.Group {
	t.Helper()
	var groups []bsdb.Group
	i.rows(t, bsdb.GroupTableName, &groups, "removed = false")
	rows := map[string]bsdb.Group{}
	for _, group := range groups {
		rows[group.AccountID.Hex()] = group
	}
	return rows
}

func newGroupIndex(t *testing.T) *testIndex {
	index := newTestIndex(t, strictSQLMode, "group")
	index.migrateTables(t)
	require.NoError(t, index.indexBlock(t, &storagetypes.EventCreateGroup{
		Owner: owner, GroupName: "group", GroupId: sdkmath.NewUint(1), Extra: "extra",
	}))
	return index
}

func TestRenewalAddsAMissingMember(t *testing.T) {
	index := newGroupIndex(t)
	require.NoError(t, index.indexBlock(t, updateMembers([]string{alice})))
	require.NoError(t, index.indexBlock(t, renewMembers(alice, bob)))
	rows := index.groupRows(t)
	require.Len(t, rows, 3)
	require.Equal(t, int64(2000), rows[alice].ExpirationTime)
	require.Equal(t, int64(2), rows[alice].CreateAt)
	require.Equal(t, int64(2000), rows[bob].ExpirationTime)
	require.Equal(t, "group", rows[bob].GroupName)

	require.NoError(t, index.indexBlock(t, updateMembers(nil, alice)))
	require.NotContains(t, index.groupRows(t), alice)
	require.NoError(t, index.indexBlock(t, renewMembers(alice), renewMembers()))
	require.Equal(t, int64(2000), index.groupRows(t)[alice].ExpirationTime)
}
