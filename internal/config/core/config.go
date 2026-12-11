package core

import (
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

	JwtSecret   string `env:"JWT_SECRET"`
	RouterToken string `env:"ROUTER_TOKEN"`

	SpineDomain   string `env:"SPINE_DOMAIN" envDefault:"spine.internal"`
	PrometheusUrl string `env:"PROMETHEUS_URL"`

	// auto | incluster | kubeconfig | disabled
	K8sMode    string `env:"K8S_MODE" envDefault:"auto"`
	KubeConfig string `env:"KUBECONFIG"`
}{}

func init() {
	if err := env.Parse(&Conf); err != nil {
		panic(err)
	}
}
