package api

// Pagination bounds published in openapi/flowspace.yaml. Out-of-range values
// are clamped (never rejected) so a client cannot push an unbounded query into
// PostgreSQL. Regular requests remain byte-for-byte compatible.
const (
	DefaultLimit  = 100
	MaxLimit      = 1000
	DefaultOffset = 0
	MaxOffset     = 1000000

	DefaultSearchLimit = 10
	MaxSearchLimit     = 100
)

// ClampLimit normalizes the optional `limit` query parameter.
func ClampLimit(v *int) int {
	if v == nil || *v < 1 {
		return DefaultLimit
	}
	if *v > MaxLimit {
		return MaxLimit
	}
	return *v
}

// ClampOffset normalizes the optional `offset` query parameter.
func ClampOffset(v *int) int {
	if v == nil || *v < 0 {
		return DefaultOffset
	}
	if *v > MaxOffset {
		return MaxOffset
	}
	return *v
}

// ClampSearchLimit normalizes the optional memory-search `limit` field.
func ClampSearchLimit(v *int) int {
	if v == nil || *v < 1 {
		return DefaultSearchLimit
	}
	if *v > MaxSearchLimit {
		return MaxSearchLimit
	}
	return *v
}
