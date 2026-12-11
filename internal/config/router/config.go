package router

import (
	"time"

	"github.com/caarlos0/env/v9"
	_ "github.com/joho/godotenv/autoload"
)

var Conf = struct {
	Debug    bool   `env:"DEBUG" envDefault:"false"`
	LogLevel string `env:"LOG_LEVEL" envDefault:"info"`

	WithMetrics bool `env:"WITH_METRICS" envDefault:"true"`

	ProxyPort      string `env:"PROXY_PORT" envDefault:"8080"`
	ExtraProxyPort string `env:"EXTRA_PROXY_PORT"`
	SystemPort     string `env:"SYSTEM_PORT" envDefault:"3003"`

	SpineDomain string `env:"SPINE_DOMAIN" envDefault:"spine.internal"`

	CoreGrpcAddress   string `env:"CORE_GRPC_ADDRESS"`
	RouterToken       string `env:"ROUTER_TOKEN"`
	RouterId          string `env:"ROUTER_ID"`
	PodIp             string `env:"POD_IP"`
	SnapshotCachePath string `env:"SNAPSHOT_CACHE_PATH" envDefault:"/tmp/spine-snapshot.json"`

	DrainDelay       time.Duration `env:"DRAIN_DELAY" envDefault:"12s"`
	ShutdownTimeout  time.Duration `env:"SHUTDOWN_TIMEOUT" envDefault:"30s"`
	MaxConnectionAge time.Duration `env:"MAX_CONNECTION_AGE" envDefault:"3m"`
	QuarantineTTL    time.Duration `env:"QUARANTINE_TTL" envDefault:"12s"`

	// auto | incluster | kubeconfig | disabled
	K8sMode    string `env:"K8S_MODE" envDefault:"auto"`
	KubeConfig string `env:"KUBECONFIG"`
}{}

func init() {
	if err := env.Parse(&Conf); err != nil {
		panic(err)
	}
}
