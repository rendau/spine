package constant

const (
	CallerUnknown = "unknown"
	TargetUnknown = "unknown"

	BufferSize = 32 * 1024

	DefaultDialTimeout         = 2_000 // ms
	DefaultTLSHandshakeTimeout = 2_000 // ms
	DefaultMaxConnsPerHost     = 20
	DefaultMaxIdleConnsPerHost = 20

	HeartbeatInterval    = 10 // seconds
	FallbackPollInterval = 15 // seconds
)
