//go:build !windows

package main

import "github.com/iogrid/iogrid/vpn/computer"

const installing = `  sudo iogrid-vpn install      makes it a service of this computer
  sudo ` + computer.Program
