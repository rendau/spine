package constant

const (
	ServiceName = "spine"

	MaxPageSize = 1000

	// кука с токеном сессии в браузере
	AuthCookieName = "token"
	// grpc-заголовок, которым handler просит поставить или стереть куку
	AuthCookieMdKey = "x-set-auth-cookie"

	// gRPC metadata ключ для аутентификации spine-sync-router в spine-core
	RouterTokenMetadataKey = "x-spine-router-token"

	SvcKindK8s      = "k8s"
	SvcKindExternal = "external"

	ProtocolHTTP = "http"
	ProtocolGRPC = "grpc"

	LatencyModeTTFB  = "ttfb"
	LatencyModeTotal = "total"

	RouterStatusOnline = "online"
	RouterStatusStale  = "stale"

	RouterNotifyCheckVersion = "check_version"
)

// Version, Commit, BuiltAt подставляются при сборке (Makefile, ldflags): что именно запущено —
// версия, полный SHA коммита, время сборки (пишутся в лог при старте).
var (
	Version = "dev"
	Commit  = ""
	BuiltAt = ""
)
