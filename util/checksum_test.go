package util

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGetExpectedChecksum(t *testing.T) {
	checksums := [][]byte{{0}, {1}, {2}}
	assert.Equal(t, []byte{0}, GetExpectedChecksum(checksums, -1))
	assert.Equal(t, []byte{2}, GetExpectedChecksum(checksums, 1))
	assert.Nil(t, GetExpectedChecksum(checksums, 2))
	assert.Nil(t, GetExpectedChecksum(checksums, -2))
	assert.Nil(t, GetExpectedChecksum(nil, -1))
}
