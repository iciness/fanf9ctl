//go:build !windows

package main

func readAutostart() (bool, error) { return false, nil }

func setAutostart(on bool) error { return nil }
