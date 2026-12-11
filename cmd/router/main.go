package main

import (
	appRouterP "github.com/rendau/spine/internal/app/router"
)

func main() {
	a := &appRouterP.App{}
	a.Init()
	a.PreStartHook()
	a.Start()
	a.Listen()
	a.Stop()
	a.WaitJobs()
	a.Exit()
}
