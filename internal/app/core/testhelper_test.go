package core_test

import (
	"testing"

	configCore "github.com/rendau/spine/internal/config/core"
)

func setConfGrpcPort(t *testing.T, port string) {
	t.Helper()
	prev := configCore.Conf.GrpcPort
	configCore.Conf.GrpcPort = port
	t.Cleanup(func() {
		configCore.Conf.GrpcPort = prev
	})
}
