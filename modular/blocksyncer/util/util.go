package util

import (
	"encoding/json"
	"time"

	"gorm.io/datatypes"

	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

func GetTagJson(resourceTags *storagetypes.ResourceTags) datatypes.JSON {
	if resourceTags == nil || resourceTags.Tags == nil {
		return datatypes.JSON{}
	}
	tags, err := json.Marshal(&resourceTags)
	if err != nil {
		panic(err)
	}
	return tags
}

// ExpirationToUnix returns the seconds to store for an expiration time. 0 means that there is none,
// so a time at or before the Unix epoch is stored as 1, which is in the past too.
func ExpirationToUnix(expiration *time.Time) int64 {
	if expiration == nil {
		return 0
	}
	return max(expiration.Unix(), 1)
}
