//go:build !windows

package cli

import "errors"

func mklinkJunction(string, string) error { return errors.New("sem junction") }
