package bsdb

import (
	"time"

	permtypes "github.com/mocachain/moca/v2/x/permission/types"
)

// toChain returns the statement as the chain's type. LimitSize is left out: it counts only for a
// check that gives the size of a new object.
func (s *Statement) toChain() *permtypes.Statement {
	statement := &permtypes.Statement{
		Effect:         permtypes.Effect(permtypes.Effect_value[s.Effect]),
		Resources:      s.Resources,
		ExpirationTime: chainTime(s.ExpirationTime),
	}
	// The bit position and the action type are two different numbers - ACTION_TYPE_ALL is 99 and
	// sits in bit 0 - so the action comes from the map key, not from the bit index.
	for action, bit := range ActionTypeMap {
		if s.ActionValue&(1<<bit) != 0 {
			statement.Actions = append(statement.Actions, action)
		}
	}
	return statement
}

// chainTime returns a stored expiration time as the chain's type, where nil means never.
func chainTime(seconds int64) *time.Time {
	if seconds == 0 {
		return nil
	}
	t := time.Unix(seconds, 0)
	return &t
}
