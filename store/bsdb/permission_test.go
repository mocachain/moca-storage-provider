package bsdb

import (
	"testing"
	"time"

	"github.com/forbole/juno/v4/common"
	permtypes "github.com/mocachain/moca/v2/x/permission/types"
	"github.com/stretchr/testify/assert"
)

func TestPermission_Eval_Actions(t *testing.T) {
	for stored, bit := range ActionTypeMap {
		statements := []*Statement{{Effect: permtypes.EFFECT_ALLOW.String(), ActionValue: 1 << bit}}
		for asked := range ActionTypeMap {
			want := permtypes.EFFECT_UNSPECIFIED
			if stored == asked || stored == permtypes.ACTION_TYPE_ALL {
				want = permtypes.EFFECT_ALLOW
			}
			assert.Equal(t, want, Permission{}.Eval(asked, time.Now(), nil, statements), "stored %s, asked %s", stored, asked)
		}
	}
}

func TestPermission_Eval(t *testing.T) {
	now := time.Now()
	past, future := now.Add(-time.Hour).Unix(), now.Add(time.Hour).Unix()
	all := 1 << ActionTypeMap[permtypes.ACTION_TYPE_ALL]
	allow, deny := permtypes.EFFECT_ALLOW.String(), permtypes.EFFECT_DENY.String()

	tests := []struct {
		name       string
		expiration int64
		statements []*Statement
		want       permtypes.Effect
	}{
		{"no statements", 0, nil, permtypes.EFFECT_UNSPECIFIED},
		{"allow", 0, []*Statement{{Effect: allow, ActionValue: all}}, permtypes.EFFECT_ALLOW},
		{"deny over allow", 0, []*Statement{{Effect: allow, ActionValue: all}, {Effect: deny, ActionValue: all}}, permtypes.EFFECT_DENY},
		{"policy not expired", future, []*Statement{{Effect: allow, ActionValue: all}}, permtypes.EFFECT_ALLOW},
		{"policy expired", past, []*Statement{{Effect: allow, ActionValue: all}}, permtypes.EFFECT_UNSPECIFIED},
		{"statement not expired", 0, []*Statement{{Effect: allow, ActionValue: all, ExpirationTime: future}}, permtypes.EFFECT_ALLOW},
		{"statement expired", 0, []*Statement{{Effect: allow, ActionValue: all, ExpirationTime: past}}, permtypes.EFFECT_UNSPECIFIED},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Permission{ExpirationTime: tt.expiration}.Eval(permtypes.ACTION_LIST_OBJECT, now, nil, tt.statements)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestPermission_Eval_StatementsOfAnotherPolicy(t *testing.T) {
	policyID, otherID := common.HexToHash("0xa"), common.HexToHash("0xb")
	statement := func(id common.Hash, effect permtypes.Effect, action permtypes.ActionType) *Statement {
		return &Statement{PolicyID: id, Effect: effect.String(), ActionValue: 1 << ActionTypeMap[action]}
	}
	get, list := permtypes.ACTION_GET_OBJECT, permtypes.ACTION_LIST_OBJECT
	allow, deny := permtypes.EFFECT_ALLOW, permtypes.EFFECT_DENY

	tests := []struct {
		name       string
		statements []*Statement
		want       permtypes.Effect
	}{
		{"allow of the policy", []*Statement{statement(policyID, allow, get), statement(otherID, allow, list)}, allow},
		{"allow of another policy", []*Statement{statement(policyID, allow, list), statement(otherID, allow, get)}, permtypes.EFFECT_UNSPECIFIED},
		{"deny of another policy", []*Statement{statement(policyID, allow, get), statement(otherID, deny, get)}, allow},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Permission{PolicyID: policyID}.Eval(get, time.Now(), nil, tt.statements))
		})
	}
}
