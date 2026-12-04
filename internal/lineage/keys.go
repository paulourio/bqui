package lineage

// FNV-1a 64 constants.
const (
	fnvOffset uint64 = 14695981039346656037
	fnvPrime  uint64 = 1099511628211
)

// hasher builds a node or frame key: FNV-1a 64 over a byte encoding in
// which each string ends in 0xFF (never valid UTF-8) and each integer
// takes 4 little-endian bytes, so two different field lists never
// encode alike.
type hasher uint64

func newHasher(kind byte) hasher { return hasher(fnvOffset).byte(kind) }

func (h hasher) byte(b byte) hasher { return hasher((uint64(h) ^ uint64(b)) * fnvPrime) }

func (h hasher) str(s string) hasher {
	for i := range len(s) {
		h = h.byte(s[i])
	}

	return h.byte(0xFF)
}

func (h hasher) int(n int) hasher {
	u := uint32(i32(n)) //nolint:gosec // G115: a bit pattern for hashing; i32 bounds n

	for range 4 {
		h = h.byte(byte(u))
		u >>= 8
	}

	return h
}

func (h hasher) u64(v uint64) hasher {
	for range 8 {
		h = h.byte(byte(v))
		v >>= 8
	}

	return h
}

func (h hasher) sum() uint64 { return uint64(h) }
