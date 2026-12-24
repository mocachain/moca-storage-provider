package database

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
