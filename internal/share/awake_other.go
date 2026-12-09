//go:build !darwin && !linux && !windows

package share

import "context"

func keepAwake(context.Context) (func(), string, error) {
	return nil, "", errAwakeUnsupported
}
