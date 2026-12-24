package util

// GetExpectedChecksum returns the integrity checksum of a redundancy index, where -1 is the primary SP,
// or nil if the list does not have it.
func GetExpectedChecksum(checksums [][]byte, redundancyIndex int32) []byte {
	if index := int(redundancyIndex) + 1; index >= 0 && index < len(checksums) {
		return checksums[index]
	}
	return nil
}
