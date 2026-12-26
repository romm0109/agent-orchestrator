//go:build !linux && !darwin

package process

import "context"

func taggedPIDs(context.Context, string, string) ([]int, error) { return nil, nil }
