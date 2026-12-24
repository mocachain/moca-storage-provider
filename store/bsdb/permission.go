package bsdb

import (
	"errors"
	"time"

	"github.com/forbole/juno/v4/common"
	gnfdresource "github.com/mocachain/moca/v2/types/resource"
	permtypes "github.com/mocachain/moca/v2/x/permission/types"
	"gorm.io/gorm"
)

// GetPermissionByResourceAndPrincipal get permission by resource type & ID, principal type & value
func (b *BsDBImpl) GetPermissionByResourceAndPrincipal(resourceType, principalType, principalValue string, resourceID common.Hash) (*Permission, error) {
	var (
		permission *Permission
		err        error
	)
	startTime := time.Now()
	methodName := currentFunction()
	defer func() {
		if err != nil {
			MetadataDatabaseFailureMetrics(err, startTime, methodName)
		} else {
			MetadataDatabaseSuccessMetrics(startTime, methodName)
		}
	}()

	err = b.db.Table((&Permission{}).TableName()).
		Select("*").
		Where("resource_type = ? and resource_id = ? and principal_type = ? and principal_value = ? and removed = false", resourceType, resourceID, permtypes.PrincipalType_value[principalType], principalValue).
		Take(&permission).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return permission, err
}

// GetStatementsByPolicyID get statements info by a policy id
func (b *BsDBImpl) GetStatementsByPolicyID(policyIDList []common.Hash, includeRemoved bool) ([]*Statement, error) {
	var (
		statements []*Statement
		err        error
	)
	startTime := time.Now()
	methodName := currentFunction()
	defer func() {
		if err != nil {
			MetadataDatabaseFailureMetrics(err, startTime, methodName)
		} else {
			MetadataDatabaseSuccessMetrics(startTime, methodName)
		}
	}()

	if includeRemoved {
		err = b.db.Table((&Statement{}).TableName()).
			Select("*").
			Where("policy_id in ?", policyIDList).
			Find(&statements).Error
	} else {
		err = b.db.Table((&Statement{}).TableName()).
			Select("*").
			Where("policy_id in ? and removed = false", policyIDList).
			Find(&statements).Error
	}
	return statements, err
}

// GetPermissionsByResourceAndPrincipleType get permission by resource type & ID, principal type
func (b *BsDBImpl) GetPermissionsByResourceAndPrincipleType(resourceType, principalType string, resourceID common.Hash, includeRemoved bool) ([]*Permission, error) {
	var (
		permissions []*Permission
		err         error
	)
	startTime := time.Now()
	methodName := currentFunction()
	defer func() {
		if err != nil {
			MetadataDatabaseFailureMetrics(err, startTime, methodName)
		} else {
			MetadataDatabaseSuccessMetrics(startTime, methodName)
		}
	}()

	if includeRemoved {
		err = b.db.Table((&Permission{}).TableName()).
			Select("*").
			Where("resource_type = ? and resource_id = ? and principal_type = ?", resourceType, resourceID, permtypes.PrincipalType_value[principalType]).
			Find(&permissions).Error
	} else {
		err = b.db.Table((&Permission{}).TableName()).
			Select("*").
			Where("resource_type = ? and resource_id = ? and principal_type = ? and removed = false", resourceType, resourceID, permtypes.PrincipalType_value[principalType]).
			Find(&permissions).Error
	}
	return permissions, err
}

// Eval returns the effect of the policy, as the chain's own Policy.Eval decides it. grn names the
// resource that a bucket's policy is asked about. Statements of other policies are skipped.
func (p Permission) Eval(action permtypes.ActionType, grn string, blockTime time.Time, statements []*Statement) permtypes.Effect {
	policy := &permtypes.Policy{ExpirationTime: chainTime(p.ExpirationTime)}
	for _, s := range statements {
		if s.PolicyID == p.PolicyID {
			policy.Statements = append(policy.Statements, s.toChain())
		}
	}
	effect, _ := policy.Eval(action, blockTime, &permtypes.VerifyOptions{Resource: grn})
	return effect
}

// ListObjectPolicies list policies by object info
func (b *BsDBImpl) ListObjectPolicies(objectID common.Hash, actionType permtypes.ActionType, startAfter common.Hash, limit int) ([]*PermissionWithStatement, error) {
	var (
		permissions  []*PermissionWithStatement
		actionValues []int
		now          int64
		err          error
	)

	startTime := time.Now()
	methodName := currentFunction()

	defer func() {
		if err != nil {
			MetadataDatabaseFailureMetrics(err, startTime, methodName)
		} else {
			MetadataDatabaseSuccessMetrics(startTime, methodName)
		}
	}()

	now = time.Now().Unix()
	actionValues = PossibleValuesForAction(actionType)
	if len(actionValues) == 0 {
		return nil, nil
	}

	err = b.db.Table((&Permission{}).TableName()).
		Select("*").
		Joins("INNER JOIN statements ON statements.policy_id = permission.policy_id").
		Where(`
			permission.resource_type = ? AND 
			permission.resource_id = ? AND 
			permission.policy_id > ? AND 
			(permission.expiration_time > ? OR permission.expiration_time = 0) AND 
			permission.removed = false AND 
			(statements.expiration_time > ? OR statements.expiration_time = 0)AND 
			statements.action_value in (?) AND 
			statements.effect = "EFFECT_ALLOW" AND
			statements.removed = false`,
			gnfdresource.RESOURCE_TYPE_OBJECT.String(),
			objectID,
			startAfter,
			now,
			now,
			actionValues).
		Order("permission.policy_id").
		Limit(limit).
		Find(&permissions).Error

	return permissions, err
}
