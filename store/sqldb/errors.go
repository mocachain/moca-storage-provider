package sqldb

import (
	"errors"
)

var (
	// ErrCheckQuotaEnough defines check quota is enough
	ErrCheckQuotaEnough = errors.New("quota is not enough")
	// ErrLaterMigration is returned for a bucket migration when a later one of the bucket has or had a pre-deduction
	ErrLaterMigration = errors.New("a later migration of the bucket has started")
)
