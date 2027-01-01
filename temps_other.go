//go:build !windows

package main

import (
	"errors"
	"fmt"
)

func readHostTemperatures() (thermalReading, bool) { return thermalReading{}, false }
func runTempService() error                        { return errors.New("仅支持 Windows") }
func installTempServiceCommand()                   { fmt.Println("仅支持 Windows") }
func uninstallTempServiceCommand()                 { fmt.Println("仅支持 Windows") }
func launchTempServiceInstall() error              { return errors.New("仅支持 Windows") }
func pawnIOCanUseService() bool                    { return false }
func readCPUServiceTemp() int                      { return 0 }
