//go:build !darwin

package fsutil

import "errors"

func cloneTree(_, _ string) error { return errors.New("clonefile unsupported") }
