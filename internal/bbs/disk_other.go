//go:build !linux && !darwin && !freebsd

package bbs

import "errors"

func freeBytes(string) (int64, error) { return 0, errors.ErrUnsupported }
