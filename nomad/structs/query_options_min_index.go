// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package structs

// GetMinQueryIndex returns the minimum query index for a blocking query.
func (q *QueryOptions) GetMinQueryIndex() uint64 {
	return q.MinQueryIndex
}

// SetMinQueryIndex sets the minimum query index for a blocking query.
// Clearing it (together with the block time) makes the query non-blocking;
// otherwise TimeToBlock falls back to the default block time.
func (q *QueryOptions) SetMinQueryIndex(index uint64) {
	q.MinQueryIndex = index
}
