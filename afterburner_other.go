//go:build !windows

package main

func afterburnerTemperatures() (cpu, gpu int) { return 0, 0 }
