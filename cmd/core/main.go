package main

import (
	appCoreP "github.com/rendau/spine/internal/app/core"
)

func main() {
	a := &appCoreP.App{}
	a.Init()
	a.PreStartHook()
	a.Start()
	a.Listen()
	a.Stop()
	a.WaitJobs()
	a.Exit()
}
