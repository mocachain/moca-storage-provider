package database

import (
	"context"

	"github.com/forbole/juno/v4/common"
	"github.com/forbole/juno/v4/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (db *DB) SavePermission(ctx context.Context, permission *models.Permission) error {
	return nil
}

func (db *DB) UpdatePermission(ctx context.Context, permission *models.Permission) error {
	return nil
}

func (db *DB) MultiSaveStatement(ctx context.Context, statements []*models.Statements) error {
	return nil
}

func (db *DB) RemoveStatements(ctx context.Context, policyID common.Hash) error {
	return nil
}

// GetPolicyIDs returns the ids of the policies that are not removed.
func (db *DB) GetPolicyIDs(ctx context.Context) ([]common.Hash, error) {
	var ids []common.Hash
	err := db.Db.WithContext(ctx).Table((&models.Permission{}).TableName()).Where("removed = false").Distinct().Order("policy_id").Pluck("policy_id", &ids).Error
	return ids, err
}

func (db *DB) SavePermissionToSQL(ctx context.Context, permission *models.Permission) (string, []interface{}) {
	stat := db.Db.Session(&gorm.Session{DryRun: true}).Table((&models.Permission{}).TableName()).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "principal_type"}, {Name: "principal_value"}, {Name: "resource_type"}, {Name: "resource_id"}},
		UpdateAll: true,
	}).Create(permission).Statement
	return stat.SQL.String(), stat.Vars
}

func (db *DB) UpdatePermissionToSQL(ctx context.Context, permission *models.Permission) (string, []interface{}) {
	stat := db.Db.Session(&gorm.Session{DryRun: true}).Table((&models.Permission{}).TableName()).Where("policy_id = ?", permission.PolicyID).Updates(permission).Statement
	return stat.SQL.String(), stat.Vars
}

// ReplacePrincipalValueToSQL makes the principal value of permission the one of its policy. A row of another policy that
// has the key already is deleted first; the chain has one policy for a principal and a resource.
func (db *DB) ReplacePrincipalValueToSQL(ctx context.Context, permission *models.Permission) SQLStatements {
	table := func() *gorm.DB {
		return db.Db.Session(&gorm.Session{DryRun: true}).Table((&models.Permission{}).TableName())
	}
	var res SQLStatements
	stat := table().Where("principal_type = ? AND principal_value = ? AND resource_type = ? AND resource_id = ? AND policy_id <> ?",
		permission.PrincipalType, permission.PrincipalValue, permission.ResourceType, permission.ResourceID, permission.PolicyID).
		Delete(&models.Permission{}).Statement
	res.Add(stat.SQL.String(), stat.Vars)
	stat = table().Where("policy_id = ?", permission.PolicyID).Update("principal_value", permission.PrincipalValue).Statement
	res.Add(stat.SQL.String(), stat.Vars)
	return res
}

func (db *DB) MultiSaveStatementToSQL(ctx context.Context, statements []*models.Statements) (string, []interface{}) {
	stat := db.Db.Session(&gorm.Session{
		DryRun: true,
	}).Table((&models.Statements{}).TableName()).Create(statements).Statement
	return stat.SQL.String(), stat.Vars
}

func (db *DB) RemoveStatementsToSQL(ctx context.Context, policyID common.Hash) (string, []interface{}) {
	stat := db.Db.Session(&gorm.Session{DryRun: true}).Table((&models.Statements{}).TableName()).Where("policy_id = ?", policyID).Update("removed", true).Statement
	return stat.SQL.String(), stat.Vars
}

func (db *DB) DeleteStatementsToSQL(ctx context.Context, policyID common.Hash) (string, []interface{}) {
	stat := db.Db.Session(&gorm.Session{DryRun: true}).Where("policy_id = ?", policyID).Delete(&models.Statements{}).Statement
	return stat.SQL.String(), stat.Vars
}
