package connectivity

import (
	"math/rand/v2"
	"time"
)

// RetryJitter spreads simultaneous device retries across the last quarter of the delay.
func RetryJitter(delay time.Duration) time.Duration {
	return delay - time.Duration(rand.Int64N(int64(delay/4)+1))
}
