package main

import "github.com/iogrid/iogrid/vpn/app"

func init() {
	orders["end"] = app.End
	orders["end-all"] = app.EndAll
	orders["sign-all"] = app.SignAll
	orders["leave"] = app.Leave
	orders["take-out"] = app.TakeOut
}
