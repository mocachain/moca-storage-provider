package util

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

func Test_GetTagString(t *testing.T) {
	var tags storagetypes.ResourceTags
	tags.Tags = append(tags.Tags, storagetypes.ResourceTags_Tag{Key: "key1", Value: "value1"})
	tagStr := GetTagJson(&tags)
	assert.Equal(t, "{\"tags\":[{\"key\":\"key1\",\"value\":\"value1\"}]}", string(tagStr))

	tagStr = GetTagJson(nil)
	assert.Equal(t, "", string(tagStr))
	var emptyTags storagetypes.ResourceTags
	tagStr = GetTagJson(&emptyTags)
	assert.Equal(t, "", string(tagStr))
}

func TestExpirationToUnix(t *testing.T) {
	at := func(seconds int64) *time.Time {
		v := time.Unix(seconds, 0)
		return &v
	}
	assert.Equal(t, int64(0), ExpirationToUnix(nil))
	assert.Equal(t, int64(1), ExpirationToUnix(at(0)))
	assert.Equal(t, int64(1), ExpirationToUnix(at(-5)))
	assert.Equal(t, int64(1), ExpirationToUnix(&time.Time{}))
	assert.Equal(t, int64(1700000000), ExpirationToUnix(at(1700000000)))
}
