// Package utils provides small, dependency-free helpers used across the
// config-center: ID generation, time formatting, and file operations. Each
// helper file is single-purpose.
package utils

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync/atomic"
	"time"
)

// idCounter is a monotonically increasing counter combined with random bytes
// and a timestamp to produce collision-resistant IDs without external deps.
var idCounter uint64

// NewID returns a short unique identifier suitable for history records and
// subscriber tokens. Format: <unix-millis-hex>-<counter>-<rand-hex>.
func NewID() string {
	ts := uint64(time.Now().UnixNano())
	seq := atomic.AddUint64(&idCounter, 1)
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return fmt.Sprintf("%x-%x-%s", ts, seq, hex.EncodeToString(buf[:]))
}

// NewToken returns a longer random token for API authentication. It is not
// meant to be memorable, only unguessable.
func NewToken() string {
	var buf [24]byte
	_, _ = rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}
