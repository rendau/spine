package core

import (
	"time"

	"github.com/caarlos0/env/v9"
	_ "github.com/joho/godotenv/autoload"
)

var Conf = struct {
	Debug    bool   `env:"DEBUG" envDefault:"false"`
	LogLevel string `env:"LOG_LEVEL" envDefault:"info"`

	WithTracing   bool   `env:"WITH_TRACING" envDefault:"false"`
	JaegerAddress string `env:"JAEGER_ADDRESS"`

	GrpcPort   string `env:"GRPC_PORT" envDefault:"5050"`
	HttpPort   string `env:"HTTP_PORT" envDefault:"80"`
	SystemPort string `env:"SYSTEM_PORT" envDefault:"3003"`
	HttpCors   bool   `env:"HTTP_CORS" envDefault:"false"`

	PgDsn string `env:"PG_DSN"`

	RedisAddr     string `env:"REDIS_ADDR"`
	RedisDB       int    `env:"REDIS_DB" envDefault:"0"`
	RedisPassword string `env:"REDIS_PASSWORD"`

	JwtSecret   string `env:"JWT_SECRET"`
	RouterToken string `env:"ROUTER_TOKEN"`

	SpineDomain   string `env:"SPINE_DOMAIN" envDefault:"spine.internal"`
	PrometheusUrl string `env:"PROMETHEUS_URL"`

	// auto | incluster | kubeconfig | disabled
	K8sMode    string `env:"K8S_MODE" envDefault:"auto"`
	KubeConfig string `env:"KUBECONFIG"`

	// built-in MCP server for AI agents (own HTTP port)
	McpEnabled bool   `env:"MCP_ENABLED" envDefault:"false"`
	McpPort    string `env:"MCP_PORT" envDefault:"5060"`

	// OAuth 2.1 for MCP clients that connect by URL (Claude, Antigravity, etc.);
	// spk_ API keys keep working alongside.
	McpOAuthEnabled      bool          `env:"MCP_OAUTH_ENABLED" envDefault:"false"`
	McpPublicURL         string        `env:"MCP_PUBLIC_URL"`
	McpOAuthAdminURL     string        `env:"MCP_OAUTH_ADMIN_URL"`
	McpOAuthRedirectURIs []string      `env:"MCP_OAUTH_REDIRECT_URIS" envSeparator:"," envDefault:"https://claude.ai/api/mcp/auth_callback,https://claude.com/api/mcp/auth_callback,https://antigravity.google/oauth-callback,http://localhost,http://127.0.0.1"`
	McpOAuthAccessTTL    time.Duration `env:"MCP_OAUTH_ACCESS_TTL" envDefault:"1h"`
	McpOAuthRefreshTTL   time.Duration `env:"MCP_OAUTH_REFRESH_TTL" envDefault:"720h"`
}{}

func init() {
	if err := env.Parse(&Conf); err != nil {
		panic(err)
	}
}
