//go:build !windows

package main

import "os"

func bootstrapReader(_ string) string             { return "" }
func prepareSecretDir(dir, _ string) error        { return os.MkdirAll(dir, 0700) }
func privateTemp(dir, _ string) (*os.File, error) { return os.CreateTemp(dir, ".provision-*") }
