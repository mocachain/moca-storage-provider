package database

import (
	"context"

	"gorm.io/gorm"
)

// SQLStatement is an SQL statement and its values.
type SQLStatement struct {
	SQL  string
	Vars []interface{}
}

// SQLStatements are run in the order of the list.
type SQLStatements []SQLStatement

// OneStatement returns a list of one statement.
func OneStatement(sql string, vars []interface{}) SQLStatements {
	return SQLStatements{{SQL: sql, Vars: vars}}
}

// Add appends a statement to the list.
func (s *SQLStatements) Add(sql string, vars []interface{}) {
	*s = append(*s, SQLStatement{SQL: sql, Vars: vars})
}

// ExecStatements runs the statements in one transaction.
func (db *DB) ExecStatements(ctx context.Context, statements SQLStatements) error {
	return db.Db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, statement := range statements {
			if err := tx.Exec(statement.SQL, statement.Vars...).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
